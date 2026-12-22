package gateway_test

import (
	"context"
	"errors"
	"iter"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/breaker"
	"github.com/loaapp/arbor/model/gateway"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/telemetry"
)

var t0 = time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)

const waitFor = 10 * time.Second // a guard on channel receives; never used to pass time

// ---- a clock and timers the test drives ------------------------------------

// timers fires short waits (backoff) the moment they are armed, advancing
// the clock by their length, and holds long ones (timeouts, queues) until
// the test advances the clock.
type timers struct {
	mu      sync.Mutex
	now     time.Time
	waits   []time.Duration // every wait armed, in order
	held    []heldTimer
	fired   []chan time.Time   // the held timers advance has fired, in order
	armed   chan time.Duration // a held timer was armed
	holdMin time.Duration      // waits at least this long are held
	// afterArmed, when set, runs on the arming goroutine after a held timer
	// is armed and the lock is let go: a test parks the arming here, between
	// the timer existing and its being handed to whoever waits on it.
	afterArmed func()
}

type heldTimer struct {
	at time.Time
	ch chan time.Time
}

func newTimers() *timers {
	return &timers{now: t0, armed: make(chan time.Duration, 64), holdMin: 30 * time.Second}
}

func (t *timers) Now() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.now
}

func (t *timers) After(d time.Duration) <-chan time.Time {
	t.mu.Lock()
	t.waits = append(t.waits, d)
	ch := make(chan time.Time, 1)
	if d < t.holdMin {
		t.now = t.now.Add(d)
		ch <- t.now
		t.mu.Unlock()
		return ch
	}
	t.held = append(t.held, heldTimer{at: t.now.Add(d), ch: ch})
	t.armed <- d
	hook := t.afterArmed
	t.mu.Unlock()
	if hook != nil {
		hook()
	}
	return ch
}

func (t *timers) advance(d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.now = t.now.Add(d)
	keep := t.held[:0]
	for _, h := range t.held {
		if h.at.After(t.now) {
			keep = append(keep, h)
			continue
		}
		h.ch <- t.now
		t.fired = append(t.fired, h.ch)
	}
	t.held = keep
}

// taken returns when the held timer advance fired last has had its firing
// received: the watcher holds the newest timer handed to it, and the ones it
// let go (an attempt's first, replaced by its first event) are never read.
// A guard bounds the wait.
func (t *timers) taken(tb testing.TB) {
	tb.Helper()
	t.mu.Lock()
	var last chan time.Time
	if n := len(t.fired); n > 0 {
		last = t.fired[n-1]
	}
	t.mu.Unlock()
	deadline := time.Now().Add(waitFor)
	for last != nil && len(last) > 0 {
		if time.Now().After(deadline) {
			tb.Fatal("the fired timer was never received")
		}
		runtime.Gosched()
	}
}

// await returns when a held timer of length d has been armed, passing
// over the ones armed before it.
func (t *timers) await(tb testing.TB, d time.Duration) {
	tb.Helper()
	for {
		select {
		case got := <-t.armed:
			if got == d {
				return
			}
		case <-time.After(waitFor):
			tb.Fatalf("no %s timer was armed", d)
		}
	}
}

func (t *timers) short() []time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []time.Duration
	for _, d := range t.waits {
		if d < t.holdMin {
			out = append(out, d)
		}
	}
	return out
}

// ---- a scripted provider ---------------------------------------------------

// step is what a provider does on one call.
type step struct {
	deltas []string
	text   string
	model  string
	usage  domain.Usage
	cost   *int64
	finish model.Finish
	detail string
	err    error
	block  bool // hold the call until its context ends
	// paced: after the start, one event of each type received here, until it
	// is closed (then the answer); the call ends if its context does first
	paced  chan model.EventType
	adjust []string
}

type provider struct {
	name string
	mu   sync.Mutex
	plan []step
	seen []model.Request
	in   chan struct{} // a blocking call arrived
	live int
	peak int
}

func newProvider(name string, plan ...step) *provider {
	return &provider{name: name, plan: plan, in: make(chan struct{}, 64)}
}

func (p *provider) Name() string { return p.name }
func (p *provider) Capabilities() model.Capabilities {
	return model.Capabilities{Tools: true, Streaming: true}
}

func (p *provider) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.seen)
}

func (p *provider) request(i int) model.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seen[i]
}

func (p *provider) Generate(ctx context.Context, req model.Request) iter.Seq2[model.Event, error] {
	return func(yield func(model.Event, error) bool) {
		p.mu.Lock()
		p.seen = append(p.seen, req)
		var s step
		if len(p.plan) > 0 {
			s, p.plan = p.plan[0], p.plan[1:]
		} else {
			s = step{text: "ok"}
		}
		p.live++
		p.peak = max(p.peak, p.live)
		p.mu.Unlock()
		defer func() {
			p.mu.Lock()
			p.live--
			p.mu.Unlock()
		}()

		if s.block {
			p.in <- struct{}{}
			<-ctx.Done()
			yield(model.Event{}, ctx.Err())
			return
		}
		if s.err != nil && len(s.deltas) == 0 {
			yield(model.Event{}, s.err)
			return
		}
		if !yield(model.Event{Type: model.EventStarted}, nil) {
			return
		}
		for _, d := range s.deltas {
			if !yield(model.Event{Type: model.EventTextDelta, Delta: d}, nil) {
				return
			}
		}
		if s.paced != nil {
			p.in <- struct{}{}
		pace:
			for {
				select {
				case <-ctx.Done():
					yield(model.Event{}, ctx.Err())
					return
				case typ, ok := <-s.paced:
					if !ok {
						break pace
					}
					if !yield(model.Event{Type: typ, Delta: "x"}, nil) {
						return
					}
				}
			}
		}
		if s.err != nil {
			yield(model.Event{}, s.err)
			return
		}
		text := s.text
		if text == "" {
			for _, d := range s.deltas {
				text += d
			}
		}
		served := s.model
		if served == "" {
			served = req.Model
		}
		finish := s.finish
		if finish == "" {
			finish = model.FinishStop
		}
		resp := &model.Response{ID: "r", Model: served, Usage: s.usage, Finish: finish, FinishDetail: s.detail, CostMicros: s.cost, Adjusted: s.adjust}
		if text != "" {
			resp.Output = []domain.Item{domain.AssistantText(text)}
		}
		yield(model.Event{Type: model.EventDone, Response: resp}, nil)
	}
}

func transient() error {
	return &model.Error{Provider: "p", Class: model.ClassTransient, Status: 503, Message: "unavailable"}
}
func classed(c model.Class, status int) error {
	return &model.Error{Provider: "p", Class: c, Status: status, Message: string(c)}
}
func limited(after time.Duration) error {
	return &model.Error{Provider: "p", Class: model.ClassRateLimited, Status: 429, RetryAfter: after}
}

// ---- the harness ------------------------------------------------------------

type providers map[string]*provider // by model name

func (ps providers) For(_ context.Context, c domain.ModelConfig) (model.Provider, error) {
	p, ok := ps[c.Model]
	if !ok {
		return nil, errors.New("no provider for " + c.Model)
	}
	return p, nil
}

type harness struct {
	t       *testing.T
	timers  *timers
	breaker *breaker.Local
	gw      *gateway.Gateway
	a, b, c *provider
	changes []string
}

