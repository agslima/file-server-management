package auth

import (
	"context"
	"errors"
	"slices"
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

func (s *failingBatchStore) GetACLsForPaths(ctx context.Context, paths []string) ([]ACL, error) {
	if s.fail {
		return nil, errBatchStoreUnavailable
	}
	var result []ACL
	for _, p := range paths {
		acls, err := s.GetACLs(ctx, p)
		if err != nil {
			return nil, err
		}
		result = append(result, acls...)
	}
	return result, nil
}

func TestCanceledACLAccess(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	store := NewInMemoryACLStore()
	if err := store.SetACL(ctx, ACL{Path: "/docs"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled write returned %v", err)
	}
	if entries, err := store.GetACLs(t.Context(), "/docs"); err != nil || len(entries) != 0 {
		t.Fatalf("canceled write changed ACLs: %v, %v", entries, err)
	}
	caller := AuthContext{Roles: []string{"admin"}}
	for _, backend := range []ACLStore{store, &failingBatchStore{InMemoryACLStore: store}} {
		if CanAccess(ctx, caller, "/docs", PermWrite, backend) {
			t.Errorf("%T allowed RBAC fallback after cancellation", backend)
		}
	}
}

func TestRBACFallback(t *testing.T) {
	store := NewInMemoryACLStore()
	authCtx := AuthContext{UserID: "42", Roles: []string{"viewer"}}

	// Permission alone is insufficient for download. The handler must also check membership.
	if !CanAccess(t.Context(), authCtx, "/tenants/beta/report", PermRead, store) {
		t.Fatal("viewer should have read access via RBAC")
	}

	if CanAccess(t.Context(), authCtx, "/tenants/beta/report", PermWrite, store) {
		t.Fatal("viewer should not have write access")
	}
}

func TestUserACLOverridesRBAC(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(t.Context(), ACL{Path: "/projects/alpha", PrincipalID: "user:42", Permissions: map[Permission]bool{PermWrite: true}})

	authCtx := AuthContext{UserID: "42", Roles: []string{"viewer"}}
	if !CanAccess(t.Context(), authCtx, "/projects/alpha", PermWrite, store) {
		t.Fatal("explicit user ACL should override RBAC")
	}
}

func TestACLPathInheritance(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(t.Context(), ACL{Path: "/projects", PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: true}})

	authCtx := AuthContext{UserID: "99", Roles: []string{"editor"}}
	if !CanAccess(t.Context(), authCtx, "/projects/alpha/docs", PermWrite, store) {
		t.Fatal("ACL should be inherited from parent path")
	}
}

func TestUserDenyPrecedesRoleAllowAndRBAC(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(t.Context(), ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: false}})
	_ = store.SetACL(t.Context(), ACL{Path: "/tenants/acme", PrincipalID: "role:admin", Permissions: map[Permission]bool{PermWrite: true}})

	authCtx := AuthContext{UserID: "alice", Roles: []string{"admin"}}
	if CanAccess(t.Context(), authCtx, "/tenants/acme/docs", PermWrite, store) {
		t.Fatal("user deny must win over role allow and RBAC")
	}
}

func TestRoleDenyPrecedesRoleAllowAtSamePath(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(t.Context(), ACL{Path: "/tenants/acme", PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: false}})
	_ = store.SetACL(t.Context(), ACL{Path: "/tenants/acme", PrincipalID: "role:admin", Permissions: map[Permission]bool{PermWrite: true}})

	authCtx := AuthContext{UserID: "bob", Roles: []string{"editor", "admin"}}
	if CanAccess(t.Context(), authCtx, "/tenants/acme/docs", PermWrite, store) {
		t.Fatal("role deny should win over role allow at same path level")
	}
}

func TestClosestPathACLWinsBeforeParentACLs(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(t.Context(), ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: true}})
	_ = store.SetACL(t.Context(), ACL{Path: "/tenants/acme/projects", PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: false}})

	authCtx := AuthContext{UserID: "alice", Roles: []string{"editor"}}
	if CanAccess(t.Context(), authCtx, "/tenants/acme/projects/q1", PermWrite, store) {
		t.Fatal("closer role deny should win over farther parent user allow")
	}
}

func TestUserACLPrecedenceOnSamePath(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(t.Context(), ACL{Path: "/tenants/acme/projects", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: true}})
	_ = store.SetACL(t.Context(), ACL{Path: "/tenants/acme/projects", PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: false}})

	authCtx := AuthContext{UserID: "alice", Roles: []string{"editor"}}
	if !CanAccess(t.Context(), authCtx, "/tenants/acme/projects/q1", PermWrite, store) {
		t.Fatal("user ACL on same path must precede role ACL")
	}
}

func TestUserACLWithoutPermissionFallsThroughToRoleACL(t *testing.T) {
	store := NewInMemoryACLStore()
	_ = store.SetACL(t.Context(), ACL{Path: "/tenants/acme/projects", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermRead: true}})
	_ = store.SetACL(t.Context(), ACL{Path: "/tenants/acme/projects", PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: true}})

	authCtx := AuthContext{UserID: "alice", Roles: []string{"editor"}}
	if !CanAccess(t.Context(), authCtx, "/tenants/acme/projects/q1", PermWrite, store) {
		t.Fatal("missing user permission should fall through to role decision")
	}
}

func TestDenyByDefault(t *testing.T) {
	store := NewInMemoryACLStore()
	authCtx := AuthContext{UserID: "13", Roles: nil}
	if CanAccess(t.Context(), authCtx, "/secret", PermRead, store) {
		t.Fatal("access should be denied by default")
	}
}

