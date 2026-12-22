package loop

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/jsonschema"
	"github.com/loaapp/arbor/telemetry"
)

// callPlan is one tool call of a response as the per-call stages decide it
// (pipeline.beforeCall), and what it came to.
type callPlan struct {
	c    domain.Item
	tool domain.LoopTool
	// key is the call's tool and canonical arguments (the repeated-failure
	// guard's); verdict the policy's (an approve rule holds the call).
	key     string
	verdict guardVerdict
	// What the stages decided: run it; answered without running, with out
	// (a fork's record or stub) or, when not answered, with result; held
	// (not journaled: it waits), with hold to ask for unless it stays held
	// from before; holdsRest, it and every call after it wait for approval.
	run       bool
	answered  bool
	result    domain.Item
	held      bool
	holds     []heldReq
	holdsRest bool
	// afterRun says a run call comes before this call in its response
	// (a load there is not applied: callLoadAfterRun).
	afterRun bool
	// What it came to: the outcome, what it staged (merged in call order),
	// and whether a new message cancelled it (interrupt.go).
	out         outcome
	fx          effects
	interrupted bool
}

// job says the call has an outcome to journal: it ran, or a fork answered
// it.
func (p *callPlan) job() bool { return p != nil && (p.run || p.answered) }

// reshaped says the call was answered in its handler's place by a tool
// whose hooks or output schema still hold over the answer, or by an
// intercept runTool computes (generate, fuzz, fault).
func (p *callPlan) reshaped() bool {
	return p != nil && p.answered && (p.tool.Shaped() || p.out.by != nil)
}

// execute runs the tool calls of one model response together (Promise.all:
// every call settles, then the results are journaled in call order, one
// checkpoint each, so the journal and the resume reads exactly as if they
// had run one by one). The before-call stages judge each call before any is
// dispatched, against the failures of earlier responses; a tool that ends
// the turn (join) does so once every call of the response has settled. A
// call that is held (held.go: a client tool's, one that waits for approval,
// one whose tool returned a hold) is journaled unanswered, and the turn
// ends on this step.
func (r *run) execute(ctx context.Context, calls []domain.Item) (stop bool, err error) {
	plans, holdAt := r.judge(ctx, calls)
	interrupted, err := r.dispatch(ctx, plans)
	if err != nil {
		return false, err // the turn's failure: nothing of this response is journaled
	}
	r.settle(ctx, plans)

	// Whether this response ends the turn is known once every call has
	// settled: a turn-ending call (join) that did not fail and found
	// something to wait for (effects.continues), or a held call.
	// Then this is the turn's final step (ending): its results commit with
	// what its calls staged (the join's record and deadline wake, the
	// holds) in the host's final commit, never in a checkpoint before it
	// (model.md §7.2 "The step is the only unit").
	anyHeld := holdAt < len(calls)
	for i, p := range plans {
		if i < holdAt && p.job() && !p.held && !p.interrupted && !p.out.failed && p.tool.Annotations.EndsTurn && !p.out.fx.continues {
			stop = true
		}
		anyHeld = anyHeld || (p != nil && p.held)
	}
	stop = stop || anyHeld
	r.b.ending = r.b.ending || stop
	if err := r.journalCalls(ctx, calls, plans, holdAt); err != nil {
		return false, err
	}
	return stop || interrupted, nil
}

// judge runs the before-call stages over each call, in call order:
// answered without running, held, or to run. holdAt is the first call that
// waits for approval before it runs: the calls before it run, it and every
// call after it wait, unanswered and unjudged (their plans are nil).
func (r *run) judge(ctx context.Context, calls []domain.Item) (plans []*callPlan, holdAt int) {
	plans = make([]*callPlan, len(calls))
	afterRun := false
	for i, c := range calls {
		p := &callPlan{c: c, afterRun: afterRun}
		afterRun = afterRun || c.Name == domain.RunToolName
		v := goOn
		for _, s := range pipeline.beforeCall {
			if v = s.fn(ctx, r, p); v != goOn {
				break
			}
		}
		switch {
		case v == holdCall && p.holdsRest:
			return plans, i
		case v == holdCall:
			p.held = true
		case v == goOn:
			p.run = true
		}
		plans[i] = p
	}
	return plans, len(calls)
}