const sheet = `
version: test-1
models:
  - {match: alpha, per_million: {input: 2, output: 10, cache_read: 0.5, cache_write: 2.5}}
  - {match: beta,  per_million: {input: 1, output: 4,  cache_read: 0.25, cache_write: 0}}
`

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, timers: newTimers(), a: newProvider("anthropic"), b: newProvider("responses"), c: newProvider("chat")}
	h.breaker = breaker.NewLocal(breaker.Config{Clock: h.timers, OnChange: func(key string, from, to breaker.State) {
		h.changes = append(h.changes, string(from)+">"+string(to))
	}})
	s, err := price.ParseSheet([]byte(sheet))
	require.NoError(t, err)
	h.gw = gateway.New(gateway.Config{
		Providers: providers{"alpha": h.a, "beta": h.b, "gamma": h.c},
		Breaker:   h.breaker, Pricer: s, Clock: h.timers, Timers: h.timers,
		Jitter: func() float64 { return 1 }, // the full backoff, so waits are exact
	})
	return h
}

func policy(mod ...func(*domain.ModelConfig)) domain.ModelPolicy {
	temp := 0.3
	cfg := domain.ModelConfig{
		Model: "alpha", API: "anthropic", BaseURL: "https://a", APIKey: "ka", Temperature: &temp, MaxTokens: 2000, Reasoning: "high",
		Fallbacks: []domain.ModelConfig{
			{Model: "beta", API: "responses", BaseURL: "https://b", APIKey: "kb"},
			{Model: "gamma", API: "chat", BaseURL: "http://c/v1", Reasoning: "none"},
		},
	}
	for _, m := range mod {
		m(&cfg)
	}
	return cfg.Policy()
}

func ask() model.Request {
	return model.Request{Instructions: "Be brief.", Items: []domain.Item{domain.UserText("hi")}, Stream: true,
		Tools: []model.Tool{{Name: "lookup"}}}
}

type result struct {
	events []model.Event
	resp   *model.Response
	err    error
}

func (r result) text() string {
	var s string
	for _, ev := range r.events {
		if ev.Type == model.EventTextDelta {
			s += ev.Delta
		}
	}
	return s
}

func (r result) types() []model.EventType {
	var out []model.EventType
	for _, ev := range r.events {
		out = append(out, ev.Type)
	}
	return out
}

func (h *harness) run(ctx context.Context, p domain.ModelPolicy, req model.Request) result {
	h.t.Helper()
	var r result
	for ev, err := range h.gw.Generate(ctx, p, req) {
		if err != nil {
			r.err = err
			break
		}
		r.events = append(r.events, ev)
		if ev.Type == model.EventDone {
			r.resp = ev.Response
		}
	}
	return r
}

func (h *harness) ok(p domain.ModelPolicy) result {
	h.t.Helper()
	r := h.run(context.Background(), p, ask())
	require.NoError(h.t, r.err)
	require.NotNil(h.t, r.resp)
	return r
}

func keyOf(p domain.ModelPolicy, rank int) string { return p.Candidates[rank].CircuitKey() }

// ---- the primary serves ------------------------------------------------------

// What served names the fleet's provider record the candidate's config
// named beside the API that served it.
func TestServedNamesTheProviderRecord(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{deltas: []string{"ok"}, model: "alpha-2026"}}
	p := policy()
	p.Candidates[0].Provider = "fleet"
	r := h.ok(p)
	assert.Equal(t, domain.Served{Provider: "anthropic", Record: "fleet", Model: "alpha-2026", Rank: 0}, r.resp.Served)
}

func TestPrimaryServes(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{deltas: []string{"Hel", "lo"}, model: "alpha-2026", usage: domain.Usage{Input: 1000, Output: 200, CacheRead: 4000, Reasoning: 50}, adjust: []string{"temperature not sent"}}}
	p := policy()
	r := h.ok(p)

	assert.Equal(t, "Hello", r.text())
	assert.Equal(t, []model.EventType{model.EventStarted, model.EventTextDelta, model.EventTextDelta, model.EventDone}, r.types())
	assert.Equal(t, domain.Served{Provider: "anthropic", Model: "alpha-2026", Rank: 0}, r.resp.Served, "the model as the provider reports it")
	assert.Equal(t, 1, r.resp.Attempts)
	assert.Empty(t, r.resp.Fallbacks)
	assert.Equal(t, []string{"temperature not sent"}, r.resp.Adjusted)
	assert.Equal(t, domain.Cost{Priced: true, Source: domain.CostFromSheet, SheetVersion: "test-1",
		Input: 2000, Output: 2000, CacheRead: 2000, CacheWrite: 0, Reasoning: 500, Total: 6000}, r.resp.Cost)

	sent := h.a.request(0)
	assert.Equal(t, "alpha", sent.Model, "the candidate's model")
	assert.Equal(t, 0.3, *sent.Temperature, "and its generation options")
	assert.Equal(t, 2000, sent.MaxTokens)
	assert.Equal(t, "high", sent.Reasoning)
	assert.Equal(t, "Be brief.", sent.Instructions, "the rest of the request is the caller's")
	assert.True(t, sent.Stream)
	assert.Len(t, sent.Tools, 1)
	assert.Zero(t, h.b.calls())
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)))
}

// A cost the provider returned is the cost: no sheet is consulted.
func TestProviderCostWins(t *testing.T) {
	h := newHarness(t)
	cost := int64(425)
	h.a.plan = []step{{text: "ok", usage: domain.Usage{Input: 1000, Output: 200}, cost: &cost}}
	r := h.ok(policy())
	assert.Equal(t, domain.Cost{Priced: true, Total: 425, Source: domain.CostFromProvider}, r.resp.Cost)
}

// A model on no sheet is unpriced: unknown, never zero.
func TestUnknownModelIsUnpriced(t *testing.T) {
	h := newHarness(t)
	h.c.plan = []step{{text: "ok", usage: domain.Usage{Input: 1000}}}
	p := domain.ModelConfig{Model: "gamma", API: "chat", BaseURL: "http://c/v1"}.Policy()
	r := h.ok(p)
	assert.Equal(t, domain.Unpriced(), r.resp.Cost)
	assert.Equal(t, "gamma", r.resp.Served.Model, "the candidate's name when the provider reports none")
}

// A price is looked up by the model that served, then by the one asked
// for: a provider may report a name no sheet lists.
func TestPricedByTheModelAskedForWhenTheServedNameIsUnknown(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{text: "ok", model: "deployment-7", usage: domain.Usage{Input: 1000}}}
	r := h.ok(policy())
	assert.True(t, r.resp.Cost.Priced)
	assert.EqualValues(t, 2000, r.resp.Cost.Input)
	assert.Equal(t, "deployment-7", r.resp.Served.Model)
}

// ---- retries ------------------------------------------------------------------

func TestRetriesBeforeAnyOutput(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: transient()}, {err: transient()}, {text: "third time"}}
	p := policy()
	r := h.ok(p)
	assert.Equal(t, "third time", r.resp.Text())
	assert.Equal(t, 3, r.resp.Attempts)
	assert.Equal(t, 0, r.resp.Served.Rank)
	assert.Equal(t, 3, h.a.calls())
	assert.Equal(t, []time.Duration{200 * time.Millisecond, 400 * time.Millisecond}, h.timers.short(), "backoff doubles")
	assert.Equal(t, []model.EventType{model.EventStarted, model.EventDone}, r.types(), "one start, however many attempts")
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)), "it served in the end: a success")
	assert.Empty(t, r.resp.Fallbacks)
}

