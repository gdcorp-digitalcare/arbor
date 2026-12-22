//go:build integration

package arbor_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// A routine an older Arbor made under this head's name and arguments but
// another return type or kind: CREATE OR REPLACE refuses it (42P13, 42809),
// and an open that never replaces it would run on the old one. Both the
// migrate (arbor.Migrate, `arbor admin migrate`) and the open refuse with
// conflict.schema_outdated naming the routine and the database, and the
// migrate refuses before it changes anything.

// routinesDigest is one md5 over every routine of the live schema: its
// name, arguments, result, kind and body.
func routinesDigest(t *testing.T, ctx context.Context, pool *pgxpool.Pool) (string, int) {
	t.Helper()
	var digest string
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT coalesce(md5(string_agg(pg_get_functiondef(p.oid), E'\n' ORDER BY p.oid::text)), ''), count(*)
		FROM pg_proc p WHERE p.pronamespace = (SELECT oid FROM pg_namespace WHERE nspname = current_schema()) AND p.prokind IN ('f', 'p')`).Scan(&digest, &n))
	return digest, n
}

func routineResult(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) string {
	t.Helper()
	var res string
	require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_function_result(p.oid) FROM pg_proc p
		WHERE p.pronamespace = (SELECT oid FROM pg_namespace WHERE nspname = current_schema()) AND p.proname = $1`, name).Scan(&res))
	return res
}

func requireRoutineRefusal(t *testing.T, err error, pool *pgxpool.Pool, routine string) {
	t.Helper()
	de := requireDetail(t, err, "routine "+routine, "type")
	assert.Contains(t, de.Reason, pool.Config().ConnConfig.Database, "the database is named")
	assert.NotContains(t, de.Reason, "postgres://")
}

// an old ledger_since_steps: the same name and arguments, fewer columns
func oldResultFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(ctx, `DROP FUNCTION ledger_since_steps(text, bigint, integer)`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `CREATE FUNCTION ledger_since_steps(p_session text, p_after bigint, p_limit integer)
		RETURNS TABLE (agent_id text, epoch bigint) LANGUAGE sql AS $$ SELECT ''::text, 0::bigint WHERE false $$`)
	require.NoError(t, err)
}

