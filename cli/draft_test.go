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

	"github.com/loaapp/arbor/domain"
)

// `arbor draft get|review|publish|discard --app <app>` call the draft's
// routes, and --json prints each route's body as it answers.
func TestDraftRequests(t *testing.T) {
	type req struct {
		method, path string
		body         map[string]any
	}
	var reqs []req
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		reqs = append(reqs, req{r.Method, r.URL.Path, body})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"app":"care","answered":"` + r.Method + `"}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL, Token: "tok"}
	t.Chdir(t.TempDir())

	for _, args := range [][]string{
		{"get", "--app", "care", "--json"},
		{"review", "--app", "care", "--json"},
		{"publish", "--app", "care", "--note", "ship it", "--json"},
		{"discard", "--app", "care", "--yes", "--json"},
	} {
		draft := newDraftCmd(cfg)
		var out bytes.Buffer
		draft.SetOut(&out)
		draft.SetArgs(args)
		require.NoError(t, draft.ExecuteContext(context.Background()), "%v", args)
		assert.JSONEq(t, `{"app":"care","answered":"`+reqs[len(reqs)-1].method+`"}`, out.String(), "%v: the route's body", args)
	}
	require.Len(t, reqs, 4)
	assert.Equal(t, req{"GET", "/v1/admin/apps/care/draft", nil}, reqs[0])
	assert.Equal(t, req{"GET", "/v1/admin/apps/care/draft/review", nil}, reqs[1])
	assert.Equal(t, req{"POST", "/v1/admin/apps/care/draft/publish", map[string]any{"note": "ship it"}}, reqs[2])
	assert.Equal(t, req{"DELETE", "/v1/admin/apps/care/draft", nil}, reqs[3])

	// outside a project the app is --app's
	draft := newDraftCmd(cfg)
	draft.SetArgs([]string{"review"})
	err := draft.ExecuteContext(context.Background())
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Len(t, reqs, 4, "nothing asked")
}

// The rule the split follows is said where a person writing permission
// rules reads it: settings's and draft's help, each with the allow and ask
// pair, and each write's help ends with an example.
func TestTheCommandShapeRuleIsInTheHelp(t *testing.T) {
	const rule = "A write with a different blast radius is a different command"
	for _, args := range [][]string{{"settings", "--help"}, {"draft", "--help"}} {
		out := mustArbor(t, args...)
		assert.Contains(t, out, rule, "%v", args)
		assert.Contains(t, out, "allow Bash(arbor settings set:*)", "%v", args)
		assert.Contains(t, out, "ask   Bash(arbor draft publish:*)", "%v", args)
	}
	for _, args := range [][]string{
		{"settings", "set", "--help"}, {"settings", "override", "--help"}, {"draft", "publish", "--help"},
		{"label", "set", "--help"}, {"ingress", "set", "--help"}, {"settings", "replace", "--help"},
	} {
		out := mustArbor(t, args...)
		long := out[:strings.Index(out, "\nUsage:")]
		lines := strings.Split(strings.TrimRight(long, "\n"), "\n")
		assert.Contains(t, lines[len(lines)-1], "Example: arbor "+args[0], "%v: the long help ends with one example", args)
	}
	out := mustArbor(t, "settings", "override", "--help")
	assert.Contains(t, out, "arbor pull", "an override is pull's business")
	assert.Contains(t, out, "outside the draft")
	assert.Contains(t, out, "conflict.stale_version")
}

// `arbor draft publish` goes under an Idempotency-Key, one per run unless
// --key names it, and prints it on stderr (the route's body stays the body):
// a repeat of a run whose answer was lost, under the same --key, answers the
// first attempt's revision. A failure that leaves it unknown whether the
// publish applied says how to repeat it.
func TestDraftPublishSendsAnIdempotencyKey(t *testing.T) {
	var keys []string
	status := http.StatusCreated
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			w.WriteHeader(status)
			if status != http.StatusCreated {
				_, _ = w.Write([]byte(`{"code":"unavailable.store","reason":"no","retryable":true}`))
				return
			}
		}
		_, _ = w.Write([]byte(`{"revision":{"number":2,"release":"1.0.0"},"labels":[]}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL, Token: "tok"}
	t.Chdir(t.TempDir())
	run := func(args ...string) (string, string, error) {
		draft := newDraftCmd(cfg)
		var out, errOut bytes.Buffer
		draft.SetOut(&out)
		draft.SetErr(&errOut)
		draft.SetArgs(append([]string{"publish", "--app", "care"}, args...))
		draft.SilenceUsage, draft.SilenceErrors = true, true
		err := draft.ExecuteContext(context.Background())
		return out.String(), errOut.String(), err
	}

	_, errOut, err := run()
	require.NoError(t, err)
	_, _, err = run()
	require.NoError(t, err)
	require.Len(t, keys, 2)
	assert.NotEmpty(t, keys[0])
	assert.NotEqual(t, keys[0], keys[1], "one key per invocation")
	assert.Contains(t, errOut, "key: "+keys[0], "the key is printed, to repeat the run under")

	out, errOut, err := run("--key", "k-lost", "--json")
	require.NoError(t, err)
	assert.Equal(t, "k-lost", keys[2])
	assert.Contains(t, errOut, "key: k-lost")
	assert.JSONEq(t, `{"revision":{"number":2,"release":"1.0.0"},"labels":[]}`, out, "--json: the route's body")

	status = http.StatusServiceUnavailable
	_, errOut, err = run("--key", "k-9")
	require.Error(t, err)
	assert.Contains(t, errOut, "--key k-9", "repeat it under the same key")
}
