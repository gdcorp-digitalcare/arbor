package coordtest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// OpenTurnWalk walks sessions from seed through every writer of an actor's
// steps (commits final and not, crashes whose turns span epochs, forks at a
// write end, imports of a prefix, a kill and an archive), 120 moves, and
// calls check after each with the walk's clock: a store's own test of what
// it keeps beside the steps to answer the poll (docs/tasks.md K-30: the
// agents with an open turn) compares it there with the fact read off the
// steps and the poll's choice with the old one.
func OpenTurnWalk(t *testing.T, s domain.CoordinationStore, seed int64, check func(step int, now time.Time)) {
	t.Helper()
	w := &openTurnWalk{t: t, ctx: context.Background(), s: s, rnd: domain.SeededRandom(uint64(seed)),
		now: time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC), seed: seed}
	for i := range 4 {
		w.session(fmt.Sprintf("w%d-s%d", seed, i))
	}
	for step := 0; step < 120; step++ {
		w.move()
		check(step, w.now)
	}
}

type openTurnWalk struct {
	t        *testing.T
	ctx      context.Context
	s        domain.CoordinationStore
	rnd      domain.Random
	now      time.Time
	seed     int64
	sessions []string
	n        int
}

const openTurnTTL = time.Minute

func (w *openTurnWalk) session(id string) {
	t := w.t
	var agents []domain.Agent
	for k := range 3 {
		agents = append(agents, domain.Agent{ID: fmt.Sprintf("%s-r%d", id, k), SessionID: id, DefinitionURN: "seed:root:1",
			Status: domain.AgentRunning, State: []byte(`{}`), MaxLifetimeAt: w.now.Add(30 * 24 * time.Hour), CreatedAt: w.now})
	}
	require.NoError(t, w.s.CreateSession(w.ctx, domain.Session{ID: id, EntryAgent: agents[0].ID, Status: domain.SessionRunning, CreatedAt: w.now,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, agents, nil, nil))
	w.sessions = append(w.sessions, id)
}

func (w *openTurnWalk) live() []domain.Agent {
	var out []domain.Agent
	for _, sid := range w.sessions {
		ses, err := w.s.GetSession(w.ctx, sid)
		require.NoError(w.t, err)
		if ses.Status != domain.SessionRunning {
			continue
		}
		ags, err := w.s.ListAgents(w.ctx, sid)
		require.NoError(w.t, err)
		for _, a := range ags {
			if a.Status != domain.AgentClosed && a.Status != domain.AgentClosing {
				out = append(out, a)
			}
		}
	}
	return out
}

// move takes one step of the walk.
func (w *openTurnWalk) move() {
	t, ctx := w.t, w.ctx
	w.now = w.now.Add(time.Second)
	w.n++
	switch r := w.rnd.Intn(100); {
	case r < 55: // a turn of one, or a crash of one: some steps, final or not
		live := w.live()
		if len(live) == 0 {
			return
		}
		a := live[w.rnd.Intn(len(live))]
		if w.rnd.Intn(3) == 0 {
			_, _, err := w.s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("m%d", w.n), SessionID: a.SessionID, ToAgent: a.ID, Kind: domain.KindUserMsg,
				Payload: []byte(`{"text":"hi"}`), DeliverAt: w.now, CreatedAt: w.now}, w.now)
			require.NoError(t, err)
		}
		c, ok, err := w.s.ClaimAgent(ctx, a.ID, "n", openTurnTTL, w.now)
		require.NoError(t, err)
		if !ok {
			return
		}
		steps := 1 + w.rnd.Intn(3)
		final := w.rnd.Intn(2) == 0
		for k := 1; k <= steps; k++ {
			out := domain.Step{Recorded: []byte(`[]`), Done: final && k == steps}
			if k == 1 {
				for _, m := range c.Due {
					out.Consumed = append(out.Consumed, m.Seq)
				}
			}
			require.NoError(t, w.s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: k, Node: "n", Out: out}, w.now))
		}
		if final || w.rnd.Intn(2) == 0 {
			require.NoError(t, w.s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
		} else {
			w.now = w.now.Add(openTurnTTL) // a crash: the lease lapses with the turn open
		}
	case r < 70: // a fork at a write end
		sid := w.sessions[w.rnd.Intn(len(w.sessions))]
		ledger, err := w.s.LedgerSince(ctx, sid, 0, 0)
		require.NoError(t, err)
		var ends []int64
		for _, e := range ledger {
			if e.ForkPoint {
				ends = append(ends, e.Pos)
			}
		}
		if len(ends) == 0 {
			return
		}
		at := ends[w.rnd.Intn(len(ends))]
		newID := fmt.Sprintf("w%d-f%d", w.seed, w.n)
		cmd := domain.ForkCmd{From: sid, At: at, NewID: newID, AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "op-1"}
		ags, err := w.s.ListAgents(ctx, sid)
		require.NoError(t, err)
		for _, a := range ags {
			cmd.AgentIDs[a.ID] = fmt.Sprintf("%s-%s", newID, a.ID)
		}
		binds, err := w.s.ListBindings(ctx, sid)
		require.NoError(t, err)
		for k, b := range binds {
			cmd.BindingIDs[b.ID] = fmt.Sprintf("%s-b%d", newID, k)
		}
		_, err = w.s.ForkSession(ctx, cmd, w.now)
		require.NoError(t, err)
		w.sessions = append(w.sessions, newID)
	case r < 80: // an import of a prefix at a write end
		sid := w.sessions[w.rnd.Intn(len(w.sessions))]
		snap, err := domain.SessionSnapshotOf(ctx, w.s, domain.SnapshotQuery{SessionIDs: []string{sid}, Ledger: true, Outside: true, Bindings: true})
		require.NoError(t, err)
		if snap.Head == 0 {
			return
		}
		arc := domain.Archive{Session: snap.Session, Head: snap.Head, Actors: snap.Agents, Bindings: snap.Bindings, Entries: snap.Entries, Outside: snap.Outside}
		for _, ag := range snap.Agents {
			own, err := w.s.ActorLedger(ctx, sid, ag.ID, 0, 0, false)
			require.NoError(t, err)
			arc.Index = append(arc.Index, domain.IndexRowsOf(ag.ID, own)...)
		}
		var ends []int64
		for _, e := range snap.Entries {
			if e.ForkPoint {
				ends = append(ends, e.Pos)
			}
		}
		if len(ends) == 0 {
			return
		}
		prefix, err := arc.Prefix(ends[w.rnd.Intn(len(ends))])
		require.NoError(t, err)
		newID := fmt.Sprintf("w%d-i%d", w.seed, w.n)
		cmd := domain.ImportCmd{Archive: prefix, NewID: newID, AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "op-1"}
		for _, a := range prefix.Actors {
			cmd.AgentIDs[a.ID] = fmt.Sprintf("%s-%s", newID, a.ID)
		}
		for k, b := range prefix.Bindings {
			cmd.BindingIDs[b.ID] = fmt.Sprintf("%s-b%d", newID, k)
		}
		_, err = w.s.ImportSession(ctx, cmd, w.now)
		require.NoError(t, err)
		w.sessions = append(w.sessions, newID)
	case r < 88: // a kill of one session, open turns and all, then its archive
		var open []string
		for _, sid := range w.sessions {
			ses, err := w.s.GetSession(ctx, sid)
			require.NoError(t, err)
			if ses.Status == domain.SessionRunning {
				open = append(open, sid)
			}
		}
		if len(open) < 2 {
			return
		}
		sid := open[w.rnd.Intn(len(open))]
		ags, err := w.s.ListAgents(ctx, sid)
		require.NoError(t, err)
		for _, a := range ags {
			if a.ParentID == "" {
				_, err := w.s.KillSubtree(ctx, a.ID, w.now)
				require.NoError(t, err)
			}
		}
		ses, err := w.s.GetSession(ctx, sid)
		require.NoError(t, err)
		if ses.Status != domain.SessionClosed {
			return
		}
		if w.rnd.Intn(2) == 0 {
			snap, err := domain.SessionSnapshotOf(ctx, w.s, domain.SnapshotQuery{SessionIDs: []string{sid}})
			require.NoError(t, err)
			require.NoError(t, w.s.ArchiveSession(ctx, sid, domain.SessionArchive{Ref: "art-" + sid, Size: 1, Head: snap.Head, At: w.now,
				Outcome: &domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: "resolved"}}))
		}
	default: // time passes: every lease lapses
		w.now = w.now.Add(openTurnTTL)
	}
}
