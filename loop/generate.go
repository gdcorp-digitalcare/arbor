package loop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// llmCallOf is a model call as the metrics account for it: what served
// (the candidate it had reached when it failed), how it ended, its usage.
// primaryProvider is the provider record the policy's primary names ("" for
// none): the model.provider facet of the call.
func primaryProvider(policy domain.ModelPolicy) string {
	if len(policy.Candidates) == 0 {
		return ""
	}
	return policy.Candidates[0].Provider
}

func llmCallOf(policy domain.ModelPolicy, resp *model.Response, events gatewayEvents, err error, took time.Duration) telemetry.LLMCall {
	c := telemetry.LLMCall{Outcome: "served", Latency: took}
	var cut *cutCall
	switch {
	case resp != nil && err == nil:
		c.Provider, c.Model = resp.Served.Provider, resp.Served.Model
		if r := resp.Served.Rank; r >= 0 && r < len(policy.Candidates) {
			c.ModelProvider = policy.Candidates[r].Provider
		}
		u := resp.Usage
		c.Input, c.Output, c.CacheRead, c.CacheWrite = u.Input, u.Output, u.CacheRead, u.CacheWrite
		return c
	case errors.As(err, &cut):
		c.Outcome = "cut"
	default:
		c.Outcome = "failed"
	}
	if n := len(events.fallbacks); n < len(policy.Candidates) {
		c.Provider, c.Model, c.ModelProvider = policy.Candidates[n].API, policy.Candidates[n].Model, policy.Candidates[n].Provider
	}
	return c
}

// generate makes the turn's next model call: journals the pending user
// items with the response (the assistant item carrying what served it, what
// it used and what it cost) and the digest of what the model saw.
//
// A new message may cancel the call (interrupt.go): under redirect the
// call is made again with it, as many times as the cap allows; under
// interrupt the error is errInterrupt and the turn ends.
func (r *run) generate(ctx context.Context, policy domain.ModelPolicy, call int) (*model.Response, error) {
	var req model.Request
	var digest *domain.StepDigest
	var resp *model.Response
	for {
		req, digest = r.request(ctx, policy)
		var err error
		r.gen.watching = true
		resp, err = r.call(ctx, "arbor.loop.call", policy, req, attribute.Int("loop.call", call))
		r.gen.watching = false
		var cut *cutCall
		if errors.As(err, &cut) {
			r.cut(ctx, cut.cause, cut.served, cut.streamed)
			if errors.Is(cut.cause, errInterrupt) {
				r.esc.hit = cut.in
				return nil, errInterrupt
			}
			r.redirect(ctx, cut.in, call)
			continue
		}
		if err != nil {
			return nil, err
		}
		break
	}
	// Every call says whether the tool set changed since the previous one
	// (the first of an activation: since the last committed one); the event
	// commits with this call's digest. Mid-turn, only progressive loading
	// changes it.
	r.announceTools(digest)
	// The response as journaled: the assistant message (or the first
	// output item) carries the accounting.
	output, calls := r.stamp(resp)
	items := append(append([]domain.Item(nil), r.conv.pending...), output...)
	r.conv.pending = nil
	cost := r.llmCost(resp)
	r.b.res.Meter = r.b.res.Meter.Plus(cost)
	r.overBudget(ctx, cost)                            // the client hears of a breach with this response
	cost = domain.MergeMeters(r.esc.takeCarry(), cost) // what redirected calls cost rides with this one
	r.noteRefusedReply(resp)
	fx := r.interimReply(ctx, resp)
	// the count of the calls commits with the response that journals them
	fx.stateChanged = calls
	if emptyCompletion(resp) {
		// the empty response adds nothing to the context: the runtime counts
		// the turn's failures since its last step that did
		fx.noProgress = emptyCompletionReason
	}
	if err := r.checkpointModel(ctx, items, cost, digest, fx); err != nil {
		return nil, &errCommit{err}
	}
	return resp, nil
}