// dispatch makes the recorded calls of the plans that run, in call order,
// at most MaxParallelTools in flight: the slot is taken here, so with a
// bound of one the calls run one after another. Execution touches nothing
// of the run outside the builder's mu (see runTool). The calls run under a
// watch an interrupt may cancel (never a redirect); a spawn among them
// counts as a live child. A call's failure that is not a tool's error is
// the turn's, unless an interrupt cancelled it: then it is answered as
// interrupted, its staging dropped.
//
// A response with a run call runs its loads first (tool_load, tool_unload,
// skill_load, skill_unload: the ones before the run call, a later one is
// not applied), and the rest once they settled: the program starts on the
// table they made and keeps it (model.md §3.3 "The run tool"). A response
// with a spawn runs its send, join and close calls once the rest settled
// (namesChildren): a child they name by the name a spawn beside them gave
// is known by then. A response with a remember or a forget runs its recalls
// once the rest settled: a recall reads what a write beside it wrote, as
// it would one step later (the module writes at the call, not at the
// commit).
func (r *run) dispatch(ctx context.Context, plans []*callPlan) (interrupted bool, err error) {
	spawning, running, writing := false, false, false
	for _, p := range plans {
		if p != nil && p.run && p.c.Name == "spawn" {
			spawning = true
		}
		if p != nil && p.run && (p.c.Name == rememberToolName || p.c.Name == forgetToolName) {
			writing = true
		}
		if p != nil && p.run && p.c.Name == domain.RunToolName {
			running = true
		}
	}
	tctx, stopWatch := r.watch(ctx, true, spawning)
	slots := make(chan struct{}, r.cfg.maxParallel)
	var wg sync.WaitGroup
	// the call's wave: the loads first under a run call, the calls that name
	// children (namesChildren) after the spawns beside them
	waveOf := func(name string) int {
		switch {
		case running && loadsTools(name):
			return 0
		case spawning && namesChildren(name):
			return 2
		case writing && name == recallToolName:
			return 2
		}
		return 1
	}
	wave := func(n int) {
		for _, p := range plans {
			if p == nil || !(p.run || p.reshaped()) || waveOf(p.c.Name) != n {
				continue
			}
			slots <- struct{}{}
			wg.Add(1)
			go func(p *callPlan) {
				defer wg.Done()
				defer func() { <-slots }()
				r.dispatchOne(tctx, p)
			}(p)
		}
		wg.Wait()
	}
	for n := 0; n <= 2; n++ {
		wave(n)
	}
	hit, cause := stopWatch()
	interrupted = errors.Is(cause, errInterrupt) && ctx.Err() == nil
	for _, p := range plans {
		if !p.job() || p.out.err == nil {
			continue
		}
		if interrupted {
			// cancelled by the new message: answered, its staging dropped
			p.out, p.fx, p.interrupted = interruptedOutcome(p.c.Name), effects{}, true
			continue
		}
		return false, p.out.err
	}
	if interrupted {
		r.esc.hit = hit
	}
	return interrupted, nil
}

// dispatchOne makes the recorded call of one plan that runs, or runs its
// tool's hooks and output schema over the answer in its handler's place
// (runTool). A tool runs here, off the turn's goroutine and out of reach
// of the runtime's recover: its panic is the turn's failure (a crash),
// never the node's. A program's inner call is dispatched here too
// (program.go).
func (r *run) dispatchOne(ctx context.Context, p *callPlan) {
	defer func() {
		if v := recover(); v != nil {
			r.log.ErrorContext(ctx, "a tool panicked; the turn ends as a crash", slog.String("tool", p.c.Name), slog.Any("panic", v), slog.String("stack", string(debug.Stack())))
			p.out = outcome{err: fmt.Errorf("tool %s panicked: %v", p.c.Name, v)}
		}
	}()
	if p.run {
		p.out = r.runTool(ctx, &p.fx, p.tool, p.c, nil)
		return
	}
	// answered in the handler's place: the hooks and the output schema
	// still hold (runTool)
	answer := p.out
	p.out = r.runTool(ctx, &p.fx, p.tool, p.c, &answer)
}

