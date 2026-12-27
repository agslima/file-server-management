package uploadrecovery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
)

type coordinatorDB interface {
	Begin(context.Context) (pgx.Tx, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type Coordinator struct {
	pool coordinatorDB
}

var _ ports.RecoveryCoordinator = (*Coordinator)(nil)

func NewCoordinator(pool *pgxpool.Pool) *Coordinator {
	return &Coordinator{pool: pool}
}

func (c *Coordinator) transaction(ctx context.Context, fn func(pgx.Tx) error) error {
	err := pgx.BeginFunc(ctx, c.pool, fn)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.ErrRecoveryMissing
	}
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) && (dbErr.Code == "23505" || dbErr.Code == "55P03") {
		return ports.ErrRecoveryConflict
	}
	if err != nil {
		return fmt.Errorf("coordinate recovery: %w", err)
	}
	return nil
}

// Round toward later eligibility. Truncation could shorten retention.
func policyDeadline(t time.Time) time.Time {
	utc := t.UTC()
	rounded := utc.Truncate(time.Microsecond)
	if rounded.Before(utc) {
		return rounded.Add(time.Microsecond)
	}
	return rounded
}

// TrackCandidate serializes generation changes on the path row. No transaction
// spans scanner or storage calls. An intent without a recorded scanner
// failure is ineligible.
func (c *Coordinator) TrackCandidate(ctx context.Context, tenant, version string, expected int64, policy ports.CandidatePolicy) (int64, error) {
	if tenant == "" || !validUUID.MatchString(version) || expected < 0 || policy.RetainUntil.IsZero() || policy.ExpiresAt.IsZero() {
		return 0, ports.ErrRecoveryInvalid
	}
	policy.RetainUntil = policyDeadline(policy.RetainUntil)
	policy.ExpiresAt = policyDeadline(policy.ExpiresAt)
	var generation int64
	err := c.transaction(ctx, func(tx pgx.Tx) error {
		var path, actor, operation string
		err := tx.QueryRow(ctx, `SELECT v.destination, v.actor_id, v.operation_id
			FROM upload_versions v JOIN scan_dlq_entries USING (tenant_id, version_id)
			WHERE tenant_id=$1 AND version_id=$2::text::uuid`, tenant, version).Scan(&path, &actor, &operation)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO recovery_paths (tenant_id,destination) VALUES ($1,$2)
			ON CONFLICT DO NOTHING`, tenant, path); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT generation FROM recovery_paths
			WHERE tenant_id=$1 AND destination=$2 FOR UPDATE`, tenant, path).Scan(&generation); err != nil {
			return err
		}
		if generation != expected {
			return replayCandidate(ctx, tx, tenant, version, expected, generation, policy)
		}
		if err := supersede(ctx, tx, tenant, path, actor); err != nil {
			return err
		}
		generation++
		if _, err := tx.Exec(ctx, `UPDATE recovery_paths SET generation=$3, tombstone=false
			WHERE tenant_id=$1 AND destination=$2`, tenant, path, generation); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO recovery_candidates
			(tenant_id,destination,version_id,generation,legal_hold,retain_until,expires_at,state)
			VALUES ($1,$2,$3::text::uuid,$4,$5,$6,$7,'current')`,
			tenant, path, version, generation, policy.LegalHold, policy.RetainUntil, policy.ExpiresAt); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_events (event_type,correlation_id,metadata)
			VALUES ('recovery.tracked',$1,jsonb_build_object('tenant_id',$2::text,'version_id',$3::text,
			'actor_id',$4::text,'generation',$5::bigint,'destination',$6::text))`, operation, tenant, version, actor, generation, path)
		return err
	})
	if err != nil {
		return 0, err
	}
	return generation, nil
}

