//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// adminURL points at a maintenance database on the test server; each store
// gets its own throwaway database created from it.
var adminURL string

// TestMain boots one Postgres for the package (integtest.StartPostgres: the
// server named by ARBOR_TEST_POSTGRES_URL, or an embedded Postgres 17).
func TestMain(m *testing.M) {
	integtest.RunWithPostgres(m, func(url string) { adminURL = url })
}

// newPool creates a fresh database, migrates it from the embedded SQL, and
// drops it when the test ends.
func newPool(t *testing.T) *pgxpool.Pool { return integtest.NewPool(t, adminURL) }

func TestCoordinationStore_Contract(t *testing.T) {
	coordtest.Run(t, func(t *testing.T) domain.CoordinationStore {
		pool := newPool(t)
		requirePrevInvariantAfter(t, pool)   // prev_pos and out_pos, on what the case left
		requireSessionHeadsAfter(t, pool)    // session_head against every row, on what the case left
		requireLedgerPagesAfter(t, pool)     // every ledger page against the statements before K-83
		requireSessionColumnsAfter(t, pool)  // each step's and outbox row's session its agent's
		requireNoDanglingBlobsAfter(t, pool) // every sha a row names is in ledger_blob (K-88)
		s, err := postgres.NewCoordinationStore(context.Background(), pool)
		require.NoError(t, err)
		return blobInvariantStore{CoordinationStore: s, pool: pool} // and after each commit
	})
}

// A store whose pool is closed answers every call unavailable, as the
// memory store that is down and the SQLite store whose database is closed do.
func TestCoordinationStore_Down(t *testing.T) {
	coordtest.RunDown(t, func(t *testing.T) (domain.CoordinationStore, func()) {
		pool := newPool(t)
		s, err := postgres.NewCoordinationStore(context.Background(), pool)
		require.NoError(t, err)
		return s, pool.Close
	})
}

// A failure with no SQLSTATE that is not the connection or the context (a
// Scan, a wrong number of destinations or arguments, an argument that
// cannot be encoded) is a bug: internal, never retried. It was
// unavailable before storeerr, so a node would have retried it forever.
func TestMapErr_ABugIsInternal(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	var n int
	cases := map[string]error{
		"scan text into int":        pool.QueryRow(ctx, `SELECT 'x'`).Scan(&n),
		"wrong number of dest args": pool.QueryRow(ctx, `SELECT 1, 2`).Scan(&n),
	}
	_, cases["wrong number of args"] = pool.Exec(ctx, `SELECT $1::int + $2::int`, 1)
	_, cases["an argument that cannot be encoded"] = pool.Exec(ctx, `SELECT $1::text`, struct{ C chan int }{})
	for name, err := range cases {
		require.Error(t, err, name)
		got := postgres.MapErr(ctx, err)
		t.Logf("%s: %T %v -> %v", name, err, err, got)
		assert.True(t, domain.HasCode(got, "internal"), "%s: %v", name, got)
		assert.False(t, domain.IsRetryable(got), "%s is not retryable", name)
	}
}

// A backend terminated under the pool (an administrator's shutdown,
// SQLSTATE 57P01) is the server going away: the call could not be carried,
// so the store answers unavailable and retryable (it was internal.store
// before storeerr).
func TestBackendTerminatedIsUnavailable(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	_, err = s.FindSessions(ctx, domain.SessionFilter{})
	require.NoError(t, err)
	admin, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	require.NoError(t, err)
	defer admin.Close(ctx)
	_, err = admin.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`)
	require.NoError(t, err)

	_, err = s.FindSessions(ctx, domain.SessionFilter{})
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
}

// TestMigrate_Idempotent re-applies the on-disk files over an already
// migrated database: every statement must be CREATE OR REPLACE / IF NOT EXISTS.
func TestMigrate_Idempotent(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	require.NoError(t, postgres.Migrate(ctx, pool, "sql"))
	require.NoError(t, postgres.Migrate(ctx, pool, ""))

	var n int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		  WHERE n.nspname = 'public' AND p.proname = 'commit_step'`).Scan(&n))
	require.Equal(t, 1, n, "CREATE OR REPLACE keeps one definition")
}

