package arbor

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	memsqlite "github.com/loaapp/arbor/module/memory/store/sqlite"
	"github.com/loaapp/arbor/store/sqlite"
)

// The schema check (schema_check.go): a node refuses a database an older
// Arbor made, and says which table and column differ.

// seedSQLite makes the file at path from ddl alone: the database a build
// whose DDL was ddl would have left.
func seedSQLite(t *testing.T, path string, ddl ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	for _, d := range ddl {
		_, err = db.Exec(d)
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())
}

// without is s with the first occurrence of line removed; the test fails
// when the line is not there (the DDL moved and the test with it).
func without(t *testing.T, s, line string) string {
	t.Helper()
	require.Contains(t, s, line)
	return strings.Replace(s, line, "", 1)
}

// openAll opens the stores of a node on cfg the way a boot does: the
// kernel's, then every plane's and module's, each through the root's
// constructor that checks it.
func openAll(ctx context.Context, cfg Config) (Stores, error) {
	st, err := openStores(ctx, cfg, nil)
	if err != nil {
		return Stores{}, err
	}
	for _, open := range []func(context.Context, domain.CoordinationStore) error{
		func(ctx context.Context, c domain.CoordinationStore) error {
			_, err := CatalogStore(ctx, c)
			return err
		},
		func(ctx context.Context, c domain.CoordinationStore) error {
			_, err := DirectoryStore(ctx, c)
			return err
		},
		func(ctx context.Context, c domain.CoordinationStore) error { _, err := SecretStore(ctx, c); return err },
		func(ctx context.Context, c domain.CoordinationStore) error {
			_, err := ArtifactsStore(ctx, c)
			return err
		},
		func(ctx context.Context, c domain.CoordinationStore) error { _, err := CodingStore(ctx, c); return err },
		func(ctx context.Context, c domain.CoordinationStore) error {
			_, err := ConnectionsStore(ctx, c)
			return err
		},
		func(ctx context.Context, c domain.CoordinationStore) error { _, err := MemoryStore(ctx, c); return err },
		func(ctx context.Context, c domain.CoordinationStore) error {
			_, err := OutboundStore(ctx, c)
			return err
		},
		func(ctx context.Context, c domain.CoordinationStore) error {
			_, err := QualityStore(ctx, c)
			return err
		},
		func(ctx context.Context, c domain.CoordinationStore) error {
			_, err := SchedulesStore(ctx, c)
			return err
		},
	} {
		if err := open(ctx, st.Coord); err != nil {
			_ = st.Close(ctx)
			return Stores{}, err
		}
	}
	return st, nil
}

func sqliteCfg(dir, path string) Config {
	return Config{Store: "sqlite:" + path, Ephemeral: "memory", DataDir: dir}
}

// requireOutdated is err as the refusal, with the one difference want
// ("<table>.<column>", code) among its details, and the database named.
func requireOutdated(t *testing.T, err error, database, field, code string) *domain.Error {
	t.Helper()
	de := domain.As(err)
	require.NotNil(t, de, "got %v", err)
	require.Equal(t, domain.CodeSchemaOutdated, de.Code)
	assert.False(t, de.Retryable)
	assert.Contains(t, de.Reason, "created by an older Arbor")
	assert.Contains(t, de.Reason, database)
	var got []string
	for _, d := range de.Details {
		got = append(got, d.Field+" "+d.Code)
		if d.Field == field && d.Code == code {
			return de
		}
	}
	require.Failf(t, "difference not reported", "want %s %s, details %v", field, code, got)
	return de
}

func TestSchemaCheck_AFreshSQLiteDatabaseBoots(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	st, err := openAll(ctx, sqliteCfg(dir, path))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
	// and the same file again: what this build made, this build opens
	st, err = openAll(ctx, sqliteCfg(dir, path))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
}

func TestSchemaCheck_AKernelDatabaseWithoutAColumnIsRefused(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	// the schema as it was before session.clock_offset_ms: a column no index
	// names, so the mutated DDL still builds
	seedSQLite(t, path, without(t, sqlite.Schema(), "    clock_offset_ms INTEGER NOT NULL DEFAULT 0,\n"))

	_, err := openStores(ctx, sqliteCfg(dir, path), nil)
	de := requireOutdated(t, err, path, "session.clock_offset_ms", "missing")
	assert.Len(t, de.Details, 1, "only the column that is missing")
}

// A database made before the session step (the agent's spawned_session_step
// and last_session_step, the outbox's uncarried) is refused, each column named.
func TestSchemaCheck_ADatabaseBeforeTheSessionStepIsRefused(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	seedSQLite(t, path, without(t, sqlite.Schema(), "    spawned_session_step INTEGER NOT NULL DEFAULT 0, last_session_step INTEGER NOT NULL DEFAULT 0,\n"))

	_, err := openStores(ctx, sqliteCfg(dir, path), nil)
	de := requireOutdated(t, err, path, "agent.spawned_session_step", "missing")
	requireOutdated(t, err, path, "agent.last_session_step", "missing")
	assert.Len(t, de.Details, 2, "only the two columns that are missing")
}

func TestSchemaCheck_AModuleTableWithoutAColumnIsRefused(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	seedSQLite(t, path, sqlite.Schema(), without(t, memsqlite.Schema(), "    written_by   TEXT    NOT NULL DEFAULT '',\n"))

	st, err := openStores(ctx, sqliteCfg(dir, path), nil) // the kernel's tables are this build's
	require.NoError(t, err)
	defer func() { _ = st.Close(ctx) }()
	_, err = MemoryStore(ctx, st.Coord)
	requireOutdated(t, err, path, "memory_note.written_by", "missing")
	// the stores whose tables are this build's are not refused
	_, err = CatalogStore(ctx, st.Coord)
	require.NoError(t, err)
}