func replayCandidate(ctx context.Context, tx pgx.Tx, tenant, version string, expected, current int64, policy ports.CandidatePolicy) error {
	var same bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM recovery_candidates WHERE tenant_id=$1
		AND version_id=$2::text::uuid AND generation=$3 AND state='current'
		AND legal_hold=$4 AND retain_until=$5 AND expires_at=$6)`,
		tenant, version, current, policy.LegalHold, policy.RetainUntil, policy.ExpiresAt).Scan(&same)
	if err != nil {
		return err
	}
	if !same || current != expected+1 {
		return ports.ErrRecoveryConflict
	}
	return nil
}

func supersede(ctx context.Context, tx pgx.Tx, tenant, path, actor string) error {
	var old string
	err := tx.QueryRow(ctx, `UPDATE recovery_candidates SET state='superseded'
		WHERE tenant_id=$1 AND destination=$2 AND state='current' RETURNING version_id::text`, tenant, path).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := ensureIdle(ctx, tx, old); err != nil {
		return err
	}
	return closeRetry(ctx, tx, tenant, old, actor)
}

func closeRetry(ctx context.Context, tx pgx.Tx, tenant, version, actor string) error {
	_, err := tx.Exec(ctx, `UPDATE scan_dlq_entries SET resolved_at=now(), resolved_by=$3
		WHERE tenant_id=$1 AND version_id=$2::text::uuid AND resolved_at IS NULL`, tenant, version, actor)
	return err
}

func ensureIdle(ctx context.Context, tx pgx.Tx, version string) error {
	var busy bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM recovery_operations
		WHERE version_id=$1::text::uuid AND owns_version)`, version).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return ports.ErrRecoveryConflict
	}
	return nil
}

func (c *Coordinator) Claim(ctx context.Context, req ports.RecoveryRequest) (ports.RecoveryOperation, error) {
	var op ports.RecoveryOperation
	if req.TenantID == "" || strings.TrimSpace(req.ActorID) == "" || strings.TrimSpace(req.ReplayKey) == "" ||
		!validUUID.MatchString(req.VersionID) || req.Generation < 1 {
		return op, ports.ErrRecoveryInvalid
	}
	switch req.Action {
	case "retry", "restore", "cancel", "expire", "cleanup":
	default:
		return op, ports.ErrRecoveryInvalid
	}
	op.RecoveryRequest = req
	err := c.transaction(ctx, func(tx pgx.Tx) error {
		var path string
		var current int64
		if err := tx.QueryRow(ctx, `SELECT p.destination,p.generation,p.epoch FROM recovery_paths p
			JOIN recovery_candidates c USING (tenant_id,destination)
			WHERE c.tenant_id=$1 AND c.version_id=$2::text::uuid FOR UPDATE OF p`,
			req.TenantID, req.VersionID).Scan(&path, &current, &op.Epoch); err != nil {
			return err
		}
		if found, err := replayOperation(ctx, tx, &op); err != nil || found {
			return err
		}
		if err := decide(ctx, tx, &op, current); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `UPDATE recovery_paths SET epoch=epoch+1
			WHERE tenant_id=$1 AND destination=$2 RETURNING epoch`, req.TenantID, path).Scan(&op.Epoch); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO recovery_operations
			(tenant_id,actor_id,action,replay_key,version_id,generation,epoch,outcome)
			VALUES ($1,$2,$3,$4,$5::text::uuid,$6,$7,$8) RETURNING id::text`,
			req.TenantID, req.ActorID, req.Action, req.ReplayKey, req.VersionID, req.Generation, op.Epoch, op.Outcome).Scan(&op.ID); err != nil {
			return err
		}
		op.Acquired = op.Outcome == "claimed"
		return auditOperation(ctx, tx, op, op.Outcome)
	})
	if err != nil {
		return ports.RecoveryOperation{}, err
	}
	return op, nil
}

func replayOperation(ctx context.Context, tx pgx.Tx, op *ports.RecoveryOperation) (bool, error) {
	var version string
	var generation int64
	err := tx.QueryRow(ctx, `SELECT id::text,version_id::text,generation,epoch,outcome FROM recovery_operations
		WHERE tenant_id=$1 AND actor_id=$2 AND action=$3 AND replay_key=$4`,
		op.TenantID, op.ActorID, op.Action, op.ReplayKey).Scan(&op.ID, &version, &generation, &op.Epoch, &op.Outcome)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if version != op.VersionID || generation != op.Generation {
		return false, ports.ErrRecoveryConflict
	}
	return true, nil
}

type eligibility struct {
	state     string
	resolved  bool
	protected bool
	expired   bool
}

// Both sweepers must acquire the same exclusive claim for the exact version.
func (e eligibility) canClean() bool {
	return e.resolved && !e.protected && (e.state == "cancelled" || e.state == "expired")
}

func (e eligibility) canRetire(active bool, action string) bool {
	return !e.protected && (active || e.state == "superseded") && (action != "expire" || e.expired)
}

func decide(ctx context.Context, tx pgx.Tx, op *ports.RecoveryOperation, current int64) error {
	var e eligibility
	err := tx.QueryRow(ctx, `SELECT c.state,d.resolved_at IS NOT NULL,
		c.legal_hold OR c.retain_until > now() OR p.published_version IS NOT DISTINCT FROM c.version_id,
		c.expires_at <= now() FROM recovery_candidates c JOIN scan_dlq_entries d USING (tenant_id,version_id)
		JOIN recovery_paths p ON p.tenant_id=c.tenant_id AND p.destination=c.destination
		WHERE c.tenant_id=$1 AND c.version_id=$2::text::uuid AND c.generation=$3 FOR UPDATE OF d,c`,
		op.TenantID, op.VersionID, op.Generation).Scan(&e.state, &e.resolved, &e.protected, &e.expired)
	if err != nil {
		return err
	}
	if err := ensureIdle(ctx, tx, op.VersionID); err != nil {
		return err
	}
	op.Outcome = "claimed"
	active := e.state == "current" && op.Generation == current
	switch op.Action {
	case "retry", "restore":
		if !active || (op.Action == "retry" && e.resolved) {
			return ports.ErrRecoveryConflict
		}
	case "cancel", "expire":
		if !e.canRetire(active, op.Action) {
			return ports.ErrRecoveryConflict
		}
		return retire(ctx, tx, op, active)
	case "cleanup":
		if !e.canClean() {
			return ports.ErrRecoveryConflict
		}
	default:
		return ports.ErrRecoveryInvalid
	}
	return nil
}

func retire(ctx context.Context, tx pgx.Tx, op *ports.RecoveryOperation, active bool) error {
	op.Outcome = "cancelled"
	if op.Action == "expire" {
		op.Outcome = "expired"
	}
	if err := closeRetry(ctx, tx, op.TenantID, op.VersionID, op.ActorID); err != nil {
		return err
	}
	var path string
	if err := tx.QueryRow(ctx, `UPDATE recovery_candidates SET state=$3
		WHERE tenant_id=$1 AND version_id=$2::text::uuid RETURNING destination`,
		op.TenantID, op.VersionID, op.Outcome).Scan(&path); err != nil {
		return err
	}
	if active {
		_, err := tx.Exec(ctx, `UPDATE recovery_paths SET generation=generation+1,tombstone=(published_version IS NULL)
			WHERE tenant_id=$1 AND destination=$2`, op.TenantID, path)
		return err
	}
	return nil
}

func auditOperation(ctx context.Context, tx pgx.Tx, op ports.RecoveryOperation, result string) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_events(event_type,correlation_id,metadata)
		VALUES ('recovery.operation',$1,jsonb_build_object('tenant_id',$2::text,'version_id',$3::text,
		'actor_id',$4::text,'action',$5::text,'generation',$6::bigint,'epoch',$7::bigint,'outcome',$8::text))`,
		op.ID, op.TenantID, op.VersionID, op.ActorID, op.Action, op.Generation, op.Epoch, result)
	return err
}

