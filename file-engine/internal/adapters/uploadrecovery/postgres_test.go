package uploadrecovery

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
)

const (
	versionID = "11111111-1111-4111-8111-111111111111"
	dlqID     = "scan-dlq-22222222-2222-4222-8222-222222222222"
)

// Script pgx results here. TestUploadRecoveryPostgres exercises the SQL and triggers.
type scriptedDB struct {
	tag               pgconn.CommandTag
	execErr, queryErr error
	rows              *scriptedRows
}

func (db *scriptedDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return db.tag, db.execErr
}

func (db *scriptedDB) QueryRow(context.Context, string, ...any) pgx.Row {
	return db.rows
}

func (db *scriptedDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return db.rows, db.queryErr
}

type scriptedRows struct {
	pgx.Rows
	results []any
	iterErr error
	closed  bool
}

func (r *scriptedRows) Next() bool { return len(r.results) > 0 }
func (r *scriptedRows) Err() error { return r.iterErr }
func (r *scriptedRows) Close()     { r.closed = true }

func (r *scriptedRows) Scan(dest ...any) error {
	result := r.results[0]
	r.results = r.results[1:]
	if err, ok := result.(error); ok {
		return err
	}
	values := result.([]any)
	if len(values) != len(dest) {
		return errors.New("unexpected scan column count")
	}
	for i, value := range values {
		reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(value))
	}
	return nil
}

func recoveryRecord() ports.RecoveryEntry {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return ports.RecoveryEntry{
		Version: ports.UploadVersion{
			UploadIntent: ports.UploadIntent{
				TenantID: "acme", OperationID: "op", ActorID: "actor",
				Destination: "/tenants/acme/file", StorageNamespace: "local", PolicyRevision: "p1",
			},
			VersionID: versionID, StagePath: "/quarantine/acme/" + versionID, CreatedAt: now,
			SizeBytes: 42, SHA256: strings.Repeat("a", 64), SealedAt: &now,
		},
		ScanFailure: ports.ScanFailure{Attempts: 3, ErrorCode: "timeout"},
		ID:          dlqID, CreatedAt: now,
	}
}

func versionRow(v ports.UploadVersion) []any {
	return []any{
		v.TenantID, v.OperationID, v.ActorID, v.Destination, v.StorageNamespace, v.PolicyRevision,
		v.VersionID, v.StagePath, v.CreatedAt, v.SizeBytes, v.SHA256, v.SealedAt,
	}
}

func entryRow(e ports.RecoveryEntry) []any {
	return append(versionRow(e.Version), strings.TrimPrefix(e.ID, "scan-dlq-"), e.Attempts, e.ErrorCode, e.CreatedAt, e.ResolvedAt, e.ResolvedBy)
}

func requireError(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("got error %v, want %v", got, want)
	}
}

func TestRejectInvalidRecoveryInputs(t *testing.T) {
	// A nil pool ensures invalid requests never reach PostgreSQL.
	s := New(nil)
	ctx := t.Context()
	e := recoveryRecord()
	v := e.Version
	for _, field := range []*string{&v.TenantID, &v.ActorID, &v.OperationID, &v.StorageNamespace, &v.PolicyRevision, &v.Destination} {
		original := *field
		*field = " "
		_, err := s.BeginUpload(ctx, v.UploadIntent)
		requireError(t, err, ports.ErrRecoveryInvalid)
		*field = original
	}
	for _, path := range []string{"/tenants/beta/file", "/tenants/acme/../file", "/tenants/acme//file"} {
		v.Destination = path
		_, err := s.BeginUpload(ctx, v.UploadIntent)
		requireError(t, err, ports.ErrRecoveryInvalid)
	}
	requireError(t, s.Seal(ctx, "acme", versionID, -1, v.SHA256), ports.ErrRecoveryInvalid)
	requireError(t, s.Seal(ctx, "acme", "bad", 42, v.SHA256), ports.ErrRecoveryInvalid)
	requireError(t, s.Seal(ctx, "acme", versionID, 42, "bad"), ports.ErrRecoveryInvalid)
	for _, failure := range []ports.ScanFailure{{ErrorCode: "timeout"}, {Attempts: 1, ErrorCode: "clean"}} {
		_, err := s.Quarantine(ctx, "acme", versionID, v.SHA256, failure)
		requireError(t, err, ports.ErrRecoveryInvalid)
	}
	for _, id := range []string{versionID, "scan-dlq-1"} {
		_, err := s.Lookup(ctx, "acme", id)
		requireError(t, err, ports.ErrRecoveryInvalid)
		requireError(t, s.Resolve(ctx, "acme", id, "ops"), ports.ErrRecoveryInvalid)
	}
	requireError(t, s.Resolve(ctx, "acme", dlqID, " "), ports.ErrRecoveryInvalid)
	for _, limit := range []int{0, 1001} {
		_, err := s.ListOpen(ctx, "acme", limit)
		requireError(t, err, ports.ErrRecoveryInvalid)
	}
}

