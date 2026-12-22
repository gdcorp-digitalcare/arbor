// Package gateway is the model gateway (model.md §17): the component
// between the loop and the providers. Given a policy, it picks the first
// candidate that may be called, retries it before any output, falls back to
// the next when it cannot serve, withdraws output that streamed from a
// candidate that then failed, prices what was served, and records which
// candidate that was. Providers do none of this, so failure behavior is the
// same whatever API answers.
//
// It is a library in every node, not a service. External gateways are
// endpoints behind it.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/breaker"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/telemetry"
)

// Providers finds the provider for a candidate. It is where a deployment's
// providers are registered. ctx carries a settings
// reference's resolution (a secret store call, an env lookup) through to
// whatever SecretResolver the implementation uses.
type Providers interface {
	For(ctx context.Context, c domain.ModelConfig) (model.Provider, error)
}

// ScopedProviders is a Providers that resolves a candidate's references in
// the call's context (model.Request.Credentials): the node's registry
// (providers.Registry.ForIn). A Providers without it is asked For.
type ScopedProviders interface {
	ForIn(ctx context.Context, in domain.SecretContext, c domain.ModelConfig) (model.Provider, error)
}

// Timers is where the gateway gets its waits: backoff, attempt timeouts,
// the admission queue.
type Timers interface {
	After(d time.Duration) <-chan time.Time
}

// Config is what a gateway is built from. Every field but Jitter is
// required.
type Config struct {
	Providers Providers
	Breaker   breaker.Breaker
	Pricer    price.Pricer
	Clock     domain.Clock
	Timers    Timers
	// Jitter draws from [0, 1). A retry waits between half its backoff and
	// all of it. Nil draws the midpoint.
	Jitter func() float64
	// Tracer records one arbor.llm.generate span per attempt, carrying what
	// served, what it used and what it cost. Nil records nothing.
	Tracer trace.Tracer
	// Meter counts calls by outcome, cost by source, and unpriced calls
	// (telemetry.MetricLLM*). Nil counts nothing.
	Meter metric.Meter
}

// Gateway serves model calls under a policy.
type Gateway struct {
	cfg       Config
	calls     metric.Int64Counter
	cost      metric.Int64Counter
	unpriced  metric.Int64Counter
	admission *admission
	holds     *budgetHolds
	rates     *rateHolds
}

// New builds a gateway.
func New(cfg Config) *Gateway {
	if cfg.Jitter == nil {
		cfg.Jitter = func() float64 { return 0.5 }
	}
	if cfg.Pricer == nil {
		cfg.Pricer = price.Null{}
	}
	if cfg.Tracer == nil {
		cfg.Tracer = noop.NewTracerProvider().Tracer("arbor.llm")
	}
	if cfg.Meter == nil {
		cfg.Meter = metricnoop.NewMeterProvider().Meter("arbor.llm")
	}
	g := &Gateway{cfg: cfg, admission: newAdmission(cfg.Clock), holds: &budgetHolds{m: map[string]budgetHold{}}, rates: &rateHolds{m: map[string]rateHold{}}}
	g.calls, _ = cfg.Meter.Int64Counter(telemetry.MetricLLMCalls, metric.WithDescription("model call attempts by outcome"))
	g.cost, _ = cfg.Meter.Int64Counter(telemetry.MetricLLMCostMicros, metric.WithUnit("{micro_usd}"), metric.WithDescription("priced model spend"))
	g.unpriced, _ = cfg.Meter.Int64Counter(telemetry.MetricLLMUnpriced, metric.WithDescription("served calls no price was known for"))
	return g
}

// Why a candidate was passed over.
const (
	ReasonOpen      = "open"
	ReasonThrottled = "throttled"
	ReasonHalfOpen  = "half_open"
	ReasonSaturated = "saturated"
	ReasonFailed    = "failed"
	ReasonRefused   = "refused"
)

