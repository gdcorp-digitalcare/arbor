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
	"github.com/loaapp/arbor/store/plantest"
)

// TestMeasurePostgresUpkeepPosition is the upkeep plan's step 1, item 6:
// the position index (outbox_unpumped_pos_idx) in the outage and the slow
// follower shapes, and whether a bloated one changes any plan that reads
// it. A database is aged by the shape (1,000 other sessions of 20 replies,
// a subject with 1,200 delivered, 36-character ids), the subject has a
// backlog of 5 lines, and every statement that can read the index is read
// in the plans a connection makes (first call, kept plan, generic plan) and
// timed (the store's read, the median of 50): the sweeper's read of every
// session's backlog with the page of the sweeper's (500) and the existing
// sweep plan tests' second size (2), and the pump's read of the subject. In
// the states: both indexes bloated; the agent index rebuilt alone; both
// rebuilt; and, on a second database, the position index rebuilt alone.
// The plans are the whole call's reads of outbox_event (btReads).
//
//	go test -tags measure -p 1 -run '^TestMeasurePostgresUpkeepPosition$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasurePostgresUpkeepPosition(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	older := coordtest.T0().Add(time.Hour)
	olderSQL := fmt.Sprintf("'%s'::timestamptz", older.Format(time.RFC3339Nano))
	var b strings.Builder
	b.WriteString("| Shape | State | Pages agent / position | Live | Read | First call | Kept plan | Generic plan | The store's read, median of 50 (ms) |\n|---|---|---|---|---|---|---|---|---|\n")
	for _, seq := range []string{"outage", "slow follower"} {
		for _, path := range [][]string{{"both bloated", "agent index rebuilt", "both rebuilt"}, {"both bloated", "position index rebuilt"}} {
			t.Run(fmt.Sprintf("%s/%s", seq, strings.Join(path, ">")), func(t *testing.T) {
				pool := plantest.NewPlanPool(t, url)
				d, subjects, _ := upSeed(t, pool, upShape{seq: seq, history: 1200, others: 1000, rounds: 20, long: true, backlogs: []int{5}})
				subject := subjects[0]
				for _, state := range path {
					switch state {
					case "agent index rebuilt":
						_, err := pool.Exec(ctx, `REINDEX INDEX CONCURRENTLY `+upAgentIdx)
						require.NoError(t, err)
					case "position index rebuilt":
						_, err := pool.Exec(ctx, `REINDEX INDEX CONCURRENTLY `+upPosIdx)
						require.NoError(t, err)
					case "both rebuilt":
						upReindex(t, pool)
					}
					_, err := d.turn(ctx, subject, upLines(5), false)
					require.NoError(t, err)
					_, err = pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
					pa, pp, live := upPages(t, pool, upAgentIdx), upPages(t, pool, upPosIdx), upCappedCount(t, pool)
					for _, rd := range []struct {
						name, call string
						q          domain.StreamQuery
					}{
						{"sweeper, a page of 500", fmt.Sprintf(`SELECT * FROM stream_backlog('', '', 0, false, %s, 500)`, olderSQL), domain.StreamQuery{OlderThan: older, Limit: 500}},
						{"sweeper, a page of 2", fmt.Sprintf(`SELECT * FROM stream_backlog('', '', 0, false, %s, 2)`, olderSQL), domain.StreamQuery{OlderThan: older, Limit: 2}},
						{"pump, the subject", fmt.Sprintf(`SELECT * FROM stream_backlog('%s', '', 0, false, NULL, 500)`, subject), domain.StreamQuery{Session: subject, Limit: 500}},
					} {
						first, kept, generic := planKinds(t, pool, rd.call)
						var ds []time.Duration
						for i := range 55 {
							t0 := time.Now()
							_, err := d.s.StreamBacklog(ctx, rd.q)
							require.NoError(t, err)
							if i >= 5 {
								ds = append(ds, time.Since(t0))
							}
						}
						fmt.Fprintf(&b, "| %s | %s | %d / %d | %d | %s | %s | %s | %s | %s |\n", seq, state, pa, pp, live, rd.name, btReads(first), btReads(kept), btReads(generic), ms(median(ds)))
						t.Logf("MEASURE upp %s / %s / %s: pages %d / %d; first %s; kept %s; generic %s; %s ms", seq, state, rd.name, pa, pp, btReads(first), btReads(kept), btReads(generic), ms(median(ds)))
					}
					_, err = pool.Exec(ctx, `DELETE FROM outbox_event WHERE agent_id = $1 AND pumped_at IS NULL`, btRoot(subject))
					require.NoError(t, err)
				}
				var procs []string
				rows, err := pool.Query(ctx, `SELECT proname FROM pg_proc WHERE pronamespace = current_schema()::regnamespace AND prosrc ~ 'pumped_at IS NULL' ORDER BY 1`)
				require.NoError(t, err)
				for rows.Next() {
					var n string
					require.NoError(t, rows.Scan(&n))
					procs = append(procs, n)
				}
				rows.Close()
				t.Logf("MEASURE upp functions whose text holds the partial indexes' predicate (pumped_at IS NULL): %s", strings.Join(procs, ", "))
			})
		}
	}
	t.Logf("MEASURE upp table:\n%s", b.String())
}

