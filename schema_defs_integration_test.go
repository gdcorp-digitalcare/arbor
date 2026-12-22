//go:build integration

package arbor_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The schema check on Postgres compares what a table is made of beyond its
// columns' types, read from the catalogs alone: column defaults, constraints
// (check, unique, foreign key), column collations, sequences, identity
// columns, and an index a failed CREATE INDEX CONCURRENTLY left invalid.

// checkEveryStore runs the check of each store the node lists on st's
// coordination store, and returns how many it ran.
func checkEveryStore(t *testing.T, ctx context.Context, st arbor.Stores) int {
	t.Helper()
	n := 0
	for _, name := range arbor.SchemaStoreNames() {
		require.NoError(t, arbor.CheckSchemaOf(ctx, st.Coord, name), "the check of the %s store", name)
		n++
	}
	return n
}

// blankDatabase is a database with nothing in it, on the test server, and the
// configuration that opens it (dropped when the test ends).
func blankDatabase(t *testing.T, ctx context.Context, suffix string) arbor.Config {
	t.Helper()
	adminPool := integtest.NewPool(t, pgAdminURL) // only for a server to name a database on
	name := fmt.Sprintf("arbor_defs_%s_%d", suffix, os.Getpid())
	admin, err := pgx.Connect(ctx, dbURL(t, adminPool))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.Exec(context.WithoutCancel(ctx), "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
		admin.Close(context.WithoutCancel(ctx))
	})
	_, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize())
	require.NoError(t, err)
	return pgCfg(replaceDatabase(t, dbURL(t, adminPool), name))
}

// What must not be refused. A fresh database, one `arbor admin migrate`
// made, and one migrated after its routines were replaced by older ones: each
// is checked store by store, all eleven.
func TestSchemaDefs_PostgresEveryStoreChecksCleanOnEveryPath(t *testing.T) {
	t.Run("fresh", func(t *testing.T) {
		pool := integtest.NewPool(t, pgAdminURL)
		ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
		defer stop()
		st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
		require.NoError(t, err)
		defer func() { _ = st.Close(ctx) }()
		assert.Equal(t, 11, checkEveryStore(t, ctx, st))
	})
	t.Run("migrated", func(t *testing.T) {
		ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
		defer stop()
		cfg := blankDatabase(t, ctx, "migrated")
		require.NoError(t, arbor.Migrate(ctx, cfg))
		st, err := openNode(ctx, cfg)
		require.NoError(t, err)
		defer func() { _ = st.Close(ctx) }()
		assert.Equal(t, 11, checkEveryStore(t, ctx, st))
		require.NoError(t, arbor.Migrate(ctx, cfg), "again")
		assert.Equal(t, 11, checkEveryStore(t, ctx, st))
	})
	t.Run("migrated after older routines", func(t *testing.T) {
		pool := integtest.NewPool(t, pgAdminURL)
		ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
		defer stop()
		cfg := pgCfg(dbURL(t, pool))
		st, err := openNode(ctx, cfg)
		require.NoError(t, err)
		require.NoError(t, st.Close(ctx))
		olderCommitStep(t, ctx, pool) // a routine of an older 002_procs.sql
		require.NoError(t, arbor.Migrate(ctx, cfg), "its body is replaced")
		st, err = openNode(ctx, cfg)
		require.NoError(t, err)
		defer func() { _ = st.Close(ctx) }()
		assert.Equal(t, 11, checkEveryStore(t, ctx, st))
	})
}

