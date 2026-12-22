package arbor_test

import (
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

// The operator's terminate (the Atlassian live test's gap: an operator
// holding admin:write could not end a session, the creator's token could):
// POST /v1/admin/sessions/{id}/terminate ends a session the operator was
// granted nothing on, as itself; the participant's DELETE /v1/apps/{app}/sessions/{id}
// still refuses it; a caller without admin:write is refused the operator's.
func TestAnOperatorTerminatesASession(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(connectedApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: userRoles()})
	alice := n.Identity("cust-alice", domain.AudienceCustomer)
	sid := n.OpenAs(alice, app, nil).Session.ID
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	reader := n.Identity("reader", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)

	code, raw := arbortest.HTTP(t, n, http.MethodDelete, "/v1/apps/"+app+"/sessions/"+sid, ops.Token, nil)
	assert.Equal(t, http.StatusForbidden, code, "the participant's route: %s", raw)
	code, raw = arbortest.HTTP(t, n, http.MethodPost, "/v1/admin/sessions/"+sid+"/terminate", alice.Token, nil)
	assert.Equal(t, http.StatusForbidden, code, "the operator's route is not the creator's: %s", raw)
	code, raw = arbortest.HTTP(t, n, http.MethodPost, "/v1/admin/sessions/"+sid+"/terminate", reader.Token, nil)
	assert.Equal(t, http.StatusForbidden, code, "admin:write, not admin:read: %s", raw)

	code, raw = arbortest.HTTP(t, n, http.MethodPost, "/v1/admin/sessions/"+sid+"/terminate", ops.Token, nil)
	require.Equal(t, http.StatusAccepted, code, "%s", raw)
	assert.Equal(t, float64(1), arbortest.JSONMap(t, raw)["terminated"])
	s, err := n.App.Stores.Coord.GetSession(n.Ctx, sid)
	require.NoError(t, err)
	assert.NotEqual(t, domain.SessionRunning, s.Status)

	code, raw = arbortest.HTTP(t, n, http.MethodPost, "/v1/admin/sessions/"+sid+"/terminate", ops.Token, nil)
	require.Equal(t, http.StatusAccepted, code, "again: nothing more to do: %s", raw)
	assert.Equal(t, float64(0), arbortest.JSONMap(t, raw)["terminated"])
	code, _ = arbortest.HTTP(t, n, http.MethodPost, "/v1/admin/sessions/s-nope/terminate", ops.Token, nil)
	assert.Equal(t, http.StatusNotFound, code)
}
