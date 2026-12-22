package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A terminate is the actor's last message (docs/model.md §2.3, "Mid-turn
// merge"): a turn that is running when it arrives never takes it, by the
// runtime's merge between steps or by the behavior's own Drain, and takes
// nothing that arrived after it either: since defect pass P6 nothing lands
// after it, a post to a closing actor refused in the insert. The turn ends
// as it would have; the terminate stays due and is the next claim's, which
// finds the actor closing, hands the behavior the terminate, and closes the
// actor. Before, the merge handed the terminate to the running
// turn, whose behavior (the loop: "the host handles termination") let it
// go: the actor stayed closing with nothing due, and its session never
// closed.

func TestATerminateIsNeverMergedMidTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`)},
		domain.Step{Recorded: raw(`[]`), Done: true},
		domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true},
	)
	s1 := h.post(f, "one", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	ahead := h.post(f, "two", h.clock.Now()) // lands while step 1 runs, ahead of the terminate
	_, err := h.coord.TerminateSubtree(context.Background(), f.root.ID, h.clock.Now())
	require.NoError(t, err)
	require.Equal(t, domain.AgentClosing, h.agent(f.root.ID).Status)
	h.refusedPost(f, "three") // after the terminate
	close(c1.Release)

	c2 := recv(t, h.beh.steps, "step 2")
	require.Len(t, c2.Merged, 1, "the merge takes what came ahead of the terminate, nothing from it on")
	assert.Equal(t, ahead, c2.Merged[0].Seq)
	close(c2.Release)
	first := h.turnEndOf(f.root.ID, "the running turn ends")
	assert.Equal(t, exitFinal, first.Outcome)
	st := h.steps(f.root.ID, first.Epoch)
	require.Len(t, st, 2)
	assert.Equal(t, []int64{s1}, st[0].Processed)
	assert.Equal(t, []int64{ahead}, st[1].Processed)

	// the terminate is the next claim's: the actor closing, the terminate
	// in its batch and nothing after it
	tc := recv(t, h.beh.started, "the closing turn's Receive")
	assert.Equal(t, domain.AgentClosing, tc.Agent.Status)
	var kinds []domain.MessageKind
	var seqs []int64
	for _, m := range tc.Batch {
		kinds = append(kinds, m.Kind)
		seqs = append(seqs, m.Seq)
	}
	assert.Contains(t, kinds, domain.KindTerminate)
	assert.NotContains(t, kinds, domain.KindUserMsg, "the post after the terminate was refused: %v", seqs)
	close(recv(t, h.beh.steps, "the closing step").Release)
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the closing turn ends").Outcome)

	assert.Equal(t, domain.AgentClosed, h.agent(f.root.ID).Status)
	ses, err := h.coord.GetSession(context.Background(), f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, ses.Status, "the session closes with its last actor")
}

// The behavior's own Drain (what the loop calls before its next model
// call) never hands it a terminate either.
func TestTheBehaviorsDrainNeverTakesATerminate(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	drained := make(chan []domain.Message, 1)
	h.beh.set(func(b *fakeBehavior) {
		b.gated = true
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			if step == 1 && tc.Agent.Status == domain.AgentRunning {
				drained <- tc.Drain(ctx)
			}
			return nil
		}
	})
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`), Done: true},
		domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true},
	)
	h.post(f, "one", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	ahead := h.post(f, "two", h.clock.Now())
	_, err := h.coord.TerminateSubtree(context.Background(), f.root.ID, h.clock.Now())
	require.NoError(t, err)
	h.refusedPost(f, "three")
	close(c1.Release)

	got := recv(t, drained, "the behavior's drain")
	require.Len(t, got, 1, "the drain takes what came ahead of the terminate, nothing from it on: %v", got)
	assert.Equal(t, ahead, got[0].Seq)
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the running turn ends").Outcome)

	tc := recv(t, h.beh.started, "the closing turn's Receive")
	assert.Equal(t, domain.AgentClosing, tc.Agent.Status)
	close(recv(t, h.beh.steps, "the closing step").Release)
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the closing turn ends").Outcome)
	assert.Equal(t, domain.AgentClosed, h.agent(f.root.ID).Status)
}

