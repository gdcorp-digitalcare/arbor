package usecase_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The session level (docs/configuration-model.md §5, §9 decision 1): a key
// tagged session may be given at the open, app.caps the first. The session's
// caps replace the app's for that session (a session cap on the session's
// row, an actor or subtree cap on its roots), the values are pinned on the
// session, and a key that does not allow the session level is refused,
// naming the key and its scopes.
func TestCreateSession_TheSessionLevel(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestModelsJSON)
	appSession := agentCap(domain.CounterCostMicros, domain.CapSession, 1_000_000, domain.CapStop)
	appActor := agentCap(domain.CounterSteps, domain.CapActor, 100, domain.CapNotify)
	s := careSettings()
	s.Caps = []domain.Cap{appSession, appActor}
	e.putCare(t, s)

	mine := agentCap(domain.CounterSteps, domain.CapSession, 7, domain.CapStop)
	mineActor := agentCap(domain.CounterModelCalls, domain.CapActor, 3, domain.CapRefuse)
	given, err := json.Marshal([]domain.Cap{mine, mineActor})
	require.NoError(t, err)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Settings: domain.SessionSettings{"app.caps": given}})
	require.NoError(t, err)
	assert.Contains(t, res.Session.Caps, mine, "the session's own cap")
	assert.NotContains(t, res.Session.Caps, appSession, "the session level replaces the app's")
	res = e.everyRoot(t, res)
	one, err := e.coord.GetAgent(t.Context(), res.Roots["one"])
	require.NoError(t, err)
	assert.Equal(t, []domain.Cap{mineActor}, one.Caps, "a root takes the session's actor caps")

	params := domain.ParamsOf(res.Session)
	assert.JSONEq(t, string(given), string(params.Settings["app.caps"]), "pinned on the session")
	v, from := domain.KernelSettings().Resolve(&s, "", params.Settings, "app.caps")
	assert.Equal(t, domain.LevelSession, from)
	assert.JSONEq(t, string(given), string(v))

	// without settings: the app's
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	assert.Contains(t, res.Session.Caps, appSession)
	assert.Nil(t, domain.ParamsOf(res.Session).Settings, "nothing pinned")

	// a key whose scopes leave out the session level is refused
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Settings: domain.SessionSettings{"app.budget.soft_pct": json.RawMessage(`50`)}})
	require.Error(t, err)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err))
	d := domain.As(err).Details
	require.Len(t, d, 1)
	assert.Equal(t, "settings.app.budget.soft_pct", d[0].Field)
	assert.Equal(t, "scope", d[0].Code)
	assert.Equal(t, "app", d[0].Value)

	// a value that does not make caps is refused too
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Settings: domain.SessionSettings{"app.caps": json.RawMessage(`[{"counter":"steps","scope":"galaxy","thresholds":[{"at":1,"action":"stop"}]}]`)}})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), domain.CodeOf(err))
}
