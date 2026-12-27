package integration

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/uploadrecovery"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
)

type operationFixture struct {
	ctx     context.Context
	pool    *pgxpool.Pool
	connect func() *pgxpool.Pool
	store   *uploadrecovery.Store
	a, b    *uploadrecovery.Coordinator
	policy  ports.CandidatePolicy
}

func TestRecoveryOperationsPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	connect, _ := recoveryFixture(t, ctx)
	pool := connect()
	migration, err := os.ReadFile("../../db/migrations/0006_recovery_operations.sql")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("restricted resolver upgrade", func(t *testing.T) {
		checkResolverUpgrade(t, ctx, string(migration))
	})
	recoveryExec(t, ctx, pool, string(migration))
	f := operationFixture{
		ctx: ctx, pool: pool, connect: connect, store: uploadrecovery.New(pool),
		a: uploadrecovery.NewCoordinator(pool), b: uploadrecovery.NewCoordinator(connect()),
		policy: ports.CandidatePolicy{RetainUntil: time.Unix(1, 0), ExpiresAt: time.Unix(2, 0)},
	}
	t.Run("exclusive owner and replay", f.ownership)
	recoveryExec(t, ctx, pool, string(migration))
	t.Run("deadline precision and invalid actions", f.precision)
	t.Run("competing actions", f.competing)
	t.Run("resolve versus retry", f.resolveRace)
	t.Run("published predecessor", f.predecessor)
	t.Run("resolution and attempt history", f.attempts)
	t.Run("non-retryable verdicts", f.terminal)
	t.Run("replacement and tombstones", f.replacement)
	t.Run("cleanup requires a decision", f.cleanup)
	t.Run("publication after cleanup claim", f.publishedDuringCleanup)
	t.Run("protected and uncertain versions", f.protected)
	t.Run("audit rollback", f.rollback)
	t.Run("unrelated paths progress", f.independent)
}

func (f operationFixture) stage(t *testing.T, path, operation string) ports.RecoveryEntry {
	t.Helper()
	v, err := f.store.BeginUpload(f.ctx, ports.UploadIntent{
		TenantID: "acme", ActorID: "uploader", OperationID: operation,
		Destination: "/tenants/acme/" + path, StorageNamespace: "private", PolicyRevision: "p1",
	})
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	if err := f.store.Seal(f.ctx, "acme", v.VersionID, 12, digest); err != nil {
		t.Fatal(err)
	}
	e, err := f.store.Quarantine(f.ctx, "acme", v.VersionID, digest, ports.ScanFailure{Attempts: 2, ErrorCode: "timeout"})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (f operationFixture) track(t *testing.T, path string) ports.RecoveryEntry {
	t.Helper()
	e := f.stage(t, path, path)
	if n, err := f.a.TrackCandidate(f.ctx, "acme", e.Version.VersionID, 0, f.policy); err != nil || n != 1 {
		t.Fatalf("track: %d, %v", n, err)
	}
	return e
}

func recoveryRequest(e ports.RecoveryEntry, action string) ports.RecoveryRequest {
	return ports.RecoveryRequest{
		TenantID: "acme", ActorID: "operator", Action: action, ReplayKey: e.ID,
		VersionID: e.Version.VersionID, Generation: 1,
	}
}

func (f operationFixture) claim(t *testing.T, e ports.RecoveryEntry, action string) ports.RecoveryOperation {
	t.Helper()
	op, err := f.a.Claim(f.ctx, recoveryRequest(e, action))
	if err != nil || op.ID == "" || op.Epoch <= 0 || (op.Outcome == "claimed") != op.Acquired {
		t.Fatalf("claim %s: %+v, %v", action, op, err)
	}
	return op
}

func (f operationFixture) deny(t *testing.T, e ports.RecoveryEntry, actions ...string) {
	t.Helper()
	for _, action := range actions {
		req := recoveryRequest(e, action)
		req.ReplayKey += "-competing"
		if _, err := f.b.Claim(f.ctx, req); !errors.Is(err, ports.ErrRecoveryConflict) {
			t.Fatalf("expected conflict for %s: %v", action, err)
		}
	}
}

func (f operationFixture) ownership(t *testing.T) {
	t.Helper()
	e := f.track(t, "owned")
	req := recoveryRequest(e, "retry")
	type result struct {
		op  ports.RecoveryOperation
		err error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for _, coordinator := range []*uploadrecovery.Coordinator{f.a, f.b} {
		go func() {
			<-start
			op, err := coordinator.Claim(f.ctx, req)
			results <- result{op, err}
		}()
	}
	close(start)
	x, y := <-results, <-results
	if x.err != nil || y.err != nil || x.op.ID != y.op.ID || x.op.Acquired == y.op.Acquired {
		t.Fatalf("expected exactly one owner: %+v %+v", x, y)
	}
	f.deny(t, e, "retry", "restore", "cleanup", "expire", "cancel")
	if err := f.store.Resolve(f.ctx, "acme", e.ID, "other"); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("resolved active owner: %v", err)
	}
	fresh := uploadrecovery.NewCoordinator(f.connect())
	replay, err := fresh.Claim(f.ctx, req)
	if err != nil || replay.ID != x.op.ID || replay.Acquired {
		t.Fatalf("reacquired after reconnect: %+v %v", replay, err)
	}
	if err := fresh.Finish(f.ctx, replay, "uncertain"); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("replay authorized completion: %v", err)
	}
	req.TenantID = "beta"
	if _, err := fresh.Claim(f.ctx, req); !errors.Is(err, ports.ErrRecoveryMissing) {
		t.Fatalf("cross-tenant claim: %v", err)
	}
}