// BudgetHold is how long an endpoint that refused for a spent budget is
// left alone for the calling app: no call reaches it in that time however
// many arrive, and each is passed over with the refusal it answered. Short
// and fixed whatever the refusal says: a budget's resets_at may be weeks
// away while its owner may raise it in an hour, so resets_at is for the
// person and nothing waits on it; a Retry-After is honoured up to this
// bound. Five minutes keeps a topped-up tenant's wait short and an
// unchanged one's cost at one refused call per five minutes per endpoint
// (docs/model.md §3.2 "Fallback"). Node-local, as the breaker's throttle
// is; an operator's unpark releases the app's holds on the node that runs
// it (ReleaseBudget).
const BudgetHold = 5 * time.Minute

// RateLimitBackoff is the first wait before retrying a rate limit that
// named no time: longer than a transient failure's (the endpoint asked for
// less traffic), doubled per attempt within the policy's MaxBackoff.
const RateLimitBackoff = time.Second

// Exhausted is the failure of a call no candidate could serve. It unwraps
// to a candidate's failure, so its class is that failure's: the last one
// that was not a refusal of the request (invalid, context length) when
// there is one, since a candidate that only holds off or failed says the
// call may succeed later; the last refusal when every candidate refused.
// When nothing was even tried (every candidate open, throttled, or busy)
// it is a rate limit: come back later.
type Exhausted struct {
	Fallbacks []model.Fallback
	Last      error
	// Rate is the last rate limit that named a wait the call could not
	// wait out (a Retry-After past max_backoff): the wait the runtime
	// honours when rate limits are the whole story (ModelLimit).
	Rate error
}

func (e *Exhausted) Error() string {
	var parts []string
	for _, f := range e.Fallbacks {
		part := fmt.Sprintf("%s/%s: %s", f.From.Provider, f.From.Model, f.Reason)
		if f.Detail != "" {
			part += " (" + f.Detail + ")"
		}
		parts = append(parts, part)
	}
	return "model gateway: no candidate served the call: " + strings.Join(parts, "; ")
}

func (e *Exhausted) Unwrap() error { return e.Last }

// ModelLimit implements domain.ModelLimiter: a spent budget when every
// candidate passed over refused for budget (or was held for one), so
// nothing would answer otherwise later; a rate limit with its wait when
// every candidate was rate limited, throttled or out of budget and one
// named a wait the call could not wait out (Rate); no limit when anything
// else was part of the story (a candidate down, open, refusing the
// request), which is the runtime's retry wakes.
func (e *Exhausted) ModelLimit() (domain.ModelLimit, bool) {
	if len(e.Fallbacks) == 0 {
		return domain.ModelLimit{}, false
	}
	budget, rate := true, true
	for _, f := range e.Fallbacks {
		switch {
		case f.Class == model.ClassBudget:
		case f.Class == model.ClassRateLimited, f.Class == "" && f.Reason == ReasonThrottled:
			budget = false
		default:
			budget, rate = false, false
		}
	}
	switch {
	case budget:
		return domain.ModelLimitOf(e.Last)
	case rate && e.Rate != nil:
		return domain.ModelLimitOf(e.Rate)
	}
	return domain.ModelLimit{}, false
}

// budgetHolds are the endpoints a spent budget holds off, by endpoint and
// app (holdKey).
type budgetHolds struct {
	mu sync.Mutex
	m  map[string]budgetHold
}

type budgetHold struct {
	app   string
	until time.Time
	err   error // the refusal, the reason every pass in the hold gives
}

func holdKey(c domain.ModelConfig, app string) string { return c.EndpointKey() + "\x00" + app }

func (h *budgetHolds) held(key string, now time.Time) (error, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	b, ok := h.m[key]
	if !ok {
		return nil, false
	}
	if !now.Before(b.until) {
		delete(h.m, key)
		return nil, false
	}
	return b.err, true
}

func (h *budgetHolds) put(key, app string, until time.Time, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.m[key] = budgetHold{app: app, until: until, err: err}
}

// rateHolds are the rate limits that throttled a circuit with a wait the
// endpoint named, by circuit key: what a pass over the throttled circuit
// gives as its reason.
type rateHolds struct {
	mu sync.Mutex
	m  map[string]rateHold
}

type rateHold struct {
	until time.Time
	err   error
}

func (h *rateHolds) put(key string, until time.Time, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.m[key] = rateHold{until: until, err: err}
}

