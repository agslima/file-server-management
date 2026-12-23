package auth

import "context"

type ACLStore interface {
	GetACLs(ctx context.Context, path string) ([]ACL, error)
	SetACL(ctx context.Context, acl ACL) error
}