// A terminate that lands while a turn resumed after a crash is running:
// the resumed turn finishes without it, and the next claim closes the
// actor, once.
func TestATerminateLandingInAResumedTurnClosesAfterIt(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	crashed := make(chan struct{})
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(_ context.Context, _ domain.Activation, step int) error {
			select {
			case <-crashed:
				return nil
			default:
			}
			if step == 2 {
				close(crashed)
				return errors.New("boom")
			}
			return nil
		}
	})
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`)}, // the first claim: step 1, then a crash in step 2
		domain.Step{Recorded: raw(`[]`)}, // the resumed claim: step 1, the terminate lands, step 2
		domain.Step{Recorded: raw(`[]`), Done: true},
		domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true},
	)
	h.post(f, "one", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.beh.steps, "step 2, which crashes")
	assert.Equal(t, ended(domain.TurnEndCrash), h.turnEndOf(f.root.ID, "the crash").Outcome)

	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.node.Kick()
	tc := recv(t, h.beh.started, "the resumed turn's Receive")
	require.NotEmpty(t, unfinishedOf(t, tc), "it resumes the crashed turn")
	c1 := recv(t, h.beh.steps, "the resumed step 1")
	_, err := h.coord.TerminateSubtree(context.Background(), f.root.ID, h.clock.Now())
	require.NoError(t, err)
	close(c1.Release)
	c2 := recv(t, h.beh.steps, "the resumed step 2")
	assert.Empty(t, c2.Merged, "the resumed turn takes no terminate")
	close(c2.Release)
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the resumed turn ends").Outcome)

	tc = recv(t, h.beh.started, "the closing turn's Receive")
	assert.Equal(t, domain.AgentClosing, tc.Agent.Status)
	close(recv(t, h.beh.steps, "the closing step").Release)
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the closing turn ends").Outcome)
	assert.Equal(t, domain.AgentClosed, h.agent(f.root.ID).Status)
	ses, err := h.coord.GetSession(context.Background(), f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, ses.Status)
}

// An unpark and a terminate due together on a parked actor: the terminate
// wins; one turn closes the actor (no unpark turn first), and the session
// closes.
func TestAnUnparkAndATerminateDueTogetherClose(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.parkRoot(f)
	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true})

	// "due together": the unpark's work notice is lost, so the running
	// node cannot claim the unpark alone before the terminate lands (it
	// did, on a slow runner, and an unpark turn ran first); the kick
	// claims both
	h.coord.DropWorkNotices(1)
	unpark := h.unpark(f)
	_, err := h.coord.TerminateSubtree(context.Background(), f.root.ID, h.clock.Now())
	require.NoError(t, err)
	h.node.Kick()
	tc := recv(t, h.beh.started, "the closing turn's Receive")
	assert.Equal(t, domain.AgentClosing, tc.Agent.Status)
	var kinds []domain.MessageKind
	for _, m := range tc.Batch {
		kinds = append(kinds, m.Kind)
		assert.NotEqual(t, unpark, m.Seq, "an unpark on an actor that is not parked is never shown to the behavior")
	}
	assert.Contains(t, kinds, domain.KindTerminate)
	recv(t, h.beh.steps, "the closing step")
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "closed").Outcome)
	assert.Equal(t, domain.AgentClosed, h.agent(f.root.ID).Status)
	assert.Empty(t, h.events(f.session.ID, domain.LedgerEventUnpark), "the terminate won: no unpark")
	assert.Empty(t, h.inbox(f.root.ID))
	ses, err := h.coord.GetSession(context.Background(), f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, ses.Status)
}

// A turn the session's terminate overtook spawns a child: the terminate
// reaches the child too (it is born closing, its terminate due with its
// boot), so it closes, and the session closes with it. Before, the child
// was born running in a closing session and kept it open until its
// lifetime ran out.
func TestASpawnAfterTheSessionsTerminateIsTerminatedToo(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	child := domain.Agent{
		ID: id("child"), SessionID: f.session.ID, ParentID: f.root.ID, DefinitionURN: "care:worker:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(zeroWake)}, State: raw(`{}`),
		MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0,
	}
	boot := domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: child.ID, FromAgent: f.root.ID,
		Kind: domain.KindBoot, Payload: raw(`{"task":"go"}`)}
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.SpawnSend(child, boot)}, Done: true})
	h.post(f, "spawn", h.clock.Now())
	recv(t, h.beh.started, "the root's Receive")
	c1 := recv(t, h.beh.steps, "the root's step")
	_, err := h.coord.TerminateSession(context.Background(), f.session.ID, h.clock.Now())
	require.NoError(t, err)
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true})
	h.beh.script(child.ID, domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true})
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	close(c1.Release)
	assert.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the root's turn").Outcome)

	// The child is born closing: read from what its first claim is handed,
	// not from its row between two turns (its closing turn may already have
	// run by then).
	var childTurn domain.Activation
	for range 2 {
		tc := recv(t, h.beh.started, "a closing turn")
		assert.Equal(t, domain.AgentClosing, tc.Agent.Status, "%s", tc.Agent.ID)
		if tc.Agent.ID == child.ID {
			childTurn = tc
		}
		recv(t, h.beh.steps, "its closing step")
	}
	require.Equal(t, child.ID, childTurn.Agent.ID, "the child ran a turn")
	assert.Equal(t, domain.AgentClosing, childTurn.Agent.Status, "the child is born closing")
	assert.Equal(t, int64(1), childTurn.Agent.Epoch, "its closing turn is its first claim")
	var kinds []domain.MessageKind
	for _, m := range childTurn.Batch {
		kinds = append(kinds, m.Kind)
	}
	assert.Contains(t, kinds, domain.KindTerminate, "its terminate is due with its boot")
	h.turnEndOf(f.root.ID, "the root closes")
	h.turnEndOf(child.ID, "the child closes")
	assert.Equal(t, domain.AgentClosed, h.agent(f.root.ID).Status)
	assert.Equal(t, domain.AgentClosed, h.agent(child.ID).Status)
	// its ledger: it never had a turn that was not the closing one
	own, err := h.coord.ActorLedger(context.Background(), f.session.ID, child.ID, 0, 0, false)
	require.NoError(t, err)
	var recorded int
	for _, e := range own {
		if e.Kind == domain.ActorRecorded {
			recorded++
			assert.Equal(t, childTurn.Agent.Epoch, e.Epoch, "every step of the child is its closing turn's")
		}
	}
	assert.Equal(t, 1, recorded, "the child committed one step, its closing step: %+v", own)
	assert.Equal(t, 1, h.agent(child.ID).TurnCount, "one turn, the closing one")
	ses, err := h.coord.GetSession(context.Background(), f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, ses.Status)
}

// A kill while a turn runs closes the actor at once: the turn's next
// commit is refused, nothing more runs, and the session closes.
func TestAKillMidTurnClosesOnce(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`)},
		domain.Step{Recorded: raw(`[]`), Done: true},
	)
	h.post(f, "one", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	_, err := h.coord.KillSubtree(context.Background(), f.root.ID, h.clock.Now())
	require.NoError(t, err)
	close(c1.Release)
	end := h.turnEndOf(f.root.ID, "the killed turn ends")
	assert.NotEqual(t, exitFinal, end.Outcome, "its commit was refused")
	h.node.Kick()
	h.stop()
	assert.Empty(t, h.beh.started, "nothing runs a closed actor")
	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentClosed, a.Status)
	assert.NotZero(t, a.ClosedPos)
	ses, err := h.coord.GetSession(context.Background(), f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, ses.Status)
}

// refusedPost posts text to f's root, closing: the insert refuses it
// (domain.ErrAgentClosing, defect pass P6).
func (h *harness) refusedPost(f forest, text string) {
	h.t.Helper()
	_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{
		ID: id("msg"), SessionID: f.session.ID, ToAgent: f.root.ID, Kind: domain.KindUserMsg,
		Payload: raw(`{"text":"` + text + `"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now(),
	}, h.clock.Now())
	require.True(h.t, domain.HasCode(err, domain.CodeAgentClosed), "a post to a closing actor is refused: %v", err)
}
