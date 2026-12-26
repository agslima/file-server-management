package integration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/uploadrecovery"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/identity"
)

// A private schema lets independent sessions see the same rows without touching
// the shared audit fixtures. The ledger supplies the DSN and rejects skips.
func recoveryFixture(t *testing.T, ctx context.Context) (func() *pgxpool.Pool, string) {
	t.Helper()
	dsn := os.Getenv("FILEENGINE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set FILEENGINE_TEST_POSTGRES_DSN for recovery integration")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid PostgreSQL test DSN")
	}
	admin, err := pgxpool.NewWithConfig(ctx, cfg.Copy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	var schema string
	if err := admin.QueryRow(ctx, "SELECT 'recovery_' || replace(gen_random_uuid()::text, '-', '')").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	name := pgx.Identifier{schema}.Sanitize()
	recoveryExec(t, ctx, admin, "CREATE SCHEMA "+name)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		recoveryExec(t, cleanup, admin, "DROP SCHEMA "+name+" CASCADE")
	})
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	connect := func() *pgxpool.Pool {
		t.Helper()
		pool, err := pgxpool.NewWithConfig(ctx, cfg.Copy())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		return pool
	}
	migration := func(file string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", "db", "migrations", file))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	setup := connect()
	recoveryExec(t, ctx, setup, migration("0002_create_tenant_identity_tables.sql"))
	recoveryExec(t, ctx, setup, migration("0003_create_audit_events.sql"))
	recoveryExec(t, ctx, setup, "INSERT INTO tenants(id, name) VALUES ('acme','A'), ('beta','B')")
	sql := migration("0005_upload_recovery.sql")
	recoveryExec(t, ctx, setup, "CREATE TABLE upload_versions (wrong_column text)")
	if _, err := setup.Exec(ctx, sql); err == nil {
		t.Fatal("accepted conflicting schema")
	}
	recoveryExec(t, ctx, setup, "DROP TABLE upload_versions")
	recoveryExec(t, ctx, setup, sql)
	setup.Close()
	return connect, sql
}

func recoveryExec(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

func recoveryReject(t *testing.T, ctx context.Context, pool *pgxpool.Pool, code, query string, args ...any) {
	t.Helper()
	_, err := pool.Exec(ctx, query, args...)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("expected SQLSTATE %s, got %v", code, err)
	}
}

func TestUploadRecoveryPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	connect, migration := recoveryFixture(t, ctx)
	first := connect()
	a := uploadrecovery.New(first)
	intent := ports.UploadIntent{
		TenantID: "acme", ActorID: "uploader", OperationID: "operation-1",
		Destination: "/tenants/acme/docs/test.bin", StorageNamespace: "local-test", PolicyRevision: "p1",
	}
	digest := strings.Repeat("a", 64)
	failure := ports.ScanFailure{Attempts: 3, ErrorCode: "timeout"}
	v, err := a.BeginUpload(ctx, intent)
	if err != nil || v.UploadIntent != intent || v.StagePath != "/quarantine/acme/"+v.VersionID || v.SealedAt != nil {
		t.Fatalf("intent: %+v, %v", v, err)
	}
	if _, err := a.Quarantine(ctx, "acme", v.VersionID, digest, failure); !errors.Is(err, ports.ErrRecoveryMissing) {
		t.Fatalf("unsealed quarantine: %v", err)
	}
	if err := a.Seal(ctx, "acme", v.VersionID, 42, digest); err != nil {
		t.Fatal(err)
	}

	t.Run("identity", func(t *testing.T) {
		checkRecoveryIdentity(t, ctx, first, v, digest, failure)
	})

	t.Run("audit rollback", func(t *testing.T) {
		checkQuarantineRollback(t, ctx, first, v.VersionID, digest, failure)
	})

	second := connect()
	b := uploadrecovery.New(second)
	original := recordConcurrentFailure(t, ctx, a, b, v.VersionID, digest, failure)
	if original.Version.UploadIntent != intent || original.Version.StagePath != v.StagePath ||
		original.Version.VersionID != v.VersionID || original.Version.SealedAt == nil ||
		original.Version.SizeBytes != 42 || original.Version.SHA256 != digest || original.ScanFailure != failure ||
		!strings.HasPrefix(original.ID, "scan-dlq-") || original.ResolvedAt != nil {
		t.Fatalf("incorrect recovery tuple: %+v", original)
	}
	first.Close()
	second.Close()
	third := connect()
	recoveryExec(t, ctx, third, migration)

	t.Run("reconnect and tenant isolation", func(t *testing.T) {
		checkRecoveryReplay(t, ctx, third, original)
		checkRecoveryIsolation(t, ctx, third, original)
	})

	t.Run("resolution survives replay", func(t *testing.T) {
		checkResolutionCommit(t, ctx, third, original.ID)
		third.Close()
		checkResolutionReplay(t, ctx, connect(), original)
	})
}