func TestSchemaCheck_AnEntireTableMissingIsRefusedByTheComparer(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	diffs, err := compareSQLite(ctx, db, "CREATE TABLE t (a TEXT NOT NULL);")
	require.NoError(t, err)
	require.Len(t, diffs, 1)
	assert.Equal(t, domain.SchemaDiff("t", "missing", "table t is missing"), diffs[0])
}

// The check cannot pass silently: a database this build made is compared with
// the DDL as a later build will have it, so the PR that adds a column makes
// an old database refuse.
func TestSchemaCheck_ADDLThatChangesMakesTheOldDatabaseRefuse(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	st, err := openStores(ctx, sqliteCfg(dir, path), nil)
	require.NoError(t, err)
	defer func() { _ = st.Close(ctx) }()
	live := st.Coord.(*sqlite.Store).DB()

	ddl := sqlite.Schema()
	diffs, err := compareSQLite(ctx, live, ddl)
	require.NoError(t, err)
	require.Empty(t, diffs, "this build's database matches this build's DDL")

	for name, tc := range map[string]struct {
		mutate func(string) string
		want   domain.Detail
	}{
		"a column added": {
			func(s string) string {
				return strings.Replace(s, "    outcome TEXT,\n", "    outcome TEXT,\n    brand_new TEXT NOT NULL DEFAULT '',\n", 1)
			},
			domain.SchemaDiff("session.brand_new", "missing", "column brand_new (TEXT NOT NULL) is missing"),
		},
		"a type changed": {
			func(s string) string { return strings.Replace(s, "    outcome TEXT,\n", "    outcome INTEGER,\n", 1) },
			domain.SchemaDiff("session.outcome", "type", "expected INTEGER, found TEXT"),
		},
		"a column made NOT NULL": {
			func(s string) string {
				return strings.Replace(s, "    outcome TEXT,\n", "    outcome TEXT NOT NULL DEFAULT '',\n", 1)
			},
			domain.SchemaDiff("session.outcome", "type", "expected TEXT NOT NULL, found TEXT"),
		},
		"a column dropped": {
			// clock_offset_ms: a column no index names, so the mutated DDL still builds
			func(s string) string {
				return strings.Replace(s, "    clock_offset_ms INTEGER NOT NULL DEFAULT 0,\n", "", 1)
			},
			domain.SchemaDiff("session.clock_offset_ms", "extra", "column clock_offset_ms (INTEGER NOT NULL) is not one this Arbor creates"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			changed := tc.mutate(ddl)
			require.NotEqual(t, ddl, changed, "the DDL has the line the test changes")
			diffs, err := compareSQLite(ctx, live, changed)
			require.NoError(t, err)
			assert.Equal(t, []domain.Detail{tc.want}, diffs)
		})
	}
}

func TestSchemaCheck_EveryStoreIsListedOnceWithBothDrivers(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range schemaStores() {
		assert.False(t, seen[s.name], "%s is listed twice", s.name)
		seen[s.name] = true
		assert.NotEmpty(t, s.sqlite(), s.name)
		assert.NotEmpty(t, s.postgres(), s.name)
	}
	assert.Len(t, seen, 11)
}

func TestSplitSQL(t *testing.T) {
	got := splitSQL(`
-- a comment; with a semicolon
CREATE TABLE a (x text DEFAULT 'a;b', "y;z" int); /* block; comment */
CREATE FUNCTION f() RETURNS int AS $$ BEGIN RETURN 1; END; $$ LANGUAGE plpgsql;
CREATE FUNCTION g() RETURNS int AS $body$ SELECT 'x;y'; $body$ LANGUAGE sql;
SELECT $1;
;
CREATE INDEX i ON a (x)`)
	require.Len(t, got, 5)
	assert.Equal(t, `CREATE TABLE a (x text DEFAULT 'a;b', "y;z" int)`, got[0])
	assert.Contains(t, got[1], "RETURN 1; END;")
	assert.True(t, strings.HasSuffix(got[1], "LANGUAGE plpgsql"))
	assert.Contains(t, got[2], "'x;y';")
	assert.Equal(t, "SELECT $1", got[3])
	assert.Equal(t, "CREATE INDEX i ON a (x)", got[4])
}

func TestRunsInThrowawayOnlyTheTableStatements(t *testing.T) {
	for stmt, want := range map[string]bool{
		"CREATE TABLE IF NOT EXISTS t (a int)":         true,
		"create  unique index if not exists i on t(a)": true,
		"CREATE SEQUENCE IF NOT EXISTS s":              true,
		"CREATE EXTENSION IF NOT EXISTS pgcrypto":      false,
		"CREATE ROLE r":                              false,
		"GRANT SELECT ON t TO r":                     false,
		"REVOKE ALL ON t FROM r":                     false,
		"ALTER DATABASE d SET x = 1":                 false,
		"SET search_path TO public":                  false,
		"CREATE OR REPLACE FUNCTION f() RETURNS int": false,
	} {
		assert.Equal(t, want, runsInThrowaway(stmt), stmt)
	}
}

// The Postgres DDL of every store holds only what runs in the throwaway
// schema: nothing is skipped today (the test names a skipped statement, and
// whoever adds one sees that the comparison does not run it).
func TestEveryPostgresDDLRunsInTheThrowawaySchemaWhole(t *testing.T) {
	for _, s := range schemaStores() {
		for _, stmt := range splitSQL(s.postgres()) {
			assert.True(t, runsInThrowaway(stmt), "%s: %q is not run in the throwaway schema", s.name, firstWords(stmt))
		}
	}
}
