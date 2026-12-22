//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// K-25's red sequence for the two readers the store sends from Go
// (LedgerSince of 500 rows, an actor's ledger page of 500): a connection that
// planned over a quiet database whose replies shared one body (or each its
// own, the control) and read each twelve times, then an outage of
// MEASURE_DELIVERED delivered and 600 undelivered replies, each its own
// blob, written through the store, then the same connection's read of a
// session of the outage: call 12 on two connections that kept their plans
// (one under auto_explain: the rows read of ledger_blob; one bare: the time),
// and calls 12 to 16 of the bare one.
//
//	MEASURE_DELIVERED=24400 go test -tags measure -run '^TestMeasureK25GoRedSequence$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureK25GoRedSequence(t *testing.T) {
	delivered := measureEnv(t, "MEASURE_DELIVERED", 1000)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Bodies | Statistics | ledger_blob rows | Read | Call 12's time | Median of calls 12 to 16 | ledger_blob rows read by call 12, per statement | Returned |\n|---|---|---|---|---|---|---|---|\n")
	for _, shape := range []string{"few blobs kept", "distinct from the start"} {
		for _, analyzed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/analyzed=%v", strings.ReplaceAll(shape, " ", "_"), analyzed), func(t *testing.T) {
				ctx := plantest.ReadGuard(t)
				_ = ctx
				bg := context.Background()
				pool := plantest.NewPlanPool(t, url)
				s, err := postgres.NewCoordinationStore(bg, pool)
				require.NoError(t, err)
				w := &loopWriter{t: t, s: s, distinct: shape == "distinct from the start"}
				for i := range 20 {
					w.chatty(fmt.Sprintf("other-%d", i), 4, 0)
				}
				w.chatty("mine", 4, 5)
				if analyzed {
					_, err := pool.Exec(bg, `ANALYZE`)
					require.NoError(t, err)
					plantest.AnalyzedByTheTest(t, pool)
				} else {
					plantest.NeverAnalyzed(t, pool)
				}
				timed, explained := newHeldStore(t, pool), newHeldStore(t, pool)
				reads := []struct {
					name string
					run  func(h *heldStore, session, root string) (int, error)
				}{
					{"LedgerSince, 500 rows", func(h *heldStore, session, _ string) (int, error) {
						r, err := h.s.LedgerSince(bg, session, 0, 500)
						return len(r), err
					}},
					{"ActorLedger, 500 rows", func(h *heldStore, session, root string) (int, error) {
						r, err := h.s.ActorLedger(bg, session, root, 0, 500, false)
						return len(r), err
					}},
				}
				for range 12 {
					for _, h := range []*heldStore{timed, explained} {
						for _, r := range reads {
							_, err := r.run(h, "mine", "mine-root")
							require.NoError(t, err)
						}
					}
				}
				plantest.AssertPlanSteady(t, pool)
				w.distinct = true
				w.outageViaStore(30, delivered, 600)
				plantest.AssertPlanSteady(t, pool)
				var blobs int
				require.NoError(t, pool.QueryRow(bg, `SELECT count(*) FROM ledger_blob`).Scan(&blobs))
				stats := map[bool]string{false: "none", true: "analyzed"}[analyzed]
				for _, r := range reads {
					var plans []string
					var got int
					plans = explained.explain(t, func() {
						var err error
						got, err = r.run(explained, "o-0", "o-0-root")
						require.NoError(t, err)
					})
					var ds []time.Duration
					for range 5 {
						began := time.Now()
						n, err := r.run(timed, "o-0", "o-0-root")
						ds = append(ds, time.Since(began))
						require.NoError(t, err)
						require.Equal(t, got, n)
					}
					if dir := os.Getenv("MEASURE_DUMP"); dir != "" && analyzed && shape == "distinct from the start" {
						name := strings.NewReplacer(" ", "_", ",", "").Replace(r.name)
						require.NoError(t, os.WriteFile(fmt.Sprintf("%s/plans-%d-%s.txt", dir, delivered, name), []byte(strings.Join(plans, "\n=====\n")), 0o644))
					}
					first := ds[0]
					sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
					fmt.Fprintf(&b, "| %s | %s | %d | %s | %s | %s | %s | %d |\n", shape, stats, blobs, r.name, first, ds[len(ds)/2], k25BlobReads(plans), got)
				}
			})
		}
	}
	t.Logf("MEASURE K-25 Go readers red sequence, %d delivered (load average %s):\n%s", delivered, loadAvg(), b.String())
}
