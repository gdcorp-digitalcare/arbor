package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// sessionAppNode answers a session read under one app (care) and the
// operator's listing by id (when operator), and records each request.
type sessionAppNode struct {
	mu       sync.Mutex
	asked    []string
	operator bool
	known    map[string]string // session id → its app
}

func (n *sessionAppNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	n.asked = append(n.asked, r.Method+" "+r.URL.RequestURI())
	n.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/v1/sessions" {
		if !n.operator {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"auth.forbidden","reason":"scope \"admin:read\" required","details":[],"retryable":false,"trace_id":""}`))
			return
		}
		id := r.URL.Query().Get("id")
		rows := "[]"
		if app, ok := n.known[id]; ok {
			rows = `[{"id":"` + id + `","app":"` + app + `"}]`
		}
		_, _ = w.Write([]byte(`{"sessions":` + rows + `,"next":""}`))
		return
	}
	for id, app := range n.known {
		if r.URL.Path == "/v1/apps/"+app+"/sessions/"+id {
			_, _ = w.Write([]byte(`{"session":{"id":"` + id + `","app":"` + app + `","release":"1.0.0","revision":1,"status":"running"},"agents":[]}`))
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"code":"not_found.session","reason":"session not found","details":[],"retryable":false,"trace_id":""}`))
}

func (n *sessionAppNode) requests() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.asked...)
}

// A session command finds the session's app in one order: --app; else the
// project's; else, for an operator, the operator's listing by the id; else
// it is refused and told to pass --app (the catalog nouns' refusal).
func TestASessionCommandResolvesItsApp(t *testing.T) {
	t.Chdir(t.TempDir()) // no project above
	node := &sessionAppNode{known: map[string]string{"s1": "care"}}
	srv := httptest.NewServer(node)
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	// --app: no lookup
	out, _, err := runSession(t, cfg, "get", "--session", "s1", "--app", "care")
	require.NoError(t, err)
	assert.Contains(t, out, "session s1  care@1.0.0")
	assert.Equal(t, []string{"GET /v1/apps/care/sessions/s1"}, node.requests())

	// outside a project, not an operator: refused, told to pass --app, and
	// nothing more is asked than the listing that refused
	node.asked = nil
	_, _, err = runSession(t, cfg, "get", "--session", "s1")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	de := domain.As(err)
	require.NotNil(t, de)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "app", de.Details[0].Field)
	assert.Equal(t, errAppRequired().Error(), err.Error(), "the catalog nouns' wording")
	assert.Equal(t, []string{"GET /v1/sessions?id=s1&kind=any"}, node.requests())

	// an operator: the listing names the app
	node.operator, node.asked = true, nil
	out, _, err = runSession(t, cfg, "get", "--session", "s1")
	require.NoError(t, err)
	assert.Contains(t, out, "session s1  care@1.0.0")
	assert.Equal(t, []string{"GET /v1/sessions?id=s1&kind=any", "GET /v1/apps/care/sessions/s1"}, node.requests())

	// an operator, no such session anywhere: not found, nothing more asked
	node.asked = nil
	_, _, err = runSession(t, cfg, "get", "--session", "nope")
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	assert.Equal(t, []string{"GET /v1/sessions?id=nope&kind=any"}, node.requests())

	// inside a project: the project's app, no lookup
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "arbor.yaml"), []byte("name: care\n"), 0o644))
	t.Chdir(dir)
	node.asked = nil
	_, _, err = runSession(t, cfg, "get", "--session", "s1")
	require.NoError(t, err)
	assert.Equal(t, []string{"GET /v1/apps/care/sessions/s1"}, node.requests())
}

// A session of another app, its app taken from the project: the node answers
// not_found.session (never a hint it exists elsewhere), one request, and the
// command says what it can truthfully say: no such session in the project's
// app, and another app's session needs --app. With --app the node's answer
// is told as it is. A participant and an operator read the same.
func TestAnotherAppsSessionFromAProjectSaysToPassApp(t *testing.T) {
	node := &sessionAppNode{known: map[string]string{"s9": "desk"}}
	srv := httptest.NewServer(node)
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "arbor.yaml"), []byte("name: care\n"), 0o644))
	t.Chdir(dir)

	for _, operator := range []bool{false, true} {
		node.operator, node.asked = operator, nil
		_, _, err := runSession(t, cfg, "get", "--session", "s9")
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
		assert.Contains(t, err.Error(), `no session "s9" in app "care"`)
		de := domain.As(err)
		require.NotNil(t, de)
		require.Len(t, de.Details, 1)
		assert.Equal(t, "app", de.Details[0].Field)
		assert.Contains(t, de.Details[0].Message, "--app")
		assert.Equal(t, []string{"GET /v1/apps/care/sessions/s9"}, node.requests(), "one request, no lookup")
	}

	node.asked = nil
	_, _, err := runSession(t, cfg, "get", "--session", "s9", "--app", "shop")
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	assert.NotContains(t, err.Error(), "in app", "--app named it: the node's answer as it is")
	assert.Empty(t, domain.As(err).Details)

	node.asked = nil
	out, _, err := runSession(t, cfg, "get", "--session", "s9", "--app", "desk")
	require.NoError(t, err)
	assert.Contains(t, out, "session s9  desk@1.0.0")
}