// interimReply is the text a model wrote beside the tool calls of one
// response (D1, docs/2026-10-04-report-live-rpg-kernel.md): under loop.interim_text
// reply (the default) it is delivered as a `reply` outbox entry marked
// interim, committed with the model response, so before any of its calls
// runs, and through the leaked-call guard as a final reply is. Only an
// agent whose reply reaches the outbox (a root, or an exposed child)
// delivers one: a child's reply is its report. A response without calls
// is the final reply, the host's to emit.
func (r *run) interimReply(ctx context.Context, resp *model.Response) effects {
	if resp == nil || len(resp.Calls()) == 0 || pinnedParams(r.req.Turn.Session).Loop.InterimTextOrDefault() != domain.InterimReply {
		return effects{}
	}
	if r.agent.ParentID != "" && !domain.IsExposed(r.agent) {
		return effects{}
	}
	text, _ := r.screenReply(ctx, strings.TrimSpace(resp.Text()), false)
	if text = strings.TrimSpace(text); text == "" {
		return effects{}
	}
	r.b.audit(map[string]any{"event": "reply.interim", "chars": len(text)})
	return effects{sends: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: mustJSON(map[string]any{"text": text, "interim": true})}}}
}

// call makes one model call through the gateway: streams deltas to the
// client when the request streams, records fallbacks and retractions, and
// accounts for the response. The caller journals it. Every call, failed
// or not, is recorded as an exchange; r.gen.exchange is its ref until the next
// call (llmCost puts it on the cost record).
func (r *run) call(ctx context.Context, name string, policy domain.ModelPolicy, req model.Request, attrs ...attribute.KeyValue) (resp *model.Response, err error) {
	tc := r.req.Turn
	ctx, span := r.e.cfg.Tracer.Start(ctx, name, trace.WithAttributes(append(append(r.facets(), attrs...), telemetry.KeyModelProvider.String(primaryProvider(policy)))...))
	defer span.End()

	r.gen.calls++
	r.gen.exchange, r.gen.intercepted = "", ""
	r.gen.provider = primaryProvider(policy)
	started, call := r.e.cfg.Clock.Now(), r.gen.calls
	var events gatewayEvents
	defer func() {
		r.gen.exchange = r.recordExchange(ctx, name, policy, req, resp, events, err, started, call)
		r.e.cfg.Metrics.LLMCalled(ctx, r.metricDims(ctx), llmCallOf(policy, resp, events, err, r.e.cfg.Clock.Now().Sub(started)))
	}()

	// The call in flight is the turn's activity and has a deadline of its own
	// (callwatch.go): the parent ctx stays the turn's.
	wctx, callTimedOutBy, endWatch := r.e.watchCall(ctx, policy, tc.MarkActive)
	defer endWatch()
	// The turn's own call runs under a watch a new message may cancel
	// (interrupt.go).
	gctx, stop := wctx, func() (*domain.Interrupt, error) { return nil, nil }
	if r.gen.watching {
		gctx, stop = r.watch(wctx, false, false)
	}
	stopped := false
	halt := func() (*domain.Interrupt, error) {
		if stopped {
			return nil, nil
		}
		stopped = true
		return stop()
	}
	defer halt()
	var streamed strings.Builder
	// A segment that begins like a tag or a JSON object is held back until
	// it is classified: a leaked call never reaches the delta stream
	// (leakguard.go).
	held := r.leakFilter(req)
	forward := func(text string) {
		if text == "" {
			return
		}
		tc.Deltas.Delta(ctx, text)
		streamed.WriteString(text)
		r.gen.streamed = true
		r.leak.streamed += len(text)
	}
	// cutOff is the error of a call a signal cancelled, or nil.
	cutOff := func() error {
		in, cause := halt()
		if cause == nil || ctx.Err() != nil {
			return nil
		}
		served := ""
		if n := len(events.fallbacks); n < len(policy.Candidates) {
			served = policy.Candidates[n].Model
		}
		return &cutCall{in: in, cause: cause, served: served, streamed: streamed.String()}
	}
	// the model is shown a renamed tool by its model-facing name, and its
	// calls come back under the declared one (modelnames.go)
	names := namesOf(r.tools.list())
	// the call's credentials are its session's: a provider's reference
	// resolves at the app's and the partition's scope first
	sess := r.req.Turn.Session
	req.Credentials = domain.SecretContext{App: sess.App, Partition: sess.Partition}
	for ev, err := range r.generator(purposeOf(name), call).Generate(gctx, policy, names.request(req)) {
		if err != nil {
			if callTimedOutBy() {
				span.RecordError(err)
				return nil, callTimedOut(policy)
			}
			if cut := cutOff(); cut != nil {
				return nil, cut
			}
			span.RecordError(err)
			return nil, requestInvalid(err)
		}
		tc.MarkActive()
		switch ev.Type {
		case model.EventTextDelta:
			if req.Stream && tc.Deltas != nil {
				if held != nil {
					forward(held.push(ev.Delta))
				} else {
					forward(ev.Delta)
				}
			}
		case model.EventRetract:
			if ev.Retract != nil {
				events.retractions = append(events.retractions, *ev.Retract)
			}
			if held != nil {
				held.reset() // what it held was never streamed
			}
			if rk := ev.Retract.From.Rank; rk >= 0 && rk < len(policy.Candidates) {
				r.gen.provider = policy.Candidates[rk].Provider // the candidate whose text is withdrawn
			}
			r.retract(ctx, ev.Retract, streamed.String())
			streamed.Reset()
			r.leak.streamed = 0
		case model.EventFallback:
			if ev.Fallback != nil {
				events.fallbacks = append(events.fallbacks, *ev.Fallback)
			}
			r.fallback(ev.Fallback)
		case model.EventDone:
			if held != nil {
				forward(held.flush())
			}
			resp = ev.Response
			names.response(resp)
			stripResponse(resp) // a chat template's control tokens are not the reply (ctltokens.go)
		}
	}
	if resp == nil {
		if callTimedOutBy() {
			return nil, callTimedOut(policy)
		}
		if cut := cutOff(); cut != nil {
			return nil, cut
		}
		return nil, model.Malformed("loop", "the gateway ended without a response", nil)
	}
	// A signal that lost the race with the response cancelled nothing: the
	// response stands and the message merges at the next boundary.
	halt()
	r.stageBranch() // a replay that branched at this call says so with the step that journals it
	r.b.res.Calls++
	r.b.res.Usage = r.b.res.Usage.Add(resp.Usage)
	r.b.res.Cost = addCost(r.b.res.Cost, resp.Cost)
	r.b.res.Served = append(r.b.res.Served, resp.Served)
	if len(resp.Adjusted) > 0 {
		r.b.audit(map[string]any{"event": "model.adjusted", "served": resp.Served, "adjusted": resp.Adjusted})
	}
	return resp, nil
}

