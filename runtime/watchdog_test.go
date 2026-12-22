package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
)

const (
	stall   = 2 * time.Minute
	longTTL = time.Hour // outlives every jump these tests make, so no renewal has to land mid-jump
)

// stallCfg makes stalls observable with one clock jump: the lease outlives
// the jump on its own and the watchdog samples at StallTimeout.
func stallCfg(c *Config) { c.StallTimeout = stall; c.LeaseTTL = longTTL }

// errorEvent decodes the payload of the single "error" outbox event on f's
// outbox stream.
func (h *harness) errorEvent(f forest) map[string]any {
	h.t.Helper()
	entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
	require.Len(h.t, entries, 1)
	require.Equal(h.t, "error", entries[0].Fields["kind"])
	var payload map[string]any
	require.NoError(h.t, json.Unmarshal([]byte(entries[0].Fields["payload"]), &payload))
	return payload
}

func parked() map[string]json.RawMessage {
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"park"}`)
	return mods
}

// ---- a stalled turn is cancelled and forgotten; its lease expires by TTL ---

func TestStallCancelsBlockedTurn(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.block = true })
	h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")

	h.clock.Advance(stall - time.Second)
	h.timers.Fire()
	select {
	case <-call.Ctx.Done():
		t.Fatal("cancelled before StallTimeout elapsed")
	default:
	}

	h.clock.Advance(time.Second)
	h.timers.Fire()
	recv(t, call.Ctx.Done(), "turn ctx cancelled by the watchdog")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndWatchdog), end.Outcome)
	assert.Equal(t, tc.Agent.Epoch, end.Epoch)
	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 1, "retry policy writes the end's marker, nothing else")
	assert.False(t, st[0].Final)
	assert.Empty(t, st[0].Processed, "nothing consumed: the batch is retried")
	assert.Equal(t, domain.TurnCrashedPayload{Epoch: tc.Agent.Epoch, Step: 1, Reason: domain.TurnEndWatchdog, Watchdog: "stalled", Policy: "retry", Recorded: domain.TurnCrashedMarked, Batch: batchSeqs(tc.Batch)}, h.crashOf(st[0]))
	a := h.agent(f.root.ID)
	assert.Equal(t, tc.Agent.Epoch, a.Epoch)
	assert.Equal(t, nodeA, a.LeaseHolder, "the lease is not released; it expires by TTL")
	assert.Equal(t, 0, h.node.Residents(), "the agent is forgotten: nothing renews its lease")
}

// ---- park after a stall: final commit with an error event ------------------

func TestStallParkCommitsErrorEvent(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.block = true })
	seq := h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	h.clock.Advance(stall)
	h.timers.Fire()
	recv(t, call.Ctx.Done(), "turn ctx cancelled")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitParked, end.Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	assert.True(t, st[0].Final)
	assert.Equal(t, []int64{seq}, st[0].Processed)
	assert.Equal(t, "stalled", h.eventOf(st[0], domain.LedgerEventPark)["reason"])

	payload := h.errorEvent(f)
	assert.Equal(t, "stalled", payload["reason"])
	assert.Equal(t, float64(1), payload["step"])
	assert.Empty(t, h.unpumped())
	assert.Equal(t, domain.AgentParked, h.agent(f.root.ID).Status, "the park sets the status")
	assert.Equal(t, f.root.ID, recv(t, h.hibernates, "a park is a final step: the parked agent hibernates at once"))
	assert.Empty(t, h.agent(f.root.ID).LeaseHolder, "the hibernation hands the lease back; the park holds the agent")
}

// ---- a stall sample is declined when activity landed after it --------------

func TestStallDeclinedWhenActivityLands(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(nil)
	h.bootDirect(f)

	var mu sync.Mutex
	var activity func()
	sampled := make(chan string, 4)
	h.node.hooks.stallSampled = func(agentID string) {
		mu.Lock()
		fn := activity
		mu.Unlock()
		if fn != nil {
			fn() // progress lands between the sample and the abort
		}
		sampled <- agentID
	}
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	require.NotNil(t, tc.Activity)
	mu.Lock()
	activity = tc.Activity
	mu.Unlock()
	call := recv(t, h.beh.steps, "step 1")

	h.clock.Advance(stall)
	h.ticks.Fire() // returns when the watchdog's pass is done: sampled, declined, re-armed
	assert.Equal(t, f.root.ID, recv(t, sampled, "watchdog sampled a stall"))
	assert.NoError(t, call.Ctx.Err(), "the abort was declined")
	// The turn continues and completes normally.
	close(call.Release)
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitFinal, end.Outcome)
	require.Len(t, h.steps(f.root.ID, 2), 1)
}

// ---- renewal skips a turn the watchdog aborted ------------------------------

func TestRenewSkipsAnAbortedTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start() // no timers are fired: renew runs only when called below
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeA, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	r := h.node.register(c, h.clock.Now()) // proven by the claim above, at the same reading
	act := newActivity(h.clock)
	h.node.mu.Lock()
	r.act, r.turn = act, true
	h.node.mu.Unlock()

	h.clock.Advance(ttl / 3)
	act.stamp()
	h.node.renew(ctx)
	renewed := h.agent(f.root.ID)
	require.NotNil(t, renewed.LeaseExpiresAt)
	assert.Equal(t, h.clock.Now().Add(ttl), *renewed.LeaseExpiresAt, "a live turn is renewed")

	require.True(t, act.force(reasonTurnDuration))
	h.clock.Advance(ttl / 3)
	h.node.renew(ctx)
	a := h.agent(f.root.ID)
	assert.Equal(t, *renewed.LeaseExpiresAt, *a.LeaseExpiresAt, "an aborted turn is not renewed")
	assert.Equal(t, nodeA, a.LeaseHolder, "and not released either")
}

// ---- after a stall another node reclaims once the lease expires -----------

func TestStallLeaseExpiresAndAnotherNodeReclaims(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.blockFrom = 2 })
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[{"step":1}]`)})
	claimedAt := h.clock.Now()
	h.post(f, "hi", claimedAt)

	tc := recv(t, h.beh.started, "Receive")
	epoch := tc.Agent.Epoch
	recv(t, h.beh.steps, "step 1")
	call := recv(t, h.beh.steps, "step 2")

	h.clock.Advance(stall)
	h.timers.Fire()
	recv(t, call.Ctx.Done(), "cancelled")
	end := recv(t, h.turnEnds, "turn end")
	require.Equal(t, ended(domain.TurnEndWatchdog), end.Outcome)
	a := h.agent(f.root.ID)
	assert.Equal(t, epoch, a.Epoch)
	assert.Equal(t, nodeA, a.LeaseHolder)
	// The turn's end freed our slot; nothing renews the lease.
	assert.Equal(t, f.root.ID, recv(t, h.unregistered, "unregistered"))
	assert.Equal(t, 0, h.node.Residents())

	// Past the TTL another node reclaims and resumes from step 1, then the
	// watchdog's marker. Node a is stopped first: the Fire above also fired
	// its poll tick, which the dispatcher may run only after the clock has
	// moved, and a poll that finds the lease expired reclaims the actor for
	// node a (as TestPollRehostsStalledAgentAfterTTL shows on purpose). It
	// holds no resident, so its stop releases nothing.
	h.stop()
	a = h.agent(f.root.ID)
	assert.Equal(t, nodeA, a.LeaseHolder, "the stop released nothing: the lease is left to its TTL")
	h.clock.Set(claimedAt.Add(longTTL + time.Second))
	c, ok, err := h.coord.ClaimAgent(context.Background(), f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok, "lease expired by TTL; node-b reclaims")
	assert.Equal(t, epoch+1, c.Agent.Epoch)
	require.Len(t, c.Resume, 2)
	assert.JSONEq(t, `[{"step":1}]`, string(c.Resume[0].Entries))
	assert.Equal(t, domain.TurnEndWatchdog, h.crashOf(c.Resume[1]).Reason)
	assert.Equal(t, nodeB, h.agent(f.root.ID).LeaseHolder)
}

