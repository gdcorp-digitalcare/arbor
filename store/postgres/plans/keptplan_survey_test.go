//go:build integration

package plans_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// TestKeptPlansOfTheThisOrAllProcedures reads, with procedurePlans, the
// plans of the procedures of 002_procs.sql that take a "this or all"
// argument and that no other test reads (the list beside procedurePlans),
// and of _stream_prev, which the pump's read calls, on pumpSeed's database
// (120 other sessions, 2,400 delivered rows) and a session whose root's
// replies an actor-target binding carries, with no statistics and after
// ANALYZE: for each, the access path of its main table in the first call,
// the kept plan and the generic plan, the rows that path read and the rows
// its filter removed. It is the record docs/read-write.md §4.6's table and
// docs/tasks.md's rows are written from; it asserts only that each
// statement was planned and run, since what several of them read is a
// defect not fixed here (docs/tasks.md) and a test never asserts a defect.
func TestKeptPlansOfTheThisOrAllProcedures(t *testing.T) {
	ctx := context.Background()
	pool, s, _ := pumpSeed(t)
	watchedSession(t, s)
	var watchedHead int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT max(o.pos) FROM outbox_event o WHERE o.agent_id = 'watched-root'`).Scan(&watchedHead))
	var lo, hi int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT min(o.pos), max(o.pos) FROM outbox_event o WHERE o.agent_id = 'other-0-root'`).Scan(&lo, &hi))
	now := coordtest.T0().Add(time.Minute)
	calls := []struct {
		name, call, marker, table string
		args                      []any
	}{
		{"_stream_backlog_stream, a tail's heal from 0", `SELECT * FROM stream_backlog('other-0', 'other-0-root', 0, true, NULL, 100)`, "WITH page AS MATERIALIZED", "outbox_event", nil},
		{"_stream_backlog_stream, a tail's heal from the stream's last row", `SELECT * FROM stream_backlog('other-0', 'other-0-root', $1, true, NULL, 100)`, "WITH page AS MATERIALIZED", "outbox_event", []any{hi - 1}},
		{"_stream_backlog_general, every session's rows delivered or not (no reader)", `SELECT * FROM stream_backlog('', '', $1, true, NULL, 100)`, "WITH page AS MATERIALIZED", "outbox_event", []any{hi - 1}},
		{"_stream_prev, in the pump's read", `SELECT * FROM stream_backlog('mine', '', 0, false, NULL, 500)`, prevLookupMarker, "outbox_event", nil},
		{"_deliver, every binding, a session with none to an actor", `SELECT _deliver('other-0', $1, 'n', NULL)`, "WITH e AS", "binding", []any{lo}},
		{"_deliver, every binding, a session with one to an actor, after its head", `SELECT _deliver('watched', $1, 'n', NULL)`, "WITH e AS", "outbox_event", []any{watchedHead}},
		{"_deliver, one binding", `SELECT _deliver('other-0', $1, 'n', 'other-0-root:stream')`, "WITH e AS", "binding", []any{lo}},
		{"outside_since, no limit", `SELECT * FROM outside_since('other-0', 0, 0)`, "'emitted'", "outbox_event", nil},
		{"outside_since, a limit", `SELECT * FROM outside_since('other-0', 0, 50)`, "'emitted'", "outbox_event", nil},
		{"claim_due_agents", `SELECT * FROM claim_due_agents('n', interval '30 seconds', 10, $1)`, "WITH due AS", "agent", []any{now}},
		{"owed_lifecycle_calls, every session", `SELECT * FROM owed_lifecycle_calls($1, $2)`, "FROM lifecycle_call c", "lifecycle_call", []any{"", 100}},
		{"owed_lifecycle_calls, one session", `SELECT * FROM owed_lifecycle_calls($1, $2)`, "FROM lifecycle_call c", "lifecycle_call", []any{"other-0", 100}},
		{"set_caps, the session", `SELECT set_caps('other-0', '', '[]'::jsonb)`, "UPDATE session", "session", nil},
		{"set_caps, an actor", `SELECT set_caps('other-0', 'other-0-root', '[]'::jsonb)`, "UPDATE agent", "agent", nil},
	}
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		var b strings.Builder
		for _, c := range calls {
			first, kept, generic := plantest.ProcedurePlans(t, pool, c.call, c.args...).Of(t, c.marker)
			for _, p := range []struct{ which, plan string }{{"first", first}, {"kept", kept}, {"generic", generic}} {
				t.Logf("%s | %s | %s:\n%s", way, c.name, p.which, p.plan)
				nodes := scanNodes(p.plan, c.table)
				require.NotEmpty(t, nodes, "%s, %s: a read of %s", c.name, p.which, c.table)
				for _, n := range nodes {
					fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", c.name, p.which, way, n)
				}
			}
		}
		t.Logf("SURVEY %s:\n%s", way, b.String())
	})
}

