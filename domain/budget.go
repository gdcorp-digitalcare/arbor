package domain

import (
	"encoding/json"
	"fmt"
	"sort"
)

// Budgets (model.md §10) are a policy over the meter (meter.go), not a
// kernel mechanism: the session's pool and the app's thresholds are pinned
// at creation and translated into caps on CounterCostMicros (BudgetConfig.
// Caps) on the session row; a per-agent allowance (a subagent template's
// cap_micros) is a subtree cap on the child (AllowanceCap). The kernel sums
// the spend and evaluates the caps in the commit; the loop reads the modes
// below from the meter view and pulls its levers. The model is never told a
// number (§10.3).

// BudgetMode is where the pool stands against its soft and hard limits.
type BudgetMode string

const (
	BudgetNormal    BudgetMode = "normal"
	BudgetConserve  BudgetMode = "conserve"  // past the soft max: shrink spawns, compact sooner
	BudgetWrapUp    BudgetMode = "wrap_up"   // near the limit: no spawns, steer toward concluding
	BudgetExhausted BudgetMode = "exhausted" // over the limit: a turn in flight finishes on the overage allowance
)

// BudgetConfig is the app's budget policy: the default pool for a new
// session, the thresholds that divide it into modes, in percent, and what
// happens at and past the limit. A session pins it at creation
// (SessionParams.Budget), so the policy never changes under a running
// conversation; BudgetOf reads it back.
type BudgetConfig struct {
	// SessionMicros is the default pool in the settings; pinned on a
	// session, the session's own pool (the creator's budget_micros, else
	// the default). 0 = none.
	SessionMicros int64 `json:"session_micros,omitempty" arbor:""`
	SoftPct       int   `json:"soft_pct,omitempty" arbor:""` // conserve from here; default 80
	WrapPct       int   `json:"wrap_pct,omitempty" arbor:""` // wrap_up from here; default 95
	// OveragePct is the overage allowance (§10.2) in percent of the pool: a
	// turn already talking to a person finishes on it, and spend passing
	// budget × (1 + OveragePct/100) is the breach, a notify threshold on
	// the session's cost cap (a cap_reached entry); default 10.
	OveragePct int `json:"overage_pct,omitempty" arbor:""`
	// OnExhausted is what an exhausted session does with a new user
	// message: finish (the default) runs the turn, which makes at most one
	// model call, offered no tools, under the conserve directive; refuse
	// turns the message away at the door (conflict.budget_exhausted) and no
	// turn starts.
	OnExhausted string `json:"on_exhausted,omitempty" arbor:""`
	// ConserveChildFraction is the share of the parent's headroom a child
	// spawned in conserve mode may get (§10.2 lever 1); default 0.25.
	ConserveChildFraction float64 `json:"conserve_child_fraction,omitempty" arbor:""`
}

// Defaults and values.
const (
	DefaultSoftPct               = 80
	DefaultWrapPct               = 95
	DefaultOveragePct            = 10
	DefaultConserveChildFraction = 0.25

	OnExhaustedFinish = "finish"
	OnExhaustedRefuse = "refuse"
)

// Validate checks the policy's shape.
func (c BudgetConfig) Validate() error {
	var details []Detail
	if c.SessionMicros < 0 {
		details = append(details, FieldDetail("budget.session_micros", "range", "0 or more micro-dollars"))
	}
	for _, f := range []struct {
		name string
		v    int
	}{{"soft_pct", c.SoftPct}, {"wrap_pct", c.WrapPct}} {
		if f.v < 0 || f.v > 100 {
			details = append(details, FieldDetail("budget."+f.name, "range", "a percentage, 0 (the default) to 100"))
		}
	}
	if c.OveragePct < 0 || c.OveragePct > 1000 {
		details = append(details, FieldDetail("budget.overage_pct", "range", "a percentage, 0 (the default) to 1000"))
	}
	switch c.OnExhausted {
	case "", OnExhaustedFinish, OnExhaustedRefuse:
	default:
		details = append(details, FieldDetail("budget.on_exhausted", "unknown_value", fmt.Sprintf("unknown value %q; want finish or refuse", c.OnExhausted)))
	}
	if c.ConserveChildFraction < 0 || c.ConserveChildFraction > 1 {
		details = append(details, FieldDetail("budget.conserve_child_fraction", "range", "a fraction, 0 (the default) to 1"))
	}
	if len(details) > 0 {
		return Invalid("invalid budget", details...)
	}
	return nil
}

// Limit is the budget plus the overage allowance: past it the session has
// breached its budget. 0 without a budget.
func (c BudgetConfig) Limit(budget int64) int64 {
	if budget <= 0 {
		return 0
	}
	pct := c.OveragePct
	if pct <= 0 {
		pct = DefaultOveragePct
	}
	return budget + budget*int64(pct)/100
}

// Refuses says an exhausted session turns new user messages away.
func (c BudgetConfig) Refuses() bool { return c.OnExhausted == OnExhaustedRefuse }