// ---- a park after a stall is a final end: the parked agent hibernates -----

func TestAParkAfterAStallHibernates(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.block = true })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	h.clock.Advance(stall)
	h.timers.Fire()
	recv(t, call.Ctx.Done(), "cancelled")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)
	assert.Equal(t, f.root.ID, recv(t, h.hibernates, "hibernated: a parked agent is not held (domain.ParkHolds)"))
	assert.Equal(t, 0, h.node.Residents())
	assert.Empty(t, h.agent(f.root.ID).LeaseHolder, "the hibernation releases the lease")
}

// ---- the poll re-hosts a stalled agent once its lease has expired ---------

func TestPollRehostsStalledAgentAfterTTL(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.blockFrom = 2 })
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[{"step":1}]`)})
	claimedAt := h.clock.Now()
	h.post(f, "hi", claimedAt)
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	call := recv(t, h.beh.steps, "step 2")
	h.clock.Advance(stall)
	h.timers.Fire()
	recv(t, call.Ctx.Done(), "cancelled")
	recv(t, h.turnEnds, "turn end")

	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[{"step":1}]`)})
	h.clock.Set(claimedAt.Add(longTTL + time.Second))
	h.node.Kick() // the poll's ClaimDue finds the unfinished turn
	tc2 := recv(t, h.beh.started, "Receive after the lease expired")
	assert.Equal(t, tc.Agent.Epoch+1, tc2.Agent.Epoch)
	require.Len(t, unfinishedOf(t, tc2), 2, "resumes from the committed step and the watchdog's marker")
	assert.Equal(t, f.root.ID, recv(t, h.unregistered, "old residency ended"))
	assert.Equal(t, 1, h.node.Residents(), "the new residency holds the slot")
	recv(t, h.beh.steps, "step 1")
	call = recv(t, h.beh.steps, "step 2")
	assert.NoError(t, call.Ctx.Err())
}

