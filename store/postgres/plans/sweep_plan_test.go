//go:build integration

package plans_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// backlogSeed is 120 sessions whose exposed root replied in each of 8
// turns, each reply delivered, then one, "mine", with 8 delivered replies
// and 5 rows not yet delivered; autovacuum is off on every table since
// before the seed (newPlanPool) so the database has the size and the
// statistics the test gives it and no other. With a vacuum, the seed runs
// the test's own VACUUM of its tables after its session vacuum.After
// (vacuumAt), as autovacuum did on CI.
func backlogSeed(t *testing.T, vacuum seedVacuum) (*pgxpool.Pool, *postgres.CoordinationStore, int) {
	t.Helper()
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	for i := range 120 {
		chattySession(t, s, fmt.Sprintf("other-%d", i), 8, 0)
		if i+1 == vacuum.After {
			vacuumAt(t, pool, fmt.Sprintf("session %d of 121", vacuum.After), vacuum.Tables...)
		}
	}
	rows := chattySession(t, s, "mine", 8, 5)
	return pool, s, rows
}

// The sweeper's read of every session's backlog (stream_backlog with no
// session, the backlog, an age bound and a limit: runtime/pump.go, Sweep)
// reads only the rows a stream has yet to be given, on its first call, in
// the plan a connection keeps and in the generic plan, on a database with
// no statistics and after an ANALYZE, with 120 other sessions' replies
// delivered: its page's rows off outbox_unpumped_pos_idx in position
// order, no other read of the outbox in its page step but a probe by one
// position, no Sort above a read of the outbox, no step scanning the
// outbox (assertPositionOrder; until 2026-11-13 this test asserted the
// page's read of the one statement the read was then, which on a first
// call after ANALYZE read outbox_unpumped_idx and sorted).
// (docs/read-write.md §4.6, 2026-11-13: every outbox row of the database
// read to find nothing). Its statement is its own, beside the one every
// other read runs; what it returns is what the reads of each session
// return, merged by position.
func TestTheSweepersReadSeeksOnlyTheUndeliveredRows(t *testing.T) {
	ctx := plantest.ReadGuard(t)
	pool, s, rows := backlogSeed(t, seedVacuum{})
	older := coordtest.T0().Add(time.Hour)
	call := `SELECT * FROM stream_backlog('', '', 0, false, $1, 500)`
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		got, err := s.StreamBacklog(ctx, domain.StreamQuery{OlderThan: older, Limit: 500})
		require.NoError(t, err)
		require.Len(t, got, rows)
		var merged []domain.StreamEntry
		for i := range 120 {
			part, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: fmt.Sprintf("other-%d", i), OlderThan: older})
			require.NoError(t, err)
			merged = append(merged, part...)
		}
		mine, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "mine", OlderThan: older})
		require.NoError(t, err)
		merged = append(merged, mine...)
		assert.Equal(t, merged, got, "the sweeper's statement returns what each session's read returns, prev and all")

		plans := plantest.ProcedurePlans(t, pool, call, older)
		bound := sweepReadBound(t, pool, 0, 500, got)
		assertPositionOrder(t, way+", the first call", plans.First, bound)
		assertPositionOrder(t, way+", the kept plan", plans.Kept, bound)
		assertPositionOrder(t, way+", the generic plan", plans.Generic, bound)
	})
}

