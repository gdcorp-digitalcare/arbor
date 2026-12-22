//go:build integration

package plans_test

import (
	"context"
	"encoding/json"
	"fmt"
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

// The pump's read of one session (stream_backlog(session, ”, 0, false,
// NULL, 500): runtime/pump.go, after every commit that wrote for the
// outside) reads only that session's rows a stream has yet to be given,
// on a connection's first call and in the plan the connection keeps, with
// no statistics and after ANALYZE, on a database of 120 other sessions'
// 2,400 delivered rows and a few undelivered rows of theirs: the page's
// read of the outbox seeks the session's actors' undelivered rows, so no
// row of another session and no delivered row is read and removed by a
// filter, and no step of the kept plan scans the outbox or walks its key
// (docs/read-write.md §4.6, 2026-11-13: the kept plan was a Seq Scan of
// the outbox with no statistics and a walk of outbox_event_pkey after
// ANALYZE, every delivered row of the database removed by the filter).
//
// TestBacklogReadComputesPrevOncePerPage (pull request 100) did not see
// it: it counts the procedure's calls of _stream_prev and EXPLAINs two
// look-alike statements written out with literals, which the planner
// plans for those values; it never read the plan of the page's own scan
// inside the procedure, and never the generic plan a connection keeps
// after its first calls, which is the plan a node's pool runs.
func TestThePumpsReadSeeksOnlyTheSessionsUndeliveredRows(t *testing.T) {
	pool, s, rows := pumpSeed(t)
	checkPumpPlans(t, pool, s, rows)
}

// The pump's read keeps its plan whatever size its tables have when a
// connection plans it: TestThePumpsReadSeeksOnlyTheSessionsUndeliveredRows'
// assertions on pumpSeed's database with the test's own VACUUM of each
// table the read reads after session 91 of 121, one at a time and all
// together (probeVariants: the probe that showed the sweeper's kept plan
// sorting the backlog, docs/read-write.md §4.6). It held on 2026-11-13
// with no change to the statement.
func TestThePumpsReadKeepsItsPlanWhateverTheTablesSize(t *testing.T) {
	for _, v := range probeVariants()[1:] {
		t.Run(v.Name, func(t *testing.T) {
			pool, s, rows := pumpSeed(t, v.Vacuum)
			checkPumpPlans(t, pool, s, rows)
		})
	}
}

// checkPumpPlans asserts the plans of the pump's read of mine on pool's
// database (the doc of TestThePumpsReadSeeksOnlyTheSessionsUndeliveredRows),
// rows its backlog.
func checkPumpPlans(t *testing.T, pool *pgxpool.Pool, s *postgres.CoordinationStore, rows int) {
	t.Helper()
	ctx := context.Background()
	call := `SELECT * FROM stream_backlog('mine', '', 0, false, NULL, 500)`
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		got, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "mine", Limit: 500})
		require.NoError(t, err)
		require.Len(t, got, rows)
		plans := plantest.ProcedurePlans(t, pool, call)
		first, kept, generic := plans.Of(t, "WITH page AS MATERIALIZED")
		// the page's prev, the stream's row before the page
		// (_stream_prev): for a stream binding that names no type (this
		// seed's) it is read off the row, one keyed lookup of the actor's
		// first row at or after the page by outbox_pos_idx, never a
		// backward search of the actor's rows and never the outbox's key
		// walked past the other sessions' rows written since; for a typed
		// binding the search runs, bounded as it was (the typed side of this
		// assertion: TestThePrevOfAnUntypedStreamIsReadOffTheRowNotSearchedFor)
		for _, p := range []struct {
			name  string
			plans []string
		}{{"the kept plan", plans.Kept}, {"the generic plan", plans.Generic}} {
			n := 0
			for _, s := range p.plans {
				assert.NotContains(t, s, "ORDER BY o.pos DESC LIMIT 64", "%s, %s: no backward search of the actor's rows for an untyped binding", way, p.name)
				if !strings.Contains(s, prevLookupMarker) {
					continue
				}
				n++
				name := way + ", the prev lookup, " + p.name
				t.Logf("%s:\n%s", name, s)
				for _, node := range plantest.OutboxNodes(s) {
					assert.NotContains(t, node, "outbox_event_pkey", "%s: the outbox's key walked: %s", name, node)
					assert.NotContains(t, node, "Seq Scan", "%s: the outbox scanned: %s", name, node)
					assert.NotRegexp(t, `Rows Removed by Filter: [1-9]`, node, "%s: another actor's rows read and dropped: %s", name, node)
				}
			}
			assert.Positive(t, n, "%s: the prev was read off the row", p.name)
		}
		for _, p := range []struct{ name, plan string }{{"the first call", first}, {"the kept plan", kept}, {"the generic plan", generic}} {
			name := way + ", " + p.name
			t.Logf("%s:\n%s", name, p.plan)
			scan, removed := pageScan(p.plan)
			require.NotEmpty(t, scan, "%s: the page's read of the outbox", name)
			assert.Contains(t, scan, "Index Scan using outbox_unpumped_agent_pos_idx", "%s: the page seeks each actor's undelivered rows: %s", name, scan)
			assert.Zero(t, removed, "%s: a row read and dropped by the page's filter", name)
			if m := planRowsRe.FindStringSubmatch(scan); assert.NotNil(t, m, "%s: the scan's figures", name) {
				var n, loops int
				fmt.Sscan(m[1], &n)
				fmt.Sscan(m[2], &loops)
				assert.LessOrEqual(t, n*loops, rows, "%s: the page reads the session's undelivered rows alone", name)
			}
			if p.name == "the first call" {
				continue // planned for its arguments; the kept plan is the node's
			}
			assert.NotContains(t, p.plan, "Seq Scan on outbox_event", "%s: no scan of the outbox", name)
			for _, n := range plantest.OutboxNodes(p.plan) {
				if strings.Contains(n, "outbox_event_pkey") {
					assert.Regexp(t, `Index Cond: \(\(pos >= .*\) AND \(pos <= .*\)\)`, n, "%s: the outbox's key only for a bounded range, never walked: %s", name, n)
				}
			}
		}
	})
}

