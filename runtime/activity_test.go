package runtime

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// recordingActivity keeps every event the node emits, in order.
type recordingActivity struct {
	mu     sync.Mutex
	events []domain.NodeEvent
}

func (r *recordingActivity) Emit(_ context.Context, e domain.NodeEvent) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

// kinds lists the recorded kinds, leaving out the ones in skip.
func (r *recordingActivity) kinds(skip ...string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []string{}
	for _, e := range r.events {
		if !contains(skip, e.Kind) {
			out = append(out, e.Kind)
		}
	}
	return out
}

// of returns the recorded events of one kind.
func (r *recordingActivity) of(kind string) []domain.NodeEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []domain.NodeEvent
	for _, e := range r.events {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func newActivityHarness(t *testing.T, mod func(*Config)) (*harness, *recordingActivity) {
	t.Helper()
	rec := &recordingActivity{}
	h := newHarness(t, mod)
	h.node.d.Activity = rec
	return h, rec
}

var (
	agentKey   = string(telemetry.KeyAgentID)
	sessionKey = string(telemetry.KeySessionID)
	epochKey   = string(telemetry.KeyTurnEpoch)
)

// A poll tick that claims writes the poll (with the idle ticks before it
// folded in), then the claim, then the turn's start and end. Each carries
// the node, the clock's now, and facet-named fields.
func TestActivityPollThatClaimsThenTurn(t *testing.T) {
	h, rec := newActivityHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID, reply("hello"))
	h.post(f, "later", h.clock.Now().Add(time.Minute)) // a timer; no notice

	h.node.Kick() // nothing due: an idle tick, not an event
	assert.Empty(t, rec.of(domain.NodeEventPoll), "an idle tick is coalesced, not written")

	h.clock.Advance(time.Minute)
	h.node.Kick()
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")

	assert.Equal(t, []string{domain.NodeEventStart, domain.NodeEventPoll, domain.NodeEventClaim, domain.NodeEventTurnStart, domain.NodeEventTurnFinal},
		rec.kinds(domain.NodeEventPump))

	poll := rec.of(domain.NodeEventPoll)[0]
	assert.Equal(t, nodeA, poll.Node)
	assert.True(t, poll.At.Equal(t0.Add(time.Minute)), "at is the clock's now: %v", poll.At)
	assert.Equal(t, map[string]string{"due": "1", "claimed": "1", "skipped": "0", "held": "0", "idle_ticks": "1"}, poll.Fields)

	epoch := itoa(tc.Agent.Epoch)
	claim := rec.of(domain.NodeEventClaim)[0]
	assert.Equal(t, map[string]string{agentKey: f.root.ID, sessionKey: f.session.ID, epochKey: epoch, "due": "1"}, claim.Fields)
	assert.Equal(t, map[string]string{agentKey: f.root.ID, sessionKey: f.session.ID, epochKey: epoch}, rec.of(domain.NodeEventTurnStart)[0].Fields)
	assert.Equal(t, map[string]string{agentKey: f.root.ID, sessionKey: f.session.ID, epochKey: epoch, "steps": "1", "exit": "final"},
		rec.of(domain.NodeEventTurnFinal)[0].Fields)

	pump := rec.of(domain.NodeEventPump)
	require.NotEmpty(t, pump, "the reply's outbox rows were pumped")
	assert.Equal(t, map[string]string{agentKey: f.root.ID, sessionKey: f.session.ID, "events": "1"}, pump[0].Fields)
}

// Idle ticks are counted, not written: one poll event carries the count
// once the run spans 10 s of the clock.
func TestActivityIdleTicksCoalesce(t *testing.T) {
	h, rec := newActivityHarness(t, nil)
	h.start()

	h.node.Kick()
	h.node.Kick()
	h.node.Kick()
	assert.Empty(t, rec.of(domain.NodeEventPoll))
	h.clock.Advance(10 * time.Second)
	h.node.Kick()
	polls := rec.of(domain.NodeEventPoll)
	require.Len(t, polls, 1, "ten seconds of idle ticks become one event")
	assert.Equal(t, map[string]string{"idle_ticks": "4"}, polls[0].Fields)
	assert.True(t, polls[0].At.Equal(t0.Add(10*time.Second)))

	h.node.Sweep() // nothing to sweep: not an event
	assert.Empty(t, rec.of(domain.NodeEventSweep))
	assert.Len(t, rec.of(domain.NodeEventPoll), 1)
}