func TestSchemaRoutine_AMigrateRefusesAChangedReturnTypeAndChangesNothing(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	oldResultFixture(t, ctx, pool)
	before, nBefore := routinesDigest(t, ctx, pool)
	oldResult := routineResult(t, ctx, pool, "ledger_since_steps")

	err := arbor.Migrate(ctx, pgCfg(dbURL(t, pool)))
	requireRoutineRefusal(t, err, pool, "ledger_since_steps")

	after, nAfter := routinesDigest(t, ctx, pool)
	assert.Equal(t, nBefore, nAfter, "no routine was created")
	assert.Equal(t, before, after, "no routine was replaced")
	assert.Equal(t, oldResult, routineResult(t, ctx, pool, "ledger_since_steps"), "the old routine is as it was")
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'arbor_schemacheck_%'`).Scan(&n))
	assert.Zero(t, n, "nothing of the throwaway outlived the check")
}

func TestSchemaRoutine_AMigrateRefusesAChangedKind(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	_, err := pool.Exec(ctx, `DROP PROCEDURE renew_leases(text, text[], interval, timestamptz, text[])`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `CREATE FUNCTION renew_leases(p_node text, p_agents text[], p_ttl interval, p_now timestamptz,
		INOUT p_out text[] DEFAULT '{}') LANGUAGE sql AS $$ SELECT p_out $$`)
	require.NoError(t, err)
	before, nBefore := routinesDigest(t, ctx, pool)

	err = arbor.Migrate(ctx, pgCfg(dbURL(t, pool)))
	de := requireDetail(t, err, "routine renew_leases", "type")
	assert.Contains(t, de.Reason, pool.Config().ConnConfig.Database)

	after, nAfter := routinesDigest(t, ctx, pool)
	assert.Equal(t, nBefore, nAfter)
	assert.Equal(t, before, after)
}

func TestSchemaRoutine_AnOpenRefusesAChangedReturnType(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	oldResultFixture(t, ctx, pool)
	before, _ := routinesDigest(t, ctx, pool)

	_, err := arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	requireRoutineRefusal(t, err, pool, "ledger_since_steps")
	after, _ := routinesDigest(t, ctx, pool)
	assert.Equal(t, before, after, "an open changes no routine")
}

// A database with no routines yet is migrated as always, and what it made
// opens.
func TestSchemaRoutine_AFreshDatabaseMigratesAndOpens(t *testing.T) {
	adminPool := integtest.NewPool(t, pgAdminURL) // only for a server to name a database on
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	name := fmt.Sprintf("arbor_routine_fresh_%d", os.Getpid())
	admin, err := pgx.Connect(ctx, dbURL(t, adminPool))
	require.NoError(t, err)
	defer admin.Close(context.WithoutCancel(ctx))
	_, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize())
	require.NoError(t, err)
	defer func() {
		_, _ = admin.Exec(context.WithoutCancel(ctx), "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	}()
	cs := pgCfg(replaceDatabase(t, dbURL(t, adminPool), name))
	require.NoError(t, arbor.Migrate(ctx, cs))
	st, err := openNode(ctx, cs)
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
	require.NoError(t, arbor.Migrate(ctx, cs), "again")
}

func replaceDatabase(t *testing.T, raw, name string) string {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	u.Path = "/" + name
	return u.String()
}

// ---- bodies, views and indexes ----------------------------------------

// requireProceduresOutdated is err as conflict.procedures_outdated with the
// details want (field names, each of code "body"), the database and the
// command named in the reason.
func requireProceduresOutdated(t *testing.T, err error, pool *pgxpool.Pool, want ...string) {
	t.Helper()
	de := domain.As(err)
	require.NotNil(t, de, "got %v", err)
	require.Equal(t, domain.CodeProceduresOutdated, de.Code, "%v", de)
	assert.False(t, de.Retryable)
	assert.Contains(t, de.Reason, pool.Config().ConnConfig.Database)
	assert.Contains(t, de.Reason, "arbor admin migrate")
	var got []string
	for _, d := range de.Details {
		assert.Equal(t, "body", d.Code)
		got = append(got, d.Field)
	}
	assert.ElementsMatch(t, want, got)
}

// olderCommitStep replaces commit_step by a body an older Arbor could have
// had: the same signature and result, other text (the K-88 case).
func olderCommitStep(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	var def string
	require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_functiondef(p.oid) FROM pg_proc p
		WHERE p.pronamespace = (SELECT oid FROM pg_namespace WHERE nspname = current_schema()) AND p.proname = 'commit_step'`).Scan(&def))
	older := strings.Replace(def, "BEGIN", "BEGIN\n    -- an older body", 1)
	require.NotEqual(t, def, older, "commit_step is no longer plpgsql with a BEGIN")
	_, err := pool.Exec(ctx, older)
	require.NoError(t, err)
}

func TestSchemaRoutine_AnOpenRefusesAnOlderBodyAndAMigrateFixesIt(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	olderCommitStep(t, ctx, pool)

	_, err := arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	requireProceduresOutdated(t, err, pool, "routine commit_step")

	require.NoError(t, arbor.Migrate(ctx, pgCfg(dbURL(t, pool))), "a migrate refuses nothing for a body")
	st, err := arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err, "a database this binary migrated opens")
	require.NoError(t, st.Close(ctx))
}

