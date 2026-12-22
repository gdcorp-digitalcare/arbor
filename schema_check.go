package arbor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	catpg "github.com/loaapp/arbor/catalog/store/postgres"
	catsqlite "github.com/loaapp/arbor/catalog/store/sqlite"
	dirpg "github.com/loaapp/arbor/directory/store/postgres"
	dirsqlite "github.com/loaapp/arbor/directory/store/sqlite"
	"github.com/loaapp/arbor/domain"
	artpg "github.com/loaapp/arbor/module/artifacts/store/postgres"
	artsqlite "github.com/loaapp/arbor/module/artifacts/store/sqlite"
	codingpg "github.com/loaapp/arbor/module/coding/store/postgres"
	codingsqlite "github.com/loaapp/arbor/module/coding/store/sqlite"
	connpg "github.com/loaapp/arbor/module/connections/store/postgres"
	connsqlite "github.com/loaapp/arbor/module/connections/store/sqlite"
	mempg "github.com/loaapp/arbor/module/memory/store/postgres"
	memsqlite "github.com/loaapp/arbor/module/memory/store/sqlite"
	outpg "github.com/loaapp/arbor/module/outbound/store/postgres"
	outsqlite "github.com/loaapp/arbor/module/outbound/store/sqlite"
	qualitypg "github.com/loaapp/arbor/module/quality/store/postgres"
	qualitysqlite "github.com/loaapp/arbor/module/quality/store/sqlite"
	schedpg "github.com/loaapp/arbor/module/schedules/store/postgres"
	schedsqlite "github.com/loaapp/arbor/module/schedules/store/sqlite"
	secpg "github.com/loaapp/arbor/secrets/store/postgres"
	secsqlite "github.com/loaapp/arbor/secrets/store/sqlite"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// The schema check: a node refuses to start on a database an older Arbor
// made. Every store creates its tables with CREATE TABLE IF NOT EXISTS,
// which never adds a column to a table that exists, so a database made
// before a column was added fails later, in a query, with "no such column".
// After each store has run its own create, this compares the database with
// what the store's DDL creates: the same DDL run in a throwaway database
// (SQLite: an in-memory one; Postgres: a schema made and rolled back inside
// one transaction), table by table, column by column. It only compares and
// refuses (conflict.schema_outdated); it migrates and repairs nothing
// (CLAUDE.md, no backwards compatibility). Not compared: indexes, the
// functions of the stores but the kernel's (their names, kinds and counts are
// compared: store/postgres RoutineDiffs), and tables the database has that no store creates.
// What a table is made of beyond its columns' types (defaults, constraints,
// collations, sequences, identity columns, an invalid index; on SQLite the
// table's statement) is schema_defs.go's.
//
// Where it runs: openCoord and openPostgres for the kernel's tables, and the
// root's constructor of every other store (CatalogStore, DirectoryStore,
// SecretStore, ArtifactsStore, CodingStore, ConnectionsStore, MemoryStore,
// OutboundStore, QualityStore, SchedulesStore) right after it has created
// its own, so every command that opens a store goes through it.
// internal/boundaries (TestEveryStoreSchemaIsChecked) fails when a store
// package with a schema is not listed here.

// schemaStore is one store's table DDL for each SQL driver, as the store's
// own package exports it.
type schemaStore struct {
	name     string
	sqlite   func() string
	postgres func() string
}

// schemaStores is every SQL store the node opens: the kernel's, the planes'
// and the modules'. A function, not a variable: the root holds no mutable
// state.
func schemaStores() []schemaStore {
	return []schemaStore{
		{"kernel", sqlite.Schema, postgres.Schema},
		{"catalog", catsqlite.Schema, catpg.Schema},
		{"directory", dirsqlite.Schema, dirpg.Schema},
		{"secrets", secsqlite.Schema, secpg.Schema},
		{"artifacts", artsqlite.Schema, artpg.Schema},
		{"coding", codingsqlite.Schema, codingpg.Schema},
		{"connections", connsqlite.Schema, connpg.Schema},
		{"memory", memsqlite.Schema, mempg.Schema},
		{"outbound", outsqlite.Schema, outpg.Schema},
		{"quality", qualitysqlite.Schema, qualitypg.Schema},
		{"schedules", schedsqlite.Schema, schedpg.Schema},
	}
}

