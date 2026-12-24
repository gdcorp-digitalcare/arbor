package loop

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// Toolset guardrails (model.md §6 "Tool guardrails"): the operators' tool
// policy, from settings and pinned into the session at creation
// (SessionParams.Guardrails), judged for every tool call before it runs.
// The judgement is a function of the policy and the turn's call history
// (calls per tool, identical calls), so a turn replayed from its journal is
// judged the same way. The verdict is allow, warn (run it, on the record),
// block (the model hears why; the tool does not run) or halt (block, and
// the turn ends with exit guardrail_halt).

// Verdict reasons that are not a rule's own: the record's `rule`.
const (
	guardRuleCap       = "per_turn_cap"
	guardRuleRepeat    = "max_repeat_calls"
	guardRuleSignature = "pin_signatures"
	guardRuleHalted    = "halted"
)

// SignatureChanged is the reason a call of a tool whose schema changed since
// the session began is blocked under pin_signatures.
const SignatureChanged = "tool signature changed since the session began"

// guardVerdict is what the guard decided about one call.
type guardVerdict struct {
	action string // domain.GuardAllow | GuardWarn | GuardBlock | GuardHalt | GuardApprove (run after approval)
	rule   string // the rule's match, or one of guardRule*
	reason string
	// quiet refusals are not policy (a deferred tool called before it was
	// loaded): the model hears the reason, the record has no block.
	quiet bool
}

// refuses says whether the call is not run.
func (v guardVerdict) refuses() bool {
	return v.action == domain.GuardBlock || v.action == domain.GuardHalt
}

// result is what the model reads for a refused call.
func (v guardVerdict) result(c domain.Item) domain.Item {
	msg := "blocked by policy: " + v.reason
	if v.quiet {
		msg = v.reason
	}
	return domain.FunctionResult(c.CallID, c.Name, string(mustJSON(map[string]string{"error": msg})))
}

// guards is the turn's guardrail state: the pinned policy, the tools whose
// signature changed, and the calls admitted so far.
type guards struct {
	cfg     domain.GuardrailsConfig
	changed map[string]bool // registry tools whose schema hash differs from the session's pin
	calls   map[string]int  // admitted calls per tool this turn
	repeats map[string]int  // admitted calls per tool + args this turn
	halted  string          // the reason a halt rule ended the turn
	cycles  *cycleState     // the loop-cycle guard (cycles.go)
}

// setupGuards reads the policy the session pinned for this agent's
// definition name and compares the registry tools' schemas with the
// signatures it pinned.
func (r *run) setupGuards(registry map[string]domain.LoopTool) {
	g := &guards{calls: map[string]int{}, repeats: map[string]int{}, changed: map[string]bool{}}
	params := pinnedParams(r.req.Turn.Session)
	if _, name, _, err := domain.ParseDefinitionURN(r.agent.DefinitionURN); err == nil {
		g.cfg = params.Guardrails[name]
	}
	g.cycles = newCycleState(g.cfg)
	for name, t := range registry {
		if h, ok := params.Tools[name]; ok && h != domain.SchemaHash(t.Parameters) {
			g.changed[name] = true
		}
	}
	r.tools.rails = g
}

// guard judges one call before it is admitted: a deferred tool first (not
// policy), then a halted turn, a changed signature, the first matching
// rule, the per-turn cap and the repeat bound. An admitted call is counted
// and, when it is a loaded tool, marks it used. Execute runs it on the
// turn's goroutine, call by call, in call order.
func (t *table) guard(_ context.Context, c domain.Item) guardVerdict {
	if t.set.deferred(c.Name) {
		return guardVerdict{action: domain.GuardBlock, quiet: true,
			reason: fmt.Sprintf("%s is not loaded: call %s with names [%q] first, then call it", c.Name, ToolLoad, c.Name)}
	}
	if skill, hidden := t.skills.hides(c.Name); hidden {
		return guardVerdict{action: domain.GuardBlock, quiet: true,
			reason: fmt.Sprintf("%s comes with the skill %s, which is not loaded: call %s with name %q first, then call it", c.Name, skill, SkillLoad, skill)}
	}
	g := t.rails
	if g == nil {
		t.set.touch(c.Name)
		return guardVerdict{action: domain.GuardAllow}
	}
	if g.halted != "" {
		return guardVerdict{action: domain.GuardBlock, rule: guardRuleHalted, reason: "the turn was halted: " + g.halted}
	}
	if g.cfg.PinSignatures && g.changed[c.Name] {
		return guardVerdict{action: domain.GuardBlock, rule: guardRuleSignature, reason: SignatureChanged}
	}
	v := guardVerdict{action: domain.GuardAllow}
	if rule, ok := g.cfg.Rule(c.Name); ok {
		reason := rule.Reason
		if reason == "" {
			reason = fmt.Sprintf("%s is not allowed here", c.Name)
		}
		v = guardVerdict{action: rule.Action, rule: rule.Match, reason: reason}
		if rule.Action == domain.GuardHalt {
			g.halted = reason
		}
		if v.refuses() {
			return v
		}
	}
	if n, ok := g.cfg.Cap(c.Name); ok && g.calls[c.Name] >= n {
		return guardVerdict{action: domain.GuardBlock, rule: guardRuleCap,
			reason: fmt.Sprintf("%s may be called at most %d times per turn", c.Name, n)}
	}
	key := c.Name + ":" + argsHash(c.Arguments)
	if n := g.cfg.MaxRepeatCalls; n > 0 && g.repeats[key] >= n {
		return guardVerdict{action: domain.GuardBlock, rule: guardRuleRepeat,
			reason: fmt.Sprintf("%s was already called %d times with these arguments this turn; use the results you have", c.Name, n)}
	}
	t.admit(c)
	return v
}