// settle reads what the calls that ran came to. A call whose tool returned a
// hold (ToolCall.NeedsApproval, Pending) is held and not journaled. What it
// staged depends on the hold: an approval or a client hold runs the tool
// again when answered, so what this run staged is dropped (the answered run
// stages it once); a pending hold (external work) never runs the tool
// again, its completion is the result, so what it staged (sends, spawns,
// labels, events) commits with the step that records the hold: a handler
// that hands its completion token to another actor by a send is how work is
// delegated (model.md §7.3c). The others' staged effects merge in call
// order: concurrent calls then stage deterministically (the first spawn is
// the first spawn). A call's ledger events and its spawns, messages and
// labels stay with the call: they commit with its result (§7.2), so a crash
// after the result was journaled cannot lose them.
func (r *run) settle(ctx context.Context, plans []*callPlan) {
	for _, p := range plans {
		if !p.job() || p.interrupted || p.out.hold == nil {
			continue
		}
		pending := p.out.hold.Reason == domain.HoldExternal
		if hs, ok := r.heldOutcome(ctx, p.c, &p.out); ok {
			p.held, p.holds = true, hs
			if pending {
				r.keepHeldStaging(&p.fx, &p.out)
			} else {
				p.fx = effects{}
			}
		}
	}
	r.b.mu.Lock()
	for _, p := range plans {
		if p.job() && !p.held {
			p.out.events = append(p.fx.events, p.out.events...)
			p.fx.events = nil
			p.out.fx = p.fx.takeEffects() // they commit with the call's result
			r.b.staged.merge(&p.fx)
		}
	}
	r.b.mu.Unlock()
	// A join call answered before its siblings merged: now that every join
	// of the response is one, each result says what is awaited in total.
	for _, p := range plans {
		if p.job() && !p.held && !p.out.failed && p.fx.join != nil {
			p.out.raw = r.joinResult(p.fx.join)
		}
	}
}

// keepHeldStaging commits what a pending call staged with the step that
// records its hold (settle, and the replay's re-execution): its sends,
// spawns and labels merge into the run's effects, and its events (the ones
// it staged and the ones it recorded) are the step's, since the call has no
// result item of its own to carry them until its completion arrives.
func (r *run) keepHeldStaging(fx *effects, out *outcome) {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	r.b.staged.events = append(r.b.staged.events, fx.events...)
	r.b.staged.events = append(r.b.staged.events, out.events...)
	fx.events, out.events = nil, nil
	r.b.staged.merge(fx)
	*fx = effects{}
}

// journalCalls journals the calls before holdAt in call order (checkpoints
// are commits and stay sequential), each followed by the after-call stages,
// and asks for the holds: the calls held, and the call at holdAt with every
// one after it, which wait unanswered while it is asked.
func (r *run) journalCalls(ctx context.Context, calls []domain.Item, plans []*callPlan, holdAt int) error {
	var holds []heldReq
	for i, p := range plans {
		if i < holdAt {
			holds = append(holds, p.holds...)
		}
	}
	for i := range calls[:holdAt] {
		p := plans[i]
		if p.held {
			continue // journaled unanswered: the call waits
		}
		if !p.job() {
			if err := r.checkpoint(ctx, []domain.Item{p.result}, false); err != nil {
				return err
			}
			continue
		}
		if err := r.journalTool(ctx, p.c, p.out); err != nil {
			return err
		}
		for _, s := range pipeline.afterCall {
			s.fn(r, p)
		}
	}
	if holdAt < len(calls) {
		// it and the calls after it wait unanswered; it is asked now
		holds = append(holds, r.approvalHold(calls[holdAt]))
	}
	r.requestHolds(ctx, sortHolds(calls, holds))
	return nil
}

// namesChildren says the platform tool name takes a child by its name
// (send, join, close): beside a spawn in one response it runs after the
// spawns, so the names they gave are known when it resolves them (found by
// the team story: a join by names ran beside the spawns that made them and
// waited on the names, which no report ever carries).
func namesChildren(name string) bool {
	switch name {
	case "send", "join", "close":
		return true
	}
	return false
}

