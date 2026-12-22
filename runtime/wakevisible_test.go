package runtime

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The wake path made visible (docs/2026-11-12-plan-wake-path.md W2): a node event for
// every work notice with what became of it, and each resident's phase on
// the reflection, in the words of docs/wake-path.md §3.1. Nothing here
// changes what the node does; each test reaches a state as the existing
// tests do and reads what the node says about it.

// heard is one notice as the notice hook reports it.
type heard struct{ agent, outcome, state string }

// noticeHarness is an activity harness whose notice hook reports every
// notice onNotice routed, after its event was counted.
func noticeHarness(t *testing.T, mod func(*Config)) (*harness, *recordingActivity, chan heard) {
	t.Helper()
	h, rec := newActivityHarness(t, mod)
	notices := make(chan heard, 64)
	h.node.hooks.notice = func(agentID, outcome, state string) { notices <- heard{agentID, outcome, state} }
	return h, rec, notices
}

// noticeFields is what a notice event for f's root carries, without its
// count and instants.
func noticeFields(f forest, outcome, state string) map[string]string {
	out := map[string]string{agentKey: f.root.ID, sessionKey: f.session.ID, domain.NodeFieldOutcome: outcome}
	if state != "" {
		out[domain.NodeFieldState] = state
	}
	return out
}

// withoutRun drops count, first and last from an event's fields.
func withoutRun(fields map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range fields {
		if k != domain.NodeFieldCount && k != domain.NodeFieldFirst && k != domain.NodeFieldLast {
			out[k] = v
		}
	}
	return out
}

