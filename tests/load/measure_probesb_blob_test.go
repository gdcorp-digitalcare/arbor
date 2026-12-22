//go:build measure

package load_test

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// K-25 (docs/tasks.md; docs/read-write.md §4.6, *A plan made young and
// kept*) re-measured on the store as built: the sweeper's read
// (StreamBacklog{OlderThan, Limit: 500}, runtime/pump.go) in the shape the
// row names, "few blobs kept" (TestMeasurePostgresSweeperLoop's): 120
// sessions whose exposed root replied in each of 8 turns with one body
// (one ledger_blob row), each reply delivered, "mine" with 8 delivered and
// 5 undelivered; the statistics none, or the test's own ANALYZE (which
// sees the few blobs); 12 sweeps on a held connection (its kept plan); then
// the outage (100 sessions, 50,000 delivered rows, MEASURE_UNDELIVERED rows
// not yet delivered, every reply its own ledger_blob row) and the read
// again on that connection, on a fresh connection (a first call) and on a
// fresh connection forced generic. For every statement of the read the
// reads of ledger_blob: the access path, rows read (returned plus removed
// by a filter, times the loops) and the loops. The control, "distinct from
// the start", is the same with every reply its own blob from the first
// row. The call's time is blobRead's (the median of runs, one call when it
// takes more than 5 s).
//
//	go test -tags measure -run '^TestMeasureProbesBBlobs$' -count=1 -v -timeout 120m ./tests/load/ > out.txt
func TestMeasureProbesBBlobs(t *testing.T) {
	sizes := measureInts(t, "MEASURE_UNDELIVERED", []int{5000, 50000})
	quiets := measureInts(t, "MEASURE_QUIET", []int{120, 20})
	// the quiet sessions' turns (8: TestMeasurePostgresSweeperLoop's; the
	// plan test's, 4), and the outage's sessions and delivered rows
	// (100 and 50,000 there; 30 and 1,000 in the plan test)
	probeBTurns = measureEnv(t, "MEASURE_TURNS", 8)
	probeBOutageSessions = measureEnv(t, "MEASURE_OUTAGE_SESSIONS", 100)
	probeBDelivered = measureEnv(t, "MEASURE_DELIVERED", 50000)
	// MEASURE_VIA_STORE=1: the outage's delivered rows are marked by the
	// store's own calls (the plan test's seed), not by one UPDATE
	probeBViaStore = measureEnv(t, "MEASURE_VIA_STORE", 0) == 1
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Quiet sessions | Undelivered | Bodies | Statistics when kept | Connection | Call's time | ledger_blob in the read (access path: rows read / loops), per statement |\n|---|---|---|---|---|---|---|\n")
	for _, quiet := range quiets {
		for _, size := range sizes {
			for _, shape := range []string{"few blobs kept", "distinct from the start"} {
				for _, analyzed := range []bool{false, true} {
					t.Run(fmt.Sprintf("quiet=%d/undelivered=%d/%s/analyzed=%v", quiet, size, strings.ReplaceAll(shape, " ", "_"), analyzed), func(t *testing.T) {
						for _, r := range blobCell(t, url, quiet, size, shape == "few blobs kept", analyzed) {
							stats := map[bool]string{false: "none", true: "analyzed"}[analyzed]
							fmt.Fprintf(&b, "| %d | %d | %s | %s | %s | %s | %s |\n", quiet, size, shape, stats, r[0], r[1], r[2])
						}
					})
				}
			}
		}
	}
	t.Logf("MEASURE probes-b K-25 (load average %s):\n%s", loadAvg(), b.String())
}

var probeBTurns, probeBOutageSessions, probeBDelivered int
var probeBViaStore bool