// loadsTools says the platform tool name changes what the model is
// offered: the tool and skill loaders.
func loadsTools(name string) bool {
	switch name {
	case ToolLoad, ToolUnload, SkillLoad, SkillUnload:
		return true
	}
	return false
}

// callLoadAfterRun answers a load that comes after a run call in its
// response without applying it (a before-call stage): the program runs on
// the table as it stood at its start, and the order of the ledger is the
// response's.
func callLoadAfterRun(ctx context.Context, r *run, p *callPlan) verdict {
	if !p.afterRun || !loadsTools(p.c.Name) {
		return goOn
	}
	r.log.InfoContext(ctx, "a load after a run call of the same response is not applied", slog.String("tool", p.c.Name))
	p.result = domain.FunctionResult(p.c.CallID, p.c.Name, string(mustJSON(map[string]any{"loaded": false, "unloaded": false,
		"note": fmt.Sprintf("not applied: %s came after a run call in the same response, and the program runs on your tools as they stood when it started; call %s again in your next response if you still need it", p.c.Name, p.c.Name)})))
	return answerCall
}

// callUnknown answers a call of a tool the turn does not have (a
// before-call stage); it finds the tool every later stage reads.
func callUnknown(ctx context.Context, r *run, p *callPlan) verdict {
	tool, ok := r.tools.get(p.c.Name)
	if !ok {
		r.log.WarnContext(ctx, "model called an unknown tool", slog.String("tool", p.c.Name))
		p.result = domain.FunctionResult(p.c.CallID, p.c.Name, fmt.Sprintf(`{"error":"unknown tool %q"}`, p.c.Name))
		return answerCall
	}
	p.tool = tool
	return goOn
}

// callRepeatedFailure refuses a call that has failed MaxRepeatFailures times
// on identical arguments this turn: the model stops repeating it (a
// before-call stage).
func callRepeatedFailure(ctx context.Context, r *run, p *callPlan) verdict {
	c := p.c
	p.key = c.Name + ":" + argsHash(c.Arguments)
	if limit := r.e.cfg.MaxRepeatFailures; limit > 0 && r.tools.failures[p.key] >= limit {
		r.b.notice(domain.LedgerEventGuardrailBlock, map[string]any{"event": "guardrail.block", "tool": c.Name, "call_id": c.CallID, "reason": "repeated_failure", "failures": r.tools.failures[p.key]})
		r.log.WarnContext(ctx, "tool call blocked: repeated identical failures", slog.String("tool", c.Name), slog.Int("failures", r.tools.failures[p.key]))
		p.result = domain.FunctionResult(c.CallID, c.Name, fmt.Sprintf(`{"error":"blocked: %s failed %d times with these arguments this turn; do not retry it, change approach"}`, c.Name, r.tools.failures[p.key]))
		r.e.cfg.Metrics.ToolRefused(ctx, r.metricDims(ctx), c.Name, telemetry.ToolBlocked)
		return answerCall
	}
	return goOn
}

// ranFailure counts a call that failed against the repeated-failure guard
// (an after-call stage); a call an interrupt cut is not a failure.
func ranFailure(r *run, p *callPlan) {
	if !p.interrupted && p.out.failed {
		r.tools.failures[p.key]++
	}
}

// replyTools runs the response's tool calls (an after-reply stage): the
// per-call stages, the recorded calls, their journal.
func replyTools(ctx context.Context, r *run, rep *reply) decision {
	stop, err := r.execute(ctx, rep.calls)
	if err != nil {
		return failed(err)
	}
	rep.stop = stop
	return decision{}
}

// replyStopped ends the turn a tool ended (join): the model is not asked
// again (an after-reply stage).
func replyStopped(_ context.Context, r *run, rep *reply) decision {
	if rep.stop {
		return ended(r.finish(domain.ExitCompleted, ""))
	}
	return decision{}
}

// argsHash keys a call by its canonical arguments: whitespace and key
// order aside (numbers kept as written).
func argsHash(args string) string {
	canon := []byte(strings.TrimSpace(args))
	var v any
	dec := json.NewDecoder(bytes.NewReader(canon))
	dec.UseNumber()
	if dec.Decode(&v) == nil {
		if raw, err := json.Marshal(v); err == nil {
			canon = raw
		}
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:8])
}