// The sweeper's read keeps position order whatever size its tables have
// when a connection plans it (docs/read-write.md §4.6, 2026-11-13: a VACUUM
// of agent partway through its growth left it 6 pages where it would be 8,
// and the plan a connection kept read and sorted every row not yet
// delivered, 1.28 s a call at 50,000 rows against 49 ms). backlogSeed's
// database, with the test's own VACUUM after session 91 of 121 of each
// table the read reads, one at a time and all together, and with none;
// with no statistics and after ANALYZE; on a connection's first call, in
// the plan it keeps and in the generic plan; for a page of 500 (the
// sweeper's, more than the backlog holds) and of 2 (less): what must hold
// of any acceptable plan (assertPositionOrder): the page's rows come off
// outbox_unpumped_pos_idx in position order by an index scan; no other
// read of the outbox in the page step but a probe of outbox_event_pkey by
// one position; no Sort above a read of the outbox; no Seq Scan of the
// outbox anywhere; and the index rows the page step reads are no more
// than those up to the page's last row when the page is full (the page's
// own and the rows the read's filters dropped before it), and no more
// than the index holds after the cursor when it is not. The function runs
// its statements' generic plans from the first call (plan_cache_mode
// force_generic_plan, which holds for the chunk's statement and every
// function it calls too), so the first call, the kept plan and the generic
// plan are one plan: kept as three columns, and asserted equal, plan by
// plan (2026-11-13: equal in every cell). The same grid is run on a copy
// of the function without the setting (withoutGenericPlans), which keeps
// position order too; there the three columns differ (its first calls
// are plans made for their arguments, and the plan cache never settles on
// the generic plan of the last statement, whose arguments are the page's
// arrays), and its generic plans are the function's.
func TestTheSweepersReadKeepsPositionOrderWhateverTheTablesSize(t *testing.T) {
	variants := probeVariants()
	for _, v := range variants {
		t.Run(v.Name, func(t *testing.T) {
			ctx := plantest.ReadGuard(t)
			pool, s, rows := backlogSeed(t, v.Vacuum)
			withoutGenericPlans(t, pool)
			older := coordtest.T0().Add(time.Hour)
			plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
				for _, limit := range []int{500, 2} {
					got, err := s.StreamBacklog(ctx, domain.StreamQuery{OlderThan: older, Limit: limit})
					require.NoError(t, err)
					require.Len(t, got, min(rows, limit))
					bound := sweepReadBound(t, pool, 0, limit, got)
					plans := plantest.ProcedurePlans(t, pool, `SELECT * FROM stream_backlog('', '', 0, false, $1, $2)`, older, limit)
					for _, p := range []struct {
						which string
						plans []string
					}{{"the first call", plans.First}, {"the kept plan", plans.Kept}, {"the generic plan", plans.Generic}} {
						name := fmt.Sprintf("%s, %s, a page of %d, %s", v.Name, way, limit, p.which)
						assertPositionOrder(t, name, p.plans, bound)
						if v.Vacuum.After == 0 {
							for _, tb := range planTablesRead(p.plans) {
								assert.Contains(t, sweepProbeTables, tb, "%s: a table the read reads is probed with a VACUUM mid-seed", name)
							}
						}
					}
					// the function runs its statements' generic plans from
					// the first call (plan_cache_mode), the chunk's
					// included: the three columns are one plan
					first, kept, generic := sweepPlanShapes(plans.First), sweepPlanShapes(plans.Kept), sweepPlanShapes(plans.Generic)
					name := fmt.Sprintf("%s, %s, a page of %d", v.Name, way, limit)
					assert.Equal(t, first, kept, "%s: the first call's plans are the kept ones", name)
					assert.Equal(t, first, generic, "%s: the first call's plans are the generic ones", name)
					// without the setting (the function recreated in
					// nogeneric, the test's own): what the setting changes
					without := plantest.ProcedurePlans(t, pool, `SELECT * FROM nogeneric.stream_backlog('', '', 0, false, $1, $2)`, older, limit)
					for _, p := range []struct {
						which string
						plans []string
					}{{"the first call", without.First}, {"the kept plan", without.Kept}, {"the generic plan", without.Generic}} {
						assertPositionOrder(t, name+", without plan_cache_mode, "+p.which, p.plans, bound)
					}
					wf, wk, wg := sweepPlanShapes(without.First), sweepPlanShapes(without.Kept), sweepPlanShapes(without.Generic)
					t.Logf("SHAPES %s: without the setting, first = kept %v, first = generic %v, kept = generic %v; with it, first = without's generic %v",
						name, equalShapes(wf, wk), equalShapes(wf, wg), equalShapes(wk, wg), equalShapes(first, wg))
					if !equalShapes(wf, wg) {
						t.Logf("SHAPEDIFF %s:\n%s", name, shapeDiff(wf, wg))
					}
				}
			})
		})
	}
}

