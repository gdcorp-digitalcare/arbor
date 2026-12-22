//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/plantest"
)

// The helpers of the upkeep's step-1 measures (docs/2026-11-15-plan-pump-page-upkeep.md,
// section 11 step 1): the plan's rule and its constants, a database aged
// the way a node's is (rows written undelivered by the store's own commit,
// then marked the way the pump or the sweeper marks them), the page step's
// read of a subject with a backlog of b rows, and a cell's verdict. Every
// test here is under the measure tag only: nothing runs per push, in the
// integration job or in scripts/plan-survey.sh.

// The plan's constants (section 2): a floor in pages, the cap on the live
// rows counted, the multiple of the pages the live rows need, and the
// entries a page the rule expects of each index.
const (
	upFloor        = 32
	upCap          = 10000
	upMultiple     = 4
	upAgentPerPage = 40
	upPosPerPage   = 150
)

// upRuleTrips is the plan's rule for one index: count is the capped count
// (at most upCap+1), pages the index's file in 8 KiB pages.
func upRuleTrips(pages, count, perPage int) bool {
	if count >= upCap {
		return false
	}
	need := (count + perPage - 1) / perPage
	return pages >= upFloor && pages > upMultiple*need
}

// upCappedCount is the plan's count of the live rows, capped.
func upCappedCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT count(*) FROM (SELECT 1 FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none' LIMIT 10001) x`).Scan(&n))
	return n
}

