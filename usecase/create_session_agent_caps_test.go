package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

func agentCap(counter string, scope domain.CapScope, at int64, action domain.CapAction) domain.Cap {
	return domain.Cap{Counter: counter, Scope: scope, Thresholds: []domain.Threshold{{At: at, Action: action}}}
}

// agents.<name>.caps (the actor as an operator unit): a root of that
// definition takes them at creation after the app-wide actor and subtree
// caps (the finer one last); a root of another definition does not; the
// session pins them by definition name, a template's included, so a child
// takes its definition's at spawn from the pinned definition.
func TestCreateSession_CapsByDefinition(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestModelsJSON)
	appWide := agentCap(domain.CounterSteps, domain.CapActor, 100, domain.CapNotify)
	oneCap := agentCap(domain.CounterCostMicros, domain.CapSubtree, 500_000, domain.CapStop)
	helperCap := agentCap(domain.CounterModelCalls, domain.CapActor, 3, domain.CapRefuse)
	s := careSettings()
	s.Caps = []domain.Cap{appWide, agentCap(domain.CounterCostMicros, domain.CapSession, 1_000_000, domain.CapStop)}
	s.Actors = map[string]domain.ActorTuning{"one": {Caps: []domain.Cap{oneCap}}, "helper": {Caps: []domain.Cap{helperCap}}}
	e.putCare(t, s)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	res = e.everyRoot(t, res)
	one, err := e.coord.GetAgent(context.Background(), res.Roots["one"])
	require.NoError(t, err)
	assert.Equal(t, []domain.Cap{appWide, oneCap}, one.Caps, "the app-wide cap, then the definition's")
	two, err := e.coord.GetAgent(context.Background(), res.Roots["two"])
	require.NoError(t, err)
	assert.Equal(t, []domain.Cap{appWide}, two.Caps, "another definition's caps are not this root's")

	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(res.Session.Params, &params))
	assert.Equal(t, map[string][]domain.Cap{"one": {oneCap}, "helper": {helperCap}}, params.AgentCaps, "pinned by name, the template's too")
	assert.Equal(t, []domain.Cap{helperCap}, params.CapsFor("helper"))
	assert.Nil(t, params.CapsFor("two"))

	// none set: nothing pinned
	s.Actors = nil
	e.putCare(t, s)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	res = e.everyRoot(t, res)
	assert.NotContains(t, string(res.Session.Params), "agent_caps")
}

// A root instance opened after creation takes its definition's caps from
// the pinned definition, as a singleton took them at creation.
func TestOpenRoot_InstanceTakesItsDefinitionsCaps(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, rpgManifest)
	appWide := agentCap(domain.CounterSteps, domain.CapActor, 100, domain.CapNotify)
	whisperCap := agentCap(domain.CounterCostMicros, domain.CapActor, 200_000, domain.CapStop)
	s := rpgSettings()
	s.Caps = []domain.Cap{appWide}
	s.Actors = map[string]domain.ActorTuning{"whisper": {Caps: []domain.Cap{whisperCap}}}
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	e.revise(t, "rpg")
	r := &rpgEnv{env: e, roots: usecase.Roots{Coord: e.coord, Clock: e.clock, IDs: e.ids}, join: usecase.JoinParticipant{Coord: e.coord, Clock: e.clock, IDs: e.ids}}
	r.res, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg"})
	require.NoError(t, err)
	r.sid = r.res.Session.ID
	_, err = call(as(customer), r.join.Coord, r.sid, "", r.join.Do, usecase.JoinParticipantCmd{Role: "player"})
	require.NoError(t, err)

	whisper := r.open(t, customer, "whisper").Agent
	assert.Equal(t, []domain.Cap{appWide, whisperCap}, whisper.Caps)
	table, err := e.coord.GetAgent(context.Background(), r.res.Roots["table"])
	require.NoError(t, err)
	assert.Equal(t, []domain.Cap{appWide}, table.Caps)
}