// withoutGenericPlans makes, in a schema of the test's own (nogeneric), a
// copy of stream_backlog calling a copy of _stream_backlog_undelivered
// without its plan_cache_mode setting, the rest the store's as built.
func withoutGenericPlans(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	def := func(fn string) string {
		var d string
		require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_functiondef($1::regproc)`, fn).Scan(&d))
		return d
	}
	dispatcher, sweeper := def("stream_backlog"), def("_stream_backlog_undelivered")
	require.Contains(t, sweeper, "SET plan_cache_mode TO 'force_generic_plan'")
	sweeper = strings.Replace(sweeper, " SET plan_cache_mode TO 'force_generic_plan'\n", "\n", 1)
	require.NotContains(t, sweeper, "plan_cache_mode")
	sweeper = strings.Replace(sweeper, "FUNCTION public._stream_backlog_undelivered(", "FUNCTION nogeneric._stream_backlog_undelivered(", 1)
	dispatcher = strings.Replace(dispatcher, "FUNCTION public.stream_backlog(", "FUNCTION nogeneric.stream_backlog(", 1)
	require.Contains(t, dispatcher, "FROM _stream_backlog_undelivered(")
	dispatcher = strings.Replace(dispatcher, "FROM _stream_backlog_undelivered(", "FROM nogeneric._stream_backlog_undelivered(", 1)
	for _, stmt := range []string{`CREATE SCHEMA nogeneric`, sweeper, dispatcher} {
		_, err := pool.Exec(ctx, stmt)
		require.NoError(t, err)
	}
}

var (
	actualFigures = regexp.MustCompile(` \((actual [^)]*|never executed)\)`)
	planNoise     = regexp.MustCompile(`^\s*(duration:|Buffers:|Query Parameters:|Planning:|Sort Method:|Buckets:)`)
)

// sweepPlanShapes is the plans of the sweeper's function's own statements
// (and of the functions they call) in a call's plans, in order, each
// without what one execution measures (actual figures, buffers, the
// parameters, the sort's memory): the plan as made, not as run. The call
// itself and the dispatcher's statement are left out.
func sweepPlanShapes(plans []string) []string {
	var out []string
	for _, p := range plans {
		if strings.Contains(p, "stream_backlog('', ''") || strings.Contains(p, "_stream_backlog_undelivered(p_session") {
			continue
		}
		var lines []string
		for _, l := range strings.Split(p, "\n") {
			if planNoise.MatchString(l) {
				continue
			}
			lines = append(lines, actualFigures.ReplaceAllString(l, ""))
		}
		out = append(out, strings.Join(lines, "\n"))
	}
	return out
}

func equalShapes(a, b []string) bool { return strings.Join(a, "\x00") == strings.Join(b, "\x00") }

// shapeDiff is the first statement whose plan differs between a and b.
func shapeDiff(a, b []string) string {
	for i := range max(len(a), len(b)) {
		var x, y string
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return fmt.Sprintf("statement %d of %d / %d:\n--- first\n%s\n--- generic\n%s", i, len(a), len(b), x, y)
		}
	}
	return ""
}

// sweepReadBound is the most index rows of outbox_unpumped_pos_idx the
// sweeper's page step may read for a page got of at most limit after the
// cursor after: when the page is full, the index's rows after the cursor
// up to the page's last row (the page's own and those its filters
// dropped); when it is not, every index row after the cursor.
func sweepReadBound(t *testing.T, pool *pgxpool.Pool, after int64, limit int, got []domain.StreamEntry) int {
	t.Helper()
	upTo := int64(math.MaxInt64)
	if limit > 0 && len(got) == limit {
		upTo = got[len(got)-1].Pos
	}
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM outbox_event
		WHERE pumped_at IS NULL AND for_whom <> '@none' AND pos > $1 AND pos <= $2`, after, upTo).Scan(&n))
	return n
}

var (
	scanOnTable = regexp.MustCompile(`(?:Seq Scan|Index Scan|Index Scan Backward|Index Only Scan|Index Only Scan Backward|Bitmap Heap Scan|Tid Scan|Tid Range Scan)(?: using \S+)? on (\S+)`)
	sortNode    = regexp.MustCompile(`^(\s*)(?:->\s+)?(?:Incremental )?Sort\s+\(`)
)

// planTablesRead is every table plans read.
func planTablesRead(plans []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range plans {
		for _, m := range scanOnTable.FindAllStringSubmatch(p, -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				out = append(out, m[1])
			}
		}
	}
	return out
}

