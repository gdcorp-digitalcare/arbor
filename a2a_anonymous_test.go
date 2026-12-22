package arbor_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

// An a2a ingress refuses an anonymous caller at the door (K-66): every
// operation but the card is auth.unauthenticated (401), before any session
// is made. Two anonymous callers sharing a messageId therefore get the same
// refusal and nothing of each other's, and no session is left behind.
func TestA2AAnAnonymousCallerIsRefusedAtTheDoor(t *testing.T) {
	n, app := a2aNode(t, nil)
	// the app admits anonymous callers to the customer role, on the public ingress
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer"), domain.AdmitAudience(domain.AudienceAnonymous)}}})
	count := func() int {
		found, err := n.App.FindSessions.Do(domain.WithIdentity(n.Ctx, arbortest.Service), domain.SessionFilter{App: app})
		require.NoError(t, err)
		return len(found)
	}
	hdr := map[string]string{"A2A-Version": "1.0"}
	first := newA2AClient(t, n, app, "agents", "front", "")
	second := newA2AClient(t, n, app, "agents", "front", "")
	for name, call := range map[string]func() (int, string){
		"first send":  func() (int, string) { return first.post("SendMessage", a2aText("same-id", "a lamp"), hdr) },
		"second send": func() (int, string) { return second.post("SendMessage", a2aText("same-id", "a lamp"), hdr) },
		"stream":      func() (int, string) { return first.post("SendStreamingMessage", a2aText("m2", "a lamp"), hdr) },
		"get task":    func() (int, string) { return first.post("GetTask", map[string]any{"id": "t1"}, hdr) },
		"list tasks":  func() (int, string) { return first.post("ListTasks", map[string]any{}, hdr) },
	} {
		code, body := call()
		assert.Equal(t, http.StatusUnauthorized, code, "%s: %s", name, body)
		assert.Contains(t, body, domain.CodeUnauthenticated, name)
		assert.Contains(t, body, "a2a ingress requires an identified caller", name)
		for _, word := range []string{"contextId", "history", "artifacts", "token", "result"} {
			assert.NotContains(t, body, word, "%s: nothing of anyone's", name)
		}
	}
	assert.Zero(t, count(), "refused at the door: no session was made")

	// an identified caller is untouched: the same request opens its context and task
	ana := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
	task := ana.send(a2aText("same-id", "a lamp"))
	assert.NotEmpty(t, task.ContextID)
	assert.NotEmpty(t, task.ID)
	assert.Equal(t, 1, count())

	// the card stays public
	code, body := a2aRequest(t, n, http.MethodGet, "/v1/apps/"+app+"/ingress/agents/roots/front/agent-card.json", "", "", nil)
	assert.Equal(t, http.StatusOK, code, body)
}

// The A2A open's external id carries the caller's subject: another subject
// sending the same messageId opens its own context and is never answered
// with the first's, and the first repeats its own.
func TestA2ASameMessageIDFromAnotherSubjectIsAnotherContext(t *testing.T) {
	n, app := a2aNode(t, nil)
	ana := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
	bo := newA2AClient(t, n, app, "agents", "front", n.Identity("bo", "customer").Token)
	a := ana.send(a2aText("same-id", "a lamp"))
	b := bo.send(a2aText("same-id", "a lamp"))
	assert.NotEqual(t, a.ContextID, b.ContextID)
	assert.NotEqual(t, a.ID, b.ID)
	again := ana.send(a2aText("same-id", "a lamp"))
	assert.Equal(t, a.ID, again.ID, "its opener repeats it")
}
