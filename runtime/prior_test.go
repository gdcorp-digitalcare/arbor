package runtime

import (
	"context"
	"encoding/json"
	"strings"

	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Activation.Prior (K-60): the steps a resident committed at its epoch,
// handed to its next turn only when that turn's claim is the next epoch and
// every commit of the epoch before succeeded; otherwise none, and the
// behavior's history walks the ledger.

// priorTurn runs one turn of a reply to "hi" and starts the next, returning
// the two activations.
func priorTurns(t *testing.T, h *harness, f forest, between func()) (first, next domain.Activation) {
	t.Helper()
	h.beh.script(f.root.ID, reply("hello"))
	h.post(f, "hi", h.clock.Now())
	first = recv(t, h.beh.started, "the first turn")
	recv(t, h.turnEnds, "it ends")
	if between != nil {
		between()
	}
	h.beh.script(f.root.ID, reply("again"))
	h.post(f, "again", h.clock.Now())
	h.node.Kick()
	for {
		select {
		case next = <-h.beh.started:
			return first, next
		case <-h.turnEnds:
			// a turn the fault ended before the behavior ran: the next one
			// takes the message
			h.clock.Advance(ttl)
			h.node.Kick()
		}
	}
}

func TestATurnIsGivenTheStepsItsResidentCommittedAtTheEpochBefore(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	first, next := priorTurns(t, h, f, nil)
	require.Equal(t, first.Agent.Epoch+1, next.Agent.Epoch, "the resident's next claim")
	require.True(t, next.PriorGiven, "every commit of the epoch before succeeded and the claim is the next epoch")
	stored, err := h.coord.LoadSteps(h.ctx, f.root.ID, first.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, next.Prior, len(stored), "every step of the epoch")
	for i := range stored {
		g, s := next.Prior[i], stored[i]
		assert.Equal(t, s.Epoch, g.Epoch)
		assert.Equal(t, s.Step, g.Step)
		assert.Equal(t, s.Final, g.Final)
		assert.Equal(t, s.Processed, g.Processed)
		assert.Equal(t, s.Meter, g.Meter)
		assert.JSONEq(t, string(s.Entries), string(g.Entries))
		assert.Equal(t, len(s.Notes), len(g.Notes))
	}
	assert.False(t, first.PriorGiven, "the boot's epoch was committed by the fixture, not this resident")
}

// A final commit that applied with its reply lost: the resident cannot know
// what the store holds, so the next turn walks.
func TestACommitWhoseReplyWasLostGivesNoPrior(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.coord.FailCommitAfterApply(nil)
	_, next := priorTurns(t, h, f, func() { h.clock.Advance(ttl) })
	assert.False(t, next.PriorGiven, "the epoch before holds a commit whose reply was lost")
}

// A commit the store refused (chaos's refusal is the same error at the
// commit site): none is given.
func TestARefusedCommitGivesNoPrior(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.coord.FailNextCommit(domain.Unavailable("the store refused the step", nil))
	_, next := priorTurns(t, h, f, func() { h.clock.Advance(ttl) })
	assert.False(t, next.PriorGiven, "a commit of the epoch before failed")
}

// A claim that took an epoch and committed nothing (its turn failed before
// its first step): the turn after it is two epochs past the record, so it
// walks. Conservative by design: the record is of one epoch, the one before.
func TestAClaimThatCommittedNothingLeavesTheNextTurnToWalk(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	first, next := priorTurns(t, h, f, func() {
		// a claim of this node's own that runs no turn (a batch the wake
		// policy holds, a turn that ends before its first step): it takes an
		// epoch and commits nothing
		h.clock.Advance(3 * ttl)
		c, ok, err := h.coord.ClaimAgent(h.ctx, f.root.ID, h.node.cfg.NodeID, ttl, h.clock.Now())
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, h.coord.ReleaseLease(h.ctx, f.root.ID, c.Agent.Epoch))
	})
	require.GreaterOrEqual(t, next.Agent.Epoch, first.Agent.Epoch+2, "a claim came between")
	assert.False(t, next.PriorGiven, "the epoch before the claim's was not this resident's")
}