// left is the rate limit that throttles key, its Retry-After what is left
// of its wait at now; nil when none does.
func (h *rateHolds) left(key string, now time.Time) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, ok := h.m[key]
	if !ok {
		return nil
	}
	if !now.Before(r.until) {
		delete(h.m, key)
		return nil
	}
	var me *model.Error
	if !errors.As(r.err, &me) {
		return nil
	}
	cp := *me
	cp.RetryAfter, cp.RetryAt = r.until.Sub(now), time.Time{}
	return &cp
}

// ReleaseBudget ends every budget hold of app on this node: an operator
// unparked one of its actors, so its budget may have been raised.
func (g *Gateway) ReleaseBudget(app string) {
	g.holds.mu.Lock()
	defer g.holds.mu.Unlock()
	for k, b := range g.holds.m {
		if b.app == app {
			delete(g.holds.m, k)
		}
	}
}

// errTimedOut is the cause of an attempt the policy's timeout ended.
var errTimedOut = errors.New("the attempt timed out")

// call is the state of one Generate.
type call struct {
	g      *Gateway
	policy domain.ModelPolicy
	req    model.Request
	yield  func(model.Event, error) bool

	started     bool // EventStarted went out
	stopped     bool // the consumer stopped listening
	fallbacks   []model.Fallback
	retractions []model.Retract
	last        error
	lastServing error // the last failure that was not a refusal of the request
	lastRate    error // the last rate limit whose wait the call could not wait out
}

// Generate serves one model call. It yields the serving candidate's events,
// with an EventFallback for each candidate passed over and an EventRetract
// when streamed output is withdrawn, and ends with one EventDone whose
// Response names what served and what it cost, or with an error.
func (g *Gateway) Generate(ctx context.Context, policy domain.ModelPolicy, req model.Request) iter.Seq2[model.Event, error] {
	return func(yield func(model.Event, error) bool) {
		if len(policy.Candidates) == 0 {
			yield(model.Event{}, model.Invalid("gateway", "the policy names no model"))
			return
		}
		c := &call{g: g, policy: policy, req: req, yield: yield}
		c.run(ctx)
	}
}

func (c *call) emit(ev model.Event) bool {
	if c.stopped {
		return false
	}
	if !c.yield(ev, nil) {
		c.stopped = true
		return false
	}
	return true
}

func (c *call) fail(err error) {
	if !c.stopped {
		c.stopped = true
		c.yield(model.Event{}, err)
	}
}

// pass records that a candidate did not serve and announces it.
func (c *call) pass(from domain.Served, reason string, cause error) bool {
	f := model.Fallback{From: from, Reason: reason}
	if cause != nil {
		f.Class = model.ClassOf(cause)
		f.Detail = cause.Error()
		c.last = cause
		if !refusesRequest(f.Class) {
			c.lastServing = cause
		}
		if reason == ReasonThrottled && f.Class == model.ClassRateLimited {
			c.lastRate = cause
		}
	}
	return c.passed(f)
}

func (c *call) passed(f model.Fallback) bool {
	c.fallbacks = append(c.fallbacks, f)
	return c.emit(model.Event{Type: model.EventFallback, Fallback: &f})
}

func (c *call) run(ctx context.Context) {
	busy := -1 // the first candidate that was only busy, when nothing else could be tried
	for rank := range c.policy.Candidates {
		done, waitable := c.candidate(ctx, rank, false)
		if done || c.stopped {
			return
		}
		if waitable && busy < 0 {
			busy = rank
		}
	}
	// Nothing served. If a candidate was passed over only for being busy
	// and the policy allows a queue, wait for it.
	if busy >= 0 && c.last == nil {
		if done, _ := c.candidate(ctx, busy, true); done || c.stopped {
			return
		}
	}
	last := c.last
	if c.lastServing != nil {
		last = c.lastServing
	}
	if last == nil {
		last = &model.Error{Provider: "gateway", Class: model.ClassRateLimited, Message: "no candidate is available"}
	}
	c.fail(&Exhausted{Fallbacks: c.fallbacks, Last: last, Rate: c.lastRate})
}