func (f operationFixture) attempts(t *testing.T) {
	t.Helper()
	e := f.track(t, "attempts")
	op := f.claim(t, e, "retry")
	if err := f.a.RecordAttempt(f.ctx, op, 2, "error"); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("accepted gap: %v", err)
	}
	for _, coordinator := range []*uploadrecovery.Coordinator{f.a, f.b} {
		if err := coordinator.RecordAttempt(f.ctx, op, 1, "timeout"); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.b.RecordAttempt(f.ctx, op, 1, "clean"); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("rewrote verdict: %v", err)
	}
	if err := f.a.Finish(f.ctx, op, "scanned"); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("accepted timeout: %v", err)
	}
	if err := f.a.Finish(f.ctx, op, "blocked"); err != nil {
		t.Fatal(err)
	}
	replayed, err := f.b.Claim(f.ctx, op.RecoveryRequest)
	if err != nil || replayed.Outcome != "blocked" || replayed.Acquired {
		t.Fatalf("lost result: %+v %v", replayed, err)
	}
	if err := f.store.Resolve(f.ctx, "acme", e.ID, "operator"); err != nil {
		t.Fatal(err)
	}
	f.deny(t, e, "retry", "cleanup")
	restore := f.claim(t, e, "restore")
	if restore.Epoch <= op.Epoch {
		t.Fatal("epoch did not advance")
	}
	stale := restore
	stale.Epoch = op.Epoch
	if err := f.b.RecordAttempt(f.ctx, stale, 1, "clean"); err == nil {
		t.Fatal("stale owner recorded a verdict")
	}
	if err := f.a.RecordAttempt(f.ctx, restore, 1, "clean"); err != nil {
		t.Fatal(err)
	}
	if err := f.a.Finish(f.ctx, restore, "scanned"); err != nil {
		t.Fatal(err)
	}
	recoveryReject(t, f.ctx, f.pool, "23514", "DELETE FROM recovery_attempts")
	recoveryReject(t, f.ctx, f.pool, "23514", "UPDATE recovery_operations SET actor_id='other'")
}

