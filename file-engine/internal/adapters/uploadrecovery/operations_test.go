package uploadrecovery

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
)

func TestPolicyDeadline(t *testing.T) {
	base := time.Date(2026, 1, 1, 23, 59, 59, 999999000, time.UTC)
	offset := time.FixedZone("offset", 5*3600+1800)
	for _, tc := range []struct {
		name        string
		input, want time.Time
	}{
		{"exact microsecond", base, base},
		{"one nanosecond over", base.Add(time.Nanosecond), base.Add(time.Microsecond)},
		{"day rollover", base.Add(999 * time.Nanosecond), base.Add(time.Microsecond)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := policyDeadline(tc.input.In(offset))
			if got.Location() != time.UTC || !got.Equal(tc.want) {
				t.Fatalf("deadline = %v, want %v in UTC", got, tc.want)
			}
			if policyDeadline(got) != got {
				t.Fatal("normalizing a stored deadline changed it")
			}
		})
	}
}

// Script database replies in statement order. The PostgreSQL integration suite
// separately verifies SQL, locking, constraints and trigger behavior.
type operationTx struct {
	pgx.Tx
	t                     *testing.T
	replies               []any
	committed, rolledBack bool
}

func (tx *operationTx) Begin(context.Context) (pgx.Tx, error) { return tx, nil }
func (tx *operationTx) Commit(context.Context) error          { tx.committed = true; return nil }
func (tx *operationTx) Rollback(context.Context) error {
	if !tx.committed {
		tx.rolledBack = true
	}
	return nil
}

func (tx *operationTx) next(sql string) any {
	tx.t.Helper()
	if len(tx.replies) == 0 {
		tx.t.Fatalf("unexpected statement: %s", sql)
	}
	reply := tx.replies[0]
	tx.replies = tx.replies[1:]
	return reply
}

func (tx *operationTx) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	return &scriptedRows{results: []any{tx.next(sql)}}
}

func (tx *operationTx) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	reply := tx.next(sql)
	if err, ok := reply.(error); ok {
		return pgconn.CommandTag{}, err
	}
	return pgconn.NewCommandTag(reply.(string)), nil
}

// Inject a failure at each statement, including the final audit insert.
// A failed transaction must stop immediately and preserve the original cause.
func checkOperation(t *testing.T, replies []any, want error, run func(*Coordinator) error) {
	t.Helper()
	check := func(t *testing.T, script []any, expected error) {
		t.Helper()
		tx := &operationTx{t: t, replies: script}
		requireError(t, run(&Coordinator{pool: tx}), expected)
		if len(tx.replies) != 0 || tx.committed != (expected == nil) || tx.rolledBack != (expected != nil) {
			t.Fatalf("remaining statements=%d committed=%v rolled back=%v", len(tx.replies), tx.committed, tx.rolledBack)
		}
	}
	check(t, replies, want)
	if want != nil {
		return
	}
	for i := range replies {
		t.Run(fmt.Sprintf("failure_at_statement_%d", i+1), func(t *testing.T) {
			failure := errors.New("injected database failure")
			script := append([]any(nil), replies[:i+1]...)
			script[i] = failure
			check(t, script, failure)
		})
	}
}

func receipt(action string) ports.RecoveryOperation {
	return ports.RecoveryOperation{
		RecoveryRequest: ports.RecoveryRequest{TenantID: "acme", ActorID: "operator", Action: action, ReplayKey: "request", VersionID: versionID, Generation: 1},
		ID:              "22222222-2222-4222-8222-222222222222", Epoch: 2, Outcome: "claimed", Acquired: true,
	}
}

