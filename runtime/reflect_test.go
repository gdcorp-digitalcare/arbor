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

// fleet reads the fleet hash at the clock's now and decodes every node's
// reflection by id.
func (h *harness) fleet() map[string]domain.NodeReflection {
	h.t.Helper()
	all, err := h.eph.HashGetAll(context.Background(), domain.FleetKey(), h.clock.Now())
	require.NoError(h.t, err)
	out := map[string]domain.NodeReflection{}
	for id, raw := range all {
		var r domain.NodeReflection
		require.NoError(h.t, json.Unmarshal([]byte(raw), &r), "reflection of %s: %s", id, raw)
		out[id] = r
	}
	return out
}

// The node writes its reflection into the fleet hash when it starts and
// every ReflectInterval after: identity, version, host, and what it hosts
// (a resident in a turn, then idle). The hash's TTL is refreshed on every
// write, and a clean shutdown removes the node's field.
func TestNodeReflectsItselfIntoTheFleetHash(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.ReflectInterval = 2 * time.Second
		c.Version = domain.NodeVersion{Version: "v-test", Commit: "abc"}
		c.Hostname = "box-1"
	})
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()

	recv(t, h.reflections, "first reflection")
	fleet := h.fleet()
	require.Contains(t, fleet, nodeA)
	r := fleet[nodeA]
	assert.Equal(t, nodeA, r.ID)
	assert.True(t, r.Seen.Equal(t0), "seen is the clock's now: %v", r.Seen)
	assert.True(t, r.StartedAt.Equal(t0), "started_at is when Run began: %v", r.StartedAt)
	assert.Equal(t, domain.NodeVersion{Version: "v-test", Commit: "abc"}, r.Version)
	assert.Equal(t, "box-1", r.Hostname)
	assert.Empty(t, r.Residents)
	assert.Equal(t, 0, r.Claims)
	assert.Equal(t, 0, r.InFlight)
	assert.Equal(t, 0, r.Sessions)

	// A turn in flight: the resident is in state "turn".
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID, reply("hello"))
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	snap := h.node.Reflection()
	require.Len(t, snap.Residents, 1)
	assert.Equal(t, domain.NodeResident{AgentID: f.root.ID, SessionID: f.session.ID, DefinitionURN: "care:root:1", Epoch: tc.Agent.Epoch, State: domain.ResidentTurn, Phase: domain.ResidentPhaseInTurn}, snap.Residents[0])
	assert.Equal(t, 1, snap.Claims)
	assert.Equal(t, 1, snap.InFlight)
	assert.Equal(t, 1, snap.Sessions)

	// The turn ends; the resident holds its lease idle. The next tick writes
	// that into the hash.
	close(call.Release)
	recv(t, h.turnEnds, "turn end")
	recv(t, h.idles, "idle")
	h.clock.Advance(2 * time.Second)
	h.timers.Fire()
	recv(t, h.reflections, "second reflection")
	r = h.fleet()[nodeA]
	assert.True(t, r.Seen.Equal(t0.Add(2*time.Second)), "seen moves with the clock: %v", r.Seen)
	require.Len(t, r.Residents, 1)
	assert.Equal(t, domain.ResidentIdle, r.Residents[0].State)
	assert.Equal(t, tc.Agent.Epoch, r.Residents[0].Epoch)
	assert.Equal(t, 1, r.Claims)
	assert.Equal(t, 0, r.InFlight)
	assert.Equal(t, 1, r.Sessions)

	// The hash lives 10 intervals past the last write, no longer.
	all, err := h.eph.HashGetAll(context.Background(), domain.FleetKey(), h.clock.Now().Add(20*time.Second-time.Millisecond))
	require.NoError(t, err)
	assert.Contains(t, all, nodeA)
	all, err = h.eph.HashGetAll(context.Background(), domain.FleetKey(), h.clock.Now().Add(20*time.Second))
	require.NoError(t, err)
	assert.NotContains(t, all, nodeA, "the hash expires without a refresh")

	// A clean stop removes the node from the fleet.
	h.stop()
	assert.NotContains(t, h.fleet(), nodeA)
}

// A held claim (the wake policy declined the batch) reflects as "held".
func TestReflectionMarksHeldResidents(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.ReflectInterval = 2 * time.Second })
	// wake.batch.count 2: one due message is not enough for a turn, so the
	// poll's claim is held.
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(`{"debounce":0,"debounceInitial":0,"debounceAfterTurns":1,"mergeMidTurn":true,"maxSteps":25,"batch":{"count":2,"within":"1h"}}`)})
	h.bootDirect(f)
	h.start()
	recv(t, h.reflections, "first reflection")

	h.post(f, "one", h.clock.Now())
	h.node.Kick()
	recv(t, h.idles, "held resident idles")
	snap := h.node.Reflection()
	require.Len(t, snap.Residents, 1)
	assert.Equal(t, domain.ResidentHeld, snap.Residents[0].State)
	assert.Equal(t, 1, snap.Claims)
	assert.Equal(t, 0, snap.InFlight)
}

