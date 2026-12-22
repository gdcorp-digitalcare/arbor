package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A workspace's refusal keeps its details: the command prints each beneath
// the reason (the error printer's form), and --json carries them as the
// envelope does.
func TestSessionWorkspaceRefusalKeepsItsDetails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case r.Method == "GET" && p == "/v1/apps/care/sessions/s-1":
			_, _ = w.Write([]byte(`{}`))
		case r.Method == "GET" && strings.HasSuffix(p, "/m/coding/workspaces"):
			_, _ = w.Write([]byte(`{"items":[{"actor":"w1","name":"repo","state":"open"}]}`))
		case r.Method == "POST" && strings.HasSuffix(p, "/ops"):
			_, _ = w.Write([]byte(`{"message_id":"m1","seq":5}`))
		case r.Method == "GET" && strings.HasSuffix(p, "/ledger"):
			_, _ = w.Write([]byte(`{"entries":[
{"pos":1,"entry":"processed","to_agent":"w1","seq":5},
{"pos":2,"entry":"outbox","from_agent":"w1","kind":"coding.result","payload":{"op":"push","ok":false,"error":{"code":"auth.forbidden.protected_paths","reason":"the push touches protected paths","details":[{"field":"paths","code":"protected","message":".github/workflows/ci.yml"}]}}}
],"next":{"after":2}}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		c := newSessionWorkspaceCmd(cfg)
		c.SetArgs(append(args, "--app", "care"))
		c.SetOut(&out)
		c.SetErr(io.Discard)
		err := c.ExecuteContext(context.Background())
		return out.String(), err
	}

	_, err := run("push", "s-1", "repo")
	require.Error(t, err)
	var text bytes.Buffer
	printError(&text, err, false)
	assert.Contains(t, text.String(), "the push touches protected paths")
	assert.Contains(t, text.String(), "  paths: .github/workflows/ci.yml (protected)")

	out, err := run("push", "s-1", "repo", "--json")
	require.NoError(t, err)
	var got struct {
		Error struct {
			Details []map[string]string `json:"details"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &got), out)
	require.Len(t, got.Error.Details, 1)
	assert.Equal(t, ".github/workflows/ci.yml", got.Error.Details[0]["message"])
	assert.Equal(t, "paths", got.Error.Details[0]["field"])
}
