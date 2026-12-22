//go:build integration

package arbor_test

import (
	"context"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
)

// The schema check on Postgres (schema_check.go): the kernel's tables are
// migrated by `arbor node migrate` (integtest.NewPool does), a module's by its
// store at open; a node refuses a database whose tables an older Arbor made.

// schemaHangGuard bounds a check that should not wait on anything.
const schemaHangGuard = 30 * time.Second

// dbURL is the URL of the database pool is on (the pool's own ConnString is
// the admin database's: the test's database is named after it was parsed).
func dbURL(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	u, err := url.Parse(pgAdminURL)
	require.NoError(t, err)
	u.Path = "/" + pool.Config().ConnConfig.Database
	return u.String()
}

func pgCfg(connString string) arbor.Config {
	return arbor.Config{Store: connString, Ephemeral: "memory"}
}

// openNode is the stores a boot opens on a Postgres database: the kernel's,
// then every plane's and module's through the root's constructors.
func openNode(ctx context.Context, cfg arbor.Config) (arbor.Stores, error) {
	st, err := arbor.OpenStores(ctx, cfg)
	if err != nil {
		return arbor.Stores{}, err
	}
	for _, open := range []func() error{
		func() error { _, err := arbor.CatalogStore(ctx, st.Coord); return err },
		func() error { _, err := arbor.DirectoryStore(ctx, st.Coord); return err },
		func() error { _, err := arbor.SecretStore(ctx, st.Coord); return err },
		func() error { _, err := arbor.ArtifactsStore(ctx, st.Coord); return err },
		func() error { _, err := arbor.CodingStore(ctx, st.Coord); return err },
		func() error { _, err := arbor.ConnectionsStore(ctx, st.Coord); return err },
		func() error { _, err := arbor.MemoryStore(ctx, st.Coord); return err },
		func() error { _, err := arbor.OutboundStore(ctx, st.Coord); return err },
		func() error { _, err := arbor.QualityStore(ctx, st.Coord); return err },
		func() error { _, err := arbor.SchedulesStore(ctx, st.Coord); return err },
	} {
		if err := open(); err != nil {
			_ = st.Close(ctx)
			return arbor.Stores{}, err
		}
	}
	return st, nil
}

func requireDetail(t *testing.T, err error, field, code string) *domain.Error {
	t.Helper()
	de := domain.As(err)
	require.NotNil(t, de, "got %v", err)
	require.Equal(t, domain.CodeSchemaOutdated, de.Code)
	for _, d := range de.Details {
		if d.Field == field && d.Code == code {
			return de
		}
	}
	require.Failf(t, "difference not reported", "want %s %s in %+v", field, code, de.Details)
	return de
}

func TestSchemaCheckPostgres_AFreshDatabaseBoots(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
	// again: what this build made, this build opens
	st, err = openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))
}