// upPages is an index's file in pages (what the maintenance read reads).
func upPages(t *testing.T, pool *pgxpool.Pool, idx string) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT pg_relation_size($1::regclass) / 8192`, idx).Scan(&n))
	return n
}

const (
	upAgentIdx = "outbox_unpumped_agent_pos_idx"
	upPosIdx   = "outbox_unpumped_pos_idx"
)

// upReindex rebuilds both partial indexes the way the upkeep would (one
// after the other, concurrently) and says how long it took.
func upReindex(t *testing.T, pool *pgxpool.Pool) time.Duration {
	t.Helper()
	t0 := time.Now()
	for _, idx := range []string{upAgentIdx, upPosIdx} {
		_, err := pool.Exec(context.Background(), `REINDEX INDEX CONCURRENTLY `+idx)
		require.NoError(t, err, idx)
	}
	return time.Since(t0)
}

// upIDs are n other sessions' ids: long ones are as a node's (a root's id
// is 36 characters, "<session>-root"), short ones the load seeds' ("o0001").
func upIDs(n int, long bool) []string {
	out := make([]string, 0, n)
	for i := range n {
		if long {
			out = append(out, fmt.Sprintf("o%030d", i))
		} else {
			out = append(out, fmt.Sprintf("o%04d", i))
		}
	}
	return out
}

// upSubject is the subject whose backlog is b rows.
func upSubject(b int, long bool) string {
	if long {
		return fmt.Sprintf("L%030d", b)
	}
	return fmt.Sprintf("L%d", b)
}

// upLines is a backlog of n lines in one commit.
func upLines(n int) []domain.Send {
	out := make([]domain.Send, 0, n)
	for i := 1; i <= n; i++ {
		out = append(out, lineSend(i))
	}
	return out
}

// upShape is a database to age: seq is "outage" (nothing delivered, then
// the sweeper's path), "slow follower" (the others marked in bulk each
// round, a subject's marks held back and given every 100 turns) or "pump"
// (every reply delivered before the next); others sessions of rounds
// replies, each subject of backlogs with history replies delivered.
type upShape struct {
	seq             string
	history, others int
	rounds          int
	long            bool
	backlogs        []int
}

// upSweep is the sweeper's path: every session's backlog, 500 at a time,
// each row marked, until none is left.
func upSweep(t *testing.T, d *btDB) int {
	t.Helper()
	ctx := context.Background()
	swept := 0
	for {
		rows, err := d.s.StreamBacklog(ctx, domain.StreamQuery{Limit: 500})
		require.NoError(t, err)
		if len(rows) == 0 {
			return swept
		}
		for _, e := range rows {
			require.NoError(t, d.s.MarkDelivered(ctx, e.Binding, e.Pos, d.at))
		}
		swept += len(rows)
	}
}

// upSeed makes the shape's database on pool: the store's own calls only.
// It returns the database and its subjects, one for each of backlogs, in
// order, and the other sessions.
func upSeed(t *testing.T, pool *pgxpool.Pool, sh upShape) (d *btDB, subjects, others []string) {
	t.Helper()
	ctx := context.Background()
	others = upIDs(sh.others, sh.long)
	for _, b := range sh.backlogs {
		subjects = append(subjects, upSubject(b, sh.long))
	}
	all := append(append([]string{}, subjects...), others...)
	isSubject := map[string]bool{}
	for _, s := range subjects {
		isSubject[s] = true
	}
	d = openBTDB(t, ctx, pool, plantest.Candidate{}, all, func(*btDB) {})
	share := max(sh.history/sh.rounds, 1)
	for range sh.rounds {
		require.NoError(t, btParallel(all, 6, func(sid string) error {
			if !isSubject[sid] {
				_, err := d.turn(ctx, sid, d.replies(sid, 1), sh.seq == "pump")
				return err
			}
			for i := range share {
				if _, err := d.turn(ctx, sid, d.replies(sid, 1), sh.seq == "pump"); err != nil {
					return err
				}
				if sh.seq == "slow follower" && ((i+1)%100 == 0 || i == share-1) {
					if err := deliverAll(ctx, d, sid); err != nil {
						return err
					}
				}
			}
			return nil
		}))
		if sh.seq != "outage" {
			plantest.MarkAllDelivered(t, pool, `r.session_id LIKE 'o%'`)
		}
	}
	if sh.seq == "outage" {
		upSweep(t, d)
	}
	return d, subjects, others
}

// upChurn passes rows replies of the other sessions through the outbox the
// way seq does: "outage": written undelivered, six at a time, then the
// sweeper's path; "slow follower": a round of at most len(others) replies,
// marked in bulk by mark_delivered, then the next; "pump": each reply
// read and marked before the session's next.
func upChurn(t *testing.T, d *btDB, seq string, others []string, rows int) {
	t.Helper()
	ctx := context.Background()
	for done := 0; done < rows; {
		n := min(rows-done, len(others))
		sids := others[:n]
		require.NoError(t, btParallel(sids, 6, func(sid string) error {
			_, err := d.turn(ctx, sid, d.replies(sid, 1), seq == "pump")
			return err
		}))
		done += n
		if seq == "slow follower" {
			plantest.MarkAllDelivered(t, d.pool, `r.session_id LIKE 'o%'`)
		}
	}
	if seq == "outage" {
		upSweep(t, d)
	}
}

// upPlan is one plan's page step as a cell shows it: which index the
// outbox was read by ("P" the backlog's partial index, "H" the delivered
// history's, outbox_pos_idx, "?" any other) and the rows read in all.
type upPlan struct {
	idx   string
	rows  int
	paths string
}

func (p upPlan) String() string {
	if p.idx == "?" {
		return fmt.Sprintf("? %d (%s)", p.rows, p.paths)
	}
	return fmt.Sprintf("%s %d", p.idx, p.rows)
}

func (p upPlan) red() bool { return p.idx == "H" }

var upIdxRe = regexp.MustCompile(`(?:using|Bitmap Index Scan on) (\S+)`)

// upPlansOf is the page step's three plans (first, kept, generic) of call,
// each classified: "P" the backlog's partial index by actor (the pump's
// plan), "Q" the partial index by position alone (every session's backlog
// read and the actor's rows filtered out of it), "H" the delivered
// history by outbox_pos_idx, "?" any other, and the rows the step read in
// all, read and dropped by its filter.
func upPlansOf(t *testing.T, pool *pgxpool.Pool, call string) [3]upPlan {
	t.Helper()
	first, kept, generic := planKinds(t, pool, call)
	var out [3]upPlan
	for i, plans := range []string{first, kept, generic} {
		page := pageStepOf(plans)
		o, _, paths, _ := bloatFacts(page)
		var read, removed int
		fmt.Sscanf(o, "%d (%d)", &read, &removed)
		names := ""
		for _, m := range upIdxRe.FindAllStringSubmatch(page, -1) {
			names += " " + m[1]
		}
		idx := "?"
		switch {
		case strings.Contains(names, " outbox_pos_idx"):
			idx = "H"
		case strings.Contains(names, " "+upAgentIdx):
			idx = "P"
		case strings.Contains(names, " "+upPosIdx):
			idx = "Q"
		}
		out[i] = upPlan{idx: idx, rows: read + removed, paths: paths}
	}
	return out
}

// upCell is one reading: a subject with a backlog of b rows just written,
// after ANALYZE, the page step's three plans.
type upCell struct {
	b                    int
	pagesAgent, pagesPos int
	live                 int
	history              int
	plans                [3]upPlan // first, kept, generic
	ruleAgent, rulePos   bool
}

func (c upCell) anyRed() bool { return c.plans[0].red() || c.plans[1].red() || c.plans[2].red() }

// redPlans is the plans that read the history, "first, kept, generic".
func (c upCell) verdict() string {
	var out []string
	for i, n := range []string{"first", "kept", "generic"} {
		if c.plans[i].red() {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return "green"
	}
	return "RED: " + strings.Join(out, ", ")
}

// outcome is the rule against the plans: a miss (a plan is red and the
// agent index's rule says healthy), a needless rebuild (the rule trips and
// every plan is green), else ok.
func (c upCell) outcome() string {
	switch {
	case c.anyRed() && !c.ruleAgent:
		return "MISS"
	case !c.anyRed() && c.ruleAgent:
		return "needless"
	}
	return "ok"
}

func (c upCell) row(label string) string {
	return fmt.Sprintf("| %s | %d | %d / %d | %d | %d | %s | %s | %s | %s | %v / %v | %s |", label, c.b, c.pagesAgent, c.pagesPos, c.live, c.history,
		c.plans[0], c.plans[1], c.plans[2], c.verdict(), c.ruleAgent, c.rulePos, c.outcome())
}

const upCellHead = "| State | Backlog | Pages agent / position | Live | Subject's delivered | First | Kept | Generic | Verdict | Rule trips agent / position | Rule against the plans |\n|---|---|---|---|---|---|---|---|---|---|---|\n"

// upAnalyze is whether a reading runs ANALYZE first (the default: the
// plans are read on fresh statistics). A test that lets the server's own
// autovacuum run turns it off: a manual ANALYZE takes the lock autovacuum
// holds and cancels its worker (measured: with an ANALYZE a second,
// autovacuum did not run for 4 minutes of traffic and dead tuples reached
// 350,000), so a reading there reads the statistics autoanalyze keeps.
var upAnalyze = true

// upRead writes a backlog of b lines for subject, ANALYZEs, reads the page
// step's plans, and removes the lines (a DELETE of the rows, so the
// subject's history stays what it was; the indexes keep their entries as
// a delivered row's would stay).
func upRead(t *testing.T, d *btDB, subject string, b int) upCell {
	t.Helper()
	return upReadSends(t, d, subject, upLines(b), false)
}

// upReadSends is upRead for any sends; with deliver the rows are marked
// delivered the pump's way (the subject's history grows) instead of removed.
func upReadSends(t *testing.T, d *btDB, subject string, sends []domain.Send, deliver bool) upCell {
	t.Helper()
	ctx := context.Background()
	b := len(sends)
	_, err := d.turn(ctx, subject, sends, false)
	require.NoError(t, err)
	if upAnalyze {
		_, err = d.pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
	}
	c := upCell{b: b}
	c.pagesAgent, c.pagesPos = upPages(t, d.pool, upAgentIdx), upPages(t, d.pool, upPosIdx)
	c.live = upCappedCount(t, d.pool)
	require.NoError(t, d.pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event WHERE agent_id = $1 AND pumped_at IS NOT NULL`, btRoot(subject)).Scan(&c.history))
	c.plans = upPlansOf(t, d.pool, fmt.Sprintf(`SELECT * FROM stream_backlog('%s', '', 0, false, NULL, 500)`, subject))
	c.ruleAgent = upRuleTrips(c.pagesAgent, c.live, upAgentPerPage)
	c.rulePos = upRuleTrips(c.pagesPos, c.live, upPosPerPage)
	if deliver {
		require.NoError(t, deliverAll(ctx, d, subject))
		return c
	}
	tag, err := d.pool.Exec(ctx, `DELETE FROM outbox_event WHERE agent_id = $1 AND pumped_at IS NULL`, btRoot(subject))
	require.NoError(t, err)
	require.Equal(t, int64(b), tag.RowsAffected(), "the backlog's rows removed")
	return c
}