func (f operationFixture) replacement(t *testing.T) {
	t.Helper()
	first := f.track(t, "replace")
	next := f.stage(t, "replace", "replacement")
	if n, err := f.b.TrackCandidate(f.ctx, "acme", next.Version.VersionID, 1, f.policy); err != nil || n != 2 {
		t.Fatalf("replacement: %d %v", n, err)
	}
	f.deny(t, first, "retry", "restore", "cleanup")
	if _, err := f.b.TrackCandidate(f.ctx, "acme", first.Version.VersionID, 0, f.policy); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("stale install: %v", err)
	}
	f.claim(t, first, "cancel")
	f.claim(t, first, "cleanup")
	req := recoveryRequest(next, "cancel")
	req.Generation = 2
	if _, err := f.a.Claim(f.ctx, req); err != nil {
		t.Fatal(err)
	}
	path, err := f.b.PathState(f.ctx, "acme", first.Version.Destination)
	if err != nil || !path.Tombstone || path.Generation != 3 || path.CandidateVersion != "" {
		t.Fatalf("lost tombstone: %+v %v", path, err)
	}
	if _, err := f.b.TrackCandidate(f.ctx, "acme", next.Version.VersionID, 1, f.policy); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("resurrected old generation: %v", err)
	}
}

func (f operationFixture) cleanup(t *testing.T) {
	t.Helper()
	e := f.track(t, "expired")
	f.deny(t, e, "cleanup")
	f.claim(t, e, "expire")
	f.deny(t, e, "restore", "retry")
	op := f.claim(t, e, "cleanup")
	f.deny(t, e, "cleanup")
	if err := f.b.Finish(f.ctx, op, "removed"); err != nil {
		t.Fatal(err)
	}
	f.deny(t, e, "cleanup")
	other := f.track(t, "different")
	req := recoveryRequest(other, "cleanup")
	req.ReplayKey = op.ReplayKey
	if _, err := f.a.Claim(f.ctx, req); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("accepted key reuse across destinations: %v", err)
	}
}

func (f operationFixture) publishedDuringCleanup(t *testing.T) {
	t.Helper()
	e := f.track(t, "published-during-cleanup")
	f.claim(t, e, "expire")
	op := f.claim(t, e, "cleanup")
	recoveryExec(t, f.ctx, f.pool, `UPDATE recovery_paths SET published_version=$1::text::uuid, tombstone=false
		WHERE tenant_id=$2 AND destination=$3`, op.VersionID, op.TenantID, e.Version.Destination)
	if err := f.b.Finish(f.ctx, op, "removed"); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("expected conflict for published version, got %v", err)
	}
	var unchanged bool
	err := f.pool.QueryRow(f.ctx, `SELECT c.state='expired' AND o.outcome='claimed' AND o.owns_version
		AND p.published_version=c.version_id
		FROM recovery_operations o JOIN recovery_candidates c USING (tenant_id,version_id)
		JOIN recovery_paths p ON p.tenant_id=c.tenant_id AND p.destination=c.destination
		WHERE o.id=$1::text::uuid`, op.ID).Scan(&unchanged)
	if err != nil || !unchanged {
		t.Fatalf("publication or cleanup state changed after conflict: %v", err)
	}
}

func (f operationFixture) protected(t *testing.T) {
	t.Helper()
	future := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	held := f
	held.policy.LegalHold = true
	held.deny(t, held.track(t, "held"), "expire", "cancel", "cleanup")
	retained := f
	retained.policy.RetainUntil = future
	retained.deny(t, retained.track(t, "retained"), "expire", "cancel", "cleanup")
	f.policy.ExpiresAt = future
	e := f.track(t, "pending")
	f.deny(t, e, "expire", "cleanup")
	op := f.claim(t, e, "retry")
	if err := f.a.Finish(f.ctx, op, "uncertain"); err != nil {
		t.Fatal(err)
	}
	f.deny(t, e, "retry", "restore", "cancel", "cleanup")
	next := f.stage(t, "pending", "pending-replace")
	if _, err := f.b.TrackCandidate(f.ctx, "acme", next.Version.VersionID, 1, f.policy); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("replaced uncertain owner: %v", err)
	}
}