// admit counts c against the per-turn cap and the repeat bound and, when it
// is a loaded tool, marks it used.
func (t *table) admit(c domain.Item) {
	if g := t.rails; g != nil {
		g.calls[c.Name]++
		g.repeats[c.Name+":"+argsHash(c.Arguments)]++
	}
	t.set.touch(c.Name)
}

// needsApproval says whether a call of tool waits for approval: its
// annotations ask for one, or the policy's rule for it is approve. Nothing
// is counted or recorded (resume asks it of calls judged when made).
func (t *table) needsApproval(c domain.Item, tool domain.LoopTool) bool {
	if tool.Annotations.NeedsApproval {
		return true
	}
	if t.rails == nil {
		return false
	}
	rule, ok := t.rails.cfg.Rule(c.Name)
	return ok && rule.Action == domain.GuardApprove
}

// approvalTo is who answers the approval a call of tool waits for, as
// declared: an approve rule's addressee (the operators' policy wins), else
// the tool's (ToolAnnotations.ApprovalTo), else an allow rule's (it fills in
// what the tool leaves open and overrides nothing it names), else nil (the
// request's default, requestHolds).
func (t *table) approvalTo(c domain.Item, tool domain.LoopTool) *domain.CallAddressee {
	var allow *domain.CallAddressee
	if t.rails != nil {
		if rule, ok := t.rails.cfg.Rule(c.Name); ok && rule.To != nil {
			switch rule.Action {
			case domain.GuardApprove:
				return rule.To
			case domain.GuardAllow:
				allow = rule.To
			}
		}
	}
	if tool.Annotations.ApprovalTo != nil {
		return tool.Annotations.ApprovalTo
	}
	// an allow rule's addressee fills in what the tool leaves open and
	// overrides nothing the tool names
	return allow
}

// halted is the reason a halt rule ended the turn, or "".
func (t *table) halted() string {
	if t.rails == nil {
		return ""
	}
	return t.rails.halted
}

// guard is the table's verdict on one call, put on the record: a warn or a
// policy refusal is an audit entry and the loop's guardrail_warn or
// guardrail_block note, in the step of the call (stepBuilder.notice).
//
// A call is judged once. One an operator approved (held.go) was judged
// when the model made it, and its verdict is on the record with the approval
// request: it is admitted (counted once against this turn's cap and repeat
// bound) without being judged again, so it is neither warned twice nor
// refused by a rule it already passed.
func (r *run) guard(ctx context.Context, c domain.Item) guardVerdict {
	if d, ok := r.hold.decided[c.CallID]; ok && d.run {
		r.tools.admit(c)
		return guardVerdict{action: domain.GuardAllow}
	}
	v := r.tools.guard(ctx, c)
	switch {
	case v.quiet:
		r.log.InfoContext(ctx, "tool call refused: not loaded", slog.String("tool", c.Name))
	case v.action == domain.GuardWarn:
		r.b.notice(domain.LedgerEventGuardrailWarn, map[string]any{"event": "guardrail.warn", "tool": c.Name, "call_id": c.CallID, "rule": v.rule, "reason": v.reason})
		r.log.WarnContext(ctx, "tool call warned by policy", slog.String("tool", c.Name), slog.String("rule", v.rule))
	case v.refuses():
		r.b.notice(domain.LedgerEventGuardrailBlock, map[string]any{"event": "guardrail.block", "tool": c.Name, "call_id": c.CallID, "rule": v.rule, "reason": v.reason, "action": v.action})
		r.log.WarnContext(ctx, "tool call blocked by policy", slog.String("tool", c.Name), slog.String("rule", v.rule), slog.String("action", v.action))
	}
	return v
}

// halt ends a turn a halt rule stopped: no reply, an `error` outbox event
// with the reason.
func (r *run) halt(reason string) domain.LoopResult {
	r.b.emit("error", map[string]any{"reason": "halted by policy: " + reason, "code": domain.ExitGuardrailHalt})
	return r.finish(domain.ExitGuardrailHalt, "")
}

// intakeHalted ends a turn a replayed call stopped under a halt rule (an
// intake stage).
func intakeHalted(_ context.Context, r *run, _ *intake) decision {
	if reason := r.tools.halted(); reason != "" {
		return ended(r.halt(reason))
	}
	return decision{}
}

// callPolicy judges a call by the guardrails and progressive loading (a
// before-call stage): policy first, so nobody is asked to approve what
// policy forbids. The verdict stays on the plan: an approve rule holds the
// call for approval.
func callPolicy(ctx context.Context, r *run, p *callPlan) verdict {
	p.verdict = r.guard(ctx, p.c)
	if p.verdict.refuses() {
		p.result = p.verdict.result(p.c)
		r.e.cfg.Metrics.ToolRefused(ctx, r.metricDims(ctx), p.c.Name, telemetry.ToolBlocked)
		return answerCall
	}
	return goOn
}

// replyHalted ends a turn a halt rule stopped: the model is not asked
// again (an after-reply stage).
func replyHalted(_ context.Context, r *run, _ *reply) decision {
	if reason := r.tools.halted(); reason != "" {
		return ended(r.halt(reason))
	}
	return decision{}
}