func TestSchemaRoutine_AnOpenRefusesAnOlderView(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	var def string
	require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_viewdef('v_due_work'::regclass, true)`).Scan(&def))
	_, err := pool.Exec(ctx, "CREATE OR REPLACE VIEW v_due_work AS SELECT * FROM ("+strings.TrimSuffix(strings.TrimSpace(def), ";")+") older")
	require.NoError(t, err)

	_, err = arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	requireProceduresOutdated(t, err, pool, "view v_due_work")
	require.NoError(t, arbor.Migrate(ctx, pgCfg(dbURL(t, pool))))
	st, err := arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
}

// An index nothing replaces (CREATE INDEX IF NOT EXISTS): a different
// predicate, a missing one and an extra one are schema_outdated, delete.
func TestSchemaRoutine_AnOpenRefusesAChangedMissingOrExtraIndex(t *testing.T) {
	for name, tc := range map[string]struct {
		sql         []string
		field, code string
		msg         string
	}{
		"older predicate": {[]string{
			`DROP INDEX agent_lease_idx`,
			`CREATE INDEX agent_lease_idx ON agent (lease_expires_at) WHERE lease_holder IS NOT NULL AND lease_holder <> ''`,
		}, "index agent_lease_idx on agent", "type", ""},
		"missing": {[]string{`DROP INDEX agent_lease_idx`}, "index agent_lease_idx on agent", "missing", ""},
		"extra": {[]string{`CREATE INDEX agent_older_idx ON agent (status)`}, "index agent_older_idx on agent", "extra",
			"drop the index, or delete the database"},
	} {
		t.Run(name, func(t *testing.T) {
			pool := integtest.NewPool(t, pgAdminURL)
			ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
			defer stop()
			for _, q := range tc.sql {
				_, err := pool.Exec(ctx, q)
				require.NoError(t, err)
			}
			_, err := arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
			de := requireDetail(t, err, tc.field, tc.code)
			assert.Len(t, de.Details, 1)
			assert.Contains(t, de.Reason, pool.Config().ConnConfig.Database)
			assert.Contains(t, de.Details[0].Message, tc.msg)
		})
	}
}

// Tables, columns, signatures and indexes win: schema_outdated alone, even
// when a body differs too.
func TestSchemaRoutine_ASchemaDifferenceAnswersAloneEvenWithAnOlderBody(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	olderCommitStep(t, ctx, pool)
	_, err := pool.Exec(ctx, `ALTER TABLE session DROP COLUMN outcome`)
	require.NoError(t, err)

	_, err = arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	de := requireDetail(t, err, "session.outcome", "missing")
	for _, d := range de.Details {
		assert.NotEqual(t, "body", d.Code, "a body is not named beside a schema difference: %+v", d)
	}
}

// A view's definition cannot be read without ACCESS SHARE on the tables it
// selects from. While a migration or a VACUUM FULL holds one of them
// exclusively the open cannot compare the view, and a check never passes by
// not running: the open answers unavailable (retryable) and succeeds once
// the lock is released.
func TestSchemaRoutine_AnOpenWhileATableIsLockedExclusivelyIsUnavailableAndThenSucceeds(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	holder, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback(context.WithoutCancel(ctx)) }()
	_, err = holder.Exec(ctx, `LOCK TABLE session, agent, message IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	st, err := arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	if err == nil {
		_ = st.Close(ctx)
	}
	de := domain.As(err)
	require.NotNil(t, de, "the open passed with its comparison not run")
	assert.Equal(t, domain.CodeUnavailable, de.Code, "%v", de)
	assert.True(t, domain.IsRetryable(err))
	assert.Contains(t, de.Reason, "locked exclusively")
	assert.Contains(t, de.Reason, pool.Config().ConnConfig.Database)

	require.NoError(t, holder.Rollback(ctx))
	st, err = arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err, "the same open once the lock is released")
	require.NoError(t, st.Close(ctx))
}

// ---- what the migrate can and cannot bring up --------------------------

// requireSchema is err as conflict.schema_outdated naming field (any detail).
func requireSchema(t *testing.T, err error, field string) {
	t.Helper()
	de := domain.As(err)
	require.NotNil(t, de, "got %v", err)
	require.Equal(t, domain.CodeSchemaOutdated, de.Code, "%v %+v", de, de.Details)
	var got []string
	for _, d := range de.Details {
		got = append(got, d.Field)
	}
	assert.Contains(t, got, field)
}