func blobCell(t *testing.T, url string, quiet, size int, few, analyzed bool) [][3]string {
	t.Helper()
	ctx := context.Background()
	pool := integtest.NewPool(t, url)
	autovacuumOffEverywhere(t, pool)
	seed, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	w := &loopWriter{t: t, s: seed, distinct: !few}
	for i := range quiet {
		w.chatty(fmt.Sprintf("other-%d", i), probeBTurns, 0)
	}
	w.chatty("mine", probeBTurns, 5)
	if analyzed {
		_, err := pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
	}
	q := domain.StreamQuery{OlderThan: coordtest.T0().Add(time.Hour), Limit: 500}
	kept := newHeldStore(t, pool)
	sweep := func(h *heldStore) []domain.StreamEntry {
		gctx, cancel := context.WithTimeout(ctx, sweepLoopHangGuard)
		defer cancel()
		got, err := h.s.StreamBacklog(gctx, q)
		require.NoError(t, err)
		return got
	}
	for range 12 {
		sweep(kept)
	}
	w.distinct = true
	if probeBViaStore {
		w.outageViaStore(probeBOutageSessions, probeBDelivered, size)
	} else {
		w.outage(probeBOutageSessions, probeBDelivered, size, pool)
	}
	t.Logf("MEASURE probes-b K-25 quiet=%d undelivered=%d few=%v analyzed=%v: ledger_blob rows %d (load average %s)", quiet, size, few, analyzed, blobCount(t, pool), loadAvg())
	fresh := newHeldStore(t, pool)
	generic := newHeldStore(t, pool)
	_, err = generic.pool.Exec(ctx, `SET plan_cache_mode = force_generic_plan`)
	require.NoError(t, err)
	var out [][3]string
	for _, c := range []struct {
		name string
		h    *heldStore
	}{{"kept (the held connection)", kept}, {"fresh, first call", fresh}, {"fresh, forced generic", generic}} {
		require.Len(t, sweep(c.h), 500)
		plans := c.h.explain(t, func() { sweep(c.h) })
		d := blobRead(t, func() error { sweep(c.h); return nil })
		facts := blobFacts(plans)
		t.Logf("MEASURE probes-b K-25 quiet=%d undelivered=%d few=%v analyzed=%v %s: %s; %s", quiet, size, few, analyzed, c.name, d, facts)
		out = append(out, [3]string{c.name, d.String(), facts})
	}
	return out
}

var (
	probeBBlobNodeRe = regexp.MustCompile(`(Seq Scan|Index Only Scan|Index Scan|Bitmap Heap Scan|Bitmap Index Scan)( using (\S+))? on ledger_blob`)
	queryLineRe      = regexp.MustCompile(`Query Text: ([^\n]{0,70})`)
)

// blobFacts is, per statement of the read that reads ledger_blob, each
// node: its access path, rows read and loops.
func blobFacts(plans []string) string {
	var parts []string
	for _, p := range plans {
		if !strings.Contains(p, "ledger_blob") {
			continue
		}
		lines := strings.Split(p, "\n")
		stmt := "?"
		if m := queryLineRe.FindStringSubmatch(p); m != nil {
			stmt = strings.TrimSpace(m[1])
		}
		var nodes []string
		for i, l := range lines {
			m := probeBBlobNodeRe.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			a := actualRe.FindStringSubmatch(l)
			if a == nil {
				nodes = append(nodes, m[1]+m[2]+" (never executed)")
				continue
			}
			rows, _ := strconv.Atoi(a[1])
			loops, _ := strconv.Atoi(a[2])
			gone := 0
			for _, n := range lines[i+1 : min(i+10, len(lines))] {
				if strings.Contains(n, "->") {
					break
				}
				for _, re := range []*regexp.Regexp{filterGoneRe, recheckRe} {
					if r := re.FindStringSubmatch(n); r != nil {
						v, _ := strconv.Atoi(r[1])
						gone += v
					}
				}
			}
			nodes = append(nodes, fmt.Sprintf("%s%s: %d read / %d loops", m[1], m[2], (rows+gone)*loops, loops))
		}
		if len(nodes) > 0 {
			parts = append(parts, fmt.Sprintf("[%s] %s", stmt, strings.Join(nodes, ", ")))
		}
	}
	if len(parts) == 0 {
		return "no statement read ledger_blob"
	}
	return strings.Join(parts, " ; ")
}

// outageViaStore is loopWriter.outage with the delivered rows marked by
// the pump's calls (StreamBacklog and MarkDelivered of the session after
// each commit), as the plan test's seed does.
func (w *loopWriter) outageViaStore(sessions, delivered, undelivered int) {
	ctx := context.Background()
	var ids, roots []string
	for i := range sessions {
		id := fmt.Sprintf("o-%d", i)
		ids = append(ids, id)
		roots = append(roots, w.session(id))
	}
	write := func(rows int, deliver bool) {
		for c := 0; c*50 < rows; c++ {
			var sends []domain.Send
			for range min(50, rows-c*50) {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
			}
			w.commit(roots[c%len(roots)], sends...)
			if deliver {
				backlog, err := w.s.StreamBacklog(ctx, domain.StreamQuery{Session: ids[c%len(ids)]})
				require.NoError(w.t, err)
				for _, e := range backlog {
					require.NoError(w.t, w.s.MarkDelivered(ctx, e.Binding, e.Pos, coordtest.T0()))
				}
			}
		}
	}
	write(delivered, true)
	write(undelivered, false)
}
