package sqlite_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// The pump's backlog read of a session (StreamQuery{Session, Limit}:
// runtime/pump.go) is a read of each actor a stream can carry, each a
// seek of its rows yet to be given (outbox_unpumped_agent_pos_idx),
// whatever the session has delivered and whatever the other sessions
// hold, with no sort; the backward search for a row's prev seeks one
// actor's rows below it (outbox_agent_pos_idx); a heal's read of a stream
// after a position seeks an actor's rows after it. Before the
// two indexes (2026-11-13) the first two walked the outbox's primary key,
// every session's rows, from the read's position (docs/read-write.md §4.6).
func TestBacklogReadsSeekTheirRows(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	coordtest.SeedConversations(t, s, "other", 100, 3)
	coordtest.SeedConversations(t, s, "mine", 1, 3)
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)

	for _, c := range []struct {
		name, index string
		q           string
		args        []any
	}{
		{name: "the pump's backlog read", index: "outbox_unpumped_agent_pos_idx"},
		{name: "the backward search for a prev", index: "outbox_agent_pos_idx"},
		{name: "a heal's read of a stream", index: "outbox_agent_pos_idx"},
	} {
		switch c.name {
		case "the pump's backlog read":
			c.q, c.args = sqlite.StreamActorQuery(domain.StreamQuery{Session: "mine-s0", Limit: 500}, "mine-s0-root", 0)
		case "the backward search for a prev":
			c.q, c.args = sqlite.StreamPrevQuery("mine-s0-root", 1<<40, 0)
		default:
			c.q, c.args = sqlite.StreamActorQuery(domain.StreamQuery{Session: "mine-s0", Stream: "mine-s0-root", After: 5, Delivered: true, Limit: 100}, "mine-s0-root", 5)
		}
		t.Run(c.name, func(t *testing.T) {
			p := plan(t, s, c.q, c.args...)
			t.Logf("plan:\n%s", strings.Join(p, "\n"))
			assert.Contains(t, strings.Join(p, "\n"), c.index)
			for _, line := range p {
				assert.False(t, strings.HasPrefix(line, "SCAN"), "a scan: %q in\n%s", line, strings.Join(p, "\n"))
				assert.NotContains(t, line, "INTEGER PRIMARY KEY", "the outbox's key walked: %q in\n%s", line, strings.Join(p, "\n"))
				assert.NotContains(t, line, "TEMP B-TREE", "a sort: %q in\n%s", line, strings.Join(p, "\n"))
			}
		})
	}

	// the sweeper's read of every session's backlog: its plan, for the record
	q, args := sqlite.StreamBacklogQuery(domain.StreamQuery{OlderThan: coordtest.T0().Add(time.Hour), Limit: 500}, 0)
	t.Logf("the sweeper's read:\n%s", strings.Join(plan(t, s, q, args...), "\n"))
}