// outcome is what one tool call produced, before it is journaled.
type outcome struct {
	// hold is what the tool returned instead of finishing (domain.Hold),
	// and token the completion token it drew: the call is held (held.go).
	hold   *domain.Hold
	token  string
	raw    json.RawMessage           // the result, or {"error": ...} when the tool failed
	failed bool                      // the tool returned an error (a result the model sees)
	cost   *domain.Cost              // what the call cost (§10.5), on its result's item
	meter  domain.Meter              // what it adds to the counters (domain.ToolMeter)
	events []domain.LedgerEventInput // what the call recorded (ToolCall.RecordEvent) and staged, in order
	fx     effects                   // the spawns, messages and labels it staged: they commit with its result
	err    error                     // the turn's failure: a cancelled context, never the tool's error
	// attempts is the call's attempts when its retry made more than one:
	// they ride on its result's item (domain.ItemMeta.Attempts).
	attempts []domain.ToolAttempt
	// took is how long the call took in all on the loop's clock, its
	// retries included: on its result's item (domain.ItemMeta.DurationMS).
	took time.Duration
	// answered is who answered in the handler's place
	// (domain.ItemMeta.Answered), exchange the model call's record when a
	// model did (mock.go), and handled the result before the tool's after
	// hook changed it (domain.ItemMeta.Handled): on the result's item.
	answered string
	exchange string
	handled  json.RawMessage
	// by is the intercept row runTool answers the call by in its
	// handler's place (generate, fuzz, fault; intercept.go).
	by *domain.Intercept
}

