package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMeterPlusDropsZeros(t *testing.T) {
	assert.Nil(t, Meter(nil).Plus(nil))
	assert.Equal(t, Meter{"a": 3}, Meter{"a": 1, "b": 2}.Plus(Meter{"a": 2, "b": -2}))
	assert.Equal(t, Meter{CounterSteps: 1}, Step{}.Committed(), "the kernel counts every step")
	assert.Equal(t, Meter{CounterSteps: 1, "x": 2}, Step{Meter: Meter{"x": 2}}.Committed())
	assert.Equal(t, []string{"a", "b"}, Meter{"b": 1, "a": 2, "z": 0}.Counters())
}

func TestAncestorIDsNearestFirst(t *testing.T) {
	assert.Equal(t, []string{"p", "r"}, AncestorIDs(Agent{ID: "c", Path: "/r/p/c"}))
	assert.Empty(t, AncestorIDs(Agent{ID: "r", Path: "/r"}))
}

// Crossings: every threshold a commit crosses, in scope, cap, threshold
// order; a stop holds whoever adds to its counter past it.
func TestCrossings(t *testing.T) {
	parent := Agent{ID: "p", Subtree: Meter{"cost": 90}, Caps: []Cap{{Counter: "cost", Scope: CapSubtree, Thresholds: []Threshold{{At: 50, Action: CapNotify}, {At: 100, Action: CapStop}}}}}
	child := Agent{ID: "c", Path: "/p/c", Meter: Meter{"cost": 5}, Subtree: Meter{"cost": 5},
		Caps: []Cap{{Counter: "cost", Scope: CapActor, Thresholds: []Threshold{{At: 10, Action: CapRefuse}}}}}
	ses := Session{Meter: Meter{"cost": 200}, Caps: []Cap{{Counter: "cost", Scope: CapSession, Thresholds: []Threshold{{At: 205, Action: CapNotify}}}}}
	scopes := MeterScopes(child, []Agent{parent}, ses)
	require.Len(t, scopes, 4)

	reached, stops := Crossings(scopes, Meter{"cost": 10})
	assert.Equal(t, []CapReached{
		{Counter: "cost", Scope: CapActor, Actor: "c", At: 10, Spent: 15, Action: CapRefuse},
		{Counter: "cost", Scope: CapSubtree, Actor: "p", At: 100, Spent: 100, Action: CapStop},
		{Counter: "cost", Scope: CapSession, At: 205, Spent: 210, Action: CapNotify},
	}, reached, "the child's spend trips its parent's subtree cap and the session's")
	assert.Equal(t, []CapReached{{Counter: "cost", Scope: CapSubtree, Actor: "p", At: 100, Spent: 100, Action: CapStop}}, stops)

	sends, held := HoldSends(reached, stops, AgentRunning, 3, "")
	assert.True(t, held)
	require.Len(t, sends, 4, "three cap_reached, then the park")
	assert.Equal(t, TypeCapReached, sends[0].Type)
	assert.Equal(t, ToNoOne, sends[0].To, "to no member: the parent hears through its binding")
	assert.Equal(t, LedgerEventPark, sends[3].Type)
	assert.Contains(t, string(sends[3].Body), `"reason":"cap_reached"`)

	// already past the stop: a commit adding to the counter is held again
	// (and says so); one adding nothing is not
	parent.Subtree = Meter{"cost": 120}
	child.Meter, child.Subtree = Meter{"cost": 30}, Meter{"cost": 30}
	reached, stops = Crossings(MeterScopes(child, []Agent{parent}, Session{}), Meter{"cost": 1, CounterSteps: 1})
	assert.Empty(t, reached)
	require.Len(t, stops, 1)
	sends, held = HoldSends(reached, stops, AgentRunning, 1, "")
	assert.True(t, held)
	require.Len(t, sends, 2, "the stop's cap_reached, then the park")
	_, stops = Crossings(MeterScopes(child, []Agent{parent}, Session{}), Meter{CounterSteps: 1})
	assert.Empty(t, stops, "a step that adds nothing to the counter is not held")
	_, held = HoldSends(nil, []CapReached{{Counter: "cost", Action: CapStop}}, AgentClosing, 1, "")
	assert.False(t, held, "a closing actor is not held")
}

