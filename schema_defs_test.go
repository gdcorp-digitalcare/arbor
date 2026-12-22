package arbor

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	memsqlite "github.com/loaapp/arbor/module/memory/store/sqlite"
	"github.com/loaapp/arbor/store/sqlite"
)

// The schema check compares what a table is made of beyond its columns' types
// (defaults, CHECK, UNIQUE, foreign keys, collations): on SQLite the table's
// own statement in sqlite_master, a comment and whitespace aside.

// A database this build made is not refused, store by store: the first open
// and the second of the same file (SQLite has no migrate; reopening is the
// path an upgraded node takes), every one of the stores the check lists.
func TestSchemaDefs_SQLiteEveryStoreChecksCleanOnFreshAndReopened(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	for pass := 0; pass < 2; pass++ {
		st, err := openAll(ctx, sqliteCfg(dir, path))
		require.NoError(t, err, "pass %d", pass)
		n := 0
		for _, s := range schemaStores() {
			require.NoError(t, checkSchema(ctx, st.Coord, s.name), "%s, pass %d", s.name, pass)
			n++
		}
		assert.Equal(t, 11, n)
		require.NoError(t, st.Close(ctx))
	}
}

// A comment or a change of whitespace in a store's DDL is not a difference.
func TestSchemaDefs_SQLiteACommentOrWhitespaceInTheDDLIsNotADifference(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	ddl := sqlite.Schema()
	older := strings.Replace(ddl, "CREATE TABLE IF NOT EXISTS session (\n    id TEXT PRIMARY KEY, external_id TEXT NOT NULL DEFAULT '',",
		"CREATE TABLE IF NOT EXISTS session (  -- an older comment\n    id TEXT   PRIMARY KEY,   /* and another */ external_id TEXT NOT NULL DEFAULT '',", 1)
	require.NotEqual(t, ddl, older, "the DDL moved and the test with it")
	seedSQLite(t, path, older)
	st, err := openStores(ctx, sqliteCfg(dir, path), nil)
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
}

func TestSchemaDefs_SQLiteATableWithAnotherDefinitionIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		from, to, shows string
	}{
		"a default": {"id TEXT PRIMARY KEY, external_id TEXT NOT NULL DEFAULT ''", "id TEXT PRIMARY KEY, external_id TEXT NOT NULL DEFAULT 'x'", "DEFAULT 'x'"},
		"a check":   {"CHECK (kind IN ('live', 'replay'))", "CHECK (kind IN ('live', 'replay', 'older'))", "'older'"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			path := filepath.Join(dir, "arbor.db")
			ddl := sqlite.Schema()
			require.Contains(t, ddl, tc.from, "the DDL moved and the test with it")
			seedSQLite(t, path, strings.Replace(ddl, tc.from, tc.to, 1))

			_, err := openStores(ctx, sqliteCfg(dir, path), nil)
			de := requireOutdated(t, err, path, "session", "definition")
			require.Len(t, de.Details, 1)
			assert.Contains(t, de.Details[0].Message, "expected", "the detail says what was expected")
			assert.Contains(t, de.Details[0].Message, "found", "and what was found")
			assert.Contains(t, de.Details[0].Message, tc.shows, "and shows the text that differs")
		})
	}
}

func TestSchemaDefs_SQLiteAModuleTableWithAnotherDefaultIsRefused(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	mem := memsqlite.Schema()
	older := strings.Replace(mem, "    written_by   TEXT    NOT NULL DEFAULT '',", "    written_by   TEXT    NOT NULL DEFAULT 'x',", 1)
	require.NotEqual(t, mem, older, "the DDL moved and the test with it")
	seedSQLite(t, path, sqlite.Schema(), older)
	st, err := openStores(ctx, sqliteCfg(dir, path), nil)
	require.NoError(t, err)
	defer func() { _ = st.Close(ctx) }()
	_, err = MemoryStore(ctx, st.Coord)
	requireOutdated(t, err, path, "memory_note", "definition")
}

// A table the column check already refuses is named once, by that check.
func TestSchemaDefs_SQLiteATableWithAColumnDifferenceIsNamedOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "arbor.db")
	seedSQLite(t, path, without(t, sqlite.Schema(), "    clock_offset_ms INTEGER NOT NULL DEFAULT 0,\n"))
	_, err := openStores(ctx, sqliteCfg(dir, path), nil)
	de := requireOutdated(t, err, path, "session.clock_offset_ms", "missing")
	assert.Len(t, de.Details, 1)
}