func checkRecoveryIdentity(t *testing.T, ctx context.Context, pool *pgxpool.Pool, v ports.UploadVersion, digest string, failure ports.ScanFailure) {
	t.Helper()
	wrongDigest := strings.Repeat("b", 64)
	store := uploadrecovery.New(pool)
	other := v.UploadIntent
	other.Destination = "/tenants/acme/other/test.bin"
	if _, err := store.BeginUpload(ctx, other); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("retargeted operation: %v", err)
	}
	for _, target := range []string{"/tenants/beta/x", "/tenants/acme/../x", "/tenants/acme//x"} {
		other.Destination = target
		if _, err := store.BeginUpload(ctx, other); !errors.Is(err, ports.ErrRecoveryInvalid) {
			t.Fatalf("accepted target %q: %v", target, err)
		}
	}
	if err := store.Seal(ctx, "acme", v.VersionID, 42, digest); err != nil {
		t.Fatal(err)
	}
	if err := store.Seal(ctx, "acme", v.VersionID, 43, digest); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("replaced seal: %v", err)
	}
	if _, err := store.Quarantine(ctx, "acme", v.VersionID, wrongDigest, failure); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("wrong checksum before quarantine: %v", err)
	}
	if _, err := store.Quarantine(ctx, "beta", v.VersionID, wrongDigest, failure); !errors.Is(err, ports.ErrRecoveryMissing) {
		t.Fatalf("other tenant's sealed version: %v", err)
	}
	if _, err := store.Quarantine(ctx, "acme", "00000000-0000-0000-0000-000000000000", wrongDigest, failure); !errors.Is(err, ports.ErrRecoveryMissing) {
		t.Fatalf("absent version: %v", err)
	}
	recoveryReject(t, ctx, pool, "23514", "UPDATE upload_versions SET destination='/tenants/acme/other'")
	recoveryReject(t, ctx, pool, "23503", `INSERT INTO scan_dlq_entries
			(tenant_id, version_id, sha256, attempts, error_code)
			SELECT 'beta', version_id, sha256, 1, 'timeout' FROM upload_versions`)
}

func checkQuarantineRollback(t *testing.T, ctx context.Context, pool *pgxpool.Pool, versionID, digest string, failure ports.ScanFailure) {
	t.Helper()
	store := uploadrecovery.New(pool)
	recoveryExec(t, ctx, pool, "ALTER TABLE audit_events ADD CONSTRAINT inject_failure CHECK (event_type <> 'upload.quarantined')")
	if _, err := store.Quarantine(ctx, "acme", versionID, digest, failure); err == nil {
		t.Fatal("acknowledged unaudited quarantine")
	}
	recoveryExec(t, ctx, pool, "ALTER TABLE audit_events DROP CONSTRAINT inject_failure")
	entries, err := store.ListOpen(ctx, "acme", 10)
	if err != nil || len(entries) != 0 {
		t.Fatalf("partial DLQ after rollback: %+v, %v", entries, err)
	}
}