// sweepPageStep is the page step of the sweeper's read in a call's plans:
// the main statement's page (its CTE page, before CTE bounds), and every
// other statement of the call that reads the outbox but the prev search
// (_stream_prev's backward read), and the loop's statement over each chunk
// (which reads no outbox row itself).
func sweepPageStep(plans []string) []string {
	var out []string
	for _, p := range plans {
		switch {
		case strings.Contains(p, "WITH page AS MATERIALIZED"):
			i := strings.Index(p, "CTE page")
			if i < 0 {
				continue
			}
			page := p[i:]
			if j := strings.Index(page, "CTE bounds"); j >= 0 {
				page = page[:j]
			}
			out = append(out, page)
		case strings.Contains(p, "ORDER BY o.pos DESC LIMIT 64"), strings.Contains(p, prevLookupMarker):
		case strings.Contains(p, " on outbox_event"), strings.Contains(p, "FROM _stream_backlog_undelivered_chunk("):
			out = append(out, p)
		}
	}
	return out
}

// assertPositionOrder asserts what any acceptable plan of the sweeper's
// read holds (the doc of
// TestTheSweepersReadKeepsPositionOrderWhateverTheTablesSize), bound the
// most index rows its page step may read (sweepReadBound).
func assertPositionOrder(t *testing.T, name string, plans []string, bound int) {
	t.Helper()
	page := sweepPageStep(plans)
	for i, p := range page {
		t.Logf("%s, page step %d:\n%s", name, i, p)
	}
	for _, p := range plans {
		assert.NotContains(t, p, "Seq Scan on outbox_event", "%s: no scan of the outbox", name)
	}
	read, byIndex := 0, 0
	for _, p := range page {
		for _, node := range plantest.OutboxNodes(p) {
			first, _, _ := strings.Cut(node, "\n")
			switch {
			case strings.Contains(first, "Index Scan using outbox_unpumped_pos_idx on outbox_event"):
				byIndex++
				if strings.Contains(first, "never executed") {
					continue
				}
				m := planRowsRe.FindStringSubmatch(first)
				if !assert.NotNil(t, m, "%s: the index scan's figures: %s", name, node) {
					continue
				}
				var rows, loops, removed int
				fmt.Sscan(m[1], &rows)
				fmt.Sscan(m[2], &loops)
				if r := removedByFilter.FindStringSubmatch(node); r != nil {
					fmt.Sscan(r[1], &removed)
				}
				read += (rows + removed) * loops
			case strings.Contains(first, "Index Scan using outbox_event_pkey on outbox_event"):
				assert.Regexp(t, `Index Cond: \(pos = [^)]*\)`, node, "%s: the outbox's key only probed by one position: %s", name, node)
			default:
				assert.Fail(t, "the page step reads the outbox only by outbox_unpumped_pos_idx", "%s: %s", name, node)
			}
		}
		lines := strings.Split(p, "\n")
		for i, l := range lines {
			m := sortNode.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			for _, n := range lines[i+1:] {
				if strings.TrimSpace(n) != "" && len(n)-len(strings.TrimLeft(n, " ")) <= len(m[1]) {
					break // the Sort's subtree is the lines indented under it
				}
				assert.NotContains(t, n, " on outbox_event", "%s: a Sort above a read of the outbox: %s", name, strings.TrimSpace(l))
			}
		}
	}
	assert.Positive(t, byIndex, "%s: the page's rows come off outbox_unpumped_pos_idx", name)
	assert.LessOrEqual(t, read, bound, "%s: the index rows the page step reads", name)
}

