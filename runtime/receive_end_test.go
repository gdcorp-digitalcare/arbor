package runtime

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// How a turn ends when the behavior's Receive returns an error, by what
// stopped it (runTurn): a checkpoint inside Receive whose commit failed
// ends it as that failure says; one that reached a stop cuts it; the
// watchdog's abort ends it as the watchdog's; a shutdown ends it with
// nothing written when the epoch committed nothing. Only a failure of
// none of these is the behavior's crash.

// receiveFails is a behavior whose Receive returns an error: after a
// checkpoint (in, when its Recorded is set) whose error it returns, or
// after blocking until its context is done.
type receiveFails struct {
	in      domain.Step
	block   bool
	started chan struct{}
}

func (b *receiveFails) Receive(ctx context.Context, tc domain.Activation) (domain.Turn, error) {
	b.started <- struct{}{}
	if b.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return nil, tc.Checkpoint(ctx, b.in, domain.CheckpointOpts{Call: true})
}

func newReceiveFails() *receiveFails {
	return &receiveFails{started: make(chan struct{}, 4)}
}

// A checkpoint in Receive whose commit the store refuses for good, its
// error returned by Receive, parks as a refused commit does (commit_refused),
// not as a crash of the behavior.
func TestAReceiveWhoseCheckpointCommitIsRefusedParks(t *testing.T) {
	b := newReceiveFails()
	b.in = domain.Step{Recorded: raw(`[{"role":"tool"}]`)}
	h := newHarnessDeps(t, nil, func(d *Deps) { d.Behavior = b })
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.coord.FailNextCommit(domain.Conflict(domain.CodeStepOrder, "a step the store will not take (injected)").WithRetryable(false))
	h.post(f, "hi", h.clock.Now())
	recv(t, b.started, "Receive")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)
	a := h.agent(f.root.ID)
	st := h.steps(f.root.ID, a.Epoch)
	require.Len(t, st, 1)
	assert.Equal(t, "commit_refused", h.eventOf(st[0], domain.LedgerEventPark)["reason"])
}

// A checkpoint in Receive that reaches a stop, its refusal returned by
// Receive, cuts the turn: no crash marker, no failure counted.
func TestAReceiveCutByAStopIsNotACrash(t *testing.T) {
	b := newReceiveFails()
	b.in = domain.Step{Recorded: raw(`[{"role":"assistant"}]`), Meter: domain.Meter{domain.CounterCostMicros: 120}}
	h := newHarnessDeps(t, nil, func(d *Deps) { d.Behavior = b })
	f := h.createForestWith(forestOpts{caps: stopAt(100)})
	h.bootDirect(f)
	h.start()
	h.post(f, "go", h.clock.Now())
	recv(t, b.started, "Receive")
	assert.Equal(t, ended(domain.TurnEndStopped), recv(t, h.turnEnds, "turn end").Outcome)
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "the crossing checkpoint alone")
	assert.Empty(t, h.turnCrashedRows(f.session.ID), "no crash is recorded")
	assert.Equal(t, domain.AgentParked, h.agent(f.root.ID).Status)
}

// A Receive the watchdog aborts (it shows no activity for StallTimeout)
// ends as the watchdog's: under retry its marker says so.
func TestAReceiveTheWatchdogAbortsEndsAsTheWatchdogs(t *testing.T) {
	b := newReceiveFails()
	b.block = true
	h := newHarnessDeps(t, stallCfg, func(d *Deps) { d.Behavior = b })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "hi", h.clock.Now())
	recv(t, b.started, "Receive")
	h.clock.Advance(stall)
	h.timers.Fire()
	assert.Equal(t, ended(domain.TurnEndWatchdog), recv(t, h.turnEnds, "turn end").Outcome)
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "the watchdog's marker")
	p := h.crashOf(st[0])
	assert.Equal(t, domain.TurnEndWatchdog, p.Reason)
	assert.Equal(t, "stalled", p.Watchdog)
}

// A shutdown while Receive runs ends the turn shutdown and writes nothing:
// the epoch committed nothing, so there is nothing to resume, and no crash
// is recorded against the actor.
func TestAShutdownDuringReceiveWritesNothing(t *testing.T) {
	b := newReceiveFails()
	b.block = true
	h := newHarnessDeps(t, nil, func(d *Deps) { d.Behavior = b })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "hi", h.clock.Now())
	recv(t, b.started, "Receive")
	h.stop()
	assert.Equal(t, ended(domain.TurnEndShutdown), recv(t, h.turnEnds, "turn end").Outcome)
	assert.Empty(t, h.steps(f.root.ID, 2), "nothing written")
	assert.Empty(t, h.turnCrashedRows(f.session.ID))
}

// A shutdown while the first step runs ends the turn shutdown with nothing
// written either: a shutdown marker is owed only by an epoch that committed
// a step (TestShutdownEndsShutdownAndReleases), since only that one is
// resumed.
func TestAShutdownDuringTheFirstStepWritesNothing(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.block = true })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	h.stop()
	assert.Equal(t, ended(domain.TurnEndShutdown), recv(t, h.turnEnds, "turn end").Outcome)
	assert.Empty(t, h.steps(f.root.ID, 2), "no marker for an epoch that committed nothing")
	assert.Empty(t, h.turnCrashedRows(f.session.ID))
}

// lifetime.max_retries counts only the endings that are the agent's own
// (countsAsFailure): a resumed epoch whose marker says the node shut down
// is not held against it, so a claim at the bound still runs the behavior
// instead of parking.
func TestAShutdownMarkerIsNotCountedTowardMaxRetries(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(map[string]json.RawMessage{domain.ModuleLifetime: raw(`{"max":"1h","onCrash":"retry","maxRetries":1}`)})
	h.bootDirect(f)
	ctx := context.Background()
	h.post(f, "hi", h.clock.Now())
	// node-b's turn shut down after its first step: its marker says so
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB,
		Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{turnCrashed(domain.TurnCrashedPayload{
			Epoch: c.Agent.Epoch, Step: 1, Reason: domain.TurnEndShutdown, Recorded: domain.TurnCrashedMarked})}}}, h.clock.Now()))
	h.clock.Advance(ttl + time.Second)
	h.start()
	h.node.Kick()
	require.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome, "the behavior ran: the shutdown is not a failure")
	tc := recv(t, h.beh.started, "Receive")
	assert.Equal(t, 1, tc.Agent.FailedTurns, "the store counted the resume, at the bound")
	assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status, "not parked")
}