func checkRecoveryReplay(t *testing.T, ctx context.Context, pool *pgxpool.Pool, original ports.RecoveryEntry) {
	t.Helper()
	wrongDigest := strings.Repeat("b", 64)
	v := original.Version
	store := uploadrecovery.New(pool)
	replay, err := store.BeginUpload(ctx, v.UploadIntent)
	if err != nil || !reflect.DeepEqual(replay, original.Version) {
		t.Fatalf("reopened intent: %+v, %v", replay, err)
	}
	if _, err := store.Quarantine(ctx, "acme", v.VersionID, wrongDigest, original.ScanFailure); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("wrong checksum after quarantine: %v", err)
	}
	conflict := original.ScanFailure
	conflict.Attempts++
	if _, err := store.Quarantine(ctx, "acme", v.VersionID, v.SHA256, conflict); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("conflicting failure replay: %v", err)
	}
	got, err := store.Lookup(ctx, "acme", original.ID)
	if err != nil || !reflect.DeepEqual(got, original) {
		t.Fatalf("reopened entry: %+v, %v", got, err)
	}
}

func checkRecoveryIsolation(t *testing.T, ctx context.Context, pool *pgxpool.Pool, original ports.RecoveryEntry) {
	t.Helper()
	digest := original.Version.SHA256
	store := uploadrecovery.New(pool)
	if _, err := store.Lookup(ctx, "beta", original.ID); !errors.Is(err, ports.ErrRecoveryMissing) {
		t.Fatalf("foreign lookup: %v", err)
	}
	if err := store.Resolve(ctx, "beta", original.ID, "other"); !errors.Is(err, ports.ErrRecoveryMissing) {
		t.Fatalf("foreign resolution: %v", err)
	}
	if _, err := store.Lookup(ctx, "acme", "scan-dlq-1"); !errors.Is(err, ports.ErrRecoveryInvalid) {
		t.Fatalf("accepted numeric ID: %v", err)
	}
	other := original.Version.UploadIntent
	other.TenantID, other.Destination = "beta", "/tenants/beta/other/test.bin"
	newVersion, err := store.BeginUpload(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Seal(ctx, "beta", newVersion.VersionID, 42, digest); err != nil {
		t.Fatal(err)
	}
	next, err := store.Quarantine(ctx, "beta", newVersion.VersionID, digest, original.ScanFailure)
	if err != nil || next.ID == original.ID || next.Version.StagePath == original.Version.StagePath {
		t.Fatalf("ID reused: %+v, %v", next, err)
	}
	entries, err := store.ListOpen(ctx, "acme", 10)
	if err != nil || len(entries) != 1 || entries[0].ID != original.ID {
		t.Fatalf("tenant list: %+v, %v", entries, err)
	}
	recoveryReject(t, ctx, pool, "23514", "UPDATE scan_dlq_entries SET id=gen_random_uuid()")
	recoveryReject(t, ctx, pool, "23514", "DELETE FROM scan_dlq_entries")
}

func checkResolutionCommit(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id string) {
	t.Helper()
	store := uploadrecovery.New(pool)
	recoveryExec(t, ctx, pool, "ALTER TABLE audit_events ADD CONSTRAINT fail_resolve CHECK (event_type <> 'upload.dlq_resolved')")
	if err := store.Resolve(ctx, "acme", id, "ops"); err == nil {
		t.Fatal("acknowledged unaudited resolution")
	}
	recoveryExec(t, ctx, pool, "ALTER TABLE audit_events DROP CONSTRAINT fail_resolve")
	if entry, err := store.Lookup(ctx, "acme", id); err != nil || entry.ResolvedAt != nil {
		t.Fatalf("partial resolution: %+v, %v", entry, err)
	}
	if err := store.Resolve(ctx, "acme", id, "ops"); err != nil {
		t.Fatal(err)
	}
}

func checkResolutionReplay(t *testing.T, ctx context.Context, pool *pgxpool.Pool, original ports.RecoveryEntry) {
	t.Helper()
	store := uploadrecovery.New(pool)
	if err := store.Resolve(ctx, "acme", original.ID, "ops"); err != nil {
		t.Fatal(err)
	}
	got, err := store.Quarantine(ctx, "acme", original.Version.VersionID, original.Version.SHA256, original.ScanFailure)
	if err != nil || got.ID != original.ID || got.ResolvedAt == nil || got.ResolvedBy != "ops" {
		t.Fatalf("replayed resolution: %+v, %v", got, err)
	}
	entries, err := store.ListOpen(ctx, "acme", 10)
	if err != nil || len(entries) != 0 {
		t.Fatalf("resolved entry still open: %+v, %v", entries, err)
	}
	var count int
	err = pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE correlation_id = $1
			AND metadata->>'tenant_id' = 'acme' AND metadata->>'dlq_id' = $2
			AND ((event_type = 'upload.quarantined' AND metadata->>'actor_id' = 'uploader')
			OR (event_type = 'upload.dlq_resolved' AND metadata->>'actor_id' = 'ops'))`,
		original.Version.OperationID, original.ID).Scan(&count)
	if err != nil || count != 2 {
		t.Fatalf("expected two attributed DLQ events, got %d: %v", count, err)
	}
	t.Run("access review", func(t *testing.T) {
		checkRecoveryAccessReview(t, ctx, pool, *got.ResolvedAt)
	})
}

func checkRecoveryAccessReview(t *testing.T, ctx context.Context, pool *pgxpool.Pool, resolvedAt time.Time) {
	t.Helper()
	recoveryExec(t, ctx, pool, `INSERT INTO users (id) VALUES ('ops'), ('uploader');
		INSERT INTO user_tenants (user_id, tenant_id) VALUES
		('ops', 'acme'), ('uploader', 'acme'), ('ops', 'beta')`)
	store := identity.NewStore(pool)
	checkRecoveryMemberships(t, ctx, store, "acme", 2, resolvedAt)
	checkRecoveryMemberships(t, ctx, store, "", 3, resolvedAt)

	// Backdate a real write so the later resolution must not supersede it.
	writtenAt := resolvedAt.Add(-time.Hour)
	recoveryExec(t, ctx, pool, `INSERT INTO audit_events (event_type, metadata, created_at)
		VALUES ('upload.completed', '{"tenant_id":"acme","actor_id":"ops"}', $1)`, writtenAt)
	rows, err := store.AccessReview(ctx, "acme")
	if err != nil || len(rows) != 2 || rows[0].UserID != "ops" {
		t.Fatalf("resolver membership: %+v, %v", rows, err)
	}
	if rows[0].LastWriteAt == nil || !rows[0].LastWriteAt.Equal(writtenAt) {
		t.Errorf("expected prior upload at %v, got %v", writtenAt, rows[0].LastWriteAt)
	}
}

func checkRecoveryMemberships(t *testing.T, ctx context.Context, store *identity.Store, filter string, want int, resolvedAt time.Time) {
	t.Helper()
	rows, err := store.AccessReview(ctx, filter)
	if err != nil || len(rows) != want {
		t.Fatalf("filter %q: memberships %+v, %v", filter, rows, err)
	}
	for _, row := range rows {
		if row.LastWriteAt != nil || row.LastReadAt != nil {
			t.Errorf("recovery counted as object activity: %+v", row)
		}
		if (row.TenantID == "acme") != (row.LastAccess != nil) {
			t.Errorf("incorrect tenant activity: %+v", row)
		}
		if row.TenantID == "acme" && row.UserID == "ops" && (row.LastAccess == nil || !row.LastAccess.Equal(resolvedAt)) {
			t.Errorf("resolution missing from last access: %+v", row)
		}
	}
}

func recordConcurrentFailure(t *testing.T, ctx context.Context, a, b *uploadrecovery.Store, version, digest string, failure ports.ScanFailure) ports.RecoveryEntry {
	t.Helper()
	type outcome struct {
		entry ports.RecoveryEntry
		err   error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	for _, store := range []*uploadrecovery.Store{a, b} {
		go func() {
			<-start
			e, err := store.Quarantine(ctx, "acme", version, digest, failure)
			results <- outcome{e, err}
		}()
	}
	close(start)
	x, y := <-results, <-results
	if x.err != nil || y.err != nil || !reflect.DeepEqual(x.entry, y.entry) {
		t.Fatalf("concurrent results: %+v, %+v", x, y)
	}
	return x.entry
}