func TestBeginUploadAndSeal(t *testing.T) {
	ctx := t.Context()
	v := recoveryRecord().Version
	failure := errors.New("database unavailable")
	db := &scriptedDB{execErr: failure}
	s := &Store{pool: db}
	_, err := s.BeginUpload(ctx, v.UploadIntent)
	requireError(t, err, failure)
	seal := func() error { return s.Seal(ctx, v.TenantID, v.VersionID, v.SizeBytes, v.SHA256) }
	requireError(t, seal(), failure)
	db.execErr = nil
	db.rows = &scriptedRows{results: []any{failure, versionRow(v), versionRow(v)}}
	_, err = s.BeginUpload(ctx, v.UploadIntent)
	requireError(t, err, failure)
	got, err := s.BeginUpload(ctx, v.UploadIntent)
	if err != nil || !reflect.DeepEqual(got, v) {
		t.Fatalf("replayed intent: %+v, %v", got, err)
	}
	changed := v.UploadIntent
	changed.ActorID = "other"
	_, err = s.BeginUpload(ctx, changed)
	requireError(t, err, ports.ErrRecoveryConflict)
	db.tag = pgconn.NewCommandTag("UPDATE 1")
	requireError(t, seal(), nil)
	db.tag = pgconn.NewCommandTag("UPDATE 0")
	db.rows = &scriptedRows{results: []any{pgx.ErrNoRows, failure, []any{false}, []any{true}}}
	requireError(t, seal(), ports.ErrRecoveryMissing)
	requireError(t, seal(), failure)
	requireError(t, seal(), ports.ErrRecoveryConflict)
	requireError(t, seal(), nil)
}

func TestQuarantineResults(t *testing.T) {
	e := recoveryRecord()
	failure := errors.New("database unavailable")
	other := e
	other.Attempts++
	wrong := e
	wrong.Version.SHA256 = strings.Repeat("b", 64)
	for _, tc := range []struct {
		name    string
		execErr error
		results []any
		want    error
	}{
		{"insert failure", failure, nil, failure},
		{"read failure", nil, []any{failure}, failure},
		{"digest check failure", nil, []any{pgx.ErrNoRows, failure}, failure},
		{"missing version", nil, []any{pgx.ErrNoRows, []any{false}}, ports.ErrRecoveryMissing},
		{"conflicting seal", nil, []any{pgx.ErrNoRows, []any{true}}, ports.ErrRecoveryConflict},
		{"conflicting digest", nil, []any{entryRow(wrong)}, ports.ErrRecoveryConflict},
		{"conflicting attempts", nil, []any{entryRow(other)}, ports.ErrRecoveryConflict},
		{"same decision", nil, []any{entryRow(e)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Store{pool: &scriptedDB{execErr: tc.execErr, rows: &scriptedRows{results: tc.results}}}
			got, err := s.Quarantine(t.Context(), "acme", versionID, e.Version.SHA256, e.ScanFailure)
			requireError(t, err, tc.want)
			if err == nil && !reflect.DeepEqual(got, e) {
				t.Fatalf("wrong decision: %+v", got)
			}
			if err != nil && got != (ports.RecoveryEntry{}) {
				t.Fatalf("returned entry on failure: %+v", got)
			}
		})
	}
}

func TestListOpenResults(t *testing.T) {
	e := recoveryRecord()
	failure := errors.New("connection lost")
	s := &Store{pool: &scriptedDB{queryErr: failure}}
	_, err := s.ListOpen(t.Context(), "acme", 1)
	requireError(t, err, failure)
	for _, tc := range []struct {
		name    string
		results []any
		iterErr error
		want    error
	}{
		{"open entry", []any{entryRow(e)}, nil, nil},
		{"scan failure", []any{entryRow(e), failure}, nil, failure},
		{"iteration failure", []any{entryRow(e)}, failure, failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := &scriptedRows{results: tc.results, iterErr: tc.iterErr}
			s := &Store{pool: &scriptedDB{rows: rows}}
			got, err := s.ListOpen(t.Context(), "acme", 1000)
			requireError(t, err, tc.want)
			if !rows.closed {
				t.Fatal("rows not closed")
			}
			if err == nil && !reflect.DeepEqual(got, []ports.RecoveryEntry{e}) {
				t.Fatalf("unexpected entries: %+v", got)
			}
			if err != nil && got != nil {
				t.Fatalf("partial result after error: %+v", got)
			}
		})
	}
}

func TestResolveDatabaseErrors(t *testing.T) {
	denied := &pgconn.PgError{Code: "42501"}
	for _, tc := range []struct {
		name  string
		dbErr error
		want  error
	}{
		{"outstanding owner", &pgconn.PgError{Code: "55P03"}, ports.ErrRecoveryConflict},
		{"permission denied", denied, denied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Store{pool: &scriptedDB{execErr: tc.dbErr}}
			requireError(t, s.Resolve(t.Context(), "acme", dlqID, "ops"), tc.want)
		})
	}
}

func TestResolveReplay(t *testing.T) {
	failure := errors.New("update failed")
	db := &scriptedDB{execErr: failure}
	s := &Store{pool: db}
	resolve := func(actor string) error { return s.Resolve(t.Context(), "acme", dlqID, actor) }
	requireError(t, resolve("ops"), failure)
	db.execErr = nil
	db.tag = pgconn.NewCommandTag("UPDATE 1")
	requireError(t, resolve("ops"), nil)

	e := recoveryRecord()
	resolved := e
	resolved.ResolvedBy = "ops"
	resolved.ResolvedAt = &e.CreatedAt
	db.tag = pgconn.NewCommandTag("UPDATE 0")
	db.rows = &scriptedRows{results: []any{pgx.ErrNoRows, entryRow(e), entryRow(resolved), entryRow(resolved)}}
	requireError(t, resolve("ops"), ports.ErrRecoveryMissing)
	requireError(t, resolve("ops"), ports.ErrRecoveryConflict)
	requireError(t, resolve("other"), ports.ErrRecoveryConflict)
	requireError(t, resolve("ops"), nil)
}