// candidate tries one candidate. done reports that the call is over
// (served, or failed for good); waitable that the candidate was passed
// over only because its endpoint had no free slot.
func (c *call) candidate(ctx context.Context, rank int, queue bool) (done, waitable bool) {
	g := c.g
	cand := c.policy.Candidates[rank]
	from := domain.Served{Provider: cand.API, Record: cand.Provider, Model: cand.Model, Rank: rank}

	var provider model.Provider
	var err error
	if sp, ok := g.cfg.Providers.(ScopedProviders); ok {
		provider, err = sp.ForIn(ctx, c.req.Credentials, cand)
	} else {
		provider, err = g.cfg.Providers.For(ctx, cand)
	}
	if err != nil {
		return !c.pass(from, ReasonFailed, model.Invalid("gateway", "no provider for the candidate: "+err.Error())), false
	}
	from.Provider = provider.Name()

	// A spent budget holds the endpoint for the calling app: passed over
	// with the refusal it answered, nothing asked.
	hold := holdKey(cand, c.req.Credentials.App)
	if refusal, held := g.holds.held(hold, g.cfg.Clock.Now()); held {
		return !c.pass(from, ReasonThrottled, refusal), false
	}

	release, free, ok := g.admission.acquire(cand.EndpointKey(), cand.Limits)
	if !ok && queue && free != nil && cand.Limits != nil && cand.Limits.MaxQueue > 0 {
		limit := g.cfg.Timers.After(cand.Limits.MaxQueue.D())
		for !ok {
			select {
			case <-ctx.Done():
				c.fail(ctx.Err())
				return true, false
			case <-limit:
				return false, false
			case <-free:
				release, free, ok = g.admission.acquire(cand.EndpointKey(), cand.Limits)
				if !ok && free == nil {
					return false, false
				}
			}
		}
		// It waited and got in: it was never passed over.
		c.fallbacks = dropSaturated(c.fallbacks, rank)
	}
	if !ok {
		if queue {
			return false, false
		}
		return !c.pass(from, ReasonSaturated, nil), free != nil
	}
	defer release()

	key := cand.CircuitKey()
	permit, state, ok := g.cfg.Breaker.Allow(key)
	if !ok {
		// throttled by a rate limit that named its wait: passed over with
		// that refusal and what is left of its wait, so the call's failure
		// still says when to come back
		var cause error
		if state == breaker.Throttled {
			cause = g.rates.left(key, g.cfg.Clock.Now())
		}
		return !c.pass(from, string(state), cause), false
	}
	outcome := breaker.Ignored // until the candidate proves otherwise
	defer func() { permit(outcome) }()

	strategy := c.policy.Strategy
	for attempt := 1; ; attempt++ {
		res := c.attempt(ctx, provider, cand, from, attempt)
		switch {
		case c.stopped:
			return true, false
		case res.err == nil && res.refused && strategy.FallbackOnRefusal && rank < len(c.policy.Candidates)-1:
			// A refusal is an answer, and nothing against the endpoint.
			outcome = breaker.Success
			if !c.retract(res, from, ReasonRefused, nil) {
				return true, false
			}
			return !c.passed(model.Fallback{From: res.resp.Served, Reason: ReasonRefused, Usage: &res.resp.Usage, Cost: &res.resp.Cost}), false
		case res.err == nil:
			outcome = breaker.Success
			c.finish(res.resp, from, attempt)
			return true, false
		case ctx.Err() != nil:
			c.fail(ctx.Err())
			return true, false
		}

		class := model.ClassOf(res.err)
		switch class {
		case model.ClassContentFilter:
			// The request's content is what is refused; another model
			// would read the same text.
			c.fail(res.err)
			return true, false
		case model.ClassInvalid, model.ClassContextLength:
			// This candidate refuses the request (its API's shape, its
			// window); the next speaks another API or has another window.
			// Not retried, nothing against the endpoint (tasks 28b).
			if !c.retract(res, from, ReasonFailed, res.err) {
				return true, false
			}
			return !c.pass(from, ReasonFailed, res.err), false
		case model.ClassBudget:
			// The budget, the allowance or the credits are spent: retrying
			// cannot help. Hold the endpoint for the calling app for a short
			// while (BudgetHold, or a shorter Retry-After), without counting
			// a failure, and move on (tasks 25b).
			if !c.retract(res, from, ReasonFailed, res.err) {
				return true, false
			}
			d := BudgetHold
			if wait := c.waitOf(res.err); wait > 0 {
				d = min(wait, BudgetHold)
			}
			g.holds.put(hold, c.req.Credentials.App, g.cfg.Clock.Now().Add(d), res.err)
			return !c.pass(from, ReasonFailed, res.err), false
		}
		if res.streamed != "" {
			if !strategy.Retract {
				c.fail(res.err)
				return true, false
			}
			if !c.retract(res, from, ReasonFailed, res.err) {
				return true, false
			}
		}

		var wait time.Duration
		retry := attempt <= strategy.Retries
		switch class {
		case model.ClassAuth:
			retry = false
		case model.ClassRateLimited:
			if after := c.waitOf(res.err); after > 0 {
				if after <= strategy.MaxBackoff && retry {
					wait = after
					break
				}
				// The endpoint said when to come back, and it is not soon:
				// leave it alone until then and move on. Not a failure.
				g.cfg.Breaker.Throttle(key, after)
				g.rates.put(key, g.cfg.Clock.Now().Add(after), res.err)
				c.lastRate = res.err
				return !c.pass(from, ReasonFailed, res.err), false
			}
			if retry {
				wait = c.backoffFrom(max(RateLimitBackoff, strategy.Backoff), attempt)
			}
		}
		if !retry {
			outcome = breaker.Failure
			return !c.pass(from, ReasonFailed, res.err), false
		}
		if wait == 0 {
			wait = c.backoff(attempt)
		}
		select {
		case <-ctx.Done():
			c.fail(ctx.Err())
			return true, false
		case <-g.cfg.Timers.After(wait):
		}
	}
}