// ---- the absolute turn budget trips regardless of activity ----------------

func TestMaxTurnDurationTrips(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.StallTimeout = time.Hour
		c.MaxTurnDuration = 15 * time.Minute
		c.LeaseTTL = longTTL
	})
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.block = true })
	h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	for range 14 { // busy every minute: never a stall
		h.clock.Advance(time.Minute)
		tc.Activity()
		h.timers.Fire()
	}
	assert.NoError(t, call.Ctx.Err())
	h.clock.Advance(time.Minute)
	h.timers.Fire()
	recv(t, call.Ctx.Done(), "cancelled by the budget")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitParked, end.Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	assert.Equal(t, "max_turn_duration", h.eventOf(st[0], domain.LedgerEventPark)["reason"])
	payload := h.errorEvent(f)
	assert.Equal(t, "max_turn_duration", payload["reason"])
	assert.Equal(t, float64(1), payload["step"])
}

// ---- deltas and commits stamp activity --------------------------------------

func TestDeltasAndCommitsStampActivity(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`)}, domain.Step{Recorded: raw(`[]`), Done: true})
	h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	h.clock.Advance(stall - time.Second)
	tc.Deltas.Delta(c1.Ctx, "tok") // a delta is activity
	h.ticks.Fire()
	h.clock.Advance(stall - time.Second)
	h.ticks.Fire()
	assert.NoError(t, c1.Ctx.Err(), "no stall: the delta reset the window")
	close(c1.Release) // the step commit is activity too

	c2 := recv(t, h.beh.steps, "step 2")
	h.clock.Advance(stall - time.Second)
	h.ticks.Fire()
	assert.NoError(t, c2.Ctx.Err(), "no stall: the commit reset the window")
	close(c2.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
}

// ---- session labels are facets on the turn span ----------------------------

func TestTurnSpanCarriesSessionLabelFacets(t *testing.T) {
	store := telemetry.NewStore(100)
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(store))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	h := newHarnessTraced(t, nil, tp.Tracer("test"))
	f := h.createForestWith(forestOpts{labels: map[string]string{"tier": "gold", "region": "eu"}})
	h.bootDirect(f)
	h.start()
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	require.NoError(t, tp.ForceFlush(context.Background()))

	turns := store.Spans(telemetry.Query{NamePrefix: "arbor.turn", Facet: telemetry.LabelKey("tier"), Value: "gold"})
	require.Len(t, turns, 1)
	assert.Equal(t, "arbor.turn", turns[0].Name)
	assert.Equal(t, "eu", turns[0].Attr(telemetry.LabelKey("region")))
	assert.Equal(t, f.session.ID, turns[0].Attr(telemetry.KeySessionID))
}

// ---- a finished turn is never aborted by a tick that raced its end --------

// watchdogRig is one turn's watchdog, driven directly: a stall is already
// due (the clock is past StallTimeout since the last activity) and the
// tick that observes it is ready in the channel.
type watchdogRig struct {
	t         *turnRun
	r         *resident
	logs      *bytes.Buffer
	cancelled bool
}

func newWatchdogRig() *watchdogRig {
	clock := memory.NewClock(t0)
	n := New(Config{NodeID: nodeA, StallTimeout: stall, LeaseTTL: longTTL}, Deps{
		Coord: memory.NewCoordinationStore(), Streams: memory.NewEphemeralStore(), Behavior: newFakeBehavior(),
		Clock: clock, Timers: NewFakeTimers(clock),
	})
	w := &watchdogRig{r: &resident{id: "agent-1"}, logs: &bytes.Buffer{}}
	w.t = &turnRun{n: n, log: slog.New(slog.NewTextHandler(w.logs, nil)), act: newActivity(clock)}
	clock.Advance(stall)
	return w
}

// run runs the watchdog to completion over ctx with one ready tick.
func (w *watchdogRig) run(ctx context.Context) {
	tick := make(chan time.Time, 1)
	tick <- w.t.n.d.Clock.Now()
	w.t.watchdog(ctx, w.r, func(error) { w.cancelled = true }, w.t.n.d.Clock.Now().Add(-stall), tick)
}

func (w *watchdogRig) assertNotAborted(t *testing.T) {
	t.Helper()
	assert.False(t, w.cancelled, "the watchdog does not cancel a finished turn")
	assert.Empty(t, w.t.act.reason(), "no abort reason is recorded: the lease keeps renewing")
	assert.NotContains(t, w.logs.String(), "turn aborted", "no abort is logged")
}

// The turn's context is already done when the tick arrives: both select
// cases are ready and Go picks one at random, so every run must decline.
func TestWatchdogTickRacingTurnEndDoesNotAbort(t *testing.T) {
	for i := range 200 {
		w := newWatchdogRig()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		w.run(ctx)
		w.assertNotAborted(t)
		if t.Failed() {
			t.Fatalf("aborted a finished turn on run %d", i)
		}
	}
}

// The turn has ended (its activity is finished) but its context is not yet
// cancelled: only the tick is ready, and the watchdog still must not abort.
func TestWatchdogDoesNotAbortFinishedTurn(t *testing.T) {
	w := newWatchdogRig()
	w.t.act.finish()
	w.run(context.Background())
	w.assertNotAborted(t)
}

// A finished turn also declines the absolute budget.
func TestWatchdogBudgetDoesNotAbortFinishedTurn(t *testing.T) {
	w := newWatchdogRig()
	w.t.n.cfg.MaxTurnDuration = stall
	w.t.act.finish()
	w.run(context.Background())
	w.assertNotAborted(t)
}

// ---- an ended turn's watchdog tick touches no later turn -------------------

// A turn's watchdog tick, armed at its start for StallTimeout, outlives a turn
// that ends sooner: the tick still fires then, but the watchdog's goroutine
// returned with the turn's context and nothing reads its channel, and that
// goroutine held only its own turn's activity record and cancel. So the
// actor's next turn, its step held in a call (a model call in flight) and
// begun a minute later, runs on past the old tick: not cancelled, not ended,
// the lease and the epoch as they were; and its own watchdog tick, at its own
// StallTimeout, is the one that would judge it.
func TestAnEndedTurnsWatchdogTickTouchesNoLaterTurn(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(nil)
	h.bootDirect(f)
	var mu sync.Mutex
	var watchdogs []<-chan time.Time
	seen := h.node.hooks.armed
	h.node.hooks.armed = func(loop string, ch <-chan time.Time) {
		seen(loop, ch)
		if loop == loopWatchdog {
			mu.Lock()
			watchdogs = append(watchdogs, ch)
			mu.Unlock()
		}
	}
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`), Done: true}, // the first turn: one step, ended at once
		domain.Step{Recorded: raw(`[]`), Done: true}, // the next: held until released
	)
	start := h.clock.Now()
	h.post(f, "one", start)
	recv(t, h.beh.started, "the first turn's Receive")
	close(recv(t, h.beh.steps, "the first turn's step").Release)
	first := recv(t, h.turnEnds, "the first turn's end")
	require.Equal(t, exitFinal, first.Outcome)
	mu.Lock()
	require.Len(t, watchdogs, 1, "the first turn armed one watchdog tick")
	old := watchdogs[0]
	mu.Unlock()
	// the first turn's watchdog goroutine has returned (its context ended
	// with the turn): until it has, it may still be in its select when the
	// old tick fires below, and read it
	h.ticks.AwaitGone(old)

	h.clock.Advance(time.Minute)
	h.post(f, "two", h.clock.Now())
	tc := recv(t, h.beh.started, "the next turn's Receive")
	held := recv(t, h.beh.steps, "the next turn's step, held")
	epoch := h.agent(f.root.ID).Epoch

	h.clock.Advance(stall - time.Minute) // the first turn's StallTimeout, from its start
	h.ticks.Fire()
	require.Len(t, old, 1, "the old tick fired, and nothing read it")
	assert.NoError(t, held.Ctx.Err(), "the next turn's held step is not cancelled")
	select {
	case e := <-h.turnEnds:
		t.Fatalf("a turn ended at the old tick: %+v", e)
	default:
	}
	a := h.agent(f.root.ID)
	assert.Equal(t, epoch, a.Epoch, "no other claim")
	assert.Equal(t, nodeA, a.LeaseHolder)
	assert.Equal(t, tc.Agent.Epoch, a.Epoch)

	close(held.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the next turn's end").Outcome, "and it ends as its own step said")
}