func rfc(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// residentOf is the reflection's entry for agentID.
func residentOf(t *testing.T, n *Node, agentID string) domain.NodeResident {
	t.Helper()
	for _, r := range n.Reflection().Residents {
		if r.AgentID == agentID {
			return r
		}
	}
	t.Fatalf("%s is not resident: %+v", agentID, n.Reflection().Residents)
	return domain.NodeResident{}
}

// lingerWake lingers 300 ms on every batch of events and never merges mid
// turn, so a resident between turns can be caught asking.
const lingerWake = `{"debounce":"300ms","debounceInitial":"0ms","debounceAfterTurns":1,"mergeMidTurn":false,"maxSteps":25}`

// ---- the notice event, one outcome at a time --------------------------------

// A notice to a resident in a turn is buffered, not a wake: its event says
// the actor is resident and in its turn. The resident's reflection says so
// too.
func TestANoticeToAResidentInATurnSaysInTurn(t *testing.T) {
	h, rec, notices := noticeHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.start()
	h.post(f, "one", h.clock.Now())
	assert.Equal(t, heard{f.root.ID, domain.NoticeLingerStarted, ""}, recv(t, notices, "the first notice"))
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1, held")

	r := residentOf(t, h.node, f.root.ID)
	assert.Equal(t, domain.ResidentTurn, r.State, "the coarse state as before")
	assert.Equal(t, domain.ResidentPhaseInTurn, r.Phase)
	assert.Nil(t, r.Until)

	at := h.clock.Now()
	h.post(f, "two", at)
	assert.Equal(t, heard{f.root.ID, domain.NoticeResident, domain.ResidentPhaseInTurn}, recv(t, notices, "the notice during the turn"))
	h.node.flushCoalesced()

	got := rec.of(domain.NodeEventNotice)
	require.Len(t, got, 2)
	assert.Equal(t, noticeFields(f, domain.NoticeLingerStarted, ""), withoutRun(got[0].Fields))
	assert.Equal(t, map[string]string{agentKey: f.root.ID, sessionKey: f.session.ID, domain.NodeFieldOutcome: domain.NoticeResident,
		domain.NodeFieldState: domain.ResidentPhaseInTurn, domain.NodeFieldCount: "1", domain.NodeFieldFirst: rfc(at), domain.NodeFieldLast: rfc(at)}, got[1].Fields)
	assert.True(t, got[1].At.Equal(at), "a notice event is stamped with the last notice it counts")
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	close(call.Release)
	recv(t, h.turnEnds, "turn end")
}

// A notice to a resident in its idle hold wakes it: its event says idle
// hold, and is written before the claim the wake led to.
func TestANoticeToAnIdleResidentSaysIdleHold(t *testing.T) {
	h, rec, notices := noticeHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	idleResident(t, h, f)
	recv(t, notices, "the first notice")

	r := residentOf(t, h.node, f.root.ID)
	assert.Equal(t, domain.ResidentIdle, r.State)
	assert.Equal(t, domain.ResidentPhaseIdleHold, r.Phase)
	require.NotNil(t, r.Until)
	assert.True(t, r.Until.Equal(h.clock.Now().Add(3*time.Minute)), "until is the hold's end by the clock (4m scaled by 1 of 4): %v", r.Until)

	h.post(f, "two", h.clock.Now())
	assert.Equal(t, heard{f.root.ID, domain.NoticeResident, domain.ResidentPhaseIdleHold}, recv(t, notices, "the notice in the hold"))
	recv(t, h.beh.started, "Receive 2")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 2")

	got := rec.of(domain.NodeEventNotice)
	require.Len(t, got, 2)
	assert.Equal(t, noticeFields(f, domain.NoticeResident, domain.ResidentPhaseIdleHold), withoutRun(got[1].Fields))
	kinds := rec.kinds(domain.NodeEventPump)
	assert.Equal(t, []string{domain.NodeEventStart, domain.NodeEventNotice, domain.NodeEventClaim, domain.NodeEventTurnStart, domain.NodeEventTurnFinal,
		domain.NodeEventNotice, domain.NodeEventClaim, domain.NodeEventTurnStart, domain.NodeEventTurnFinal}, kinds,
		"each notice is written before the claim it led to")
}

// A resident the poll holds because its wake policy declined the batch is
// held by the policy, until its hold ends; a notice to it says so.
func TestANoticeToAResidentHeldByThePolicySaysHeldByPolicy(t *testing.T) {
	h, rec, notices := noticeHarness(t, nil)
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(`{"debounce":0,"debounceInitial":0,"debounceAfterTurns":1,"mergeMidTurn":true,"maxSteps":25,"batch":{"count":3,"within":"1h"}}`)})
	h.bootDirect(f)
	h.start()
	h.post(f, "one", h.clock.Now())
	assert.Equal(t, domain.NoticeLingerStarted, recv(t, notices, "the first notice").outcome)
	h.node.Kick()
	recv(t, h.idles, "held resident idles")

	r := residentOf(t, h.node, f.root.ID)
	assert.Equal(t, domain.ResidentHeld, r.State, "the coarse state as before")
	assert.Equal(t, domain.ResidentPhaseHeldByPolicy, r.Phase)
	require.NotNil(t, r.Until)
	assert.True(t, r.Until.Equal(h.clock.Now().Add(3*time.Minute)), "until: %v", r.Until)

	h.post(f, "two", h.clock.Now())
	assert.Equal(t, heard{f.root.ID, domain.NoticeResident, domain.ResidentPhaseHeldByPolicy}, recv(t, notices, "the notice to the held resident"))
	h.node.flushCoalesced()
	got := rec.of(domain.NodeEventNotice)
	require.Len(t, got, 2)
	assert.Equal(t, noticeFields(f, domain.NoticeResident, domain.ResidentPhaseHeldByPolicy), withoutRun(got[1].Fields))
}

