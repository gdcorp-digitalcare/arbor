//go:build integration

package streams_test

import (
	"context"
	"encoding/json"
	"fmt"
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

// healTurns is how many turns the healed session's actors wrote in.
const healTurns = 40

// healSeed is 65 sessions whose exposed root replied in each of 20 turns,
// each reply delivered; then "heal", a session of two streams: an exposed
// root, heal-root, with an exposed child, heal-child, whose rows the
// root's stream carries, and a second exposed root, heal-two, on a stream
// of its own, each writing one row a turn for healTurns turns, every row
// but the last turn's delivered; then 65 more sessions as the first: 2,600
// delivered rows of other sessions, half written before the session's rows
// and half after, so a walk of the outbox's key from a cursor in the
// session meets them either way. Autovacuum is off on every table since
// before the seed (newPlanPool), so the database has the size and the
// statistics the test gives it and no other.
//
// With a vacuum, the seed runs the test's own VACUUM of its tables after
// its session vacuum.After (counted from 1 over the 131 it makes).
func healSeed(t *testing.T, vacuum ...seedVacuum) (*pgxpool.Pool, *postgres.CoordinationStore) {
	t.Helper()
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	for i := range 65 {
		chattySession(t, s, fmt.Sprintf("before-%d", i), 20, 0)
	}
	t0 := coordtest.T0()
	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	roots := []domain.Agent{{ID: "heal-root"}, {ID: "heal-two"}}
	var boots []domain.Message
	for i := range roots {
		roots[i].SessionID, roots[i].Status, roots[i].State, roots[i].Modules = "heal", domain.AgentInitializing, []byte(`{}`), exposed
		roots[i].DefinitionURN, roots[i].MaxLifetimeAt, roots[i].CreatedAt = "seed:"+roots[i].ID+":1", t0.Add(24*time.Hour), t0
		boots = append(boots, domain.Message{ID: roots[i].ID + "-boot", SessionID: "heal", ToAgent: roots[i].ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: t0, CreatedAt: t0})
	}
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: "heal", EntryAgent: roots[0].ID, Status: domain.SessionRunning, CreatedAt: t0,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, roots, boots, nil))
	commit := func(agent string, sends ...domain.Send) {
		c, ok, err := s.ClaimAgent(ctx, agent, "n", time.Hour, t0)
		require.NoError(t, err)
		require.True(t, ok, "claim %s", agent)
		st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
		for _, m := range c.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		if c.Agent.Status == domain.AgentInitializing {
			st.Status = domain.AgentRunning
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, t0))
		require.NoError(t, s.ReleaseLease(ctx, agent, c.Agent.Epoch))
	}
	out := func(kind string, n int) domain.Send {
		return domain.Send{To: domain.ToOutside, Type: kind, Body: []byte(fmt.Sprintf(`{"n":%d}`, n))}
	}
	child := domain.Agent{ID: "heal-child", SessionID: "heal", ParentID: "heal-root", DefinitionURN: "seed:child:1", Modules: exposed,
		Status: domain.AgentInitializing, State: []byte(`{}`), MaxLifetimeAt: t0.Add(24 * time.Hour), CreatedAt: t0}
	commit("heal-root", out("reply", 0), domain.SpawnSend(child, domain.Message{ID: "heal-child-boot", SessionID: "heal", ToAgent: child.ID,
		FromAgent: "heal-root", Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: t0, CreatedAt: t0}))
	commit("heal-two", out("reply", 0))
	for i := 1; i < healTurns; i++ {
		commit("heal-root", out("reply", i))
		commit("heal-child", out("child", i))
		commit("heal-two", out("reply", i))
		if i < healTurns-1 {
			backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "heal"})
			require.NoError(t, err)
			for _, e := range backlog {
				require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, t0))
			}
		}
	}
	commit("heal-child", out("child", healTurns))
	for i := range 65 {
		chattySession(t, s, fmt.Sprintf("after-%d", i), 20, 0)
		for _, v := range vacuum {
			if 67+i == v.After {
				vacuumAt(t, pool, fmt.Sprintf("session %d of 131", v.After), v.Tables...)
			}
		}
	}
	return pool, s
}

