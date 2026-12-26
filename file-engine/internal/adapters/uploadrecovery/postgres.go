// Package uploadrecovery implements the File Engine's PostgreSQL recovery records.
package uploadrecovery

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/security"
)

const (
	idPrefix       = "scan-dlq-"
	versionColumns = `v.tenant_id, v.operation_id, v.actor_id, v.destination, v.storage_namespace,
		v.policy_revision, v.version_id::text, v.stage_path, v.created_at,
		coalesce(v.size_bytes, 0), coalesce(v.sha256, ''), v.sealed_at`
	entryQuery = `SELECT ` + versionColumns + `,
		d.id::text, d.attempts, d.error_code, d.created_at, d.resolved_at, coalesce(d.resolved_by, '')
		FROM scan_dlq_entries d JOIN upload_versions v USING (tenant_id, version_id, sha256)
		WHERE d.tenant_id = $1`
)

var (
	validUUID   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	validDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type recoveryDB interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type Store struct {
	pool recoveryDB
}

var _ ports.UploadRecoveryStore = (*Store)(nil)

func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

func versionFields(v *ports.UploadVersion) []any {
	return []any{
		&v.TenantID, &v.OperationID, &v.ActorID, &v.Destination, &v.StorageNamespace,
		&v.PolicyRevision, &v.VersionID, &v.StagePath, &v.CreatedAt, &v.SizeBytes, &v.SHA256, &v.SealedAt,
	}
}

func readEntry(row pgx.Row) (ports.RecoveryEntry, error) {
	var e ports.RecoveryEntry
	fields := append(versionFields(&e.Version), &e.ID, &e.Attempts, &e.ErrorCode, &e.CreatedAt, &e.ResolvedAt, &e.ResolvedBy)
	if err := row.Scan(fields...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ports.RecoveryEntry{}, ports.ErrRecoveryMissing
		}
		return ports.RecoveryEntry{}, fmt.Errorf("read recovery entry: %w", err)
	}
	e.ID = idPrefix + e.ID
	return e, nil
}

func (s *Store) BeginUpload(ctx context.Context, intent ports.UploadIntent) (ports.UploadVersion, error) {
	var v ports.UploadVersion
	path, err := security.NormalizeTenantPath(intent.Destination)
	if err != nil || path != intent.Destination || !strings.HasPrefix(path, "/tenants/"+intent.TenantID+"/") ||
		strings.Contains(intent.TenantID, "/") || strings.TrimSpace(intent.TenantID) == "" ||
		strings.TrimSpace(intent.ActorID) == "" || strings.TrimSpace(intent.OperationID) == "" ||
		strings.TrimSpace(intent.StorageNamespace) == "" || strings.TrimSpace(intent.PolicyRevision) == "" {
		return v, ports.ErrRecoveryInvalid
	}

	_, err = s.pool.Exec(ctx, `INSERT INTO upload_versions
		(tenant_id, operation_id, actor_id, destination, storage_namespace, policy_revision)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (tenant_id, operation_id) DO NOTHING`,
		intent.TenantID, intent.OperationID, intent.ActorID, path, intent.StorageNamespace, intent.PolicyRevision)
	if err != nil {
		return v, fmt.Errorf("create upload intent: %w", err)
	}
	// A separate statement sees the committed winner after a concurrent insert.
	row := s.pool.QueryRow(ctx, `SELECT `+versionColumns+` FROM upload_versions v
		WHERE tenant_id = $1 AND operation_id = $2`, intent.TenantID, intent.OperationID)
	if err := row.Scan(versionFields(&v)...); err != nil {
		return ports.UploadVersion{}, fmt.Errorf("load upload intent: %w", err)
	}
	if v.UploadIntent != intent {
		return ports.UploadVersion{}, ports.ErrRecoveryConflict
	}
	return v, nil
}

