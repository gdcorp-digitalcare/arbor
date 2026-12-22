package domain

import "slices"

// Cap lines (docs/2026-11-08-design-console-views.md §5, the session's spend): every cap on
// a session and on its actors read against its counter, with its lines
// named so a reader does not re-derive them from thresholds. A policy's
// reading of the caps and the meter, nothing stored.

// The kinds of cap line.
const (
	CapLineMoney   = "money"   // the session's cap on CounterCostMicros (its budget, when it has a pool)
	CapLineSteps   = "steps"   // the session's cap on CounterSteps (StepsConfig)
	CapLineCounter = "counter" // a session cap on any other counter
	CapLineActor   = "actor"   // an actor's own cap (CapActor)
	CapLineSubtree = "subtree" // an actor's and its descendants' (CapSubtree)
)

// CapLine is one cap read against what its counter has used: Limit the
// hard line (the lowest refuse or stop; for a budget, the pool; with
// neither, the highest threshold), Soft the first line before it that
// only tells (a budget's conserve, a steps cap's tell), WrapUp a budget's
// wrap-up line; Scope the actor an actor or subtree cap is on.
type CapLine struct {
	Kind       string      `json:"kind"`
	Counter    string      `json:"counter"`
	Scope      string      `json:"scope,omitempty"`
	Limit      int64       `json:"limit"`
	Used       int64       `json:"used"`
	Soft       int64       `json:"soft,omitempty"`
	WrapUp     int64       `json:"wrap_up,omitempty"`
	Thresholds []Threshold `json:"thresholds"`
}

// CapLinesOf is every cap of the session and of agents, the session's
// first in their order, then each agent's in the agents' order.
func CapLinesOf(s Session, agents []Agent) []CapLine {
	out := []CapLine{}
	budget := BudgetOf(s)
	for _, c := range CapsOf(s.Caps, CapSession) {
		l := capLine(c, s.Meter.Get(c.Counter))
		switch c.Counter {
		case CounterCostMicros:
			l.Kind = CapLineMoney
			if pool := budget.Pool(); pool > 0 && slices.ContainsFunc(c.Thresholds, func(t Threshold) bool { return t.At == pool }) {
				soft, wrap := budget.SoftPct, budget.WrapPct
				if soft <= 0 {
					soft = DefaultSoftPct
				}
				if wrap <= 0 {
					wrap = DefaultWrapPct
				}
				pct := func(p int) int64 { return (pool*int64(p) + 99) / 100 } // BudgetConfig.Caps's lines
				l.Limit, l.Soft, l.WrapUp = pool, pct(soft), pct(wrap)
			}
		case CounterSteps:
			l.Kind = CapLineSteps
		default:
			l.Kind = CapLineCounter
		}
		out = append(out, l)
	}
	for _, a := range agents {
		for _, c := range a.Caps {
			var l CapLine
			switch c.Scope {
			case CapActor:
				l = capLine(c, a.Meter.Get(c.Counter))
				l.Kind = CapLineActor
			case CapSubtree:
				l = capLine(c, a.Subtree.Get(c.Counter))
				l.Kind = CapLineSubtree
			default:
				continue
			}
			l.Scope = a.ID
			out = append(out, l)
		}
	}
	return out
}

// capLine reads one cap's lines: the hard line is its lowest refuse or
// stop (none: its highest threshold), the soft its lowest notify or tell
// below that.
func capLine(c Cap, used int64) CapLine {
	l := CapLine{Counter: c.Counter, Used: used, Thresholds: slices.Clone(c.Thresholds)}
	if l.Thresholds == nil {
		l.Thresholds = []Threshold{}
	}
	for _, t := range c.Thresholds {
		if (t.Action == CapRefuse || t.Action == CapStop) && (l.Limit == 0 || t.At < l.Limit) {
			l.Limit = t.At
		}
	}
	if l.Limit == 0 {
		for _, t := range c.Thresholds {
			l.Limit = max(l.Limit, t.At)
		}
	}
	for _, t := range c.Thresholds {
		if (t.Action == CapNotify || t.Action == CapTell) && t.At < l.Limit && (l.Soft == 0 || t.At < l.Soft) {
			l.Soft = t.At
		}
	}
	return l
}