// A tail's heal (stream_backlog(session, stream, cursor, true, NULL,
// limit): usecase/tail.go, healPage; the SSE tail's and the A2A stream's)
// reads only the rows of the session's actors that the named stream can
// carry, each sought after the cursor by outbox_pos_idx (agent_id, pos),
// on a connection's first call, in the plan the connection keeps and in
// the generic plan, with no statistics and after ANALYZE, on healSeed's
// database (130 other sessions' 2,600 rows, half before the session's and
// half after): no Seq Scan of the outbox, no walk of outbox_event_pkey
// (the key only for the others step's bounded range), no row removed by a
// filter (no row of another session, and none of an actor of the
// session's other stream), no node reading more rows than the session
// holds; the others step reads each actor's rows by the page's range, and
// the prev search walks no key and removes no row. Until 2026-11-13 the
// heal ran _stream_backlog_general, whose kept plan after ANALYZE walked
// outbox_event_pkey from the cursor through every session's rows (2,466
// and 2,424 rows in the survey; 41.5 ms one row behind at 90,000 other
// sessions' rows, docs/read-write.md §4.6).
func TestTheHealsReadSeeksOnlyTheStreamsActorsRows(t *testing.T) {
	t.Run("two streams among other sessions", func(t *testing.T) {
		ctx := context.Background()
		pool, s := healSeed(t)
		root, two := streamPositions(t, s, "heal", "heal-root"), streamPositions(t, s, "heal", "heal-two")
		require.Len(t, root, 2*healTurns, "the root's stream carries the root's rows and its exposed child's")
		require.Len(t, two, healTurns)
		var others int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event o JOIN agent a ON a.id = o.agent_id WHERE a.session_id <> 'heal'`).Scan(&others))
		require.GreaterOrEqual(t, others, 2600)
		// the rows of the actors each stream can carry: the root's and its
		// exposed child's, and the second root's
		carried := map[string]int{"heal-root": 2 * healTurns, "heal-two": healTurns}
		checkHealPlans(t, pool, s, "heal", carried, []healCall{
			{"a heal from 0", "heal-two", 0, 100, healTurns},
			{"a heal one row behind", "heal-two", two[len(two)-2], 100, 1},
			{"a heal from the middle, the limit cutting the page", "heal-two", two[healTurns/2], 7, 7},
			{"a heal from 0 of a stream an exposed child writes to", "heal-root", 0, 100, 2 * healTurns},
			{"a heal one row behind of a stream an exposed child writes to", "heal-root", root[len(root)-2], 100, 1},
			{"a heal from the middle of a stream an exposed child writes to", "heal-root", root[healTurns], 9, 9},
		})
	})
	// a session holding most of the outbox: with the cursor written
	// plainly (o.pos > p_after) the plan for its arguments walked
	// outbox_event_pkey from the cursor with the actor a filter, through
	// the other sessions' rows written after the session's
	t.Run("a session holding most of the outbox", func(t *testing.T) {
		pool, s := longHealSeed(t)
		root := streamPositions(t, s, "long", "long-root")
		require.Len(t, root, longHealRows)
		checkHealPlans(t, pool, s, "long", map[string]int{"long-root": longHealRows}, []healCall{
			{"a heal from 0", "long-root", 0, 100, 100},
			{"a heal 100 rows behind", "long-root", root[len(root)-101], 100, 100},
			{"a heal one row behind", "long-root", root[len(root)-2], 100, 1},
		})
	})
}

// A tail's heal keeps its plan whatever size its tables have when a
// connection plans it: TestTheHealsReadSeeksOnlyTheStreamsActorsRows'
// assertions (its first database's heals) on healSeed's database with the
// test's own VACUUM of each table the read reads after session 91 of 131,
// one at a time and all together (probeVariants, docs/read-write.md §4.6).
// It held on 2026-11-13 with no change to the statement.
func TestTheHealsReadKeepsItsPlanWhateverTheTablesSize(t *testing.T) {
	for _, v := range probeVariants()[1:] {
		t.Run(v.Name, func(t *testing.T) {
			pool, s := healSeed(t, v.Vacuum)
			root, two := streamPositions(t, s, "heal", "heal-root"), streamPositions(t, s, "heal", "heal-two")
			require.Len(t, root, 2*healTurns)
			require.Len(t, two, healTurns)
			checkHealPlans(t, pool, s, "heal", map[string]int{"heal-root": 2 * healTurns, "heal-two": healTurns}, []healCall{
				{"a heal from 0", "heal-two", 0, 100, healTurns},
				{"a heal one row behind", "heal-two", two[len(two)-2], 100, 1},
				{"a heal from the middle, the limit cutting the page", "heal-two", two[healTurns/2], 7, 7},
				{"a heal from 0 of a stream an exposed child writes to", "heal-root", 0, 100, 2 * healTurns},
				{"a heal one row behind of a stream an exposed child writes to", "heal-root", root[len(root)-2], 100, 1},
				{"a heal from the middle of a stream an exposed child writes to", "heal-root", root[healTurns], 9, 9},
			})
		})
	}
}

// healCall is one heal the plan test reads: of stream, after the cursor,
// a page of limit, want rows returned.
type healCall struct {
	name, stream string
	after        int64
	limit, want  int
}

// streamPositions is the positions of stream's rows, delivered or not.
func streamPositions(t *testing.T, s *postgres.CoordinationStore, session, stream string) []int64 {
	t.Helper()
	rows, err := s.StreamBacklog(context.Background(), domain.StreamQuery{Session: session, Stream: stream, Delivered: true})
	require.NoError(t, err)
	var out []int64
	for _, r := range rows {
		out = append(out, r.Pos)
	}
	return out
}

// longHealRows is the rows the long session's root writes.
const longHealRows = 3000

// longHealSeed is "long", one exposed root, long-root, writing
// longHealRows replies 50 a commit, each delivered; then 20 sessions whose
// exposed root replied in each of 20 turns, each reply delivered: a
// session holding most of the outbox, the other sessions' 400 rows all
// after it. Autovacuum is off on every table since before the seed
// (newPlanPool).
func longHealSeed(t *testing.T) (*pgxpool.Pool, *postgres.CoordinationStore) {
	t.Helper()
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	t0 := coordtest.T0()
	root := domain.Agent{ID: "long-root", SessionID: "long", DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: t0.Add(24 * time.Hour), CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: "long", EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: t0,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{root},
		[]domain.Message{{ID: "long-boot", SessionID: "long", ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: t0, CreatedAt: t0}}, nil))
	for c := 0; c < longHealRows/50; c++ {
		var sends []domain.Send
		for k := range 50 {
			sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"n":%d}`, c*50+k))})
		}
		cl, ok, err := s.ClaimAgent(ctx, root.ID, "n", time.Hour, t0)
		require.NoError(t, err)
		require.True(t, ok)
		st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
		for _, m := range cl.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		if cl.Agent.Status == domain.AgentInitializing {
			st.Status = domain.AgentRunning
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: root.ID, Epoch: cl.Agent.Epoch, Step: 1, Node: "n", Out: st}, t0))
		require.NoError(t, s.ReleaseLease(ctx, root.ID, cl.Agent.Epoch))
		backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "long"})
		require.NoError(t, err)
		for _, e := range backlog {
			require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, t0))
		}
	}
	for i := range 20 {
		chattySession(t, s, fmt.Sprintf("after-%d", i), 20, 0)
	}
	return pool, s
}