// A resident on its way out through a hold of zero (docs/wake-path.md O)
// is still in the table: a notice reaches its wake, which nothing reads
// again. Its event says leaving, never that it woke anything.
func TestANoticeToAResidentOnItsWayOutSaysLeaving(t *testing.T) {
	h, rec, notices := noticeHarness(t, func(c *Config) { c.IdleHibernate = 0 })
	leaving, out := make(chan string, 4), make(chan struct{})
	h.node.hooks.leaving = func(agentID string) { leaving <- agentID; <-out }
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "one", h.clock.Now())
	recv(t, notices, "the first notice")
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	assert.Equal(t, f.root.ID, recv(t, leaving, "on its way out"))

	r := residentOf(t, h.node, f.root.ID)
	assert.Equal(t, domain.ResidentIdle, r.State, "the coarse state as before")
	assert.Equal(t, domain.ResidentPhaseLeaving, r.Phase)
	assert.Nil(t, r.Until)

	h.post(f, "two", h.clock.Now())
	assert.Equal(t, heard{f.root.ID, domain.NoticeResident, domain.ResidentPhaseLeaving}, recv(t, notices, "the notice on the way out"))
	close(out)
	recv(t, h.hibernates, "hibernated")

	got := rec.of(domain.NodeEventNotice)
	require.Len(t, got, 2)
	assert.Equal(t, noticeFields(f, domain.NoticeResident, domain.ResidentPhaseLeaving), withoutRun(got[1].Fields))
	// the notice was lost with the resident (W2): the poll takes the message
	h.node.Kick()
	recv(t, h.beh.started, "Receive 2, by the poll")
}

// A notice at a full node is deferred to the poll.
func TestANoticeAtAFullNodeSaysDeferredFull(t *testing.T) {
	h, rec, notices := noticeHarness(t, func(c *Config) { c.MaxResidents = 1 })
	f1, f2 := h.createForest(nil), h.createForest(nil)
	h.bootDirect(f1)
	h.bootDirect(f2)
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.start()
	h.post(f1, "one", h.clock.Now())
	recv(t, notices, "f1's notice")
	recv(t, h.beh.started, "Receive f1")
	call := recv(t, h.beh.steps, "step f1")

	h.post(f2, "two", h.clock.Now())
	assert.Equal(t, heard{f2.root.ID, domain.NoticeDeferredFull, ""}, recv(t, notices, "f2's notice"))
	h.node.flushCoalesced()
	got := rec.of(domain.NodeEventNotice)
	require.Len(t, got, 2)
	assert.Equal(t, noticeFields(f2, domain.NoticeDeferredFull, ""), withoutRun(got[1].Fields))
	close(call.Release)
	recv(t, h.turnEnds, "turn end f1")
}

// The first notice for an actor no one holds starts a linger toward a
// claim; one during the linger joins it. The reflection lists the actor as
// lingering meanwhile.
func TestNoticesStartAndJoinALinger(t *testing.T) {
	h, rec, notices := noticeHarness(t, nil)
	lingers := make(chan time.Duration, 8)
	h.node.hooks.linger = func(_ string, d time.Duration) { lingers <- d }
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(lingerWake)})
	h.bootDirect(f)
	h.start()

	h.joined(f, "p1", h.clock.Now())
	assert.Equal(t, heard{f.root.ID, domain.NoticeLingerStarted, ""}, recv(t, notices, "the first notice"))
	assert.Equal(t, 300*time.Millisecond, recv(t, lingers, "the linger"))
	assert.Equal(t, []string{f.root.ID}, h.node.Reflection().Lingering)
	assert.Empty(t, h.node.Reflection().Residents)

	h.joined(f, "p2", h.clock.Now())
	assert.Equal(t, heard{f.root.ID, domain.NoticeLingerJoined, ""}, recv(t, notices, "the second notice"))
	h.clock.Advance(300 * time.Millisecond)
	h.timers.Fire()
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	assert.Empty(t, h.node.Reflection().Lingering, "the linger is over")

	got := rec.of(domain.NodeEventNotice)
	require.Len(t, got, 2)
	assert.Equal(t, noticeFields(f, domain.NoticeLingerStarted, ""), withoutRun(got[0].Fields))
	assert.Equal(t, noticeFields(f, domain.NoticeLingerJoined, ""), withoutRun(got[1].Fields))
	assert.Equal(t, []string{domain.NodeEventStart, domain.NodeEventNotice, domain.NodeEventNotice, domain.NodeEventClaim}, rec.kinds(domain.NodeEventPump)[:4])
}

// ---- coalescing -------------------------------------------------------------

