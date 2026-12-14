package auth

import (
	"errors"
	"testing"
)

// errBatchStoreUnavailable simulates a store outage for batch ACL lookups.
var errBatchStoreUnavailable = errors.New("batch ACL store unavailable")

// failingBatchStore wraps InMemoryACLStore and implements ACLBatchStore,
// optionally failing all batch lookups to simulate a store outage.
type failingBatchStore struct {
	*InMemoryACLStore
	fail bool
}

func (s *failingBatchStore) GetACLsForPaths(paths []string) ([]ACL, error) {
	if s.fail {
		return nil, errBatchStoreUnavailable
	}
	var result []ACL
	for _, p := range paths {
		result = append(result, s.GetACLs(p)...)
	}
	return result, nil
}

func TestRBACFallback(t *testing.T) {
	store := NewInMemoryACLStore()
	ctx := AuthContext{UserID: "42", Roles: []string{"viewer"}}

	if !CanAccess(ctx, "/any/path", PermRead, store) {
		t.Fatal("viewer should have read access via RBAC")
	}

	if CanAccess(ctx, "/any/path", PermWrite, store) {
		t.Fatal("viewer should not have write access")
	}
}

func TestUserACLOverridesRBAC(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(ACL{Path: "/projects/alpha", PrincipalID: "user:42", Permissions: map[Permission]bool{PermWrite: true}})

	ctx := AuthContext{UserID: "42", Roles: []string{"viewer"}}
	if !CanAccess(ctx, "/projects/alpha", PermWrite, store) {
		t.Fatal("explicit user ACL should override RBAC")
	}
}

func TestACLPathInheritance(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(ACL{Path: "/projects", PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: true}})

	ctx := AuthContext{UserID: "99", Roles: []string{"editor"}}
	if !CanAccess(ctx, "/projects/alpha/docs", PermWrite, store) {
		t.Fatal("ACL should be inherited from parent path")
	}
}

func TestUserDenyPrecedesRoleAllowAndRBAC(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: false}})
	_ = store.SetACL(ACL{Path: "/tenants/acme", PrincipalID: "role:admin", Permissions: map[Permission]bool{PermWrite: true}})

	ctx := AuthContext{UserID: "alice", Roles: []string{"admin"}}
	if CanAccess(ctx, "/tenants/acme/docs", PermWrite, store) {
		t.Fatal("user deny must win over role allow and RBAC")
	}
}

func TestRoleDenyPrecedesRoleAllowAtSameLevel(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(ACL{Path: "/tenants/acme", PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: false}})
	_ = store.SetACL(ACL{Path: "/tenants/acme", PrincipalID: "role:admin", Permissions: map[Permission]bool{PermWrite: true}})

	ctx := AuthContext{UserID: "bob", Roles: []string{"editor", "admin"}}
	if CanAccess(ctx, "/tenants/acme/docs", PermWrite, store) {
		t.Fatal("role deny should win over role allow at same path level")
	}
}

func TestClosestPathACLWinsBeforeParentACLs(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: true}})
	_ = store.SetACL(ACL{Path: "/tenants/acme/projects", PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: false}})

	ctx := AuthContext{UserID: "alice", Roles: []string{"editor"}}
	if CanAccess(ctx, "/tenants/acme/projects/q1", PermWrite, store) {
		t.Fatal("closer role deny should win over farther parent user allow")
	}
}

func TestUserACLPrecedenceOnSamePath(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(ACL{Path: "/tenants/acme/projects", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: true}})
	_ = store.SetACL(ACL{Path: "/tenants/acme/projects", PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: false}})

	ctx := AuthContext{UserID: "alice", Roles: []string{"editor"}}
	if !CanAccess(ctx, "/tenants/acme/projects/q1", PermWrite, store) {
		t.Fatal("user ACL on same path must precede role ACL")
	}
}

func TestUserACLWithoutPermissionFallsThroughToRoleACL(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(ACL{Path: "/tenants/acme/projects", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermRead: true}})
	_ = store.SetACL(ACL{Path: "/tenants/acme/projects", PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: true}})

	ctx := AuthContext{UserID: "alice", Roles: []string{"editor"}}
	if !CanAccess(ctx, "/tenants/acme/projects/q1", PermWrite, store) {
		t.Fatal("missing user permission should fall through to role decision")
	}
}

func TestDenyByDefault(t *testing.T) {
	store := NewInMemoryACLStore()
	ctx := AuthContext{UserID: "13", Roles: nil}
	if CanAccess(ctx, "/secret", PermRead, store) {
		t.Fatal("access should be denied by default")
	}
}

func TestBatchLookupErrorRejectsRBACAllowedCaller(t *testing.T) {
	// admin has PermWrite via RBAC, but batch lookup fails → must deny (fail closed)
	store := &failingBatchStore{InMemoryACLStore: NewInMemoryACLStore(), fail: true}
	ctx := AuthContext{UserID: "alice", Roles: []string{"admin"}}

	if CanAccess(ctx, "/tenants/acme/projects", PermWrite, store) {
		t.Fatal("batch lookup error must reject RBAC-allowed caller (fail closed)")
	}
}

func TestBatchLookupRecoverySucceeds(t *testing.T) {
	store := &failingBatchStore{InMemoryACLStore: NewInMemoryACLStore(), fail: true}
	_ = store.SetACL(ACL{Path: "/tenants/acme/projects", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: true}})

	ctx := AuthContext{UserID: "alice", Roles: []string{"admin"}}

	// First call: batch lookup fails → denied even though user ACL would allow
	if CanAccess(ctx, "/tenants/acme/projects", PermWrite, store) {
		t.Fatal("first call should be denied during batch store outage")
	}

	// Recover: stop failing
	store.fail = false

	// Second call: batch lookup succeeds, user ACL allows → permitted
	if !CanAccess(ctx, "/tenants/acme/projects", PermWrite, store) {
		t.Fatal("after store recovery, allowed user ACL should grant access")
	}
}

func TestDuplicateUserAllowDenyDeniesRegardlessOfOrder(t *testing.T) {
	ctx := AuthContext{UserID: "alice", Roles: nil}

	// Order 1: allow first, deny second → deny wins
	store1 := NewInMemoryACLStore()
	_ = store1.SetACL(ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: true}})
	_ = store1.SetACL(ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: false}})

	if CanAccess(ctx, "/tenants/acme/docs", PermWrite, store1) {
		t.Fatal("deny must win when allow entry precedes deny entry")
	}

	// Order 2: deny first, allow second → deny wins
	store2 := NewInMemoryACLStore()
	_ = store2.SetACL(ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: false}})
	_ = store2.SetACL(ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: true}})

	if CanAccess(ctx, "/tenants/acme/docs", PermWrite, store2) {
		t.Fatal("deny must win when deny entry precedes allow entry")
	}
}
