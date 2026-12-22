package scenarios_test

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	goruntime "runtime"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/usecase"
)

// A model call in flight is the turn's activity, and has a deadline of its
// own. A provider that says nothing until its whole answer is ready (a
// non-streamed call) is not a stalled turn: the watchdog (StallTimeout, 2
// minutes) leaves it, its lease is renewed through the call, and the model is
// called once. A call that runs past model.strategy.call_timeout fails
// unavailable.model_timeout and the turn is retried as for an unreachable
// model.
//
// Everything moves on the injected clock and the node's fake timers: the
// provider's calls are held and released by channels, the node's loops are
// fired by the test after the clock moves, and each wait is for a condition
// (a hang guard of 10s at most, never a pause).

// heldProvider holds its first call; a later one answers at once.
//
//	non-streamed  nothing reaches the node until release closes the gate (the
//	              response headers, and so EventStarted, come with the answer)
//	streamed      EventStarted at once and one delta per receive on tick, the
//	              last of six ends the call
//	never         the first call is held until its context ends
type heldProvider struct {
	mode  string // "silent", "streamed", "stall", "never"
	clock domain.Clock
	// streamed and stall: how many events the first call yields, one per
	// receive on tick, and their type (text deltas by default)
	ticks int
	kind  model.EventType
	// answer is the text of call n (default "answer of call n")
	answer func(n int) string

	mu      sync.Mutex
	calls   []heldCall
	started chan int      // the call's number, as each starts
	gate    chan struct{} // closed: the held (first) call is answered
	tick    chan struct{} // streamed: one delta per receive
}

type heldCall struct {
	n       int
	start   time.Time
	end     time.Time
	endedBy string // "answered", "cancelled"
}

func newHeld(mode string) *heldProvider {
	return &heldProvider{mode: mode, ticks: 6, kind: model.EventTextDelta, started: make(chan int, 16), gate: make(chan struct{}), tick: make(chan struct{})}
}

func (p *heldProvider) text(n int) string {
	if p.answer != nil {
		return p.answer(n)
	}
	return fmt.Sprintf("answer of call %d", n)
}

func (p *heldProvider) Name() string { return arbortest.ModelAPI }

func (p *heldProvider) Capabilities() model.Capabilities {
	return model.Capabilities{Tools: true, Streaming: true}
}

func (p *heldProvider) finish(i int, by string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls[i].end, p.calls[i].endedBy = p.clock.Now(), by
}

func (p *heldProvider) snapshot() []heldCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]heldCall(nil), p.calls...)
}

func (p *heldProvider) Generate(ctx context.Context, req model.Request) iter.Seq2[model.Event, error] {
	return func(yield func(model.Event, error) bool) {
		p.mu.Lock()
		i := len(p.calls)
		p.calls = append(p.calls, heldCall{n: i + 1, start: p.clock.Now()})
		p.mu.Unlock()
		p.started <- i + 1
		done := model.Event{Type: model.EventDone, Response: &model.Response{
			ID: fmt.Sprintf("held-%d", i+1), Model: req.Model, Finish: model.FinishStop,
			Output: []domain.Item{domain.AssistantText(p.text(i + 1))},
			Usage:  domain.Usage{Input: 10, Output: 5},
		}}
		if i > 0 { // a later call answers at once
			p.finish(i, "answered")
			yield(model.Event{Type: model.EventStarted}, nil)
			yield(done, nil)
			return
		}
		cancelled := func() {
			p.finish(i, "cancelled")
			yield(model.Event{}, ctx.Err())
		}
		switch p.mode {
		case "streamed", "stall":
			if !yield(model.Event{Type: model.EventStarted}, nil) {
				return
			}
			for range p.ticks {
				select {
				case <-ctx.Done():
					cancelled()
					return
				case <-p.tick:
				}
				if !yield(model.Event{Type: p.kind, Delta: "tok "}, nil) {
					return
				}
			}
			if p.mode == "stall" { // then nothing more, until the call is cut
				<-ctx.Done()
				cancelled()
				return
			}
		case "never":
			<-ctx.Done()
			cancelled()
			return
		default:
			select {
			case <-ctx.Done():
				cancelled()
				return
			case <-p.gate:
			}
			if !yield(model.Event{Type: model.EventStarted}, nil) {
				return
			}
		}
		p.finish(i, "answered")
		yield(done, nil)
	}
}

