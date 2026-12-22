package loop

import (
	"context"
	"log/slog"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/price"
)

// ConserveDirective is what the model is told when the session is wrapping
// up its budget: a mode, never a meter (§10.3).
const ConserveDirective = "Budget conservation is in effect for this session: prefer concluding over further research, do not start new lines of inquiry or delegate work, and answer with what you already have."

// ExhaustedDirective is added for the one model call a turn makes once the
// budget is exhausted (§10.2 onExhausted: finish): a mode, never a meter.
const ExhaustedDirective = "This is your last response for this turn: answer the user now with what you already have, without calling any tools."

// budgetMode is the session's budget mode under its pinned policy, live:
// the session's spend on the meter (cost_micros) as this activation sees
// it, the claim's sums plus what this turn staged, so a turn that crosses a
// line mid-way feels it at its next call.
func (r *run) budgetMode() domain.BudgetMode {
	return domain.BudgetOf(r.req.Turn.Session).ModeOf(r.b.meter)
}

// capRefused ends a turn whose next model call a cap refused: the denial
// is the loop's own entry (a budget.denied audit row and its budget_denied
// note, never a number), an exposed agent's client gets one
// `error` outbox event {code: budget_exhausted}, and the turn ends with
// exit cap_refused and no reply.
func (r *run) capRefused(ctx context.Context, err error) domain.LoopResult {
	r.b.notice(domain.LedgerEventBudgetDenied, map[string]any{"event": "budget.denied", "lever": "model_call", "mode": r.budgetMode()})
	r.log.WarnContext(ctx, "a cap refused the turn's next model call; the turn ends", slog.Any("reason", err))
	if r.req.Turn.Deltas != nil && !r.end.breached {
		r.end.breached = true
		r.b.emit("error", map[string]any{"code": "budget_exhausted", "reason": "this session has spent its budget"})
	}
	return r.finish(domain.ExitCapRefused, "")
}

// overBudget tells an exposed agent's client of the breach (§10.2) when the
// spend just added carries the session past its pool plus the overage
// allowance: one `error` outbox event {code: budget_exhausted}, once a
// turn. The breach's fact is the kernel's: a cap_reached on the session's
// cost cap (BudgetConfig.Caps), committed with the step that crossed.
func (r *run) overBudget(ctx context.Context, added domain.Meter) {
	if r.end.breached || added.Get(domain.CounterCostMicros) == 0 {
		return
	}
	cfg := domain.BudgetOf(r.req.Turn.Session)
	limit := cfg.Limit(cfg.Pool())
	before := r.b.meter.Spent(domain.CapSession, domain.CounterCostMicros)
	after := before + added.Get(domain.CounterCostMicros)
	if limit <= 0 || before > limit || after <= limit {
		return
	}
	r.end.breached = true
	r.log.WarnContext(ctx, "budget exceeded past the overage allowance")
	if r.req.Turn.Deltas != nil {
		r.b.emit("error", map[string]any{"code": "budget_exhausted", "reason": "this session has spent its budget"})
	}
}

// toolCost is what a tool call cost: the tool's own report first, the
// sheet's per-call price next, unpriced otherwise.
func (r *run) toolCost(ctx context.Context, tool string, call *domain.ToolCallRecorder) domain.Cost {
	if c, ok := call.Cost(); ok {
		return c
	}
	if r.e.cfg.ToolPricer == nil {
		return domain.Unpriced()
	}
	c, err := r.e.cfg.ToolPricer.PriceTool(ctx, price.ToolRequest{Tool: tool, At: r.e.cfg.Clock.Now()})
	if err != nil {
		r.log.WarnContext(ctx, "tool pricer failed; the call is recorded unpriced", slog.String("tool", tool), slog.Any("error", err))
		return domain.Unpriced()
	}
	return c
}

// modelExhausted holds an exhausted budget (§10.2, onExhausted: finish) to
// one more model call at most, told to answer now; a turn already past that
// call ends here (a before-model stage).
func modelExhausted(ctx context.Context, r *run, call int) decision {
	if r.budgetMode() != domain.BudgetExhausted {
		return decision{}
	}
	if r.end.exhausted > 0 && r.typedReply.owed {
		// a typed reply that broke its schema is asked again within its
		// retries, the one call's budget notwithstanding (reply.go)
		r.end.exhausted++
		return decision{}
	}
	if r.end.exhausted > 0 {
		r.b.audit(map[string]any{"event": "budget.capped", "calls": call - 1})
		r.log.WarnContext(ctx, "budget exhausted: the turn's one model call was made; turn ends", slog.Int("calls", call-1))
		if r.end.final != nil && r.end.final.maxSteps {
			r.b.stageEvent(domain.LedgerEventMaxSteps, domain.MaxStepsPayload{AgentID: r.agent.ID, Calls: r.b.res.Calls, MaxCalls: r.cfg.maxCalls})
		}
		return ended(r.finish(domain.ExitCompleted, ""))
	}
	r.end.exhausted++
	return decision{}
}

// modelMeter refuses the next model call when the meter has reached a
// refuse or stop threshold on a counter a model call declares (the kernel's
// caps, docs/2026-10-04-design-kernel.md §7: an allowance spent, a session budget under
// onExhausted: refuse): the call is refused before it runs, and the turn
// ends saying so (a before-model stage).
func modelMeter(ctx context.Context, r *run, _ int) decision {
	if err := r.b.meter.Allows(domain.ModelCounters()...); err != nil {
		return ended(r.capRefused(ctx, err))
	}
	return decision{}
}

// windowConserve is the last lever (§10.2): a directive, never a number
// (§10.3), while the session wraps up or is exhausted (a window source).
func windowConserve(_ context.Context, r *run, w *window) {
	if mode := r.budgetMode(); mode == domain.BudgetWrapUp || mode == domain.BudgetExhausted {
		w.items = append(w.items, domain.SystemText(ConserveDirective))
	}
}

// windowExhausted tells the one call of an exhausted budget to answer now
// (a window source).
func windowExhausted(_ context.Context, r *run, w *window) {
	if r.end.exhausted > 0 {
		w.items = append(w.items, domain.SystemText(ExhaustedDirective))
	}
}
