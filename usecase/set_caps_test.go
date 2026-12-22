package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A stop holds an agent until its cap is raised (docs/2026-10-04-design-kernel.md §7):
// SetCaps changes the caps and leaves an unpark (by cap) for every agent a
// stop held that no stop holds any more; raising it too little, or caps
// that do not count over the held agent, release nothing; an agent parked
// for another reason is not touched.
func TestSetCapsReleasesWhatAStopHeld(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	ctx := context.Background()
	stop := func(at int64) []domain.Cap {
		return []domain.Cap{{Counter: domain.CounterCostMicros, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: at, Action: domain.CapStop}}}}
	}
	setCaps := usecase.SetCaps{Coord: e.coord, Clock: e.clock, IDs: e.ids}
	_, err := setCaps.Do(as(service), operatorOn(t, e.coord, created.Session.ID), usecase.SetCapsCmd{AgentID: one, Caps: stop(100)})
	require.NoError(t, err)
	e.bootAgent(t, one)
	c, ok, err := e.coord.ClaimAgent(ctx, one, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: one, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Meter: domain.Meter{domain.CounterCostMicros: 150}, Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, one, c.Agent.Epoch))
	held, err := e.coord.GetAgent(ctx, one)
	require.NoError(t, err)
	require.Equal(t, domain.AgentParked, held.Status, "the stop held it")

	res, err := setCaps.Do(as(service), operatorOn(t, e.coord, created.Session.ID), usecase.SetCapsCmd{AgentID: one, Caps: stop(120)})
	require.NoError(t, err)
	assert.Empty(t, res.Released, "still past the raised line")
	assert.Empty(t, e.dueFor(t, one))

	res, err = setCaps.Do(as(service), operatorOn(t, e.coord, created.Session.ID), usecase.SetCapsCmd{AgentID: one, Caps: stop(1000)})
	require.NoError(t, err)
	assert.Equal(t, []string{one}, res.Released)
	due := e.dueFor(t, one)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindUnpark, due[0].Kind)
	var p domain.UnparkPayload
	require.NoError(t, json.Unmarshal(due[0].Payload, &p))
	assert.Equal(t, domain.UnparkPayload{By: usecase.UnparkByCap, Reason: domain.ParkReasonCapReached}, p)

	// a park for another reason is the operator's to lift
	two := parkTwo(t, e, created)
	res, err = setCaps.Do(as(service), operatorOn(t, e.coord, created.Session.ID), usecase.SetCapsCmd{Caps: nil})
	require.NoError(t, err)
	assert.NotContains(t, res.Released, two)

	_, err = setCaps.Do(as(service), operatorOn(t, e.coord, created.Session.ID), usecase.SetCapsCmd{AgentID: one, Caps: []domain.Cap{{Counter: "x", Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: 1, Action: domain.CapStop}}}}})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

func parkTwo(t *testing.T, e *env, created usecase.CreateSessionResult) string {
	t.Helper()
	two := created.Roots["two"]
	e.bootAgent(t, two)
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, two, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: two, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), Status: domain.AgentParked,
		Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: json.RawMessage(`{"reason":"crash","step":1}`)})}, Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, two, c.Agent.Epoch))
	return two
}
