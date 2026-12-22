package stress_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest/stress"
)

// theModel is a harness whose store is the reference model itself: what
// the harness says of a trace with no store's own behavior in it.
func theModel(testing.TB) stress.Harness { return stress.Harness{Store: stress.NewModel()} }

// Every fixed case runs clean with the model as the store: what failed
// there was a store or the harness (stress.Fixed says what each was).
func TestTheFixedCases(t *testing.T) {
	stress.Fixed(t, "model", theModel)
}

// Two roots killed one after the other close at two positions no row
// holds, with no row between them; normalized, they keep their order.
func TestTheNormalizerKeepsTheOrderOfCloses(t *testing.T) {
	ts, err := stress.Traces()
	require.NoError(t, err)
	trace := ts["seed2076400032-two-roots-closed-back-to-back"]
	m := stress.NewModel()
	for _, op := range trace {
		stress.Exec(t.Context(), m, op)
	}
	raw, err := stress.Observe(t.Context(), m, []string{"s1"}, nil, trace[len(trace)-1].At)
	require.NoError(t, err)
	closed := func(s *stress.Snapshot) map[string]int64 {
		out := map[string]int64{}
		for _, a := range s.Sessions["s1"].Agents {
			out[a.ID] = a.ClosedPos
		}
		return out
	}
	r, n := closed(raw), closed(stress.Normalize(raw))
	require.Less(t, r["r3"], r["r2"], "r3, the sender, closed first")
	require.Less(t, n["r3"], n["r2"], "and still does, normalized")
	var violations []stress.Violation
	for _, v := range stress.Check(stress.Normalize(raw), stress.Facts{}) {
		if v.Invariant == "NothingSentIsLostAtAClose" {
			violations = append(violations, v)
		}
	}
	require.Empty(t, violations)
}

// A trace cut short replays as a run does: drained before its liveness
// is checked, so a prefix of a run that passes reports nothing.
func TestAReplayDrainsATraceCutShort(t *testing.T) {
	ts, err := stress.Traces()
	require.NoError(t, err)
	trace := ts["seed2076400032-two-roots-closed-back-to-back"][:3] // create, claim both roots, r2 commits
	m := stress.NewModel()
	for _, op := range trace {
		stress.Exec(t.Context(), m, op)
	}
	now := trace[len(trace)-1].At
	snap, err := stress.Observe(t.Context(), m, []string{"s1"}, nil, now)
	require.NoError(t, err)
	require.NotEmpty(t, stress.Quiescent(snap, now), "the prefix leaves work undone: undrained, it is not quiescent")
	if fail := stress.Replay(t, "model", theModel, trace, 0); fail != nil {
		t.Fatal(fail.Error())
	}
}