func TestBackoffIsJitteredAndCapped(t *testing.T) {
	h := newHarness(t)
	h.gw = gateway.New(gateway.Config{Providers: providers{"alpha": h.a}, Breaker: h.breaker, Pricer: price.Null{},
		Clock: h.timers, Timers: h.timers, Jitter: func() float64 { return 0 }})
	retries := 5
	p := domain.ModelConfig{Model: "alpha", API: "anthropic", Strategy: &domain.ModelStrategy{
		Retries: &retries, Backoff: domain.Duration(time.Second), MaxBackoff: domain.Duration(3 * time.Second)}}.Policy()
	h.a.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}, {err: transient()}, {text: "ok"}}
	r := h.run(context.Background(), p, ask())
	require.NoError(t, r.err)
	assert.Equal(t, []time.Duration{500 * time.Millisecond, time.Second, 1500 * time.Millisecond, 1500 * time.Millisecond}, h.timers.short(),
		"with no jitter drawn the wait is half the backoff; the backoff stops growing at its ceiling")
}

// Retries exhausted count once against the endpoint, and the call moves on.
func TestFallsBackWhenRetriesAreExhausted(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	h.b.plan = []step{{deltas: []string{"from ", "beta"}, usage: domain.Usage{Input: 1000, Output: 100}}}
	p := policy()
	r := h.ok(p)

	assert.Equal(t, "from beta", r.text())
	assert.Equal(t, domain.Served{Provider: "responses", Model: "beta", Rank: 1}, r.resp.Served)
	assert.Equal(t, 1, r.resp.Attempts)
	assert.EqualValues(t, 1400, r.resp.Cost.Total, "priced as the model that served")
	require.Len(t, r.resp.Fallbacks, 1)
	fb := r.resp.Fallbacks[0]
	assert.Equal(t, domain.Served{Provider: "anthropic", Model: "alpha", Rank: 0}, fb.From)
	assert.Equal(t, "failed", fb.Reason)
	assert.Equal(t, model.ClassTransient, fb.Class)
	assert.Contains(t, fb.Detail, "unavailable")
	assert.Equal(t, []model.EventType{model.EventFallback, model.EventStarted, model.EventTextDelta, model.EventTextDelta, model.EventDone}, r.types(),
		"the fallback is announced before the replacement starts")
	assert.Equal(t, 3, h.a.calls())

	sent := h.b.request(0)
	assert.Equal(t, "beta", sent.Model)
	assert.Equal(t, "high", sent.Reasoning, "inherited from the primary")

	// one failure against alpha, not three
	for range 3 {
		h.a.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
		h.ok(p)
	}
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)), "four exhausted calls are four failures")
	h.a.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	h.ok(p)
	assert.Equal(t, breaker.Open, h.breaker.State(keyOf(p, 0)), "the fifth opens it")
}

// ---- what does not fall back -------------------------------------------------

// Contract change (tasks 28b): a request one candidate refuses as invalid
// (an adapter's own check or a 400) or as too long for its window says
// nothing about the next candidate, which speaks another API or has another
// window: it falls back, untried again and uncounted. A content filter's
// refusal of the request still ends the call: another model would read the
// same text.
func TestARefusedRequestFallsBackPerCandidate(t *testing.T) {
	for _, class := range []model.Class{model.ClassInvalid, model.ClassContextLength} {
		h := newHarness(t)
		h.a.plan = []step{{err: classed(class, 400)}}
		p := policy()
		r := h.ok(p)
		assert.Equal(t, 1, r.resp.Served.Rank, "%s: the next candidate serves", class)
		assert.Equal(t, 1, h.a.calls(), "%s: not retried", class)
		require.Len(t, r.resp.Fallbacks, 1)
		assert.Equal(t, class, r.resp.Fallbacks[0].Class)
		assert.Empty(t, h.timers.short(), "%s: no backoff", class)
		for range 10 {
			h.a.plan = []step{{err: classed(class, 400)}}
			h.ok(p)
		}
		assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)), "%s: nothing is counted against the endpoint", class)
	}

	h := newHarness(t)
	h.a.plan = []step{{err: classed(model.ClassContentFilter, 400)}}
	r := h.run(context.Background(), policy(), ask())
	require.Error(t, r.err)
	assert.Equal(t, model.ClassContentFilter, model.ClassOf(r.err))
	assert.Zero(t, h.b.calls(), "another model would read the same request")
}

// Only when every candidate refuses the request is the call's failure
// invalid (the turn's req.invalid); when any other failure is among them,
// the call failed for that reason, and is the runtime's to retry.
func TestEveryCandidateRefusingTheRequestIsInvalid(t *testing.T) {
	h := newHarness(t)
	for _, p := range []*provider{h.a, h.b, h.c} {
		p.plan = []step{{err: classed(model.ClassInvalid, 400)}}
	}
	r := h.run(context.Background(), policy(), ask())
	require.Error(t, r.err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(r.err))

	h = newHarness(t)
	h.a.plan = []step{{err: limited(time.Hour)}}
	h.b.plan = []step{{err: classed(model.ClassInvalid, 400)}}
	h.c.plan = []step{{err: classed(model.ClassInvalid, 400)}}
	r = h.run(context.Background(), policy(), ask())
	require.Error(t, r.err)
	assert.Equal(t, model.ClassRateLimited, model.ClassOf(r.err), "the primary is only holding off: come back later, not a bug")
}

func TestACancelledCallIsTheCallersDecision(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{block: true}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan result, 1)
	p := policy()
	go func() { done <- h.run(ctx, p, ask()) }()
	select {
	case <-h.a.in:
	case <-time.After(waitFor):
		t.Fatal("the call never reached the provider")
	}
	cancel()
	select {
	case r := <-done:
		assert.ErrorIs(t, r.err, context.Canceled)
		assert.Equal(t, model.Class(""), model.ClassOf(r.err))
	case <-time.After(waitFor):
		t.Fatal("Generate did not return")
	}
	assert.Zero(t, h.b.calls())
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)))
}

// ---- failures that fall back without retrying --------------------------------

func TestBadCredentialsFallBackAtOnce(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: classed(model.ClassAuth, 401)}}
	r := h.ok(policy())
	assert.Equal(t, 1, r.resp.Served.Rank)
	assert.Equal(t, 1, h.a.calls(), "trying again with the same key cannot help")
	assert.Equal(t, model.ClassAuth, r.resp.Fallbacks[0].Class)
}

// A rate limit that says when to come back throttles the endpoint: the
// call moves on at once, later calls skip it until then, and nothing is
// counted against it.
func TestRateLimitWithRetryAfterThrottles(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: limited(20 * time.Second)}}
	p := policy()
	r := h.ok(p)
	assert.Equal(t, 1, r.resp.Served.Rank)
	assert.Equal(t, 1, h.a.calls())
	assert.Equal(t, breaker.Throttled, h.breaker.State(keyOf(p, 0)))
	assert.Empty(t, h.timers.short(), "no backoff: the endpoint said when")

	r = h.ok(p)
	assert.Equal(t, 1, h.a.calls(), "skipped without being asked")
	require.Len(t, r.resp.Fallbacks, 1)
	assert.Equal(t, "throttled", r.resp.Fallbacks[0].Reason)

	h.timers.advance(20*time.Second + time.Nanosecond)
	r = h.ok(p)
	assert.Equal(t, 0, r.resp.Served.Rank, "and used again once the time is up")
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)))
}

// Contract change (tasks 25a): a rate limit that names no time backs off
// from RateLimitBackoff (1s), not from the strategy's 200ms transient
// backoff, doubling and jittered from the injected source, within the
// policy's ceiling.
func TestRateLimitWithoutRetryAfterIsRetried(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: limited(0)}, {err: limited(0)}, {text: "ok"}}
	r := h.ok(policy())
	assert.Equal(t, 0, r.resp.Served.Rank)
	assert.Equal(t, 3, r.resp.Attempts)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second}, h.timers.short())
}