// ReflectInterval 0 disables the loop: nothing is ever written.
func TestReflectionDisabledWritesNothing(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.ReflectInterval = 0 })
	h.start()
	// the loop is started (and arms its first timer) before Ready, so
	// that it never armed one is certain here, not only after a tick
	assert.Zero(t, h.ticks.Armed(loopReflect), "no reflection loop: it never armed a timer")
	h.clock.Advance(time.Minute)
	h.ticks.Fire()
	assert.Empty(t, h.fleet())
	select {
	case <-h.reflections:
		t.Fatal("a disabled reflection loop wrote")
	default:
	}
}

// fleetSpy signals every write and removal of the fleet hash the node
// makes, with its outcome (the store's FailWhen fails them).
type fleetSpy struct {
	Fleet
	sets, dels chan error
}

func (s *fleetSpy) HashSet(ctx context.Context, key domain.Key, field, value string, ttl time.Duration, now time.Time) error {
	err := s.Fleet.HashSet(ctx, key, field, value, ttl, now)
	s.sets <- err
	return err
}

func (s *fleetSpy) HashDel(ctx context.Context, key domain.Key, field string, now time.Time) error {
	err := s.Fleet.HashDel(ctx, key, field, now)
	s.dels <- err
	return err
}

func newFleetHarness(t *testing.T) (*harness, *fleetSpy) {
	t.Helper()
	spy := &fleetSpy{sets: make(chan error, 16), dels: make(chan error, 16)}
	h := newHarnessDeps(t, func(c *Config) { c.ReflectInterval = 2 * time.Second }, func(d *Deps) {
		spy.Fleet = d.Fleet
		d.Fleet = spy
	})
	return h, spy
}

func isFleet(k domain.Key) bool { return k == domain.FleetKey() }

