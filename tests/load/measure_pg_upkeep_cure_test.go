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
	"github.com/loaapp/arbor/store/plantest"
)

// TestMeasurePostgresUpkeepCureLasts is the upkeep plan's step 1, item 3:
// how long a rebuild's cure lasts. A database is aged by the shape's
// sequence (MEASURE_UP_SEQ, "outage" by default: 1,000 other sessions of 20
// replies and a subject with 1,200 delivered, 36-character ids), both
// partial indexes are rebuilt (REINDEX INDEX CONCURRENTLY), then ordinary
// traffic passes through the outbox and, every MEASURE_UP_STEP rows (1,000,
// then 5,000 after 50,000), the subject's page is read: a backlog of 5 lines
// written, ANALYZE, both indexes' pages, the live count, the plan's rule and
// the page step's three plans, the lines removed.
//
// MEASURE_UP_MODE is the traffic: "pump" (a reply of one of the other
// sessions, each read and marked before the session's next, six at a time)
// or "follower" (the others' replies marked in bulk after each step's
// round, and a session that gives its marks every 100 turns: the slow
// follower going on). MEASURE_UP_AV is "off" (autovacuum off on every table:
// the worst case) or "on" (the server's defaults, autovacuum free to run,
// each reading says how many runs outbox_event has had). MEASURE_UP_MAXROWS
// ends it (330,000: what 30 minutes pass at the load test's 182 turns a
// second, its 200 sessions at once) unless both the rule has tripped and a
// plan has read the history. With MEASURE_UP_WAIT seconds (autovacuum on),
// after the traffic the test waits at most that long for another autovacuum
// run of outbox_event (a server-side pg_sleep(1) a second: the one wait of
// these measures, bounded by its count, and it is the real autovacuum's
// naptime that is being waited out; the measure tag keeps it out of every
// suite) and reads again.
//
//	MEASURE_UP_MODE=pump MEASURE_UP_AV=off go test -tags measure -p 1 -run '^TestMeasurePostgresUpkeepCureLasts$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasurePostgresUpkeepCureLasts(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	seq := envOr("MEASURE_UP_SEQ", "outage")
	mode := envOr("MEASURE_UP_MODE", "pump")
	av := envOr("MEASURE_UP_AV", "off")
	maxRows := measureEnv(t, "MEASURE_UP_MAXROWS", 330000)
	step := measureEnv(t, "MEASURE_UP_STEP", 1000)
	wait := measureEnv(t, "MEASURE_UP_WAIT", 0)
	history := measureEnv(t, "MEASURE_UP_HISTORY", 1200)
	pool := plantest.NewPlanPool(t, url)
	if av == "on" {
		pool = integtest.NewPool(t, url)
	}
	d, subjects, others := upSeed(t, pool, upShape{seq: seq, history: history, others: 1000, rounds: 20, long: true, backlogs: []int{5, 0}})
	subject, follower := subjects[0], subjects[1]
	// with autovacuum on, no reading analyzes by hand (see upAnalyze), after one
	// ANALYZE of the seed that autoanalyze would have made by then
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	upAnalyze = av != "on"
	t.Cleanup(func() { upAnalyze = true })
	stat := func() (vac, an, dead int64) {
		require.NoError(t, pool.QueryRow(ctx, `SELECT autovacuum_count, autoanalyze_count, n_dead_tup FROM pg_stat_user_tables WHERE relname = 'outbox_event'`).Scan(&vac, &an, &dead))
		return
	}
	var b strings.Builder
	b.WriteString("| Rows passed | Seconds since the rebuild | Pages agent / position | Live | Rule trips agent / position | First | Kept | Generic | Verdict | outbox_event autovacuums / autoanalyzes / dead tuples |\n|---|---|---|---|---|---|---|---|---|---|\n")
	var tripAgent, tripPos, flipRows = -1, -1, -1
	var tripSecs, flipSecs float64
	began := time.Now()
	var traffic time.Duration
	reading := func(rows int, label string, record bool) upCell {
		c := upRead(t, d, subject, 5)
		secs := time.Since(began).Seconds()
		v, a, dead := stat()
		if !record {
			// the state before the rebuild is not an event of the cure
		} else if c.ruleAgent && tripAgent < 0 {
			tripAgent, tripSecs = rows, secs
		}
		if record && c.rulePos && tripPos < 0 {
			tripPos = rows
		}
		if record && c.anyRed() && flipRows < 0 {
			flipRows, flipSecs = rows, secs
		}
		fmt.Fprintf(&b, "| %s | %.0f | %d / %d | %d | %v / %v | %s | %s | %s | %s | %d / %d / %d |\n", label, secs, c.pagesAgent, c.pagesPos, c.live, c.ruleAgent, c.rulePos,
			c.plans[0], c.plans[1], c.plans[2], c.verdict(), v, a, dead)
		t.Logf("MEASURE upl %s/%s/av=%s %s rows, %.0f s: agent %d, position %d pages; rule %v / %v; %s %s %s; av %d, aa %d, dead %d", seq, mode, av, label, secs, c.pagesAgent, c.pagesPos,
			c.ruleAgent, c.rulePos, c.plans[0], c.plans[1], c.plans[2], v, a, dead)
		return c
	}
	t.Logf("MEASURE upl seeded %s (load %s) in %s: agent %d pages, position %d", seq, loadAverage(), time.Since(began).Round(time.Second), upPages(t, pool, upAgentIdx), upPages(t, pool, upPosIdx))
	if av == "on" {
		v, a, dead := stat()
		t.Logf("MEASURE upl before the rebuild: outbox_event autovacuums %d, autoanalyzes %d, dead tuples %d", v, a, dead)
	}
	began = time.Now()
	reading(0, "bloated, before the rebuild", false)
	took := upReindex(t, pool)
	t.Logf("MEASURE upl rebuilt in %s", took.Round(time.Millisecond))
	began = time.Now() // the seconds count from the rebuild
	reading(0, "rebuilt", false)
	passed := 0
	for passed < maxRows {
		n := step
		if passed >= 50000 {
			n = 5 * step
		}
		t0 := time.Now()
		switch mode {
		case "pump":
			per := n / len(others)
			rest := n % len(others)
			for round := 0; round <= per; round++ {
				k := len(others)
				if round == per {
					k = rest
				}
				if k == 0 {
					continue
				}
				require.NoError(t, btParallel(others[:k], 6, func(sid string) error {
					_, err := d.turn(ctx, sid, d.replies(sid, 1), true)
					return err
				}))
			}
		case "follower":
			fol := n / 10
			for done := 0; done < n-fol; {
				k := min(n-fol-done, len(others))
				require.NoError(t, btParallel(others[:k], 6, func(sid string) error {
					_, err := d.turn(ctx, sid, d.replies(sid, 1), false)
					return err
				}))
				plantest.MarkAllDelivered(t, pool, `r.session_id LIKE 'o%'`)
				done += k
			}
			for i := range fol {
				_, err := d.turn(ctx, follower, d.replies(follower, 1), false)
				require.NoError(t, err)
				if (i+1)%100 == 0 || i == fol-1 {
					require.NoError(t, deliverAll(ctx, d, follower))
				}
			}
		default:
			t.Fatalf("MEASURE_UP_MODE %q", mode)
		}
		traffic += time.Since(t0)
		passed += n
		reading(passed, fmt.Sprintf("%d", passed), true)
		if tripAgent >= 0 && flipRows >= 0 && passed >= 2*max(tripAgent, flipRows) && passed >= 10000 {
			break
		}
	}
	rate := float64(passed) / traffic.Seconds()
	t.Logf("MEASURE upl traffic: %d rows in %s of traffic (%.0f rows a second, load %s)", passed, traffic.Round(time.Second), rate, loadAverage())
	if av == "on" && wait > 0 {
		v0, a0, dead0 := stat()
		waited := 0
		for waited < wait {
			_, err := pool.Exec(ctx, `SELECT pg_sleep(1)`)
			require.NoError(t, err)
			waited++
			if v, _, _ := stat(); v != v0 {
				break
			}
		}
		v1, a1, dead1 := stat()
		t.Logf("MEASURE upl waited %d s of at most %d for autovacuum after the traffic: autovacuums %d -> %d, autoanalyzes %d -> %d, dead tuples %d -> %d", waited, wait, v0, v1, a0, a1, dead0, dead1)
		reading(passed, fmt.Sprintf("%d, after the wait of %d s", passed, waited), false)
	}
	t.Logf("MEASURE upl table %s/%s/av=%s (history %d):\n%s", seq, mode, av, history, b.String())
	t.Logf("MEASURE upl result %s/%s/av=%s: the rule tripped (agent) at %d rows (%.0f s), (position) at %d rows; a plan read the history at %d rows (%.0f s); traffic %.0f rows a second",
		seq, mode, av, tripAgent, tripSecs, tripPos, flipRows, flipSecs, rate)
}