// A Retry-After given as an HTTP date is a wait from the gateway's clock.
func TestRetryAfterAsADate(t *testing.T) {
	h := newHarness(t)
	at := h.timers.Now().Add(3 * time.Second)
	h.a.plan = []step{{err: &model.Error{Provider: "p", Class: model.ClassRateLimited, Status: 429, RetryAt: at}}, {text: "ok"}}
	r := h.ok(policy())
	assert.Equal(t, 0, r.resp.Served.Rank)
	assert.Equal(t, []time.Duration{3 * time.Second}, h.timers.short())

	h = newHarness(t)
	p := policy()
	h.a.plan = []step{{err: &model.Error{Provider: "p", Class: model.ClassRateLimited, Status: 429, RetryAt: h.timers.Now().Add(10 * time.Minute)}}}
	r = h.ok(p)
	assert.Equal(t, 1, r.resp.Served.Rank, "a far date throttles the endpoint and moves on")
	assert.Equal(t, breaker.Throttled, h.breaker.State(keyOf(p, 0)))
}

// A spent budget (tasks 25b): the candidate is skipped at once (no retry,
// no backoff), left alone for a while (the gateway's hold for the calling
// app, BudgetHold), and nothing is counted against its breaker; the call
// moves to the next candidate.
func TestQuotaSkipsTheCandidateAtOnce(t *testing.T) {
	h := newHarness(t)
	quota := &model.Error{Provider: "p", Class: model.ClassBudget, Status: 429, Message: "you have used up your daily free allocation"}
	h.a.plan = []step{{err: quota}}
	p := policy()
	r := h.ok(p)
	assert.Equal(t, 1, r.resp.Served.Rank)
	assert.Equal(t, 1, h.a.calls())
	assert.Empty(t, h.timers.short(), "no retries in seconds")
	require.Len(t, r.resp.Fallbacks, 1)
	assert.Equal(t, model.ClassBudget, r.resp.Fallbacks[0].Class)
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)), "held by the gateway for the app, not throttled in the breaker")

	r = h.ok(p)
	assert.Equal(t, 1, h.a.calls(), "skipped without being asked")
	h.timers.advance(gateway.BudgetHold + time.Nanosecond)
	h.ok(p)
	assert.Equal(t, 2, h.a.calls(), "asked again once the hold is over")

	// No candidate can serve: the call's failure is the budget, which the
	// runtime turns into a park with no retry wake.
	h = newHarness(t)
	for _, pr := range []*provider{h.a, h.b, h.c} {
		pr.plan = []step{{err: quota}}
	}
	r = h.run(context.Background(), policy(), ask())
	require.Error(t, r.err)
	assert.Equal(t, model.ClassBudget, model.ClassOf(r.err))
	assert.Empty(t, h.timers.short())
}

// A short Retry-After is simply waited out.
func TestShortRetryAfterIsWaitedOut(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: limited(2 * time.Second)}, {text: "ok"}}
	p := policy()
	r := h.ok(p)
	assert.Equal(t, 0, r.resp.Served.Rank)
	assert.Equal(t, []time.Duration{2 * time.Second}, h.timers.short(), "the endpoint's own figure, not the backoff")
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)))
}

// ---- the breaker ---------------------------------------------------------------

func TestAnOpenBreakerSkipsTheCandidate(t *testing.T) {
	h := newHarness(t)
	p := policy()
	for range 5 {
		done, _, ok := h.breaker.Allow(keyOf(p, 0))
		require.True(t, ok)
		done(breaker.Failure)
	}
	r := h.ok(p)
	assert.Zero(t, h.a.calls(), "an open endpoint is not asked")
	assert.Equal(t, 1, r.resp.Served.Rank)
	require.Len(t, r.resp.Fallbacks, 1)
	assert.Equal(t, "open", r.resp.Fallbacks[0].Reason)
	assert.Equal(t, model.Class(""), r.resp.Fallbacks[0].Class, "it was not tried, so it did not fail")
}

func TestEveryCandidateFails(t *testing.T) {
	h := newHarness(t)
	for _, p := range []*provider{h.a, h.b} {
		p.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	}
	h.c.plan = []step{{err: classed(model.ClassAuth, 403)}}
	r := h.run(context.Background(), policy(), ask())
	require.Error(t, r.err)
	var ex *gateway.Exhausted
	require.True(t, errors.As(r.err, &ex), "%T", r.err)
	require.Len(t, ex.Fallbacks, 3)
	assert.Equal(t, []int{0, 1, 2}, []int{ex.Fallbacks[0].From.Rank, ex.Fallbacks[1].From.Rank, ex.Fallbacks[2].From.Rank})
	assert.Equal(t, model.ClassAuth, model.ClassOf(r.err), "the class of the last failure")
	assert.Equal(t, 3, len(r.events), "each fallback was announced")
}

func TestEveryCandidateRefusedByItsBreaker(t *testing.T) {
	h := newHarness(t)
	p := domain.ModelConfig{Model: "alpha", API: "anthropic"}.Policy()
	h.breaker.Throttle(keyOf(p, 0), time.Minute)
	r := h.run(context.Background(), p, ask())
	require.Error(t, r.err)
	var ex *gateway.Exhausted
	require.True(t, errors.As(r.err, &ex))
	assert.Equal(t, model.ClassRateLimited, model.ClassOf(r.err), "nothing was available: come back later")
	assert.Zero(t, h.a.calls())
}

// ---- after output has streamed ------------------------------------------------

// The customer saw half a reply when the provider died. With retraction
// the gateway withdraws it and carries on; the record keeps what was seen.
func TestRetractsWhatStreamedAndCarriesOn(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{deltas: []string{"The answer ", "is"}, err: transient()}, {deltas: []string{"The answer is 42."}}}
	r := h.ok(policy())

	assert.Equal(t, []model.EventType{model.EventStarted, model.EventTextDelta, model.EventTextDelta,
		model.EventRetract, model.EventTextDelta, model.EventDone}, r.types())
	var retract *model.Retract
	for _, ev := range r.events {
		if ev.Type == model.EventRetract {
			retract = ev.Retract
		}
	}
	require.NotNil(t, retract)
	assert.Equal(t, "The answer is", retract.Text, "what the user saw")
	assert.Equal(t, "failed", retract.Reason)
	assert.Equal(t, model.ClassTransient, retract.Class)
	assert.Equal(t, domain.Served{Provider: "anthropic", Model: "alpha", Rank: 0}, retract.From)

	assert.Equal(t, "The answer is 42.", r.resp.Text())
	assert.Equal(t, 0, r.resp.Served.Rank, "a retry of the same candidate served")
	assert.Equal(t, 2, r.resp.Attempts)
	require.Len(t, r.resp.Retractions, 1)
	assert.Equal(t, *retract, r.resp.Retractions[0])
}

func TestRetractsThenFallsBack(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{deltas: []string{"par"}, err: transient()}, {deltas: []string{"tial"}, err: transient()}, {err: transient()}}
	h.b.plan = []step{{deltas: []string{"whole"}}}
	r := h.ok(policy())
	assert.Equal(t, 1, r.resp.Served.Rank)
	assert.Len(t, r.resp.Retractions, 2)
	assert.Len(t, r.resp.Fallbacks, 1)
	assert.Equal(t, "whole", r.resp.Text())
}