func functionDef(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string) string {
	t.Helper()
	var def string
	require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_functiondef(p.oid) FROM pg_proc p
		WHERE p.pronamespace = (SELECT oid FROM pg_namespace WHERE nspname = current_schema()) AND p.proname = $1`, name).Scan(&def))
	return def
}

// a missing routine is a migrate's to create
func TestSchemaRoutine_AMissingRoutineIsProceduresOutdated(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	_, err := pool.Exec(ctx, `DROP FUNCTION outside_since(text, bigint, integer)`)
	require.NoError(t, err)
	_, err = arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	requireProceduresOutdated(t, err, pool, "routine outside_since")
	require.NoError(t, arbor.Migrate(ctx, pgCfg(dbURL(t, pool))))
	st, err := arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
}

// the classification follows what CREATE OR REPLACE does (pinned by
// store/postgres TestCreateOrReplaceAcceptsAndRefuses...): a changed or an
// added default is replaced, a removed default and a renamed input
// parameter are not.
func TestSchemaRoutine_DefaultsAndParameterNamesFollowTheServer(t *testing.T) {
	const f = "_maybe_close_session"
	for name, tc := range map[string]struct {
		older  func(def string) string
		schema bool
	}{
		"a changed default": {func(d string) string {
			return strings.Replace(d, "p_defer boolean DEFAULT false", "p_defer boolean DEFAULT true", 1)
		}, false},
		"an added default": {func(d string) string {
			return strings.Replace(d, "p_defer boolean DEFAULT false", "p_defer boolean", 1)
		}, false},
		"a renamed input parameter": {func(d string) string { return strings.ReplaceAll(d, "p_session", "p_sess") }, true},
	} {
		t.Run(name, func(t *testing.T) {
			pool := integtest.NewPool(t, pgAdminURL)
			ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
			defer stop()
			def := functionDef(t, ctx, pool, f)
			older := tc.older(def)
			require.NotEqual(t, def, older)
			_, err := pool.Exec(ctx, `DROP FUNCTION `+f+`(text, timestamptz, boolean)`)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, older)
			require.NoError(t, err)

			_, err = arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
			if tc.schema {
				requireSchema(t, err, "routine "+f)
				return
			}
			requireProceduresOutdated(t, err, pool, "routine "+f)
			require.NoError(t, arbor.Migrate(ctx, pgCfg(dbURL(t, pool))), "the server replaces it")
		})
	}
}

// a default this binary no longer has cannot be removed by CREATE OR REPLACE
func TestSchemaRoutine_ARemovedDefaultIsSchemaOutdated(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	def := functionDef(t, ctx, pool, "_transition")
	older := strings.Replace(def, "p_now timestamp with time zone,", "p_now timestamp with time zone DEFAULT now(),", 1)
	require.NotEqual(t, def, older)
	_, err := pool.Exec(ctx, `DROP FUNCTION _transition(text, text, timestamptz, text, bigint, boolean)`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, older)
	require.NoError(t, err)

	_, err = arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	requireSchema(t, err, "routine _transition")
	err = arbor.Migrate(ctx, pgCfg(dbURL(t, pool)))
	requireSchema(t, err, "routine _transition")
}

// ---- views a migrate cannot replace ------------------------------------

func replaceViewBy(t *testing.T, ctx context.Context, pool *pgxpool.Pool, name string, older func(def string) string) {
	t.Helper()
	var def string
	require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_viewdef($1::regclass, true)`, name).Scan(&def))
	body := older(strings.TrimSuffix(strings.TrimSpace(def), ";"))
	_, err := pool.Exec(ctx, "DROP VIEW "+name)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "CREATE VIEW "+name+" AS "+body)
	require.NoError(t, err)
}

func TestSchemaRoutine_AViewWithRenamedColumnsIsSchemaOutdatedInTheOpenAndTheMigrate(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	replaceViewBy(t, ctx, pool, "v_due_work", func(d string) string { return strings.Replace(d, "AS agent_id", "AS aid", 1) })
	before, _ := routinesDigest(t, ctx, pool)

	_, err := arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	requireSchema(t, err, "view v_due_work")
	err = arbor.Migrate(ctx, pgCfg(dbURL(t, pool)))
	requireSchema(t, err, "view v_due_work")
	after, _ := routinesDigest(t, ctx, pool)
	assert.Equal(t, before, after)
}