func TestTrackCandidateTransactions(t *testing.T) {
	policy := ports.CandidatePolicy{RetainUntil: time.Unix(10, 1), ExpiresAt: time.Unix(20, 999)}
	path := []any{"/tenants/acme/file", "actor", "op"}
	initial := []any{int64(0)}
	current := []any{int64(1)}
	previous := []any{"33333333-3333-4333-8333-333333333333"}
	for _, tc := range []struct {
		name     string
		expected int64
		replies  []any
		want     error
	}{
		{"first", 0, []any{path, "INSERT 0 1", initial, pgx.ErrNoRows, "UPDATE 1", "INSERT 0 1", "INSERT 0 1"}, nil},
		{"replace idle", 1, []any{path, "INSERT 0 0", current, previous, []any{false}, "UPDATE 1", "UPDATE 1", "INSERT 0 1", "INSERT 0 1"}, nil},
		{"busy", 1, []any{path, "INSERT 0 0", current, previous, []any{true}}, ports.ErrRecoveryConflict},
		{"replay", 0, []any{path, "INSERT 0 0", current, []any{true}}, nil},
		{"changed policy", 0, []any{path, "INSERT 0 0", current, []any{false}}, ports.ErrRecoveryConflict},
		{"missing", 0, []any{pgx.ErrNoRows}, ports.ErrRecoveryMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkOperation(t, tc.replies, tc.want, func(c *Coordinator) error {
				n, err := c.TrackCandidate(t.Context(), "acme", versionID, tc.expected, policy)
				if (err == nil && n != tc.expected+1) || (err != nil && n != 0) {
					t.Errorf("generation %d, err %v", n, err)
				}
				return err
			})
		})
	}
}

func TestClaimTransactions(t *testing.T) {
	path := []any{"/tenants/acme/file", int64(1), int64(1)}
	current := []any{"current", false, false, true}
	idle := []any{false}
	op := receipt("retry")
	insert := []any{op.ID}
	epoch := []any{op.Epoch}
	for _, tc := range []struct {
		name, action, outcome string
		acquired              bool
		replies               []any
		want                  error
	}{
		{"retry", "retry", "claimed", true, []any{path, pgx.ErrNoRows, current, idle, epoch, insert, "INSERT 0 1"}, nil},
		{"expire", "expire", "expired", false, []any{path, pgx.ErrNoRows, current, idle, "UPDATE 1", []any{"file"}, "UPDATE 1", epoch, insert, "INSERT 0 1"}, nil},
		{"cancel superseded", "cancel", "cancelled", false, []any{path, pgx.ErrNoRows, []any{"superseded", true, false, false}, idle, "UPDATE 0", []any{"file"}, epoch, insert, "INSERT 0 1"}, nil},
		{"cleanup", "cleanup", "claimed", true, []any{path, pgx.ErrNoRows, []any{"expired", true, false, true}, idle, epoch, insert, "INSERT 0 1"}, nil},
		{"replay", "retry", "claimed", false, []any{path, []any{op.ID, versionID, int64(1), op.Epoch, "claimed"}}, nil},
		{"stale replay", "retry", "", false, []any{path, []any{op.ID, versionID, int64(2), op.Epoch, "claimed"}}, ports.ErrRecoveryConflict},
		{"resolved retry", "retry", "", false, []any{path, pgx.ErrNoRows, []any{"current", true, false, true}, idle}, ports.ErrRecoveryConflict},
		{"busy", "restore", "", false, []any{path, pgx.ErrNoRows, current, []any{true}}, ports.ErrRecoveryConflict},
		{"held", "cancel", "", false, []any{path, pgx.ErrNoRows, []any{"current", false, true, true}, idle}, ports.ErrRecoveryConflict},
		{"not retired", "cleanup", "", false, []any{path, pgx.ErrNoRows, current, idle}, ports.ErrRecoveryConflict},
		{"duplicate", "retry", "", false, []any{&pgconn.PgError{Code: "23505"}}, ports.ErrRecoveryConflict},
		{"locked", "retry", "", false, []any{&pgconn.PgError{Code: "55P03"}}, ports.ErrRecoveryConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := receipt(tc.action).RecoveryRequest
			checkOperation(t, tc.replies, tc.want, func(c *Coordinator) error {
				got, err := c.Claim(t.Context(), req)
				if err != nil {
					if got != (ports.RecoveryOperation{}) {
						t.Errorf("failed claim returned receipt %+v", got)
					}
					return err
				}
				want := receipt(tc.action)
				want.Outcome = tc.outcome
				want.Acquired = tc.acquired
				if got != want {
					t.Errorf("receipt %+v, want %+v", got, want)
				}
				return nil
			})
		})
	}
}

