package arbor

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
)

// ReadPostgresCatalogsLockFree is what the schema check reads from the
// catalogs alone (the indexes of the live schema and its routines'
// signatures and definitions), under a one second lock_timeout, so a read
// that waited for a lock fails: the external tests call it while a table is
// held exclusively.
func ReadPostgresCatalogsLockFree(ctx context.Context, pool *pgxpool.Pool) (indexes, routines int, err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '1s'"); err != nil {
		return 0, 0, err
	}
	var schema, database string
	if err := tx.QueryRow(ctx, `SELECT current_schema(), current_database()`).Scan(&schema, &database); err != nil {
		return 0, 0, err
	}
	objs, err := postgresObjects(ctx, tx, schema, database, false)
	if err != nil {
		return 0, 0, err
	}
	var names []string
	for n := range postgres.ExpectedRoutines() {
		names = append(names, n)
	}
	rs, err := routineSignatures(ctx, tx, schema, names)
	if err != nil {
		return 0, 0, err
	}
	return len(objs.indexes), len(rs), nil
}

// ReadPostgresViewColumnsLockFree is the live schema's views' columns as the
// check reads them, under a one second lock_timeout.
func ReadPostgresViewColumnsLockFree(ctx context.Context, pool *pgxpool.Pool) (map[string][]string, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '1s'"); err != nil {
		return nil, err
	}
	var schema, database string
	if err := tx.QueryRow(ctx, `SELECT current_schema(), current_database()`).Scan(&schema, &database); err != nil {
		return nil, err
	}
	objs, err := postgresObjects(ctx, tx, schema, database, false)
	return objs.viewCols, err
}

// SchemaStoreNames is the stores the schema check lists.
func SchemaStoreNames() []string {
	var out []string
	for _, s := range schemaStores() {
		out = append(out, s.name)
	}
	return out
}

// CheckSchemaOf is the check of the store named, on a coordination store.
func CheckSchemaOf(ctx context.Context, coord domain.CoordinationStore, name string) error {
	return checkSchema(ctx, coord, name)
}

// ReadPostgresDefsLockFree is the live schema's definitions (defaults,
// constraints, collations, sequences, identities, invalid indexes) as the
// check reads them, counted by kind, under a one second lock_timeout.
func ReadPostgresDefsLockFree(ctx context.Context, pool *pgxpool.Pool) (map[string]int, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '1s'"); err != nil {
		return nil, err
	}
	var schema string
	if err := tx.QueryRow(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		return nil, err
	}
	defs, err := readPostgresDefs(ctx, tx, schema)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for k := range defs {
		out[k.kind]++
	}
	return out, nil
}