// heldNode is a node on fake timers whose model is a heldProvider, with the
// session's front agent asked a question.
type heldNode struct {
	t        *testing.T
	n        *arbortest.Node
	p        *heldProvider
	t0       time.Time
	sid      string
	front    string
	baseline int // the timers pending with the node idle
}

type heldOpts struct {
	nodeID   string
	settings func(*domain.AppSettings)
	app      string // the bundle's source; deskApp by default
	arbor    []arbor.Option
}

func bootHeld(t *testing.T, boot booter, p *heldProvider, o heldOpts) *heldNode {
	t.Helper()
	reg := providers.Default()
	reg.Register(arbortest.ModelAPI, func(model.Endpoint) (model.Provider, error) { return p, nil })
	opts := []arbortest.Option{arbortest.WithFakeRuntimeTimers(), arbortest.WithArborOptions(append([]arbor.Option{arbor.WithProviders(reg)}, o.arbor...)...)}
	if o.nodeID != "" {
		opts = append(opts, arbortest.WithConfig(func(c *arbor.Config) { c.NodeID = o.nodeID }))
	}
	n := boot(t, opts...)
	p.clock = n.Clock
	require.True(t, n.RuntimeTimers.Await(3, 10*time.Second), "the node's loops arm")
	h := &heldNode{t: t, n: n, p: p, baseline: n.RuntimeTimers.Pending()}

	src := o.app
	if src == "" {
		src = deskApp
	}
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(src)}})
	s := domain.AppSettings{App: app,
		Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer), domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}}
	if o.settings != nil {
		o.settings(&s)
	}
	n.PutSettings(s)
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	h.sid = n.OpenAs(cust, app, nil).Session.ID
	n.WaitQuiet(h.sid)
	h.t0 = n.Clock.Now()
	h.front = n.Say(h.sid, "front", "when do you open?", cust)
	return h
}

// await waits for cond, a hang guard of 10s: false past it. A condition, not
// a pause: the goroutines of the node run between the reads.
func (h *heldNode) await(cond func() bool) bool {
	guard := time.After(10 * time.Second)
	for {
		if cond() {
			return true
		}
		select {
		case <-guard:
			return false
		default:
		}
		h.n.Kick()
		for range 2000 {
			goruntime.Gosched()
		}
	}
}

// firstCall waits for the provider's first call to have started.
func (h *heldNode) firstCall() {
	h.t.Helper()
	select {
	case <-h.p.started:
	case <-time.After(20 * time.Second):
		h.t.Fatal("the model was never called")
	}
}

// step moves the clock by d and fires what is due on the node's timers, then
// waits for its loops to have armed their next ticks.
func (h *heldNode) step(d time.Duration) {
	h.t.Helper()
	h.n.Clock.Advance(d)
	pending := h.n.RuntimeTimers.Pending()
	h.n.RuntimeTimers.Fire()
	want := min(pending, h.baseline)
	require.True(h.t, h.n.RuntimeTimers.Await(want, 10*time.Second),
		"the node's timers re-arm after the step to t0+%s: want %d pending, have %d", h.n.Clock.Now().Sub(h.t0), want, h.n.RuntimeTimers.Pending())
}

// stepHeld is step while the model call is held: the call's heartbeat
// (domain.ModelCallHeartbeat, the step's 10s, armed with the call and re-armed
// right after each stamp of the turn's activity, loop/callwatch.go) is due at
// every step, so the step also waits for its re-arm, the stamp done, before
// the clock moves again. Waiting for the node's loops alone let the clock
// outrun a heartbeat goroutine not yet scheduled: twelve steps take
// milliseconds of the wall's time, a goroutine descheduled that long on a
// loaded runner never stamped, and the watchdog's tick at t0+2m read the
// call's start as its last activity and cut the call (docs/flakes.md,
// 2026-11-22). A real clock moves with the goroutines; only the test's could.
func (h *heldNode) stepHeld(d time.Duration) {
	h.t.Helper()
	arms := h.n.CallTimerArms()
	h.step(d)
	require.True(h.t, h.await(func() bool { return h.n.CallTimerArms() > arms }),
		"the call's heartbeat stamps and re-arms at the step to t0+%s (%d arms of the call's timers, as before it)", h.n.Clock.Now().Sub(h.t0), arms)
}

