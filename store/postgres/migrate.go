package postgres

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"sort"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/pgerr"
)

// sqlFiles is the embedded copy of the numbered migration files. The
// canonical files live in store/postgres/sql/ (Go embed cannot reach a
// parent directory); the repo-root sql/ is a symlink to that directory so
// `psql -f sql/001_schema.sql` keeps working.
//
//go:embed sql/*.sql
var sqlFiles embed.FS

// SQL returns the embedded migration files as a filesystem rooted at the
// directory holding the numbered .sql files.
func SQL() fs.FS {
	sub, err := fs.Sub(sqlFiles, "sql")
	if err != nil {
		panic(err) // embed layout is fixed at build time
	}
	return sub
}

// Migrate applies every *.sql file in sqlDir in filename order. Every file is
// written with CREATE OR REPLACE / IF NOT EXISTS so re-applying is safe. An
// empty sqlDir applies the embedded copy.
func Migrate(ctx context.Context, pool *pgxpool.Pool, sqlDir string) error {
	if sqlDir == "" {
		return MigrateFS(ctx, pool, SQL())
	}
	return MigrateFS(ctx, pool, os.DirFS(sqlDir))
}

// MigrateFS applies every *.sql file at the root of fsys in filename order.
// Each file runs as one multi-statement command, so a file applies fully or
// not at all.
func MigrateFS(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS) error {
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return fmt.Errorf("list sql files: %w", err)
	}
	sort.Strings(names)
	for _, name := range names {
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		if _, err := pool.Exec(ctx, string(body)); err != nil {
			if de := routineConflict(ctx, pool, name, err); de != nil {
				return de
			}
			return fmt.Errorf("apply %s: %w", name, mapErr(ctx, err))
		}
	}
	return nil
}

// Schema is the kernel's table DDL, 001_schema.sql exactly (its tables,
// indexes and the ledger sequence; the procedures are 002_procs.sql and
// are not part of it). The root compares it with the live database at open
// (schema_check.go) so a node refuses a database an older build made.
func Schema() string {
	b, err := fs.ReadFile(sqlFiles, "sql/001_schema.sql")
	if err != nil {
		panic(err) // embed layout is fixed at build time
	}
	return string(b)
}

// Procs is the kernel's procedures, 002_procs.sql exactly (functions,
// procedures and the views over the tables), as the root's routine check
// bootstraps them in a throwaway schema after Schema's tables.
func Procs() string {
	b, err := fs.ReadFile(sqlFiles, "sql/002_procs.sql")
	if err != nil {
		panic(err) // embed layout is fixed at build time
	}
	return string(b)
}

// routineConflict is conflict.schema_outdated for a CREATE OR REPLACE the
// server refused because the routine exists under another return type, input
// parameter name or fewer defaults (42P13 invalid_function_definition), or
// kind (42809 wrong_object_type), or the view under other columns (42P16
// invalid_table_definition): an older Arbor made it. It is the second net: the root checks the signatures
// before the migrate (arbor.Migrate), so this answers only for a caller of
// Migrate that did not. Nil for any other failure.
func routineConflict(ctx context.Context, pool *pgxpool.Pool, file string, err error) *domain.Error {
	class, pe := pgerr.Classify(ctx, err)
	if class != storeerr.Driver || (pe.Code != "42P13" && pe.Code != "42809" && pe.Code != "42P16") {
		return nil
	}
	var db string
	if pool.QueryRow(ctx, `SELECT current_database()`).Scan(&db) != nil {
		db = "(unknown)"
	}
	return domain.SchemaOutdated(db, []domain.Detail{domain.SchemaDiff("routine", "type", file+": "+pe.Message)})
}
