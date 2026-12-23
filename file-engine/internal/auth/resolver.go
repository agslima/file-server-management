package auth

import (
	"context"
	"fmt"
	"path"
	"strings"
)

type AuthContext struct {
	UserID  string
	ActorID string
	Email   string
	Groups  []string
	Roles   []string
}

func (a AuthContext) EffectiveActorID() string {
	if a.ActorID != "" {
		return a.ActorID
	}
	return a.UserID
}

// parentPaths returns the canonical path and all ancestor paths up to "/".
// Guaranteed to terminate for any input string.
func parentPaths(rawPath string) []string {
	clean := strings.TrimSpace(strings.ReplaceAll(rawPath, "\\", "/"))
	if !strings.HasPrefix(clean, "/") {
		clean = "/" + clean
	}
	clean = path.Clean(clean)

	var paths []string
	current := clean
	for {
		paths = append(paths, current)
		if current == "/" {
			break
		}
		parent := path.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	return paths
}

type ACLBatchStore interface {
	ACLStore
	GetACLsForPaths(ctx context.Context, paths []string) ([]ACL, error)
}

type aclDecision uint8

const (
	aclAbstain aclDecision = iota
	aclDeny
	aclAllow
)

// CanAccess checks paths from closest to root, preferring user ACLs over
// role ACLs at each path. Only an absence of decisions permits RBAC fallback.
func CanAccess(ctx context.Context, authCtx AuthContext, targetPath string, perm Permission, store ACLStore) bool {
	if store == nil {
		return false
	}

	paths := parentPaths(targetPath)
	byPath, err := loadACLs(ctx, store, paths)
	if err != nil {
		// A failed lookup could hide an explicit deny.
		return false
	}
	if decision := decideByACL(authCtx, paths, perm, byPath); decision != aclAbstain {
		return decision == aclAllow
	}
	return decideByRBAC(authCtx, perm)
}

func loadACLs(ctx context.Context, store ACLStore, paths []string) (map[string][]ACL, error) {
	byPath := make(map[string][]ACL, len(paths))
	batch, ok := store.(ACLBatchStore)
	if !ok {
		for _, p := range paths {
			acls, err := store.GetACLs(ctx, p)
			if err != nil {
				return nil, fmt.Errorf("load path ACLs: %w", err)
			}
			byPath[p] = acls
		}
		return byPath, nil
	}

	acls, err := batch.GetACLsForPaths(ctx, paths)
	if err != nil {
		return nil, fmt.Errorf("load path ACLs: %w", err)
	}
	for _, acl := range acls {
		byPath[acl.Path] = append(byPath[acl.Path], acl)
	}
	return byPath, nil
}

func decideByACL(authCtx AuthContext, orderedPaths []string, perm Permission, byPath map[string][]ACL) aclDecision {
	user := make(map[string]struct{}, 1)
	if authCtx.UserID != "" {
		user["user:"+authCtx.UserID] = struct{}{}
	}
	roles := make(map[string]struct{}, len(authCtx.Roles))
	for _, role := range authCtx.Roles {
		if role != "" {
			roles["role:"+role] = struct{}{}
		}
	}

	for _, p := range orderedPaths {
		acls := byPath[p]
		if decision := evaluateACLs(acls, perm, user); decision != aclAbstain {
			return decision
		}
		if decision := evaluateACLs(acls, perm, roles); decision != aclAbstain {
			return decision
		}
	}
	return aclAbstain
}

// evaluateACLs considers one principal group at one path. An allow is
// provisional because a later matching deny always takes precedence.
func evaluateACLs(acls []ACL, perm Permission, principals map[string]struct{}) aclDecision {
	decision := aclAbstain
	for _, acl := range acls {
		if _, matched := principals[acl.PrincipalID]; !matched {
			continue
		}
		allow, present := acl.Permissions[perm]
		if !present {
			continue
		}
		if !allow {
			return aclDeny
		}
		decision = aclAllow
	}
	return decision
}

func decideByRBAC(authCtx AuthContext, perm Permission) bool {
	for _, r := range authCtx.Roles {
		if Roles[r][perm] {
			return true
		}
	}
	return false
}