// TestThePumpsStatementReturnsWhatTheGeneralOneDoes holds the pump's
// statement (_stream_backlog_session: one session's backlog, driven from
// its actors, each actor's rows not yet delivered sought by position) to
// the general one (_stream_backlog_general): for the same arguments, each
// session of the comparison database (two exposed roots and an exposed
// child carried on its parent's stream in one, a root no stream carries in another, a third with an
// exposed root and a second root no stream carries, and a session that
// does not exist), with and without each stream, an age bound and an
// after, both return the same rows, row for row and every column, prev
// included; and paged on with after under limits that cut a page inside
// a stream and between actors, the pages are the read whole.
func TestThePumpsStatementReturnsWhatTheGeneralOneDoes(t *testing.T) {
	pool, older := comparisonDB(t)
	compare := func(name, session, stream string, after int64, olderThan *time.Time, limit int) [][]any {
		want := backlogRows(t, pool, "_stream_backlog_general", session, stream, after, olderThan, limit)
		got := backlogRows(t, pool, "_stream_backlog_session", session, stream, after, olderThan, limit)
		require.Equal(t, want, got, "%s: the pump's statement returns what the general one does", name)
		return want
	}
	streams := map[string][]string{
		"cmp-a":    {"", "cmp-a-one", "cmp-a-two", "cmp-a-child", "cmp-c-root"},
		"cmp-b":    {"", "cmp-b-root"},
		"cmp-c":    {"", "cmp-c-root", "cmp-c-quiet"},
		"cmp-nope": {""},
	}
	rows := 0
	for _, session := range []string{"cmp-a", "cmp-b", "cmp-c", "cmp-nope"} {
		for _, stream := range streams[session] {
			for _, age := range []*time.Time{nil, &older} {
				name := fmt.Sprintf("session %s, stream %q, age %v", session, stream, age != nil)
				all := compare(name+", every row", session, stream, 0, age, 0)
				rows += len(all)
				for _, limit := range []int{1, 2, 3, 5, 7} {
					var after int64
					var paged [][]any
					for page := 0; ; page++ {
						got := compare(fmt.Sprintf("%s, limit %d, page %d after %d", name, limit, page, after), session, stream, after, age, limit)
						if len(got) == 0 {
							break
						}
						paged = append(paged, got...)
						after = got[len(got)-1][3].(int64)
					}
					require.Equal(t, all, paged, "%s: the pages of %d are the read whole", name, limit)
				}
			}
		}
	}
	// what the reads cover: one session's backlog of two streams over three
	// actors, the child's rows on its parent's stream (so a page's limit
	// cuts between actors and inside a stream), and sessions with rows no
	// stream carries
	a := backlogRows(t, pool, "_stream_backlog_general", "cmp-a", "", 0, nil, 0)
	perStream, kinds := map[any]int{}, map[any]bool{}
	for _, r := range a {
		perStream[r[2]]++
		kinds[r[4]] = true
	}
	require.Len(t, perStream, 2, "two streams of one session carry rows")
	require.True(t, kinds["child"], "the exposed child's rows are carried")
	require.Empty(t, backlogRows(t, pool, "_stream_backlog_general", "cmp-b", "", 0, nil, 0), "a root no stream carries has no backlog")
	require.Positive(t, rows)
}