// Each kind of definition, altered in a live database after its bootstrap, is
// refused by name: the table and the column or constraint, what was expected
// and what was found.
func TestSchemaDefs_PostgresADifferentDefinitionIsRefusedByName(t *testing.T) {
	for name, tc := range map[string]struct {
		alter       []string
		field, code string
		reason      string // in the detail's message
	}{
		"a default": {[]string{`ALTER TABLE session ALTER COLUMN kind SET DEFAULT 'replay'`}, "session.kind", "default", "differs from the one this Arbor creates"},
		"a check": {[]string{`ALTER TABLE session DROP CONSTRAINT session_status_check`,
			`ALTER TABLE session ADD CONSTRAINT session_status_check CHECK (status IN ('running', 'closed'))`}, "session.session_status_check", "check", "differs from the one this Arbor creates"},
		"a unique constraint this Arbor does not create": {[]string{`ALTER TABLE session ADD CONSTRAINT session_older_key UNIQUE (id, app)`},
			"session.session_older_key", "unique", "UNIQUE (id,app)"},
		"a foreign key": {[]string{`ALTER TABLE agent_open_turn DROP CONSTRAINT agent_open_turn_agent_id_fkey`,
			`ALTER TABLE agent_open_turn ADD CONSTRAINT agent_open_turn_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agent (id) ON DELETE CASCADE`},
			"agent_open_turn.agent_open_turn_agent_id_fkey", "foreign_key", "ON DELETE CASCADE"},
		"a missing foreign key": {[]string{`ALTER TABLE agent_open_turn DROP CONSTRAINT agent_open_turn_agent_id_fkey`},
			"agent_open_turn.agent_open_turn_agent_id_fkey", "foreign_key", "found none"},
		"a collation":        {[]string{`ALTER TABLE partition_erasing ALTER COLUMN app TYPE text COLLATE "C"`}, "partition_erasing.app", "collation", "found C"},
		"a sequence":         {[]string{`ALTER SEQUENCE ledger_pos INCREMENT BY 2`}, "ledger_pos", "sequence", "INCREMENT 2"},
		"an identity column": {[]string{`ALTER TABLE actor_ledger ALTER COLUMN idx ADD GENERATED BY DEFAULT AS IDENTITY`}, "actor_ledger.idx", "identity", "GENERATED BY DEFAULT AS IDENTITY"},
		"an invalid index": {[]string{
			`INSERT INTO partition_erasing (app, partition, until) VALUES ('a', 'p1', now()), ('a', 'p2', '2020-01-01')`,
			`UPDATE partition_erasing SET until = (SELECT until FROM partition_erasing WHERE partition = 'p1')`,
			`CREATE UNIQUE INDEX CONCURRENTLY partition_erasing_until_idx ON partition_erasing (until)`}, // fails on the duplicate and leaves the index invalid
			"partition_erasing.partition_erasing_until_idx", "invalid_index", "invalid"},
	} {
		t.Run(name, func(t *testing.T) {
			pool := integtest.NewPool(t, pgAdminURL)
			ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
			defer stop()
			st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
			require.NoError(t, err)
			require.NoError(t, st.Close(ctx))
			for i, stmt := range tc.alter {
				_, err := pool.Exec(ctx, stmt)
				if tc.code == "invalid_index" && i == len(tc.alter)-1 {
					require.Error(t, err, "the index must fail to build and be left invalid")
					continue
				}
				require.NoError(t, err, stmt)
			}

			_, err = openNode(ctx, pgCfg(dbURL(t, pool)))
			de := requireDetail(t, err, tc.field, tc.code)
			found := 0
			for _, d := range de.Details {
				if d.Field == tc.field && d.Code == tc.code {
					found++
					assert.Contains(t, d.Message, tc.reason, "%+v", d)
					assert.NotContains(t, d.Message, ":location", "a node tree is never printed: %+v", d)
					assert.NotContains(t, d.Message, "{", "a node tree is never printed: %+v", d)
				}
			}
			assert.Equal(t, 1, found, "one detail names %s %s: %+v", tc.field, tc.code, de.Details)
			assert.Contains(t, de.Reason, pool.Config().ConnConfig.Database, "the database is named")
		})
	}
}

