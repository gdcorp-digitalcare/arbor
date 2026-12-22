package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `arbor admin session outbound` prints where the session's outbound targets
// stand (an operator's read): one line per ingress, then its failures;
// --json the read itself.
func TestSessionOutbound(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"session":"s1","ingresses":[{"ingress":"sms","agent":"front","actor":"a1","kind":"webhook","url":"https://hooks.example/x",
			"position":9,"delivered":3,"dead_letters":1,"attempts":2,"last_error":"outbound: the receiver answered 503","next_at":"2026-10-11T09:00:02Z",
			"closing":false,"done":false,"failures":[{"pos":5,"at":"2026-10-11T09:00:00Z","status":400,"error":"refused","dead":true}]}]}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	out, _, err := runOperator(t, cfg, "session", "outbound", "--session", "s1")
	require.NoError(t, err)
	assert.Equal(t, []string{"GET /v1/admin/sessions/s1/outbound"}, paths)
	assert.Equal(t, `sms  webhook https://hooks.example/x  through 9  delivered 3  dead 1  attempts 2  next 2026-10-11T09:00:02Z
  last error: outbound: the receiver answered 503
  5  2026-10-11T09:00:00Z  400  dead  refused
`, out)

	out, _, err = runOperator(t, cfg, "session", "outbound", "--session", "s1", "--json")
	require.NoError(t, err)
	assert.Contains(t, out, `"dead_letters": 1`)

	_, _, err = runOperator(t, cfg, "session", "outbound")
	assert.Error(t, err, "--session is required")
}

// A session with no target says so.
func TestSessionOutboundNone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"session":"s1","ingresses":[]}`))
	}))
	defer srv.Close()
	out, _, err := runOperator(t, &cliConfig{Server: srv.URL}, "session", "outbound", "--session", "s1")
	require.NoError(t, err)
	assert.Equal(t, "the ingress this session came through pushes nothing outside\n", out)
}