func (h *heldNode) agent() domain.Agent {
	a, err := h.n.App.Stores.Coord.GetAgent(h.n.Ctx, h.front)
	require.NoError(h.t, err)
	return a
}

// leaseKept waits for the agent's lease to end at least 20s from now (a
// renewal ends it at now + LeaseTTL, 30s) on its first claim's epoch.
func (h *heldNode) leaseKept() bool {
	return h.await(func() bool {
		a := h.agent()
		return a.Epoch == 2 && a.LeaseExpiresAt != nil && a.LeaseExpiresAt.Sub(h.n.Clock.Now()) >= 20*time.Second
	})
}

// heldRun is what one call held for three minutes came to.
type heldRun struct {
	h         *heldNode
	calls     []heldCall
	lapsedAt  time.Duration // the first step at which the lease was not kept; -1 none
	epoch     int64
	reply     string
	repliedAt time.Duration
}

// runHeld drives the call to t0+180s, releasing it then, and reads what the
// node did.
func runHeld(t *testing.T, boot booter, mode string) heldRun {
	t.Helper()
	p := newHeld(mode)
	o := heldOpts{}
	if mode == "silent" { // a call that streams is cut by the attempt's idle bound: this one does not
		p.answer, o.app = typedAnswer, deskTypedApp
	}
	return runHeldWith(t, boot, p, 180*time.Second, o)
}

// runHeldWith holds the provider's first call until t0+hold: a streamed
// provider gets an event every 30s, the last at hold, the others are released
// at hold. The lease is checked at every step before it.
func runHeldWith(t *testing.T, boot booter, p *heldProvider, hold time.Duration, o heldOpts) heldRun {
	t.Helper()
	h := bootHeld(t, boot, p, o)
	h.firstCall()
	out := heldRun{h: h, lapsedAt: -1}
	streamed := p.mode == "streamed" || p.mode == "stall"
	send := func() {
		select {
		case p.tick <- struct{}{}:
		case <-time.After(10 * time.Second): // the call is gone (cancelled)
		}
	}
	for at := 10 * time.Second; at <= hold; at += 10 * time.Second {
		h.stepHeld(10 * time.Second) // the call is released after the step at hold
		switch {
		case at == hold:
			if streamed {
				if p.mode == "streamed" {
					send()
				}
			} else {
				close(p.gate)
			}
		case streamed && at%(30*time.Second) == 0 && int(at/(30*time.Second)) <= p.ticks:
			send()
		}
		if at < hold && out.lapsedAt < 0 && !h.leaseKept() {
			out.lapsedAt = at
		}
	}
	r := h.n.WaitLedger(h.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, h.front)) > 0 })
	rs := arbortest.Replies(r, h.front)
	out.reply = rs[len(rs)-1]
	out.calls = p.snapshot()
	out.epoch = h.agent().Epoch
	for _, st := range r.Steps {
		if st.AgentID == h.front && st.Final {
			out.repliedAt = st.CommittedAt.Sub(h.t0)
		}
	}
	return out
}

func (r heldRun) describe() string {
	return fmt.Sprintf("calls %+v, lease first not kept at %s, epoch %d, replied %q at t0+%s", r.calls, r.lapsedAt, r.epoch, r.reply, r.repliedAt)
}

// (a) a call silent for three minutes, longer than StallTimeout, is not
// aborted by the watchdog.
func scnCallInFlightIsNotStalled(t *testing.T, boot booter) {
	r := runHeld(t, boot, "silent")
	require.NotEmpty(t, r.calls, r.describe())
	assert.Equal(t, "answered", r.calls[0].endedBy, "the watchdog left the call in flight: %s", r.describe())
}

// (b) its lease is renewed through the call.
func scnCallInFlightKeepsItsLease(t *testing.T, boot booter) {
	r := runHeld(t, boot, "silent")
	assert.Equal(t, time.Duration(-1), r.lapsedAt, "the lease is renewed at every tick through the call: %s", r.describe())
	assert.Equal(t, int64(2), r.epoch, "no other claim: %s", r.describe())
}