// runTool executes one tool call: its span, the activity stamps around it,
// and its cost record. Calls of one response run on their own goroutines,
// so this reads the run and the engine only, and what a tool stages goes
// under r.b.mu (staged effects, memory entries, the audit); the result is
// journaled by the caller, in order. A tool's error is a result the model
// sees (failed), never a failure of the turn; a cancelled context is.
//
// The handler is the unit an answer stands in for (docs/2026-10-21-design-eval.md
// §5.6): answer, when not nil, is the result in its place (a fork's record
// or stub, a client's answer, an external completion), and a mock tool's
// is generated (mock.go). Whoever answers, the tool's before hook gives the
// arguments, the result is held to the tool's output schema, and its after
// hook shapes what the model reads; the result before the hook is kept on
// the item (ItemMeta.Handled) as the unit a replay answers with.
func (r *run) runTool(ctx context.Context, st *effects, tool domain.LoopTool, c domain.Item, answer *outcome) outcome {
	tc := r.req.Turn
	ctx, span := r.e.cfg.Tracer.Start(ctx, "arbor.tool.call", trace.WithAttributes(append(r.facets(),
		telemetry.KeyToolName.String(c.Name), telemetry.KeyToolCallID.String(c.CallID))...))
	defer span.End()
	tc.MarkActive()
	args := json.RawMessage(strings.TrimSpace(c.Arguments))
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	// Values the model wrote as strings ("1", "true") are coerced to the
	// schema's primitive types where exact (domain.CoerceArguments, found by
	// the first live artifact run, 2026-10-04); the journal keeps what the
	// model wrote.
	args, _ = domain.CoerceArguments(tool.Parameters, args)
	// A refuse or stop threshold on a counter a tool call declares: the
	// call is refused before it runs, a result the model sees. An answer
	// runs nothing.
	if answer == nil {
		if err := r.b.meter.Allows(domain.ToolCounters()...); err != nil {
			r.e.cfg.Metrics.ToolRefused(ctx, r.metricDims(ctx), c.Name, telemetry.ToolDenied)
			r.b.notice(domain.LedgerEventBudgetDenied, map[string]any{"event": "budget.denied", "lever": "tool_call", "tool": c.Name})
			return outcome{raw: mustJSON(map[string]string{"error": "this call is not available right now: the budget for it is spent"}), failed: true}
		}
	}
	progress := r.progress(ctx, c)
	var hooks []*callHandle // the hooks' handles, before's then after's
	fail := func(err error, events []domain.LedgerEventInput) outcome {
		if ctx.Err() != nil {
			return outcome{err: ctx.Err()}
		}
		span.RecordError(err)
		r.e.cfg.Metrics.ToolCalled(ctx, r.metricDims(ctx), c.Name, telemetry.ToolError, 0)
		return outcome{raw: mustJSON(map[string]string{"error": err.Error()}), failed: true, events: events}
	}
	if tool.Before != nil {
		h := r.newHandle(c, st, progress)
		next, err := tool.Before(ctx, h, args)
		if err != nil {
			if _, held := domain.AsHold(err); held {
				err = fmt.Errorf("%s: before may not hold the call", c.Name)
			}
			return fail(err, h.Events())
		}
		hooks, args = append(hooks, h), next
	}

	// One handle per attempt (one, unless the tool declares a retry:
	// toolretry.go): what the tool records, reports and draws goes through
	// it, and the last attempt's is read once the call has returned.
	var inv invoked
	switch {
	case answer != nil && answer.by != nil:
		inv = r.interceptAnswer(ctx, tool, c, args, progress, *answer.by)
	case answer != nil:
		inv = invoked{call: r.newHandle(c, st, progress), raw: answer.raw, answered: answer.answered}
	case tool.Mock:
		inv = r.mockAnswer(ctx, tool, c, args, progress)
	default:
		inv = r.invoke(ctx, st, tool, c, args)
	}
	call, raw, err, took := inv.call, inv.raw, inv.err, inv.took
	tc.MarkActive()
	var tf *turnFailure
	if errors.As(err, &tf) {
		// the tool says the turn cannot go on (the run tool: a commit failed,
		// a destructive inner call was in flight at a crash)
		span.RecordError(tf.err)
		return outcome{err: tf.err}
	}
	var events []domain.LedgerEventInput
	if answer != nil {
		events = append(events, answer.events...)
	}
	for _, h := range hooks {
		events = append(events, h.Events()...)
	}
	events = append(events, call.Events()...)
	out := outcome{raw: raw, attempts: inv.attempts, answered: inv.answered, exchange: inv.exchange, took: took}
	for _, e := range call.Rejected() {
		r.log.WarnContext(ctx, "tool event refused; it is not recorded", slog.String("tool", c.Name), slog.Any("error", e))
	}
	if h, ok := domain.AsHold(err); ok && ctx.Err() == nil {
		// held, not failed (held.go): it costs nothing until it finishes.
		// What it recorded lands only for a pending hold (external work),
		// whose tool never runs again: the events commit with the holding
		// step (settle, keepHeldStaging); an approval's or a client hold's
		// are the answered run's to record.
		r.e.cfg.Metrics.ToolCalled(ctx, r.metricDims(ctx), c.Name, telemetry.ToolHeld, took)
		span.SetAttributes(attribute.String("tool.held", string(h.Reason)))
		out := outcome{hold: h, token: call.Token()}
		if h.Reason == domain.HoldExternal {
			out.events = events
		}
		return out
	}
	if err == nil {
		err = checkOutput(tool, c.Name, raw)
	}
	if err == nil && tool.After != nil {
		h := r.newHandle(c, st, progress)
		shown, aerr := tool.After(ctx, h, raw, args)
		if _, held := domain.AsHold(aerr); held {
			aerr = fmt.Errorf("%s: after may not hold the call", c.Name)
		}
		hooks = append(hooks, h)
		events = append(events, h.Events()...)
		if aerr == nil && !bytes.Equal(bytes.TrimSpace(shown), bytes.TrimSpace(raw)) {
			out.handled = raw
		}
		out.raw, err = shown, aerr
	}
	out.events = events
	if err != nil {
		if ctx.Err() != nil {
			return outcome{err: ctx.Err()}
		}
		span.RecordError(err)
		out.raw, out.handled = mustJSON(map[string]string{"error": err.Error()}), nil
		out.failed = true
	}
	result := telemetry.ToolOK
	if out.failed {
		result = telemetry.ToolError
	}
	r.e.cfg.Metrics.ToolCalled(ctx, r.metricDims(ctx), c.Name, result, took)
	// What the hooks reported they cost is the call's, beside the handler's.
	for _, h := range hooks {
		if cost, ok := h.Cost(); ok {
			call.ReportCost(cost)
		}
		if m := h.Counted(); len(m) > 0 {
			call.Count(m)
		}
	}
	switch {
	case inv.model != nil:
		// a generated answer is a model call (mock.go): its cost and usage,
		// metered as one, and a tool call beside it
		cost := inv.model.Cost
		if hc, ok := call.Cost(); ok {
			cost = addCost(cost, hc)
		}
		out.cost = &cost
		out.meter = domain.ModelMeter(inv.model.Usage, inv.model.Cost).Plus(domain.Meter{domain.CounterToolCalls: 1}).Plus(call.Counted())
		if hc, ok := call.Cost(); ok && hc.Priced {
			out.meter = out.meter.Plus(domain.Meter{domain.CounterCostMicros: hc.Total, domain.CounterToolMicros: hc.Total})
		}
	case answer != nil:
		// an answer ran nothing: only what the hooks reported is costed
		if hc, ok := call.Cost(); ok {
			out.cost = &hc
			out.meter = domain.Meter{domain.CounterCostMicros: hc.Total, domain.CounterToolMicros: hc.Total}.Plus(call.Counted())
		} else if m := call.Counted(); len(m) > 0 {
			out.meter = m
		}
	default:
		// Every tool call is costed (§10.5): what the tool reported, else
		// the sheet's per-call price, else unpriced (never zero).
		cost := r.toolCost(ctx, c.Name, call.ToolCallRecorder)
		// What it counted beside its cost (StepCall.Count: a host module's
		// counters, arbor:http's) commits with its result too.
		out.cost, out.meter = &cost, domain.ToolMeter(cost).Plus(call.Counted())
	}
	if out.cost != nil {
		span.SetAttributes(attribute.Int64("cost.micros", out.meter.Get(domain.CounterToolMicros)), attribute.String("cost.source", out.cost.Source))
	}
	return out
}

