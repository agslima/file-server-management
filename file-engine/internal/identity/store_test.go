package identity

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type scriptedDB struct {
	ctx      context.Context
	sql      string
	args     []any
	err      error
	rows     pgx.Rows
	executes int
}

func (db *scriptedDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	db.ctx, db.sql, db.args = ctx, sql, args
	db.executes++
	return pgconn.NewCommandTag("INSERT 0 1"), db.err
}

func (db *scriptedDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	db.ctx, db.sql, db.args = ctx, sql, args
	return db.rows, db.err
}

type reviewRows struct {
	pgx.Rows
	values    []AccessReviewRow
	index     int
	closed    bool
	scanErr   error
	scanErrAt int
	iterErr   error
}

func (r *reviewRows) Next() bool { return r.index < len(r.values) }
func (r *reviewRows) Close()     { r.closed = true }
func (r *reviewRows) Err() error { return r.iterErr }

func (r *reviewRows) Scan(dest ...any) error {
	index := r.index
	r.index++
	if r.scanErr != nil && index == r.scanErrAt {
		return r.scanErr
	}
	if len(dest) != 7 {
		return errors.New("unexpected access-review column count")
	}
	row := r.values[index]
	*dest[0].(*string), *dest[1].(*string) = row.TenantID, row.UserID
	*dest[2].(*string), *dest[3].(*string) = row.Email, row.RoleID
	*dest[4].(**time.Time), *dest[5].(**time.Time), *dest[6].(**time.Time) = row.LastReadAt, row.LastWriteAt, row.LastAccess
	return nil
}

func TestStoreReady(t *testing.T) {
	for _, store := range []*Store{nil, {}, NewStore(nil)} {
		if store.Ready() {
			t.Fatal("unconfigured store reported ready")
		}
	}
	pool, err := pgxpool.New(t.Context(), "postgres://fixture@127.0.0.1:1/fixture?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := NewStore(pool)
	if !store.Ready() || store.pool != pool {
		t.Fatal("configured store did not retain its pool or report ready")
	}
}

func TestStoreMutationsBindParametersAndWrapErrors(t *testing.T) {
	const user = "actor'); DELETE FROM user_tenants; --"
	for _, operation := range []struct {
		name string
		sql  string
		args []any
		call func(context.Context, *Store) error
	}{
		{name: "create tenant", sql: "INSERT INTO tenants", args: []any{"acme", "Tenant's name"}, call: func(ctx context.Context, s *Store) error {
			return s.CreateTenant(ctx, "acme", "Tenant's name")
		}},
		{name: "create user", sql: "INSERT INTO users", args: []any{user, "actor@example.test", "Display Name"}, call: func(ctx context.Context, s *Store) error {
			return s.CreateUser(ctx, user, "actor@example.test", "Display Name")
		}},
		{name: "create membership", sql: "INSERT INTO user_tenants", args: []any{user, "acme"}, call: func(ctx context.Context, s *Store) error {
			return s.CreateMembership(ctx, user, "acme")
		}},
		{name: "revoke membership", sql: "DELETE FROM user_tenants", args: []any{user, "acme"}, call: func(ctx context.Context, s *Store) error {
			return s.RevokeMembership(ctx, user, "acme")
		}},
		{name: "upsert role", sql: "INSERT INTO roles", args: []any{"writer", "Writer's role"}, call: func(ctx context.Context, s *Store) error {
			return s.UpsertRole(ctx, "writer", "Writer's role")
		}},
		{name: "assign role", sql: "INSERT INTO user_tenant_roles", args: []any{user, "acme", "writer"}, call: func(ctx context.Context, s *Store) error {
			return s.AssignRole(ctx, user, "acme", "writer")
		}},
	} {
		t.Run(operation.name, func(t *testing.T) {
			for _, cause := range []error{nil, errors.New("database rejected request"), context.Canceled} {
				db := &scriptedDB{err: cause}
				ctx, cancel := context.WithCancel(t.Context())
				if errors.Is(cause, context.Canceled) {
					cancel()
				}
				err := operation.call(ctx, &Store{pool: db})
				cancel()
				if !errors.Is(err, cause) || (cause != nil && !strings.HasPrefix(err.Error(), operation.name+": ")) {
					t.Fatalf("error = %v, want wrapped %v", err, cause)
				}
				if db.ctx != ctx || db.executes != 1 || !reflect.DeepEqual(db.args, operation.args) {
					t.Fatalf("database call lost context or parameters: calls=%d args=%q", db.executes, db.args)
				}
				if !strings.HasPrefix(db.sql, operation.sql) || !strings.Contains(db.sql, "$1") || strings.Contains(db.sql, user) {
					t.Fatalf("unexpected or interpolated mutation SQL: %s", db.sql)
				}
			}
		})
	}
}

func TestAccessReviewDecodesRowsAndBindsTenant(t *testing.T) {
	readAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	writeAt := readAt.Add(time.Hour)
	accessAt := writeAt.Add(time.Hour)
	want := []AccessReviewRow{
		{TenantID: "acme", UserID: "alice", Email: "alice@example.test", RoleID: "writer", LastReadAt: &readAt, LastWriteAt: &writeAt, LastAccess: &accessAt},
		{TenantID: "acme", UserID: "bob"},
	}
	for _, tenant := range []string{"", "acme", "acme' OR TRUE --"} {
		t.Run("filter="+tenant, func(t *testing.T) {
			rows := &reviewRows{values: want}
			db := &scriptedDB{rows: rows}
			ctx := t.Context()
			got, err := (&Store{pool: db}).AccessReview(ctx, tenant)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("review = %+v, error = %v, want %+v", got, err, want)
			}
			if !rows.closed || db.ctx != ctx || !reflect.DeepEqual(db.args, []any{tenant}) {
				t.Fatalf("rows closed=%v, bound parameters=%q", rows.closed, db.args)
			}
			if !strings.Contains(db.sql, "WHERE ($1 = '' OR ut.tenant_id = $1)") || strings.Contains(db.sql, "acme' OR TRUE") {
				t.Fatal("access-review tenant filter is not parameterized")
			}
		})
	}
}