// (c) the model is called once, and the turn ends with that call's answer
// at t0+3m0s.
func scnCallInFlightIsCalledOnce(t *testing.T, boot booter) {
	r := runHeld(t, boot, "silent")
	require.Len(t, r.calls, 1, "the model is called once: %s", r.describe())
	assert.Contains(t, r.reply, "answer of call 1", r.describe())
	assert.Equal(t, 180*time.Second, r.repliedAt, r.describe())
}

// (d) the control: a streamed call with a delta every 30s keeps its lease and
// is called once.
func scnStreamedCallKeepsItsLease(t *testing.T, boot booter) {
	r := runHeld(t, boot, "streamed")
	require.Len(t, r.calls, 1, r.describe())
	assert.Equal(t, "answered", r.calls[0].endedBy, r.describe())
	assert.Equal(t, time.Duration(-1), r.lapsedAt, r.describe())
	assert.Equal(t, int64(2), r.epoch, r.describe())
	assert.Equal(t, "answer of call 1", r.reply, r.describe())
}

// (e) a call held past model.strategy.call_timeout fails unavailable.model_timeout and
// is retried as an unreachable model is: the turn crashes with that code, the
// claim that follows asks the model again, and its answer is the reply.
func scnCallPastItsDeadlineFailsUnavailable(t *testing.T, boot booter) {
	p := newHeld("never")
	p.answer = typedAnswer
	h := bootHeld(t, boot, p, heldOpts{app: deskTypedApp, settings: func(s *domain.AppSettings) {
		s.Model = &domain.ModelConfig{Strategy: &domain.ModelStrategy{CallTimeout: domain.Duration(5 * time.Minute)}}
	}})
	h.firstCall()
	var r usecase.ReadLedgerResult
	replied := func() bool {
		r = h.n.Ledger(h.sid)
		return len(arbortest.Replies(r, h.front)) > 0
	}
	for at := 10 * time.Second; at <= 25*time.Minute && !replied(); at += 10 * time.Second {
		if at < 5*time.Minute {
			h.stepHeld(10 * time.Second)
		} else { // the deadline's timer and the heartbeat go with the call
			h.step(10 * time.Second)
		}
		if at >= 5*time.Minute {
			// the retried turn runs on the node's goroutines: give them the
			// processor before the clock moves again (a count of yields, not a
			// time), or the clock outruns a turn that has not begun
			for range 200 {
				if replied() {
					break
				}
				for range 2000 {
					goruntime.Gosched()
				}
			}
		}
		if at < 5*time.Minute {
			require.True(t, h.leaseKept(), "the lease is renewed through the call, t0+%s", at)
			require.Len(t, p.snapshot(), 1, "no second call before the deadline, t0+%s", at)
			require.Equal(t, "", p.snapshot()[0].endedBy, "the call is held until its deadline, t0+%s: %s", at, arbortest.Dump(h.n.Ledger(h.sid)))
		}
	}
	require.True(t, h.await(replied), "the retried turn answers: calls %+v\n%s", p.snapshot(), arbortest.Dump(r))
	calls := p.snapshot()
	require.Len(t, calls, 2, "the model is asked again by the retried turn")
	assert.Equal(t, "cancelled", calls[0].endedBy)
	assert.Equal(t, 5*time.Minute, calls[0].end.Sub(h.t0), "cancelled at its deadline, no sooner")
	var crashes []domain.TurnCrashedPayload
	for _, e := range r.Entries {
		if e.Kind == domain.LedgerEventTurnCrashed && e.FromAgent == h.front {
			var c domain.TurnCrashedPayload
			require.NoError(t, json.Unmarshal(e.Payload, &c))
			crashes = append(crashes, c)
		}
	}
	require.Len(t, crashes, 1, arbortest.Dump(r))
	assert.Contains(t, crashes[0].Error, domain.CodeModelTimeout)
	require.Len(t, arbortest.Replies(r, h.front), 1)
	assert.Contains(t, arbortest.Replies(r, h.front)[0], "answer of call 2")
	assert.Empty(t, r.Parks, "a retry, not a park")
}

