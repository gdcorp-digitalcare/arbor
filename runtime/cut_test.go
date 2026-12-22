package runtime

import (
	"context"
	"errors"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A stop is a cut (docs/model.md §2.7): a behavior that carries on after the
// crossing checkpoint (it swallows the error and returns a step anyway) has
// none of it committed. The crossing commit is the turn's last: nothing else
// is written, the turn stays unfinished and the node lets go. The unpark
// that releases the agent is an ordinary claim that resumes the turn: the
// behavior runs with the cut turn on its ledger (domain.UnfinishedTurn) and
// the agent running, as a crashed turn resumes, and the resumed turn's
// first commit carries the unpark (consumed, parked -> running, its ledger
// event) with what the behavior recorded.
func TestAStopCutsTheTurnAndTheUnparkResumesIt(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{caps: stopAt(100)})
	h.bootDirect(f)
	h.start()
	crossed := false
	var checkpointErr error
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			if crossed {
				return nil
			}
			crossed = true
			// the error is swallowed: a Go behavior cannot be stopped from
			// carrying on, only from committing
			checkpointErr = tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"call","name":"unit"}]`), Meter: domain.Meter{domain.CounterCostMicros: 120}}, domain.CheckpointOpts{Call: true})
			_ = tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"note"}]`)})
			return nil
		}
	})
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[{"role":"after"}]`), State: raw(`{"after":true}`), Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"after the stop"}`)}}, Done: true},
		domain.Step{Recorded: raw(`[{"role":"resumed"}]`), State: raw(`{"resumed":true}`), Done: true},
	)
	seq := h.post(f, "go", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndStopped), recv(t, h.turnEnds, "turn end").Outcome)
	assert.True(t, domain.HasCode(checkpointErr, domain.CodeTurnFinal), "%v", checkpointErr)
	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 1, "the crossing commit is the turn's last")
	assert.JSONEq(t, `[{"role":"call","name":"unit"}]`, string(st[0].Entries), "the crossing call is committed")
	assert.False(t, st[0].Final, "the turn stays unfinished")
	assert.NotContains(t, string(h.agent(f.root.ID).State), "after", "nothing after the crossing is committed")
	held := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentParked, held.Status)
	assert.Empty(t, held.LeaseHolder, "the node let go")
	assert.Zero(t, held.FailedTurns)

	err := h.coord.SetCaps(context.Background(), f.session.ID, f.root.ID, stopAt(1000))
	require.NoError(t, err)
	unpark := h.unpark(f)
	// Two claimers, the unpark's notice and this Kick, and either may claim
	// first: whichever does, the other finds the actor leased or resident
	// and claims nothing (claimMu), and the resumed turn, which does not fail here, ends final. Both orders were forced
	// once (the Kick alone with DropWorkNotices, the notice alone with no
	// Kick): the same result.
	h.node.Kick()

	resumed := recv(t, h.beh.started, "the unpark's claim runs the behavior")
	assert.Equal(t, domain.AgentRunning, resumed.Agent.Status, "the behavior sees the agent back in service")
	cut, err := domain.UnfinishedTurn(context.Background(), resumed.Ledger, resumed.Agent.ID, resumed.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, cut, 1, "the behavior reads the cut turn from its ledger")
	assert.JSONEq(t, `[{"role":"call","name":"unit"}]`, string(cut[0].Entries))
	assert.Equal(t, []int64{seq}, cut[0].Processed, "with its batch")
	assert.Empty(t, resumed.Batch, "the unpark is never shown to the behavior")
	assert.Equal(t, 1, recv(t, h.beh.steps, "the resumed step").Step, "no step of its own for the unpark")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "resumed").Outcome)
	st = h.steps(f.root.ID, resumed.Agent.Epoch)
	require.Len(t, st, 1)
	assert.True(t, st[0].Final)
	assert.JSONEq(t, `[{"role":"resumed"}]`, string(st[0].Entries))
	assert.Equal(t, []int64{unpark}, st[0].Processed, "the resumed turn's first commit consumes the unpark")
	assert.Equal(t, []string{domain.LedgerEventUnpark}, h.sentTypes(st[0]), "and records it")
	back := h.agent(f.root.ID)
	assert.JSONEq(t, `{"resumed":true}`, string(back.State))
	assert.Equal(t, domain.AgentRunning, back.Status)
	assert.Zero(t, back.FailedTurns, "a cut is not a failure")
	assert.Empty(t, h.turnCrashedRows(f.session.ID), "nor a crash")
	assert.EqualValues(t, 120, back.Meter.Get(domain.CounterCostMicros), "the crossing call is counted once")
}

