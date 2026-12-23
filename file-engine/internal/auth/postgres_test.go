package auth

import (
	"maps"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Each pool uses one session and can only resolve test tables in pg_temp.
func authTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("FILEENGINE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set FILEENGINE_TEST_POSTGRES_DSN to run PostgreSQL auth tests")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test PostgreSQL configuration")
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp"
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Close waits for all rows to be released. Report a leak before the
		// entire test process times out if a query returns without closing them.
		closed := make(chan struct{})
		go func() {
			pool.Close()
			close(closed)
		}()
		select {
		case <-closed:
		case <-time.After(3 * time.Second):
			t.Errorf("PostgreSQL pool failed to close, %d connections still acquired", pool.Stat().AcquiredConns())
		}
	})
	return pool
}

func execAuthSQL(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresACLStore(t *testing.T) {
	pool := authTestPool(t)
	store := NewPostgresACLStore(pool)
	execAuthSQL(t, pool, "CREATE TEMP TABLE acl_entries(path text, principal_id text, permissions jsonb)")
	if err := store.SetACL(t.Context(), ACL{Path: "/docs", PrincipalID: "user:alice"}); err == nil {
		t.Fatal("nil permissions must not be persisted as JSON null")
	}
	acl := ACL{Path: "/docs", PrincipalID: "user:alice", Permissions: map[Permission]bool{PermRead: true, PermWrite: false}}
	if err := store.SetACL(t.Context(), acl); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetACLs(t.Context(), acl.Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != acl.Path || got[0].PrincipalID != acl.PrincipalID || !maps.Equal(got[0].Permissions, acl.Permissions) {
		t.Fatalf("unexpected ACL round trip: %v", got)
	}
	if got, err := store.GetACLs(t.Context(), "/other"); err != nil || len(got) != 0 {
		t.Fatalf("unrelated ACL lookup: %v, %v", got, err)
	}
	if got, err := store.GetACLsForPaths(t.Context(), nil); err != nil || got != nil {
		t.Fatalf("empty lookup returned %v, %v", got, err)
	}
}

func TestPostgresACLNilPool(t *testing.T) {
	store := NewPostgresACLStore(nil)
	if err := store.SetACL(t.Context(), ACL{Permissions: map[Permission]bool{}}); err == nil {
		t.Fatal("missing pool must reject writes")
	}
	checkACLFailure(t, store)
}

func TestPostgresACLInvalidPermissions(t *testing.T) {
	pool := authTestPool(t)
	store := NewPostgresACLStore(pool)
	execAuthSQL(t, pool, "CREATE TEMP TABLE acl_entries(path text, principal_id text, permissions jsonb)")
	for _, data := range []string{"null", "[]", `{"write":null}`, `{"read":"bad","write":false}`} {
		t.Run(data, func(t *testing.T) {
			execAuthSQL(t, pool, "TRUNCATE pg_temp.acl_entries")
			execAuthSQL(t, pool, "INSERT INTO pg_temp.acl_entries VALUES ('/docs','user:alice',$1::jsonb)", data)
			checkACLFailure(t, store)
		})
	}
}

func TestPostgresACLRejectsIncompleteResults(t *testing.T) {
	for _, tc := range []struct{ name, query string }{
		{"scan error", `SELECT '/docs' AS path, NULL::text AS principal_id, '{}'::jsonb AS permissions`},
		{"iteration error", `SELECT '/docs' AS path, 'user:alice' AS principal_id,
			jsonb_build_object('write', 1/(2-i) > 0) AS permissions FROM generate_series(1,2) i`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := authTestPool(t)
			execAuthSQL(t, pool, "CREATE TEMP VIEW acl_entries AS "+tc.query)
			checkACLFailure(t, NewPostgresACLStore(pool))
		})
	}
}

func checkACLFailure(t *testing.T, store *PostgresACLStore) {
	t.Helper()
	if rows, err := store.GetACLsForPaths(t.Context(), []string{"/docs"}); err == nil || rows != nil {
		t.Errorf("expected an error without partial ACLs, got %v, %v", rows, err)
	}
	if rows, err := store.GetACLs(t.Context(), "/docs"); err == nil || rows != nil {
		t.Errorf("expected single-path lookup failure without ACLs, got %v, %v", rows, err)
	}
	if CanAccess(t.Context(), AuthContext{UserID: "alice", Roles: []string{"admin"}}, "/docs", PermWrite, store) {
		t.Error("incomplete ACL lookup allowed write via ACL or RBAC")
	}
}

func TestPostgresTenantMembership(t *testing.T) {
	pool := authTestPool(t)
	execAuthSQL(t, pool, `CREATE TEMP TABLE user_tenants(user_id text, tenant_id text);
		INSERT INTO user_tenants VALUES ('alice','beta'),('bob','gamma'),('alice','acme')`)
	r := NewPostgresTenantResolver(pool)
	ctx := t.Context()
	if got, err := r.ResolveTenants(ctx, "alice"); err != nil || !slices.Equal(got, []string{"acme", "beta"}) {
		t.Fatalf("unexpected memberships: %v, %v", got, err)
	}
	if got, err := r.ResolveTenants(ctx, "unknown"); err != nil || got != nil {
		t.Fatalf("unknown user: %v, %v", got, err)
	}
	for tenant, want := range map[string]bool{"acme": true, "gamma": false, "unknown": false} {
		if got, err := r.UserHasTenant(ctx, "alice", tenant); err != nil || got != want {
			t.Errorf("membership for %s: got %v, %v, want %v", tenant, got, err, want)
		}
	}
	execAuthSQL(t, pool, "INSERT INTO user_tenants VALUES ('alice',NULL)")
	if got, err := r.ResolveTenants(ctx, "alice"); err == nil || got != nil {
		t.Fatalf("invalid tenant row returned partial membership: %v, %v", got, err)
	}
}

func TestPostgresTenantIterationFailure(t *testing.T) {
	pool := authTestPool(t)
	execAuthSQL(t, pool, `CREATE TEMP VIEW user_tenants AS
		SELECT 'alice' AS user_id, (1/(2-i))::text AS tenant_id FROM generate_series(1,2) i`)
	if got, err := NewPostgresTenantResolver(pool).ResolveTenants(t.Context(), "alice"); err == nil || got != nil {
		t.Fatalf("expected iteration error without memberships, got %v, %v", got, err)
	}
}

func TestPostgresClosedPool(t *testing.T) {
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, "postgres://localhost/test?pool_min_conns=0")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	store := NewPostgresACLStore(pool)
	if err := store.SetACL(t.Context(), ACL{Permissions: map[Permission]bool{PermRead: true}}); err == nil {
		t.Fatal("insert on closed pool must fail")
	}
	checkACLFailure(t, store)
	r := NewPostgresTenantResolver(pool)
	if got, err := r.ResolveTenants(ctx, "alice"); err == nil || got != nil {
		t.Fatalf("failed membership lookup: %v, %v", got, err)
	}
	if ok, err := r.UserHasTenant(ctx, "alice", "acme"); err == nil || ok {
		t.Fatalf("failed membership query: %v, %v", ok, err)
	}
}
