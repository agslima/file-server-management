package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type migrationExecutor interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func main() {
	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		dsn = "postgres://localhost:5432/fileengine?sslmode=disable"
	}

	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		panic(err)
	}
	defer pool.Close()

	if err := applyMigrations(context.Background(), pool, "db/migrations"); err != nil {
		panic(err)
	}
}

func applyMigrations(ctx context.Context, pool migrationExecutor, migDir string) error {
	entries, err := os.ReadDir(migDir)
	if err != nil {
		return err
	}

	files := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".sql" {
			continue
		}
		files = append(files, e.Name())
	}
	sort.Strings(files)

	for _, name := range files {
		b, err := os.ReadFile(filepath.Join(migDir, name)) // #nosec G304 -- names come from os.ReadDir(migDir)
		if err != nil {
			return err
		}
		fmt.Println("applying", name)
		if _, err := pool.Exec(ctx, string(b)); err != nil {
			return err
		}
	}

	fmt.Println("migrations applied")
	return nil
}