// TestTheHealsStatementReturnsWhatTheGeneralOneDoes holds the heal's
// statement (_stream_backlog_stream: one session's rows delivered or not,
// driven from the actors the named stream can carry, each actor's rows
// sought by position) to the general one (_stream_backlog_general): for
// the same arguments, p_delivered true, each session of the comparison
// database (two exposed roots and an exposed child carried on its
// parent's stream in one, a root no stream carries in another, a third
// with an exposed root and a second root no stream carries, and a session
// that does not exist) and a session whose root's rows go to two streams
// by their kind (a binding of its "line" rows to the other root's stream,
// its id below the root's own stream binding's), with each stream, a
// stream of another session, no stream, an age bound and an after, both return the same rows, row for
// row and every column, prev included; and paged on with after under
// limits that cut a page inside a stream and between actors, the pages
// are the read whole.
func TestTheHealsStatementReturnsWhatTheGeneralOneDoes(t *testing.T) {
	pool, older := comparisonDB(t)
	twoStreamsSession(t, pool)
	compare := func(name, session, stream string, after int64, olderThan *time.Time, limit int) [][]any {
		want := backlogRowsOf(t, pool, "_stream_backlog_general", session, stream, after, true, olderThan, limit)
		got := backlogRowsOf(t, pool, "_stream_backlog_stream", session, stream, after, true, olderThan, limit)
		require.Equal(t, want, got, "%s: the heal's statement returns what the general one does", name)
		return want
	}
	streams := map[string][]string{
		"cmp-a":    {"", "cmp-a-one", "cmp-a-two", "cmp-a-child", "cmp-c-root"},
		"cmp-b":    {"", "cmp-b-root"},
		"cmp-c":    {"", "cmp-c-root", "cmp-c-quiet"},
		"cmp-d":    {"", "cmp-d-one", "cmp-d-two"},
		"cmp-nope": {"", "cmp-a-one"},
	}
	rows := 0
	for _, session := range []string{"cmp-a", "cmp-b", "cmp-c", "cmp-d", "cmp-nope"} {
		for _, stream := range streams[session] {
			for _, age := range []*time.Time{nil, &older} {
				name := fmt.Sprintf("session %s, stream %q, age %v", session, stream, age != nil)
				all := compare(name+", every row", session, stream, 0, age, 0)
				rows += len(all)
				for _, limit := range []int{1, 2, 3, 5, 7} {
					var after int64
					var paged [][]any
					for page := 0; ; page++ {
						got := compare(fmt.Sprintf("%s, limit %d, page %d after %d", name, limit, page, after), session, stream, after, age, limit)
						if len(got) == 0 {
							break
						}
						paged = append(paged, got...)
						after = got[len(got)-1][3].(int64)
					}
					require.Equal(t, all, paged, "%s: the pages of %d are the read whole", name, limit)
				}
			}
		}
	}
	// what the reads cover: delivered rows beside rows not yet delivered on
	// one stream, two streams of one session, the child's rows on its
	// parent's stream, rows whose prev is an earlier row of the stream
	a := backlogRowsOf(t, pool, "_stream_backlog_general", "cmp-a", "", 0, true, nil, 0)
	backlog := backlogRows(t, pool, "_stream_backlog_general", "cmp-a", "", 0, nil, 0)
	require.Greater(t, len(a), len(backlog), "delivered rows are read beside the backlog")
	perStream, kinds, withPrev := map[any]int{}, map[any]bool{}, 0
	for _, r := range a {
		perStream[r[2]]++
		kinds[r[4]] = true
		if r[9].(int64) > 0 {
			withPrev++
		}
	}
	require.Len(t, perStream, 2, "two streams of one session carry rows")
	require.True(t, kinds["child"], "the exposed child's rows are carried")
	require.Positive(t, withPrev, "rows whose prev is an earlier row of their stream")
	require.Empty(t, backlogRowsOf(t, pool, "_stream_backlog_general", "cmp-b", "", 0, true, nil, 0), "a root no stream carries has no rows on a stream")
	d := map[any]map[any]bool{}
	for _, r := range backlogRowsOf(t, pool, "_stream_backlog_general", "cmp-d", "", 0, true, nil, 0) {
		if d[r[2]] == nil {
			d[r[2]] = map[any]bool{}
		}
		d[r[2]][r[4]] = true
	}
	require.Equal(t, map[any]map[any]bool{"cmp-d-one": {"reply": true}, "cmp-d-two": {"reply": true, "line": true}}, d,
		"one root's rows on two streams by their kind")
	require.Positive(t, rows)
}