// scanNodes is, for each node of plan that reads table, a line: the node
// (its access path), the rows it read (rows × loops, or never executed)
// and the rows its filter removed.
func scanNodes(plan, table string) []string {
	lines := strings.Split(plan, "\n")
	var out []string
	for i, l := range lines {
		if !strings.Contains(l, " on "+table+" ") || !strings.Contains(l, "Scan") {
			continue
		}
		node := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "->"))
		node, _, _ = strings.Cut(node, "  (cost")
		read := "never executed"
		if m := planRowsRe.FindStringSubmatch(l); m != nil {
			read = m[1] + " × " + m[2]
		}
		removed, cond := "0", ""
		for _, n := range lines[i+1 : min(i+8, len(lines))] {
			if strings.Contains(n, "->") {
				break
			}
			n = strings.TrimSpace(n)
			if m := removedByFilter.FindStringSubmatch(n); m != nil {
				removed = m[1]
			}
			if cond == "" && (strings.HasPrefix(n, "Index Cond:") || strings.HasPrefix(n, "Recheck Cond:")) {
				cond = n
			}
		}
		out = append(out, fmt.Sprintf("%s (%s) | %s | %s", node, cond, read, removed))
	}
	return out
}

// watchedSession is a session, "watched", whose exposed root's replies an
// actor-target binding delivers to a listener of the session (a
// subscription), the root replying in 5 turns: a session whose commits
// run _deliver's read of the outbox.
func watchedSession(t *testing.T, s *postgres.CoordinationStore) {
	t.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	agent := func(id string, modules map[string]json.RawMessage) domain.Agent {
		return domain.Agent{ID: id, SessionID: "watched", DefinitionURN: "seed:" + id + ":1", Status: domain.AgentInitializing, State: []byte(`{}`),
			Modules: modules, MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	}
	root := agent("watched-root", map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)})
	listener := agent("watched-listener", nil)
	boot := func(a domain.Agent) domain.Message {
		return domain.Message{ID: a.ID + "-boot", SessionID: "watched", ToAgent: a.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}
	}
	b := domain.Binding{ID: "watched-sub", Session: "watched", Source: domain.BindingSource{Kind: domain.BindActor, Actor: root.ID}, Types: []string{"reply"},
		Target: domain.BindingTarget{Actor: listener.ID}, Made: domain.MadeByDefinition}
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: "watched", EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{root, listener}, []domain.Message{boot(root), boot(listener)}, []domain.Binding{b}))
	for range 5 {
		c, ok, err := s.ClaimAgent(ctx, root.ID, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		st := domain.Step{Recorded: []byte(`[]`), Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: []byte(`{}`)}}, Done: true}
		for _, m := range c.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		if c.Agent.Status == domain.AgentInitializing {
			st.Status = domain.AgentRunning
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
		require.NoError(t, s.ReleaseLease(ctx, root.ID, c.Agent.Epoch))
	}
}
