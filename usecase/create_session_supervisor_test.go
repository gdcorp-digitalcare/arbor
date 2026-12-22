package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// supervisorManifest is manifestV2JSON plus the SDK's supervisor() root and the
// memory scope its notes live at (uses.memory.scopes: app/all).
func supervisorManifest() string {
	m := strings.Replace(manifestV2JSON, `"roots": ["one", "two"]`, `"roots": ["one", "two", "supervisor"]`, 1)
	m = strings.Replace(m, `"app": "care",`, `"app": "care", "uses": {"memory": {"scopes": ["app/all"]}},`, 1)
	return strings.Replace(m,
		`"agents": {`, `"agents": {
    "supervisor": {"instructions": "supervise", "modules": {"supervisor": {},
      "wiretap": {"source": "*", "descendants": true, "events": ["park", "budget_exceeded", "turn_crashed"], "inbound": [], "outbound": []},
      "wake": {"on": ["wiretap"], "batch": {"count": 5, "within": "5s"}},
      "notes": {"keys": {"diagnosis": {"scope": "app"}}}}},`, 1)
}

// A forest-wide events tap (source "*") becomes one forest binding for the
// supervisor, every root's tree but its own, carrying the event kinds and no
// inbound or outbound defaults; the session pins the supervisor mode (observe
// by default).
func TestCreateSession_SupervisorForestEventsTap(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	require.NoError(t, publishWithModules(t, e, acceptsModules{}, supervisorManifest()))
	e.create.Modules = acceptsModules{}
	putWithModules(t, e, careSettings())
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	res = e.everyRoot(t, res)

	supervisorID := res.Roots["supervisor"]
	binds := bindingsTo(t, e.coord, res.Session.ID, supervisorID)
	require.Len(t, binds, 1, "one forest binding")
	b := binds[0]
	assert.Equal(t, domain.BindingSource{Kind: domain.BindForest, Actor: supervisorID, Descendants: true}, b.Source, "every root but the supervisor itself")
	assert.Equal(t, []string{"park", "budget_exceeded", "turn_crashed"}, b.Types, "an events tap takes no inbound defaults: no heard")
	assert.Equal(t, domain.MadeByDefinition, b.Made)
	r, err := e.coord.GetAgent(ctx, supervisorID)
	require.NoError(t, err)
	assert.True(t, r.IsSupervisor())
	w, _, err := domain.ModuleConfig[domain.WiretapConfig](r.Modules, domain.ModuleWiretap)
	require.NoError(t, err)
	assert.Equal(t, "*", w.Source, "the row keeps the forest source")

	assert.Equal(t, domain.SupervisorObserve, domain.SupervisorOf(res.Session).Mode)
	var p domain.SessionParams
	require.NoError(t, json.Unmarshal(res.Session.Params, &p))
	require.NotNil(t, p.Supervisor, "an app with a supervisor pins its mode")

	// heal from settings is pinned as given
	s := careSettings()
	s.Supervisor = &domain.SupervisorConfig{Mode: domain.SupervisorHeal}
	s.Version = 1
	putWithModules(t, e, s)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	res = e.everyRoot(t, res)
	assert.Equal(t, domain.SupervisorHeal, domain.SupervisorOf(res.Session).Mode)
}

// putWithModules is putCare on a node whose module catalog accepts every
// declaration.
func putWithModules(t *testing.T, e *env, s domain.AppSettings) {
	t.Helper()
	stored, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	_, err = usecase.PublishRevision{Coord: e.cat, Clock: e.clock, Modules: acceptsModules{}}.Do(as(service), usecase.PublishRevisionCmd{App: stored.App})
	require.NoError(t, err)
}

// acceptsModules is a node's module catalog that accepts every declaration
// as given.
type acceptsModules struct{}

func (acceptsModules) Accept(uses map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	return uses, nil
}

func TestCreateSession_NoSupervisorPinsNoSupervisorMode(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	e.putCare(t, careSettings())
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	res = e.everyRoot(t, res)
	var p domain.SessionParams
	require.NoError(t, json.Unmarshal(res.Session.Params, &p))
	assert.Nil(t, p.Supervisor)
}

func TestPutAppSettings_SupervisorModeValidated(t *testing.T) {
	e := newEnv(t)
	s := careSettings()
	s.Supervisor = &domain.SupervisorConfig{Mode: "everything"}
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// bindingsTo is the bindings of a session that target actor (no Gateway).
func bindingsTo(t *testing.T, coord domain.CoordinationStore, sessionID, actor string) []domain.Binding {
	t.Helper()
	bs, err := coord.ListBindings(context.Background(), sessionID)
	require.NoError(t, err)
	var out []domain.Binding
	for _, b := range bs {
		if b.Target.Actor == actor && b.Source.Kind != domain.BindSession {
			out = append(out, b)
		}
	}
	return out
}