// TestTheSweepersStatementReturnsWhatTheGeneralOneDoes holds the
// sweeper's statement (_stream_backlog_undelivered, the general one with
// its test of a row not yet delivered written as a literal and its
// always-true test of a session left out) to the general one
// (_stream_backlog_general): for the same arguments, every session and
// the backlog, both return the same rows, row for row and every column,
// prev included. The database has several sessions and streams (a
// session with two exposed roots, an exposed child under one of them, a
// third root's session with many rows), rows delivered and not, rows for
// no one, rows of a root no stream carries, rows younger than the age
// bound; each read is made with and without a stream, an age bound and
// an after, and paged on with after under limits that cut a page inside
// a stream.
func TestTheSweepersStatementReturnsWhatTheGeneralOneDoes(t *testing.T) {
	pool, older := comparisonDB(t)
	read := func(fn, stream string, after int64, olderThan *time.Time, limit int) [][]any {
		return backlogRows(t, pool, fn, "", stream, after, olderThan, limit)
	}
	compare := func(name, stream string, after int64, olderThan *time.Time, limit int) [][]any {
		want := read("_stream_backlog_general", stream, after, olderThan, limit)
		got := read("_stream_backlog_undelivered", stream, after, olderThan, limit)
		require.Equal(t, want, got, "%s: the sweeper's statement returns what the general one does", name)
		return want
	}
	for _, stream := range []string{"", "cmp-a-one", "cmp-c-root"} {
		for _, age := range []*time.Time{nil, &older} {
			all := compare(fmt.Sprintf("stream %q, age %v, every row", stream, age != nil), stream, 0, age, 0)
			require.NotEmpty(t, all)
			if stream == "" && age == nil {
				streams := map[any]bool{}
				kinds := map[any]bool{}
				for _, r := range all {
					streams[r[2]], kinds[r[4]] = true, true
				}
				require.Len(t, streams, 3, "three streams carry rows")
				require.True(t, kinds["child"], "the exposed child's rows are carried")
				require.False(t, kinds["secret"], "no row for no one")
			}
			for _, limit := range []int{1, 2, 3, 5, 7} {
				var after int64
				var paged [][]any
				for page := 0; ; page++ {
					rows := compare(fmt.Sprintf("stream %q, age %v, limit %d, page %d after %d", stream, age != nil, limit, page, after), stream, after, age, limit)
					if len(rows) == 0 {
						break
					}
					paged = append(paged, rows...)
					after = rows[len(rows)-1][3].(int64)
				}
				require.Equal(t, all, paged, "stream %q, age %v: the pages of %d are the read whole", stream, age != nil, limit)
			}
		}
	}
	// what the reads cover: streams of several rows (so the small limits
	// above cut a page inside them), rows with a prev that is not the page's
	// own, and the age bound leaving rows out
	all := read("_stream_backlog_general", "", 0, nil, 0)
	perStream := map[any]int{}
	withPrev := 0
	for _, r := range all {
		perStream[r[2]]++
		if r[9].(int64) > 0 {
			withPrev++
		}
	}
	for st, n := range perStream {
		require.Greater(t, n, 2, "stream %v has several rows, so the small limits cut a page inside it", st)
	}
	require.Positive(t, withPrev, "rows whose prev is an earlier row of their stream")
	require.Less(t, len(read("_stream_backlog_general", "", 0, &older, 0)), len(all), "the age bound leaves the young rows out")
}

// sweepChunk is the most rows the sweeper's read asks of the index at a
// time (_stream_backlog_undelivered, the literal 500 there).
const sweepChunk = 500