// The sweeper's read of every session's backlog (StreamQuery{OlderThan,
// Limit}: runtime/pump.go, Sweep) seeks only the rows a stream has yet to
// be given, in position order, by the partial index of them by position
// (outbox_unpumped_pos_idx), stopping at its limit: never a walk of the
// outbox's key, whose delivered rows, every session's, a walk would visit
// (docs/read-write.md §4.6, 2026-11-13: 1,000 rows visited to find nothing
// at 9,000 positions), and no sort. No ANALYZE: the store never runs one,
// so the statement names its index for a planner with no statistics. The
// delivered rows are other sessions' replies, delivered as the pump
// delivers them.
//
// Why two partial indexes over the same rows (this one and
// outbox_unpumped_agent_pos_idx, the pump's read of one session): the
// outage shape, thousands of rows undelivered and deliverable after the
// stream store was down. Served from the per-actor index this read must
// read and sort the whole backlog, bodies included, every tick under the
// store's mutex: at 50,000 rows the statement took 132 to 180 ms against
// 1.4 to 1.8 ms by position, and the store's read 197 to 254 ms and 73 MiB
// against about 48 ms and 1.5 MiB (docs/read-write.md §4.6). Do not merge
// them for tidiness.
func TestTheSweepersReadSeeksOnlyTheUndeliveredRows(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	deliveredSessions(t, s, "other", 100, 3, true)
	coordtest.SeedConversations(t, s, "mine", 1, 3) // a root no stream carries: its replies stay undelivered
	deliveredSessions(t, s, "late", 3, 2, false)    // rows a stream has yet to be given, in three sessions

	q, args := sqlite.StreamBacklogQuery(domain.StreamQuery{OlderThan: coordtest.T0().Add(time.Hour), Limit: 500}, 0)
	p := plan(t, s, q, args...)
	t.Logf("plan:\n%s", strings.Join(p, "\n"))
	// the outbox's alias is the view definition's, o (outboxReadSelect)
	assert.Contains(t, strings.Join(p, "\n"), "SEARCH o USING INDEX outbox_unpumped_pos_idx (pos>?)", "the rows a stream has yet to be given, sought by position")
	for _, line := range p {
		assert.NotContains(t, line, "INTEGER PRIMARY KEY", "the outbox's key walked: %q in\n%s", line, strings.Join(p, "\n"))
		assert.False(t, strings.HasPrefix(line, "SCAN"), "a scan: %q in\n%s", line, strings.Join(p, "\n"))
		assert.NotContains(t, line, "TEMP B-TREE", "a sort: %q in\n%s", line, strings.Join(p, "\n"))
	}

	// and what it returns is every session's backlog, the lowest positions
	// first, the same as a read with no age bound and no limit
	all, err := s.StreamBacklog(context.Background(), domain.StreamQuery{})
	require.NoError(t, err)
	got, err := s.StreamBacklog(context.Background(), domain.StreamQuery{OlderThan: coordtest.T0().Add(time.Hour), Limit: 500})
	require.NoError(t, err)
	assert.Equal(t, all, got)
	require.Greater(t, len(all), 2)
	two, err := s.StreamBacklog(context.Background(), domain.StreamQuery{OlderThan: coordtest.T0().Add(time.Hour), Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, all[:2], two, "a limit takes the lowest positions")
	rest, err := s.StreamBacklog(context.Background(), domain.StreamQuery{OlderThan: coordtest.T0().Add(time.Hour), After: two[1].Pos, Limit: 500})
	require.NoError(t, err)
	assert.Equal(t, all[2:], rest, "and a read after the last position pages on")
}

// deliveredSessions writes sessions sessions of an exposed root replying
// to the outside in each of turns turns, each reply delivered as the pump
// delivers it (StreamBacklog of the session, MarkDelivered) when deliver.
func deliveredSessions(t *testing.T, s *sqlite.Store, prefix string, sessions, turns int, deliver bool) {
	t.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	for i := range sessions {
		sid := fmt.Sprintf("%s-%d", prefix, i)
		root := domain.Agent{ID: sid + "-root", SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{root},
			[]domain.Message{{ID: sid + "-boot", SessionID: sid, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
		for range turns {
			c, ok, err := s.ClaimAgent(ctx, root.ID, "n", time.Hour, at)
			require.NoError(t, err)
			require.True(t, ok)
			st := domain.Step{Recorded: []byte(`[]`), Done: true, Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"a reply"}`)}}}
			for _, m := range c.Due {
				st.Consumed = append(st.Consumed, m.Seq)
			}
			if c.Agent.Status == domain.AgentInitializing {
				st.Status = domain.AgentRunning
			}
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
			require.NoError(t, s.ReleaseLease(ctx, root.ID, c.Agent.Epoch))
			if !deliver {
				continue
			}
			backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: sid})
			require.NoError(t, err)
			for _, e := range backlog {
				require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, at))
			}
		}
	}
}