// CodeRequestInvalid is a model call the provider (or the adapter building
// it) rejected as malformed: the request is wrong, so the same request fails
// the same way on every attempt. A bug, not an outage; never retryable.
const CodeRequestInvalid = domain.CodeRequestInvalid

// requestInvalid wraps a provider's "invalid" failure as CodeRequestInvalid,
// not retryable, with the provider error kept as its cause; any other error
// is returned as it is (a transient one is the runtime's retry wake's).
func requestInvalid(err error) error {
	if model.ClassOf(err) != model.ClassInvalid {
		return err
	}
	reason := "the model request was rejected as invalid"
	if said := model.SentenceOf(err); said != "" {
		reason += ": " + said // the provider's own words, bounded and clean (model.SentenceOf)
	}
	return domain.New(CodeRequestInvalid, reason).WithCause(err).WithRetryable(false)
}

// stamp gives the response's items unique call ids and puts what served,
// what it used and what it cost on the assistant message (or, without one,
// on the first item). Unique in the conversation, not only the activation
// or the window: a provider that numbers each response's calls from zero
// (call_0) would otherwise give a later turn's call the id of an earlier
// one, and a call's id is its idempotency key (model.md §3.3). The
// provider's id stands while the window holds every call the agent made
// (the count its state keeps, domain.CallsState, defect pass P1) and the
// id is new to it; any other gets the loop's own, and once the window lost
// a call, every one does. A response replayed from a fork's record gets
// fresh ids: a fork is another run. It reports whether the response holds
// calls (the count changed: its checkpoint commits the state).
func (r *run) stamp(resp *model.Response) ([]domain.Item, bool) {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if !r.gen.seeded {
		r.gen.seeded = true
		var held int64
		for _, it := range r.conv.history {
			if it.Kind() == domain.ItemFunctionCall && it.CallID != "" {
				r.gen.ids[it.CallID] = true
				held++
			}
		}
		if cs := domain.AgentStateOf(r.agent.State).Calls; cs != nil {
			r.gen.count = cs.Count
		}
		r.gen.lost = held < r.gen.count
	}
	out := make([]domain.Item, 0, len(resp.Output))
	idx := 0
	for i, it := range resp.Output {
		if it.Kind() == domain.ItemFunctionCall {
			// a response answered from a fork's record carries the
			// origin's ids: the fork's calls are another run's, with
			// keys of their own
			if it.CallID == "" || r.gen.ids[it.CallID] || resp.Replayed != "" || r.gen.lost {
				it.CallID = fmt.Sprintf("%s:%d:%d:%d", r.agent.ID, r.agent.Epoch, r.b.res.Calls, idx)
				// the calls run from the response (resp.Calls()): they
				// carry the id the journal does, so the result pairs
				// with its call
				resp.Output[i].CallID = it.CallID
			}
			r.gen.ids[it.CallID] = true
			idx++
		}
		out = append(out, it)
	}
	if idx > 0 {
		r.gen.count += int64(idx)
		r.gen.counted = true
	}
	meta := &domain.ItemMeta{Served: &resp.Served, Usage: &resp.Usage, Cost: &resp.Cost, Exchange: r.gen.exchange, Intercepted: resp.Intercepted}
	for i := range out {
		if out[i].Kind() == domain.ItemMessage && out[i].Role == domain.RoleAssistant {
			out[i].Arbor = meta
			return out, idx > 0
		}
	}
	if len(out) > 0 {
		out[0].Arbor = meta
	}
	return out, idx > 0
}

