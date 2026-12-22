//go:build measure

package load_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// K-25's ordinary reads (docs/read-write.md §4.6, *A plan made young and
// kept*): the readers of outbox_read and turn_step_read in a database with
// healthy plans (every reply its own blob from the first row), so that a
// change to how the views reach ledger_blob can be shown to leave none of
// them slower. 120 other sessions of 8 delivered replies, "mine" with 600
// delivered replies then 100 not yet delivered, an outage of 30 sessions with
// 700 undelivered replies; the sweeper's read (StreamBacklog{OlderThan, Limit:
// 500}), the pump's read of one session's backlog (StreamBacklog{Session}),
// LedgerSince of a 500-row page and an actor's ledger page of 500
// (ActorLedger), each on the connection that kept its plan (12 calls first)
// and on a fresh connection's first call, with no statistics and after the
// test's own ANALYZE: the median of 50 calls, and the load average before and
// after.
//
//	go test -tags measure -run '^TestMeasureK25OrdinaryReads$' -count=1 -v -timeout 60m ./tests/load/ > out.txt
func TestMeasureK25OrdinaryReads(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Statistics | Connection | Read | Median of 50 | Rows returned |\n|---|---|---|---|---|\n")
	for _, analyzed := range []bool{false, true} {
		t.Run(fmt.Sprintf("analyzed=%v", analyzed), func(t *testing.T) {
			ctx := context.Background()
			pool := integtest.NewPool(t, url)
			autovacuumOffEverywhere(t, pool)
			seed, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			w := &loopWriter{t: t, s: seed, distinct: true}
			for i := range 120 {
				w.chatty(fmt.Sprintf("other-%d", i), 8, 0)
			}
			w.chatty("mine", 600, 100)
			w.outageViaStore(30, 0, 700)
			if analyzed {
				_, err := pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
			}
			stats := map[bool]string{false: "none", true: "analyzed"}[analyzed]
			reads := []struct {
				name string
				run  func(*postgres.CoordinationStore) (int, error)
			}{
				{"sweeper's read, 500 rows", func(s *postgres.CoordinationStore) (int, error) {
					r, err := s.StreamBacklog(ctx, domain.StreamQuery{OlderThan: coordtest.T0().Add(time.Hour), Limit: 500})
					return len(r), err
				}},
				{"pump's read, one session's backlog", func(s *postgres.CoordinationStore) (int, error) {
					r, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "mine"})
					return len(r), err
				}},
				{"LedgerSince, 500 rows", func(s *postgres.CoordinationStore) (int, error) {
					r, err := s.LedgerSince(ctx, "mine", 0, 500)
					return len(r), err
				}},
				{"ActorLedger, 500 rows", func(s *postgres.CoordinationStore) (int, error) {
					r, err := s.ActorLedger(ctx, "mine", "mine-root", 0, 500, false)
					return len(r), err
				}},
			}
			for _, r := range reads {
				kept := newHeldStore(t, pool)
				var rows int
				for range 12 {
					rows, err = r.run(kept.s)
					require.NoError(t, err)
				}
				require.Positive(t, rows, r.name)
				before := loadAvg()
				var ds []time.Duration
				for range 50 {
					began := time.Now()
					_, err := r.run(kept.s)
					ds = append(ds, time.Since(began))
					require.NoError(t, err)
				}
				fmt.Fprintf(&b, "| %s | kept | %s | %s | %d |\n", stats, r.name, median(ds), rows)
				t.Logf("MEASURE K-25 ordinary %s kept %s: %s (load %s -> %s)", stats, r.name, median(ds), before, loadAvg())
				ds = nil
				before = loadAvg()
				for range 50 {
					f := newHeldStore(t, pool)
					began := time.Now()
					_, err := r.run(f.s)
					ds = append(ds, time.Since(began))
					require.NoError(t, err)
					f.pool.Close()
				}
				fmt.Fprintf(&b, "| %s | fresh, first call | %s | %s | %d |\n", stats, r.name, median(ds), rows)
				t.Logf("MEASURE K-25 ordinary %s fresh %s: %s (load %s -> %s)", stats, r.name, median(ds), before, loadAvg())
			}
		})
	}
	t.Logf("MEASURE K-25 ordinary reads (load average %s):\n%s", loadAvg(), b.String())
}