func TestSchemaRoutine_AViewMissingTrailingColumnsIsProceduresOutdatedAndMigrateFixesIt(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	replaceViewBy(t, ctx, pool, "v_due_work", func(d string) string { return "SELECT agent_id, session_id FROM (" + d + ") q" })

	_, err := arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	requireProceduresOutdated(t, err, pool, "view v_due_work")
	require.NoError(t, arbor.Migrate(ctx, pgCfg(dbURL(t, pool))))
	st, err := arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
}

// One file is one Exec: one implicit transaction. A migrate that fails in
// the middle of 002_procs.sql (here at a view it cannot replace, with the
// pre-check bypassed) leaves no earlier statement of the file applied.
func TestSchemaRoutine_AMigrateThatFailsMidFileAppliesNothing(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	olderCommitStep(t, ctx, pool) // earlier in the file than the view below
	replaceViewBy(t, ctx, pool, "v_due_work", func(d string) string { return strings.Replace(d, "AS agent_id", "AS aid", 1) })
	before, nBefore := routinesDigest(t, ctx, pool)

	err := postgres.Migrate(ctx, pool, "") // no pre-check
	requireSchema(t, err, "routine")       // 42P16 mapped by MigrateFS
	after, nAfter := routinesDigest(t, ctx, pool)
	assert.Equal(t, nBefore, nAfter)
	assert.Equal(t, before, after, "the statements before the failing one did not take effect")
}

// ---- schema names that need quoting ------------------------------------

func TestSchemaRoutine_ASchemaNameThatNeedsQuotingIsComparedRight(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	_, err := pool.Exec(ctx, `CREATE SCHEMA "Arbor-Q"`)
	require.NoError(t, err)
	cfg := pgCfg(dbURL(t, pool) + "&search_path=%22Arbor-Q%22")
	qpool, err := postgres.NewPool(ctx, cfg.Store)
	require.NoError(t, err)
	defer qpool.Close()

	require.NoError(t, arbor.Migrate(ctx, cfg))
	st, err := arbor.OpenStores(ctx, cfg)
	require.NoError(t, err, "this binary's own database opens under a quoted schema name")
	require.NoError(t, st.Close(ctx))

	olderCommitStep(t, ctx, qpool)
	_, err = arbor.OpenStores(ctx, cfg)
	requireProceduresOutdated(t, err, qpool, "routine commit_step")
}

// ---- a database with no routines never waits for a view -----------------

func TestSchemaRoutine_ADatabaseWithNoRoutinesReadsNoViewAndNeverWaits(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	// the kernel's tables, none of its routines, and a view over a table
	_, err := pool.Exec(ctx, `DO $$ DECLARE r record; BEGIN
		FOR r IN SELECT p.proname, p.prokind::text AS kind, pg_get_function_identity_arguments(p.oid) AS args FROM pg_proc p
		          WHERE p.pronamespace = (SELECT oid FROM pg_namespace WHERE nspname = current_schema()) AND p.prokind IN ('f', 'p') LOOP
			EXECUTE format('DROP %s IF EXISTS %I(%s) CASCADE', CASE WHEN r.kind = 'p' THEN 'PROCEDURE' ELSE 'FUNCTION' END, r.proname, r.args);
		END LOOP; END $$`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `DROP VIEW IF EXISTS v_due_work; CREATE VIEW v_due_work AS SELECT id AS agent_id FROM agent`)
	require.NoError(t, err)
	holder, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback(context.WithoutCancel(ctx)) }()
	_, err = holder.Exec(ctx, `LOCK TABLE agent IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	t0 := time.Now()
	_, err = arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	assert.Less(t, time.Since(t0), time.Second, "the open waited for a lock")
	de := domain.As(err) // nothing is there: a migrate creates every routine
	require.NotNil(t, de, "got %v", err)
	assert.Equal(t, domain.CodeProceduresOutdated, de.Code, "%v", de)
}
