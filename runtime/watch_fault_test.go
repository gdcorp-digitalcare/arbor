package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Failure mode: the store's watches lost under a live node (a dropped
// LISTEN connection; the memory store's DropWatches). The node opens them
// again on its timers, backing off from the poll interval. Until they are
// back, and at the moment they are, notices may have been lost: the poll
// finds unleased work, and the residents re-read their inboxes on each
// poll tick while the work watch is down and once when it is back, so an
// idle resident's message waits one poll interval, not the idle hold.

// watchHarness is an activity harness whose watch hook reports
// "<watch> <state>" (lost, retry, restored).
func watchHarness(t *testing.T) (*harness, *recordingActivity, chan string) {
	t.Helper()
	h, rec := newActivityHarness(t, nil)
	states := make(chan string, 16)
	h.node.hooks.watch = func(name, state string) { states <- name + " " + state }
	return h, rec, states
}

// awaitStates receives the watch states want, in any order (the two
// watches are read on goroutines of their own).
func awaitStates(t *testing.T, states <-chan string, want ...string) {
	t.Helper()
	got := make([]string, 0, len(want))
	for range want {
		got = append(got, recv(t, states, "watch states "+join(want)))
	}
	assert.ElementsMatch(t, want, got)
}

func join(ss []string) string {
	out := ""
	for i, s := range ss {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

// idleResident runs one turn for f's root and leaves it holding its lease
// idle.
func idleResident(t *testing.T, h *harness, f forest) {
	t.Helper()
	h.post(f, "one", h.clock.Now())
	recv(t, h.beh.started, "Receive 1")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 1")
	recv(t, h.idles, "idle")
}

// An idle resident is not claimed by the poll (its lease is held), so with
// the work watch lost its message waited out the idle hold. Now it waits at
// most a poll interval: each poll tick of the outage has the residents
// re-read their inboxes, and so does the reopen, for what came between the
// last tick and the watch's return. Once the watch is back a notice reaches
// the resident with no timer fired at all. The loss and the return are
// node events.
func TestLostWatchAnIdleResidentIsReachedWithinAPollInterval(t *testing.T) {
	h, rec, states := watchHarness(t)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	idleResident(t, h, f)
	half := h.cfg.PollInterval / 2

	// Lost half-way to the next poll tick (t0+1s): the reopen is due at
	// t0+1.5s, the tick before it.
	h.clock.Advance(half)
	h.coord.DropWatches()
	awaitStates(t, states, "work lost", "evict lost")
	two := h.post(f, "two", h.clock.Now()) // its notice reaches nobody

	h.clock.Advance(half)
	h.timers.Fire() // the poll tick alone
	tc := recv(t, h.beh.started, "Receive 2, at the outage's poll tick")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, two, tc.Batch[0].Seq)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 2")
	recv(t, h.idles, "idle again")
	assert.Empty(t, rec.of(domain.NodeEventWatchRestored), "the reopen is not due yet")

	three := h.post(f, "three", h.clock.Now()) // after the tick: only the reopen finds it
	h.clock.Advance(half)
	h.timers.Fire() // the reopen alone; the next tick is at t0+2s
	tc = recv(t, h.beh.started, "Receive 3, at the reopen")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, three, tc.Batch[0].Seq)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 3")
	recv(t, h.idles, "idle again")
	awaitStates(t, states, "work restored", "evict restored")
	assert.Less(t, 3*half, h.cfg.IdleHibernate, "all of it well inside the idle hold")
	assert.Equal(t, 1, h.node.Residents())

	h.post(f, "four", h.clock.Now())
	tc = recv(t, h.beh.started, "Receive 4, by the reopened watch's notice")
	require.Len(t, tc.Batch, 1)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 4")

	lost := rec.of(domain.NodeEventWatchLost)
	require.Len(t, lost, 2)
	assert.ElementsMatch(t, []string{"work", "evict"}, []string{lost[0].Fields[domain.NodeFieldWatch], lost[1].Fields[domain.NodeFieldWatch]})
	back := rec.of(domain.NodeEventWatchRestored)
	require.Len(t, back, 2)
	for _, e := range back {
		assert.Equal(t, "1", e.Fields[domain.NodeFieldAttempts], "%+v", e)
	}
}

// An actor with no resident is found by the poll with the watch lost, as
// with a notice dropped: nothing regressed.
func TestLostWatchANonResidentIsFoundByThePoll(t *testing.T) {
	h, _, states := watchHarness(t)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.coord.DropWatches()
	awaitStates(t, states, "work lost", "evict lost")
	seq := h.post(f, "hi", h.clock.Now())
	assert.Equal(t, 0, h.node.Residents(), "no notice, no claim")

	h.clock.Advance(h.cfg.PollInterval)
	h.timers.Fire()
	tc := recv(t, h.beh.started, "the poll's claim starts the turn")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, seq, tc.Batch[0].Seq)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	awaitStates(t, states, "work restored", "evict restored")
}