func TestWithoutRetractionAStreamedFailureEndsTheCall(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{deltas: []string{"The answer "}, err: transient()}}
	no := false
	p := policy(func(c *domain.ModelConfig) { c.Strategy = &domain.ModelStrategy{Retract: &no} })
	r := h.run(context.Background(), p, ask())
	require.Error(t, r.err)
	assert.Equal(t, model.ClassTransient, model.ClassOf(r.err))
	assert.Equal(t, "The answer ", r.text(), "what streamed stands")
	assert.Equal(t, 1, h.a.calls())
	assert.Zero(t, h.b.calls())
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)))

	// before any output, the same policy still retries and falls back
	h.a.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	r = h.ok(p)
	assert.Equal(t, 1, r.resp.Served.Rank)
}

// ---- refusals -------------------------------------------------------------------

// A refusal arrives as a successful reply. It is a reason to try the next
// candidate, and nothing against the endpoint that refused.
func TestARefusalFallsBack(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{deltas: []string{"I can"}, text: "I can", finish: model.FinishContentFilter, detail: "refusal", usage: domain.Usage{Input: 1000, Output: 10}}}
	h.b.plan = []step{{deltas: []string{"Here you go."}}}
	p := policy()
	r := h.ok(p)
	assert.Equal(t, 1, r.resp.Served.Rank)
	assert.Equal(t, "Here you go.", r.resp.Text())
	require.Len(t, r.resp.Fallbacks, 1)
	assert.Equal(t, "refused", r.resp.Fallbacks[0].Reason)
	require.NotNil(t, r.resp.Fallbacks[0].Cost, "a refusal is a reply, and it is billed")
	assert.EqualValues(t, 2100, r.resp.Fallbacks[0].Cost.Total)
	assert.Equal(t, domain.Usage{Input: 1000, Output: 10}, *r.resp.Fallbacks[0].Usage)
	require.Len(t, r.resp.Retractions, 1, "what it had begun to say is withdrawn")
	assert.Equal(t, "refused", r.resp.Retractions[0].Reason)
	assert.Equal(t, 1, h.a.calls(), "a refusal is not retried")
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)))
	for range 6 {
		h.a.plan = []step{{finish: model.FinishContentFilter, detail: "refusal"}}
		h.ok(p)
	}
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)), "refusing is not failing")
}

func TestTheLastCandidatesRefusalIsTheAnswer(t *testing.T) {
	h := newHarness(t)
	for _, p := range []*provider{h.a, h.b, h.c} {
		p.plan = []step{{finish: model.FinishContentFilter, detail: "refusal"}}
	}
	r := h.ok(policy())
	assert.Equal(t, model.FinishContentFilter, r.resp.Finish)
	assert.Equal(t, 2, r.resp.Served.Rank)
	assert.Len(t, r.resp.Fallbacks, 2)
}

func TestRefusalsStandWhenThePolicySaysSo(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{finish: model.FinishContentFilter, detail: "refusal"}}
	no := false
	r := h.ok(policy(func(c *domain.ModelConfig) { c.Strategy = &domain.ModelStrategy{FallbackOnRefusal: &no} }))
	assert.Equal(t, model.FinishContentFilter, r.resp.Finish)
	assert.Equal(t, 0, r.resp.Served.Rank)
	assert.Zero(t, h.b.calls())
}

// ---- timeouts ---------------------------------------------------------------------

// An attempt that streams and produces no event within the policy's idle
// timeout is ended and counted as a failure of the endpoint.
func TestAnAttemptTimesOut(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{block: true}, {block: true}, {block: true}}
	h.b.plan = []step{{text: "beta answers"}}
	p := policy()
	done := make(chan result, 1)
	go func() { done <- h.run(context.Background(), p, ask()) }()
	for range 3 {
		select {
		case d := <-h.timers.armed:
			assert.Equal(t, 3*time.Minute, d)
		case <-time.After(waitFor):
			t.Fatal("no timeout was armed")
		}
		select {
		case <-h.a.in:
		case <-time.After(waitFor):
			t.Fatal("the attempt never started")
		}
		h.timers.advance(3 * time.Minute)
	}
	select {
	case r := <-done:
		require.NoError(t, r.err)
		assert.Equal(t, 1, r.resp.Served.Rank)
		assert.Equal(t, model.ClassTransient, r.resp.Fallbacks[0].Class)
		assert.Contains(t, r.resp.Fallbacks[0].Detail, "no event from the provider for 3m0s")
	case <-time.After(waitFor):
		t.Fatal("Generate did not return")
	}
}

// An event whose fresh bound is armed but not yet handed to the watcher is
// not lost to the old bound: the old one fires in that moment (the clock
// passes it), and the watcher must wait for the event's bound, not cancel
// the attempt as idle. The arming is parked between the timer existing and
// its being handed over, so the moment is held open, not hoped for.
func TestAnEventWhoseBoundIsArmedButNotHandedOverIsNotLostToTheOldBound(t *testing.T) {
	h := newHarness(t)
	paced := make(chan model.EventType)
	h.a.plan = []step{{paced: paced, text: "alpha answers"}}
	parked, release := make(chan struct{}), make(chan struct{})
	var hold atomic.Bool
	h.timers.afterArmed = func() {
		if hold.Load() {
			parked <- struct{}{}
			<-release
		}
	}
	done := make(chan result, 1)
	go func() { done <- h.run(context.Background(), policy(), ask()) }()
	armed := func() {
		t.Helper()
		select {
		case <-h.timers.armed:
		case <-time.After(waitFor):
			t.Fatal("the bound was not armed")
		}
	}
	armed() // at the start of the attempt
	armed() // and reset by its first event, the start
	select {
	case <-h.a.in:
	case <-time.After(waitFor):
		t.Fatal("the attempt never paced")
	}
	h.timers.advance(2 * time.Minute) // the bound of the start, 1m left
	hold.Store(true)
	go func() { paced <- model.EventTextDelta }() // the event: its reset parks after arming
	select {
	case <-parked:
	case <-time.After(waitFor):
		t.Fatal("the event's bound was never armed")
	}
	h.timers.advance(2 * time.Minute) // the old bound fires; the event's is not handed over
	// the watcher has the old bound's firing in hand and nothing handed over:
	// it decides now (cancel, or wait for the handover), before the release
	h.timers.taken(t)
	for range 200 { // the scheduler's turns for its next statements, not a wait
		runtime.Gosched()
	}
	hold.Store(false)
	close(release)
	close(paced)
	select {
	case r := <-done:
		require.NoError(t, r.err, "events %v", r.types())
		// the old bound cancelling the attempt shows as a second call and a
		// retraction (the gateway retries the same candidate), not as an error
		assert.Equal(t, 1, h.a.calls(), "one attempt: the old bound did not end it")
		assert.NotContains(t, r.types(), model.EventRetract, "nothing was retracted")
		assert.Equal(t, 0, r.resp.Served.Rank)
		assert.Empty(t, r.resp.Fallbacks)
	case <-time.After(waitFor):
		t.Fatal("Generate did not return")
	}
}

