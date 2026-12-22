package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// ReadCosts is the session's cost view (model.md §10.5) read from the
// meter (docs/2026-10-04-design-kernel.md §7): every agent with its own sums and its
// subtree's (itself and its descendants, rolled up by the commits), split
// model/tool, and the session's. Costs by actor are the journal's
// (docs/2026-10-04-design-access.md §2): a ledger reader's (operators, services, a
// role granted ledger.read), never a participant's.
type ReadCosts struct {
	Coord    domain.Actors
	Archives ArchiveReader // nil: an archived session is unavailable
}

// Do runs the query.
func (u ReadCosts) Do(ctx context.Context, c domain.Caller) (ReadCostsResult, error) {
	session, err := callerSession(c)
	if err != nil {
		return ReadCostsResult{}, err
	}
	if !c.ReadsLedger() {
		return ReadCostsResult{}, c.Refuse("a session's costs are an operator's read, or a role's granted ledger.read")
	}
	agents, err := sessionActors(ctx, u.Coord, u.Archives, session)
	if err != nil {
		return ReadCostsResult{}, err
	}
	cfg := domain.BudgetOf(session)
	res := ReadCostsResult{SessionID: session.ID, SpentMicros: session.Meter.Get(domain.CounterCostMicros), BudgetMicros: cfg.Pool(),
		Mode: cfg.SessionMode(session), OnExhausted: OnExhaustedOf(cfg), Meter: session.Meter, Caps: session.Caps,
		CapLines: domain.CapLinesOf(session, agents)}
	for _, a := range agents {
		res.UnpricedCalls += int(a.Meter.Get(domain.CounterUnpricedCalls))
		own := spendOf(a.Meter)
		var share float64
		if res.SpentMicros > 0 {
			share = float64(own.TotalMicros()) / float64(res.SpentMicros)
		}
		res.Agents = append(res.Agents, AgentCost{AgentID: a.ID, ParentID: a.ParentID, DefinitionURN: a.DefinitionURN, Definition: domain.DefinitionName(a), Path: a.Path,
			Own: own, Inclusive: spendOf(a.Subtree), Share: share, Meter: a.Meter, Subtree: a.Subtree, Caps: a.Caps})
	}
	return res, nil
}

// ReadCostsResult is the forest with its costs.
type ReadCostsResult struct {
	SessionID   string
	SpentMicros int64 // the session's cost_micros, as the commits summed it
	// UnpricedCalls is how many calls of the visible agents nothing could
	// price: SpentMicros leaves them out, so with UnpricedCalls > 0 the
	// spend is a lower bound and a budget does not bound them (tasks 30e).
	UnpricedCalls int
	BudgetMicros  int64 // the session's pool (BudgetConfig.Pool); 0 = none
	Mode          domain.BudgetMode
	// OnExhausted is what the session does with a new user message once
	// its pool is spent (domain.BudgetConfig.OnExhausted): finish (the
	// default) or refuse.
	OnExhausted string
	Meter       domain.Meter // the session's sums, every counter
	Caps        []domain.Cap // the session's caps
	// CapLines is every cap of the session and its actors read against
	// its counter, its lines named (domain.CapLinesOf).
	CapLines []domain.CapLine
	Agents   []AgentCost
}

// OnExhaustedOf is a budget's on_exhausted, its default named.
func OnExhaustedOf(c domain.BudgetConfig) string {
	if c.OnExhausted == "" {
		return domain.OnExhaustedFinish
	}
	return c.OnExhausted
}

// AgentCost is one agent's own and inclusive spend, and its sums.
// Definition is the name of the definition it was built from (an
// instance's is its root's), Share its own spend's part of the session's
// (0..1; 0 when the session has spent nothing).
type AgentCost struct {
	AgentID       string
	ParentID      string
	DefinitionURN string
	Definition    string
	Path          string
	Own           Spend
	Inclusive     Spend
	Share         float64
	Meter         domain.Meter // its own sums
	Subtree       domain.Meter // its subtree's
	Caps          []domain.Cap
}

// Spend splits micro-dollars by what was bought.
type Spend struct {
	LLMMicros  int64
	ToolMicros int64
	Calls      int
	// Unpriced is how many of the calls nothing could price: their spend
	// is unknown, not zero (tasks 30e).
	Unpriced int
}

// TotalMicros is the spend in all.
func (s Spend) TotalMicros() int64 { return s.LLMMicros + s.ToolMicros }

func spendOf(m domain.Meter) Spend {
	sp := domain.SpendOf(m)
	return Spend{LLMMicros: sp.LLMMicros, ToolMicros: sp.ToolMicros, Calls: int(sp.Calls), Unpriced: int(sp.Unpriced)}
}