// Recheck the entire receipt under lock. A caller cannot substitute an actor,
// operation kind, older epoch or another version with the same content.
func lockOperation(ctx context.Context, tx pgx.Tx, op ports.RecoveryOperation) (string, error) {
	if !op.Acquired || !validUUID.MatchString(op.ID) || !validUUID.MatchString(op.VersionID) {
		return "", ports.ErrRecoveryConflict
	}
	var outcome string
	err := tx.QueryRow(ctx, `SELECT outcome FROM recovery_operations
		WHERE id=$1::text::uuid AND tenant_id=$2 AND actor_id=$3 AND action=$4 AND replay_key=$5
		AND version_id=$6::text::uuid AND generation=$7 AND epoch=$8 FOR UPDATE`,
		op.ID, op.TenantID, op.ActorID, op.Action, op.ReplayKey, op.VersionID, op.Generation, op.Epoch).Scan(&outcome)
	return outcome, err
}

func (c *Coordinator) RecordAttempt(ctx context.Context, op ports.RecoveryOperation, ordinal int32, verdict string) error {
	if ordinal < 1 || (op.Action != "retry" && op.Action != "restore") {
		return ports.ErrRecoveryInvalid
	}
	switch verdict {
	case "clean", "infected", "unknown", "timeout", "error":
	default:
		return ports.ErrRecoveryInvalid
	}
	return c.transaction(ctx, func(tx pgx.Tx) error {
		state, err := lockOperation(ctx, tx, op)
		if err != nil {
			return err
		}
		var last int32
		var retryable bool
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(ordinal),0),
			coalesce(bool_and(verdict IN ('timeout','error')),true) FROM recovery_attempts
			WHERE operation_id=$1::text::uuid`, op.ID).Scan(&last, &retryable); err != nil {
			return err
		}
		if ordinal <= last {
			return replayAttempt(ctx, tx, op.ID, ordinal, verdict)
		}
		if state != "claimed" || ordinal-1 != last || !retryable {
			return ports.ErrRecoveryConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO recovery_attempts (operation_id,ordinal,verdict)
			VALUES ($1::text::uuid,$2,$3)`, op.ID, ordinal, verdict)
		return err
	})
}

