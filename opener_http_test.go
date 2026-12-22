package arbor_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

// K-65 on the wire: the open route answers a repeated external_id to its
// opener only (anyone else: 409 conflict.duplicate naming nothing of the
// session), refuses the prefixes the node derives its own under, and serves
// the session's external_id to its opener and operators only.
// deskAppTS is a one-root app whose customer role takes several people
// (the first opens, the rest join), for the opener tests.
const deskAppTS = `import { actor, bundle } from '@arbor/sdk';
const desk = actor('desk', { state: {} }).participants(['customer']).receive(() => {});
export default bundle({ app: 'desk', roots: [desk], session: { roles: { customer: { max: 5, principal: true } }, exposed: [desk] } });
`

// deskNode boots a node with the desk app, its customer role admitting
// customers and employees.
func deskNode(t *testing.T, opts ...arbortest.Option) (*arbortest.Node, string) {
	t.Helper()
	n := arbortest.New(t, opts...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(deskAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer"), domain.AdmitAudience("employee"), domain.AdmitAudience("service")}}})
	return n, app
}

func TestOpenRouteAnswersARepeatOnlyToItsOpener(t *testing.T) {
	n, app := deskNode(t)
	ana := n.Identity("ana", "customer")
	bo := n.Identity("bo", "customer")
	op := n.Identity("op", "employee")
	open := "/v1/apps/" + app + "/ingress/latest/sessions"
	body := map[string]any{"external_id": "ticket-77"}

	code, raw := arbortest.HTTP(t, n, http.MethodPost, open, ana.Token, body)
	require.Equal(t, http.StatusCreated, code, string(raw))
	var first struct {
		SessionID  string `json:"session_id"`
		ExternalID string `json:"external_id"`
	}
	require.NoError(t, json.Unmarshal(raw, &first))
	assert.Equal(t, "ticket-77", first.ExternalID)

	code, raw = arbortest.HTTP(t, n, http.MethodPost, open, ana.Token, body)
	assert.Equal(t, http.StatusOK, code, string(raw))

	code, raw = arbortest.HTTP(t, n, http.MethodPost, open, bo.Token, body)
	assert.Equal(t, http.StatusConflict, code, string(raw))
	assert.Contains(t, string(raw), "conflict.duplicate")
	for _, leak := range []string{first.SessionID, "roots", "instances", "participants", "token", "ana"} {
		assert.NotContains(t, string(raw), leak)
	}

	code, raw = arbortest.HTTP(t, n, http.MethodPost, open, op.Token, body)
	assert.Equal(t, http.StatusOK, code, string(raw))
	assert.NotContains(t, string(raw), `"token"`, "an operator is handed no token")
}

func TestOpenRouteRefusesTheReservedPrefixes(t *testing.T) {
	n, app := deskNode(t)
	ana := n.Identity("ana", "customer")
	open := "/v1/apps/" + app + "/ingress/latest/sessions"
	for _, prefix := range []string{"key:", "a2a:", "schedule:"} {
		code, raw := arbortest.HTTP(t, n, http.MethodPost, open, ana.Token, map[string]any{"external_id": prefix + "0123456789abcdef"})
		assert.Equal(t, http.StatusBadRequest, code, prefix+" "+string(raw))
		assert.Contains(t, string(raw), "reserved")
	}
}

func TestSessionReadServesTheExternalIDToItsOpenerAndOperatorsOnly(t *testing.T) {
	n, app := deskNode(t)
	ana := n.Identity("ana", "customer")
	op := n.Identity("op", "employee")
	code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/latest/sessions", ana.Token, map[string]any{"external_id": "ticket-77"})
	require.Equal(t, http.StatusCreated, code, string(raw))
	var first struct {
		SessionID string `json:"session_id"`
	}
	require.NoError(t, json.Unmarshal(raw, &first))
	read := "/v1/apps/" + app + "/sessions/" + first.SessionID

	for who, token := range map[string]string{"opener": ana.Token, "operator": op.Token} {
		code, raw = arbortest.HTTP(t, n, http.MethodGet, read, token, nil)
		require.Equal(t, http.StatusOK, code, who+" "+string(raw))
		assert.Contains(t, string(raw), `"external_id":"ticket-77"`, who)
		code, raw = arbortest.HTTP(t, n, http.MethodGet, read+"/view/overview", token, nil)
		require.Equal(t, http.StatusOK, code, who+" "+string(raw))
		assert.Contains(t, string(raw), `"external_id":"ticket-77"`, who)
	}

	// a later-joined participant reads the session without it
	bo := n.Identity("bo", "customer")
	code, raw = arbortest.HTTP(t, n, http.MethodPost, read+"/participants", bo.Token, map[string]any{"role": "customer"})
	require.Contains(t, []int{http.StatusOK, http.StatusCreated}, code, string(raw))
	for _, path := range []string{read, read + "/view/overview"} {
		code, raw = arbortest.HTTP(t, n, http.MethodGet, path, bo.Token, nil)
		require.Equal(t, http.StatusOK, code, string(raw))
		assert.NotContains(t, string(raw), "external_id", path)
		assert.NotContains(t, string(raw), "ticket-77", path)
	}
}

// a listing a participant reaches (the caller's own sessions) carries the
// external id for the opener and not for a participant who joined later.
func TestOwnSessionsListingServesTheExternalIDToItsOpenerOnly(t *testing.T) {
	n, app := deskNode(t)
	ana := n.Identity("ana", "customer")
	bo := n.Identity("bo", "customer")
	code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/latest/sessions", ana.Token, map[string]any{"external_id": "ticket-77"})
	require.Equal(t, http.StatusCreated, code, string(raw))
	var first struct {
		SessionID string `json:"session_id"`
	}
	require.NoError(t, json.Unmarshal(raw, &first))
	code, raw = arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/sessions/"+first.SessionID+"/participants", bo.Token, map[string]any{"role": "customer"})
	require.Contains(t, []int{http.StatusOK, http.StatusCreated}, code, string(raw))

	list := "/v1/sessions?mine=true&app=" + app
	code, raw = arbortest.HTTP(t, n, http.MethodGet, list, ana.Token, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	assert.Contains(t, string(raw), `"external_id":"ticket-77"`, "its opener")
	code, raw = arbortest.HTTP(t, n, http.MethodGet, list, bo.Token, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	assert.Contains(t, string(raw), first.SessionID, "the session is in the participant's listing")
	assert.NotContains(t, string(raw), "external_id", "a participant who joined later")
	assert.NotContains(t, string(raw), "ticket-77")
}

// A service that holds sessions:read_all reads every session and is told its
// external id as an operator is (the session read, and the operator's listing
// GET /v1/sessions); one without the scope is a participant like any other.
func openedByAna(t *testing.T, n *arbortest.Node, app string) string {
	t.Helper()
	ana := n.Identity("ana", "customer")
	code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/latest/sessions", ana.Token, map[string]any{"external_id": "ticket-77"})
	require.Equal(t, http.StatusCreated, code, string(raw))
	var first struct {
		SessionID string `json:"session_id"`
	}
	require.NoError(t, json.Unmarshal(raw, &first))
	return first.SessionID
}

// A service that holds sessions:read_all (the default scopes of the service
// audience) reads every session and is told its external id as an operator
// is: the session read, and the operator's listing GET /v1/sessions.
func TestAServiceWithReadAllReadsTheExternalID(t *testing.T) {
	n, app := deskNode(t)
	sid := openedByAna(t, n, app)
	svc := n.Identity("backend", "service")
	require.Contains(t, svc.Scopes, domain.ScopeSessionsReadAll)
	code, raw := arbortest.HTTP(t, n, http.MethodGet, "/v1/apps/"+app+"/sessions/"+sid, svc.Token, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	assert.Contains(t, string(raw), `"external_id":"ticket-77"`, "the session read")
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/sessions?app="+app, svc.Token, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	assert.Contains(t, string(raw), `"external_id":"ticket-77"`, "the operator's listing")
}

// A deployment whose service audience lacks sessions:read_all (its own
// --audience-scopes, and not an operator audience) has a service that is a
// participant like any other: it reads the session without the id.
func TestAServiceWithoutReadAllDoesNotReadTheExternalID(t *testing.T) {
	n, app := deskNode(t, arbortest.WithConfig(func(c *arbor.Config) {
		c.OperatorAudiences = []domain.Audience{domain.AudienceEmployee}
		c.AudienceScopes = map[domain.Audience][]string{domain.AudienceService: {domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}}
	}))
	sid := openedByAna(t, n, app)
	svc := n.Identity("backend", "service")
	require.NotContains(t, svc.Scopes, domain.ScopeSessionsReadAll)
	read := "/v1/apps/" + app + "/sessions/" + sid
	code, raw := arbortest.HTTP(t, n, http.MethodPost, read+"/participants", svc.Token, map[string]any{"role": "customer"})
	require.Contains(t, []int{http.StatusOK, http.StatusCreated}, code, string(raw))
	code, raw = arbortest.HTTP(t, n, http.MethodGet, read, svc.Token, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	assert.NotContains(t, string(raw), "external_id", "the session read")
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/sessions?mine=true&app="+app, svc.Token, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	assert.Contains(t, string(raw), sid)
	assert.NotContains(t, string(raw), "external_id", "the listing of its own sessions")
}