// What is created again as it was is not a difference: the same default, the
// same constraint and the same collation set by an ALTER, a table whose column
// was dropped and added back at the end of an index's table is not this case.
func TestSchemaDefs_PostgresTheSameDefinitionRestatedIsNotADifference(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
	for _, stmt := range []string{
		`ALTER TABLE session ALTER COLUMN kind SET DEFAULT 'live'`,
		`ALTER TABLE session ALTER COLUMN labels SET DEFAULT '{}'::jsonb`,
		`ALTER TABLE session DROP CONSTRAINT session_status_check`,
		`ALTER TABLE session ADD CONSTRAINT session_status_check CHECK (status IN ('running', 'closing', 'closed', 'archived'))`,
		`ALTER TABLE agent_open_turn DROP CONSTRAINT agent_open_turn_agent_id_fkey`,
		`ALTER TABLE agent_open_turn ADD CONSTRAINT agent_open_turn_agent_id_fkey FOREIGN KEY (agent_id) REFERENCES agent (id)`,
		`ALTER TABLE lifecycle_call ALTER COLUMN id SET DEFAULT nextval('lifecycle_call_id_seq'::regclass)`,
	} {
		_, err := pool.Exec(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	st, err = openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
}

// The readers take no lock on a live table: with ACCESS EXCLUSIVE held on the
// tables the definitions are of (and others), by another transaction, each
// reads at once and finds what is there.
func TestSchemaDefs_PostgresTheReadersTakeNoLockOnTheLiveTables(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))

	_, err = pool.Exec(ctx, `ALTER TABLE actor_ledger ALTER COLUMN idx ADD GENERATED BY DEFAULT AS IDENTITY`)
	require.NoError(t, err)
	makeInvalidIndex(t, ctx, pool)

	holder, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback(context.WithoutCancel(ctx)) }()
	_, err = holder.Exec(ctx, `LOCK TABLE session, agent, message, agent_open_turn, actor_ledger, lifecycle_call, memory_note, catalog_build, partition_erasing IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	counts, err := arbor.ReadPostgresDefsLockFree(ctx, pool)
	require.NoError(t, err, "a definition read waited on a live table")
	for _, kind := range []string{"default", "check", "unique", "foreign_key", "collation", "sequence", "identity", "invalid_index"} {
		assert.Positive(t, counts[kind], "%s definitions were read", kind)
	}
}

// What the check still does not compare. A store that creates a trigger, a
// type or domain of its own or an extension needs the check extended first
// (schema_check.go); this fails until it is.
func TestSchemaDefs_NoPostgresStoreCreatesWhatTheCheckDoesNotCompare(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
	assert.Empty(t, uncomparedObjects(t, ctx, pool),
		"a store creates a trigger, a type, a domain or an extension, which the schema check does not compare: extend the check (schema_check.go) before creating one")
}

func TestSchemaDefs_TheGuardSeesWhatItGuards(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	var ext string
	require.NoError(t, pool.QueryRow(ctx, `SELECT name FROM pg_available_extensions WHERE name <> 'plpgsql' ORDER BY name LIMIT 1`).Scan(&ext),
		"the test server has no extension to create")
	for _, stmt := range []string{
		`CREATE TYPE guard_mood AS ENUM ('a')`,
		`CREATE DOMAIN guard_dom AS text CHECK (value <> '')`,
		`CREATE TYPE guard_range AS RANGE (subtype = int4)`,
		`CREATE TYPE guard_comp AS (a int, b text)`,
		`CREATE EXTENSION "` + ext + `"`,
		`CREATE FUNCTION guard_fn() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$`,
		`CREATE TRIGGER guard_trg BEFORE INSERT ON partition_erasing FOR EACH ROW EXECUTE FUNCTION guard_fn()`,
		`CREATE UNLOGGED TABLE guard_u (a int)`,
		`CREATE TABLE guard_o (a int) WITH (fillfactor = 70)`,
		`CREATE TABLE guard_t (a int, b int, EXCLUDE (a WITH =))`,
		`ALTER TABLE guard_t ENABLE ROW LEVEL SECURITY`,
		`CREATE POLICY guard_p ON guard_t USING (true)`,
		`CREATE RULE guard_r AS ON INSERT TO guard_t DO ALSO NOTHING`,
		`CREATE STATISTICS guard_stat ON a, b FROM guard_t`,
		`COMMENT ON TABLE guard_t IS 'x'`,
		`CREATE COLLATION guard_c (provider = libc, locale = 'C')`,
	} {
		_, err := pool.Exec(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	got := uncomparedObjects(t, ctx, pool)
	for _, want := range []string{
		"trigger guard_trg", "type guard_mood", "type guard_dom", "type guard_range", "type guard_comp", "extension " + ext,
		"unlogged table guard_u", "table option guard_o", "exclusion constraint guard_t_a_excl",
		"row security guard_t", "policy guard_p", "rule guard_r", "statistics guard_stat", "comment on guard_t",
		"collation guard_c", "function guard_fn",
	} {
		assert.True(t, slices.Contains(got, want), "%s in %v", want, got)
	}
}

// uncomparedObjects is what the schema check does not read, in the live
// schema's database: a trigger (not a constraint's), a type of its own (enum,
// domain, composite, range, multirange), an extension (plpgsql's aside), an
// unlogged table, a table with storage options, an exclusion constraint,
// row-level security and its policies, a rule beside a view's own, extended
// statistics, a comment, a collation of its own, and a function that is not
// one of 002_procs.sql's (those are the routine check's).
func uncomparedObjects(t *testing.T, ctx context.Context, pool *pgxpool.Pool) []string {
	t.Helper()
	var routines []string
	for n := range postgres.ExpectedRoutines() {
		routines = append(routines, n)
	}
	const ns = `(SELECT oid FROM pg_namespace WHERE nspname = current_schema())`
	rows, err := pool.Query(ctx, `
SELECT 'trigger ' || tg.tgname FROM pg_trigger tg JOIN pg_class c ON c.oid = tg.tgrelid
 WHERE NOT tg.tgisinternal AND c.relnamespace = `+ns+`
UNION ALL
SELECT 'type ' || t.typname FROM pg_type t
 WHERE t.typnamespace = `+ns+`
   AND t.typelem = 0 AND t.typcategory <> 'A'
   AND (t.typtype IN ('e', 'd', 'r', 'm') OR (t.typtype = 'c' AND (SELECT relkind FROM pg_class WHERE oid = t.typrelid) = 'c'))
UNION ALL
SELECT 'extension ' || extname FROM pg_extension WHERE extname <> 'plpgsql'
UNION ALL
SELECT 'unlogged table ' || relname FROM pg_class WHERE relnamespace = `+ns+` AND relkind IN ('r', 'p') AND relpersistence = 'u'
UNION ALL
SELECT 'table option ' || relname FROM pg_class WHERE relnamespace = `+ns+` AND relkind IN ('r', 'p') AND reloptions IS NOT NULL
UNION ALL
SELECT 'exclusion constraint ' || k.conname FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid WHERE k.contype = 'x' AND c.relnamespace = `+ns+`
UNION ALL
SELECT 'row security ' || relname FROM pg_class WHERE relnamespace = `+ns+` AND relkind IN ('r', 'p') AND (relrowsecurity OR relforcerowsecurity)
UNION ALL
SELECT 'policy ' || p.polname FROM pg_policy p JOIN pg_class c ON c.oid = p.polrelid WHERE c.relnamespace = `+ns+`
UNION ALL
SELECT 'rule ' || r.rulename FROM pg_rewrite r JOIN pg_class c ON c.oid = r.ev_class WHERE c.relnamespace = `+ns+` AND r.rulename <> '_RETURN'
UNION ALL
SELECT 'statistics ' || stxname FROM pg_statistic_ext WHERE stxnamespace = `+ns+`
UNION ALL
SELECT 'comment on ' || c.relname FROM pg_description d JOIN pg_class c ON c.oid = d.objoid AND d.classoid = 1259 WHERE c.relnamespace = `+ns+`
UNION ALL
SELECT 'collation ' || collname FROM pg_collation WHERE collnamespace = `+ns+`
UNION ALL
SELECT 'function ' || proname FROM pg_proc WHERE pronamespace = `+ns+` AND NOT (proname = ANY ($1))`, routines)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	sort.Strings(out)
	return out
}

// The cost of the whole Postgres check, every store: the median of several
// runs, logged (a measure, never an assertion: a loaded machine would flake it).
func TestSchemaDefs_PostgresTheWholeCheckIsMeasured(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	defer func() { _ = st.Close(ctx) }()
	const runs = 11
	var took []time.Duration
	for i := 0; i < runs; i++ {
		t0 := time.Now()
		checkEveryStore(t, ctx, st)
		took = append(took, time.Since(t0))
	}
	sort.Slice(took, func(i, j int) bool { return took[i] < took[j] })
	t.Logf("SCHEMA CHECK COST: the whole check, %d stores: median %d ms, min %d ms, max %d ms over %d runs",
		len(arbor.SchemaStoreNames()), took[runs/2].Milliseconds(), took[0].Milliseconds(), took[runs-1].Milliseconds(), runs)
}

// A live table whose columns are numbered otherwise than the DDL's (a column
// dropped before the others, as an older Arbor's ALTERs leave one) with the
// same definitions is not refused, though a check's and a generated column's
// stored trees carry the numbers (varattno): they are compared by the
// columns' names. actor_ledger is rebuilt with a column dropped in front.
func TestSchemaDefs_PostgresADifferentColumnNumberingIsNotADifference(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))

	var before int
	require.NoError(t, pool.QueryRow(ctx, `SELECT attnum::int FROM pg_attribute WHERE attrelid = 'actor_ledger'::regclass AND attname = 'entry'`).Scan(&before))
	for _, stmt := range []string{
		`DROP TABLE actor_ledger`,
		`CREATE TABLE actor_ledger (
    zz       integer,
    agent_id text    COLLATE "C" NOT NULL,
    idx      bigint  NOT NULL,
    pos      bigint  NOT NULL,
    entry    text    NOT NULL CHECK (entry IN ('processed', 'step', 'withdrawn', 'message', 'outbox', 'event')),
    epoch    bigint  NOT NULL,
    step     integer NOT NULL,
    placement    text        COLLATE "C" NOT NULL GENERATED ALWAYS AS (CASE WHEN agent_id ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part(agent_id, '.', 1) ELSE '' END) STORED,
    PRIMARY KEY (agent_id, idx)
)`,
		`ALTER TABLE actor_ledger DROP COLUMN zz`,
	} {
		_, err := pool.Exec(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	var after int
	require.NoError(t, pool.QueryRow(ctx, `SELECT attnum::int FROM pg_attribute WHERE attrelid = 'actor_ledger'::regclass AND attname = 'entry'`).Scan(&after))
	require.NotEqual(t, before, after, "the numbering differs from the DDL's")

	st, err = openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err, "the same definitions under other column numbers")
	require.NoError(t, st.Close(ctx))
}

// The same for an index: the stored tree of a partial index's predicate
// carries the column's number, and a table numbered otherwise than its DDL
// (catalog_revision, rebuilt with a column dropped in front; its partial
// unique index is on publish_key) is not refused for it. (No store creates an
// expression index today; its tree takes the same mapping.)
func TestSchemaDefs_PostgresADifferentColumnNumberingIsNotADifferenceForAnIndex(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))

	number := func() int {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT attnum::int FROM pg_attribute WHERE attrelid = 'catalog_revision'::regclass AND attname = 'publish_key'`).Scan(&n))
		return n
	}
	before := number()
	for _, stmt := range []string{
		`DROP TABLE catalog_revision`,
		`CREATE TABLE catalog_revision (
    zz               integer,
    app              text        NOT NULL,
    number           integer     NOT NULL,
    release_version  text        NOT NULL,
    settings_version integer     NOT NULL DEFAULT 0,
    settings         jsonb       NOT NULL,
    requirements     jsonb       NOT NULL DEFAULT '[]'::jsonb,
    note             text        NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL,
    created_by       text        NOT NULL DEFAULT '',
    publish_key      text        NOT NULL DEFAULT '',
    PRIMARY KEY (app, number),
    FOREIGN KEY (app, release_version) REFERENCES catalog_release (app, version)
)`,
		`ALTER TABLE catalog_revision DROP COLUMN zz`,
		`CREATE UNIQUE INDEX catalog_revision_publish_key ON catalog_revision (app, publish_key) WHERE publish_key <> ''`,
	} {
		_, err := pool.Exec(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	require.NotEqual(t, before, number(), "the numbering differs from the DDL's")

	st, err = openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err, "the same index under other column numbers")
	require.NoError(t, st.Close(ctx))
}

