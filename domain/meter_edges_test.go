package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The meter's edges (docs/2026-11-15-report-mutation-triage-kernel-a.md,
// domain/meter.go): what a sum keeps, what a cap's shape refuses, a path's
// segments, the stop that holds an actor still starting, a view that is a
// copy, and what a view says of how much is left.

func detailsOf(t *testing.T, err error) []domain.Detail {
	t.Helper()
	de := domain.As(err)
	require.NotNil(t, de, "%v", err)
	return de.Details
}

// A sum keeps no zero entry, and an empty one is nil, whichever zero it was
// handed and wherever in the map it sits.
func TestAMeterSumKeepsNoZeroEntry(t *testing.T) {
	assert.Nil(t, domain.Meter{}.Plus(domain.Meter{"a": 0}), "a zero added to nothing is nothing")
	assert.Nil(t, domain.Meter(nil).Plus(domain.Meter{"a": 0, "b": 0}))
	assert.Nil(t, domain.Meter{"a": 0}.Clone())
	// the map's order is not fixed: a zero before the others must not end the sum
	o := domain.Meter{"z0": 0, "z1": 0, "z2": 0, "z3": 0, "z4": 0, "z5": 0, "z6": 0, "z7": 0, "n": 4}
	for range 40 {
		assert.Equal(t, domain.Meter{"n": 4}, domain.Meter(nil).Plus(o))
		assert.Equal(t, domain.Meter{"n": 6, "m": 1}, domain.Meter{"n": 2, "m": 1}.Plus(o))
	}
}

// A cap's shape: an unknown scope is named, and a tell is a session cap's.
func TestACapOfAnUnknownScopeIsRefusedByName(t *testing.T) {
	c := domain.Cap{Counter: "cost", Scope: "galaxy", Thresholds: []domain.Threshold{{At: 1, Action: domain.CapNotify}}}
	got := c.Validate("caps[0]")
	require.Len(t, got, 1)
	assert.Equal(t, "caps[0].scope", got[0].Field)
	assert.Equal(t, "unknown_value", got[0].Code)
	assert.Contains(t, got[0].Message, `"galaxy"`)
}

func TestATellOnACapWithNoScopeIsRefusedForItsScopeOnly(t *testing.T) {
	c := domain.Cap{Counter: "cost", Scope: "", Thresholds: []domain.Threshold{{At: 1, Action: domain.CapTell}}}
	got := c.Validate("c")
	require.Len(t, got, 1, "a missing scope is the one thing wrong: a tell is not refused beside it")
	assert.Equal(t, "c.scope", got[0].Field)
	actorTell := domain.Cap{Counter: "cost", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 1, Action: domain.CapTell}}}
	got = actorTell.Validate("c")
	require.Len(t, got, 1)
	assert.Equal(t, "c.thresholds[0].action", got[0].Field)
	sessionTell := domain.Cap{Counter: "cost", Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: 1, Action: domain.CapTell}}}
	assert.Empty(t, sessionTell.Validate("c"))
}

// A row takes the caps of its own scopes; a cap with no scope is named by its
// own check and goes no further, and the check goes on to the caps after it.
func TestCapsOfARowAreCheckedByScopeAndEveryCapIsChecked(t *testing.T) {
	th := []domain.Threshold{{At: 1, Action: domain.CapNotify}}
	noScope := domain.Cap{Counter: "cost", Thresholds: th}
	session := domain.Cap{Counter: "cost", Scope: domain.CapSession, Thresholds: th}
	actor := domain.Cap{Counter: "cost", Scope: domain.CapActor, Thresholds: th}

	// an actor's row refuses a session cap, after a cap with no scope
	got := detailsOf(t, domain.ValidateCaps([]domain.Cap{noScope, session}, false, "caps"))
	var fields []string
	for _, d := range got {
		fields = append(fields, d.Field)
	}
	assert.Equal(t, []string{"caps[0].scope", "caps[1].scope"}, fields)
	assert.Contains(t, got[1].Message, "want actor or subtree")

	// a session's row says what it wants, and a scope-less cap adds nothing beside its own detail
	got = detailsOf(t, domain.ValidateCaps([]domain.Cap{noScope, actor}, true, "caps"))
	fields = nil
	for _, d := range got {
		fields = append(fields, d.Field)
	}
	assert.Equal(t, []string{"caps[0].scope", "caps[1].scope"}, fields, "the scope-less cap's own detail, then the actor cap's")
	assert.Contains(t, got[1].Message, "want session")
	assert.NoError(t, domain.ValidateCaps([]domain.Cap{session}, true, "caps"))
	assert.NoError(t, domain.ValidateCaps([]domain.Cap{actor}, false, "caps"))
	assert.NoError(t, domain.ValidateCaps(nil, true, "caps"))
}

