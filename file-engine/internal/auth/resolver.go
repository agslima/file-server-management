package auth

import (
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
	if clean == "" || !strings.HasPrefix(clean, "/") {
		clean = "/" + strings.TrimLeft(clean, "/")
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
	GetACLsForPaths(paths []string) ([]ACL, error)
}

// CanAccess applies explicit precedence:
// 1) User ACL on closest matching path (deny wins over allow)
// 2) Role ACL on closest matching path (deny wins over allow)
// 3) RBAC fallback
// 4) Deny by default (and fail-closed on store errors)
func CanAccess(ctx AuthContext, targetPath string, perm Permission, store ACLStore) bool {
	if store == nil {
		return false
	}

	paths := parentPaths(targetPath)
	byPath := make(map[string][]ACL, len(paths))

	if bs, ok := store.(ACLBatchStore); ok {
		acls, err := bs.GetACLsForPaths(paths)
		if err != nil {
			// Fail closed: do not fall back to RBAC if ACL lookup fails,
			// as an explicit deny ACL in the store would be bypassed.
			return false
		}
		for _, a := range acls {
			byPath[a.Path] = append(byPath[a.Path], a)
		}
	} else {
		for _, p := range paths {
			byPath[p] = store.GetACLs(p)
		}
	}

	if decision, decided := decideByACL(ctx, paths, perm, byPath); decided {
		return decision
	}

	return decideByRBAC(ctx, perm)
}

func decideByACL(ctx AuthContext, orderedPaths []string, perm Permission, byPath map[string][]ACL) (bool, bool) {
	for _, p := range orderedPaths {
		acls := byPath[p]
		if len(acls) == 0 {
			continue
		}

		// 1) Explicit user ACL precedence (deny overrides allow at this level)
		if decision, decided := findUserACLDecision(ctx, acls, perm); decided {
			return decision, true
		}

		// 2) Role ACL precedence (deny overrides allow at this level)
		if decision, decided := findRoleACLDecision(ctx, acls, perm); decided {
			return decision, true
		}
	}
	return false, false
}

// findUserACLDecision checks user ACLs at a single path level.
// Deny overrides allow if duplicate entries exist for the same user and permission.
func findUserACLDecision(ctx AuthContext, acls []ACL, perm Permission) (bool, bool) {
	if ctx.UserID == "" {
		return false, false
	}
	targetPrincipal := "user:" + ctx.UserID
	hasAllow := false

	for _, acl := range acls {
		if acl.PrincipalID != targetPrincipal {
			continue
		}
		if allow, ok := acl.Permissions[perm]; ok {
			if !allow {
				return false, true
			}
			hasAllow = true
		}
	}
	if hasAllow {
		return true, true
	}
	return false, false
}

// findRoleACLDecision checks role ACLs at a single path level.
// Deny overrides allow across all roles held by the caller.
func findRoleACLDecision(ctx AuthContext, acls []ACL, perm Permission) (bool, bool) {
	if len(ctx.Roles) == 0 {
		return false, false
	}

	roleSet := make(map[string]struct{}, len(ctx.Roles))
	for _, r := range ctx.Roles {
		if r != "" {
			roleSet["role:"+r] = struct{}{}
		}
	}
	if len(roleSet) == 0 {
		return false, false
	}

	hasRoleAllow := false
	for _, acl := range acls {
		if _, matched := roleSet[acl.PrincipalID]; !matched {
			continue
		}
		if allow, ok := acl.Permissions[perm]; ok {
			if !allow {
				return false, true
			}
			hasRoleAllow = true
		}
	}
	if hasRoleAllow {
		return true, true
	}
	return false, false
}

func decideByRBAC(ctx AuthContext, perm Permission) bool {
	for _, r := range ctx.Roles {
		if Roles[r][perm] {
			return true
		}
	}
	return false
}