// ---- the review's reds --------------------------------------------------

// A table the column check refuses gives its own details only: a missing
// table or column is not also each sequence it owned.
func TestSchemaDefs_PostgresAMissingTableOrColumnDoesNotAlsoReportItsSequence(t *testing.T) {
	for name, tc := range map[string]struct {
		alter, field, code string
	}{
		"a missing table":  {`DROP TABLE lifecycle_call CASCADE`, "lifecycle_call", "missing"},
		"a missing column": {`ALTER TABLE lifecycle_call DROP COLUMN id`, "lifecycle_call.id", "missing"},
	} {
		t.Run(name, func(t *testing.T) {
			pool := integtest.NewPool(t, pgAdminURL)
			ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
			defer stop()
			st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
			require.NoError(t, err)
			require.NoError(t, st.Close(ctx))
			_, err = pool.Exec(ctx, tc.alter)
			require.NoError(t, err)

			_, err = openNode(ctx, pgCfg(dbURL(t, pool)))
			de := requireDetail(t, err, tc.field, tc.code)
			for _, d := range de.Details {
				assert.NotEqual(t, "sequence", d.Code, "the sequence of a refused table is not named again: %+v", d)
				assert.NotEqual(t, "lifecycle_call_id_seq", d.Field, "%+v", d)
			}
		})
	}
}

