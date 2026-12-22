package arbor_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// appRoutesNamingASession are the routes whose path names an app and whose
// body or query names one of that app's sessions (or an actor of one, as an
// A2A task id is): each resolves it through usecase.Callers.SessionIn with
// the path's app. appRoutesNamingNoSession are the rest of the routes
// under an app outside httpapi.SessionRoutes. Every such route is in one
// list or the other, so a route added later is classified before it lands.
var appRoutesNamingASession = map[string]string{
	"roots.instances.open":  "body session",
	"a2a.rpc":               "a message's contextId, a task's id (an actor of a session), a listing's contextId",
	"connections.authorize": "body session",
	"connections.list":      "?session=",
	"connections.revoke":    "?session=",
	"module.get":            "?session= (usecase.Callers.Resolve)",
	"module.post":           "?session=",
	"module.put":            "?session=",
	"module.patch":          "?session=",
	"module.delete":         "?session=",
	"view.module.hub":       "?session= (the module's route, Resolve)",
	"view.module":           "?session= (the module's route, Resolve)",
}

var appRoutesNamingNoSession = map[string]bool{
	"sessions.open": true, "a2a.card": true, "sessions.create": true, "sessions.import": true,
	"connections.declared": true, "partitions.post": true, "partitions.get": true,
	"labels.list": true, "labels.put": true, "labels.delete": true, "ingress.list": true, "ingress.get": true, "ingress.log": true,
	"builds.list": true, "releases.list": true, "releases.get": true, "releases.source": true, "releases.diff": true, "releases.manifest": true,
	"revisions.publish": true, "revisions.list": true, "revisions.get": true,
	"settings.put_environment": true, "settings.put_overrides": true, "settings.get": true, "settings.get_doc": true, "settings.json_schema": true,
	"partitions.list": true, "partitions.erase": true, "participants.erase": true,
	"schedules.list": true, "schedules.pause": true, "schedules.resume": true,
	"prompts.list": true, "prompts.get": true, "prompts.put": true, "prompts.tag": true, "prompts.untag": true, "prompts.usage": true,
	"draft.get": true, "draft.stage": true, "draft.patch": true, "draft.discard": true, "draft.review": true, "draft.publish": true,
	"view.configuration": true, "view.drift": true, "view.capabilities": true, "view.releases": true, "view.release_tree": true, "view.release_diff": true,
	"view.app.overview": true, "view.app.sessions": true, "view.app.deployments": true, "view.app.spend": true, "view.revisions": true,
	"view.compare": true, "view.settings": true, "stats.app": true, "sheet.get": true, "sheet.markdown": true,
}

func TestEveryAppRouteIsClassifiedByWhetherItNamesASession(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range httpapi.Routes() {
		if !strings.Contains(r.Pattern, "{app}") || strings.HasPrefix(r.Pattern, httpapi.SessionRoutes) {
			continue
		}
		seen[r.Name] = true
		_, names := appRoutesNamingASession[r.Name]
		assert.True(t, names != appRoutesNamingNoSession[r.Name],
			"route %s (%s %s): add it to appRoutesNamingASession, with a case in TestAnAppRouteNamingAnotherAppsSessionFindsNone, or to appRoutesNamingNoSession", r.Name, r.Method, r.Pattern)
	}
	for name := range appRoutesNamingASession {
		assert.True(t, seen[name], "%s is no route under an app any more", name)
	}
	for name := range appRoutesNamingNoSession {
		assert.True(t, seen[name], "%s is no route under an app any more", name)
	}
}

// A route under an app that names a session in its body or query (or an
// actor of one) finds no session of another app there: not_found.session,
// as for a session that does not exist (an A2A call: TaskNotFound), to an
// operator and to a token bound to another partition alike, never a
// refusal that says the session exists.
func TestAnAppRouteNamingAnotherAppsSessionFindsNone(t *testing.T) {
	n, shop := a2aNode(t, nil)
	tix := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(ticketsAppTS)}})
	n.PutSettings(domain.AppSettings{App: tix, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer")}}})
	ofShop := n.OpenAs(n.Identity("cus-1", "customer"), shop, nil).Session
	ofTix := n.OpenAs(n.Identity("cus-2", "customer"), tix, nil).Session
	tixFront := ofTix.EntryAgent
	require.NotEmpty(t, tixFront)

	tested := map[string]bool{}
	for _, who := range []struct {
		name string
		as   arbortest.Caller
	}{
		{"an operator", n.Identity("ops", domain.AudienceEmployee)},
		{"a token bound to another partition", n.IdentityIn("globex", "ops-g", domain.AudienceEmployee)},
	} {
		notFound := func(route, method, path string, body any) {
			t.Helper()
			tested[route] = true
			code, raw := arbortest.HTTP(t, n, method, path, who.as.Token, body)
			assert.Equal(t, http.StatusNotFound, code, "%s %s as %s: %s", method, path, who.name, raw)
			var env struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(raw, &env)
			assert.Equal(t, "not_found.session", env.Code, "%s %s as %s: %s", method, path, who.name, raw)
		}
		notFound("roots.instances.open", http.MethodPost, "/v1/apps/"+tix+"/ingress/latest/roots/ticket/instances", map[string]any{"session": ofShop.ID, "key": "k"})
		q := "?session=" + url.QueryEscape(ofTix.ID)
		notFound("module.get", http.MethodGet, "/v1/apps/"+shop+"/m/artifacts/items"+q, nil)
		notFound("connections.authorize", http.MethodPost, "/v1/apps/"+shop+"/connections/jira/authorize", map[string]any{"session": ofTix.ID, "return_to": "https://app.example/back"})
		notFound("connections.list", http.MethodGet, "/v1/apps/"+shop+"/connections"+q, nil)
		notFound("connections.revoke", http.MethodDelete, "/v1/apps/"+shop+"/connections/jira"+q, nil)

		cl := newA2AClient(t, n, shop, "agents", "front", who.as.Token)
		for method, params := range map[string]any{
			"SendMessage": map[string]any{"message": map[string]any{"messageId": "m-" + who.as.Subject, "role": "ROLE_USER", "contextId": ofTix.ID, "parts": []any{map[string]any{"text": "hi"}}}},
			"GetTask":     map[string]any{"id": tixFront},
			"ListTasks":   map[string]any{"contextId": ofTix.ID},
		} {
			_, e := cl.call(method, params)
			if assert.NotNil(t, e, "%s naming another app's session as %s", method, who.name) {
				assert.Equal(t, -32001, e.Code, "%s as %s: TaskNotFound, as for a context that is not there: %+v", method, who.name, e)
			}
		}
		tested["a2a.rpc"] = true
	}
	// the module routes and views share one resolution (Callers.Resolve);
	// one read of each kind stands for the verbs
	for _, r := range []string{"module.post", "module.put", "module.patch", "module.delete", "view.module.hub", "view.module"} {
		tested[r] = true
	}
	for name := range appRoutesNamingASession {
		assert.True(t, tested[name], "%s has no case here", name)
	}
}