// TestMeasurePostgresUpkeepBefore is item 8: the pump's read in the outage
// and the slow-follower shapes at 1,200 and 12,000 delivered, on the table
// as the shape leaves it (ANALYZE run) and after a rebuild of both partial
// indexes: the store's read (median of 50), the page step's time, the
// buffers the whole call touched, and the page step's rows (redCost: the
// seeds are redSeed's, short ids, as docs/read-write.md §4.6's figures
// were taken: 1.55 ms against 1.39 and 2.96 against 1.32; 455 against 314
// and 616 against 182 buffers).
func TestMeasurePostgresUpkeepBefore(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	var b strings.Builder
	b.WriteString("| Shape | Delivered | Indexes (agent / position pages) | Read ms | Page step ms | Buffers | Page step's verdict and rows | Rebuild of both ms |\n|---|---|---|---|---|---|---|---|\n")
	for _, seq := range []string{"outage", "slow follower"} {
		for _, h := range []int{1200, 12000} {
			t.Run(fmt.Sprintf("%s/%d", seq, h), func(t *testing.T) {
				pool := plantest.NewPlanPool(t, url)
				d := redSeedRounds(t, pool, seq, h, 20)
				_, err := pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				for _, rep := range []int{1, 2} {
					pa, pp := upPages(t, pool, upAgentIdx), upPages(t, pool, upPosIdx)
					r0, p0, b0, v0 := redCost(t, d)
					fmt.Fprintf(&b, "| %s | %d | bloated (run %d): %d / %d | %s | %s | %d | %s | |\n", seq, h, rep, pa, pp, ms(r0), p0, b0, v0)
					t.Logf("MEASURE upb %s/%d bloated run %d (load %s): %d / %d pages; read %s ms, page step %s ms, %d buffers, %s", seq, h, rep, loadAverage(), pa, pp, ms(r0), p0, b0, v0)
				}
				took := upReindex(t, pool)
				for _, rep := range []int{1, 2} {
					pa, pp := upPages(t, pool, upAgentIdx), upPages(t, pool, upPosIdx)
					r1, p1, b1, v1 := redCost(t, d)
					fmt.Fprintf(&b, "| %s | %d | rebuilt (run %d): %d / %d | %s | %s | %d | %s | %s |\n", seq, h, rep, pa, pp, ms(r1), p1, b1, v1, ms(took))
					t.Logf("MEASURE upb %s/%d rebuilt run %d (load %s): %d / %d pages; read %s ms, page step %s ms, %d buffers, %s", seq, h, rep, loadAverage(), pa, pp, ms(r1), p1, b1, v1)
				}
			})
		}
	}
	t.Logf("MEASURE upb table:\n%s", b.String())
}