func (f operationFixture) rollback(t *testing.T) {
	t.Helper()
	e := f.track(t, "rollback")
	recoveryExec(t, f.ctx, f.pool, `ALTER TABLE audit_events ADD CONSTRAINT reject_operation
		CHECK (event_type <> 'recovery.operation') NOT VALID`)
	if _, err := f.a.Claim(f.ctx, recoveryRequest(e, "cancel")); err == nil {
		t.Fatal("acknowledged missing audit")
	}
	recoveryExec(t, f.ctx, f.pool, "ALTER TABLE audit_events DROP CONSTRAINT reject_operation")
	got, err := f.store.Lookup(f.ctx, "acme", e.ID)
	if err != nil || got.ResolvedAt != nil {
		t.Fatalf("leaked resolution: %+v %v", got, err)
	}
	op := f.claim(t, e, "retry")
	if op.Epoch != 1 {
		t.Fatal("rolled-back epoch leaked")
	}
}

func (f operationFixture) independent(t *testing.T) {
	t.Helper()
	e := f.track(t, "free")
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, "SELECT 1 FROM recovery_paths WHERE destination='/tenants/acme/owned' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	if _, err := f.b.Claim(ctx, recoveryRequest(e, "retry")); err != nil {
		t.Fatal(err)
	}
}

func (f operationFixture) terminal(t *testing.T) {
	t.Helper()
	for _, verdict := range []string{"infected", "unknown"} {
		e := f.track(t, verdict)
		op := f.claim(t, e, "restore")
		if err := f.a.RecordAttempt(f.ctx, op, 1, "error"); err != nil {
			t.Fatal(err)
		}
		if err := f.b.RecordAttempt(f.ctx, op, 2, verdict); err != nil {
			t.Fatal(err)
		}
		if err := f.a.RecordAttempt(f.ctx, op, 3, "clean"); !errors.Is(err, ports.ErrRecoveryConflict) {
			t.Fatalf("accepted clean after %s: %v", verdict, err)
		}
		if err := f.a.Finish(f.ctx, op, "scanned"); !errors.Is(err, ports.ErrRecoveryConflict) {
			t.Fatalf("accepted %s: %v", verdict, err)
		}
	}
}

func (f operationFixture) competing(t *testing.T) {
	t.Helper()
	for _, action := range []string{"retry", "cleanup"} {
		e := f.track(t, "race-"+action)
		first := recoveryRequest(e, action)
		second := recoveryRequest(e, "cancel")
		if action == "cleanup" {
			f.claim(t, e, "cancel")
			second = first
			second.ReplayKey += "-lifecycle"
		}
		start := make(chan struct{})
		results := make(chan error, 2)
		for i, coordinator := range []*uploadrecovery.Coordinator{f.a, f.b} {
			go func() {
				<-start
				_, err := coordinator.Claim(f.ctx, []ports.RecoveryRequest{first, second}[i])
				results <- err
			}()
		}
		close(start)
		x, y := <-results, <-results
		if x == nil {
			x, y = y, x
		}
		if !errors.Is(x, ports.ErrRecoveryConflict) || y != nil {
			t.Fatalf("%s: expected one winner, got %v and %v", action, x, y)
		}
	}
}