// (f) two nodes on one store: while node A's call is held past StallTimeout
// and inside its deadline, node B's poll never claims the actor.
func scnCallInFlightIsNotClaimedByAnotherNode(t *testing.T, boot booter) {
	p := newHeld("silent")
	p.answer = typedAnswer
	a := bootHeld(t, boot, p, heldOpts{nodeID: "node-a", app: deskTypedApp})
	a.firstCall()

	reg := providers.Default()
	other := newHeld("silent")
	other.gate = make(chan struct{})
	close(other.gate) // node B's model answers at once, if it is ever asked
	reg.Register(arbortest.ModelAPI, func(model.Endpoint) (model.Provider, error) { return other, nil })
	b := arbortest.New(t, arbortest.WithFakeRuntimeTimers(), arbortest.WithConfig(func(c *arbor.Config) { c.NodeID = "node-b" }),
		arbortest.WithArborOptions(arbor.WithStores(a.n.App.Stores.Coord, a.n.App.Stores.Ephemeral, a.n.App.Stores.Artifacts, nil),
			arbor.WithProviders(reg), arbor.WithIDs(&nodeBIDs{})))
	other.clock = b.Clock
	require.True(t, b.RuntimeTimers.Await(3, 10*time.Second), "node B's loops arm")
	baselineB := b.RuntimeTimers.Pending()

	for at := 10 * time.Second; at <= 170*time.Second; at += 10 * time.Second {
		a.stepHeld(10 * time.Second)
		require.True(t, a.leaseKept(), "node A's lease is renewed through the call, t0+%s", at)
		b.Clock.Advance(10 * time.Second)
		pending := b.RuntimeTimers.Pending()
		b.RuntimeTimers.Fire()
		b.RuntimeTimers.Await(min(pending, baselineB), 10*time.Second)
		b.Kick()
		ag := a.agent()
		require.Equal(t, "node-a", ag.LeaseHolder, "node A holds the actor at t0+%s: %+v", at, ag)
		require.Equal(t, int64(2), ag.Epoch, "node B never claimed it, t0+%s", at)
	}
	assert.Empty(t, other.snapshot(), "node B's model was never asked")
	close(p.gate)
	r := a.n.WaitLedger(a.sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, a.front)) > 0 })
	require.Len(t, arbortest.Replies(r, a.front), 1)
	assert.Contains(t, arbortest.Replies(r, a.front)[0], "answer of call 1", "node A's one call answered")
	assert.Len(t, p.snapshot(), 1)
}

// nodeBIDs are UUID-form ids that differ from node A's.
type nodeBIDs struct {
	mu sync.Mutex
	n  uint64
}

func (g *nodeBIDs) NewID() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	return fmt.Sprintf("00000000-0000-4000-9000-%012d", g.n)
}

func TestACallInFlightIsActivityInMemory(t *testing.T) { runCallInFlight(t, inMemory) }

func TestACallInFlightIsActivityOnSQLite(t *testing.T) { runCallInFlight(t, onSQLite) }

func runCallInFlight(t *testing.T, boot booter) {
	for _, s := range []struct {
		name string
		run  func(*testing.T, booter)
	}{
		{"NotStalled", scnCallInFlightIsNotStalled},
		{"KeepsItsLease", scnCallInFlightKeepsItsLease},
		{"CalledOnce", scnCallInFlightIsCalledOnce},
		{"StreamedControl", scnStreamedCallKeepsItsLease},
		{"DeadlineFailsUnavailable", scnCallPastItsDeadlineFailsUnavailable},
	} {
		t.Run(s.name, func(t *testing.T) { s.run(t, boot) })
	}
}

// Node B shares node A's stores, which only the in-memory ones allow here.
func TestACallInFlightIsNotClaimedByAnotherNode(t *testing.T) {
	scnCallInFlightIsNotClaimedByAnotherNode(t, inMemory)
}

// typedAnswer is the answer of a typed-reply app (deskTypedApp), whatever call.
func typedAnswer(n int) string { return fmt.Sprintf(`{"text":"answer of call %d"}`, n) }