// A reopen the store refuses is retried after a longer wait (the backoff
// doubles from the poll interval), not given up: the node recovers on a
// later attempt, and its notices reach an idle resident again.
func TestLostWatchAFailedReopenIsRetried(t *testing.T) {
	h, rec, states := watchHarness(t)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	idleResident(t, h, f)

	h.coord.FailNext("WatchWork", nil)
	h.coord.DropWatches()
	awaitStates(t, states, "work lost", "evict lost")

	h.clock.Advance(h.cfg.PollInterval)
	h.ticks.Fire()
	awaitStates(t, states, "work retry", "evict restored")

	// the poll tick first, finished (the handle waits for dispatch's pass),
	// then the reopen a nanosecond later: never both ready at once
	h.clock.Advance(2*h.cfg.PollInterval - time.Nanosecond)
	h.ticks.Fire()
	h.clock.Advance(time.Nanosecond)
	h.ticks.Fire()
	awaitStates(t, states, "work restored")

	h.post(f, "two", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive 2, by the reopened watch's notice")
	require.Len(t, tc.Batch, 1)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 2")

	var work []domain.NodeEvent
	for _, e := range rec.of(domain.NodeEventWatchRestored) {
		if e.Fields[domain.NodeFieldWatch] == "work" {
			work = append(work, e)
		}
	}
	require.Len(t, work, 1)
	assert.Equal(t, "2", work[0].Fields[domain.NodeFieldAttempts], "restored on the second attempt")
	assert.Len(t, rec.of(domain.NodeEventWatchLost), 2, "one loss per watch, however many attempts")
}

// The evict watch is reopened too: once it is back, another node taking a
// resident's agent is heard at once (an evict notice), not at the next
// renewal.
func TestLostEvictWatchIsReopened(t *testing.T) {
	h, rec, states := watchHarness(t)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	idleResident(t, h, f)

	h.coord.DropWatches()
	awaitStates(t, states, "work lost", "evict lost")
	h.clock.Advance(h.cfg.PollInterval)
	h.timers.Fire()
	awaitStates(t, states, "work restored", "evict restored")

	// Another node takes the agent as if its lease had lapsed (the store
	// reads the time it is given; the node's clock does not move, so no
	// renewal runs).
	_, ok, err := h.coord.ClaimAgent(context.Background(), f.root.ID, "node-b", ttl, h.clock.Now().Add(time.Hour))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, f.root.ID, recv(t, h.unregistered, "the evicted resident leaves"))
	assert.Equal(t, 0, h.node.Residents())
	assert.Len(t, rec.of(domain.NodeEventEvicted), 1)
}

// A node that stops closes its watches by its context: that is the
// ordinary end, never a loss.
func TestStoppingNodeLosesNoWatch(t *testing.T) {
	h, rec, _ := watchHarness(t)
	h.start()
	h.stop()
	assert.Empty(t, rec.of(domain.NodeEventWatchLost))
	assert.Equal(t, domain.NodeEventStop, rec.kinds()[len(rec.kinds())-1])
}

// A watch gone silent (the LISTEN connection half-open: open, hearing
// nothing, nobody told; the memory store's SilenceWatches) is noticed at the
// store's ping tick (PingWatches), which ends it as a lost connection does:
// the node sees both watches lost, reopens them on its timers, and a notice
// sent after the reopen wakes the actor with no timer fired.
func TestSilentWatchIsLostAtThePingAndReopened(t *testing.T) {
	h, rec, states := watchHarness(t)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	idleResident(t, h, f)

	h.coord.SilenceWatches()
	// Deaf and not told: no loss is seen, and a notice reaches nobody.
	h.post(f, "two", h.clock.Now())
	assert.Empty(t, rec.of(domain.NodeEventWatchLost), "a silent watch is not seen to be lost")

	h.coord.PingWatches() // the ping tick: the deaf watches fail it and end
	awaitStates(t, states, "work lost", "evict lost")

	h.clock.Advance(h.cfg.PollInterval)
	h.timers.Fire() // the poll tick finds the message the deaf watch missed; the reopen is due with it
	tc := recv(t, h.beh.started, "Receive 2, found after the loss")
	require.Len(t, tc.Batch, 1)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 2")
	recv(t, h.idles, "idle again")
	awaitStates(t, states, "work restored", "evict restored")

	h.post(f, "three", h.clock.Now())
	tc = recv(t, h.beh.started, "Receive 3, by the reopened watch's notice")
	require.Len(t, tc.Batch, 1)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 3")
	assert.Len(t, rec.of(domain.NodeEventWatchLost), 2, "one loss per watch")
}