func dropSaturated(fs []model.Fallback, rank int) []model.Fallback {
	out := fs[:0]
	for _, f := range fs {
		if f.From.Rank == rank && f.Reason == ReasonSaturated {
			continue
		}
		out = append(out, f)
	}
	return out
}

// refusesRequest says a failure is a candidate refusing the request itself
// (its shape, its length), which says nothing about whether the call could
// be served later or elsewhere.
func refusesRequest(c model.Class) bool {
	return c == model.ClassInvalid || c == model.ClassContextLength
}

// waitOf is the wait a failure asked for: its Retry-After in seconds, or
// the time until its Retry-After date by the gateway's clock; 0 for none.
func (c *call) waitOf(err error) time.Duration {
	var me *model.Error
	if !errors.As(err, &me) {
		return 0
	}
	if me.RetryAfter > 0 {
		return me.RetryAfter
	}
	if !me.RetryAt.IsZero() {
		if d := me.RetryAt.Sub(c.g.cfg.Clock.Now()); d > 0 {
			return d
		}
	}
	return 0
}

// backoff is the wait before the retry that follows attempt: the policy's
// backoff doubled per attempt up to its ceiling, then between half of that
// and all of it.
func (c *call) backoff(attempt int) time.Duration {
	return c.backoffFrom(c.policy.Strategy.Backoff, attempt)
}

// backoffFrom is backoff from another first wait.
func (c *call) backoffFrom(d time.Duration, attempt int) time.Duration {
	s := c.policy.Strategy
	for i := 1; i < attempt && d < s.MaxBackoff; i++ {
		d *= 2
	}
	d = min(d, s.MaxBackoff)
	j := c.g.cfg.Jitter()
	if j < 0 || j > 1 {
		j = 0.5
	}
	return d/2 + time.Duration(float64(d/2)*j)
}

// attempted is how one attempt went.
type attempted struct {
	resp     *model.Response
	err      error
	streamed string // the text that reached the consumer
	refused  bool
}