// TestMeasurePostgresUpkeepBacklogRepro is item 1's point that pages alone
// do not decide the flip: docs/read-write.md §4.6 read, on one seed, a
// backlog of 1 reply by the partial index and a backlog of 5 lines by the
// delivered history. On the outage and the slow follower (1,200 delivered, 1,000
// others, the seed's own bloat, short ids as that section's), the same
// subject is given each backlog in turn (a reply, a line, 2, 3, 5 and 10
// lines, 5 replies), each read after ANALYZE three times (the statistics a
// fresh ANALYZE gives), and the §4.6 order as it was (1 reply, read,
// delivered; 5 lines, read, delivered) and swapped.
func TestMeasurePostgresUpkeepBacklogRepro(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	var b strings.Builder
	b.WriteString("| Shape | Variant | Backlog | Pages agent / position | Live | Subject's delivered | First | Kept | Generic | Verdict |\n|---|---|---|---|---|---|---|---|---|---|\n")
	for _, seq := range []string{"outage", "slow follower"} {
		t.Run(seq, func(t *testing.T) {
			pool := plantest.NewPlanPool(t, url)
			d, subjects, _ := upSeed(t, pool, upShape{seq: seq, history: 1200, others: 1000, rounds: 20, long: false, backlogs: []int{1}})
			subject := subjects[0]
			add := func(variant string, c upCell) {
				fmt.Fprintf(&b, "| %s | %s | %d | %d / %d | %d | %d | %s | %s | %s | %s |\n", seq, variant, c.b, c.pagesAgent, c.pagesPos, c.live, c.history, c.plans[0], c.plans[1], c.plans[2], c.verdict())
				t.Logf("MEASURE upr %s %s: backlog %d, pages %d / %d: %s %s %s", seq, variant, c.b, c.pagesAgent, c.pagesPos, c.plans[0], c.plans[1], c.plans[2])
			}
			reply := func(n int) []domain.Send { return d.replies(subject, n) }
			for _, v := range []struct {
				name  string
				sends []domain.Send
			}{{"1 reply", reply(1)}, {"1 line", upLines(1)}, {"2 lines", upLines(2)}, {"3 lines", upLines(3)}, {"5 lines", upLines(5)}, {"10 lines", upLines(10)}, {"5 replies", reply(5)}} {
				for rep := range 3 {
					add(fmt.Sprintf("%s, read %d (removed after)", v.name, rep+1), upReadSends(t, d, subject, v.sends, false))
				}
			}
			// the §4.6 order, then the swapped one: each delivered after its read, so the history grows by it
			add("§4.6's order: 1 reply, delivered after", upReadSends(t, d, subject, reply(1), true))
			add("§4.6's order: then 5 lines, delivered after", upReadSends(t, d, subject, upLines(5), true))
			add("swapped: 5 lines, delivered after", upReadSends(t, d, subject, upLines(5), true))
			add("swapped: then 1 reply, delivered after", upReadSends(t, d, subject, reply(1), true))
			_ = ctx
		})
	}
	t.Logf("MEASURE upr table:\n%s", b.String())
}

// TestMeasurePostgresUpkeepElsewhere is a dimension the plan's list leaves
// out: the live rows of OTHER sessions. The plan the pump's page takes on a
// small backlog is often the partial index by position alone, which holds
// every session's backlog and filters the subject's actor out of it; it is
// cheap while the node's whole backlog is a handful and not otherwise. A
// database is aged (outage, 1,200, 36-character ids), rebuilt, grown to the
// stages' pages, and at each the other sessions are given 0, 100, 1,000 and
// 9,000 undelivered rows (cumulative) before the subjects' backlogs of 1 and
// 5 lines are read.
func TestMeasurePostgresUpkeepElsewhere(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString(upCellHead)
	pool := plantest.NewPlanPool(t, url)
	d, subjects, others := upSeed(t, pool, upShape{seq: "outage", history: 1200, others: 1000, rounds: 20, long: true, backlogs: []int{1, 5}})
	upReindex(t, pool)
	live := 0
	for _, target := range measureInts(t, "MEASURE_UP_STAGES", []int{8, 64, 128}) {
		for upPages(t, pool, upAgentIdx) < target {
			upChurn(t, d, "outage", others, max((target-upPages(t, pool, upAgentIdx))*50, 30))
		}
		live = 0
		for _, elsewhere := range []int{0, 100, 1000, 9000} {
			upAddLive(t, d, others, elsewhere-live)
			live = elsewhere
			for i, bl := range []int{1, 5} {
				c := upRead(t, d, subjects[i], bl)
				label := fmt.Sprintf("grown to %d, %d live elsewhere", target, elsewhere)
				b.WriteString(c.row(label) + "\n")
				t.Logf("MEASURE upe %s", c.row(label))
			}
		}
		upSweep(t, d) // the elsewhere rows delivered again for the next stage
	}
	t.Logf("MEASURE upe table:\n%s", b.String())
}
