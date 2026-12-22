package loop

import (
	"context"
	"log/slog"

	"github.com/loaapp/arbor/domain"
)

// The child-lifecycle backstops (model.md §7.3a, §10.2). The parent closes
// its children because it knows best which reports it is done with; budget
// pressure is a backstop, in two steps: in conserve the children block asks
// it to (words, never numbers, §10.3), and in wrap_up or exhausted the
// platform closes, at the end of the parent's turn, the reported children
// the turn left alone. (The third backstop, a short default lifetime.idle
// for children, is domain.ChildLifetime; the sweeper does the rest.)

// IdleChildrenNudge ends the children block in conserve mode when a child
// of the agent has reported and is still open.
const IdleChildrenNudge = "Some children have reported and are idle; close the ones you won't need."

// childrenNudge is the line that ends the children block, by the session's
// budget mode: IdleChildrenNudge in conserve when one of this agent's
// children (rows: the session's agents) has reported and is neither closed
// nor closing; "" otherwise.
func (r *run) childrenNudge(mode domain.BudgetMode, rows []domain.Agent) string {
	if mode != domain.BudgetConserve {
		return ""
	}
	if len(r.idleChildren(rows, nil)) == 0 {
		return ""
	}
	return IdleChildrenNudge
}

// idleChildren are this agent's children among rows that have reported
// (childReportEpoch: the durable set, this activation's history, or this
// turn's batch) and are still open, in row order, less skip.
func (r *run) idleChildren(rows []domain.Agent, skip map[string]bool) []string {
	var ids []string
	for _, a := range rows {
		if a.ParentID != r.agent.ID || a.Status == domain.AgentClosed || a.Status == domain.AgentClosing || skip[a.ID] {
			continue
		}
		if _, ok := r.childReportEpoch(a.ID); ok {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

// closeIdleChildren is the wrap-up lever (§10.2): when the session's mode
// is wrap_up or exhausted at the end of the turn, the children that have
// reported and that this turn sent nothing to (a send or any other message
// staged to them) are closed through the close tool's path
// (a terminate sent to each), with a budget.lever audit row and a budget_lever
// ledger event, so the record shows the platform acted, not the model. A
// child the turn closed itself is not listed twice. Without an Agents
// reader nothing is closed; a failed read is logged and closes nothing.
func closeIdleChildren(ctx context.Context, r *run, res *domain.LoopResult) {
	if mode := r.budgetMode(); mode != domain.BudgetWrapUp && mode != domain.BudgetExhausted {
		return
	}
	if r.e.cfg.Agents == nil {
		return
	}
	rows, err := r.e.cfg.Agents.ListAgents(ctx, r.agent.SessionID)
	if err != nil {
		r.log.WarnContext(ctx, "budget lever: list agents", slog.Any("error", err))
		return
	}
	skip := map[string]bool{}
	r.b.mu.Lock()
	for _, id := range r.b.staged.childrenCleared { // a send to a child this turn (or its closed event)
		skip[id] = true
	}
	for _, id := range r.b.closed { // closed by a call this turn, committed with it
		skip[id] = true
	}
	r.b.mu.Unlock()
	for _, s := range res.Send { // a send to it (a terminate among them) this turn
		if s.To.IsActor() {
			skip[string(s.To)] = true
		}
	}
	ids := r.idleChildren(rows, skip)
	if len(ids) == 0 {
		return
	}
	res.Send = append(res.Send, domain.TerminateSends(ids)...)
	res.Audit = append(res.Audit, mustJSON(map[string]any{"event": "budget.lever", "lever": domain.BudgetLeverCloseIdleChildren, "children": ids}))
	notes, sends := domain.LoopEntries([]domain.LedgerEventInput{{Kind: domain.LedgerEventBudgetLever,
		Payload: mustJSON(domain.BudgetLeverPayload{Lever: domain.BudgetLeverCloseIdleChildren, Children: ids})}})
	res.Send = append(res.Send, sends...)
	res.Notes = append(res.Notes, notes...)
	r.log.InfoContext(ctx, "budget lever: closed idle reported children", slog.Any("children", ids))
}
