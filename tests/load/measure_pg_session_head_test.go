//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// sessionHeadScan is session_head's body before it read write_end: every
// row of the session scanned, the reference the store's own
// session_head_test.go compares it with.
const sessionHeadScan = `CREATE OR REPLACE FUNCTION session_head(p_session text)
RETURNS bigint LANGUAGE sql STABLE AS $$
    SELECT greatest(
        (SELECT coalesce(max(greatest(m.seq, m.processed_pos)), 0) FROM message m WHERE m.session_id = p_session),
        (SELECT coalesce(max(o.pos), 0) FROM outbox_event o JOIN agent a ON a.id = o.agent_id WHERE a.session_id = p_session),
        (SELECT coalesce(max(e.pos), 0) FROM ledger_event e WHERE e.session_id = p_session),
        (SELECT coalesce(max(t.pos), 0) FROM turn_step t JOIN agent a ON a.id = t.agent_id WHERE a.session_id = p_session),
        (SELECT coalesce(max(a.closed_pos), 0) FROM agent a WHERE a.session_id = p_session));
$$`

// TestMeasurePostgresSessionHead times SessionSnapshot, which a paged ledger
// read calls once a page (the session row, its actors and session_head in one
// repeatable-read transaction), and session_head alone, with the write_end
// head and with the scan it replaced, on the same database: a long session
// (two actors, about 100,000 ledger rows) and a wide one (1,000 actors, a few
// rows each). Medians of MEASURE_CALLS (default 30) calls.
//
//	go test -tags measure -run '^TestMeasurePostgresSessionHead$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasurePostgresSessionHead(t *testing.T) {
	calls := measureEnv(t, "MEASURE_CALLS", 30)
	turns := measureEnv(t, "MEASURE_TURNS", 20000)
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	pool := ledgerDB(t, url, fmt.Sprintf("head_%d", os.Getpid()), "")
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "long", 1, turns)
	seedPGWidth(t, s, "wide", 1000, 1)
	coordtest.SeedConversations(t, s, "late", 3, 20) // sessions written after both
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	var rows int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM message WHERE session_id = 'long-s0'`).Scan(&rows))

	median := func(f func()) time.Duration {
		for range 5 {
			f()
		}
		var ds []time.Duration
		for range calls {
			t0 := time.Now()
			f()
			ds = append(ds, time.Since(t0))
		}
		slices.Sort(ds)
		return ds[len(ds)/2]
	}
	snapshot := func(sid string) func() {
		return func() {
			_, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{sid}})
			require.NoError(t, err)
		}
	}
	head := func(sid string) func() {
		return func() {
			var h int64
			require.NoError(t, pool.QueryRow(ctx, `SELECT session_head($1)`, sid).Scan(&h))
		}
	}
	heads := func(p *pgxpool.Pool) map[string]int64 {
		out := map[string]int64{}
		for _, sid := range []string{"long-s0", "wide", "late-s0"} {
			var h int64
			require.NoError(t, p.QueryRow(ctx, `SELECT session_head($1)`, sid).Scan(&h))
			out[sid] = h
		}
		return out
	}
	type figure struct{ snap, head time.Duration }
	measure := func() map[string]figure {
		out := map[string]figure{}
		for _, sid := range []string{"long-s0", "wide"} {
			out[sid] = figure{snap: median(snapshot(sid)), head: median(head(sid))}
		}
		return out
	}
	after, afterHeads := measure(), heads(pool)
	_, err = pool.Exec(ctx, sessionHeadScan)
	require.NoError(t, err)
	before, beforeHeads := measure(), heads(pool)
	require.Equal(t, beforeHeads, afterHeads, "the same heads either way")

	fmt.Printf("MEASURE session_head | session | rows | SessionSnapshot before | after | session_head before | after |\n")
	for _, sid := range []string{"long-s0", "wide"} {
		label := fmt.Sprintf("long (2 actors, %d messages)", rows)
		if sid == "wide" {
			label = "wide (1,000 actors)"
		}
		fmt.Printf("MEASURE session_head | %s | | %s | %s | %s | %s |\n", label, before[sid].snap, after[sid].snap, before[sid].head, after[sid].head)
	}
}