// checkSchema compares the tables the store named creates with the live
// database coord holds: nil when they match (and for a coordination store
// that is in process), conflict.schema_outdated naming each difference
// otherwise.
func checkSchema(ctx context.Context, coord domain.CoordinationStore, name string) error {
	var store *schemaStore
	for _, s := range schemaStores() {
		if s.name == name {
			s := s
			store = &s
			break
		}
	}
	if store == nil {
		return domain.Internal("schema check: unknown store "+name, nil)
	}
	switch c := coord.(type) {
	case *sqlite.Store:
		diffs, err := compareSQLite(ctx, c.DB(), store.sqlite())
		if err != nil {
			return err
		}
		if len(diffs) > 0 {
			return domain.SchemaOutdated(c.Path(), diffs)
		}
	case *postgres.CoordinationStore:
		procs := ""
		if name == "kernel" {
			procs = postgres.Procs()
		}
		res, err := comparePostgres(ctx, c.Pool(), store.postgres(), procs, procs != "")
		if err != nil {
			return err
		}
		diffs := res.diffs
		if name == "kernel" {
			// the kernel's routines too (002_procs.sql, applied by CREATE OR
			// REPLACE: a routine an older Arbor made under another signature
			// stays beside the new one)
			extra, missing, err := c.RoutineDiffs(ctx)
			if err != nil {
				return err
			}
			diffs = append(diffs, extra...)
			// a routine that is missing is a migrate's to create
			res.bodies = append(res.bodies, missing...)
		}
		// schema_outdated means exactly "CREATE OR REPLACE cannot bring this
		// database up": tables, columns, indexes, a routine's or view's
		// signature that cannot be replaced, a routine beside this binary's.
		// procedures_outdated means exactly "arbor admin migrate will": a
		// body, a missing routine or view, a changed default, trailing view
		// columns. The first decides alone.
		if len(diffs) > 0 {
			return domain.SchemaOutdated(res.database, diffs)
		}
		if len(res.bodies) > 0 {
			return domain.ProceduresOutdated(res.database, res.bodies)
		}
	}
	return nil
}

// schemaShape is a set of tables: table, then column, then its signature
// (the declared type and whether NOT NULL).
type schemaShape map[string]map[string]string

func (s schemaShape) add(table, column, typ string, notNull bool) {
	cols := s[table]
	if cols == nil {
		cols = map[string]string{}
		s[table] = cols
	}
	sig := typ
	if notNull {
		sig += " NOT NULL"
	}
	cols[column] = sig
}

// diffShapes lists what live lacks or holds otherwise than expected, for the
// tables expected has, in a fixed order.
func diffShapes(expected, live schemaShape) []domain.Detail {
	var tables []string
	for t := range expected {
		tables = append(tables, t)
	}
	sort.Strings(tables)
	var out []domain.Detail
	for _, t := range tables {
		have, ok := live[t]
		if !ok {
			out = append(out, domain.SchemaDiff(t, "missing", "table "+t+" is missing"))
			continue
		}
		var cols []string
		for c := range expected[t] {
			cols = append(cols, c)
		}
		sort.Strings(cols)
		for _, c := range cols {
			found, ok := have[c]
			switch {
			case !ok:
				out = append(out, domain.SchemaDiff(t+"."+c, "missing", "column "+c+" ("+expected[t][c]+") is missing"))
			case found != expected[t][c]:
				out = append(out, domain.SchemaDiff(t+"."+c, "type", "expected "+expected[t][c]+", found "+found))
			}
		}
		var extra []string
		for c := range have {
			if _, ok := expected[t][c]; !ok {
				extra = append(extra, c)
			}
		}
		sort.Strings(extra)
		for _, c := range extra {
			out = append(out, domain.SchemaDiff(t+"."+c, "extra", "column "+c+" ("+have[c]+") is not one this Arbor creates"))
		}
	}
	return out
}