// A resumed turn a stop cut that crashes before it commits anything still
// carries the unpark with its crash marker: the agent is running again, so
// the next claim resumes the turn and counts the failure (a crash that
// recurs reaches lifetime.max_retries instead of looping on a parked agent).
func TestAResumedCutTurnThatCrashesCarriesTheUnparkWithItsMarker(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{caps: stopAt(100)})
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[{"role":"call"}]`), Meter: domain.Meter{domain.CounterCostMicros: 150}})
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndStopped), recv(t, h.turnEnds, "cut").Outcome)

	require.NoError(t, h.coord.SetCaps(context.Background(), f.session.ID, f.root.ID, stopAt(1000)))
	h.beh.set(func(b *fakeBehavior) { b.startFail = errors.New("boom on resume") })
	// The kick alone claims the unpark, once: were its notice to claim the
	// resumed turn first, the kick would find the crashed turn released and
	// unfinished and resume it again, while the behavior still fails.
	h.coord.DropWorkNotices(1)
	unpark := h.unpark(f)
	h.node.Kick()
	resumed := recv(t, h.beh.started, "the resumed turn")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "crashed").Outcome)
	st := h.steps(f.root.ID, resumed.Agent.Epoch)
	require.Len(t, st, 1, "the crash marker")
	assert.False(t, st[0].Final)
	assert.Equal(t, []int64{unpark}, st[0].Processed, "the marker consumes the unpark")
	assert.Equal(t, []string{domain.LedgerEventUnpark, domain.LedgerEventTurnCrashed}, h.sentTypes(st[0]))
	assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status)

	h.beh.set(func(b *fakeBehavior) { b.startFail = nil })
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[{"role":"done"}]`), Done: true})
	h.node.Kick()
	again := recv(t, h.beh.started, "resumed again")
	assert.Equal(t, 1, again.Agent.FailedTurns, "the crash is counted")
	cut, err := domain.UnfinishedTurn(context.Background(), again.Ledger, again.Agent.ID, again.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, cut, 2, "the whole turn: the crossing step and the marker")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "finished").Outcome)
	assert.Zero(t, h.agent(f.root.ID).FailedTurns)
}

// unpark posts f's root an unpark, as raising a cap leaves one.
func (h *harness) unpark(f forest) int64 {
	h.t.Helper()
	seq, _, err := h.coord.InsertMessage(context.Background(), domain.Message{ID: id("unpark"), SessionID: f.session.ID, ToAgent: f.root.ID,
		Kind: domain.KindUnpark, Payload: raw(`{"by":"cap","reason":"cap_reached"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()}, h.clock.Now())
	require.NoError(h.t, err)
	return seq
}

// A node that dies right after the crossing commit (its lease is never
// released, no other step is written) leaves exactly what a cut leaves: a
// parked actor with an unfinished turn. Past the dead node's lease nothing
// claims it, neither the poll (its unfinished turn is not work) nor a
// message to it, and its turn is not counted as a crash.
func TestANodeThatDiesAfterTheCrossingCommitLeavesTheActorHeld(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{caps: stopAt(100)})
	h.bootDirect(f)
	ctx := context.Background()
	seq := h.post(f, "go", h.clock.Now())
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB,
		Out: domain.Step{Recorded: raw(`[{"role":"call","name":"unit"}]`), Consumed: []int64{seq}, Meter: domain.Meter{domain.CounterCostMicros: 150}}}, h.clock.Now()))
	require.Equal(t, domain.AgentParked, h.agent(f.root.ID).Status)
	// nodeB dies here

	h.start()
	h.clock.Advance(3 * ttl)
	h.post(f, "more", h.clock.Now()) // a notice
	h.node.Kick()                    // and the poll
	h.stop()                         // every claim attempt has run

	assert.Empty(t, h.beh.started, "no turn: a parked actor's unfinished turn is not work")
	a := h.agent(f.root.ID)
	assert.Equal(t, c.Agent.Epoch, a.Epoch, "not claimed since the crossing commit")
	assert.Equal(t, domain.AgentParked, a.Status)
	assert.Zero(t, a.FailedTurns)
	st := h.steps(f.root.ID, c.Agent.Epoch)
	require.Len(t, st, 1)
	assert.False(t, st[0].Final, "the cut turn is still open")
}

// cutThenResume cuts f's root's turn at its stop (a crossing step of 150
// against a stop at 100), raises the stop and lets the unpark resume the
// turn with the behavior failing at its start with fail. It returns the
// unpark's seq and the resumed turn's activation.
func (h *harness) cutThenResume(f forest, fail error) (int64, domain.Activation) {
	h.t.Helper()
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[{"role":"call"}]`), Meter: domain.Meter{domain.CounterCostMicros: 150}})
	h.post(f, "go", h.clock.Now())
	recv(h.t, h.beh.started, "Receive")
	recv(h.t, h.beh.steps, "step 1")
	assert.Equal(h.t, ended(domain.TurnEndStopped), recv(h.t, h.turnEnds, "cut").Outcome)
	require.NoError(h.t, h.coord.SetCaps(context.Background(), f.session.ID, f.root.ID, stopAt(1000)))
	h.beh.set(func(b *fakeBehavior) { b.startFail = fail })
	h.coord.DropWorkNotices(1) // the kick alone claims the unpark, once (as above)
	unpark := h.unpark(f)
	h.node.Kick()
	return unpark, recv(h.t, h.beh.started, "the resumed turn")
}