// Two thresholds on one cap, a soft one then a hard one: each is reached
// once, by the commit that crosses it.
func TestCrossingsSoftThenHard(t *testing.T) {
	c := []Cap{{Counter: "tokens", Scope: CapActor, Thresholds: []Threshold{{At: 100, Action: CapNotify}, {At: 200, Action: CapStop}}}}
	a := Agent{ID: "a", Caps: c}
	reached, stops := Crossings(MeterScopes(a, nil, Session{}), Meter{"tokens": 150})
	assert.Equal(t, []CapReached{{Counter: "tokens", Scope: CapActor, Actor: "a", At: 100, Spent: 150, Action: CapNotify}}, reached)
	assert.Empty(t, stops)
	a.Meter = Meter{"tokens": 150}
	reached, stops = Crossings(MeterScopes(a, nil, Session{}), Meter{"tokens": 60})
	assert.Equal(t, []CapReached{{Counter: "tokens", Scope: CapActor, Actor: "a", At: 200, Spent: 210, Action: CapStop}}, reached)
	assert.Len(t, stops, 1)
}

func TestMeterViewAllowsAndReached(t *testing.T) {
	var nilView *MeterView
	assert.NoError(t, nilView.Allows("x"), "no view allows everything")
	nilView.Add(Meter{"x": 1})

	a := Agent{ID: "a", Caps: []Cap{{Counter: "calls", Scope: CapActor, Thresholds: []Threshold{{At: 2, Action: CapNotify}, {At: 3, Action: CapRefuse}}}}}
	v := NewMeterView(a, nil, Session{})
	assert.NoError(t, v.Allows("calls"))
	v.Add(Meter{"calls": 2})
	assert.Len(t, v.Reached(), 1, "notify shows in the view")
	assert.NoError(t, v.Allows("calls"), "notify refuses nothing")
	assert.False(t, v.MayStop(Meter{"calls": 1}))
	v.Add(Meter{"calls": 1})
	err := v.Allows("other", "calls")
	assert.True(t, HasCode(err, CodeCapRefused), "%v", err)
	assert.NoError(t, v.Allows("other"))
	assert.EqualValues(t, 3, v.Spent(CapActor, "calls"))

	stop := NewMeterView(Agent{ID: "s", Caps: []Cap{{Counter: CounterSteps, Scope: CapActor, Thresholds: []Threshold{{At: 5, Action: CapStop}}}}}, nil, Session{})
	assert.True(t, stop.MayStop(Meter{CounterSteps: 1}))
}

func TestValidateCaps(t *testing.T) {
	assert.NoError(t, ValidateCaps([]Cap{AllowanceCap(10)}, false, "caps"))
	assert.Error(t, ValidateCaps([]Cap{AllowanceCap(10)}, true, "caps"), "a subtree cap is not the session's")
	assert.Error(t, ValidateCaps([]Cap{{Counter: "x", Scope: CapSession, Thresholds: []Threshold{{At: 1, Action: CapStop}}}}, false, "caps"))
	assert.Error(t, ValidateCaps([]Cap{{Counter: "", Scope: CapActor, Thresholds: []Threshold{{At: 1, Action: CapStop}}}}, false, "caps"))
	assert.Error(t, ValidateCaps([]Cap{{Counter: "x", Scope: CapActor}}, false, "caps"))
	assert.Error(t, ValidateCaps([]Cap{{Counter: "x", Scope: CapActor, Thresholds: []Threshold{{At: 0, Action: CapStop}}}}, false, "caps"))
	assert.Error(t, ValidateCaps([]Cap{{Counter: "x", Scope: CapActor, Thresholds: []Threshold{{At: 1, Action: "halt"}}}}, false, "caps"))
}

func TestCostMeters(t *testing.T) {
	assert.Equal(t, Meter{CounterModelCalls: 1, CounterTokensIn: 10, CounterTokensOut: 2, CounterCostMicros: 7, CounterModelMicros: 7},
		ModelMeter(Usage{Input: 10, Output: 2}, Cost{Priced: true, Total: 7}))
	assert.Equal(t, Meter{CounterModelCalls: 1, CounterUnpricedCalls: 1}, ModelMeter(Usage{}, Unpriced()))
	assert.Equal(t, Meter{CounterToolCalls: 1, CounterCostMicros: 3, CounterToolMicros: 3}, ToolMeter(Cost{Priced: true, Total: 3}))
	assert.Equal(t, Spend{LLMMicros: 7, ToolMicros: 3, Calls: 3, Unpriced: 1},
		SpendOf(ModelMeter(Usage{}, Cost{Priced: true, Total: 7}).Plus(ToolMeter(Cost{Priced: true, Total: 3})).Plus(ToolMeter(Unpriced()))))
}