// Like notices in a row are one event with their count and the instants of
// the first and the last; another event between them splits the run, and
// the window reads in the order things happened.
func TestLikeNoticesInARowAreOneEvent(t *testing.T) {
	h, rec, notices := noticeHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.start()
	h.post(f, "go", h.clock.Now())
	recv(t, notices, "the first notice")
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1, held")

	first := h.clock.Now()
	for i := range 3 {
		if i > 0 {
			h.clock.Advance(time.Second)
		}
		h.post(f, "more", h.clock.Now())
		recv(t, notices, "a notice during the turn")
	}
	last := h.clock.Now()
	// two idle poll ticks ten seconds apart: one poll event between the runs
	h.node.Kick()
	h.clock.Advance(10 * time.Second)
	h.node.Kick()
	second := h.clock.Now()
	h.post(f, "again", second)
	h.post(f, "again", second)
	recv(t, notices, "after the poll")
	recv(t, notices, "after the poll")
	h.node.flushCoalesced()

	var tail []domain.NodeEvent
	rec.mu.Lock()
	for _, e := range rec.events {
		if e.Kind == domain.NodeEventNotice || e.Kind == domain.NodeEventPoll {
			tail = append(tail, e)
		}
	}
	rec.mu.Unlock()
	require.Len(t, tail, 4, "%+v", tail)
	assert.Equal(t, domain.NoticeLingerStarted, tail[0].Fields[domain.NodeFieldOutcome])
	assert.Equal(t, map[string]string{agentKey: f.root.ID, sessionKey: f.session.ID, domain.NodeFieldOutcome: domain.NoticeResident,
		domain.NodeFieldState: domain.ResidentPhaseInTurn, domain.NodeFieldCount: "3", domain.NodeFieldFirst: rfc(first), domain.NodeFieldLast: rfc(last)}, tail[1].Fields)
	assert.Equal(t, domain.NodeEventPoll, tail[2].Kind)
	assert.Equal(t, "2", tail[2].Fields[domain.NodeFieldIdleTicks])
	assert.Equal(t, domain.NodeEventNotice, tail[3].Kind)
	assert.Equal(t, "2", tail[3].Fields[domain.NodeFieldCount])
	assert.Equal(t, rfc(second), tail[3].Fields[domain.NodeFieldFirst])
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	close(call.Release)
	recv(t, h.turnEnds, "turn end")
}

// A run of like notices is written once it spans the coalescing bound of
// clock time, without waiting for another event.
func TestARunOfNoticesIsWrittenOnceItSpansTheBound(t *testing.T) {
	h, rec, notices := noticeHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.start()
	h.post(f, "go", h.clock.Now())
	recv(t, notices, "the first notice")
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1, held")

	h.post(f, "a", h.clock.Now())
	recv(t, notices, "a")
	assert.Len(t, rec.of(domain.NodeEventNotice), 1, "the run of one is not written yet")
	h.clock.Advance(idleFlushEvery)
	h.post(f, "b", h.clock.Now())
	recv(t, notices, "b")
	got := rec.of(domain.NodeEventNotice)
	require.Len(t, got, 2, "the run spans the bound: written")
	assert.Equal(t, "2", got[1].Fields[domain.NodeFieldCount])
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	close(call.Release)
	recv(t, h.turnEnds, "turn end")
}

// A run still counted when the node stops is written before node_stop.
func TestARunStillCountedIsWrittenAtTheStop(t *testing.T) {
	h, rec := newActivityHarness(t, nil)
	h.start()
	h.node.WakeResidents()
	assert.Equal(t, []string{domain.NodeEventStart}, rec.kinds(), "counted, not yet written")
	h.stop()
	assert.Equal(t, []string{domain.NodeEventStart, domain.NodeEventWakeResidents, domain.NodeEventStop}, rec.kinds())
	assert.Equal(t, "0", rec.of(domain.NodeEventWakeResidents)[0].Fields[domain.NodeFieldResidents])
}

// ---- the resident's phase on the reflection --------------------------------

