package runtime

import (
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a turn does when the store refuses a commit, by why it refused
// (commitFailed, refusedForGood), and when the commit the turn ends with (a
// park, an unpark, a crash marker) is refused in its turn: the turn ends as
// that failure says, never as if the closing commit had landed.

// finalCommitOf matches the root's own final step, not a park.
func finalCommitOf(f forest) func(domain.StepCommit) bool {
	return func(c domain.StepCommit) bool {
		return c.AgentID == f.root.ID && c.Out.Done && c.Out.Status != domain.AgentParked
	}
}

// A commit failure the store may not repeat (internal: a deadlock victim)
// under onCrash park parks the agent with reason crash, consuming the batch.
func TestACommitFailureUnderOnCrashParkParks(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.coord.FailCommitWhen(finalCommitOf(f), errInjected)
	seq := h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)
	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentParked, a.Status)
	st := h.steps(f.root.ID, a.Epoch)
	require.Len(t, st, 1, "the park, not a crash marker")
	assert.True(t, st[0].Final)
	assert.Equal(t, "crash", h.eventOf(st[0], domain.LedgerEventPark)["reason"])
	assert.Equal(t, []int64{seq}, st[0].Processed)
}

// A conflict the store calls retryable is not a refusal for good: under
// onCrash retry the turn writes its crash marker and the batch waits for
// the retry; nothing parks.
func TestARetryableCommitConflictIsRetriedNotParked(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed()) // DefaultLifetime: onCrash retry
	h.bootDirect(f)
	h.start()
	h.coord.FailCommitWhen(finalCommitOf(f), domain.Conflict(domain.CodeStepOrder, "a racing writer (injected)").WithRetryable(true))
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "turn end").Outcome)
	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentRunning, a.Status, "not parked")
	st := h.steps(f.root.ID, a.Epoch)
	require.Len(t, st, 1)
	assert.False(t, st[0].Final)
	assert.Equal(t, domain.TurnEndCrash, h.crashOf(st[0]).Reason)
	assert.Empty(t, st[0].Processed)
}

// An invalid commit the store will refuse again (req.invalid, not
// retryable) parks at once under onCrash retry, as a non-retryable conflict
// does: a retry would run the behavior only to be refused again.
func TestAnInvalidCommitParksAtOnce(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.coord.FailCommitWhen(finalCommitOf(f), domain.Invalid("a send the store will not take (injected)"))
	seq := h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)
	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentParked, a.Status)
	st := h.steps(f.root.ID, a.Epoch)
	require.Len(t, st, 1)
	assert.Equal(t, "commit_refused", h.eventOf(st[0], domain.LedgerEventPark)["reason"])
	assert.Equal(t, []int64{seq}, st[0].Processed)
}

// A park whose own commit fails has not parked anything: the turn ends as
// the failure says (a crash), the agent is still running, and the message
// that met the failure is still due, for a later claim.
func TestAParkWhoseCommitFailsEndsAsACrash(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		return c.AgentID == f.root.ID && c.Out.Status == domain.AgentParked
	}, errInjected)
	seq := h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "turn end").Outcome, "not parked: the park did not land")
	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentRunning, a.Status)
	assert.Empty(t, h.steps(f.root.ID, a.Epoch), "nothing committed")
	assert.True(t, isPending(h.inbox(f.root.ID), seq), "the message is still due")
}

// An unpark whose commit fails leaves the agent parked and the unpark due:
// the turn ends as a crash, not as a final turn.
func TestAnUnparkWhoseCommitFailsLeavesTheAgentParked(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.parkRoot(f)
	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	h.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		return c.AgentID == f.root.ID && c.Out.Status == domain.AgentRunning
	}, errInjected)
	h.coord.DropWorkNotices(1) // the kick alone claims the unpark, once
	seq := h.unpark(f)
	h.node.Kick()
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "the unpark's turn").Outcome)
	assert.Equal(t, domain.AgentParked, h.agent(f.root.ID).Status)
	assert.True(t, isPending(h.inbox(f.root.ID), seq), "the unpark is still due")
	assert.Empty(t, h.events(f.session.ID, domain.LedgerEventUnpark))
}

// A crash marker the fence refuses (another node holds a newer epoch) ends
// the turn as stale: the node does not count it as its own crash, nor hand
// back a lease that is not its own.
func TestACrashMarkerTheFenceRefusesEndsTheTurnStale(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.coord.FailCommitWhen(func(c domain.StepCommit) bool {
		return c.AgentID == f.root.ID && slices.ContainsFunc(c.Out.Send, func(s domain.Send) bool { return s.Type == domain.LedgerEventTurnCrashed })
	}, domain.Conflict(domain.CodeStaleEpoch, "epoch 2 is stale; current is 3 (injected)"))
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndStale), recv(t, h.turnEnds, "turn end").Outcome)
	assert.Empty(t, h.steps(f.root.ID, 2))
}
