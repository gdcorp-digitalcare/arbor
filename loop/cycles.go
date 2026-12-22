package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// The loop-cycle guard (model.md §6 "Tool guardrails"), found by the first
// live artifact run on an open-weights model (2026-10-04): one turn read a
// character sheet, applied the same damage patch, read it again, and so on
// for 25 model calls, and ended at max_steps without a word to the user.
//
// Identical-result stubs: a call identical (tool and canonical arguments)
// to an earlier call of the turn is not run again when its result cannot
// have changed: nothing that could change it ran since (no call of a tool
// that is not read-only, unless that call gave the very result its
// identical predecessor gave), and either the tool is read-only and
// idempotent or the call has given the same result twice in a row (an
// idempotent write's repeat runs once more: its answer may differ,
// "already": true). The model reads a stub
// naming the earlier call, with its result.
//
// Cycle detection: the turn's (tool, arguments) sequence ending in a block
// of 1 to max_period calls repeated `repeats` times brings a note into the
// requests that follow ("you are repeating the same calls"); one more
// repetition ends tool use for the turn: the next model call is made with
// tools off (finalCall) and its reply ends the turn. Both are recorded as
// guardrail_cycle ledger events.
//
// max_steps: a turn that spends its step budget makes one more model call,
// tools off, told to say what it did and what remains, so the user always
// gets a reply; a max_steps ledger event records it.

// CycleNote is what the model is told, from the third repetition of a
// cycle on.
const CycleNote = "You are repeating the same tool calls and getting the same results. Answer the user now with what you have, or do something different."

// CycleStopDirective is the closing call's directive once a cycle went on
// past its note.
const CycleStopDirective = "You kept repeating the same tool calls, so tools are off for the rest of this turn: tell the user plainly what you did and what you found, now."

// MaxStepsDirective is the closing call's directive once the turn has used
// its step budget.
const MaxStepsDirective = "You have used all the steps available for this turn, so tools are off: tell the user plainly what you did and what remains to be done."

// MaxEmptyAsks is how many times a model call that came back empty (no text,
// no tool call, a plain stop, nothing that explains it) is asked again within
// the turn before the turn fails, unavailable.model_empty (retryable: its
// messages stay pending and the runtime tries the turn again). Seen on the play
// node's default open-weights model after its tool calls (docs/bugs.md, the
// coding toolset's live run). A re-ask is a fresh request over the same
// context (nothing is added to it), recorded as any model call is; no wait,
// since the call returned and the gateway's own retries (a chat completion
// with no content is a failure it retries on its backoff) are before it.
const MaxEmptyAsks = 2

// emptyCompletionReason is the reason an empty completion's step carries
// domain.NoteNoProgress.
const emptyCompletionReason = "empty_completion"

// stubResultMax bounds the earlier result a stub carries; a larger one is
// named, not repeated.
const stubResultMax = 2048

// priorCall is the latest run of one (tool, arguments) in the turn.
type priorCall struct {
	callID string
	result string
	failed bool
	same   bool // it gave the result its identical predecessor gave
	world  int  // the turn's change count after it ran
}

// cycleState is the turn's loop-cycle guard state.
type cycleState struct {
	cfg    domain.CycleGuard
	prior  map[string]*priorCall // by tool + canonical arguments
	world  int                   // calls of tools that are not read-only that may have changed something
	seq    []string              // every call's key, in call order
	names  []string              // every call's tool, in call order
	noted  bool
	notes  int
	period int
}

func newCycleState(cfg domain.GuardrailsConfig) *cycleState {
	return &cycleState{cfg: cfg.CycleGuard(), prior: map[string]*priorCall{}}
}

// callKey is a call's identity: its tool and its canonical arguments.
func callKey(c domain.Item) string { return c.Name + ":" + argsHash(c.Arguments) }