// A resident between turns asks its wake policy (here lingering on what
// came during the turn before it re-claims): asking.
func TestTheReflectionSaysAsking(t *testing.T) {
	h, _, notices := noticeHarness(t, nil)
	lingers := make(chan time.Duration, 8)
	h.node.hooks.linger = func(_ string, d time.Duration) { lingers <- d }
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(lingerWake)})
	h.bootDirect(f)
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.start()
	h.joined(f, "p1", h.clock.Now())
	recv(t, notices, "the first notice")
	recv(t, lingers, "the notice's linger")
	h.clock.Advance(300 * time.Millisecond)
	h.timers.Fire()
	recv(t, h.beh.started, "Receive 1")
	call := recv(t, h.beh.steps, "step 1, held")
	h.joined(f, "p2", h.clock.Now())
	assert.Equal(t, domain.ResidentPhaseInTurn, recv(t, notices, "the notice in the turn").state)
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	close(call.Release)
	recv(t, h.turnEnds, "turn end 1")
	recv(t, lingers, "the resident lingers in place on p2")

	r := residentOf(t, h.node, f.root.ID)
	assert.Equal(t, domain.ResidentIdle, r.State, "the coarse state as before")
	assert.Equal(t, domain.ResidentPhaseAsking, r.Phase)
	assert.Nil(t, r.Until)

	h.clock.Advance(300 * time.Millisecond)
	h.timers.Fire()
	recv(t, h.beh.started, "Receive 2")
	recv(t, h.beh.steps, "step 2")
	recv(t, h.turnEnds, "turn end 2")
}

// A re-host waiting for the previous host of the actor on this node:
// waiting for the previous host.
func TestTheReflectionSaysWaitingForThePreviousHost(t *testing.T) {
	h := newHarness(t, nil)
	waiting := make(chan string, 4)
	h.node.hooks.waitingAlone = func(agentID string) { waiting <- agentID }
	f := h.createForest(nil)
	h.bootDirect(f)
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.start()
	h.post(f, "one", h.clock.Now())
	recv(t, h.beh.started, "Receive 1")
	call := recv(t, h.beh.steps, "step 1, stuck")
	h.clock.Advance(time.Minute)
	h.post(f, "two", h.clock.Now())
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	h.node.Kick()
	recv(t, waiting, "the re-host waits for the old turn")

	r := residentOf(t, h.node, f.root.ID)
	assert.Equal(t, domain.ResidentIdle, r.State, "the coarse state as before")
	assert.Equal(t, domain.ResidentPhaseWaiting, r.Phase)
	close(call.Release)
	recv(t, h.beh.started, "Receive on the re-hosted claim")
	recv(t, h.beh.steps, "step")
}

// A resident whose lease another node took is lost, whatever it was doing;
// its coarse state is unchanged, and a notice to it says lost.
func TestTheReflectionSaysLost(t *testing.T) {
	h, _, notices := noticeHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.start()
	h.post(f, "one", h.clock.Now())
	recv(t, notices, "the first notice")
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1, stuck")

	_, ok, err := h.coord.ClaimAgent(context.Background(), f.root.ID, nodeB, ttl, h.clock.Now().Add(time.Hour))
	require.NoError(t, err)
	require.True(t, ok)
	recv(t, call.Ctx.Done(), "the turn is cancelled: lost")

	r := residentOf(t, h.node, f.root.ID)
	assert.Equal(t, domain.ResidentTurn, r.State, "the coarse state as before: its turn has not returned")
	assert.Equal(t, domain.ResidentPhaseLost, r.Phase)

	h.post(f, "two", h.clock.Now())
	assert.Equal(t, heard{f.root.ID, domain.NoticeResident, domain.ResidentPhaseLost}, recv(t, notices, "the notice to the lost resident"))
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	close(call.Release)
	recv(t, h.turnEnds, "turn end")
}

