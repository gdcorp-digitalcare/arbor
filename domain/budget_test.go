package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBudgetModes(t *testing.T) {
	c := BudgetConfig{}
	assert.Equal(t, BudgetNormal, c.Mode(500, 0), "no budget: always normal")
	assert.Equal(t, BudgetNormal, c.Mode(799, 1000))
	assert.Equal(t, BudgetConserve, c.Mode(800, 1000))
	assert.Equal(t, BudgetWrapUp, c.Mode(950, 1000))
	assert.Equal(t, BudgetExhausted, c.Mode(1000, 1000))
	assert.Equal(t, BudgetExhausted, c.Mode(1200, 1000))
	tuned := BudgetConfig{SoftPct: 50, WrapPct: 90}
	assert.Equal(t, BudgetConserve, tuned.Mode(500, 1000))
	assert.Equal(t, BudgetNormal, tuned.Mode(499, 1000))
	assert.Equal(t, BudgetWrapUp, tuned.Mode(900, 1000))
}

// The budget policy as caps on cost_micros (docs/2026-10-04-design-kernel.md §7): the
// modes' lines notify, the pool refuses under on_exhausted: refuse and
// notifies under finish, and the breach (passing the pool plus the overage
// allowance) notifies. No pool, no caps.
func TestBudgetPolicyAsCaps(t *testing.T) {
	assert.Nil(t, BudgetConfig{}.Caps(0), "no pool, no caps")
	assert.Equal(t, []Cap{{Counter: CounterCostMicros, Scope: CapSession, Thresholds: []Threshold{
		{At: 800, Action: CapNotify}, {At: 950, Action: CapNotify}, {At: 1000, Action: CapNotify}, {At: 1101, Action: CapNotify}}}},
		BudgetConfig{}.Caps(1000), "finish: every line notifies; the loop wraps up")
	assert.Equal(t, []Cap{{Counter: CounterCostMicros, Scope: CapSession, Thresholds: []Threshold{
		{At: 500, Action: CapNotify}, {At: 900, Action: CapNotify}, {At: 1000, Action: CapRefuse}, {At: 1251, Action: CapNotify}}}},
		BudgetConfig{SoftPct: 50, WrapPct: 90, OveragePct: 25, OnExhausted: OnExhaustedRefuse}.Caps(1000), "refuse: the pool refuses")
	assert.NoError(t, ValidateCaps(BudgetConfig{}.Caps(3), true, "caps"), "a tiny pool still makes valid thresholds")

	// the modes read the same lines from the meter
	c := BudgetConfig{SessionMicros: 1000}
	for spent, mode := range map[int64]BudgetMode{799: BudgetNormal, 800: BudgetConserve, 950: BudgetWrapUp, 1000: BudgetExhausted} {
		v := NewMeterView(Agent{ID: "a"}, nil, Session{Meter: Meter{CounterCostMicros: spent}})
		assert.Equal(t, mode, c.ModeOf(v), "spent %d", spent)
		assert.Equal(t, mode, c.SessionMode(Session{Meter: Meter{CounterCostMicros: spent}}))
	}
}

// A per-agent allowance is a subtree cap: its spend and its descendants'
// count, and a call declaring cost_micros is refused once it is spent.
func TestAllowanceCap(t *testing.T) {
	a := Agent{ID: "a", Caps: []Cap{AllowanceCap(1000)}, Subtree: Meter{CounterCostMicros: 400}}
	assert.EqualValues(t, 1000, Allowance(a))
	assert.EqualValues(t, 400, Spent(a))
	assert.EqualValues(t, 0, Allowance(Agent{}), "no allowance of its own")
	v := NewMeterView(Agent{ID: "child", Path: "/a/child"}, []Agent{a}, Session{})
	head, ok := v.Headroom(CounterCostMicros)
	assert.True(t, ok)
	assert.EqualValues(t, 600, head, "a child spends within its parent's allowance")
	assert.NoError(t, v.Allows(ModelCounters()...))
	v.Add(Meter{CounterCostMicros: 600})
	assert.True(t, HasCode(v.Allows(ModelCounters()...), CodeCapRefused), "the parent's allowance is spent")
	assert.NoError(t, v.Allows(CounterSteps), "a step that declares no cost goes on")
}

// The overage allowance (§10.2): a turn in flight finishes on it, and the
// breach is the spend first passing budget × (1 + overage): a notify
// threshold one past the limit, so only passing it reaches it.
func TestBudgetOverageAllowance(t *testing.T) {
	c := BudgetConfig{}
	assert.EqualValues(t, 1100, c.Limit(1000), "default 10%")
	assert.EqualValues(t, 1250, BudgetConfig{OveragePct: 25}.Limit(1000))
	assert.EqualValues(t, 0, c.Limit(0), "no budget, no limit")
	breach := func(before, after int64) bool {
		reached, _ := Crossings([]MeterScope{{Scope: CapSession, Spent: Meter{CounterCostMicros: before}, Caps: c.Caps(1000)}}, Meter{CounterCostMicros: after - before})
		for _, r := range reached {
			if r.At == c.Limit(1000)+1 {
				return true
			}
		}
		return false
	}
	assert.True(t, breach(1000, 1101), "this spend passed the limit")
	assert.True(t, breach(900, 1200))
	assert.False(t, breach(1101, 1300), "already past: crossed by an earlier commit")
	assert.False(t, breach(1000, 1100), "at the limit is not past it")
}

func TestBudgetOnExhausted(t *testing.T) {
	assert.False(t, BudgetConfig{}.Refuses(), "finish is the default")
	assert.False(t, BudgetConfig{OnExhausted: OnExhaustedFinish}.Refuses())
	assert.True(t, BudgetConfig{OnExhausted: OnExhaustedRefuse}.Refuses())
	assert.Error(t, BudgetConfig{OnExhausted: "stop"}.Validate())
	assert.Error(t, BudgetConfig{OveragePct: -1}.Validate())
	assert.Error(t, BudgetConfig{ConserveChildFraction: 1.5}.Validate())
	assert.NoError(t, BudgetConfig{OnExhausted: OnExhaustedRefuse, OveragePct: 5, ConserveChildFraction: 0.5}.Validate())
}

// In conserve a spawn's cap is a fraction of the parent's headroom (default
// a quarter); a template's own cap is kept when it is smaller.
func TestBudgetConserveCap(t *testing.T) {
	c := BudgetConfig{}
	assert.EqualValues(t, 250, c.ConserveCap(0, 1000), "no template cap: a quarter of the headroom")
	assert.EqualValues(t, 100, c.ConserveCap(100, 1000), "a smaller template cap stands")
	assert.EqualValues(t, 250, c.ConserveCap(900, 1000), "a larger one shrinks")
	assert.EqualValues(t, 500, BudgetConfig{ConserveChildFraction: 0.5}.ConserveCap(0, 1000))
	assert.EqualValues(t, 1, c.ConserveCap(0, 2), "never zero: zero means no cap")
}

func TestBudgetOfSession(t *testing.T) {
	assert.Equal(t, BudgetConfig{}, BudgetOf(Session{}), "nothing pinned: the defaults")
	s := Session{Definition: Definition{Params: []byte(`{"vars":{},"budget":{"overage_pct":20,"on_exhausted":"refuse"}}`)}}
	assert.Equal(t, BudgetConfig{OveragePct: 20, OnExhausted: OnExhaustedRefuse}, BudgetOf(s))
	assert.Equal(t, BudgetConfig{}, BudgetOf(Session{Definition: Definition{Params: []byte(`{"free":"form"}`)}}), "v1 params pin nothing")
}
