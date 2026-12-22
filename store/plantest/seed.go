package plantest

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The seeds the plan tests of both packages make their databases with.

// ChattySession is a session whose exposed root replied to the outside
// in each of turns turns, each reply delivered, and then wrote burst rows
// in one step (lines and, every tenth, a whisper to each of two
// participants), none delivered; it is how many rows the burst wrote.
func ChattySession(t *testing.T, s *postgres.CoordinationStore, id string, turns, burst int) int {
	t.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{root},
		[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
	commit := func(sends ...domain.Send) {
		c, ok, err := s.ClaimAgent(ctx, root.ID, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
		for _, m := range c.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		if c.Agent.Status == domain.AgentInitializing {
			st.Status = domain.AgentRunning
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
		require.NoError(t, s.ReleaseLease(ctx, root.ID, c.Agent.Epoch))
	}
	for range turns {
		commit(domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"a reply"}`)})
		backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: id})
		require.NoError(t, err)
		for _, e := range backlog {
			require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, at))
		}
	}
	if burst == 0 {
		return 0
	}
	var sends []domain.Send
	for i := 1; i <= burst; i++ {
		sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(fmt.Sprintf(`{"n":%d}`, i))})
		if i%10 == 0 {
			for _, p := range []string{"p1", "p2"} {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "whisper", Body: []byte(`{}`), For: domain.ForParticipant(p)})
			}
		}
	}
	commit(sends...)
	return len(sends)
}

// PumpSeed is, on a database on the server at adminURL, "mine", an exposed root with 20 replies, each delivered;
// then 120 sessions whose exposed root replied in each of 20 turns, each
// reply delivered, every tenth of them then writing 3 rows not yet
// delivered; then mine's 5 rows not yet delivered: 2,400 delivered rows of
// other sessions, all between mine's last delivered reply and its new
// rows, as for a session that waited while others wrote. Autovacuum is off
// on every table since before the seed (NewPlanPool), so the database has
// the size and the statistics the test gives it and no other; with a
// vacuum, the seed runs the test's own VACUUM of its tables after its
// session vacuum.after (mine the first, counted from 1).
func PumpSeed(t *testing.T, adminURL string, vacuum ...SeedVacuum) (*pgxpool.Pool, *postgres.CoordinationStore, int) {
	t.Helper()
	ctx := context.Background()
	pool := NewPlanPool(t, adminURL)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	ChattySession(t, s, "mine", 20, 0)
	for i := range 120 {
		burst := 0
		if i%10 == 0 {
			burst = 3
		}
		ChattySession(t, s, fmt.Sprintf("other-%d", i), 20, burst)
		for _, v := range vacuum {
			if i+2 == v.After {
				VacuumAt(t, pool, fmt.Sprintf("session %d of 121", v.After), v.Tables...)
			}
		}
	}
	var sends []domain.Send
	for i := 1; i <= 5; i++ {
		sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(fmt.Sprintf(`{"n":%d}`, i))})
	}
	commitAs(t, s, "mine-root", sends...)
	return pool, s, len(sends)
}

// commitAs is one claimed step of agent writing sends, its lease released.
func commitAs(t *testing.T, s *postgres.CoordinationStore, agent string, sends ...domain.Send) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, agent, "n", time.Hour, coordtest.T0())
	require.NoError(t, err)
	require.True(t, ok, "claim %s", agent)
	st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, coordtest.T0()))
	require.NoError(t, s.ReleaseLease(ctx, agent, c.Agent.Epoch))
}

// SeedVacuum is the test's own VACUUM of tables a seed runs after its
// session after (counted from 1); the zero value is none.
type SeedVacuum struct {
	After  int
	Tables []string
}

// ProbeVariant is one database a plan is probed on: a seed with the
// test's own VACUUM of some of its tables after a point, or none.
type ProbeVariant struct {
	Name   string
	Vacuum SeedVacuum
}

// ProbeVariants are the seeds a backlog read's plans are probed on: none,
// the test's own VACUUM of each table the reads read (SweepProbeTables())
// after session 91 of the seed, one at a time, and of all together.
func ProbeVariants() []ProbeVariant {
	out := []ProbeVariant{{Name: "no vacuum"}}
	for _, tb := range SweepProbeTables() {
		out = append(out, ProbeVariant{"VACUUM " + tb + " after session 91", SeedVacuum{After: 91, Tables: []string{tb}}})
	}
	return append(out, ProbeVariant{"VACUUM of every table it reads after session 91", SeedVacuum{After: 91, Tables: SweepProbeTables()}})
}