func TestSchemaCheckPostgres_AKernelColumnMissingIsRefused(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	_, err := pool.Exec(ctx, `ALTER TABLE session DROP COLUMN outcome`) // the database as it was before the column
	require.NoError(t, err)

	_, err = arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	de := requireDetail(t, err, "session.outcome", "missing")
	// dropping the column dropped the index that includes it, as it would
	// have in the older database
	requireDetail(t, err, "index session_app_ended_idx on session", "missing")
	assert.Len(t, de.Details, 2)
	assert.Contains(t, de.Reason, pool.Config().ConnConfig.Database, "the database is named")
	assert.NotContains(t, de.Reason, "@", "never a credential")
	assert.NotContains(t, de.Reason, "postgres://")

	// nothing of the throwaway outlived the check
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'arbor_schemacheck_%'`).Scan(&n))
	assert.Zero(t, n)
}

// A database made before the session step (the agent's last_session_step,
// beside spawned_session_step and turn_step.session_step) is refused.
func TestSchemaCheckPostgres_ADatabaseBeforeTheSessionStepIsRefused(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	_, err := pool.Exec(ctx, `ALTER TABLE agent DROP COLUMN last_session_step`)
	require.NoError(t, err)

	_, err = arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	de := requireDetail(t, err, "agent.last_session_step", "missing")
	assert.Len(t, de.Details, 1)
}

// A database whose renew_leases is still the function an older Arbor made
// (the new one is a procedure with another parameter list: the old function
// stays beside it) is refused, naming the routine and the database to delete.
func TestSchemaCheckPostgres_AnOldRoutineIsRefused(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	_, err := pool.Exec(ctx, `CREATE FUNCTION renew_leases(p_node text, p_agents text[], p_ttl interval, p_now timestamptz)
		RETURNS text[] LANGUAGE sql AS $$ SELECT '{}'::text[] $$`)
	require.NoError(t, err)

	_, err = arbor.OpenStores(ctx, pgCfg(dbURL(t, pool)))
	de := requireDetail(t, err, "routine renew_leases", "extra")
	assert.Len(t, de.Details, 1)
	assert.Contains(t, de.Reason, pool.Config().ConnConfig.Database, "the database is named")
}

func TestSchemaCheckPostgres_AModuleColumnMissingOrChangedIsRefused(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))

	_, err = pool.Exec(ctx, `ALTER TABLE memory_note DROP COLUMN written_by`)
	require.NoError(t, err)
	_, err = openNode(ctx, pgCfg(dbURL(t, pool)))
	requireDetail(t, err, "memory_note.written_by", "missing")
}

// Two nodes starting on one database check at once: each in its own
// throwaway schema, neither waiting for the other.
func TestSchemaCheckPostgres_TwoNodesBootTogether(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	const nodes = 2
	start := make(chan struct{})
	errs := make([]error, nodes)
	opened := make([]arbor.Stores, nodes)
	var wg sync.WaitGroup
	for i := 0; i < nodes; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			opened[i], errs[i] = openNode(ctx, pgCfg(dbURL(t, pool)))
		}()
	}
	close(start)
	wg.Wait()
	for i := range errs {
		require.NoError(t, errs[i], "node %d", i)
		require.NoError(t, opened[i].Close(ctx))
	}
}

// The parts of the check that read catalogs alone take no lock on a live
// table: with ACCESS EXCLUSIVE held on the kernel's busiest tables by another
// transaction (a migration, a VACUUM FULL) the indexes' and the routines'
// reads complete at once (no pg_get_indexdef, pg_get_expr, pg_get_viewdef or relation
// opened: pg_index, pg_class, pg_attribute, the stored predicate tree,
// pg_get_functiondef).
// A view's definition cannot be read that way, and the open then answers
// unavailable instead of passing unchecked
// (TestSchemaRoutine_AnOpenWhileATableIsLockedExclusivelyIsUnavailableAndThenSucceeds).
func TestSchemaCheckPostgres_TakesNoLockOnTheLiveTables(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	st, err := openNode(ctx, pgCfg(dbURL(t, pool)))
	require.NoError(t, err)
	require.NoError(t, st.Close(ctx))

	holder, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback(context.WithoutCancel(ctx)) }()
	_, err = holder.Exec(ctx, `LOCK TABLE session, agent, message, memory_note, catalog_build IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	indexes, routines, err := arbor.ReadPostgresCatalogsLockFree(ctx, pool)
	require.NoError(t, err, "a catalog read waited on a live table")
	assert.Greater(t, indexes, 20, "the live schema's indexes were read")
	assert.Greater(t, routines, 50, "the live schema's routines were read")
}

// A view's columns are rows of the view's own relation in pg_attribute: they
// are read with the tables the view selects from held exclusively.
func TestSchemaCheckPostgres_ViewColumnsAreReadUnderAnExclusiveLock(t *testing.T) {
	pool := integtest.NewPool(t, pgAdminURL)
	ctx, stop := context.WithTimeout(context.Background(), schemaHangGuard)
	defer stop()
	holder, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback(context.WithoutCancel(ctx)) }()
	_, err = holder.Exec(ctx, `LOCK TABLE session, agent, message, turn_step, outbox_event IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	cols, err := arbor.ReadPostgresViewColumnsLockFree(ctx, pool)
	require.NoError(t, err, "a view's columns waited on a table")
	assert.Equal(t, []string{"agent_id text", "session_id text"}, cols["v_due_work"][:2])
	assert.Contains(t, cols, "turn_step_read")
}
