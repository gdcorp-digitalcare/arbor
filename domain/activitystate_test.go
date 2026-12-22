package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The busy rule: an activity is open while a call, a child's report, a
// crash, a park, a turn's final step or the actor's own close is
// outstanding, and over when none is.
func TestAnActivityIsOpenWhileAnythingIsOutstanding(t *testing.T) {
	var s ActivityState
	assert.False(t, s.Open(), "an actor before its first activity")
	s.Begin("a1", 2, 10)
	assert.Equal(t, ActivityState{ID: "a1:2", Epoch: 2, N: 1, FirstPos: 10}, s)
	assert.False(t, s.Open(), "begun, nothing outstanding yet")

	for name, c := range map[string]struct{ set, clear func(*ActivityState) }{
		"a held call":         {func(s *ActivityState) { s.Hold("c1") }, func(s *ActivityState) { s.Settle("c1") }},
		"a child's report":    {func(s *ActivityState) { s.Spawned("k1") }, func(s *ActivityState) { s.Reported("k1") }},
		"a turn not final":    {func(s *ActivityState) { s.Stepped(false) }, func(s *ActivityState) { s.Stepped(true) }},
		"a crash not retried": {func(s *ActivityState) { s.CrashedTurn() }, func(s *ActivityState) { s.Stepped(true) }},
		"a park":              {func(s *ActivityState) { s.Parked = true }, func(s *ActivityState) { s.Parked = false }},
		"its own close":       {func(s *ActivityState) { s.Closing = true }, func(s *ActivityState) { s.Closed() }},
	} {
		x := s
		c.set(&x)
		assert.True(t, x.Open(), "%s holds it open", name)
		c.clear(&x)
		assert.False(t, x.Open(), "%s settled", name)
	}

	s.Hold("c1")
	s.Spawned("k1")
	s.Stepped(false)
	s.Closed()
	assert.False(t, s.Open(), "a close settles everything outstanding")
	s.Begin("a1", 5, 40)
	assert.Equal(t, "a1:5", s.ID)
	assert.Equal(t, 2, s.N, "the actor's second activity")
	assert.Equal(t, int64(40), s.FirstPos)
}

// The state as a step's note carries it: its sets sorted, and read back as
// it was written.
func TestAnActivityStateRoundTripsAsJSON(t *testing.T) {
	var s ActivityState
	s.Begin("a1", 3, 7)
	s.Hold("c2")
	s.Hold("c1")
	s.Spawned("k9")
	s.Stepped(false)
	b, err := json.Marshal(s)
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":"a1:3","epoch":3,"n":1,"first_pos":7,"held":["c1","c2"],"children":["k9"],"turn_open":true}`, string(b))
	var back ActivityState
	require.NoError(t, json.Unmarshal(b, &back))
	assert.Equal(t, s.Held(), back.Held())
	assert.Equal(t, s.OwedBy(), back.OwedBy())
	assert.True(t, back.Holds("c1") && back.Owes("k9") && back.TurnOpen)
	assert.Equal(t, s.ID, back.ID)
}