// Between leaving the table and the release returning (docs/wake-path.md
// X) the actor is releasing. A notice then starts a linger, as it always
// has.
func TestTheReflectionSaysReleasing(t *testing.T) {
	h, _, notices := noticeHarness(t, func(c *Config) { c.IdleHibernate = 0 })
	unregistered, release := make(chan string, 4), make(chan struct{})
	h.node.hooks.unregistered = func(agentID string) { unregistered <- agentID; <-release }
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "one", h.clock.Now())
	recv(t, notices, "the first notice")
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	assert.Equal(t, f.root.ID, recv(t, unregistered, "out of the table, not yet released"))

	snap := h.node.Reflection()
	assert.Empty(t, snap.Residents)
	assert.Equal(t, []string{f.root.ID}, snap.Releasing)

	// the linger's turn is held in its step: with a hold of zero an ungated
	// turn ends at once and the actor is releasing a second time, which the
	// read after the first release could fall in
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "two", h.clock.Now())
	assert.Equal(t, heard{f.root.ID, domain.NoticeLingerStarted, ""}, recv(t, notices, "the notice in X"))
	assert.Equal(t, []string{f.root.ID}, h.node.Reflection().Releasing, "still releasing meanwhile")
	close(release)
	recv(t, h.hibernates, "hibernated")
	assert.Empty(t, h.node.Reflection().Releasing, "the release returned")
	recv(t, h.beh.started, "Receive 2, by the linger")
	call := recv(t, h.beh.steps, "the linger's turn, held in its step")
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	close(call.Release)
	recv(t, h.turnEnds, "the linger's turn ends")
}

// ---- wake_residents ---------------------------------------------------------

// The node's own wake of its residents is an event of its own with its
// cause: called from outside (a harness's clock), a poll tick while the
// work watch is lost, the watch back. It is never a notice.
func TestWakeResidentsSaysWhy(t *testing.T) {
	h, rec, states := watchHarness(t)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	idleResident(t, h, f)

	h.node.WakeResidents()
	h.node.WakeResidents()
	half := h.cfg.PollInterval / 2
	h.clock.Advance(half)
	h.coord.DropWatches()
	awaitStates(t, states, "work lost", "evict lost")
	h.clock.Advance(half)
	// dispatch finishes the tick's pass (its wake for the lost watch) before
	// the reopen is due: with both in their channels at once its select may
	// take the reopen first, and the tick then finds the watch back (no
	// watch_lost)
	require.Equal(t, 1, h.ticks.Fire(), "the poll tick alone: a wake for the lost watch")
	h.clock.Advance(half)
	h.ticks.Fire() // the reopen: a wake for the watch back
	awaitStates(t, states, "work restored", "evict restored")
	h.node.flushCoalesced()

	wakes := rec.of(domain.NodeEventWakeResidents)
	require.Len(t, wakes, 3, "%+v", wakes)
	for i, want := range []struct{ cause, count string }{{domain.WakeCauseAsked, "2"}, {domain.WakeCauseWatchLost, "1"}, {domain.WakeCauseWatchRestored, "1"}} {
		assert.Equal(t, want.cause, wakes[i].Fields[domain.NodeFieldCause], "wake %d", i)
		assert.Equal(t, want.count, wakes[i].Fields[domain.NodeFieldCount], "wake %d", i)
		assert.Equal(t, "1", wakes[i].Fields[domain.NodeFieldResidents], "wake %d: one resident told", i)
	}
	assert.Equal(t, rfc(t0), wakes[0].Fields[domain.NodeFieldFirst])
	notices := rec.of(domain.NodeEventNotice)
	require.Len(t, notices, 1, "only the post's notice: a wake of the residents is not one")
	assert.Equal(t, domain.NoticeLingerStarted, notices[0].Fields[domain.NodeFieldOutcome])
}

// flushingActivity is a recordingActivity that counts its Flush calls.
type flushingActivity struct {
	recordingActivity
	flushes int
}

func (f *flushingActivity) Flush() {
	f.mu.Lock()
	f.flushes++
	f.mu.Unlock()
}

// FlushEvents writes the run still counted, then has an activity that can
// wait for its writes do so: what a dump calls before it reads the windows.
func TestFlushEventsWritesTheRunAndFlushesTheActivity(t *testing.T) {
	act := &flushingActivity{}
	h := newHarnessDeps(t, nil, func(d *Deps) { d.Activity = act })
	h.start()
	h.node.WakeResidents()
	assert.Empty(t, act.of(domain.NodeEventWakeResidents), "counted, not yet written")
	h.node.FlushEvents()
	require.Len(t, act.of(domain.NodeEventWakeResidents), 1)
	act.mu.Lock()
	assert.Equal(t, 1, act.flushes)
	act.mu.Unlock()
}