// stub is the result a call is answered with instead of running, when an
// identical earlier call's result cannot have changed.
func (s *cycleState) stub(c domain.Item, tool domain.LoopTool) (domain.Item, bool) {
	if s == nil || s.cfg.Off || s.cfg.NoStubs || tool.RunsOnClient || tool.Annotations.EndsTurn || tool.Annotations.NeedsApproval {
		return domain.Item{}, false
	}
	p, ok := s.prior[callKey(c)]
	if !ok || p.failed || p.world != s.world || !(tool.Annotations.ReadOnly && tool.Annotations.Idempotent || p.same) {
		return domain.Item{}, false
	}
	out := map[string]any{"note": fmt.Sprintf("identical to call %s earlier in this turn; its result has not changed", p.callID)}
	switch {
	case len(p.result) > stubResultMax:
		out["note"] = fmt.Sprintf("identical to call %s earlier in this turn; its result has not changed: read it there", p.callID)
	case json.Valid([]byte(p.result)):
		out["result"] = json.RawMessage(p.result)
	default:
		out["result"] = p.result
	}
	return domain.FunctionResult(c.CallID, c.Name, string(mustJSON(out))), true
}

// ran records a call that ran with its result: a later identical call may
// be stubbed with it, and a tool that is not read-only counts as a change
// unless it gave the result its identical predecessor gave.
func (s *cycleState) ran(c domain.Item, tool domain.LoopTool, result string, failed bool) {
	if s == nil {
		return
	}
	key := callKey(c)
	prev := s.prior[key]
	same := prev != nil && !prev.failed && !failed && prev.result == result
	if !tool.Annotations.ReadOnly && !failed && !same {
		s.world++
	}
	s.prior[key] = &priorCall{callID: c.CallID, result: result, failed: failed, same: same, world: s.world}
}

// observe appends a response's calls to the sequence and says what the
// guard does now: "" (nothing), CycleNoted or CycleStopped, with the
// cycle's period and repetitions.
func (s *cycleState) observe(calls []domain.Item) (action string, period, repeats int) {
	if s == nil || s.cfg.Off {
		return "", 0, 0
	}
	for _, c := range calls {
		s.seq = append(s.seq, callKey(c))
		s.names = append(s.names, c.Name)
	}
	period, repeats = repeatingTail(s.seq, s.cfg.MaxPeriod)
	switch {
	case repeats >= s.cfg.Repeats && !s.noted:
		s.noted, s.notes, s.period = true, s.notes+1, period
		return domain.CycleNoted, period, repeats
	case repeats > s.cfg.Repeats && s.noted:
		s.period = period
		return domain.CycleStopped, period, repeats
	}
	return "", period, repeats
}

