package auth

import "path/filepath"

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

func parentPaths(path string) []string {
	// An empty path is invalid input; treat it as the root so the walk
	// terminates instead of looping (filepath.Dir("") == "." and
	// filepath.Dir(".") == "." would otherwise spin forever).
	if path == "" {
		path = "/"
	}
	var paths []string
	for {
		paths = append(paths, path)
		if path == "/" {
			break
		}
		path = filepath.Dir(path)
	}
	return paths
}

type ACLBatchStore interface {
	ACLStore
	GetACLsForPaths(paths []string) ([]ACL, error)
}

// CanAccess applies explicit precedence:
// 1) User ACL on closest matching path (allow/deny)
// 2) Role ACL on closest matching path (deny wins over allow)
// 3) RBAC fallback
// 4) Deny by default
func CanAccess(ctx AuthContext, path string, perm Permission, store ACLStore) bool {
	paths := parentPaths(path)

	if bs, ok := store.(ACLBatchStore); ok {
		acls, err := bs.GetACLsForPaths(paths)
		if err == nil {
			byPath := map[string][]ACL{}
			for _, a := range acls {
				byPath[a.Path] = append(byPath[a.Path], a)
			}
			if decision, decided := decideByACL(ctx, paths, perm, byPath); decided {
				return decision
			}
			return decideByRBAC(ctx, perm)
		}
	}

	byPath := map[string][]ACL{}
	for _, p := range paths {
		byPath[p] = store.GetACLs(p)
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

		// 1) explicit user ACL precedence
		if decision, decided := findUserACLDecision(ctx, acls, perm); decided {
			return decision, true
		}

		// 2) role ACL precedence (deny overrides allow at this level)
		hasRoleAllow, denied := findRoleACLDecision(ctx, acls, perm)
		if denied {
			return false, true
		}
		if hasRoleAllow {
			return true, true
		}
	}
	return false, false
}

// findUserACLDecision returns the explicit user ACL decision if one exists.
func findUserACLDecision(ctx AuthContext, acls []ACL, perm Permission) (bool, bool) {
	for _, acl := range acls {
		if acl.PrincipalID != "user:"+ctx.UserID {
			continue
		}
		if allow, ok := acl.Permissions[perm]; ok {
			return allow, true
		}
	}
	return false, false
}

// findRoleACLDecision checks role ACLs. Deny overrides allow at this level.
// Returns (hasRoleAllow, denied).
func findRoleACLDecision(ctx AuthContext, acls []ACL, perm Permission) (hasRoleAllow bool, denied bool) {
	for _, acl := range acls {
		for _, r := range ctx.Roles {
			if acl.PrincipalID != "role:"+r {
				continue
			}
			if allow, ok := acl.Permissions[perm]; ok {
				if !allow {
					return false, true
				}
				hasRoleAllow = true
			}
		}
	}
	return hasRoleAllow, false
}

func decideByRBAC(ctx AuthContext, perm Permission) bool {
	for _, r := range ctx.Roles {
		if Roles[r][perm] {
			return true
		}
	}
	return false
}