// A serial column's sequence detached from its column is a difference.
func TestSchemaDefs_PostgresASequenceDetachedFromItsColumnIsRefused(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
	_, err = pool.Exec(ctx, `ALTER SEQUENCE lifecycle_call_id_seq OWNED BY NONE`)
	require.NoError(t, err)

	_, err = openNode(ctx, pgCfg(dbURL(t, pool)))
	de := requireDetail(t, err, "lifecycle_call_id_seq", "sequence")
	for _, d := range de.Details {
		if d.Field == "lifecycle_call_id_seq" {
			assert.Contains(t, d.Message, "OWNED BY lifecycle_call.id")
		}
	}
}

// An invalid index is named even when its table is refused for another reason.
func TestSchemaDefs_PostgresAnInvalidIndexIsNamedOnARefusedTable(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
	makeInvalidIndex(t, ctx, pool)
	_, err = pool.Exec(ctx, `ALTER TABLE partition_erasing ADD COLUMN older text`)
	require.NoError(t, err)

	_, err = openNode(ctx, pgCfg(dbURL(t, pool)))
	requireDetail(t, err, "partition_erasing.older", "extra")
	requireDetail(t, err, "partition_erasing.partition_erasing_until_idx", "invalid_index")
}

// makeInvalidIndex leaves partition_erasing_until_idx invalid: a unique
// index built concurrently over duplicate values fails and stays.
func makeInvalidIndex(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, stmt := range []string{
		`INSERT INTO partition_erasing (app, partition, until) VALUES ('a', 'p1', now()), ('a', 'p2', '2020-01-01')`,
		`UPDATE partition_erasing SET until = (SELECT until FROM partition_erasing WHERE partition = 'p1')`,
	} {
		_, err := pool.Exec(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	_, err := pool.Exec(ctx, `CREATE UNIQUE INDEX CONCURRENTLY partition_erasing_until_idx ON partition_erasing (until)`)
	require.Error(t, err, "the index must fail to build and be left invalid")
}
