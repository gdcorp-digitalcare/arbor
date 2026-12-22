//go:build measure

package load_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/plantest"
)

// TestMeasurePostgresUpkeepHealthy is the upkeep plan's step 1, items 2
// (the ratio for a healthy index under the cap) and 7 (the capped count's
// cost on a healthy table): a fresh database whose live undelivered rows
// are written by 300 other sessions, one reply a commit (the node's own
// writes, nothing delivered: an outage building, or a follower far behind),
// read at 5, 1,000, 9,000 and 10,001 live rows: both partial indexes'
// pages against live/40 and live/150, the same after a rebuild, and the
// capped count's time and buffers. Then the same after 5,000 replies of
// ordinary traffic (each read and marked before the session's next), which
// leave their entries in the indexes. With the ids of a node (36-character
// roots) and with the load seeds' short ones.
//
//	go test -tags measure -p 1 -run '^TestMeasurePostgresUpkeepHealthy$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasurePostgresUpkeepHealthy(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	var b strings.Builder
	b.WriteString("| Ids | Before | Live | Agent index pages | live/40 | pages / (live/40) | Position index pages | live/150 | pages / (live/150) | After a rebuild: agent / position | Capped count: first ms, median ms, buffers first / later, heap fetches first / later | Scan |\n|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, long := range []bool{true, false} {
		for _, before := range []string{"nothing", "5,000 replies of ordinary traffic"} {
			t.Run(fmt.Sprintf("long=%v/%s", long, before), func(t *testing.T) {
				pool := plantest.NewPlanPool(t, url)
				sids := upIDs(300, long)
				d := openBTDB(t, ctx, pool, plantest.Candidate{}, sids, func(*btDB) {})
				if before != "nothing" {
					require.NoError(t, btParallel(sids, 6, func(sid string) error {
						for range 5000 / len(sids) {
							if _, err := d.turn(ctx, sid, d.replies(sid, 1), true); err != nil {
								return err
							}
						}
						return nil
					}))
				}
				live := 0
				for _, target := range []int{5, 1000, 9000, 10001} {
					upAddLive(t, d, sids, target-live)
					live = target
					_, err := pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
					n := upCappedCount(t, pool)
					require.Equal(t, target, n)
					pa, pp := upPages(t, pool, upAgentIdx), upPages(t, pool, upPosIdx)
					cost := upCappedCost(t, pool, 51)
					row := fmt.Sprintf("| %v | %s | %d | %d | %.1f | %.2f | %d | %.1f | %.2f |", map[bool]string{true: "36-char roots", false: "short"}[long], before, target,
						pa, float64(target)/upAgentPerPage, float64(pa)/(float64(target)/upAgentPerPage), pp, float64(target)/upPosPerPage, float64(pp)/(float64(target)/upPosPerPage))
					fmt.Fprintf(&b, "%s", row)
					// the rebuild on a copy of the state is not possible; rebuild now and
					// grow again from the rebuilt indexes (the pages after are the fill of a build)
					ra, rp := -1, -1
					if target == 1000 || target == 9000 {
						upReindex(t, pool)
						ra, rp = upPages(t, pool, upAgentIdx), upPages(t, pool, upPosIdx)
					}
					after := "(not rebuilt)"
					if ra >= 0 {
						after = fmt.Sprintf("%d / %d", ra, rp)
					}
					fmt.Fprintf(&b, " %s | %s, %s, %d / %d, %d / %d | %s |\n", after, ms(cost.first), ms(cost.median), cost.buffersFirst, cost.buffersLast, cost.heapFirst, cost.heapLast, cost.scan)
					t.Logf("MEASURE uph long=%v %s live %d: agent %d pages, position %d; rebuilt %s; capped count %s ms first, %s median, buffers %d / %d, %s (load %s)",
						long, before, target, pa, pp, after, ms(cost.first), ms(cost.median), cost.buffersFirst, cost.buffersLast, cost.scan, loadAverage())
				}
			})
		}
	}
	t.Logf("MEASURE uph table:\n%s", b.String())
}

// TestMeasurePostgresUpkeepCappedBloated is item 7's second half: the
// capped count on a BLOATED index before any vacuum (the seed's own state:
// the shape's replies passed through both partial indexes, autovacuum off
// and no VACUUM, so the dead entries are all there), at 5, 1,000 and 10,001
// live rows, and the same chain after a rebuild of both indexes. The first
// execution is reported apart (it may find the entries dead and mark them,
// so the next ones do not walk them), then the median of the next 50.
func TestMeasurePostgresUpkeepCappedBloated(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	var b strings.Builder
	b.WriteString("| Shape | Indexes | Live | Agent / position pages | Capped count: first ms, median ms | Buffers first / later | Heap fetches first / later | Scan |\n|---|---|---|---|---|---|---|---|\n")
	for _, seq := range []string{"outage", "slow follower"} {
		for _, rebuilt := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/rebuilt=%v", seq, rebuilt), func(t *testing.T) {
				pool := plantest.NewPlanPool(t, url)
				d, subjects, others := upSeed(t, pool, upShape{seq: seq, history: 1200, others: 1000, rounds: 20, long: true, backlogs: []int{5}})
				if rebuilt {
					upReindex(t, pool)
				}
				state := map[bool]string{false: "bloated, no vacuum", true: "rebuilt"}[rebuilt]
				live := 0
				for _, target := range []int{5, 1000, 10001} {
					if live == 0 {
						_, err := d.turn(ctx, subjects[0], upLines(5), false)
						require.NoError(t, err)
						live = 5
					}
					upAddLive(t, d, others, target-live)
					live = target
					_, err := pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
					c := upCappedCost(t, pool, 51)
					require.Equal(t, min(target, 10001), c.count)
					fmt.Fprintf(&b, "| %s | %s | %d | %d / %d | %s, %s | %d / %d | %d / %d | %s |\n", seq, state, target, upPages(t, pool, upAgentIdx), upPages(t, pool, upPosIdx),
						ms(c.first), ms(c.median), c.buffersFirst, c.buffersLast, c.heapFirst, c.heapLast, c.scan)
					t.Logf("MEASURE upc %s %s live %d: agent %d pages, position %d; first %s ms, median %s ms; buffers %d / %d; heap fetches %d / %d; %s (load %s)", seq, state, target,
						upPages(t, pool, upAgentIdx), upPages(t, pool, upPosIdx), ms(c.first), ms(c.median), c.buffersFirst, c.buffersLast, c.heapFirst, c.heapLast, c.scan, loadAverage())
				}
			})
		}
	}
	t.Logf("MEASURE upc table:\n%s", b.String())
}