// upSorted is the ints in order.
func upSorted(xs []int) []int {
	out := append([]int{}, xs...)
	sort.Ints(out)
	return out
}

// upQuantile is the q-quantile (0..1) of ds, nearest rank.
func upQuantile(ds []time.Duration, q float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := append([]time.Duration{}, ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	i := int(q*float64(len(s))+0.999999) - 1
	return s[min(max(i, 0), len(s)-1)]
}

// envString is an environment setting, "" when unset.
func envString(name string) string { return os.Getenv(name) }

// atoi is s as an int, 0 when it is none.
func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// upAddLive writes n replies of the sessions sids, one a commit, left
// undelivered, round-robin, six sessions at a time.
func upAddLive(t *testing.T, d *btDB, sids []string, n int) {
	t.Helper()
	ctx := context.Background()
	counts := map[string]int{}
	for i := range n {
		counts[sids[i%len(sids)]]++
	}
	require.NoError(t, btParallel(sids, 6, func(sid string) error {
		for range counts[sid] {
			if _, err := d.turn(ctx, sid, d.replies(sid, 1), false); err != nil {
				return err
			}
		}
		return nil
	}))
}

const upCappedSQL = `SELECT count(*) FROM (SELECT 1 FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none' LIMIT 10001) x`

var (
	upExecRe    = regexp.MustCompile(`Execution Time: ([0-9.]+) ms`)
	upBufTopRe  = regexp.MustCompile(`Buffers: shared (?:hit=([0-9]+))?(?: read=([0-9]+))?`)
	upHeapFetch = regexp.MustCompile(`Heap Fetches: ([0-9]+)`)
	upScanRe    = regexp.MustCompile(`(Seq Scan|Index Scan|Index Only Scan|Bitmap Heap Scan|Bitmap Index Scan)(?: using (\S+))?(?: on (\S+))?`)
)

// upCapped is the capped count's cost: the statement run through EXPLAIN
// (ANALYZE, BUFFERS) n times on one connection, the first execution's time
// and the median of the rest, the buffers of the first and of the last
// (shared hit + read of the top node), the heap fetches and the scan.
type upCapped struct {
	first, median time.Duration
	buffersFirst  int
	buffersLast   int
	heapFirst     int
	heapLast      int
	scan          string
	count         int
}

func upCappedCost(t *testing.T, pool *pgxpool.Pool, n int) upCapped {
	t.Helper()
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	require.NoError(t, err)
	defer conn.Release()
	var out upCapped
	var ds []time.Duration
	for i := range n {
		rows, err := conn.Query(ctx, `EXPLAIN (ANALYZE, BUFFERS) `+upCappedSQL)
		require.NoError(t, err)
		var lines []string
		for rows.Next() {
			var l string
			require.NoError(t, rows.Scan(&l))
			lines = append(lines, l)
		}
		require.NoError(t, rows.Err())
		plan := strings.Join(lines, "\n")
		var ms float64
		if m := upExecRe.FindStringSubmatch(plan); m != nil {
			fmt.Sscan(m[1], &ms)
		}
		d := time.Duration(ms * float64(time.Millisecond))
		buf, heap := 0, 0
		if m := upBufTopRe.FindStringSubmatch(plan); m != nil {
			h, r := 0, 0
			fmt.Sscan(m[1], &h)
			fmt.Sscan(m[2], &r)
			buf = h + r
		}
		if m := upHeapFetch.FindStringSubmatch(plan); m != nil {
			fmt.Sscan(m[1], &heap)
		}
		if i == 0 {
			out.first, out.buffersFirst, out.heapFirst = d, buf, heap
			var sc []string
			for _, l := range lines {
				if m := upScanRe.FindStringSubmatch(l); m != nil && m[1] != "" {
					name := m[1]
					if m[2] != "" {
						name += " " + m[2]
					}
					sc = append(sc, name)
				}
			}
			out.scan = strings.Join(sc, ", ")
		} else {
			ds = append(ds, d)
		}
		out.buffersLast, out.heapLast = buf, heap
	}
	out.median = median(ds)
	require.NoError(t, pool.QueryRow(ctx, upCappedSQL).Scan(&out.count))
	return out
}
