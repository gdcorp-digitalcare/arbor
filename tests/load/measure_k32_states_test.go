//go:build measure

package load_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// K-32 (docs/tasks.md; docs/read-write.md §4.6): a backlog read that returns
// 500 rows, on Postgres, in three statistics states, for the sweeper's read
// (StreamQuery{OlderThan, Limit: 500}, runtime/pump.go Sweep) and the pump's
// (StreamQuery{Session, Limit: 500} after a commit that wrote for the
// outside), through the store's own StreamBacklog, as built.
//
//	go test -tags measure -run '^TestMeasureK32PumpStates$' -count=1 -v -timeout 60m ./tests/load/
//	go test -tags measure -run '^TestMeasureK32SweeperStates$' -count=1 -v -timeout 60m ./tests/load/
//
// Every table has autovacuum off from before the first row. "kept": a
// connection of a pool of one that made 12 reads on the quiet database, then
// the outage written, no ANALYZE; "none": no statistics ever, a connection
// planning each call afresh (plan_cache_mode = force_custom_plan); "analyzed":
// the same after an ANALYZE.

func k32Facts(plans []string) string {
	var out []string
	for _, p := range plans {
		var last = -1
		for _, l := range strings.Split(p, "\n") {
			if strings.Contains(l, " on outbox_event") || strings.Contains(l, " on ledger_blob") {
				name := l
				if m := planNodeRe.FindStringSubmatch(l); m != nil {
					name = m[2]
				}
				rows := 0
				if r := pgRowsRe.FindStringSubmatch(l); r != nil {
					var a, b int
					fmt.Sscan(r[1], &a)
					fmt.Sscan(r[2], &b)
					rows = a * b
				}
				out = append(out, fmt.Sprintf("%s read %d", strings.TrimSpace(name), rows))
				last = len(out) - 1
			} else if m := pgRemovedRe.FindStringSubmatch(l); m != nil && last >= 0 {
				out[last] += ", removed " + m[1]
				last = -1
			}
		}
	}
	return fmt.Sprintf("%d statements; %s", len(plans), strings.Join(out, "; "))
}

func k32Measure(t *testing.T, h *heldStore, q domain.StreamQuery) (time.Duration, string) {
	t.Helper()
	read := func() error {
		got, err := h.s.StreamBacklog(context.Background(), q)
		if err == nil && len(got) != 500 {
			err = fmt.Errorf("read returned %d rows, want 500", len(got))
		}
		return err
	}
	require.NoError(t, read())
	plans := h.explain(t, func() { require.NoError(t, read()) })
	return blobRead(t, read), k32Facts(plans)
}

func k32Custom(t *testing.T, h *heldStore) *heldStore {
	_, err := h.pool.Exec(context.Background(), `SET plan_cache_mode = force_custom_plan`)
	require.NoError(t, err)
	return h
}

func TestMeasureK32PumpStates(t *testing.T) {
	others := measureInts(t, "MEASURE_K32_OTHERS", []int{9000, 90000})
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	var b strings.Builder
	b.WriteString("| Other sessions' delivered rows | State | Pump's read (500 rows) | Outbox / blob nodes |\n|---|---|---|---|\n")
	for _, n := range others {
		t.Run(fmt.Sprintf("others=%d", n), func(t *testing.T) {
			pool := integtest.NewPool(t, url)
			autovacuumOffEverywhere(t, pool)
			d := &pumpDB{pool: pool, at: coordtest.T0()}
			d.s = k32Store(t, pool)
			newPumpSession(t, d, 1000)
			d.shape(t, "one", 0)
			q := domain.StreamQuery{Session: pumpSID, Limit: 500}
			kept := newHeldStore(t, pool)
			pid := kept.pid(t)
			for range 12 {
				got, err := kept.s.StreamBacklog(ctx, q)
				require.NoError(t, err)
				require.Len(t, got, 1)
			}
			d.others(t, n, false)
			d.shape(t, "rows", 600)
			custom := k32Custom(t, newHeldStore(t, pool))
			row := func(state string, h *heldStore) {
				dur, facts := k32Measure(t, h, q)
				t.Logf("MEASURE k32 pump others=%d %s: %s; %s", n, state, dur, facts)
				fmt.Fprintf(&b, "| %d | %s | %s | %s |\n", n, state, dur, facts)
			}
			row("kept (12 reads when quiet, no ANALYZE)", kept)
			require.Equal(t, pid, kept.pid(t))
			t.Log(statsState(t, pool))
			row("none (planned afresh)", custom)
			_, err := pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			row("analyzed (planned afresh)", k32Custom(t, newHeldStore(t, pool)))
		})
	}
	t.Logf("MEASURE k32 pump:\n%s", b.String())
}

func TestMeasureK32SweeperStates(t *testing.T) {
	sizes := measureInts(t, "MEASURE_K32_UNDELIVERED", []int{5000, 50000})
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	var b strings.Builder
	b.WriteString("| Undelivered rows | State | Sweeper's read (500 rows) | Outbox / blob nodes |\n|---|---|---|---|\n")
	for _, n := range sizes {
		t.Run(fmt.Sprintf("undelivered=%d", n), func(t *testing.T) {
			pool := integtest.NewPool(t, url)
			autovacuumOffEverywhere(t, pool)
			w := &loopWriter{t: t, s: k32Store(t, pool), distinct: true}
			for i := range 120 {
				w.chatty(fmt.Sprintf("other-%d", i), 8, 0)
			}
			w.chatty("mine", 8, 5)
			q := domain.StreamQuery{OlderThan: coordtest.T0().Add(time.Hour), Limit: 500}
			kept := newHeldStore(t, pool)
			pid := kept.pid(t)
			for range 12 {
				_, err := kept.s.StreamBacklog(ctx, q)
				require.NoError(t, err)
			}
			w.outage(100, 50000, n, pool)
			custom := k32Custom(t, newHeldStore(t, pool))
			row := func(state string, h *heldStore) {
				dur, facts := k32Measure(t, h, q)
				t.Logf("MEASURE k32 sweeper undelivered=%d %s: %s; %s", n, state, dur, facts)
				fmt.Fprintf(&b, "| %d | %s | %s | %s |\n", n, state, dur, facts)
			}
			row("kept (12 sweeps when quiet, no ANALYZE)", kept)
			require.Equal(t, pid, kept.pid(t))
			t.Log(statsState(t, pool))
			row("none (planned afresh)", custom)
			_, err := pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			row("analyzed (planned afresh)", k32Custom(t, newHeldStore(t, pool)))
		})
	}
	t.Logf("MEASURE k32 sweeper:\n%s", b.String())
}

func k32Store(t *testing.T, pool *pgxpool.Pool) *postgres.CoordinationStore {
	t.Helper()
	s, err := postgres.NewCoordinationStore(context.Background(), pool)
	require.NoError(t, err)
	return s
}