func TestAccessReviewFailuresAndEmptyResults(t *testing.T) {
	cause := errors.New("database failure")
	t.Run("query error", func(t *testing.T) {
		db := &scriptedDB{err: cause}
		got, err := (&Store{pool: db}).AccessReview(t.Context(), "acme")
		if got != nil || !errors.Is(err, cause) || !strings.HasPrefix(err.Error(), "query access review: ") {
			t.Fatalf("rows=%+v, error=%v", got, err)
		}
	})
	t.Run("scan error discards partial result and closes rows", func(t *testing.T) {
		rows := &reviewRows{values: []AccessReviewRow{{UserID: "alice"}, {UserID: "bob"}}, scanErr: cause, scanErrAt: 1}
		got, err := (&Store{pool: &scriptedDB{rows: rows}}).AccessReview(t.Context(), "acme")
		if got != nil || !errors.Is(err, cause) || !strings.HasPrefix(err.Error(), "scan access review: ") || !rows.closed {
			t.Fatalf("rows=%+v, error=%v, closed=%v", got, err, rows.closed)
		}
	})
	t.Run("iteration error is returned and rows close", func(t *testing.T) {
		rows := &reviewRows{values: []AccessReviewRow{{UserID: "alice"}}, iterErr: cause}
		got, err := (&Store{pool: &scriptedDB{rows: rows}}).AccessReview(t.Context(), "acme")
		if !reflect.DeepEqual(got, rows.values) || !errors.Is(err, cause) || !rows.closed {
			t.Fatalf("rows=%+v, error=%v, closed=%v", got, err, rows.closed)
		}
	})
	t.Run("empty result closes rows", func(t *testing.T) {
		rows := &reviewRows{}
		got, err := (&Store{pool: &scriptedDB{rows: rows}}).AccessReview(t.Context(), "")
		if got != nil || err != nil || !rows.closed {
			t.Fatalf("rows=%+v, error=%v, closed=%v", got, err, rows.closed)
		}
	})
}
