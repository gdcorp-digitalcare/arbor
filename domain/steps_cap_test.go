package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The steps cap (docs/model.md §2.7 "The steps cap"): a session cap on the
// kernel's own counter, told to the entry root at the cap and holding the
// session's actors past the grace.
func TestStepsConfigCaps(t *testing.T) {
	assert.Nil(t, StepsConfig{}.Caps(), "no cap by default")
	assert.Equal(t, []Cap{{Counter: CounterSteps, Scope: CapSession, Thresholds: []Threshold{{At: 200, Action: CapTell}, {At: 220, Action: CapStop}}}},
		StepsConfig{Cap: 200}.Caps(), "the grace defaults to a tenth of the cap")
	assert.Equal(t, []Cap{{Counter: CounterSteps, Scope: CapSession, Thresholds: []Threshold{{At: 30, Action: CapTell}, {At: 40, Action: CapStop}}}},
		StepsConfig{Cap: 30}.Caps(), "and to ten steps at least")
	assert.Equal(t, []Cap{{Counter: CounterSteps, Scope: CapSession, Thresholds: []Threshold{{At: 30, Action: CapTell}, {At: 35, Action: CapStop}}}},
		StepsConfig{Cap: 30, Grace: 5}.Caps())

	assert.NoError(t, StepsConfig{Cap: 10, Grace: 1}.Validate())
	err := StepsConfig{Cap: -1, Grace: -2}.Validate()
	require.Error(t, err)
	assert.Len(t, As(err).Details, 2)

	assert.Equal(t, StepsConfig{Cap: 50, Grace: 3}, StepsConfig{Cap: 10, Grace: 3}.Over(StepsConfig{Cap: 50}), "the open's cap over the settings', the settings' grace kept")
	assert.Equal(t, StepsConfig{Cap: 10, Grace: 3}, StepsConfig{Cap: 10, Grace: 3}.Over(StepsConfig{}))

	ses := Session{Caps: append(StepsConfig{Cap: 30, Grace: 5}.Caps(), Cap{Counter: CounterCostMicros, Scope: CapSession, Thresholds: []Threshold{{At: 9, Action: CapNotify}}})}
	assert.Equal(t, StepsConfig{Cap: 30, Grace: 5}, StepsOf(ses), "read back from the session's caps")
	assert.Equal(t, StepsConfig{}, StepsOf(Session{}))
}

// tell is a session cap's action: notify, and the session's entry root is
// sent the cap_reached (a kernel notice in its inbox); it refuses nothing.
func TestCapTell(t *testing.T) {
	assert.Empty(t, Cap{Counter: CounterSteps, Scope: CapSession, Thresholds: []Threshold{{At: 1, Action: CapTell}}}.Validate("caps[0]"))
	d := Cap{Counter: CounterSteps, Scope: CapActor, Thresholds: []Threshold{{At: 1, Action: CapTell}}}.Validate("caps[0]")
	require.Len(t, d, 1)
	assert.Equal(t, "caps[0].thresholds[0].action", d[0].Field, "tell is the session's: it tells the entry root")

	ses := Session{EntryAgent: "root", Meter: Meter{CounterSteps: 29}, Caps: StepsConfig{Cap: 30, Grace: 5}.Caps()}
	child := Agent{ID: "c", Path: "/root/c"}
	reached, stops := Crossings(MeterScopes(child, nil, ses), Meter{CounterSteps: 1})
	require.Len(t, reached, 1)
	assert.Empty(t, stops)
	sends, held := HoldSends(reached, stops, AgentRunning, 4, "root")
	assert.False(t, held)
	require.Len(t, sends, 2)
	assert.Equal(t, ToNoOne, sends[0].To, "the fact, as every crossing writes")
	assert.Equal(t, Address("root"), sends[1].To, "and the notice to the entry root")
	assert.Equal(t, TypeCapReached, sends[1].Type)
	var r CapReached
	require.NoError(t, json.Unmarshal(sends[1].Body, &r))
	assert.Equal(t, CapReached{Counter: CounterSteps, Scope: CapSession, At: 30, Spent: 30, Action: CapTell}, r)

	sends, _ = HoldSends(reached, stops, AgentRunning, 4, "")
	assert.Len(t, sends, 1, "no entry root to tell (closed, or none): the fact alone")

	v := NewMeterView(child, nil, Session{Meter: Meter{CounterSteps: 30}, Caps: ses.Caps})
	assert.NoError(t, v.Allows(CounterSteps), "tell refuses nothing")
	_, limited := v.Headroom(CounterSteps)
	assert.True(t, limited, "the grace's stop is the headroom")

	// past the grace: every commit holds its actor
	ses.Meter = Meter{CounterSteps: 34}
	_, stops = Crossings(MeterScopes(child, nil, ses), Meter{CounterSteps: 1})
	require.Len(t, stops, 1)
	assert.Equal(t, CapStop, stops[0].Action)
}