// sqliteShape is every table of db (the sqlite_ ones aside), the generated
// columns included.
func sqliteShape(ctx context.Context, db *sql.DB) (schemaShape, error) {
	rows, err := db.QueryContext(ctx, `SELECT m.name, x.name, x.type, x."notnull"
  FROM sqlite_master m JOIN pragma_table_xinfo(m.name) x
 WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return nil, schemaFail(ctx, "read sqlite tables", err)
	}
	defer rows.Close()
	out := schemaShape{}
	for rows.Next() {
		var table, column, typ string
		var notNull int
		if err := rows.Scan(&table, &column, &typ, &notNull); err != nil {
			return nil, schemaFail(ctx, "read sqlite tables", err)
		}
		out.add(table, column, strings.ToUpper(strings.TrimSpace(typ)), notNull != 0)
	}
	if err := rows.Err(); err != nil {
		return nil, schemaFail(ctx, "read sqlite tables", err)
	}
	return out, nil
}

// objectShape is the views and the indexes of a database: a view by its
// name and SQL, an index by its name, its table and its SQL, each with
// whitespace collapsed (sqlite_master keeps the statement as written).
type objectShape struct {
	views    map[string]string
	indexes  map[string][2]string // name -> table, definition
	viewCols map[string][]string  // Postgres: a view's columns in order, "name type"
}

func squeeze(sql string) string { return strings.Join(strings.Fields(sql), " ") }

// sqliteObjects is every view and every index with SQL of db (the ones a
// constraint makes have none).
func sqliteObjects(ctx context.Context, db *sql.DB) (objectShape, error) {
	rows, err := db.QueryContext(ctx, `SELECT type, name, tbl_name, sql FROM sqlite_master
 WHERE type IN ('view', 'index') AND sql IS NOT NULL`)
	if err != nil {
		return objectShape{}, schemaFail(ctx, "read sqlite views and indexes", err)
	}
	defer rows.Close()
	out := objectShape{views: map[string]string{}, indexes: map[string][2]string{}}
	for rows.Next() {
		var typ, name, table, def string
		if err := rows.Scan(&typ, &name, &table, &def); err != nil {
			return objectShape{}, schemaFail(ctx, "read sqlite views and indexes", err)
		}
		if typ == "view" {
			out.views[name] = squeeze(def)
		} else {
			out.indexes[name] = [2]string{table, squeeze(def)}
		}
	}
	if err := rows.Err(); err != nil {
		return objectShape{}, schemaFail(ctx, "read sqlite views and indexes", err)
	}
	return out, nil
}

// diffViews lists the views of expected that live lacks or holds otherwise.
// A view live has that expected does not is not named: which store made it
// is not known.
func diffViews(expected, live objectShape) []domain.Detail {
	var names []string
	for n := range expected.views {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []domain.Detail
	for _, n := range names {
		have, ok := live.views[n]
		switch {
		case !ok:
			out = append(out, domain.SchemaDiff("view "+n, "missing", "view "+n+" is missing"))
		case have != expected.views[n]:
			out = append(out, domain.SchemaDiff("view "+n, "body", "its definition differs from the one this Arbor creates"))
		}
	}
	return out
}

// diffIndexes lists the indexes of expected that live lacks or holds
// otherwise, and those live has on a table expected has that expected does
// not: an index is created IF NOT EXISTS and nothing replaces it.
//
// On Postgres the definition is built from the catalogs, and the stored
// predicate and expression trees carry attribute numbers and type oids, not
// names: the numbers are replaced by the columns' names (namedTree), the
// oids are those of pg_catalog's types and operators, the same in every
// schema. The comparison is right only while no index names a schema-local
// type (a CREATE TYPE or DOMAIN of a store's own: its oid differs from the
// throwaway's; TestSchemaDefs_NoPostgresStoreCreatesWhatTheCheckDoesNotCompare
// fails the day a store makes one).
func diffIndexes(expected, live objectShape, tables schemaShape) []domain.Detail {
	var names []string
	for n := range expected.indexes {
		names = append(names, n)
	}
	for n, ix := range live.indexes {
		if _, ok := expected.indexes[n]; !ok {
			if _, mine := tables[ix[0]]; mine {
				names = append(names, n)
			}
		}
	}
	sort.Strings(names)
	var out []domain.Detail
	for _, n := range names {
		want, wantOK := expected.indexes[n]
		have, haveOK := live.indexes[n]
		switch {
		case !haveOK:
			out = append(out, domain.SchemaDiff("index "+n+" on "+want[0], "missing", "index "+n+" is missing"))
		case !wantOK:
			out = append(out, domain.SchemaDiff("index "+n+" on "+have[0], "extra", "index "+n+" is not one this Arbor creates: drop the index, or delete the database"))
		case have != want:
			out = append(out, domain.SchemaDiff("index "+n+" on "+want[0], "type", "expected "+want[1]+", found "+have[1]))
		}
	}
	return out
}

// compareSQLite runs ddl in an in-memory database of its own and compares
// the tables it makes with those of the live db.
func compareSQLite(ctx context.Context, live *sql.DB, ddl string) ([]domain.Detail, error) {
	fresh, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, schemaFail(ctx, "open the throwaway sqlite database", err)
	}
	defer fresh.Close()
	fresh.SetMaxOpenConns(1) // one connection is the one in-memory database
	if _, err := fresh.ExecContext(ctx, ddl); err != nil {
		return nil, schemaFail(ctx, "run the DDL in the throwaway sqlite database", err)
	}
	expected, err := sqliteShape(ctx, fresh)
	if err != nil {
		return nil, err
	}
	have, err := sqliteShape(ctx, live)
	if err != nil {
		return nil, err
	}
	diffs := diffShapes(expected, have)
	wantObjects, err := sqliteObjects(ctx, fresh)
	if err != nil {
		return nil, err
	}
	haveObjects, err := sqliteObjects(ctx, live)
	if err != nil {
		return nil, err
	}
	diffs = append(diffs, diffViews(wantObjects, haveObjects)...)
	diffs = append(diffs, diffIndexes(wantObjects, haveObjects, expected)...)
	wantSQL, err := sqliteTableSQL(ctx, fresh)
	if err != nil {
		return nil, err
	}
	haveSQL, err := sqliteTableSQL(ctx, live)
	if err != nil {
		return nil, err
	}
	return append(diffs, diffTableSQL(wantSQL, haveSQL, shapeDiffTables(expected, have))...), nil
}

// postgresResult is what a Postgres comparison found: the differences, the
// database's name (never a credential) and the statements of the DDL it did
// not run in the throwaway schema.
type postgresResult struct {
	diffs    []domain.Detail
	bodies   []domain.Detail // routines and views whose body differs: a migrate's to fix
	database string
	skipped  []string
}

// postgresShape is the base tables of one schema.
func postgresShape(ctx context.Context, tx pgx.Tx, schema string) (schemaShape, error) {
	rows, err := tx.Query(ctx, `SELECT c.table_name, c.column_name, c.udt_name, c.is_nullable
  FROM information_schema.columns c
  JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name
 WHERE c.table_schema = $1 AND t.table_type = 'BASE TABLE'`, schema)
	if err != nil {
		return nil, schemaFail(ctx, "read postgres tables", err)
	}
	defer rows.Close()
	out := schemaShape{}
	for rows.Next() {
		var table, column, typ, nullable string
		if err := rows.Scan(&table, &column, &typ, &nullable); err != nil {
			return nil, schemaFail(ctx, "read postgres tables", err)
		}
		out.add(table, column, typ, nullable == "NO")
	}
	if err := rows.Err(); err != nil {
		return nil, schemaFail(ctx, "read postgres tables", err)
	}
	return out, nil
}

// postgresObjects is the indexes of one schema (name, table, and a
// description of each built from the catalogs) and, when views is asked, its
// views (definition).
//
// The indexes are read lock-free: pg_index, pg_class, pg_am and
// pg_attribute rows, with the predicate and the expressions as the stored
// node trees (indpred::text, indexprs::text: columns by number, types and
// operators by oid, the same in every schema of a database; no relation oid
// and no location). Neither pg_get_indexdef nor pg_get_expr will do: both
// open the table (ACCESS SHARE) once an expression names a column, measured
// under a held ACCESS EXCLUSIVE.
// A view's definition has no such form (pg_get_viewdef takes ACCESS SHARE on
// the tables the view selects from, and pg_rewrite's stored tree carries
// relation oids that differ between two schemas), so the views are read
// under a short lock_timeout, twice at most; a table held exclusively that
// long makes the open unavailable (retryable), never a check that did not run.
func postgresObjects(ctx context.Context, tx pgx.Tx, schema, database string, views bool) (objectShape, error) {
	out := objectShape{views: map[string]string{}, indexes: map[string][2]string{}, viewCols: map[string][]string{}}
	rows, err := tx.Query(ctx, `SELECT ic.relname, tc.relname, concat_ws(' | ', am.amname, i.indisunique::text, i.indisprimary::text, i.indnkeyatts::text,
       i.indclass::text, i.indcollation::text, i.indoption::text,
       coalesce((SELECT string_agg(coalesce(a.attname::text, '#'), ',' ORDER BY k.ord)
                   FROM unnest(i.indkey::int2[]) WITH ORDINALITY k(attnum, ord)
                   LEFT JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum), ''),
       coalesce(i.indexprs::text, ''), coalesce(i.indpred::text, ''), coalesce(ic.reloptions::text, ''))
  FROM pg_index i
  JOIN pg_class ic ON ic.oid = i.indexrelid
  JOIN pg_class tc ON tc.oid = i.indrelid
  JOIN pg_am am ON am.oid = ic.relam
 WHERE ic.relnamespace = (SELECT oid FROM pg_namespace WHERE nspname = $1)`, schema)
	if err != nil {
		return out, schemaFail(ctx, "read postgres indexes", err)
	}
	for rows.Next() {
		var name, table, def string
		if err := rows.Scan(&name, &table, &def); err != nil {
			rows.Close()
			return out, schemaFail(ctx, "read postgres indexes", err)
		}
		out.indexes[name] = [2]string{table, def}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, schemaFail(ctx, "read postgres indexes", err)
	}
	// the trees name columns by number: a table numbered otherwise than its
	// DDL (a column dropped before the others) is the same table, so they
	// are compared by the columns' names, as the definitions of schema_defs.go
	columns, err := readColumnNumbers(ctx, tx, schema)
	if err != nil {
		return out, err
	}
	for name, ix := range out.indexes {
		out.indexes[name] = [2]string{ix[0], namedTree(ix[1], columns[ix[0]], nil)}
	}
	// a view's columns are catalog rows of the view's own relation (no
	// deparse, no lock on the tables it selects from)
	crows, err := tx.Query(ctx, `SELECT c.relname, array_agg(a.attname::text || ' ' || format_type(a.atttypid, a.atttypmod) ORDER BY a.attnum)
  FROM pg_class c JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
 WHERE c.relkind = 'v' AND c.relnamespace = (SELECT oid FROM pg_namespace WHERE nspname = $1) GROUP BY c.relname`, schema)
	if err != nil {
		return out, schemaFail(ctx, "read postgres view columns", err)
	}
	for crows.Next() {
		var name string
		var cols []string
		if err := crows.Scan(&name, &cols); err != nil {
			crows.Close()
			return out, schemaFail(ctx, "read postgres view columns", err)
		}
		out.viewCols[name] = cols
	}
	crows.Close()
	if err := crows.Err(); err != nil {
		return out, schemaFail(ctx, "read postgres view columns", err)
	}
	if !views {
		return out, nil
	}
	if _, err := tx.Exec(ctx, "SAVEPOINT arbor_views"); err != nil {
		return out, schemaFail(ctx, "read postgres views", err)
	}
	var lastLock *pgconn.PgError
	for try := 0; try < viewReadTries; try++ {
		if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '"+viewLockTimeout+"'"); err != nil {
			return out, schemaFail(ctx, "read postgres views", err)
		}
		v, err := readViews(ctx, tx, schema)
		if err == nil {
			out.views = v
			if _, err := tx.Exec(ctx, "RELEASE SAVEPOINT arbor_views"); err != nil {
				return out, schemaFail(ctx, "read postgres views", err)
			}
			if _, err := tx.Exec(ctx, "RESET lock_timeout"); err != nil {
				return out, schemaFail(ctx, "read postgres views", err)
			}
			return out, nil
		}
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != "55P03" { // lock_not_available
			return out, schemaFail(ctx, "read postgres views", err)
		}
		lastLock = pe
		if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT arbor_views"); err != nil {
			return out, schemaFail(ctx, "read postgres views", err)
		}
	}
	rel := ""
	if lastLock.TableName != "" {
		rel = " (relation " + lastLock.TableName + ")"
	}
	return out, domain.Unavailable("the database's definitions could not be read: a table is locked exclusively"+rel+
		"; try again once it is released (database: "+database+")", lastLock)
}

// viewReadTries and viewLockTimeout bound the wait for the tables a view
// selects from: two tries of 1.5 s.
const (
	viewReadTries   = 2
	viewLockTimeout = "1500ms"
)

func readViews(ctx context.Context, tx pgx.Tx, schema string) (map[string]string, error) {
	out := map[string]string{}
	vrows, err := tx.Query(ctx, `SELECT viewname, pg_get_viewdef((quote_ident(schemaname) || '.' || quote_ident(viewname))::regclass, true) FROM pg_views WHERE schemaname = $1`, schema)
	if err != nil {
		return nil, err
	}
	defer vrows.Close()
	for vrows.Next() {
		var name, def string
		if err := vrows.Scan(&name, &def); err != nil {
			return nil, err
		}
		out[name] = def
	}
	return out, vrows.Err()
}

// comparePostgres runs ddl's table statements in a schema made for the
// purpose inside one transaction, reads it and the live schema, and rolls
// the transaction back, so nothing of the throwaway outlives the call. The
// search path is set to that schema alone, so an unqualified name in the
// DDL can never reach a live table. The schema is named for the
// connection's backend pid, so two nodes checking at once each have their
// own. What the transaction locks is the throwaway's own objects and the
// catalogs' rows for them (CREATE SCHEMA, CREATE TABLE: row-exclusive on
// pg_namespace, pg_class, ..., which do not conflict with each other);
// nothing on a live table, and the reads are of information_schema, which
// takes no lock on the tables it describes.
//
// procs, when not empty, is a procedures file (002_procs.sql) run in the
// throwaway schema after the tables, and the live schema's routines and
// views are compared with what it made: a routine under the same name and
// argument types with another argument list, return type or kind is a
// difference (CREATE OR REPLACE cannot change them), and a body or a view
// that differs is res.bodies (a migrate replaces them). Nothing of it runs
// when the live schema holds none of the file's routines.
func comparePostgres(ctx context.Context, pool *pgxpool.Pool, ddl, procs string, bodies bool) (postgresResult, error) {
	var res postgresResult
	tx, err := pool.Begin(ctx)
	if err != nil {
		return res, schemaFail(ctx, "begin", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var liveSchema string
	var pid int
	if err := tx.QueryRow(ctx, `SELECT current_schema(), current_database(), pg_backend_pid()`).Scan(&liveSchema, &res.database, &pid); err != nil {
		return res, schemaFail(ctx, "read the live schema's name", err)
	}
	have, err := postgresShape(ctx, tx, liveSchema)
	if err != nil {
		return res, err
	}
	haveDefs, err := readPostgresDefs(ctx, tx, liveSchema)
	if err != nil {
		return res, err
	}
	var names []string
	var liveRoutines map[[2]string]routineSignature
	if procs != "" {
		for n := range postgres.ExpectedRoutines() {
			names = append(names, n)
		}
		sort.Strings(names)
		if liveRoutines, err = routineSignatures(ctx, tx, liveSchema, names); err != nil {
			return res, err
		}
	}
	// a database that holds none of this binary's routines has no view of
	// its to compare, and a view is read only under a lock that may wait
	haveObjects, err := postgresObjects(ctx, tx, liveSchema, res.database, bodies && len(liveRoutines) > 0)
	if err != nil {
		return res, err
	}
	// named for the server's backend of this connection (pg_backend_pid(), not
	// the OS process: two nodes in one process hold two connections), so no two
	// concurrent checks ever contend for a schema name
	throwaway := pgx.Identifier{fmt.Sprintf("arbor_schemacheck_%d", pid)}.Sanitize()
	if _, err := tx.Exec(ctx, "CREATE SCHEMA "+throwaway); err != nil {
		return res, schemaFail(ctx, "create the throwaway schema", err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL search_path TO "+throwaway); err != nil {
		return res, schemaFail(ctx, "set the search path", err)
	}
	for _, stmt := range splitSQL(ddl) {
		if !runsInThrowaway(stmt) {
			res.skipped = append(res.skipped, firstWords(stmt))
			continue
		}
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return res, schemaFail(ctx, "run the DDL in the throwaway schema ("+firstWords(stmt)+")", err)
		}
	}
	expected, err := postgresShape(ctx, tx, strings.Trim(throwaway, `"`))
	if err != nil {
		return res, err
	}
	res.diffs = diffShapes(expected, have)
	wantObjects, err := postgresObjects(ctx, tx, strings.Trim(throwaway, `"`), res.database, false)
	if err != nil {
		return res, err
	}
	res.diffs = append(res.diffs, diffIndexes(wantObjects, haveObjects, expected)...)
	wantDefs, err := readPostgresDefs(ctx, tx, strings.Trim(throwaway, `"`))
	if err != nil {
		return res, err
	}
	res.diffs = append(res.diffs, diffDefs(wantDefs, haveDefs, expected, shapeDiffTables(expected, have))...)
	if procs != "" && len(liveRoutines) > 0 {
		if _, err := tx.Exec(ctx, procs); err != nil {
			return res, schemaFail(ctx, "run the procedures in the throwaway schema", err)
		}
		wantRoutines, err := routineSignatures(ctx, tx, strings.Trim(throwaway, `"`), names)
		if err != nil {
			return res, err
		}
		sig, routineBodies := diffRoutines(liveRoutines, wantRoutines)
		res.diffs = append(res.diffs, sig...)
		res.bodies = append(res.bodies, routineBodies...)
		procViews, err := postgresObjects(ctx, tx, strings.Trim(throwaway, `"`), res.database, bodies)
		if err != nil {
			return res, err
		}
		res.diffs = append(res.diffs, diffViewColumns(procViews, haveObjects)...)
		if bodies {
			res.bodies = append(res.bodies, diffPostgresViews(procViews, haveObjects)...)
		}
	}
	return res, nil
}

// diffViewColumns names the views of expected whose live columns CREATE OR
// REPLACE VIEW would refuse to change (42P16): a column renamed, retyped,
// reordered or dropped. Only columns added at the end are accepted, so the
// live columns must be a prefix of the expected ones; that is a schema
// difference, the database is deleted.
func diffViewColumns(expected, live objectShape) []domain.Detail {
	var names []string
	for n := range expected.viewCols {
		if _, ok := live.viewCols[n]; ok {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var out []domain.Detail
	for _, n := range names {
		want, have := expected.viewCols[n], live.viewCols[n]
		prefix := len(have) <= len(want)
		for i := 0; prefix && i < len(have); i++ {
			prefix = have[i] == want[i]
		}
		if !prefix {
			out = append(out, domain.SchemaDiff("view "+n, "type", fmt.Sprintf("expected columns (%s), found (%s): CREATE OR REPLACE VIEW cannot rename, retype, reorder or drop columns",
				strings.Join(want, ", "), strings.Join(have, ", "))))
		}
	}
	return out
}

// diffPostgresViews names the views the procedures file made that the live
// schema lacks or holds with another definition.
func diffPostgresViews(expected, live objectShape) []domain.Detail {
	var out []domain.Detail
	for _, d := range diffViews(expected, live) {
		msg := "its definition differs from the one this Arbor creates"
		if d.Code == "missing" {
			msg = "it is missing"
		}
		out = append(out, domain.ProcedureDiff(d.Field, msg))
	}
	return out
}

// throwawayStatements are the statements a DDL may hold that run in the
// throwaway schema: what makes tables and what they need. Anything else
// (CREATE EXTENSION, CREATE ROLE, GRANT, REVOKE, ALTER DATABASE, a SET,
// functions and procedures) is database-wide or not a table, and is
// skipped, never run; the procedures are 002_procs.sql, applied by CREATE OR
// REPLACE at every migrate.
var throwawayStatements = []string{
	"CREATE TABLE", "CREATE UNLOGGED TABLE", "CREATE INDEX", "CREATE UNIQUE INDEX", "CREATE SEQUENCE",
	"CREATE TYPE", "CREATE DOMAIN", "CREATE VIEW", "ALTER TABLE", "ALTER SEQUENCE",
}

func runsInThrowaway(stmt string) bool {
	head := strings.ToUpper(strings.Join(strings.Fields(stmt), " "))
	for _, p := range throwawayStatements {
		if strings.HasPrefix(head, p+" ") {
			return true
		}
	}
	return false
}

func firstWords(stmt string) string {
	f := strings.Fields(stmt)
	if len(f) > 4 {
		f = f[:4]
	}
	return strings.Join(f, " ")
}

// splitSQL splits a SQL text into its statements on the semicolons that end
// them, not those inside a quoted string, a quoted identifier, a dollar-quoted
// body ($$...$$, $tag$...$tag$) or a comment (-- to the end of the line,
// /* ... */). Comments are dropped; an empty statement is not returned.
func splitSQL(src string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '-' && strings.HasPrefix(src[i:], "--"):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '/' && strings.HasPrefix(src[i:], "/*"):
			depth := 0 // Postgres nests block comments
			for i < len(src) {
				switch {
				case strings.HasPrefix(src[i:], "/*"):
					depth++
					i += 2
				case strings.HasPrefix(src[i:], "*/"):
					depth--
					i += 2
				default:
					i++
				}
				if depth == 0 {
					break
				}
			}
			cur.WriteByte(' ')
		case c == '\'' || c == '"':
			j := i + 1
			for j < len(src) {
				if src[j] == c {
					if j+1 < len(src) && src[j+1] == c { // a doubled quote is the quote
						j += 2
						continue
					}
					break
				}
				j++
			}
			if j < len(src) {
				j++
			}
			cur.WriteString(src[i:j])
			i = j
		case c == '$':
			if tag, ok := dollarTag(src[i:]); ok {
				end := strings.Index(src[i+len(tag):], tag)
				if end < 0 {
					cur.WriteString(src[i:])
					i = len(src)
					break
				}
				stop := i + len(tag) + end + len(tag)
				cur.WriteString(src[i:stop])
				i = stop
				break
			}
			cur.WriteByte(c)
			i++
		case c == ';':
			flush()
			i++
		default:
			cur.WriteByte(c)
			i++
		}
	}
	flush()
	return out
}

// dollarTag is the opening tag of a dollar-quoted string at the start of s
// ($$ or $name$), when there is one; $1 is a parameter, not a tag.
func dollarTag(s string) (string, bool) {
	for j := 1; j < len(s); j++ {
		switch ch := s[j]; {
		case ch == '$':
			return s[:j+1], true
		case ch == '_' || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (j > 1 && ch >= '0' && ch <= '9'):
		default:
			return "", false
		}
	}
	return "", false
}

// schemaFail is a failure of the check itself (not a difference found): the
// database could not be read or the DDL did not run.
func schemaFail(ctx context.Context, op string, err error) error {
	if ctx.Err() != nil {
		return domain.Unavailable("schema check: "+op, err)
	}
	return domain.Internal("schema check: "+op, err)
}

// routineSignature is one routine as the catalog holds it.
type routineSignature struct {
	args, result, kind, def string
	inNames                 string // the input parameters' names, in order
	defaults                int    // how many parameters have a default
}

// routineSignatures is the routines of schema named in names, by their
// identity (name and input argument types), each with its argument list
// (names, modes, defaults), result type, kind and definition (the header's
// schema name taken out, so two schemas' copies of one text are equal).
func routineSignatures(ctx context.Context, tx pgx.Tx, schema string, names []string) (map[[2]string]routineSignature, error) {
	rows, err := tx.Query(ctx, `SELECT p.proname, p.proargtypes::regtype[]::text, pg_get_function_arguments(p.oid), coalesce(pg_get_function_result(p.oid), ''), p.prokind::text,
		       pg_get_functiondef(p.oid), quote_ident(n.nspname) || '.' || quote_ident(p.proname) || '(', quote_ident(p.proname) || '(',
		       coalesce((SELECT string_agg(coalesce(u.nm, ''), ',' ORDER BY u.ord) FROM unnest(p.proargnames, p.proargmodes) WITH ORDINALITY u(nm, md, ord)
		                  WHERE coalesce(u.md::text, 'i') IN ('i', 'b', 'v')), ''), p.pronargdefaults::int
		  FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		 WHERE n.nspname = $1 AND p.prokind IN ('f', 'p') AND p.proname = ANY ($2)`, schema, names)
	if err != nil {
		return nil, schemaFail(ctx, "read postgres routines", err)
	}
	defer rows.Close()
	out := map[[2]string]routineSignature{}
	for rows.Next() {
		var name, types, qualified, bare string
		var sig routineSignature
		if err := rows.Scan(&name, &types, &sig.args, &sig.result, &sig.kind, &sig.def, &qualified, &bare, &sig.inNames, &sig.defaults); err != nil {
			return nil, schemaFail(ctx, "read postgres routines", err)
		}
		// "CREATE OR REPLACE FUNCTION <schema>.<name>(": the one place the
		// schema is spelled, as the server quotes it (quote_ident)
		sig.def = strings.Replace(sig.def, " "+qualified, " "+bare, 1)
		out[[2]string{name, types}] = sig
	}
	if err := rows.Err(); err != nil {
		return nil, schemaFail(ctx, "read postgres routines", err)
	}
	return out, nil
}

// diffRoutines compares the routines have holds with those want holds, by
// name and input argument types: another argument list, return type or kind
// is a signature difference (CREATE OR REPLACE refuses to change either, so
// a migrate would stop on it and an open would run on the old routine), the
// same signature with another definition is a body (a migrate replaces it).
// Routines under another signature are RoutineDiffs's.
func diffRoutines(have, want map[[2]string]routineSignature) (signatures, bodies []domain.Detail) {
	var keys [][2]string
	for k := range have {
		if _, ok := want[k]; ok {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	kinds := map[string]string{"f": "function", "p": "procedure"}
	for _, k := range keys {
		h, w := have[k], want[k]
		field := "routine " + k[0]
		switch {
		case h.kind != w.kind:
			signatures = append(signatures, domain.SchemaDiff(field, "type", fmt.Sprintf("%s(%s): expected a %s, found a %s", k[0], w.args, kinds[w.kind], kinds[h.kind])))
		case h.result != w.result:
			signatures = append(signatures, domain.SchemaDiff(field, "type", fmt.Sprintf("%s(%s): expected returns %s, found returns %s", k[0], w.args, w.result, h.result)))
		case h.inNames != w.inNames:
			signatures = append(signatures, domain.SchemaDiff(field, "type", fmt.Sprintf("%s: expected input parameters (%s), found (%s): CREATE OR REPLACE cannot rename one", k[0], w.inNames, h.inNames)))
		case h.defaults > w.defaults:
			signatures = append(signatures, domain.SchemaDiff(field, "type", fmt.Sprintf("%s(%s): found %d parameter defaults, expected %d: CREATE OR REPLACE cannot remove one", k[0], w.args, h.defaults, w.defaults)))
		case h.def != w.def:
			bodies = append(bodies, domain.ProcedureDiff(field, k[0]+"("+w.args+"): its definition differs from the one this Arbor creates"))
		}
	}
	return signatures, bodies
}

// routineSignatureDiffs names every routine of the live schema that this
// binary's 002_procs.sql defines under the same name and arguments but
// another return type or kind, or the same input parameter names and
// defaults it cannot take away, and every view whose columns it cannot
// change, before a migrate applies anything: CREATE OR REPLACE refuses each
// (42P13, 42809, 42P16) and the migrate would fail on it. The procedures are bootstrapped (after the kernel's tables) in a
// throwaway schema inside one transaction, rolled back, like the tables'
// check; the live schema is only read. Nothing is bootstrapped when the live
// schema holds none of the routines' names (a fresh database). Also returns
// the database's name.
func routineSignatureDiffs(ctx context.Context, pool *pgxpool.Pool) ([]domain.Detail, string, error) {
	res, err := comparePostgres(ctx, pool, postgres.Schema(), postgres.Procs(), false)
	if err != nil {
		return nil, "", err
	}
	var sig []domain.Detail
	for _, d := range res.diffs {
		if strings.HasPrefix(d.Field, "routine ") || strings.HasPrefix(d.Field, "view ") {
			sig = append(sig, d)
		}
	}
	return sig, res.database, nil
}

// checkRoutinesBeforeMigrate refuses (conflict.schema_outdated) a database
// whose routines CREATE OR REPLACE could not replace, before the migrate
// changes anything in it.
func checkRoutinesBeforeMigrate(ctx context.Context, pool *pgxpool.Pool) error {
	diffs, database, err := routineSignatureDiffs(ctx, pool)
	if err != nil {
		return err
	}
	if len(diffs) > 0 {
		return domain.SchemaOutdated(database, diffs)
	}
	return nil
}
