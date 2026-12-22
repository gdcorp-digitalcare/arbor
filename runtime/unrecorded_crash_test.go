package runtime

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A store that takes the claim but refuses every commit of an actor, its
// crash marker's too, leaves nothing to count the crash by: the epoch
// committed nothing, so the next claim finds no open turn, and the store's
// backoff (domain.OpenTurnBackoff) never applies. The node keeps its own
// count instead: the resident keeps its lease and waits that backoff of the
// crashes it could not record (the first retry at once, then 5 s, then 10
// s), so the poll cannot claim it and the behavior (its model calls) runs
// once a wait, not once a poll; the actor's next commit clears the count.
func TestACrashItsMarkerCouldNotRecordWaitsTheBackoffOnTheNode(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	waits := make(chan time.Duration, 8)
	h.node.hooks.backingOff = func(agentID string, d time.Duration) {
		if agentID == f.root.ID {
			waits <- d
		}
	}
	h.bootDirect(f)
	h.start()
	var refusing atomic.Bool
	refusing.Store(true)
	for range 16 { // each fault is one shot: a turn spends two (its step, its marker)
		h.coord.FailCommitWhen(func(c domain.StepCommit) bool { return refusing.Load() && c.AgentID == f.root.ID }, errInjected)
	}
	h.post(f, "hello", h.clock.Now())

	first := recv(t, h.beh.started, "the first Receive")
	end := recv(t, h.turnEnds, "the first turn")
	assert.Equal(t, domain.TurnEndCrash, end.Outcome.Reason)
	assert.Empty(t, h.steps(f.root.ID, first.Agent.Epoch), "neither the step nor its marker was recorded")
	assert.Equal(t, time.Duration(0), recv(t, waits, "the first wait"), "the first retry is at once, as the store's")

	recv(t, h.beh.started, "the retry")
	recv(t, h.turnEnds, "the retry's turn")
	assert.Equal(t, 5*time.Second, recv(t, waits, "the second wait"))
	held := h.agent(f.root.ID)
	assert.Equal(t, nodeA, held.LeaseHolder, "the node keeps the lease through its wait")
	for range 4 {
		h.clock.Advance(time.Second)
		h.node.Kick() // a poll: it claims nothing
	}
	assert.Equal(t, held.Epoch, h.agent(f.root.ID).Epoch, "no poll claimed the actor while it waited")
	assert.Empty(t, h.beh.started, "and its behavior did not run")

	h.clock.Advance(time.Second)
	require.Positive(t, h.ticks.FireOthers(), "the wait is on the node's timers")
	recv(t, h.beh.started, "the turn after the wait")
	recv(t, h.turnEnds, "its turn")
	assert.Equal(t, 10*time.Second, recv(t, waits, "the third wait, doubled"))

	refusing.Store(false) // the store answers again
	h.clock.Advance(10 * time.Second)
	require.Positive(t, h.ticks.FireOthers())
	recv(t, h.beh.started, "the turn that commits")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "its turn").Outcome)

	refusing.Store(true)
	h.post(f, "again", h.clock.Now())
	recv(t, h.beh.started, "a new turn")
	recv(t, h.turnEnds, "refused again")
	assert.Equal(t, time.Duration(0), recv(t, waits, "the commit cleared the count: at once again"))
}

// A wait outlasts the lease (40 s here, the fifth crash in a row; a lease
// is 30 s): the node renews it as it does any held resident, so it never
// lapses into another node's claim, which would run the behavior there.
// And the node's stop ends the wait at once, the lease handed back.
func TestAWaitLongerThanTheLeaseKeepsItAndAStopEndsIt(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	waits := make(chan time.Duration, 8)
	h.node.hooks.backingOff = func(agentID string, d time.Duration) {
		if agentID == f.root.ID {
			waits <- d
		}
	}
	h.bootDirect(f)
	h.start()
	for range 16 {
		h.coord.FailCommitWhen(func(c domain.StepCommit) bool { return c.AgentID == f.root.ID }, errInjected)
	}
	h.post(f, "hello", h.clock.Now())
	for _, want := range []time.Duration{0, 5 * time.Second, 10 * time.Second, 20 * time.Second} {
		recv(t, h.beh.started, "a turn")
		recv(t, h.turnEnds, "its crash")
		require.Equal(t, want, recv(t, waits, "its wait"))
		if want > 0 {
			h.clock.Advance(want)
			require.Positive(t, h.ticks.FireOthers())
		}
	}
	recv(t, h.beh.started, "the fifth turn")
	recv(t, h.turnEnds, "its crash")
	require.Equal(t, 40*time.Second, recv(t, waits, "a wait longer than the lease"))

	for range 3 { // 30 s, the lease loop alone at each third of the TTL; then 9 s more: 39 s of the 40
		require.Positive(t, h.ticks.TickLoop(ttl/3, loopLeases), "a renewal tick")
	}
	h.clock.Advance(9 * time.Second)
	a := h.agent(f.root.ID)
	assert.Equal(t, nodeA, a.LeaseHolder)
	require.NotNil(t, a.LeaseExpiresAt)
	assert.True(t, a.LeaseExpiresAt.After(h.clock.Now()), "renewed: it runs past now, 39 s into a 30 s lease's wait")
	_, ok, err := h.store.ClaimAgent(h.ctx, f.root.ID, "node-b", ttl, h.clock.Now())
	require.NoError(t, err)
	assert.False(t, ok, "no other node claims it while it waits")
	assert.Empty(t, h.beh.started, "and the behavior did not run")

	h.stop() // the wait's timer never fired: the stop ended it
	assert.Empty(t, h.agent(f.root.ID).LeaseHolder, "the stop handed the lease back")
}