func TestCloneCapsOfNilIsNilAndOtherwiseACopy(t *testing.T) {
	assert.Nil(t, domain.CloneCaps(nil))
	assert.NotNil(t, domain.CloneCaps([]domain.Cap{}))
	src := []domain.Cap{{Counter: "c", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 5, Action: domain.CapStop}}}}
	cp := domain.CloneCaps(src)
	src[0].Thresholds[0].At = 99
	assert.Equal(t, int64(5), cp[0].Thresholds[0].At)
}

// A cap_reached body names a counter, or it is not one.
func TestACapReachedBodyNeedsACounter(t *testing.T) {
	_, ok := domain.CapReachedOf(json.RawMessage(`{}`))
	assert.False(t, ok)
	_, ok = domain.CapReachedOf(json.RawMessage(`{"at":5}`))
	assert.False(t, ok)
	r, ok := domain.CapReachedOf(json.RawMessage(`{"counter":"cost","at":5}`))
	assert.True(t, ok)
	assert.Equal(t, "cost", r.Counter)
	zero, ok := domain.CapReachedOf(json.RawMessage(`nope`))
	assert.False(t, ok)
	assert.Equal(t, domain.CapReached{}, zero)
}

// A path is its ids, nearest first once the actor itself is left out; a
// stray slash is no segment.
func TestAPathHasNoEmptySegments(t *testing.T) {
	assert.Equal(t, []string{"b", "a"}, domain.AncestorIDs(domain.Agent{ID: "c", Path: "/a/b/c"}))
	assert.Equal(t, []string{"b", "a"}, domain.AncestorIDs(domain.Agent{ID: "c", Path: "/a//b/c/"}), "empty segments are not ids")
	assert.Empty(t, domain.AncestorIDs(domain.Agent{ID: "c", Path: ""}))
}

// A stop holds an actor that is running or still initializing, and not one
// that is closing or parked already.
func TestAStopHoldsAnActorStillInitializing(t *testing.T) {
	stop := domain.CapReached{Counter: "cost", Scope: domain.CapActor, Actor: "a", At: 10, Spent: 12, Action: domain.CapStop}
	for _, st := range []domain.AgentStatus{domain.AgentRunning, domain.AgentInitializing} {
		sends, held := domain.HoldSends(nil, []domain.CapReached{stop}, st, 3, "")
		assert.True(t, held, string(st))
		require.Len(t, sends, 2, "the stop not newly reached, then the park")
		assert.Equal(t, domain.TypeCapReached, sends[0].Type)
		assert.Equal(t, domain.LedgerEventPark, sends[1].Type)
	}
	for _, st := range []domain.AgentStatus{domain.AgentClosing, domain.AgentParked} {
		sends, held := domain.HoldSends(nil, []domain.CapReached{stop}, st, 3, "")
		assert.False(t, held, string(st))
		assert.Empty(t, sends)
	}
}

// A view is a copy of the sums and caps as they were at the claim: what the
// row does after it does not move it.
func TestAMeterViewIsACopyOfTheRowsItWasMadeFrom(t *testing.T) {
	cap := domain.Cap{Counter: "cost", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 10, Action: domain.CapRefuse}}}
	subCap := domain.Cap{Counter: "cost", Scope: domain.CapSubtree, Thresholds: []domain.Threshold{{At: 100, Action: domain.CapRefuse}}}
	sessCap := domain.Cap{Counter: "cost", Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: 1000, Action: domain.CapRefuse}}}
	a := domain.Agent{ID: "a", Path: "/p/a", Meter: domain.Meter{"cost": 1}, Subtree: domain.Meter{"cost": 2}, Caps: []domain.Cap{cap, subCap}}
	p := domain.Agent{ID: "p", Path: "/p", Subtree: domain.Meter{"cost": 3}}
	s := domain.Session{Meter: domain.Meter{"cost": 4}, Caps: []domain.Cap{sessCap}}
	v := domain.NewMeterView(a, []domain.Agent{p}, s)

	a.Meter["cost"], a.Subtree["cost"], p.Subtree["cost"], s.Meter["cost"] = 500, 500, 500, 500
	a.Caps[0].Thresholds[0].At, a.Caps[1].Thresholds[0].At, s.Caps[0].Thresholds[0].At = 1, 1, 1

	assert.Equal(t, int64(1), v.Spent(domain.CapActor, "cost"))
	assert.Equal(t, int64(2), v.Spent(domain.CapSubtree, "cost"), "the first subtree is the actor's own")
	assert.Equal(t, int64(4), v.Spent(domain.CapSession, "cost"))
	scopes := v.Scopes()
	require.Len(t, scopes, 4)
	assert.Equal(t, domain.Meter{"cost": 3}, scopes[2].Spent, "the parent's subtree")
	assert.Equal(t, int64(10), scopes[0].Caps[0].Thresholds[0].At)
	assert.Equal(t, int64(100), scopes[1].Caps[0].Thresholds[0].At)
	assert.Equal(t, int64(1000), scopes[3].Caps[0].Thresholds[0].At)
}