func (f operationFixture) resolveRace(t *testing.T) {
	t.Helper()
	e := f.track(t, "resolve-race")
	start := make(chan struct{})
	resolution := make(chan error, 1)
	go func() {
		<-start
		resolution <- f.store.Resolve(f.ctx, "acme", e.ID, "manual")
	}()
	close(start)
	retry, claimErr := f.b.Claim(f.ctx, recoveryRequest(e, "retry"))
	resolveErr := <-resolution
	got, err := f.store.Lookup(f.ctx, "acme", e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claimErr == nil {
		if !retry.Acquired || !errors.Is(resolveErr, ports.ErrRecoveryConflict) || got.ResolvedAt != nil {
			t.Fatalf("retry won but resolution was not excluded: %v %+v", resolveErr, got)
		}
		return
	}
	if !errors.Is(claimErr, ports.ErrRecoveryConflict) || resolveErr != nil || got.ResolvedBy != "manual" {
		t.Fatalf("expected one winner: %v %v %+v", claimErr, resolveErr, got)
	}
}

func (f operationFixture) predecessor(t *testing.T) {
	t.Helper()
	first := f.track(t, "predecessor")
	// Seed a protected reference to exercise the exclusion independently of publication.
	recoveryExec(t, f.ctx, f.pool, `UPDATE recovery_paths SET published_version=$1::text::uuid
		WHERE tenant_id='acme' AND destination=$2`, first.Version.VersionID, first.Version.Destination)
	next := f.stage(t, "predecessor", "next-candidate")
	for _, coordinator := range []*uploadrecovery.Coordinator{f.a, f.b} {
		if n, err := coordinator.TrackCandidate(f.ctx, "acme", next.Version.VersionID, 1, f.policy); err != nil || n != 2 {
			t.Fatalf("track or replay: %d %v", n, err)
		}
	}
	f.deny(t, first, "cancel", "expire", "cleanup")
	req := recoveryRequest(next, "cancel")
	req.Generation = 2
	if _, err := f.b.Claim(f.ctx, req); err != nil {
		t.Fatal(err)
	}
	path, err := f.a.PathState(f.ctx, "acme", first.Version.Destination)
	if err != nil || path.Tombstone || path.Generation != 3 || path.PublishedVersion != first.Version.VersionID {
		t.Fatalf("lost published reference: %+v %v", path, err)
	}
}

func (f operationFixture) precision(t *testing.T) {
	t.Helper()
	offset := time.FixedZone("offset", -3*60*60)
	f.policy.RetainUntil = time.Unix(10, 1).In(offset)
	f.policy.ExpiresAt = time.Unix(20, 999).In(offset)
	e := f.track(t, "precision")
	version := e.Version.VersionID
	var retain, expire time.Time
	if err := f.pool.QueryRow(f.ctx, `SELECT retain_until,expires_at FROM recovery_candidates
		WHERE version_id=$1::text::uuid`, version).Scan(&retain, &expire); err != nil {
		t.Fatal(err)
	}
	if !retain.Equal(time.Unix(10, 1000)) || !expire.Equal(time.Unix(20, 1000)) {
		t.Fatalf("unsafe deadlines: %v %v", retain, expire)
	}
	f.policy.RetainUntil = f.policy.RetainUntil.UTC()
	f.policy.ExpiresAt = f.policy.ExpiresAt.UTC()
	if n, err := f.b.TrackCandidate(f.ctx, "acme", version, 0, f.policy); err != nil || n != 1 {
		t.Fatalf("replay after timezone change: %d %v", n, err)
	}
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	if _, err := f.a.Claim(ctx, recoveryRequest(e, "promote")); !errors.Is(err, ports.ErrRecoveryInvalid) {
		t.Fatalf("invalid action reached database: %v", err)
	}
	op := f.claim(t, e, "retry")
	recoveryReject(t, f.ctx, f.pool, "23514",
		"UPDATE recovery_operations SET outcome='removed' WHERE id=$1::text::uuid", op.ID)
}

// Each role is private to the fixture. Only the guard function belongs to
// the guard role. The resolver keeps exactly its pre-upgrade privileges.
func recoveryTestRole(t *testing.T, ctx context.Context, pool *pgxpool.Pool, suffix string) string {
	t.Helper()
	schema := pool.Config().ConnConfig.RuntimeParams["search_path"]
	role := pgx.Identifier{schema + suffix}.Sanitize()
	recoveryExec(t, ctx, pool, "CREATE ROLE "+role+" NOLOGIN NOINHERIT")
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		recoveryExec(t, cleanup, pool, "DROP OWNED BY "+role+"; DROP ROLE "+role)
	})
	recoveryExec(t, ctx, pool, "GRANT USAGE ON SCHEMA "+pgx.Identifier{schema}.Sanitize()+" TO "+role)
	return role
}