// Failure mode: the fleet hash's write failing (the ephemeral store's
// FailWhen on HashSet of the fleet key). The reflection is best effort:
// the node runs on, its turns untouched, and the next tick writes the
// reflection again.
func TestAFleetWriteThatFails(t *testing.T) {
	h, spy := newFleetHarness(t)
	h.eph.FailWhen("HashSet", isFleet, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	require.Error(t, recv(t, spy.sets, "the first reflection, failed"))
	assert.Empty(t, h.fleet(), "nothing reflected")

	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the turn runs as ever").Outcome)

	h.clock.Advance(2 * time.Second)
	h.timers.Fire()
	require.NoError(t, recv(t, spy.sets, "the next tick's reflection"))
	recv(t, h.reflections, "written")
	r, ok := h.fleet()[nodeA]
	require.True(t, ok, "the node is reflected again")
	assert.True(t, r.Seen.Equal(t0.Add(2*time.Second)), "%v", r.Seen)
}

// Failure mode: the fleet field's removal at shutdown failing (FailWhen on
// HashDel of the fleet key). The node stops as ever; its field stays until
// the hash's TTL (ten reflection intervals), as a crashed node's does.
func TestAFleetRemovalThatFails(t *testing.T) {
	h, spy := newFleetHarness(t)
	h.eph.FailWhen("HashDel", isFleet, nil)
	h.start()
	require.NoError(t, recv(t, spy.sets, "the first reflection"))
	recv(t, h.reflections, "written")

	h.stop()
	require.Error(t, recv(t, spy.dels, "the removal, failed"))
	assert.Contains(t, h.fleet(), nodeA, "the field stays")
	h.clock.Advance(10*2*time.Second + time.Second)
	assert.NotContains(t, h.fleet(), nodeA, "until the hash's TTL")
}

// The warnings the root hands the node (the development secret under
// managed identities, F2) ride on its reflection, so the fleet listing
// says so for every node that runs that way.
func TestReflectionCarriesTheNodesWarnings(t *testing.T) {
	w := domain.NodeWarning{Code: domain.WarningDevSecret, Reason: "anyone can forge a token"}
	h := newHarness(t, func(c *Config) { c.Warnings = []domain.NodeWarning{w} })
	h.start()
	seen := w
	seen.Since = t0 // first seen: the node's run raised it from its start
	assert.Equal(t, []domain.NodeWarning{seen}, h.node.Reflection().Warnings)
	none := newHarness(t, nil)
	none.start()
	assert.Empty(t, none.node.Reflection().Warnings)
}

// The node pings every store it was handed on its reflect tick, on the
// injected clock, and its reflection says per store whether it answered,
// since when that has been so, how many pings failed and the last
// failure (docs/2026-11-08-design-console-views.md §3, views/attention); the circuits the
// breaker's hook holds open ride along.
func TestReflectionProbesTheStores(t *testing.T) {
	down := false
	ping := func(context.Context) error {
		if down {
			return domain.Unavailable("ephemeral store: down", nil)
		}
		return nil
	}
	open := []domain.NodeCircuit{{Key: "openai/gpt", State: "open", Since: t0}}
	h := newHarnessDeps(t, func(c *Config) { c.ReflectInterval = 2 * time.Second }, func(d *Deps) {
		d.Probes = []StoreProbe{{Kind: domain.StoreCoordination, Backend: "memory", Ping: func(context.Context) error { return nil }},
			{Kind: domain.StoreEphemeral, Backend: "memory", Ping: ping}}
		d.Circuits = func() []domain.NodeCircuit { return open }
	})
	h.start()
	recv(t, h.reflections, "first reflection")
	r := h.fleet()[nodeA]
	assert.Equal(t, []domain.NodeStore{
		{Kind: domain.StoreCoordination, Backend: "memory", Reachable: true, Since: t0, CheckedAt: t0},
		{Kind: domain.StoreEphemeral, Backend: "memory", Reachable: true, Since: t0, CheckedAt: t0},
	}, r.Stores)
	assert.Equal(t, open, r.Circuits)

	down = true
	at := t0.Add(2 * time.Second)
	h.clock.Advance(2 * time.Second)
	h.timers.Fire()
	recv(t, h.reflections, "second reflection")
	got := h.node.Reflection().Stores
	assert.Equal(t, domain.NodeStore{Kind: domain.StoreEphemeral, Backend: "memory", Reachable: false, Since: at, Errors: 1, LastError: "unavailable: ephemeral store: down", CheckedAt: at}, got[1])
	assert.Equal(t, t0, got[0].Since, "the one that still answers keeps its since")

	h.clock.Advance(2 * time.Second)
	h.timers.Fire()
	recv(t, h.reflections, "third reflection")
	got = h.node.Reflection().Stores
	assert.Equal(t, at, got[1].Since, "still down: since the first failure")
	assert.EqualValues(t, 2, got[1].Errors)
}

// A store's address (where it is: host and database, never a credential)
// and the node's placer ride on its reflection as the root handed them.
func TestReflectionCarriesTheStoresAddressAndThePlacer(t *testing.T) {
	h := newHarnessDeps(t, func(c *Config) { c.ReflectInterval = 2 * time.Second; c.Placer = "by_app" }, func(d *Deps) {
		d.Probes = []StoreProbe{{Kind: domain.StoreCoordination, Backend: "postgres", Address: "db.internal:5432/arbor", Ping: func(context.Context) error { return nil }}}
	})
	h.start()
	recv(t, h.reflections, "first reflection")
	r := h.fleet()[nodeA]
	require.Len(t, r.Stores, 1)
	assert.Equal(t, "db.internal:5432/arbor", r.Stores[0].Address)
	assert.Equal(t, "by_app", r.Placer)
}

// The outside issuer's state rides on the reflection as the root reads it
// at each write (docs/2026-11-11-design-identity.md §8): its URL, the last good fetch
// of its key set, the last failure's class; none on a node with no issuer.
func TestTheReflectionCarriesTheOutsideIssuersState(t *testing.T) {
	st := domain.NodeIssuer{URL: "https://id.example.test/t/1", KeysFetchedAt: t0}
	h := newHarnessDeps(t, nil, func(d *Deps) {
		d.Issuer = func() *domain.NodeIssuer { s := st; return &s }
	})
	h.start()
	assert.Equal(t, &st, h.node.Reflection().Issuer)
	st.LastFailure = "key set: unreachable"
	assert.Equal(t, "key set: unreachable", h.node.Reflection().Issuer.LastFailure, "read at each reflection")

	none := newHarnessDeps(t, nil, nil)
	none.start()
	assert.Nil(t, none.node.Reflection().Issuer)
}

// Live warnings (Deps.LiveWarnings) are read into each reflection after
// the fixed ones, with their own since; read again at the next.
func TestTheReflectionCarriesLiveWarningsAfterTheFixedOnes(t *testing.T) {
	fixed := []domain.NodeWarning{{Code: domain.WarningDevSecret, Reason: "dev"}}
	failed := t0.Add(time.Minute)
	var live []domain.NodeWarning
	h := newHarnessDeps(t, func(c *Config) { c.Warnings = fixed }, func(d *Deps) {
		d.LiveWarnings = func() []domain.NodeWarning { return live }
	})
	h.start()
	assert.Equal(t, []domain.NodeWarning{{Code: domain.WarningDevSecret, Reason: "dev", Since: t0}}, h.node.Reflection().Warnings, "none live yet")
	live = []domain.NodeWarning{{Code: domain.WarningIdentityIssuer, Reason: "down", Since: failed}}
	assert.Equal(t, []domain.NodeWarning{
		{Code: domain.WarningDevSecret, Reason: "dev", Since: t0},
		{Code: domain.WarningIdentityIssuer, Reason: "down", Since: failed},
	}, h.node.Reflection().Warnings)
	live = nil
	assert.Len(t, h.node.Reflection().Warnings, 1, "gone at the next read")
}

// A nil LiveWarnings reflects exactly the fixed list.
func TestANilLiveWarningsReflectsTheFixedList(t *testing.T) {
	fixed := []domain.NodeWarning{{Code: domain.WarningDevSecret, Reason: "dev"}, {Code: domain.WarningCodingSandboxNone, Reason: "box"}}
	h := newHarnessDeps(t, func(c *Config) { c.Warnings = fixed }, nil)
	h.start()
	assert.Equal(t, []domain.NodeWarning{
		{Code: domain.WarningDevSecret, Reason: "dev", Since: t0},
		{Code: domain.WarningCodingSandboxNone, Reason: "box", Since: t0},
	}, h.node.Reflection().Warnings)
	none := newHarnessDeps(t, nil, nil)
	none.start()
	assert.Nil(t, none.node.Reflection().Warnings)
}

// Without Deps.ReflectTimers (every real node) the reflect loop arms on
// Deps.Timers beside the other three loops, and a tick of those timers
// reflects.
func TestTheReflectLoopArmsOnTheNodesTimersWithoutReflectTimers(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.ReflectInterval = 2 * time.Second })
	h.start()
	recv(t, h.reflections, "the start's reflection")
	assert.Equal(t, 1, h.ticks.Armed(loopReflect), "the loop armed its first tick")
	assert.Equal(t, 4, h.timers.Pending(), "the poll, the renewal, the sweep and the reflection, all on Deps.Timers")
	assert.Equal(t, 1, h.ticks.TickLoop(2*time.Second, loopReflect), "the reflection's timer on Deps.Timers")
	recv(t, h.reflections, "the tick's reflection")
}