// Every event the provider yields resets the idle bound (the start, a text
// or reasoning delta, a progress sign) and the bound runs from the last one:
// events two minutes apart for six minutes are one attempt, and nothing is
// forwarded of a progress sign.
func TestEveryEventResetsTheIdleBound(t *testing.T) {
	h := newHarness(t)
	paced := make(chan model.EventType)
	h.a.plan = []step{{paced: paced, text: "alpha answers"}}
	done := make(chan result, 1)
	go func() { done <- h.run(context.Background(), policy(), ask()) }()
	armed := func() {
		t.Helper()
		select {
		case d := <-h.timers.armed:
			assert.Equal(t, 3*time.Minute, d)
		case <-time.After(waitFor):
			t.Fatal("the bound was not armed")
		}
	}
	armed() // at the start of the attempt
	armed() // and reset by its first event, the start
	select {
	case <-h.a.in:
	case <-time.After(waitFor):
		t.Fatal("the attempt never paced")
	}
	for _, typ := range []model.EventType{model.EventTextDelta, model.EventReasoningDelta, model.EventProgress} {
		h.timers.advance(2 * time.Minute) // the bound of the last event, 1m left
		select {
		case paced <- typ:
		case r := <-done:
			t.Fatalf("the attempt ended: err %v events %v", r.err, r.types())
		case <-time.After(waitFor):
			t.Fatal("the provider did not take the event")
		}
		armed() // reset by the event, from now
	}
	close(paced)
	select {
	case r := <-done:
		require.NoError(t, r.err)
		assert.Equal(t, 0, r.resp.Served.Rank, "one attempt, alpha's")
		assert.Equal(t, 1, h.a.calls())
		for _, ev := range r.events {
			assert.NotEqual(t, model.EventProgress, ev.Type, "a progress sign is forwarded to no one")
		}
	case <-time.After(waitFor):
		t.Fatal("Generate did not return")
	}
}

// A stream that goes silent is cut at the bound counted from its last
// event, not from its start.
func TestASilentStreamIsCutAtTheBoundFromItsLastEvent(t *testing.T) {
	h := newHarness(t)
	paced := make(chan model.EventType)
	h.a.plan = []step{{paced: paced}}
	done := make(chan result, 1)
	go func() { done <- h.run(context.Background(), policy(), ask()) }()
	<-h.timers.armed // at the start of the attempt
	<-h.timers.armed // and reset by its first event, the start
	<-h.a.in
	h.timers.advance(2 * time.Minute)
	paced <- model.EventTextDelta
	<-h.timers.armed
	h.timers.advance(2*time.Minute + 59*time.Second)
	select {
	case r := <-done:
		t.Fatalf("cut before the bound from the last event: %+v", r)
	default:
	}
	h.timers.advance(time.Second) // three minutes since the last event
	select {
	case r := <-done: // the cut attempt is retried under the policy and answers
		require.NoError(t, r.err)
		assert.Equal(t, 2, h.a.calls(), "the silent attempt, then its retry")
	case <-time.After(waitFor):
		t.Fatal("Generate did not return")
	}
}

// A request that does not stream has no attempt bound: its provider says
// nothing until the answer, and only the call's own deadline (the caller's
// context) ends it.
func TestARequestThatDoesNotStreamHasNoAttemptBound(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{block: true}}
	req := ask()
	req.Stream = false
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan result, 1)
	go func() { done <- h.run(ctx, policy(), req) }()
	select {
	case <-h.a.in:
	case <-time.After(waitFor):
		t.Fatal("the attempt never started")
	}
	h.timers.advance(time.Hour)
	select {
	case d := <-h.timers.armed:
		t.Fatalf("a %s timer was armed for a request that does not stream", d)
	case r := <-done:
		t.Fatalf("the attempt was cut: %+v", r)
	default:
	}
	cancel()
	select {
	case r := <-done:
		require.Error(t, r.err)
		assert.Equal(t, 1, h.a.calls(), "no other attempt")
	case <-time.After(waitFor):
		t.Fatal("Generate did not return")
	}
}

// ---- admission control --------------------------------------------------------------

func TestConcurrencyCapFallsThrough(t *testing.T) {
	h := newHarness(t)
	p := policy(func(c *domain.ModelConfig) { c.Limits = &domain.ModelLimits{MaxConcurrent: 1} })
	h.a.plan = []step{{block: true}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan result, 1)
	go func() { first <- h.run(ctx, p, ask()) }()
	select {
	case <-h.a.in:
	case <-time.After(waitFor):
		t.Fatal("the first call never started")
	}

	r := h.ok(p)
	assert.Equal(t, 1, r.resp.Served.Rank, "the endpoint is full: the next candidate serves")
	require.Len(t, r.resp.Fallbacks, 1)
	assert.Equal(t, "saturated", r.resp.Fallbacks[0].Reason)
	assert.Equal(t, 1, h.a.calls())
	assert.Equal(t, breaker.Closed, h.breaker.State(keyOf(p, 0)), "being busy is not failing")

	cancel()
	<-first
	r = h.ok(p)
	assert.Equal(t, 0, r.resp.Served.Rank, "the slot is free again")
	assert.Equal(t, 1, h.a.peak)
}

func TestRateCapFallsThroughAndRefills(t *testing.T) {
	h := newHarness(t)
	p := policy(func(c *domain.ModelConfig) { c.Limits = &domain.ModelLimits{PerMinute: 3} })
	for range 3 {
		assert.Equal(t, 0, h.ok(p).resp.Served.Rank)
	}
	r := h.ok(p)
	assert.Equal(t, 1, r.resp.Served.Rank)
	assert.Equal(t, "saturated", r.resp.Fallbacks[0].Reason)

	h.timers.advance(20 * time.Second)
	assert.Equal(t, 0, h.ok(p).resp.Served.Rank, "a third of a minute buys one call")
	assert.Equal(t, 1, h.ok(p).resp.Served.Rank)
	h.timers.advance(time.Hour)
	for range 3 {
		assert.Equal(t, 0, h.ok(p).resp.Served.Rank, "a long quiet spell fills the bucket, no further")
	}
	assert.Equal(t, 1, h.ok(p).resp.Served.Rank)
}

// When every candidate is busy, the call waits for the first to free a
// slot, up to the queue limit.
func TestWaitsInTheQueueWhenEverythingIsBusy(t *testing.T) {
	h := newHarness(t)
	p := domain.ModelConfig{Model: "alpha", API: "anthropic", Limits: &domain.ModelLimits{MaxConcurrent: 1, MaxQueue: domain.Duration(time.Minute)}}.Policy()
	h.a.plan = []step{{block: true}, {text: "after the wait"}}
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan result, 1)
	go func() { first <- h.run(ctx, p, ask()) }()
	select {
	case <-h.a.in:
	case <-time.After(waitFor):
		t.Fatal("the first call never started")
	}
	h.timers.await(t, 3*time.Minute) // the first call's timeout

	second := make(chan result, 1)
	go func() { second <- h.run(context.Background(), p, ask()) }()
	h.timers.await(t, time.Minute) // the queue limit
	cancel()
	<-first
	select {
	case r := <-second:
		require.NoError(t, r.err)
		assert.Equal(t, "after the wait", r.resp.Text())
		assert.Empty(t, r.resp.Fallbacks, "it waited; it was not passed over")
	case <-time.After(waitFor):
		t.Fatal("the queued call never ran")
	}

	// and gives up when the queue limit passes
	h.a.plan = []step{{block: true}}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go func() { first <- h.run(ctx2, p, ask()) }()
	select {
	case <-h.a.in:
	case <-time.After(waitFor):
		t.Fatal("the holding call never started")
	}
	go func() { second <- h.run(context.Background(), p, ask()) }()
	h.timers.await(t, time.Minute)
	h.timers.advance(time.Minute)
	select {
	case r := <-second:
		require.Error(t, r.err)
		assert.Equal(t, model.ClassRateLimited, model.ClassOf(r.err))
		assert.Equal(t, 3, h.a.calls(), "it never reached the provider")
	case <-time.After(waitFor):
		t.Fatal("the queued call never gave up")
	}
}

// ---- telemetry -----------------------------------------------------------------------