func checkResolverUpgrade(t *testing.T, ctx context.Context, migration string) {
	t.Helper()
	connect, _ := recoveryFixture(t, ctx)
	pool := connect()
	f := operationFixture{
		ctx: ctx, pool: pool, store: uploadrecovery.New(pool), a: uploadrecovery.NewCoordinator(pool),
		policy: ports.CandidatePolicy{RetainUntil: time.Unix(1, 0), ExpiresAt: time.Unix(2, 0)},
	}
	role := recoveryTestRole(t, ctx, pool, "_resolver")
	recoveryExec(t, ctx, pool, `GRANT SELECT ON upload_versions, scan_dlq_entries TO `+role+`;
		GRANT UPDATE(resolved_at,resolved_by) ON scan_dlq_entries TO `+role+`;
		GRANT INSERT ON audit_events TO `+role+`;
		GRANT USAGE ON SEQUENCE audit_events_id_seq TO `+role)
	cfg := pool.Config()
	cfg.ConnConfig.RuntimeParams["role"] = strings.Trim(role, `"`)
	restricted, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restricted.Close()
	resolver := uploadrecovery.New(restricted)
	before := f.stage(t, "before", "before")
	if err := resolver.Resolve(ctx, "acme", before.ID, "ops"); err != nil {
		t.Fatal(err)
	}

	recoveryExec(t, ctx, pool, migration)
	guard := recoveryTestRole(t, ctx, pool, "_guard")
	schema := pgx.Identifier{pool.Config().ConnConfig.RuntimeParams["search_path"]}.Sanitize()
	recoveryExec(t, ctx, pool, "GRANT CREATE ON SCHEMA "+schema+" TO "+guard+`;
		GRANT SELECT(version_id,owns_version) ON recovery_operations TO `+guard+`;
		ALTER FUNCTION reject_owned_resolution() OWNER TO `+guard+`;
		REVOKE CREATE ON SCHEMA `+schema+" FROM "+guard)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		recoveryExec(t, cleanup, pool, "ALTER FUNCTION reject_owned_resolution() OWNER TO CURRENT_USER")
	})
	recoveryExec(t, ctx, pool, migration)
	for _, sql := range []string{
		"SELECT version_id FROM recovery_operations",
		"UPDATE recovery_operations SET outcome='uncertain' WHERE false",
		"DELETE FROM recovery_attempts WHERE false",
		"UPDATE recovery_candidates SET state='removed' WHERE false",
	} {
		recoveryReject(t, ctx, restricted, "42501", sql)
	}
	var privileged bool
	if err := restricted.QueryRow(ctx, `SELECT has_function_privilege('reject_owned_resolution()', 'EXECUTE')`).Scan(&privileged); err != nil || privileged {
		t.Fatalf("resolver can invoke guard directly: %v, %v", privileged, err)
	}
	f.checkRestrictedResolution(t, resolver)
}

func (f operationFixture) checkRestrictedResolution(t *testing.T, resolver *uploadrecovery.Store) {
	t.Helper()
	free := f.track(t, "free")
	for range 2 {
		if err := resolver.Resolve(f.ctx, "acme", free.ID, "ops"); err != nil {
			t.Fatal(err)
		}
	}
	owned := f.track(t, "busy")
	op := f.claim(t, owned, "retry")
	f.checkResolutionDenied(t, resolver, owned.ID)
	if err := f.a.Finish(f.ctx, op, "uncertain"); err != nil {
		t.Fatal(err)
	}
	f.checkResolutionDenied(t, resolver, owned.ID)
	var total, matching int
	err := f.pool.QueryRow(f.ctx, `SELECT count(*),count(*) FILTER (WHERE metadata->>'dlq_id'=$1)
		FROM audit_events WHERE event_type='upload.dlq_resolved' AND correlation_id IN ('free','busy')`, free.ID).Scan(&total, &matching)
	if err != nil || total != 1 || matching != 1 {
		t.Fatalf("resolution events: %d total, %d matching, %v", total, matching, err)
	}
}

func (f operationFixture) checkResolutionDenied(t *testing.T, resolver *uploadrecovery.Store, id string) {
	t.Helper()
	if err := resolver.Resolve(f.ctx, "acme", id, "ops"); !errors.Is(err, ports.ErrRecoveryConflict) {
		t.Fatalf("resolution with outstanding owner: %v", err)
	}
	entry, err := resolver.Lookup(f.ctx, "acme", id)
	if err != nil || entry.ResolvedAt != nil {
		t.Fatalf("unexpected resolution: %+v, %v", entry, err)
	}
}