func replayAttempt(ctx context.Context, tx pgx.Tx, id string, ordinal int32, verdict string) error {
	var prior string
	if err := tx.QueryRow(ctx, `SELECT verdict FROM recovery_attempts
		WHERE operation_id=$1::text::uuid AND ordinal=$2`, id, ordinal).Scan(&prior); err != nil {
		return err
	}
	if prior != verdict {
		return ports.ErrRecoveryConflict
	}
	return nil
}

// Finish records a scanner observation or confirmed private cleanup only.
// Uncertain effects retain ownership until a future reconciler intervenes.
func (c *Coordinator) Finish(ctx context.Context, op ports.RecoveryOperation, outcome string) error {
	return c.transaction(ctx, func(tx pgx.Tx) error {
		state, err := lockOperation(ctx, tx, op)
		if err != nil {
			return err
		}
		if state == outcome && state != "claimed" {
			return nil
		}
		if state != "claimed" {
			return ports.ErrRecoveryConflict
		}
		if err := validateFinish(ctx, tx, op, outcome); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE recovery_operations SET outcome=$2 WHERE id=$1::text::uuid`, op.ID, outcome); err != nil {
			return err
		}
		return auditOperation(ctx, tx, op, outcome)
	})
}

func validateFinish(ctx context.Context, tx pgx.Tx, op ports.RecoveryOperation, outcome string) error {
	if outcome == "uncertain" {
		return nil
	}
	if op.Action == "cleanup" {
		if outcome != "removed" {
			return ports.ErrRecoveryInvalid
		}
		// Lock the path even when the head is empty or points to another version.
		// The candidate's foreign key guarantees the path exists.
		tag, err := tx.Exec(ctx, `UPDATE recovery_candidates AS c SET state='removed'
			WHERE c.tenant_id=$1 AND c.version_id=$2::text::uuid AND c.generation=$3
			AND c.state IN ('cancelled','expired') AND NOT c.legal_hold AND c.retain_until <= now()
			AND NOT EXISTS (
				SELECT 1 FROM (
					SELECT published_version FROM recovery_paths
					WHERE tenant_id=c.tenant_id AND destination=c.destination FOR UPDATE
				) AS head WHERE head.published_version=c.version_id
			)`,
			op.TenantID, op.VersionID, op.Generation)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ports.ErrRecoveryConflict
		}
		return nil
	}
	if outcome == "blocked" {
		return nil
	}
	if outcome != "scanned" {
		return ports.ErrRecoveryInvalid
	}
	var clean bool
	err := tx.QueryRow(ctx, `SELECT coalesce((SELECT verdict='clean' FROM recovery_attempts
		WHERE operation_id=$1::text::uuid ORDER BY ordinal DESC LIMIT 1),false)`, op.ID).Scan(&clean)
	if err != nil {
		return err
	}
	if !clean {
		return ports.ErrRecoveryConflict
	}
	return nil
}

// PathState distinguishes a missing path from a tombstone. A new path starts
// at generation zero.
func (c *Coordinator) PathState(ctx context.Context, tenant, destination string) (ports.RecoveryPath, error) {
	var path ports.RecoveryPath
	err := c.pool.QueryRow(ctx, `SELECT p.generation,p.epoch,p.tombstone,
		coalesce(c.version_id::text,''),coalesce(p.published_version::text,'')
		FROM recovery_paths p LEFT JOIN recovery_candidates c
		ON c.tenant_id=p.tenant_id AND c.destination=p.destination AND c.state='current'
		WHERE p.tenant_id=$1 AND p.destination=$2`, tenant, destination).Scan(
		&path.Generation, &path.Epoch, &path.Tombstone, &path.CandidateVersion, &path.PublishedVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return path, ports.ErrRecoveryMissing
	}
	if err != nil {
		return ports.RecoveryPath{}, fmt.Errorf("read recovery path: %w", err)
	}
	return path, nil
}