// tools is the cycle's tool names, in first-call order, each once.
func (s *cycleState) tools(period int) []string {
	var out []string
	for _, n := range s.names[len(s.names)-period:] {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// repeatingTail is the shortest period (1..maxPeriod) whose block repeats
// most at the end of seq, and how many times it repeats there (whole
// blocks); 0, 0 for an empty sequence.
func repeatingTail(seq []string, maxPeriod int) (period, repeats int) {
	for p := 1; p <= maxPeriod && p <= len(seq); p++ {
		n := 1
		for end := len(seq) - p; end-p >= 0 && slices.Equal(seq[end-p:end], seq[len(seq)-p:]); end -= p {
			n++
		}
		if n > repeats {
			period, repeats = p, n
		}
	}
	return period, repeats
}

// closing is how the turn comes to its end: the closing model call once it
// is due (the step budget spent, or a cycle gone on past its note; tools
// are off for it and its reply ends the turn), the model calls made in
// exhausted mode (§10.2, at most one), and whether the client was told of
// the budget's breach this turn.
type closing struct {
	final     *finalCall
	exhausted int
	breached  bool
}

// finalCall is the turn's closing model call: tools off, a directive, and
// the exit the turn ends with.
type finalCall struct {
	directive string
	exit      string
	maxSteps  bool
}

// observeCycle runs the cycle guard over a response's calls: a note
// recorded (and shown from the next request on), or tool use ended (the
// next call is the turn's closing one).
func (r *run) observeCycle(ctx context.Context, calls []domain.Item) {
	g := r.tools.rails
	if g == nil {
		return
	}
	action, period, repeats := g.cycles.observe(calls)
	if action == "" {
		return
	}
	tools := g.cycles.tools(period)
	r.b.stageEvent(domain.LedgerEventGuardrailCycle, domain.GuardrailCyclePayload{AgentID: r.agent.ID, Period: period, Tools: tools, Repeats: repeats, Action: action})
	r.b.audit(map[string]any{"event": "guardrail.cycle", "period": period, "tools": tools, "repeats": repeats, "action": action})
	r.log.WarnContext(ctx, "the model is repeating the same tool calls", slog.String("action", action), slog.Int("period", period), slog.Int("repeats", repeats))
	if action == domain.CycleStopped && r.end.final == nil {
		r.end.final = &finalCall{directive: CycleStopDirective, exit: domain.ExitCompleted}
	}
}

// cycleNoted says whether the model is to be told it is repeating itself.
func (r *run) cycleNoted() bool {
	g := r.tools.rails
	return g != nil && g.cycles != nil && g.cycles.noted
}

// errCommit marks a failure to journal a model response: the turn's
// failure even on its closing call.
type errCommit struct{ err error }

func (e *errCommit) Error() string { return e.err.Error() }
func (e *errCommit) Unwrap() error { return e.err }

// closeTurn ends the turn on its closing call (finalCall): its reply is
// the turn's. A model that called tools anyway has them answered unrun; a
// closing call that failed, or that said nothing, is an `error` outbox
// event, never silence. A commit failure is the turn's, as always. A typed
// reply (reply.go) is held to its schema here too: one that breaks it is
// asked again within the declaration's retries (the next call is a closing
// one still), and past them the turn fails.
func (r *run) closeTurn(ctx context.Context, resp *model.Response, err error) decision {
	f := r.end.final
	reply := ""
	var value json.RawMessage
	failedWith := err
	var ce *errCommit
	switch {
	case errors.As(err, &ce), err != nil && ctx.Err() != nil:
		return failed(err)
	case err == nil:
		for _, c := range resp.Calls() {
			res := domain.FunctionResult(c.CallID, c.Name, string(mustJSON(map[string]string{"error": "not run: tools are off for the rest of this turn"})))
			if err := r.checkpoint(ctx, []domain.Item{res}, false); err != nil {
				return failed(err)
			}
		}
		if r.typed() {
			var verdict replyCheck
			var cerr error
			reply, value, verdict, cerr = r.checkTyped(ctx, resp.Text(), false)
			switch verdict {
			case replyRetry:
				return decision{verdict: nextCall}
			case replyExhaust:
				return failed(cerr)
			}
			break
		}
		reply, _ = r.screenReply(ctx, resp.Text(), false) // the closing call is never retried
	}
	if f.maxSteps {
		r.b.stageEvent(domain.LedgerEventMaxSteps, domain.MaxStepsPayload{AgentID: r.agent.ID, Calls: r.b.res.Calls, MaxCalls: r.cfg.maxCalls, Replied: reply != ""})
	}
	if reply == "" {
		code := f.exit
		if code == domain.ExitCompleted {
			code = "guardrail_cycle"
		}
		why := "the turn ended without a reply"
		if failedWith != nil {
			why = "the closing reply failed: " + failedWith.Error()
			r.log.WarnContext(ctx, "the turn's closing model call failed", slog.Any("error", failedWith))
		}
		r.b.emit("error", map[string]any{"code": code, "reason": why})
	}
	return ended(r.finishTyped(f.exit, reply, value))
}

// stubFor is the stub answering c, when the guard has one (nil guards
// never stub).
func (g *guards) stubFor(c domain.Item, tool domain.LoopTool) (domain.Item, bool) {
	if g == nil {
		return domain.Item{}, false
	}
	return g.cycles.stub(c, tool)
}

// ranCall records a call that ran, for the stubs.
func (g *guards) ranCall(c domain.Item, tool domain.LoopTool, result string, failed bool) {
	if g != nil {
		g.cycles.ran(c, tool, result, failed)
	}
}

// modelMaxSteps makes the next call the turn's closing one once the step
// budget is spent (a before-model stage; found by the first live artifact
// run, 2026-10-04: a turn ended here with no reply): one more call, tools
// off, told to say what was done and what remains.
func modelMaxSteps(ctx context.Context, r *run, call int) decision {
	if call > r.cfg.maxCalls && (r.end.final == nil || !r.end.final.maxSteps) {
		r.log.WarnContext(ctx, "max model calls reached; the turn closes with tools off", slog.Int("max_calls", r.cfg.maxCalls))
		r.b.audit(map[string]any{"event": "loop.max_steps", "max_calls": r.cfg.maxCalls})
		r.end.final = &finalCall{directive: MaxStepsDirective, exit: domain.ExitMaxSteps, maxSteps: true}
	}
	return decision{}
}

// replyClosing ends the turn on its closing call: its reply is the turn's
// (an after-reply stage).
func replyClosing(ctx context.Context, r *run, rep *reply) decision {
	if r.end.final != nil {
		return r.closeTurn(ctx, rep.resp, rep.err)
	}
	return decision{}
}

// replyCycle runs the loop-cycle guard over the response's calls (an
// after-reply stage, the last).
func replyCycle(ctx context.Context, r *run, rep *reply) decision {
	r.observeCycle(ctx, rep.calls)
	return decision{}
}

// callStub answers an identical earlier call whose result cannot have
// changed with a stub, not running it again (a before-call stage).
func callStub(ctx context.Context, r *run, p *callPlan) verdict {
	if stub, ok := r.tools.rails.stubFor(p.c, p.tool); ok {
		p.result = stub
		r.b.audit(map[string]any{"event": "guardrail.stub", "tool": p.c.Name, "call_id": p.c.CallID})
		r.log.InfoContext(ctx, "identical tool call answered with a stub", slog.String("tool", p.c.Name))
		return answerCall
	}
	return goOn
}

// ranCycle records a call that ran, for the stubs (an after-call stage): a
// call answered without running, or cut by an interrupt, is not one.
func ranCycle(r *run, p *callPlan) {
	if !p.interrupted && !p.answered {
		r.tools.rails.ranCall(p.c, p.tool, resultText(p.out.raw), p.out.failed)
	}
}

// windowCycleNote tells the model it is repeating itself (a window source).
func windowCycleNote(_ context.Context, r *run, w *window) {
	if r.cycleNoted() {
		w.items = append(w.items, domain.SystemText(CycleNote))
	}
}

// windowClosing carries the closing call's directive (a window source).
func windowClosing(_ context.Context, r *run, w *window) {
	if r.end.final != nil {
		w.items = append(w.items, domain.SystemText(r.end.final.directive))
	}
}

// emptyCompletion says a response says nothing: no assistant message (a
// refusal is one), no function call and nothing but reasoning, after a
// plain stop or a cut at the output limit (emptyCompletionCause).
func emptyCompletion(resp *model.Response) bool { return emptyCompletionCause(resp) != "" }

// emptyCompletionCause is why a response that says nothing ended: "stop" (a
// plain stop, as an open-weights model sometimes returns after its tool
// calls) or "length" (the output limit cut it before any text or call: a
// reasoning model's thinking spent the whole budget, the soak of
// 2026-11-23), else "": the response said something, or stopped for another
// reason (a content filter explains itself). A replayed or intercepted
// response is the record's, never asked again.
func emptyCompletionCause(resp *model.Response) string {
	if resp == nil || resp.Replayed != "" || resp.Intercepted != "" {
		return ""
	}
	if resp.Finish != model.FinishStop && resp.Finish != model.FinishLength {
		return ""
	}
	for _, it := range resp.Output {
		if it.Kind() != domain.ItemReasoning {
			return ""
		}
	}
	return string(resp.Finish)
}

// replyEmpty asks again, up to MaxEmptyAsks times in a row, a model call
// that came back empty (an after-reply stage, before the final reply). The
// empty response is journaled and recorded already; the next call is made
// over the same context. A run of empties past the bound fails the
// turn with domain.CodeModelEmpty, the exhausted path a typed reply out of retries takes: its messages are not
// consumed, so the empty reply never completes a turn with no answer.
func replyEmpty(ctx context.Context, r *run, rep *reply) decision {
	cause := ""
	if rep.err == nil {
		cause = emptyCompletionCause(rep.resp)
	}
	if cause == "" {
		r.emptyAsks = 0
		return decision{}
	}
	if r.emptyAsks >= MaxEmptyAsks {
		why := fmt.Sprintf("the model returned an empty completion %d times in a row", MaxEmptyAsks+1)
		if cause == string(model.FinishLength) {
			why = fmt.Sprintf("the model's output limit cut its answer before any text %d times in a row (its thinking spent the budget)", MaxEmptyAsks+1)
		}
		return failed(domain.New(domain.CodeModelEmpty, why+"; the turn will be tried again").WithRetryable(true))
	}
	r.emptyAsks++
	r.b.audit(map[string]any{"event": "loop.empty_completion", "call": rep.call, "ask": r.emptyAsks, "cause": cause})
	r.log.WarnContext(ctx, "the model returned an empty completion; asking again", slog.Int("ask", r.emptyAsks), slog.Int("max", MaxEmptyAsks), slog.String("cause", cause))
	return decision{verdict: nextCall}
}