// A view of nothing allows everything and has spent nothing; a scope it
// does not have has spent nothing.
func TestANilMeterViewHasSpentNothing(t *testing.T) {
	var v *domain.MeterView
	assert.Equal(t, int64(0), v.Spent(domain.CapActor, "cost"))
	assert.NoError(t, v.Allows("cost"))
	assert.Nil(t, v.Scopes())
	live := domain.NewMeterView(domain.Agent{ID: "a", Meter: domain.Meter{"cost": 7}}, nil, domain.Session{})
	assert.Equal(t, int64(0), live.Spent("galaxy", "cost"), "no such scope")
}

// A refusal says whose cap it was.
func TestARefusalNamesTheCapsActorAndScope(t *testing.T) {
	a := domain.Agent{ID: "kid", Path: "/kid", Meter: domain.Meter{"cost": 5},
		Caps: []domain.Cap{{Counter: "cost", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 5, Action: domain.CapRefuse}}}}}
	err := domain.NewMeterView(a, nil, domain.Session{}).Allows("cost")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeCapRefused))
	assert.Contains(t, err.Error(), "cost has reached kid's actor cap (5 of 5)")

	sess := domain.Session{Meter: domain.Meter{"cost": 9},
		Caps: []domain.Cap{{Counter: "cost", Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: 9, Action: domain.CapStop}}}}}
	err = domain.NewMeterView(domain.Agent{ID: "kid", Path: "/kid"}, nil, sess).Allows("cost")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cost has reached the session's cap (9 of 9)")
}

// Headroom is the tightest refuse or stop threshold of the counter, whichever
// scope it is in, whatever order the caps come in, and never negative.
func TestHeadroomIsTheTightestRefuseOrStopOfThatCounter(t *testing.T) {
	th := func(at int64, act domain.CapAction) []domain.Threshold {
		return []domain.Threshold{{At: at, Action: act}}
	}
	a := domain.Agent{ID: "a", Path: "/a", Meter: domain.Meter{"tokens": 20, "cost": 3}, Subtree: domain.Meter{"tokens": 20, "cost": 3}, Caps: []domain.Cap{
		{Counter: "cost", Scope: domain.CapActor, Thresholds: th(5, domain.CapRefuse)},
		{Counter: "tokens", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 100, Action: domain.CapRefuse}, {At: 50, Action: domain.CapStop}, {At: 10, Action: domain.CapNotify}}},
	}}
	v := domain.NewMeterView(a, nil, domain.Session{})
	head, ok := v.Headroom("tokens")
	require.True(t, ok)
	assert.Equal(t, int64(30), head, "50 less the 20 spent: not the notify at 10, not the cap on cost, not the looser 100")
	head, ok = v.Headroom("cost")
	require.True(t, ok)
	assert.Equal(t, int64(2), head)
	_, ok = v.Headroom("nothing")
	assert.False(t, ok, "no cap on it")

	over := domain.NewMeterView(domain.Agent{ID: "a", Path: "/a", Meter: domain.Meter{"cost": 15},
		Caps: []domain.Cap{{Counter: "cost", Scope: domain.CapActor, Thresholds: th(10, domain.CapRefuse)}}}, nil, domain.Session{})
	head, ok = over.Headroom("cost")
	require.True(t, ok)
	assert.Equal(t, int64(0), head, "past the threshold: nothing is left, not less than nothing")
}

// A commit may reach a stop only through a counter it adds to that a stop
// holds.
func TestMayStopNeedsAStopOnACounterTheCommitAdds(t *testing.T) {
	stop := func(counter string) domain.Cap {
		return domain.Cap{Counter: counter, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 10, Action: domain.CapStop}}}
	}
	notify := domain.Cap{Counter: "tokens", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 10, Action: domain.CapNotify}}}
	v := domain.NewMeterView(domain.Agent{ID: "a", Path: "/a", Caps: []domain.Cap{stop("cost"), stop("tokens")}}, nil, domain.Session{})
	assert.True(t, v.MayStop(domain.Meter{"tokens": 1}), "the second cap of the scope")
	assert.True(t, v.MayStop(domain.Meter{"cost": 1}))
	assert.False(t, v.MayStop(domain.Meter{"steps": 1}), "a stop on other counters")
	assert.False(t, v.MayStop(nil))

	soft := domain.NewMeterView(domain.Agent{ID: "a", Path: "/a", Caps: []domain.Cap{notify}}, nil, domain.Session{})
	assert.False(t, soft.MayStop(domain.Meter{"tokens": 1}), "a notify holds no one")

	onlyCost := domain.NewMeterView(domain.Agent{ID: "a", Path: "/a", Caps: []domain.Cap{stop("cost")}}, nil, domain.Session{})
	assert.False(t, onlyCost.MayStop(domain.Meter{"tokens": 1}), "a stop on a counter the commit does not add to")
}