// The lease lost and the actor claimed again: whoever claimed it, the
// epoch moved past the record's next, or the resident went with the lease.
func TestALeaseLostAndClaimedAgainGivesNoPrior(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	first, next := priorTurns(t, h, f, func() {
		h.clock.Advance(3 * ttl) // the lease lapses
		c, ok, err := h.coord.ClaimAgent(h.ctx, f.root.ID, "node-other", ttl, h.clock.Now())
		require.NoError(t, err)
		require.True(t, ok, "another node claims the actor")
		require.NoError(t, h.coord.ReleaseLease(h.ctx, f.root.ID, c.Agent.Epoch))
	})
	assert.Greater(t, next.Agent.Epoch, first.Agent.Epoch+1)
	assert.False(t, next.PriorGiven)
}

// A record that is not the ledger's (here CheckPrior refusing it) is
// withheld: the turn walks.
func TestAPriorTheCheckRefusesIsWithheld(t *testing.T) {
	var seen int
	h := newHarnessDeps(t, nil, func(d *Deps) {
		d.CheckPrior = func(_ context.Context, given, stored []domain.TurnStep) error {
			seen++
			return domain.Internal("not the ledger's", nil)
		}
	})
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	_, next := priorTurns(t, h, f, nil)
	assert.Equal(t, 1, seen, "the check saw the prior")
	assert.False(t, next.PriorGiven, "withheld")
}

// What operators, participants and modules write between two turns (a
// steer, a call's answer, an unpark, a set_inbox: inbox messages; a
// schedule's firing, a module's failure, a refusal at the door: events) is
// no step row of the actor's, which is all the history reads: the prior
// stands, and the message reaches the next turn in its batch.
func TestWhatOthersWriteBetweenTwoTurnsLeavesThePriorAndReachesTheTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	var steer int64
	first, next := priorTurns(t, h, f, func() {
		require.NoError(t, h.coord.AppendEvents(h.ctx, f.session.ID, []domain.LedgerEvent{{AgentID: f.root.ID, Kind: domain.LedgerEventScheduleFired, Payload: []byte(`{}`)}}, h.clock.Now()))
		steer = h.post(f, "steer", h.clock.Now())
	})
	require.Equal(t, first.Agent.Epoch+1, next.Agent.Epoch)
	require.True(t, next.PriorGiven, "an event and a message are no step rows")
	stored, err := h.coord.LoadSteps(h.ctx, f.root.ID, first.Agent.Epoch)
	require.NoError(t, err)
	assert.Len(t, next.Prior, len(stored))
	var seqs []int64
	for _, m := range next.Batch {
		seqs = append(seqs, m.Seq)
	}
	assert.Contains(t, seqs, steer, "the message written between reaches the turn")
}

// A record past PriorBytes (a big read's text, a long tool result) is given
// up, so a resident never holds more than that between turns: the next turn
// walks.
func TestARecordPastItsBoundGivesNoPrior(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	big := reply("hello")
	text, err := json.Marshal([]domain.Item{domain.AssistantText(strings.Repeat("x", PriorBytes))})
	require.NoError(t, err)
	big.Recorded = text
	h.beh.script(f.root.ID, big)
	h.post(f, "hi", h.clock.Now())
	first := recv(t, h.beh.started, "the first turn")
	recv(t, h.turnEnds, "it ends")
	h.beh.script(f.root.ID, reply("again"))
	h.post(f, "again", h.clock.Now())
	h.node.Kick()
	next := recv(t, h.beh.started, "the next turn")
	require.Equal(t, first.Agent.Epoch+1, next.Agent.Epoch, "the resident's next claim")
	assert.False(t, next.PriorGiven, "the record was past its bound")
}