// attempt calls the provider once, forwarding its events.
func (c *call) attempt(ctx context.Context, provider model.Provider, cand domain.ModelConfig, from domain.Served, n int) attempted {
	req := c.req
	req.Model = cand.Model
	req.Temperature, req.TopP = cand.Temperature, cand.TopP
	req.MaxTokens, req.Reasoning = cand.MaxTokens, cand.Reasoning
	req.Options = cand.OptionsFor()         // only its own API's entry: an Anthropic option never reaches an OpenAI fallback
	req.ServerTools = cand.ServerToolsFor() // likewise its own API's list
	req.Structured = cand.Structured        // how this candidate is asked for a typed reply (model.Structured)
	// What the candidate's model accepts, when the pricer knows it (the
	// price sheet's efforts): the provider rounds a level it lacks down.
	req.Efforts = nil
	if pf, ok := c.g.cfg.Pricer.(price.Profiler); ok {
		req.Efforts, _ = pf.Efforts(ctx, price.Request{Provider: from.Provider, Model: cand.Model, At: c.g.cfg.Clock.Now()})
	}

	// The domain facets come with the context (telemetry.WithFacets): the
	// gateway knows no session, but its spans are found by one.
	ctx, span := c.g.cfg.Tracer.Start(ctx, "arbor.llm.generate", trace.WithAttributes(append(telemetry.FacetsFrom(ctx).Attributes(),
		telemetry.KeyLLMProvider.String(from.Provider), telemetry.KeyModelProvider.String(cand.Provider), telemetry.KeyLLMRequestModel.String(cand.Model),
		telemetry.KeyLLMCandidateRank.Int(from.Rank), telemetry.KeyLLMAttempt.Int(n))...))
	var out attempted
	defer func() { c.endAttempt(ctx, span, out, from, cand.Provider, cand.Model) }()

	actx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// The attempt's bound is an idle bound: no event from the provider for
	// IdleTimeout fails it over, and every event resets it. A request that
	// does not stream has none: its provider says nothing until its whole
	// answer is ready, and the call's own deadline bounds it.
	reset := func() {}
	if t := c.policy.Strategy.IdleTimeout; t > 0 && req.Stream {
		// a bound handed to the watcher, with the number of the event that
		// armed it (0: the attempt's start)
		type bound struct {
			at int64
			ch <-chan time.Time
		}
		next := make(chan bound, 1)
		stop := make(chan struct{})
		defer close(stop)
		var events atomic.Int64 // events yielded, counted before their bound is armed
		cur := bound{ch: c.g.cfg.Timers.After(t)}
		go func() {
			for {
				select {
				case <-cur.ch:
					// An event is counted before its bound is armed and the
					// bound is handed over only after, so a count above the
					// current bound's means an event whose bound is on its
					// way: the attempt is alive, and the watcher waits for it
					// instead of cutting the call (the old bound's firing in
					// the moment between arming and handing over).
					if events.Load() == cur.at {
						cancel(errTimedOut)
						return
					}
					select {
					case cur = <-next:
					case <-stop:
						return
					}
				case cur = <-next:
				case <-stop:
					return
				}
			}
		}()
		reset = func() {
			n := events.Add(1)
			fresh := bound{at: n, ch: c.g.cfg.Timers.After(t)}
			select {
			case <-next: // the newest replaces one not yet taken
			default:
			}
			next <- fresh
		}
	}

	var text strings.Builder
	for ev, err := range provider.Generate(actx, req) {
		if err != nil {
			out.err = err
			break
		}
		reset() // every event the provider yields is a sign of life
		switch ev.Type {
		case model.EventProgress:
			continue // a sign of life and nothing to show: forwarded to no one
		case model.EventStarted:
			if c.started {
				continue
			}
			c.started = true
		case model.EventTextDelta:
			text.WriteString(ev.Delta)
		case model.EventDone:
			out.resp = ev.Response
			continue // the gateway sends its own, once it knows the cost
		}
		if !c.emit(ev) {
			break
		}
	}
	out.streamed = text.String()
	switch {
	case c.stopped:
	case errors.Is(context.Cause(actx), errTimedOut) && ctx.Err() == nil:
		out.err = &model.Error{Provider: from.Provider, Class: model.ClassTransient,
			Message: fmt.Sprintf("attempt %d: no event from the provider for %s", n, c.policy.Strategy.IdleTimeout), Cause: errTimedOut}
		out.resp = nil
	case out.err == nil && out.resp == nil:
		out.err = model.Malformed(from.Provider, "the provider ended without a response", nil)
	case out.err == nil:
		out.refused = out.resp.Finish == model.FinishContentFilter
		c.account(span, out.resp, from, cand.Price)
	}
	return out
}

