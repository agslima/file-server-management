package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresACLStore struct {
	pool *pgxpool.Pool
}

func NewPostgresACLStore(pool *pgxpool.Pool) *PostgresACLStore {
	return &PostgresACLStore{pool: pool}
}

func (s *PostgresACLStore) SetACL(acl ACL) error {
	if s.pool == nil {
		return errors.New("postgres ACL store not configured")
	}
	if acl.Permissions == nil {
		return errors.New("ACL permissions must be an object")
	}
	_, err := s.pool.Exec(context.Background(),
		`INSERT INTO acl_entries (path, principal_id, permissions) VALUES ($1,$2,$3::jsonb)`,
		acl.Path, acl.PrincipalID, acl.Permissions,
	)
	if err != nil {
		return fmt.Errorf("insert acl: %w", err)
	}
	return nil
}

// GetACLs preserves the single-path interface. Authorization uses
// GetACLsForPaths so a lookup failure cannot be mistaken for an empty policy.
func (s *PostgresACLStore) GetACLs(path string) []ACL {
	acls, err := s.GetACLsForPaths([]string{path})
	if err != nil {
		return nil
	}
	return acls
}

func (s *PostgresACLStore) GetACLsForPaths(paths []string) ([]ACL, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if s.pool == nil {
		return nil, errors.New("postgres ACL store not configured")
	}
	ctx := context.Background()
	rows, err := s.pool.Query(ctx,
		`SELECT path, principal_id, permissions FROM acl_entries WHERE path = ANY($1)`,
		paths,
	)
	if err != nil {
		return nil, fmt.Errorf("query acls: %w", err)
	}
	defer rows.Close()

	var out []ACL
	for rows.Next() {
		var acl ACL
		// Scan JSONB through pointers to distinguish null from an explicit deny.
		var permissions map[Permission]*bool
		if err := rows.Scan(&acl.Path, &acl.PrincipalID, &permissions); err != nil {
			return nil, fmt.Errorf("scan ACL: %w", err)
		}
		if permissions == nil {
			return nil, errors.New("ACL permissions must be an object")
		}
		acl.Permissions = make(map[Permission]bool, len(permissions))
		for perm, allowed := range permissions {
			if allowed == nil {
				return nil, errors.New("ACL permission must be boolean")
			}
			acl.Permissions[perm] = *allowed
		}
		out = append(out, acl)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate ACLs: %w", err)
	}
	return out, nil
}