// What the check still does not compare: a store that creates a trigger would
// need the check extended first.
func TestSchemaDefs_NoSQLiteStoreCreatesATrigger(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := openAll(ctx, sqliteCfg(dir, filepath.Join(dir, "arbor.db")))
	require.NoError(t, err)
	defer func() { _ = st.Close(ctx) }()
	db := st.Coord.(*sqlite.Store).DB()
	names := sqliteTriggers(t, db)
	assert.Empty(t, names, "a store creates a trigger, which the schema check does not compare (schema_check.go): extend the check (sqlite_master, type 'trigger') before creating one")
}

func TestSchemaDefs_TheTriggerGuardSeesATrigger(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE t (a INTEGER); CREATE TRIGGER t_ins AFTER INSERT ON t BEGIN SELECT 1; END;`)
	require.NoError(t, err)
	assert.Equal(t, []string{"t_ins"}, sqliteTriggers(t, db))
}

func sqliteTriggers(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'trigger' ORDER BY name`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		out = append(out, n)
	}
	require.NoError(t, rows.Err())
	return out
}

// Two databases number their objects differently: the oid a regclass constant
// holds (a serial column's default) is the sequence's name in the comparison,
// and a column's number in a check's tree is its name.
func TestSchemaDefs_ANodeTreeNamesWhatTheDatabasesNumberDifferently(t *testing.T) {
	const tree = `{FUNCEXPR :funcid 1574 :args ({CONST :consttype 2205 :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull false :location -1 :constvalue 4 [ %s 0 0 0 0 0 0 ]}) :location -1}`
	a := namedTree(fmt.Sprintf(tree, "-9 64"), nil, []string{"t_id_seq"})
	b := namedTree(fmt.Sprintf(tree, "-105 66"), nil, []string{"t_id_seq"})
	assert.Equal(t, a, b)
	assert.Contains(t, a, "sequence t_id_seq")
	assert.NotEqual(t, a, namedTree(fmt.Sprintf(tree, "-9 64"), nil, []string{"other_seq"}))

	const check = `{VAR :varno 1 :varattno %d :vartype 25 :location -1 :varattnosyn %d}`
	assert.Equal(t,
		namedTree(fmt.Sprintf(check, 4, 4), map[int]string{4: "status"}, nil),
		namedTree(fmt.Sprintf(check, 7, 7), map[int]string{7: "status"}, nil), "the same column at another number")
	assert.NotEqual(t,
		namedTree(fmt.Sprintf(check, 4, 4), map[int]string{4: "status"}, nil),
		namedTree(fmt.Sprintf(check, 4, 4), map[int]string{4: "kind"}, nil))
}

// What a detail shows is cut at runes, never inside one.
func TestSchemaDefs_AnExcerptIsNeverCutInsideARune(t *testing.T) {
	a := strings.Repeat("é", 60) + "A" + strings.Repeat("ü", 90)
	b := strings.Repeat("é", 60) + "B" + strings.Repeat("ü", 90)
	for _, s := range []string{a, b} {
		x, y := excerpts(s, s[:len(s)-2]+"zz")
		assert.True(t, utf8.ValidString(x), "%q", x)
		assert.True(t, utf8.ValidString(y), "%q", y)
	}
	x, y := excerpts(a, b)
	assert.True(t, utf8.ValidString(x), "%q", x)
	assert.True(t, utf8.ValidString(y), "%q", y)
	assert.True(t, utf8.ValidString(brief(strings.Repeat("é", 100))))
}

// A stored tree's locations are byte offsets on Postgres 15 and older and -1
// from 16: the same tree read from two statements laid out otherwise is one.
func TestSchemaDefs_ATreesLocationsAreNotCompared(t *testing.T) {
	const tree = `{FUNCEXPR :funcid 1574 :args ({VAR :varno 1 :varattno 2 :location %d}) :location %d}`
	assert.Equal(t, namedTree(fmt.Sprintf(tree, 12, 3), nil, nil), namedTree(fmt.Sprintf(tree, -1, -1), nil, nil))
	assert.Equal(t, namedTree(fmt.Sprintf(tree, 120, 33), nil, nil), namedTree(fmt.Sprintf(tree, 7, 99), nil, nil))
}