func TestBatchLookupErrorRejectsRBACAllowedCaller(t *testing.T) {
	// admin has PermWrite via RBAC, but batch lookup fails → must deny (fail closed)
	store := &failingBatchStore{InMemoryACLStore: NewInMemoryACLStore(), fail: true}
	authCtx := AuthContext{UserID: "alice", Roles: []string{"admin"}}

	if CanAccess(t.Context(), authCtx, "/tenants/acme/projects", PermWrite, store) {
		t.Fatal("batch lookup error must reject RBAC-allowed caller (fail closed)")
	}
}

func TestBatchLookupRecoverySucceeds(t *testing.T) {
	store := &failingBatchStore{InMemoryACLStore: NewInMemoryACLStore(), fail: true}
	_ = store.SetACL(t.Context(), ACL{Path: "/tenants/acme/projects", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: true}})

	authCtx := AuthContext{UserID: "alice", Roles: []string{"admin"}}

	// First call: batch lookup fails → denied even though user ACL would allow
	if CanAccess(t.Context(), authCtx, "/tenants/acme/projects", PermWrite, store) {
		t.Fatal("first call should be denied during batch store outage")
	}

	// Recover: stop failing
	store.fail = false

	// Second call: batch lookup succeeds, user ACL allows → permitted
	if !CanAccess(t.Context(), authCtx, "/tenants/acme/projects", PermWrite, store) {
		t.Fatal("after store recovery, allowed user ACL should grant access")
	}
}

func TestDuplicateUserAllowDenyDeniesRegardlessOfOrder(t *testing.T) {
	authCtx := AuthContext{UserID: "alice", Roles: nil}

	// Order 1: allow first, deny second → deny wins
	store1 := NewInMemoryACLStore()
	_ = store1.SetACL(t.Context(), ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: true}})
	_ = store1.SetACL(t.Context(), ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: false}})

	if CanAccess(t.Context(), authCtx, "/tenants/acme/docs", PermWrite, store1) {
		t.Fatal("deny must win when allow entry precedes deny entry")
	}

	// Order 2: deny first, allow second → deny wins
	store2 := NewInMemoryACLStore()
	_ = store2.SetACL(t.Context(), ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: false}})
	_ = store2.SetACL(t.Context(), ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: true}})

	if CanAccess(t.Context(), authCtx, "/tenants/acme/docs", PermWrite, store2) {
		t.Fatal("deny must win when deny entry precedes allow entry")
	}
}

func TestEffectiveActorIDFallsBackToUserID(t *testing.T) {
	authCtx := AuthContext{UserID: "alice"}
	if got := authCtx.EffectiveActorID(); got != authCtx.UserID {
		t.Fatalf("got actor %q, want %q", got, authCtx.UserID)
	}
}

func TestParentPaths(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{"", []string{"/"}},
		{"   ", []string{"/"}},
		{"/", []string{"/"}},
		{"///projects//alpha/", []string{"/projects/alpha", "/projects", "/"}},
		{"../../docs", []string{"/docs", "/"}},
		{"projects/alpha", []string{"/projects/alpha", "/projects", "/"}},
		{`  \projects\alpha\..\docs  `, []string{"/projects/docs", "/projects", "/"}},
	} {
		if got := parentPaths(tc.raw); !slices.Equal(got, tc.want) {
			t.Errorf("parentPaths(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestCanAccessNilStoreDenies(t *testing.T) {
	if CanAccess(t.Context(), AuthContext{Roles: []string{"admin"}}, "/docs", PermWrite, nil) {
		t.Fatal("nil store must deny even when RBAC grants write")
	}
}

func TestCanAccessPrincipalMatching(t *testing.T) {
	for _, tc := range []struct {
		name    string
		authCtx AuthContext
		entries []ACL
		want    bool
	}{
		{"empty user falls through to role", AuthContext{Roles: []string{"viewer"}}, []ACL{
			{PrincipalID: "user:", Permissions: map[Permission]bool{PermWrite: false}},
			{PrincipalID: "role:viewer", Permissions: map[Permission]bool{PermWrite: true}},
		}, true},
		{"no roles", AuthContext{UserID: "alice"}, []ACL{
			{PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: true}},
		}, false},
		{"empty roles cannot grant", AuthContext{Roles: []string{"", ""}}, []ACL{
			{PrincipalID: "role:", Permissions: map[Permission]bool{PermWrite: true}},
		}, false},
		{"unrelated deny falls through to RBAC", AuthContext{Roles: []string{"editor"}}, []ACL{
			{PrincipalID: "role:admin", Permissions: map[Permission]bool{PermWrite: false}},
			{PrincipalID: "role:editor", Permissions: map[Permission]bool{PermRead: false}},
		}, true},
		{"later role deny overrides allow", AuthContext{Roles: []string{"viewer", "", "editor"}}, []ACL{
			{PrincipalID: "role:viewer", Permissions: map[Permission]bool{PermWrite: true}},
			{PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: false}},
		}, false},
		{"unrelated child ACL preserves parent role deny", AuthContext{Roles: []string{"editor"}}, []ACL{
			{PrincipalID: "role:viewer", Permissions: map[Permission]bool{PermWrite: true}},
			{Path: "/", PrincipalID: "role:editor", Permissions: map[Permission]bool{PermWrite: false}},
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewInMemoryACLStore()
			for _, entry := range tc.entries {
				if entry.Path == "" {
					entry.Path = "/docs"
				}
				if err := store.SetACL(t.Context(), entry); err != nil {
					t.Fatal(err)
				}
			}
			if got := CanAccess(t.Context(), tc.authCtx, "/docs", PermWrite, store); got != tc.want {
				t.Fatalf("CanAccess = %t, want %t", got, tc.want)
			}
		})
	}
}