// A hibernation writes the idle ticks counted so far first, so the window
// reads in the order things happened. (No idle window here: the resident
// hibernates as soon as its turn ends.)
func TestActivityHibernateFlushesIdleTicks(t *testing.T) {
	h, rec := newActivityHarness(t, func(c *Config) { c.IdleHibernate = 0 })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()

	h.node.Kick()
	h.node.Kick()
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.hibernates, "hibernated")

	assert.Equal(t, []string{domain.NodeEventStart, domain.NodeEventNotice, domain.NodeEventClaim, domain.NodeEventTurnStart, domain.NodeEventTurnFinal,
		domain.NodeEventPoll, domain.NodeEventHibernate}, rec.kinds(), "the post's notice is written before the claim it led to")
	assert.Equal(t, map[string]string{"idle_ticks": "2"}, rec.of(domain.NodeEventPoll)[0].Fields)
	assert.Equal(t, "0s", rec.of(domain.NodeEventHibernate)[0].Fields["idle_for"])
}

// After the idle window the resident hibernates and says how long it held.
func TestActivityHibernateAfterTheIdleWindow(t *testing.T) {
	// A long lease keeps the clock jump from expiring it before the window ends.
	h, rec := newActivityHarness(t, func(c *Config) { c.LeaseTTL = time.Hour })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	recv(t, h.idles, "idle wait armed")
	h.clock.Advance(3 * time.Minute) // IdleHibernate 4m scaled by 1 of 4 residents
	h.timers.Fire()
	recv(t, h.hibernates, "hibernated")

	hib := rec.of(domain.NodeEventHibernate)
	require.Len(t, hib, 1)
	assert.Equal(t, map[string]string{agentKey: f.root.ID, sessionKey: f.session.ID, epochKey: itoa(tc.Agent.Epoch), "idle_for": "3m0s"}, hib[0].Fields)
}

// A claim the wake policy declines is held: the poll counts it and a held
// event says why.
func TestActivityHeldWhenThePolicyDeclines(t *testing.T) {
	h, rec := newActivityHarness(t, nil)
	// a wake batch of three: two reports are declined (the policy reads
	// the inbox and the wake config, never the agent's state)
	f := h.createForestWith(forestOpts{modules: map[string]json.RawMessage{domain.ModuleWake: raw(`{"batch":{"count":3}}`)}})
	h.bootDirect(f)
	h.start()

	h.report(f, "k1")
	h.report(f, "k2")
	h.node.Kick()
	require.Equal(t, 1, h.node.Residents(), "held")

	// the reports' notices race the Kick (they are read on the dispatcher's
	// goroutine), so they are left out of the order (wakevisible_test.go
	// covers them)
	assert.Equal(t, []string{domain.NodeEventStart, domain.NodeEventPoll, domain.NodeEventHeld}, rec.kinds(domain.NodeEventNotice))
	assert.Equal(t, map[string]string{"due": "2", "claimed": "0", "skipped": "0", "held": "1"}, rec.of(domain.NodeEventPoll)[0].Fields)
	held := rec.of(domain.NodeEventHeld)[0]
	assert.Equal(t, f.root.ID, held.Fields[agentKey])
	assert.Equal(t, "2", held.Fields["due"])
	assert.Equal(t, "policy", held.Fields["reason"])
}

// Run brackets everything with node_start and node_stop.
func TestActivityNodeStartAndStop(t *testing.T) {
	h, rec := newActivityHarness(t, nil)
	h.start()
	h.node.Kick()
	h.stop()
	assert.Equal(t, []string{domain.NodeEventStart, domain.NodeEventPoll, domain.NodeEventStop}, rec.kinds(),
		"the idle count is written before the stop")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