// callCount is the calls the agent's loop has journaled as the turn has
// them, and whether the turn journaled any; called with r.b.mu held.
func (r *run) callCount() (int64, bool) { return r.gen.count, r.gen.counted }

// callsState puts the count of the calls the turn journaled in the agent's
// state; false when it journaled none (an end-of-turn stage).
func (r *run) callsState() bool {
	r.b.mu.Lock()
	n, counted := r.callCount()
	r.b.mu.Unlock()
	if !counted {
		return false
	}
	r.b.state = domain.UpdateAgentState(r.b.state, func(s *domain.AgentState) { s.Calls = &domain.CallsState{Count: n} })
	return true
}

// retract records that streamed output was withdrawn: in the audit always,
// and as a `retract` outbox event when the agent is exposed and its surface
// passes retractions on (the default: the client must withdraw the text).
// The event names the epoch whose streamed text is withdrawn.
func (r *run) retract(ctx context.Context, rt *model.Retract, seen string) {
	if rt == nil {
		return
	}
	text := rt.Text
	if text == "" {
		text = seen
	}
	r.b.audit(map[string]any{"event": "reply.retracted", "from": rt.From, "reason": rt.Reason, "class": rt.Class, "text": text})
	if r.req.Turn.Deltas != nil && r.cfg.exposure.ExposesRetract() {
		r.b.emit("retract", map[string]any{"text": text, "chars": len(text), "reason": rt.Reason, "epoch": r.agent.Epoch})
	}
	r.log.WarnContext(ctx, "reply retracted", slog.String("reason", rt.Reason), slog.Int("chars", len(text)),
		slog.String(string(telemetry.KeyModelProvider), r.gen.provider))
}

// fallback records that a candidate was passed over: in the audit always,
// and as a `fallback` outbox event only when the surface asks for it.
func (r *run) fallback(fb *model.Fallback) {
	if fb == nil {
		return
	}
	r.b.audit(map[string]any{"event": "model.fallback", "from": fb.From, "reason": fb.Reason,
		"class": fb.Class, "detail": fb.Detail, "usage": fb.Usage, "cost": fb.Cost})
	if r.req.Turn.Deltas != nil && r.cfg.exposure.ExposesFallback() {
		r.b.emit("fallback", map[string]any{"from": fb.From, "reason": fb.Reason, "class": fb.Class, "epoch": r.agent.Epoch})
	}
}