// ConserveCap is the cap of a child spawned in conserve mode: the
// configured fraction of the parent's headroom, or the template's own cap
// when that is smaller; never 0 (0 is "no cap").
func (c BudgetConfig) ConserveCap(templateCap, headroom int64) int64 {
	f := c.ConserveChildFraction
	if f <= 0 {
		f = DefaultConserveChildFraction
	}
	limit := max(int64(float64(headroom)*f), 1)
	if templateCap > 0 {
		return min(templateCap, limit)
	}
	return limit
}

// BudgetOf is the budget policy the session pinned at creation; the
// defaults when it pinned none (or its params are free-form).
func BudgetOf(s Session) BudgetConfig {
	var p struct {
		Budget *BudgetConfig `json:"budget"`
	}
	if json.Unmarshal(s.Params, &p) != nil || p.Budget == nil {
		return BudgetConfig{}
	}
	return *p.Budget
}

// Mode is the mode of a pool: normal without a budget.
func (c BudgetConfig) Mode(spent, budget int64) BudgetMode {
	if budget <= 0 {
		return BudgetNormal
	}
	soft, wrap := c.SoftPct, c.WrapPct
	if soft <= 0 {
		soft = DefaultSoftPct
	}
	if wrap <= 0 {
		wrap = DefaultWrapPct
	}
	pct := spent * 100 / budget
	switch {
	case spent >= budget:
		return BudgetExhausted
	case pct >= int64(wrap):
		return BudgetWrapUp
	case pct >= int64(soft):
		return BudgetConserve
	}
	return BudgetNormal
}

// Pool is the session's pool: the budget it pinned at creation (0 = none).
func (c BudgetConfig) Pool() int64 { return c.SessionMicros }

// Caps is the policy as the session's caps on CounterCostMicros, for a
// pool (none without one): conserve and wrap_up are notify thresholds the
// loop reacts to; the pool is refuse under on_exhausted: refuse (a call
// declaring the counter is refused before it runs, and the door turns new
// messages away) and notify under finish (the loop's wrap-up: one last
// call, tools off); the pool plus the overage allowance is a notify
// threshold, the breach (it was the budget_exceeded event).
func (c BudgetConfig) Caps(pool int64) []Cap {
	if pool <= 0 {
		return nil
	}
	soft, wrap := c.SoftPct, c.WrapPct
	if soft <= 0 {
		soft = DefaultSoftPct
	}
	if wrap <= 0 {
		wrap = DefaultWrapPct
	}
	atPool := CapNotify
	if c.Refuses() {
		atPool = CapRefuse
	}
	var ts []Threshold
	add := func(at int64, a CapAction) {
		if at <= 0 {
			at = 1
		}
		for _, t := range ts {
			if t.At == at && t.Action == a {
				return
			}
		}
		ts = append(ts, Threshold{At: at, Action: a})
	}
	pct := func(p int) int64 { return (pool*int64(p) + 99) / 100 } // Mode's "spent*100/pool >= p"
	add(pct(soft), CapNotify)
	add(pct(wrap), CapNotify)
	add(pool, atPool)
	add(c.Limit(pool)+1, CapNotify) // passing the limit is the breach
	sort.SliceStable(ts, func(i, j int) bool { return ts[i].At < ts[j].At })
	return []Cap{{Counter: CounterCostMicros, Scope: CapSession, Thresholds: ts}}
}

// ModeOf is the session's mode as an activation sees its meter: the
// session's spend on CounterCostMicros against the pinned pool.
func (c BudgetConfig) ModeOf(v *MeterView) BudgetMode {
	return c.Mode(v.Spent(CapSession, CounterCostMicros), c.Pool())
}

// SessionMode is the session's mode from its row's meter.
func (c BudgetConfig) SessionMode(s Session) BudgetMode {
	return c.Mode(s.Meter.Get(CounterCostMicros), c.Pool())
}

// AllowanceCap is a per-agent allowance in micro-dollars as a cap: the
// agent and its descendants (subtree) may spend that much, then a call
// declaring CounterCostMicros is refused. A child's spend counts against
// its parent's allowance, so a parent cannot hand out more than it has.
func AllowanceCap(micros int64) Cap {
	return Cap{Counter: CounterCostMicros, Scope: CapSubtree, Thresholds: []Threshold{{At: micros, Action: CapRefuse}}}
}

// Allowance is an agent's allowance: the lowest refuse or stop threshold
// on CounterCostMicros among its own caps (0 = none).
func Allowance(a Agent) int64 {
	var out int64
	for _, c := range a.Caps {
		if c.Counter != CounterCostMicros {
			continue
		}
		for _, t := range c.Thresholds {
			if (t.Action == CapRefuse || t.Action == CapStop) && (out == 0 || t.At < out) {
				out = t.At
			}
		}
	}
	return out
}

// Spent is what an agent and its descendants have spent, in micro-dollars
// (its subtree sum of CounterCostMicros).
func Spent(a Agent) int64 { return a.Subtree.Get(CounterCostMicros) }