// A resumed cut turn that crashes with a req.invalid error that is not
// retryable parks at once (docs/wake-path.md table T, e9): the park's step
// carries the unpark (consumed, its event before the park's), is the cut
// turn's final step, so the turn is closed under the park, not left open;
// the actor is parked invalid, nothing is due, and FailedTurns is zero.
func TestAResumedCutTurnThatCrashesInvalidParksAndClosesTheTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{caps: stopAt(100)})
	h.bootDirect(f)
	h.start()
	unpark, resumed := h.cutThenResume(f, domain.NoReceive("root"))
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "parked").Outcome)

	crossing := h.steps(f.root.ID, resumed.Agent.Epoch-1)
	require.Len(t, crossing, 1, "the cut epoch: the crossing step alone")
	assert.False(t, crossing[0].Final, "the crossing step left the turn open")
	st := h.steps(f.root.ID, resumed.Agent.Epoch)
	require.Len(t, st, 1, "the resumed epoch: the park's step alone, no marker")
	st = append(crossing, st...)
	assert.True(t, st[1].Final, "the park's step finishes the cut turn")
	assert.Equal(t, []int64{unpark}, st[1].Processed, "the park consumes the unpark")
	assert.Equal(t, []string{domain.LedgerEventUnpark, "error", domain.LedgerEventPark}, h.sentTypes(st[1]))
	cut, err := domain.UnfinishedTurn(context.Background(), resumed.Ledger, f.root.ID, resumed.Agent.Epoch+1) // as the next claim reads it
	require.NoError(t, err)
	assert.Empty(t, cut, "no turn is left open under the park")
	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentParked, a.Status)
	p, ok := h.parkRecord(f.root.ID)
	require.True(t, ok)
	assert.Equal(t, "invalid", p.Reason)
	assert.Empty(t, h.inbox(f.root.ID), "nothing due")
	assert.Zero(t, a.FailedTurns)
	assert.Empty(t, h.turnCrashedRows(f.session.ID), "no marker")
}

// A resumed cut turn that crashes once the session's pool is spent (the
// crossing step's 150 against a pool of 100) ends as the budget's: the
// final step carries and consumes the unpark, the crossing step is part of
// a finished turn, the actor is running, nothing is due, no marker is
// written, and FailedTurns is zero.
func TestAResumedCutTurnThatCrashesPastTheBudgetEndsTheTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{caps: stopAt(100), params: raw(`{"budget":{"session_micros":100}}`)})
	h.bootDirect(f)
	h.start()
	unpark, resumed := h.cutThenResume(f, errors.New("boom on resume"))
	assert.Equal(t, turnExit{Final: true, Reason: reasonBudgetExhausted}, recv(t, h.turnEnds, "the budget's end").Outcome)

	crossing := h.steps(f.root.ID, resumed.Agent.Epoch-1)
	require.Len(t, crossing, 1, "the cut epoch: the crossing step alone")
	assert.False(t, crossing[0].Final, "the crossing step left the turn open")
	st := h.steps(f.root.ID, resumed.Agent.Epoch)
	require.Len(t, st, 1, "the resumed epoch: the budget's step alone, no marker")
	st = append(crossing, st...)
	assert.True(t, st[1].Final, "the budget's step finishes the cut turn")
	assert.Equal(t, []int64{unpark}, st[1].Processed, "the budget's step consumes the unpark")
	assert.Equal(t, []string{domain.LedgerEventUnpark, "error", domain.LedgerEventBudgetDenied}, h.sentTypes(st[1]))
	cut, err := domain.UnfinishedTurn(context.Background(), resumed.Ledger, f.root.ID, resumed.Agent.Epoch+1) // as the next claim reads it
	require.NoError(t, err)
	assert.Empty(t, cut, "no turn is left open")
	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentRunning, a.Status, "back in service, not parked")
	assert.Empty(t, h.inbox(f.root.ID), "nothing due")
	assert.Zero(t, a.FailedTurns)
	assert.Empty(t, h.turnCrashedRows(f.session.ID), "no marker")
}