// twoStreamsSession is "cmp-d": two exposed roots, cmp-d-one and
// cmp-d-two, and a binding, cmp-d-a, of cmp-d-one's "line" rows to
// cmp-d-two's stream (its id below cmp-d-one:stream, so a line row of
// cmp-d-one is cmp-d-two's and its replies its own stream's); each root
// replies in six turns, cmp-d-one writing a line too, every other row
// delivered.
func twoStreamsSession(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	t0 := coordtest.T0()
	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	roots := []domain.Agent{{ID: "cmp-d-one"}, {ID: "cmp-d-two"}}
	var boots []domain.Message
	for i := range roots {
		roots[i].SessionID, roots[i].Status, roots[i].State, roots[i].Modules = "cmp-d", domain.AgentInitializing, []byte(`{}`), exposed
		roots[i].DefinitionURN, roots[i].MaxLifetimeAt, roots[i].CreatedAt = "seed:"+roots[i].ID+":1", t0.Add(24*time.Hour), t0
		boots = append(boots, domain.Message{ID: roots[i].ID + "-boot", SessionID: "cmp-d", ToAgent: roots[i].ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: t0, CreatedAt: t0})
	}
	lines := domain.Binding{ID: "cmp-d-a", Session: "cmp-d", Source: domain.BindingSource{Kind: domain.BindActor, Actor: "cmp-d-one"}, Types: []string{"line"},
		Target: domain.BindingTarget{Stream: "cmp-d-two"}, Made: domain.MadeByDefinition, StartNow: true}
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: "cmp-d", EntryAgent: roots[0].ID, Status: domain.SessionRunning, CreatedAt: t0,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, roots, boots, []domain.Binding{lines}))
	for i := 1; i <= 6; i++ {
		at := t0.Add(time.Duration(i) * time.Minute)
		for _, root := range []string{"cmp-d-one", "cmp-d-two"} {
			c, ok, err := s.ClaimAgent(ctx, root, "n", time.Hour, at)
			require.NoError(t, err)
			require.True(t, ok, "claim %s", root)
			sends := []domain.Send{{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"n":%d}`, i))}}
			if root == "cmp-d-one" {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(fmt.Sprintf(`{"n":%d}`, i))})
			}
			st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
			for _, m := range c.Due {
				st.Consumed = append(st.Consumed, m.Seq)
			}
			if c.Agent.Status == domain.AgentInitializing {
				st.Status = domain.AgentRunning
			}
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
			require.NoError(t, s.ReleaseLease(ctx, root, c.Agent.Epoch))
		}
		rows, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "cmp-d"})
		require.NoError(t, err)
		for k, e := range rows {
			if k%2 == 0 {
				require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, at))
			}
		}
	}
}