// turnFailure is a tool's error that is the turn's failure, not a result
// the model reads: what the loop's own run tool returns when a commit of
// one of its inner calls failed or the resume rule parks on one of them
// (program.go). runTool unwraps it onto the outcome's err.
type turnFailure struct{ err error }

func (f *turnFailure) Error() string { return f.err.Error() }

// checkOutput holds a tool's result to its output schema (LoopTool.Output,
// the node's subset): nil when it fits or the tool declares none, else
// CodeToolInvalidOutput naming every problem, never the value itself (the
// model reads the error, not the garbage). Not retryable: the same
// handler returns the same shape again.
func checkOutput(tool domain.LoopTool, name string, raw json.RawMessage) error {
	if len(tool.Output) == 0 {
		return nil
	}
	problems := jsonschema.Validate(tool.Output, raw)
	if len(problems) == 0 {
		return nil
	}
	var b strings.Builder
	details := make([]domain.Detail, 0, len(problems))
	for i, p := range problems {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(p.Message)
		details = append(details, domain.FieldDetail(p.Field, p.Code, p.Message))
	}
	return domain.New(domain.CodeToolInvalidOutput, fmt.Sprintf("%s returned a result that breaks its output schema (%s)", name, b.String())).
		WithDetails(details...).WithRetryable(false)
}

// progress is where a call's ToolCall.Progress goes: one tool_progress
// frame on the agent's live stream (never journaled, never on the ledger or
// in the outbox), at most one per domain.ToolProgressInterval per call by
// the engine's clock, the rest dropped. Nil (the recorder keeps the text,
// nothing is written) when the agent has no live stream or its surface does
// not pass progress on (HTTPConfig.ExposesToolProgress).
func (r *run) progress(ctx context.Context, c domain.Item) func(text string) {
	sink := r.req.Turn.Deltas
	if sink == nil || !r.cfg.exposure.ExposesToolProgress() {
		return nil
	}
	var mu sync.Mutex
	var last time.Time
	sent := false
	return func(text string) {
		now := r.e.cfg.Clock.Now()
		mu.Lock()
		if sent && now.Sub(last) < domain.ToolProgressInterval {
			mu.Unlock()
			return
		}
		sent, last = true, now
		mu.Unlock()
		sink.ToolProgress(ctx, domain.ToolProgress{CallID: c.CallID, Tool: c.Name, Text: text})
	}
}