// TestTheSweepersStatementReturnsWhatTheGeneralOneDoesAcrossChunks holds
// the sweeper's statement to the general one, as
// TestTheSweepersStatementReturnsWhatTheGeneralOneDoes does, where its loop
// reads the index more than a chunk at a time (chunkDB: about 2,000 rows
// not yet delivered, runs of rows no stream carries longer than a chunk,
// two streams, young rows, delivered rows and rows for no one among
// them): with and without each stream, a stream with no row, an age
// bound; limits below, at and above a chunk, and none; cursors at the
// start, inside a run of rows no stream carries, at the positions where a
// chunk ends and past the last row; and paged on with after. Its cases
// include a chunk's end inside a run of dropped rows, more dropped rows
// than one chunk, a page filled at a chunk's end, a page with no row, and
// no limit (asserted below).
func TestTheSweepersStatementReturnsWhatTheGeneralOneDoesAcrossChunks(t *testing.T) {
	pool, older := chunkDB(t)
	ctx := context.Background()
	read := func(fn, stream string, after int64, olderThan *time.Time, limit int) [][]any {
		return backlogRows(t, pool, fn, "", stream, after, olderThan, limit)
	}
	compare := func(name, stream string, after int64, olderThan *time.Time, limit int) [][]any {
		want := read("_stream_backlog_general", stream, after, olderThan, limit)
		got := read("_stream_backlog_undelivered", stream, after, olderThan, limit)
		require.Equal(t, want, got, "%s: the sweeper's statement returns what the general one does", name)
		return want
	}
	// the index's rows in position order, and where each chunk of a read
	// from 0 with no stream and no age would end
	var index []int64
	rows, err := pool.Query(ctx, `SELECT pos FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none' ORDER BY pos`)
	require.NoError(t, err)
	for rows.Next() {
		var p int64
		require.NoError(t, rows.Scan(&p))
		index = append(index, p)
	}
	require.NoError(t, rows.Err())
	rows.Close()
	require.Greater(t, len(index), 3*sweepChunk, "the index holds several chunks")
	afters := []int64{0, index[2], index[200], index[sweepChunk-1], index[sweepChunk], index[2*sweepChunk-1], index[len(index)-2], index[len(index)-1]}
	filledAtTheEnd, emptyPages, unlimitedChunks := 0, 0, 0
	for _, stream := range []string{"", "ck-a-root", "ck-b-root", "ck-nope"} {
		for _, age := range []*time.Time{nil, &older} {
			all := compare(fmt.Sprintf("stream %q, age %v, every row", stream, age != nil), stream, 0, age, 0)
			if stream == "" && age == nil {
				// no limit: the loop read the index several chunks deep
				require.NotEmpty(t, all)
				last, spanned := all[len(all)-1][3].(int64), 0
				for _, p := range index {
					if p <= last {
						spanned++
					}
				}
				require.Greater(t, spanned, 2*sweepChunk, "the read with no limit spans several chunks of the index")
				unlimitedChunks++
			}
			for _, after := range afters {
				for _, limit := range []int{0, 1, 2, 7, 250, sweepChunk - 1, sweepChunk, sweepChunk + 1, 3 * sweepChunk} {
					got := compare(fmt.Sprintf("stream %q, age %v, after %d, limit %d", stream, age != nil, after, limit), stream, after, age, limit)
					if len(got) == 0 {
						emptyPages++
					}
					if limit > 0 && len(got) == limit {
						// how many index rows the page spans: more than a
						// chunk is a page filled on a later chunk's end
						last := got[len(got)-1][3].(int64)
						spanned := 0
						for _, p := range index {
							if p > after && p <= last {
								spanned++
							}
						}
						if spanned > sweepChunk {
							filledAtTheEnd++
						}
					}
				}
			}
			for _, limit := range []int{250, sweepChunk, sweepChunk + 1} {
				var after int64
				var paged [][]any
				for page := 0; ; page++ {
					got := compare(fmt.Sprintf("stream %q, age %v, limit %d, page %d after %d", stream, age != nil, limit, page, after), stream, after, age, limit)
					if len(got) == 0 {
						break
					}
					paged = append(paged, got...)
					after = got[len(got)-1][3].(int64)
				}
				require.Equal(t, all, paged, "stream %q, age %v: the pages of %d are the read whole", stream, age != nil, limit)
			}
		}
	}
	require.Positive(t, filledAtTheEnd, "pages filled on a chunk after the first, past rows the matching dropped")
	require.Positive(t, emptyPages, "pages with no row")
	require.Positive(t, unlimitedChunks)
	// what the database covers: a run of rows no stream carries longer
	// than a chunk, crossing the end of the first chunk
	var run, longest int
	carried := map[int64]bool{}
	for _, r := range read("_stream_backlog_general", "", 0, nil, 0) {
		carried[r[3].(int64)] = true
	}
	crosses := false
	for i, p := range index {
		if carried[p] {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
		if i == sweepChunk-1 && i+1 < len(index) && !carried[index[i+1]] {
			crosses = true
		}
	}
	require.Greater(t, longest, sweepChunk, "a run of dropped rows longer than a chunk")
	require.True(t, crosses, "a chunk's end inside a run of dropped rows")
}

// chunkDB is a database whose rows not yet delivered span several of the
// sweeper's chunks: ck-a and ck-b, each an exposed root on its own stream,
// and ck-u, a root no stream carries; ck-a writes 3 replies, ck-u 700,
// then ck-a and ck-b 50 each in turn six times (every other of ck-a's
// then delivered, and each commit writing a row for no one beside), ck-u
// 520 more, ck-a 200 younger than the age bound it returns.
func chunkDB(t *testing.T) (*pgxpool.Pool, time.Time) {
	t.Helper()
	ctx := context.Background()
	pool := newPool(t)
	seedOn(t, pool)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	t0 := coordtest.T0()
	older := t0.Add(30 * time.Minute)
	young := t0.Add(time.Hour)
	for _, sid := range []string{"ck-a", "ck-b", "ck-u"} {
		root := domain.Agent{ID: sid + "-root", SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			MaxLifetimeAt: t0.Add(24 * time.Hour), CreatedAt: t0}
		if sid != "ck-u" {
			root.Modules = map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
		}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: t0,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{root},
			[]domain.Message{{ID: root.ID + "-boot", SessionID: sid, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: t0, CreatedAt: t0}}, nil))
	}
	n := 0
	write := func(agent string, rows int, at time.Time, none bool) {
		for done := 0; done < rows; {
			k := min(100, rows-done)
			var sends []domain.Send
			for range k {
				n++
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"n":%d}`, n))})
			}
			if none {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "secret", Body: []byte(`{}`), For: domain.ForNone})
			}
			c, ok, err := s.ClaimAgent(ctx, agent, "n", time.Hour, at)
			require.NoError(t, err)
			require.True(t, ok, "claim %s", agent)
			st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
			for _, m := range c.Due {
				st.Consumed = append(st.Consumed, m.Seq)
			}
			if c.Agent.Status == domain.AgentInitializing {
				st.Status = domain.AgentRunning
			}
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
			require.NoError(t, s.ReleaseLease(ctx, agent, c.Agent.Epoch))
			done += k
		}
	}
	at := t0.Add(time.Minute)
	write("ck-a-root", 3, at, false)
	write("ck-u-root", 700, at, false)
	for range 6 {
		write("ck-a-root", 50, at, true)
		write("ck-b-root", 50, at, true)
	}
	backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "ck-a"})
	require.NoError(t, err)
	for k, e := range backlog {
		if k >= 3 && k%2 == 0 {
			require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, at))
		}
	}
	write("ck-u-root", 520, at, false)
	write("ck-a-root", 200, young, false)
	return pool, older
}

// comparisonDB is the database the statements of stream_backlog are held
// equal on: several sessions and streams (a session with two exposed
// roots, an exposed child under one of them, a third root's session with
// many rows and a second root no stream carries), rows delivered and not,
// rows for no one, rows of a root no stream carries, rows younger than the
// age bound it returns.
func comparisonDB(t *testing.T) (*pgxpool.Pool, time.Time) {
	t.Helper()
	ctx := context.Background()
	pool := newPool(t)
	seedOn(t, pool)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	t0 := coordtest.T0()
	young := t0.Add(time.Hour) // rows the age bound below leaves out
	older := t0.Add(30 * time.Minute)
	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	session := func(id string, roots ...domain.Agent) {
		var boots []domain.Message
		for i := range roots {
			roots[i].SessionID, roots[i].Status, roots[i].State = id, domain.AgentInitializing, []byte(`{}`)
			roots[i].DefinitionURN, roots[i].MaxLifetimeAt, roots[i].CreatedAt = "seed:"+roots[i].ID+":1", t0.Add(24*time.Hour), t0
			boots = append(boots, domain.Message{ID: roots[i].ID + "-boot", SessionID: id, ToAgent: roots[i].ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: t0, CreatedAt: t0})
		}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: roots[0].ID, Status: domain.SessionRunning, CreatedAt: t0,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, roots, boots, nil))
	}
	commit := func(agent string, at time.Time, sends ...domain.Send) {
		c, ok, err := s.ClaimAgent(ctx, agent, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok, "claim %s", agent)
		st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
		for _, m := range c.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		if c.Agent.Status == domain.AgentInitializing {
			st.Status = domain.AgentRunning
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
		require.NoError(t, s.ReleaseLease(ctx, agent, c.Agent.Epoch))
	}
	out := func(kind string, n int) domain.Send {
		return domain.Send{To: domain.ToOutside, Type: kind, Body: []byte(fmt.Sprintf(`{"n":%d}`, n))}
	}
	none := domain.Send{To: domain.ToOutside, Type: "secret", Body: []byte(`{}`), For: domain.ForNone}
	whisper := domain.Send{To: domain.ToOutside, Type: "whisper", Body: []byte(`{}`), For: domain.ForParticipant("p1")}

	session("cmp-a", domain.Agent{ID: "cmp-a-one", Modules: exposed}, domain.Agent{ID: "cmp-a-two", Modules: exposed})
	session("cmp-b", domain.Agent{ID: "cmp-b-root"})                                                    // a root no stream carries
	session("cmp-c", domain.Agent{ID: "cmp-c-root", Modules: exposed}, domain.Agent{ID: "cmp-c-quiet"}) // a second root no stream carries
	child := domain.Agent{ID: "cmp-a-child", SessionID: "cmp-a", ParentID: "cmp-a-one", DefinitionURN: "seed:child:1", Modules: exposed,
		Status: domain.AgentInitializing, State: []byte(`{}`), MaxLifetimeAt: t0.Add(24 * time.Hour), CreatedAt: t0}
	commit("cmp-a-one", t0, out("reply", 0), domain.SpawnSend(child, domain.Message{ID: "cmp-a-child-boot", SessionID: "cmp-a", ToAgent: child.ID,
		FromAgent: "cmp-a-one", Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: t0, CreatedAt: t0}))
	for i := 1; i <= 6; i++ {
		at := t0.Add(time.Duration(i) * time.Minute)
		if i == 6 {
			at = young
		}
		commit("cmp-a-one", at, out("reply", i), none)
		commit("cmp-a-two", at, out("reply", i), whisper)
		commit("cmp-a-child", at, out("child", i))
		commit("cmp-b-root", at, out("reply", i))
		commit("cmp-c-root", at, out("reply", i), out("line", i), out("line", i+100))
		commit("cmp-c-quiet", at, out("reply", i))
		if i%3 == 0 { // some of each stream delivered, as a pump that ran now and then
			for _, sid := range []string{"cmp-a", "cmp-c"} {
				rows, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: sid})
				require.NoError(t, err)
				for k, e := range rows {
					if k%2 == 0 {
						require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, at))
					}
				}
			}
		}
	}

	return pool, older
}

// backlogRows is fn's rows (one of stream_backlog's statements) for the
// arguments, the backlog alone (p_delivered false), every column.
func backlogRows(t *testing.T, pool *pgxpool.Pool, fn, session, stream string, after int64, olderThan *time.Time, limit int) [][]any {
	t.Helper()
	return backlogRowsOf(t, pool, fn, session, stream, after, false, olderThan, limit)
}

// backlogRowsOf is fn's rows for the arguments, delivered ones too when
// delivered, every column, under the read's hang guard.
func backlogRowsOf(t *testing.T, pool *pgxpool.Pool, fn, session, stream string, after int64, delivered bool, olderThan *time.Time, limit int) [][]any {
	t.Helper()
	rows, err := pool.Query(plantest.ReadGuard(t), `SELECT * FROM `+fn+`($1, $2, $3, $4, $5, $6)`, session, stream, after, delivered, olderThan, limit)
	require.NoError(t, err)
	defer rows.Close()
	var out [][]any
	for rows.Next() {
		v, err := rows.Values()
		require.NoError(t, err)
		out = append(out, v)
	}
	require.NoError(t, rows.Err())
	return out
}

// The sweeper's loop refuses a cursor that does not advance, and the
// refusal reaches the caller as the store's internal error, never
// retried: the test's own database replaces the chunk with one that
// ignores its cursor (the loop's guard cannot be reached otherwise), and
// StreamBacklog, asked for the backlog after the last position, gets rows
// at or before it back from the chunk. The procedure's raise
// ('internal.store: …', SQLSTATE P0001) is read by splitDomainCode into a
// domain.Error whose Retryable is retryable(code), false for
// internal.store.
func TestTheSweepersLoopRefusesACursorThatDoesNotAdvance(t *testing.T) {
	ctx := plantest.ReadGuard(t)
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	chattySession(t, s, "mine", 2, 3)
	var last int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT max(pos) FROM outbox_event`).Scan(&last))
	_, err = s.StreamBacklog(ctx, domain.StreamQuery{After: last, Limit: 500})
	require.NoError(t, err, "the read as built")
	_, err = pool.Exec(ctx, `CREATE OR REPLACE FUNCTION _stream_backlog_undelivered_chunk(p_after bigint, p_older_than timestamptz, p_rows integer)
		RETURNS SETOF outbox_event LANGUAGE plpgsql STABLE AS $$
		BEGIN
		    RETURN QUERY SELECT o.* FROM outbox_event o WHERE o.pumped_at IS NULL AND o.for_whom <> '@none' ORDER BY o.pos LIMIT p_rows;
		END;
		$$`)
	require.NoError(t, err)
	got, err := s.StreamBacklog(ctx, domain.StreamQuery{After: last, Limit: 500})
	require.Error(t, err)
	assert.Empty(t, got)
	derr := domain.As(err)
	require.NotNil(t, derr, "a domain error: %v", err)
	assert.Equal(t, postgres.CodeStore, derr.Code)
	assert.True(t, domain.HasCode(err, "internal.store"))
	assert.Equal(t, "internal", domain.Category(err))
	assert.False(t, domain.IsRetryable(err), "an internal error is never retried")
	assert.Contains(t, derr.Reason, "the sweeper's read did not move its cursor past position")
	t.Logf("the error: %v", err)
}
