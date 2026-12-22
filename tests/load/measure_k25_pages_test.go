//go:build measure

package load_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// K-25's remainder, the ledger reads' pages (docs/read-write.md §4.6): the
// database of TestMeasureK25OrdinaryReads (healthy plans, every reply its own
// blob), and LedgerSince and an actor's ledger read in pages of 1, 10 and 500
// rows, each on the connection that kept its plan (12 calls first) and on a
// fresh connection's first call, with no statistics and after the test's own
// ANALYZE: the median of 50 calls, and the load average before and after. A
// tail reads the small pages most: LedgerSince's "tail" rows are the last n of
// the session, the actor's ledger's backward reads start at its head.
//
//	go test -tags measure -run '^TestMeasureK25LedgerPages$' -count=1 -v -timeout 60m ./tests/load/ > out.txt
func TestMeasureK25LedgerPages(t *testing.T) {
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
			all, err := seed.LedgerSince(ctx, "mine", 0, 0)
			require.NoError(t, err)
			require.Greater(t, len(all), 1000)
			last := func(n int) int64 { return all[len(all)-n-1].Pos }
			type read struct {
				name string
				want int
				run  func(*postgres.CoordinationStore) (int, error)
			}
			var reads []read
			for _, n := range []int{1, 10, 500} {
				reads = append(reads,
					read{fmt.Sprintf("LedgerSince from 0, %d rows", n), n, func(s *postgres.CoordinationStore) (int, error) {
						r, err := s.LedgerSince(ctx, "mine", 0, n)
						return len(r), err
					}},
					read{fmt.Sprintf("ActorLedger forward from 1, %d rows", n), n, func(s *postgres.CoordinationStore) (int, error) {
						r, err := s.ActorLedger(ctx, "mine", "mine-root", 1, n, false)
						return len(r), err
					}},
					read{fmt.Sprintf("ActorLedger backward from the head, %d rows", n), n, func(s *postgres.CoordinationStore) (int, error) {
						r, err := s.ActorLedger(ctx, "mine", "mine-root", 0, n, true)
						return len(r), err
					}})
			}
			for _, n := range []int{1, 10} {
				after := last(n)
				reads = append(reads, read{fmt.Sprintf("LedgerSince at the tail, %d rows", n), n, func(s *postgres.CoordinationStore) (int, error) {
					r, err := s.LedgerSince(ctx, "mine", after, 500)
					return len(r), err
				}})
			}
			for _, r := range reads {
				kept := newHeldStore(t, pool)
				var rows int
				for range 12 {
					rows, err = r.run(kept.s)
					require.NoError(t, err)
				}
				require.Equal(t, r.want, rows, r.name)
				before := loadAvg()
				var ds []time.Duration
				for range 50 {
					began := time.Now()
					_, err := r.run(kept.s)
					ds = append(ds, time.Since(began))
					require.NoError(t, err)
				}
				fmt.Fprintf(&b, "| %s | kept | %s | %s | %d |\n", stats, r.name, median(ds), rows)
				t.Logf("MEASURE K-25 pages %s kept %s: %s (load %s -> %s)", stats, r.name, median(ds), before, loadAvg())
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
				t.Logf("MEASURE K-25 pages %s fresh %s: %s (load %s -> %s)", stats, r.name, median(ds), before, loadAvg())
			}
		})
	}
	t.Logf("MEASURE K-25 ledger pages (load average %s):\n%s", loadAvg(), b.String())
}