// One span per attempt, carrying what served, what it used, and what it
// cost. An unpriced cost has no number on the span: unknown is not zero.
func TestSpansCarryWhatServedAndWhatItCost(t *testing.T) {
	h := newHarness(t)
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	s, err := price.ParseSheet([]byte(sheet))
	require.NoError(t, err)
	h.gw = gateway.New(gateway.Config{Providers: providers{"alpha": h.a, "beta": h.b, "gamma": h.c}, Breaker: h.breaker,
		Pricer: s, Clock: h.timers, Timers: h.timers, Tracer: tp.Tracer("test")})
	h.a.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	h.b.plan = []step{{text: "ok", model: "beta-2026", usage: domain.Usage{Input: 1000, Output: 100, CacheRead: 400, Reasoning: 20}}}
	onCF := policy()
	onCF.Candidates[1].Provider = "cf" // the fallback names a provider record
	h.ok(onCF)

	spans := rec.Ended()
	require.Len(t, spans, 4, "three attempts on alpha, one on beta")
	attrs := func(i int) map[string]any {
		out := map[string]any{}
		for _, kv := range spans[i].Attributes() {
			out[string(kv.Key)] = kv.Value.AsInterface()
		}
		return out
	}
	for i := range 3 {
		a := attrs(i)
		assert.Equal(t, "arbor.llm.generate", spans[i].Name())
		assert.Equal(t, "anthropic", a["llm.provider"])
		assert.Equal(t, "alpha", a["llm.request_model"])
		assert.Equal(t, "", a["model.provider"], "the primary names no provider: stamped empty")
		assert.EqualValues(t, 0, a["llm.candidate_rank"])
		assert.EqualValues(t, i+1, a["llm.attempt"])
		assert.Equal(t, "transient", a["llm.error_class"])
		assert.Equal(t, "failed", a["llm.outcome"])
		assert.Equal(t, codes.Error, spans[i].Status().Code)
		assert.NotContains(t, a, "cost.micros")
	}
	served := attrs(3)
	assert.Equal(t, "responses", served["llm.provider"])
	assert.Equal(t, "beta-2026", served["llm.model"], "the model as served")
	assert.Equal(t, "beta", served["llm.request_model"])
	assert.Equal(t, "cf", served["model.provider"], "the provider record the candidate named")
	assert.EqualValues(t, 1, served["llm.candidate_rank"])
	assert.Equal(t, "served", served["llm.outcome"])
	assert.EqualValues(t, 1000, served["llm.usage.input"])
	assert.EqualValues(t, 400, served["llm.usage.cache_read"])
	assert.EqualValues(t, 20, served["llm.usage.reasoning"])
	assert.EqualValues(t, 1500, served["cost.micros"])
	assert.Equal(t, "price_sheet", served["cost.source"])
	assert.Equal(t, "test-1", served["cost.sheet_version"])

	rec = tracetest.NewSpanRecorder()
	tp = sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	h.gw = gateway.New(gateway.Config{Providers: providers{"gamma": h.c}, Breaker: h.breaker, Pricer: s, Clock: h.timers, Timers: h.timers, Tracer: tp.Tracer("test")})
	h.ok(domain.ModelConfig{Model: "gamma", API: "chat"}.Policy())
	require.Len(t, rec.Ended(), 1)
	unpriced := map[string]any{}
	for _, kv := range rec.Ended()[0].Attributes() {
		unpriced[string(kv.Key)] = kv.Value.AsInterface()
	}
	assert.Equal(t, "unpriced", unpriced["cost.source"])
	assert.NotContains(t, unpriced, "cost.micros")
}

// The facets the caller carries in its context land on the attempt's span:
// a model call is found by the session it served.
func TestSpansCarryTheCallersFacets(t *testing.T) {
	h := newHarness(t)
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	h.gw = gateway.New(gateway.Config{Providers: providers{"alpha": h.a, "beta": h.b, "gamma": h.c}, Breaker: h.breaker,
		Clock: h.timers, Timers: h.timers, Tracer: tp.Tracer("test")})
	h.a.plan = []step{{text: "ok"}}
	ctx := telemetry.WithFacets(context.Background(), telemetry.Facets{SessionID: "s-9", AgentID: "a-9", Epoch: 3})
	_, resp, err := model.Collect(h.gw.Generate(ctx, policy(), model.Request{Items: []domain.Item{domain.UserText("hi")}}))
	require.NoError(t, err)
	require.NotNil(t, resp)
	spans := rec.Ended()
	require.Len(t, spans, 1)
	attrs := map[string]any{}
	for _, kv := range spans[0].Attributes() {
		attrs[string(kv.Key)] = kv.Value.AsInterface()
	}
	assert.Equal(t, "s-9", attrs["session.id"])
	assert.Equal(t, "a-9", attrs["agent.id"])
	assert.Equal(t, "3", attrs["turn.epoch"])
	assert.Equal(t, "anthropic", attrs["llm.provider"])
}

// ---- configuration -------------------------------------------------------------------

func TestAPolicyWithoutCandidatesIsInvalid(t *testing.T) {
	h := newHarness(t)
	r := h.run(context.Background(), domain.ModelPolicy{}, ask())
	require.Error(t, r.err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(r.err))
}

func TestACandidateWithoutAProviderIsPassedOver(t *testing.T) {
	h := newHarness(t)
	p := domain.ModelConfig{Model: "missing", API: "chat", Fallbacks: []domain.ModelConfig{{Model: "beta", API: "responses"}}}.Policy()
	r := h.ok(p)
	assert.Equal(t, 1, r.resp.Served.Rank)
	assert.Equal(t, "failed", r.resp.Fallbacks[0].Reason)
	assert.Equal(t, model.ClassInvalid, r.resp.Fallbacks[0].Class)
	assert.Equal(t, "chat", r.resp.Fallbacks[0].From.Provider, "named by its api when it has no provider")
}

func TestTheConsumerMayStopEarly(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{deltas: []string{"a", "b", "c"}}}
	n := 0
	for range h.gw.Generate(context.Background(), policy(), ask()) {
		n++
		if n == 2 {
			break
		}
	}
	assert.Equal(t, 2, n)
	p := policy()
	r := h.ok(p)
	assert.Equal(t, 0, r.resp.Served.Rank, "and the endpoint's slot and permit were given back")
}

// Every attempt is counted by outcome; a served call's cost by source, or
// as unpriced when no sheet knew the model.
func TestMetricsCountAttemptsAndCost(t *testing.T) {
	h := newHarness(t)
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	s, err := price.ParseSheet([]byte(sheet))
	require.NoError(t, err)
	h.gw = gateway.New(gateway.Config{Providers: providers{"alpha": h.a, "beta": h.b, "gamma": h.c}, Breaker: h.breaker,
		Pricer: s, Clock: h.timers, Timers: h.timers, Meter: mp.Meter("test")})
	h.a.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	h.b.plan = []step{{text: "ok", model: "beta-2026", usage: domain.Usage{Input: 1000, Output: 100, CacheRead: 400, Reasoning: 20}}}
	onCF := policy()
	onCF.Candidates[1].Provider = "cf"
	h.ok(onCF)
	h.ok(domain.ModelConfig{Model: "gamma", API: "chat"}.Policy()) // unpriced

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	sums := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if d, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, p := range d.DataPoints {
					key := m.Name
					for _, k := range []attribute.Key{telemetry.KeyLLMOutcome, telemetry.KeyLLMProvider, telemetry.KeyModelProvider, telemetry.KeyCostSource, telemetry.KeyLLMModel} {
						if v, ok := p.Attributes.Value(k); ok {
							key += "|" + v.AsString()
						}
					}
					sums[key] += p.Value
				}
			}
		}
	}
	// keys: name|outcome|llm.provider|model.provider|cost.source|llm.model
	assert.EqualValues(t, 3, sums["arbor.llm.calls|failed|anthropic||alpha"], "three failed attempts on alpha, by the model asked for: nothing served")
	assert.EqualValues(t, 1, sums["arbor.llm.calls|served|responses|cf|beta-2026"], "a served call's attempt is counted by the model that served it, and the provider record it named")
	assert.EqualValues(t, 1, sums["arbor.llm.calls|served|chat||gamma"])
	assert.EqualValues(t, 1500, sums["arbor.llm.cost_micros|responses|cf|price_sheet|beta-2026"], "the priced call's spend, same llm.model and model.provider as its count")
	assert.EqualValues(t, 1, sums["arbor.llm.unpriced|chat||gamma"], "the unpriced call is counted, not priced at zero")
}