// account says what served the response and what it cost, on the response
// and on the attempt's span.
func (c *call) account(span trace.Span, resp *model.Response, from domain.Served, stated *domain.ModelPrice) {
	served := from
	if resp.Model != "" {
		served.Model = resp.Model
	}
	resp.Served = served
	resp.Cost = c.price(resp, from, stated)
	attrs := []attribute.KeyValue{telemetry.KeyLLMModel.String(served.Model), telemetry.KeyCostSource.String(resp.Cost.Source)}
	if resp.Cost.Priced {
		attrs = append(attrs, telemetry.KeyCostMicros.Int64(resp.Cost.Total))
	}
	if resp.Cost.SheetVersion != "" {
		attrs = append(attrs, telemetry.KeyCostSheetVersion.String(resp.Cost.SheetVersion))
	}
	span.SetAttributes(attrs...)
}

// retract withdraws what an attempt streamed, if anything.
func (c *call) retract(res attempted, from domain.Served, reason string, cause error) bool {
	if res.streamed == "" {
		return true
	}
	r := model.Retract{From: from, Text: res.streamed, Reason: reason}
	if cause != nil {
		r.Class = model.ClassOf(cause)
	}
	c.retractions = append(c.retractions, r)
	return c.emit(model.Event{Type: model.EventRetract, Retract: &r})
}

// finish prices the response, says what served it, and ends the call.
func (c *call) finish(resp *model.Response, from domain.Served, attempts int) {
	resp.Attempts = attempts
	resp.Fallbacks, resp.Retractions = c.fallbacks, c.retractions
	c.emit(model.Event{Type: model.EventDone, Response: resp})
}

// endAttempt closes an attempt's span with how it went.
// endAttempt closes the attempt's span and counts the attempt: every
// attempt once by outcome, and a served one's cost by source (or as
// unpriced).
func (c *call) endAttempt(ctx context.Context, span trace.Span, out attempted, from domain.Served, providerName, requestModel string) {
	defer span.End()
	// every series carries the provider record the candidate named
	dims := append(metricDims(ctx), telemetry.KeyModelProvider.String(providerName))
	// Every series below (calls, cost, unpriced) stamps llm.model with the
	// same value: what served, falling back to what was asked for only when
	// nothing served (failed or aborted). A split model dimension put one
	// model's calls and its cost on two different rows (the soak rerun,
	// 2026-10-02): error_rate, cost per call and latency per call all need
	// the count and the spend together.
	switch {
	case out.err != nil:
		span.RecordError(out.err)
		span.SetStatus(codes.Error, "attempt failed")
		attrs := append([]attribute.KeyValue{telemetry.KeyLLMProvider.String(from.Provider), telemetry.KeyLLMModel.String(requestModel)}, dims...)
		if class := model.ClassOf(out.err); class != "" {
			span.SetAttributes(telemetry.KeyLLMErrorClass.String(string(class)))
			attrs = append(attrs, telemetry.KeyLLMErrorClass.String(string(class)))
		}
		span.SetAttributes(telemetry.KeyLLMOutcome.String("failed"))
		c.g.calls.Add(ctx, 1, metric.WithAttributes(append(attrs, telemetry.KeyLLMOutcome.String("failed"))...))
	case out.resp != nil:
		u := out.resp.Usage
		outcome := "served"
		if out.refused {
			outcome = "refused"
		}
		span.SetAttributes(
			telemetry.KeyLLMOutcome.String(outcome), telemetry.KeyLLMFinish.String(string(out.resp.Finish)),
			telemetry.KeyUsageInput.Int64(u.Input), telemetry.KeyUsageOutput.Int64(u.Output),
			telemetry.KeyUsageCacheRead.Int64(u.CacheRead), telemetry.KeyUsageCacheWrite.Int64(u.CacheWrite),
			telemetry.KeyUsageReasoning.Int64(u.Reasoning))
		served := out.resp.Served.Model
		if served == "" {
			served = requestModel
		}
		attrs := append([]attribute.KeyValue{telemetry.KeyLLMProvider.String(from.Provider), telemetry.KeyLLMModel.String(served)}, dims...)
		c.g.calls.Add(ctx, 1, metric.WithAttributes(append(attrs, telemetry.KeyLLMOutcome.String(outcome))...))
		costAttrs := append([]attribute.KeyValue{telemetry.KeyLLMProvider.String(from.Provider), telemetry.KeyLLMModel.String(served)}, dims...)
		if out.resp.Cost.Priced {
			c.g.cost.Add(ctx, out.resp.Cost.Total, metric.WithAttributes(append(costAttrs, telemetry.KeyCostSource.String(out.resp.Cost.Source))...))
		} else {
			c.g.unpriced.Add(ctx, 1, metric.WithAttributes(costAttrs...))
		}
	default:
		attrs := append([]attribute.KeyValue{telemetry.KeyLLMProvider.String(from.Provider), telemetry.KeyLLMModel.String(requestModel)}, dims...)
		c.g.calls.Add(ctx, 1, metric.WithAttributes(append(attrs, telemetry.KeyLLMOutcome.String("aborted"))...))
	}
}

