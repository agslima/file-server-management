package integration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
)

func newAuthorizationTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if os.Getenv("FILEENGINE_TEST_POSTGRES_DSN") == "" {
		t.Skip("set FILEENGINE_TEST_POSTGRES_DSN to run PostgreSQL authorization tests")
	}
	cfg, err := pgxpool.ParseConfig(testPostgresDSN())
	if err != nil {
		t.Fatal("invalid test PostgreSQL configuration")
	}
	// Run the real migrations in this session's temporary schema only.
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp"
	ctx := t.Context()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for _, name := range []string{"0001_create_acl_entries.sql", "0002_create_tenant_identity_tables.sql"} {
		sql, err := os.ReadFile(filepath.Join("..", "..", "db", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(sql)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO pg_temp.users(id) VALUES ('alice');
		INSERT INTO pg_temp.tenants(id,name) VALUES ('acme','Acme'),('beta','Beta');
		INSERT INTO pg_temp.user_tenants(user_id,tenant_id) VALUES ('alice','acme')`); err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestPostgresAuthorizationCanceled(t *testing.T) {
	store := auth.NewPostgresACLStore(newAuthorizationTestPool(t))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	acl := auth.ACL{Path: "/tenants/acme", PrincipalID: "user:alice", Permissions: map[auth.Permission]bool{auth.PermWrite: true}}
	if err := store.SetACL(ctx, acl); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled insert returned %v", err)
	}
	if _, err := store.GetACLs(ctx, acl.Path); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled lookup returned %v", err)
	}
	caller := auth.AuthContext{UserID: "alice", Roles: []string{"admin"}}
	if auth.CanAccess(ctx, caller, acl.Path, auth.PermWrite, store) {
		t.Fatal("canceled batch lookup must deny admin access")
	}
}

func TestPostgresAuthorization(t *testing.T) {
	pool := newAuthorizationTestPool(t)
	ctx := t.Context()
	tenants := auth.NewPostgresTenantResolver(pool)
	for tenant, want := range map[string]bool{"acme": true, "beta": false} {
		if got, err := tenants.UserHasTenant(ctx, "alice", tenant); err != nil || got != want {
			t.Fatalf("membership in %s: %v, %v", tenant, got, err)
		}
	}

	store := auth.NewPostgresACLStore(pool)
	caller := auth.AuthContext{UserID: "alice", Roles: []string{"admin"}}
	const parent = "/tenants/acme"
	const target = parent + "/docs"
	if !auth.CanAccess(ctx, caller, target, auth.PermWrite, store) {
		t.Fatal("empty ACLs should permit admin fallback")
	}
	if err := store.SetACL(ctx, auth.ACL{Path: parent, PrincipalID: "user:alice", Permissions: map[auth.Permission]bool{auth.PermWrite: false}}); err != nil {
		t.Fatal(err)
	}
	if auth.CanAccess(ctx, caller, target, auth.PermWrite, store) {
		t.Fatal("inherited deny must override admin fallback")
	}
	if _, err := pool.Exec(ctx, `UPDATE pg_temp.acl_entries SET permissions='{"write":false,"read":"invalid"}'`); err != nil {
		t.Fatal(err)
	}
	if auth.CanAccess(ctx, caller, target, auth.PermWrite, store) {
		t.Fatal("malformed parent permissions must not erase a deny and allow admin fallback")
	}
}
