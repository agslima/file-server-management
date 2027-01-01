package auth

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresACLInputValidationWithoutDatabase(t *testing.T) {
	if got, err := NewPostgresACLStore(nil).GetACLsForPaths(t.Context(), nil); got != nil || err != nil {
		t.Fatalf("empty lookup needs no database: %v, %v", got, err)
	}
	pool, err := pgxpool.New(t.Context(), "postgres://fixture@127.0.0.1:1/fixture?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	// Validation precedes database access even when the pool is unavailable.
	if err := NewPostgresACLStore(pool).SetACL(t.Context(), ACL{}); err == nil || err.Error() != "ACL permissions must be an object" {
		t.Fatalf("nil permissions error=%v", err)
	}
}

func TestPostgresACLBatchPreservesExplicitDenials(t *testing.T) {
	pool := authTestPool(t)
	execAuthSQL(t, pool, "CREATE TEMP TABLE acl_entries(path text, principal_id text, permissions jsonb)")
	store := NewPostgresACLStore(pool)
	acls := []ACL{
		{Path: "/docs", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermRead: true, PermWrite: false}},
		{Path: "/docs/private", PrincipalID: "user:alice", Permissions: map[Permission]bool{}},
		{Path: "/unrelated", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermWrite: true}},
	}
	for _, acl := range acls {
		if err := store.SetACL(t.Context(), acl); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.GetACLsForPaths(t.Context(), []string{"/docs", "/docs/private", "/docs", "/missing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("batch results=%v, want two distinct matching rows", got)
	}
	want := map[string]ACL{acls[0].Path: acls[0], acls[1].Path: acls[1]}
	for _, acl := range got {
		expected, ok := want[acl.Path]
		if !ok || acl.PrincipalID != expected.PrincipalID || acl.Permissions == nil || !maps.Equal(acl.Permissions, expected.Permissions) {
			t.Errorf("unexpected ACL: %+v", acl)
		}
		delete(want, acl.Path)
	}
	if len(want) != 0 {
		t.Fatalf("missing ACLs: %v", want)
	}
}

func TestPostgresACLDatabaseErrorsRemainWrapped(t *testing.T) {
	pool := authTestPool(t)
	store := NewPostgresACLStore(pool)
	execAuthSQL(t, pool, `CREATE TEMP TABLE acl_entries(path text, principal_id text CHECK (principal_id <> 'rejected'), permissions jsonb)`)
	err := store.SetACL(t.Context(), ACL{Path: "/docs", PrincipalID: "rejected", Permissions: map[Permission]bool{PermRead: true}})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || !strings.HasPrefix(err.Error(), "insert acl:") {
		t.Fatalf("insert error=%v, want wrapped check violation", err)
	}
	if got, err := store.GetACLs(t.Context(), "/docs"); err != nil || len(got) != 0 {
		t.Fatalf("rejected ACL persisted: %v, %v", got, err)
	}
	execAuthSQL(t, pool, "DROP TABLE pg_temp.acl_entries")
	got, err := store.GetACLs(t.Context(), "/docs")
	// pgx can defer a server error until the result rows are consumed.
	if got != nil || !errors.As(err, &pgErr) || pgErr.Code != "42P01" || !strings.HasPrefix(err.Error(), "iterate ACLs:") {
		t.Fatalf("lookup=%v, error=%v; want wrapped undefined table", got, err)
	}
}

func TestPostgresACLCanceledContext(t *testing.T) {
	pool := authTestPool(t)
	execAuthSQL(t, pool, "CREATE TEMP TABLE acl_entries(path text, principal_id text, permissions jsonb)")
	store := NewPostgresACLStore(pool)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	acl := ACL{Path: "/docs", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermRead: true}}
	if err := store.SetACL(ctx, acl); !errors.Is(err, context.Canceled) {
		t.Fatalf("insert error=%v, want context.Canceled", err)
	}
	if got, err := store.GetACLs(ctx, "/docs"); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled query=%v, %v", got, err)
	}
	if got, err := store.GetACLs(t.Context(), "/docs"); err != nil || len(got) != 0 {
		t.Fatalf("canceled write persisted: %v, %v", got, err)
	}
}