// Found by the soak rerun (2026-10-02): arbor.llm.calls carried
// llm.request_model (what was asked for) while arbor.llm.cost_micros,
// arbor.llm.tokens and arbor.llm.latency_seconds carried llm.model (what
// served), so a view grouping by model split one call's count from its
// spend. Both gateway series now carry the same llm.model.
func TestCallsAndCostShareTheServedModel(t *testing.T) {
	h := newHarness(t)
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	s, err := price.ParseSheet([]byte(sheet))
	require.NoError(t, err)
	h.gw = gateway.New(gateway.Config{Providers: providers{"alpha": h.a, "beta": h.b, "gamma": h.c}, Breaker: h.breaker,
		Pricer: s, Clock: h.timers, Timers: h.timers, Meter: mp.Meter("test")})
	// Asked for "alpha"; the provider served a different, dated name.
	h.a.plan = []step{{text: "ok", model: "deployment-7", usage: domain.Usage{Input: 1000, Output: 100}}}
	h.ok(policy())

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	models := map[string]string{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			d, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, p := range d.DataPoints {
				v, ok := p.Attributes.Value(telemetry.KeyLLMModel)
				require.True(t, ok, "%s is missing llm.model", m.Name)
				models[m.Name] = v.AsString()
			}
		}
	}
	require.Equal(t, "deployment-7", models["arbor.llm.calls"], "the call is counted by the model that served it, not the alias asked for")
	require.Equal(t, "deployment-7", models["arbor.llm.cost_micros"])
	assert.Equal(t, models["arbor.llm.calls"], models["arbor.llm.cost_micros"], "one call's count and its spend are the same model")
}

// The counters carry the call's bounded facets (node, app, definition)
// from its context, never the session or the agent.
func TestMetricsCarryTheCallsDims(t *testing.T) {
	h := newHarness(t)
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	h.gw = gateway.New(gateway.Config{Providers: providers{"alpha": h.a, "beta": h.b, "gamma": h.c}, Breaker: h.breaker,
		Clock: h.timers, Timers: h.timers, Meter: mp.Meter("test")})
	ctx := telemetry.WithFacets(context.Background(), telemetry.Facets{SessionID: "s1", AgentID: "a1", NodeID: "n1", DefinitionURN: "shop:main:2"})
	r := h.run(ctx, policy(), ask())
	require.NoError(t, r.err)

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	seen := 0
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if d, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, p := range d.DataPoints {
					seen++
					get := func(k attribute.Key) string { v, _ := p.Attributes.Value(k); return v.AsString() }
					assert.Equal(t, "n1", get(telemetry.KeyNodeID), m.Name)
					assert.Equal(t, "shop", get(telemetry.KeyBundleApp), m.Name)
					assert.Equal(t, "shop:main:2", get(telemetry.KeyDefinitionURN), m.Name)
					assert.False(t, p.Attributes.HasValue(telemetry.KeySessionID), m.Name)
					assert.False(t, p.Attributes.HasValue(telemetry.KeyAgentID), m.Name)
				}
			}
		}
	}
	assert.Positive(t, seen)
}

// A price stated in settings (ModelConfig.Price, tasks 30e) prices what the
// candidate served, a provider-returned figure aside: a local model priced
// at zero is priced, at zero, not unpriced.
func TestASettingsPricePricesTheCandidate(t *testing.T) {
	h := newHarness(t)
	zero := 0.0
	two, ten := 2.0, 10.0
	h.c.plan = []step{{text: "ok", usage: domain.Usage{Input: 1000, Output: 100}}}
	p := domain.ModelConfig{Model: "gamma", API: "chat", BaseURL: "http://c/v1",
		Price: &domain.ModelPrice{Input: &zero, Output: &zero, CacheRead: &zero, CacheWrite: &zero}}.Policy()
	r := h.ok(p)
	assert.True(t, r.resp.Cost.Priced, "priced at zero on purpose")
	assert.EqualValues(t, 0, r.resp.Cost.Total)
	assert.Equal(t, domain.CostFromSettings, r.resp.Cost.Source)

	h.c.plan = []step{{text: "ok", usage: domain.Usage{Input: 1000, Output: 100}}}
	p = domain.ModelConfig{Model: "gamma", API: "chat", BaseURL: "http://c/v1",
		Price: &domain.ModelPrice{Input: &two, Output: &ten, CacheRead: &zero, CacheWrite: &zero}}.Policy()
	r = h.ok(p)
	assert.EqualValues(t, 3000, r.resp.Cost.Total, "1000 at $2/M + 100 at $10/M")

	// absent cache rates bill at the input rate (field report 2026-10-28, decision 5)
	h.c.plan = []step{{text: "ok", usage: domain.Usage{CacheRead: 1000, CacheWrite: 500}}}
	r = h.ok(domain.ModelConfig{Model: "gamma", API: "chat", BaseURL: "http://c/v1",
		Price: &domain.ModelPrice{Input: &two, Output: &ten}}.Policy())
	assert.EqualValues(t, 2000, r.resp.Cost.CacheRead)
	assert.EqualValues(t, 1000, r.resp.Cost.CacheWrite)

	cost := int64(7)
	h.c.plan = []step{{text: "ok", cost: &cost}}
	r = h.ok(p)
	assert.Equal(t, domain.CostFromProvider, r.resp.Cost.Source, "what the provider billed wins")
}

// A price stated in settings prices the provider's own tools per 1,000 uses;
// a tool it does not list leaves the call unpriced.
func TestASettingsPricePricesServerTools(t *testing.T) {
	h := newHarness(t)
	one := 1.0
	price := &domain.ModelPrice{Input: &one, Output: &one, Tools: map[string]float64{"web_search": 10, "web_fetch": 0}}
	policy := domain.ModelConfig{Model: "gamma", API: "chat", BaseURL: "http://c/v1", Price: price}.Policy()

	h.c.plan = []step{{text: "ok", usage: domain.Usage{Input: 1000, ServerTools: map[string]int64{"web_search": 1, "web_fetch": 2}}}}
	r := h.ok(policy)
	require.True(t, r.resp.Cost.Priced)
	assert.EqualValues(t, 10_000, r.resp.Cost.Tools)
	assert.EqualValues(t, 11_000, r.resp.Cost.Total, "1000 input at $1/M and one search")

	h.c.plan = []step{{text: "ok", usage: domain.Usage{Input: 1000, ServerTools: map[string]int64{"code_execution": 1}}}}
	r = h.ok(policy)
	assert.False(t, r.resp.Cost.Priced, "a tool with no stated price is unpriced, never free")
}