func (s *Store) Seal(ctx context.Context, tenant, version string, size int64, digest string) error {
	if tenant == "" || !validUUID.MatchString(version) || size < 0 || !validDigest.MatchString(digest) {
		return ports.ErrRecoveryInvalid
	}
	tag, err := s.pool.Exec(ctx, `UPDATE upload_versions SET size_bytes = $3, sha256 = $4, sealed_at = now()
		WHERE tenant_id = $1 AND version_id = $2::text::uuid AND sealed_at IS NULL`, tenant, version, size, digest)
	if err != nil {
		return fmt.Errorf("seal upload: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var matches bool
	err = s.pool.QueryRow(ctx, `SELECT size_bytes = $3 AND sha256 = $4 FROM upload_versions
		WHERE tenant_id = $1 AND version_id = $2::text::uuid`, tenant, version, size, digest).Scan(&matches)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.ErrRecoveryMissing
	}
	if err != nil {
		return fmt.Errorf("check upload seal: %w", err)
	}
	if !matches {
		return ports.ErrRecoveryConflict
	}
	return nil
}

// Quarantine persists a single decision. The FK requires a sealed version.
// The audit trigger runs in the same transaction as the insert.
func (s *Store) Quarantine(ctx context.Context, tenant, version, digest string, failure ports.ScanFailure) (ports.RecoveryEntry, error) {
	var empty ports.RecoveryEntry
	if tenant == "" || !validUUID.MatchString(version) || !validDigest.MatchString(digest) || failure.Attempts <= 0 {
		return empty, ports.ErrRecoveryInvalid
	}
	switch failure.ErrorCode {
	case "timeout", "protocol", "unavailable", "scanner_error":
	default:
		return empty, ports.ErrRecoveryInvalid
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO scan_dlq_entries (tenant_id, version_id, sha256, attempts, error_code)
		SELECT tenant_id, version_id, sha256, $4, $5 FROM upload_versions
		WHERE tenant_id = $1 AND version_id = $2::text::uuid AND sha256 = $3
		ON CONFLICT (version_id) DO NOTHING`, tenant, version, digest, failure.Attempts, failure.ErrorCode)
	if err != nil {
		return empty, fmt.Errorf("record scanner failure: %w", err)
	}
	e, err := readEntry(s.pool.QueryRow(ctx, entryQuery+` AND d.version_id = $2::text::uuid`, tenant, version))
	if errors.Is(err, ports.ErrRecoveryMissing) {
		// The insert also skips sealed versions with a different digest.
		var mismatch bool
		if checkErr := s.pool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM upload_versions
			WHERE tenant_id = $1 AND version_id = $2::text::uuid
			  AND sealed_at IS NOT NULL AND sha256 <> $3
		)`, tenant, version, digest).Scan(&mismatch); checkErr != nil {
			return empty, fmt.Errorf("check sealed upload digest: %w", checkErr)
		}
		if mismatch {
			return empty, ports.ErrRecoveryConflict
		}
	}
	if err != nil {
		return empty, err
	}
	if e.Version.SHA256 != digest || e.ScanFailure != failure {
		return empty, ports.ErrRecoveryConflict
	}
	return e, nil
}

func entryID(id string) (string, error) {
	suffix, ok := strings.CutPrefix(id, idPrefix)
	if !ok || !validUUID.MatchString(suffix) {
		return "", ports.ErrRecoveryInvalid
	}
	return suffix, nil
}

func (s *Store) Lookup(ctx context.Context, tenant, id string) (ports.RecoveryEntry, error) {
	key, err := entryID(id)
	if err != nil {
		return ports.RecoveryEntry{}, err
	}
	return readEntry(s.pool.QueryRow(ctx, entryQuery+` AND d.id = $2::text::uuid`, tenant, key))
}

func (s *Store) ListOpen(ctx context.Context, tenant string, limit int) ([]ports.RecoveryEntry, error) {
	if tenant == "" || limit < 1 || limit > 1000 {
		return nil, ports.ErrRecoveryInvalid
	}
	rows, err := s.pool.Query(ctx, entryQuery+` AND d.resolved_at IS NULL ORDER BY d.created_at, d.id LIMIT $2`, tenant, limit)
	if err != nil {
		return nil, fmt.Errorf("list recovery entries: %w", err)
	}
	defer rows.Close()
	out := make([]ports.RecoveryEntry, 0)
	for rows.Next() {
		e, err := readEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recovery entries: %w", err)
	}
	return out, nil
}

func (s *Store) Resolve(ctx context.Context, tenant, id, actor string) error {
	key, err := entryID(id)
	if err != nil || tenant == "" || strings.TrimSpace(actor) == "" {
		return ports.ErrRecoveryInvalid
	}
	tag, err := s.pool.Exec(ctx, `UPDATE scan_dlq_entries SET resolved_at = now(), resolved_by = $3
		WHERE tenant_id = $1 AND id = $2::text::uuid AND resolved_at IS NULL`, tenant, key, actor)
	if err != nil {
		var dbErr *pgconn.PgError
		if errors.As(err, &dbErr) && dbErr.Code == "55P03" {
			return ports.ErrRecoveryConflict
		}
		return fmt.Errorf("resolve recovery entry: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	e, err := s.Lookup(ctx, tenant, id)
	if err != nil {
		return err
	}
	if e.ResolvedAt == nil || e.ResolvedBy != actor {
		return ports.ErrRecoveryConflict
	}
	return nil
}
