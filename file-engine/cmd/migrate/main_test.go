package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

type recordingExecutor struct {
	queries  []string
	contexts []context.Context
	failSQL  string
	err      error
}

func (db *recordingExecutor) Exec(ctx context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	db.queries = append(db.queries, sql)
	db.contexts = append(db.contexts, ctx)
	if sql == db.failSQL {
		return pgconn.CommandTag{}, db.err
	}
	return pgconn.NewCommandTag("CREATE TABLE"), nil
}

func writeMigration(t *testing.T, dir, name, sql string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(sql), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestApplyMigrationsOrdersSQLAndSkipsOtherEntries(t *testing.T) {
	dir := t.TempDir()
	writeMigration(t, dir, "020_second.sql", "SELECT 'second';\n")
	writeMigration(t, dir, "010_first.sql", "SELECT 'first';\nSELECT 'also first';\n")
	writeMigration(t, dir, "README.md", "not SQL")
	writeMigration(t, dir, "030_uppercase.SQL", "also ignored")
	if err := os.Mkdir(filepath.Join(dir, "000_directory.sql"), 0o700); err != nil {
		t.Fatal(err)
	}

	db := &recordingExecutor{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := applyMigrations(ctx, db, dir); err != nil {
		t.Fatal(err)
	}
	want := []string{"SELECT 'first';\nSELECT 'also first';\n", "SELECT 'second';\n"}
	if !reflect.DeepEqual(db.queries, want) {
		t.Fatalf("executed SQL = %q, want %q", db.queries, want)
	}
	for _, got := range db.contexts {
		if got != ctx {
			t.Fatal("migration executor did not receive the caller's context")
		}
	}
}

func TestApplyMigrationsStopsOnExecutionError(t *testing.T) {
	dir := t.TempDir()
	writeMigration(t, dir, "001.sql", "first")
	writeMigration(t, dir, "002.sql", "failing")
	writeMigration(t, dir, "003.sql", "must not execute")
	wantErr := errors.New("database rejected migration")
	db := &recordingExecutor{failSQL: "failing", err: wantErr}
	if err := applyMigrations(t.Context(), db, dir); !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want %v", err, wantErr)
	}
	if want := []string{"first", "failing"}; !reflect.DeepEqual(db.queries, want) {
		t.Fatalf("executed SQL = %q, want %q", db.queries, want)
	}
}

func TestApplyMigrationsFilesystemErrors(t *testing.T) {
	t.Run("missing directory", func(t *testing.T) {
		db := &recordingExecutor{}
		err := applyMigrations(t.Context(), db, filepath.Join(t.TempDir(), "missing"))
		if !errors.Is(err, os.ErrNotExist) || len(db.queries) != 0 {
			t.Fatalf("error = %v, executed SQL = %q", err, db.queries)
		}
	})
	t.Run("unreadable migration stops later files", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "001.sql")); err != nil {
			t.Fatal(err)
		}
		writeMigration(t, dir, "002.sql", "must not execute")
		db := &recordingExecutor{}
		err := applyMigrations(t.Context(), db, dir)
		if !errors.Is(err, os.ErrNotExist) || len(db.queries) != 0 {
			t.Fatalf("error = %v, executed SQL = %q", err, db.queries)
		}
	})
}

// pgxpool opens connections lazily, so empty directories exercise CLI setup
// without contacting a database, including when POSTGRES_DSN is unset.
func TestMainCommand(t *testing.T) {
	for _, tc := range []struct {
		name       string
		dsn        string
		missingDir bool
		wantPanic  string
	}{
		{name: "default DSN"},
		{name: "configured DSN", dsn: "postgres://fixture@127.0.0.1:1/fixture?sslmode=disable"},
		{name: "invalid DSN", dsn: "postgres://localhost:invalid/fixture", wantPanic: "port"},
		{name: "missing migration directory", missingDir: true, wantPanic: "db/migrations"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("POSTGRES_DSN", tc.dsn)
			if !tc.missingDir {
				if err := os.MkdirAll("db/migrations", 0o700); err != nil {
					t.Fatal(err)
				}
			}
			output, failure := invokeMain(t)
			if tc.wantPanic == "" {
				if failure != nil || output != "migrations applied\n" {
					t.Fatalf("panic = %v, output = %q", failure, output)
				}
				return
			}
			err, ok := failure.(error)
			if !ok || !strings.Contains(err.Error(), tc.wantPanic) || output != "" {
				t.Fatalf("panic = %v, output = %q, want error containing %q", failure, output, tc.wantPanic)
			}
		})
	}
}

func invokeMain(t *testing.T) (string, any) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	t.Cleanup(func() { _ = w.Close() })
	previous := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = previous }()
	var failure any
	func() {
		defer func() { failure = recover() }()
		main()
	}()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(output), failure
}