// With Deps.ReflectTimers set the reflect loop arms (the first tick and
// every re-arm) on that source and never on Deps.Timers; the other loops
// stay on Deps.Timers, and a tick of those does not reflect.
func TestTheReflectLoopArmsOnReflectTimersWhenSet(t *testing.T) {
	var own *FakeTimers
	h := newHarnessDeps(t, func(c *Config) { c.ReflectInterval = 2 * time.Second }, func(d *Deps) {
		own = NewFakeTimers(d.Clock)
		d.ReflectTimers = own
	})
	h.start()
	recv(t, h.reflections, "the start's reflection")
	assert.Equal(t, 3, h.timers.Pending(), "Deps.Timers holds the poll, the renewal and the sweep only")
	assert.Equal(t, 1, own.Pending(), "the reflection's tick is on its own source")

	h.clock.Advance(time.Hour)
	h.ticks.Fire() // the three loops on Deps.Timers
	select {
	case <-h.reflections:
		t.Fatal("a tick of Deps.Timers reflected")
	default:
	}
	assert.Equal(t, 3, h.timers.Pending(), "the three re-armed on Deps.Timers")
	assert.Equal(t, 1, own.Fire(), "its own source's tick")
	recv(t, h.reflections, "the tick's reflection")
	assert.Equal(t, 1, own.Pending(), "the loop re-armed on its own source")
	assert.Equal(t, 3, h.timers.Pending(), "and never on Deps.Timers")
}

// observedTimers is a ReflectTimers source that also implements
// ReflectObserver.
type observedTimers struct {
	*FakeTimers
	told chan struct{}
}

func (o observedTimers) Reflected() { o.told <- struct{}{} }

// A ReflectTimers source that implements ReflectObserver is told once for the
// start's pass and once per tick, also when the store refuses the write; a
// source that does not (TestTheReflectLoopArmsOnReflectTimersWhenSet) works
// as before.
func TestTheReflectObserverIsToldOncePerPassWrittenOrNot(t *testing.T) {
	var own observedTimers
	h := newHarnessDeps(t, func(c *Config) { c.ReflectInterval = 2 * time.Second }, func(d *Deps) {
		own = observedTimers{NewFakeTimers(d.Clock), make(chan struct{}, 8)}
		d.ReflectTimers = own
	})
	h.start()
	recv(t, own.told, "told for the start's pass")
	h.clock.Advance(time.Hour)
	require.Equal(t, 1, own.Fire())
	recv(t, own.told, "told for the tick's pass")

	h.eph.FailNext("HashSet", nil)
	h.clock.Advance(time.Hour)
	require.Equal(t, 1, own.Fire())
	recv(t, own.told, "told for a pass whose write the store refused")
	assert.Empty(t, own.told, "once per pass")
}