func TestAttemptTransactions(t *testing.T) {
	claimed := []any{"claimed"}
	history := []any{int32(1), true}
	for _, tc := range []struct {
		name    string
		ordinal int32
		replies []any
		want    error
	}{
		{"after timeout", 2, []any{claimed, history, "INSERT 0 1"}, nil},
		{"replay", 1, []any{claimed, history, []any{"timeout"}}, nil},
		{"changed verdict", 1, []any{claimed, history, []any{"error"}}, ports.ErrRecoveryConflict},
		{"terminal verdict", 2, []any{claimed, []any{int32(1), false}}, ports.ErrRecoveryConflict},
		{"gap", 3, []any{claimed, history}, ports.ErrRecoveryConflict},
		{"finished", 2, []any{[]any{"blocked"}, history}, ports.ErrRecoveryConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkOperation(t, tc.replies, tc.want, func(c *Coordinator) error {
				return c.RecordAttempt(t.Context(), receipt("retry"), tc.ordinal, "timeout")
			})
		})
	}
}

func TestFinishTransactions(t *testing.T) {
	claimed := []any{"claimed"}
	for _, tc := range []struct {
		name, action, outcome string
		replies               []any
		want                  error
	}{
		{"clean", "retry", "scanned", []any{claimed, []any{true}, "UPDATE 1", "INSERT 0 1"}, nil},
		{"no clean verdict", "restore", "scanned", []any{claimed, []any{false}}, ports.ErrRecoveryConflict},
		{"uncertain", "cleanup", "uncertain", []any{claimed, "UPDATE 1", "INSERT 0 1"}, nil},
		{"confirmed removal", "cleanup", "removed", []any{claimed, "UPDATE 1", "UPDATE 1", "INSERT 0 1"}, nil},
		{"protected", "cleanup", "removed", []any{claimed, "UPDATE 0"}, ports.ErrRecoveryConflict},
		{"blocked", "retry", "blocked", []any{claimed, "UPDATE 1", "INSERT 0 1"}, nil},
		{"replay", "retry", "scanned", []any{[]any{"scanned"}}, nil},
		{"different outcome", "retry", "scanned", []any{[]any{"blocked"}}, ports.ErrRecoveryConflict},
		{"scan cannot remove", "retry", "removed", []any{claimed}, ports.ErrRecoveryInvalid},
		{"cleanup cannot scan", "cleanup", "scanned", []any{claimed}, ports.ErrRecoveryInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkOperation(t, tc.replies, tc.want, func(c *Coordinator) error {
				return c.Finish(t.Context(), receipt(tc.action), tc.outcome)
			})
		})
	}
}

func TestInvalidOperations(t *testing.T) {
	ctx := t.Context()
	c := NewCoordinator(nil)
	_, err := c.TrackCandidate(ctx, "acme", versionID, 0, ports.CandidatePolicy{})
	requireError(t, err, ports.ErrRecoveryInvalid)
	for _, req := range []ports.RecoveryRequest{{}, receipt("publish").RecoveryRequest} {
		_, err := c.Claim(ctx, req)
		requireError(t, err, ports.ErrRecoveryInvalid)
	}
	op := receipt("retry")
	requireError(t, c.RecordAttempt(ctx, op, 0, "clean"), ports.ErrRecoveryInvalid)
	requireError(t, c.RecordAttempt(ctx, op, 1, "invalid"), ports.ErrRecoveryInvalid)
	op.Acquired = false
	checkOperation(t, nil, ports.ErrRecoveryConflict, func(c *Coordinator) error {
		return c.Finish(ctx, op, "scanned")
	})
}

func TestPathState(t *testing.T) {
	ctx := t.Context()
	tx := &operationTx{t: t, replies: []any{pgx.ErrNoRows, context.Canceled, []any{int64(3), int64(4), true, "", ""}}}
	c := &Coordinator{pool: tx}
	for _, want := range []error{ports.ErrRecoveryMissing, context.Canceled, nil} {
		got, err := c.PathState(ctx, "acme", "/tenants/acme/file")
		requireError(t, err, want)
		if err == nil && got != (ports.RecoveryPath{Generation: 3, Epoch: 4, Tombstone: true}) {
			t.Fatalf("unexpected tombstone: %+v", got)
		}
	}
}

// The decision layer must also reject unknown actions if called without Claim.
func TestDecideRejectsUnknownAction(t *testing.T) {
	tx := &operationTx{t: t, replies: []any{[]any{"current", false, false, true}, []any{false}}}
	op := receipt("publish")
	requireError(t, decide(t.Context(), tx, &op, op.Generation), ports.ErrRecoveryInvalid)
}
