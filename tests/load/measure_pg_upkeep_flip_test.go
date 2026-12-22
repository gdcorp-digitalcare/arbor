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

// TestMeasurePostgresUpkeepFlip is the upkeep plan's step 1, items 1 and 2
// (docs/2026-11-15-plan-pump-page-upkeep.md section 11): the flip of the
// pump's page step over the agent index's pages AND the subject's backlog,
// and the plan's rule against it.
//
// A database is aged as a node ages one (upSeed: 1,000 other sessions of 20
// replies and four subjects, each of MEASURE_UP_HISTORY delivered replies,
// written by the store's own commits and marked the way the shape marks
// them: "outage" or "slow follower"), then its two partial indexes are
// rebuilt (REINDEX INDEX CONCURRENTLY), then grown by churn of the other
// sessions, in the shape's way, to each of the stages' pages; at each
// stage each subject (backlogs of 1, 5, 50 and 500 lines, one commit) in
// turn gets its backlog, ANALYZE runs, the page step's three plans are
// read (first call, the plan a connection keeps, the generic plan) and the
// backlog's rows are removed. The seed's own state, before the rebuild, is
// the first stage. MEASURE_UP_LONG=1 (the default) gives the sessions the
// ids a node's have (a 36-character root); MEASURE_UP_LONG=0 the load
// seeds' short ones, which are the sizes of docs/read-write.md §4.6.
//
//	MEASURE_UP_SEQ=outage MEASURE_UP_HISTORY=1200 go test -tags measure -p 1 -run '^TestMeasurePostgresUpkeepFlip$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasurePostgresUpkeepFlip(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	seq := "outage"
	if v := strings.TrimSpace(envString("MEASURE_UP_SEQ")); v != "" {
		seq = v
	}
	history := measureEnv(t, "MEASURE_UP_HISTORY", 1200)
	long := measureEnv(t, "MEASURE_UP_LONG", 1) == 1
	stages := measureInts(t, "MEASURE_UP_STAGES", []int{0, 4, 8, 16, 32, 64, 128, 192, 256})
	backlogs := measureInts(t, "MEASURE_UP_BACKLOGS", []int{1, 5, 50, 500})
	ctx := context.Background()
	pool := plantest.NewPlanPool(t, url)
	began := time.Now()
	d, subjects, others := upSeed(t, pool, upShape{seq: seq, history: history, others: 1000, rounds: 20, long: long, backlogs: backlogs})
	var rows int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event`).Scan(&rows))
	t.Logf("MEASURE upf %s/%d long=%v: seeded in %s (load %s): %d outbox rows; agent index %d pages, position index %d",
		seq, history, long, time.Since(began).Round(time.Second), loadAverage(), rows, upPages(t, pool, upAgentIdx), upPages(t, pool, upPosIdx))
	var b strings.Builder
	b.WriteString(upCellHead)
	var cells []upCell
	stage := func(label string) {
		for i, bl := range backlogs {
			c := upRead(t, d, subjects[i], bl)
			cells = append(cells, c)
			b.WriteString(c.row(label) + "\n")
			t.Logf("MEASURE upf %s/%d %s: %s", seq, history, label, c.row(label))
		}
	}
	// the seed's own state: the bloat the sequence leaves
	stage("the seed, bloated")
	if len(stages) > 0 && stages[0] < 0 {
		stages = nil // the seed's own state alone (MEASURE_UP_STAGES=-1)
	}
	if len(stages) > 0 {
		d0 := upReindex(t, pool)
		t.Logf("MEASURE upf rebuilt both indexes in %s: agent %d pages, position %d (live %d)", d0.Round(time.Millisecond), upPages(t, pool, upAgentIdx), upPages(t, pool, upPosIdx), upCappedCount(t, pool))
	}
	for _, target := range stages {
		for upPages(t, pool, upAgentIdx) < target {
			need := (target - upPages(t, pool, upAgentIdx)) * 50
			upChurn(t, d, seq, others, max(need, 30))
		}
		stage(fmt.Sprintf("rebuilt, grown to %d", target))
	}
	// the flip: the smallest pages at which any plan read the history, per backlog
	flip := map[int]string{}
	for _, c := range cells {
		if c.anyRed() {
			if _, ok := flip[c.b]; !ok || c.pagesAgent < atoi(strings.Fields(flip[c.b])[0]) {
				flip[c.b] = fmt.Sprintf("%d (%s)", c.pagesAgent, c.verdict())
			}
		}
	}
	var fl []string
	for _, bl := range backlogs {
		v, ok := flip[bl]
		if !ok {
			v = "none seen"
		}
		fl = append(fl, fmt.Sprintf("backlog %d: %s", bl, v))
	}
	t.Logf("MEASURE upf table %s/%d long=%v (total %s, load %s):\n%s", seq, history, long, time.Since(began).Round(time.Second), loadAverage(), b.String())
	t.Logf("MEASURE upf flip %s/%d long=%v (smallest agent-index pages at which any plan read the history): %s", seq, history, long, strings.Join(fl, "; "))
}