// Deleting a session and its fork leaves no row behind in any kernel table,
// including those no read reaches once the session is gone (an actor's own
// ledger, a fork's origin positions).
func TestDeleteSessionLeavesNoRow(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	tables := []string{"session", "agent", "message", "turn_step", "outbox_event", "ledger_event", "binding", "ledger_origin", "actor_ledger", "write_end", "ledger_blob"}
	count := func(table string) int {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n))
		return n
	}
	sessions := coordtest.ClosedRichSession(t, s)
	for _, table := range tables {
		require.NotZero(t, count(table), "the fixture writes %s", table)
	}
	for _, id := range sessions {
		deleted, err := s.DeleteSession(ctx, id)
		require.NoError(t, err)
		require.True(t, deleted)
	}
	for _, table := range tables {
		require.Zero(t, count(table), "%s is empty", table)
	}
}

// The ledger's bytes are stored once in ledger_blob and shared by a fork
// (coordtest LedgerBlobs): a fork adds no blob row, reads its copies
// re-keyed (turn_step_read, outbox_read), identical bytes share a row, and
// a removal (_remove_rows) takes only the rows nothing else names.
func TestLedgerBlobs(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.LedgerBlobs(t, s, func() int {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM ledger_blob`).Scan(&n))
		return n
	})
}

// Every row that names a session carries its placement (docs/2026-11-07-design-placement.md
// §6): a column the table generates from the session id, as
// domain.PlacementOf does (a table keyed by its agent, from the agent id,
// which carries its session's). The tables keyed by neither are listed.
func TestEveryRowNamingASessionCarriesItsPlacement(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.ClosedRichSession(t, s)

	kernel := map[string]string{"session": "id", "agent": "session_id", "message": "session_id", "ledger_event": "session_id",
		"binding": "session_id", "write_end": "session_id", "lifecycle_call": "session_id",
		"turn_step": "agent_id", "outbox_event": "agent_id", "actor_ledger": "agent_id", "agent_open_turn": "agent_id"}
	unplaced := []string{"ledger_origin", "ledger_blob"}
	hasColumn := func(table, col string) bool {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1 AND column_name = $2`, table, col).Scan(&n))
		return n == 1
	}
	for _, table := range unplaced {
		assert.False(t, hasColumn(table, "session_id") || hasColumn(table, "agent_id"), "%s names a session or an actor: it carries a placement", table)
		assert.False(t, hasColumn(table, "placement"), "%s names no session", table)
	}
	for table, key := range kernel {
		require.True(t, hasColumn(table, "placement"), "%s carries a placement", table)
		rows, err := pool.Query(ctx, `SELECT `+key+`, placement FROM `+table)
		require.NoError(t, err)
		n := 0
		for rows.Next() {
			var id, p string
			require.NoError(t, rows.Scan(&id, &p))
			assert.Equal(t, domain.PlacementOf(id), p, "%s row of %q", table, id)
			n++
		}
		require.NoError(t, rows.Err())
		rows.Close()
		if table != "lifecycle_call" && table != "agent_open_turn" { // the fixture may leave no turn open
			assert.Positive(t, n, "the fixture writes %s", table)
		}
	}
	// the generated expression is PlacementOf's rule
	for _, id := range []string{"care.1", "care.a.b", "s1", ".x", "Care.x", "a b.x", "-a.x", "9.x", "a-b_c.x",
		strings.Repeat("a", 64) + ".x", strings.Repeat("a", 65) + ".x", "a/b.x"} {
		var got string
		require.NoError(t, pool.QueryRow(ctx, `SELECT CASE WHEN $1::text ~ '^[a-z0-9][a-z0-9_-]{0,63}\.' THEN split_part($1::text, '.', 1) ELSE '' END`, id).Scan(&got))
		assert.Equal(t, domain.PlacementOf(id), got, "id %q", id)
	}
}

// An outbox row sent with no body keeps no ledger blob (coordtest
// OutboxNoBodyBlobs).
func TestAnOutboxRowWithNoBodyKeepsNoBlob(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.OutboxNoBodyBlobs(t, s, func() int {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM ledger_blob`).Scan(&n))
		return n
	})
}