// checkHealPlans asserts the plans of each heal of session (the doc of
// TestTheHealsReadSeeksOnlyTheStreamsActorsRows), carried the rows of the
// actors each stream can carry.
func checkHealPlans(t *testing.T, pool *pgxpool.Pool, s *postgres.CoordinationStore, session string, carried map[string]int, calls []healCall) {
	t.Helper()
	ctx := context.Background()
	var own int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event o JOIN agent a ON a.id = o.agent_id WHERE a.session_id = $1`, session).Scan(&own))
	boundedKey := regexp.MustCompile(`Index Cond: \(\(pos >= .*\) AND \(pos <= .*\)\)`)
	rangeAsFilter := regexp.MustCompile(`Filter: .*pos >= x\.lo`)
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		for _, c := range calls {
			got, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: session, Stream: c.stream, After: c.after, Delivered: true, Limit: c.limit})
			require.NoError(t, err)
			require.Len(t, got, c.want, "%s: the rows the heal returns", c.name)
			call := `SELECT * FROM stream_backlog($1, $2, $3, true, NULL, $4)`
			plans := plantest.ProcedurePlans(t, pool, call, session, c.stream, c.after, c.limit)
			first, kept, generic := plans.Of(t, "WITH page AS MATERIALIZED")
			for _, p := range []struct{ which, plan string }{{"the first call", first}, {"the kept plan", kept}, {"the generic plan", generic}} {
				name := way + ", " + c.name + ", " + p.which
				t.Logf("%s:\n%s", name, p.plan)
				scan, removed := pageScan(p.plan)
				require.NotEmpty(t, scan, "%s: the page's read of the outbox", name)
				assert.Zero(t, removed, "%s: a row read and dropped by the page's filter", name)
				// the page step: each of the stream's actors' rows sought
				// by outbox_pos_idx, no more rows than those actors hold
				page := p.plan
				if j := strings.Index(page, "CTE bounds"); j >= 0 {
					page = page[:j]
				}
				assert.Contains(t, page, "outbox_pos_idx", "%s: the page seeks each actor's rows after the cursor: %s", name, scan)
				if m := planRowsRe.FindStringSubmatch(scan); assert.NotNil(t, m, "%s: the page scan's figures", name) {
					var rows, loops int
					fmt.Sscan(m[1], &rows)
					fmt.Sscan(m[2], &loops)
					assert.LessOrEqual(t, rows*loops, carried[c.stream], "%s: the page reads only the rows of the actors the stream carries: %s", name, scan)
				}
				assert.NotContains(t, p.plan, "Seq Scan on outbox_event", "%s: no scan of the outbox", name)
				for _, n := range plantest.OutboxNodes(p.plan) {
					if strings.Contains(n, "outbox_event_pkey") {
						assert.Regexp(t, boundedKey, n, "%s: the outbox's key only for a bounded range, never walked from the cursor: %s", name, n)
					}
					assert.NotRegexp(t, `Rows Removed by Filter: [1-9]`, n, "%s: a row of another session or stream read and dropped: %s", name, n)
					if m := planRowsRe.FindStringSubmatch(n); m != nil {
						var rows, loops int
						fmt.Sscan(m[1], &rows)
						fmt.Sscan(m[2], &loops)
						assert.LessOrEqual(t, rows*loops, own, "%s: no more rows than the session's own: %s", name, n)
					}
				}
				// the others step, as TestTheOthersStepReadsTheActorsRowsInThePagesRange
				// asserts it: each actor's rows by the page's range
				if i := strings.Index(p.plan, "CTE others"); assert.GreaterOrEqual(t, i, 0, "%s: the others step", name) {
					others := p.plan[i:]
					if j := strings.Index(others, "CTE chain"); j >= 0 {
						others = others[:j]
					}
					for _, n := range plantest.OutboxNodes(others) {
						assert.Regexp(t, `(Index|Recheck) Cond: .*pos.*x\.lo.*x\.hi|(Index|Recheck) Cond: .*pos >= .*pos <= `, n, "%s: the others step's range is its index condition: %s", name, n)
					}
					assert.NotRegexp(t, rangeAsFilter, others, "%s: the others step's range tested as a filter", name)
				}
			}
			// the prev search (_stream_prev), as
			// TestThePumpsReadSeeksOnlyTheSessionsUndeliveredRows asserts it
			for _, p := range []struct {
				which string
				plans []string
			}{{"the first call", plans.First}, {"the kept plan", plans.Kept}, {"the generic plan", plans.Generic}} {
				n := 0
				for _, st := range p.plans {
					assert.NotContains(t, st, "ORDER BY o.pos DESC LIMIT 64", "%s, %s, %s: no backward search of the actor's rows for an untyped binding (a typed binding's: TestThePrevOfAnUntypedStreamIsReadOffTheRowNotSearchedFor)", way, c.name, p.which)
					if !strings.Contains(st, prevLookupMarker) {
						continue
					}
					n++
					name := way + ", " + c.name + ", the prev lookup, " + p.which
					for _, node := range plantest.OutboxNodes(st) {
						assert.NotContains(t, node, "outbox_event_pkey", "%s: the outbox's key walked: %s", name, node)
						assert.NotContains(t, node, "Seq Scan", "%s: the outbox scanned: %s", name, node)
						assert.NotRegexp(t, `Rows Removed by Filter: [1-9]`, node, "%s: another actor's rows read and dropped: %s", name, node)
					}
				}
				assert.Positive(t, n, "%s, %s, %s: the prev was read off the row", way, c.name, p.which)
			}
		}
	})
}