// metricDims are the bounded facets of the call's context the counters
// carry (telemetry.Dims): the node, the app, the definition, the session's
// kind (the stats leave a replay's calls out by it). Never the session or
// the agent.
func metricDims(ctx context.Context) []attribute.KeyValue {
	f := telemetry.FacetsFrom(ctx)
	app := f.BundleApp
	if app == "" {
		app, _, _, _ = domain.ParseDefinitionURN(f.DefinitionURN)
	}
	return telemetry.Dims{Node: f.NodeID, App: app, Definition: f.DefinitionURN, Kind: f.SessionKind}.Attributes()
}

// price is what the call cost: the provider's figure when it returned one,
// the candidate's price from settings when it states one (tasks 30e), a
// pricer's otherwise. It is looked up by the model that served and then by
// the one asked for, since a provider may report a name no sheet lists.
func (c *call) price(resp *model.Response, from domain.Served, stated *domain.ModelPrice) domain.Cost {
	if resp.CostMicros != nil {
		return domain.Cost{Priced: true, Total: *resp.CostMicros, Source: domain.CostFromProvider}
	}
	if stated != nil {
		return statedCost(*stated, resp.Usage)
	}
	// Pricing must never fail a call that was served.
	ctx := context.Background()
	at := c.g.cfg.Clock.Now()
	for _, name := range []string{resp.Model, from.Model} {
		if name == "" {
			continue
		}
		cost, err := c.g.cfg.Pricer.Price(ctx, price.Request{Provider: from.Provider, Model: name, Usage: resp.Usage, At: at})
		if err == nil && cost.Priced {
			return cost
		}
	}
	return domain.Unpriced()
}

// statedCost prices usage at a settings price (dollars per million tokens):
// micro-dollars per bucket, reasoning reported at the output rate and not
// added again, as a sheet prices it. An absent cache bucket is the input
// rate (domain.ModelPrice.Effective); input and output are required. A use
// of a server tool the price does not list leaves the call unpriced.
func statedCost(p domain.ModelPrice, u domain.Usage) domain.Cost {
	p = p.Effective()
	at := func(tokens int64, perMillion *float64) int64 {
		if perMillion == nil {
			return 0
		}
		return int64(math.Round(float64(tokens) * *perMillion))
	}
	tools, ok := domain.ServerToolMicros(u.ServerTools, p.Tools)
	if !ok {
		return domain.Unpriced() // a tool used with no stated price: unknown, never free
	}
	c := domain.Cost{Priced: true, Source: domain.CostFromSettings,
		Input: at(u.Input, p.Input), Output: at(u.Output, p.Output), CacheRead: at(u.CacheRead, p.CacheRead),
		CacheWrite: at(u.CacheWrite, p.CacheWrite), Reasoning: at(u.Reasoning, p.Output), Tools: tools}
	c.Total = c.Input + c.Output + c.CacheRead + c.CacheWrite + c.Tools
	return c
}
