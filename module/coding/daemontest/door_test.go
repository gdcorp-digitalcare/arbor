package daemontest_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/daemontest"
)

// The shapes below are recorded from the Workspace daemon's own source at
// the tag v0.12.0 (the version this module pins), because the daemon itself
// is not run here: its door and its control routes are modelled. Each names
// the file it was copied from; a daemon that changes them changes these with
// it.
//
//	daemon/setup.go     notReady, notReadyRefusal: the 503 of the MCP route, its
//	                    headers, its words by state
//	daemon/setup_test.go TestAnUnplacedDaemonAnswersTheMCPRouteWith503AndNoList:
//	                    status 503, Retry-After 2, application/json, "state",
//	                    retry yes, no list of tools; the token is asked first
//	daemon/daemon.go    Handler: the 401, its WWW-Authenticate, the text that
//	                    says how a token is presented
//	daemon/token_header_test.go TestTheTokenIsTakenFromTheConfiguredHeader
//	tool/tool.go        Registry.call: a credential on a tool that takes none
//	conformance/credential.go checkCallerOtherTools: req.invalid.params, the
//	                    key named, the token not repeated
const (
	recordedNext    = "wait: GET /control/status?wait=25s answers when the state changes, and the workspace is ready when it says ready"
	recordedUnplace = "send the spec: PUT /control/setup, then wait for GET /control/status to say ready"
	recordedFailed  = "read why in GET /control/status, and send the same spec again to try again"
)

func notReadyBody(t *testing.T, d *daemontest.Daemon) (*http.Response, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, d.MCPURL(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body), string(raw))
	assert.NotContains(t, string(raw), `"tools"`, "no list of tools")
	return res, body
}

func TestTheNotReadyAnswerIsTheDaemonsByState(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token})
	c, err := control.New(control.Config{Endpoint: d.URL(), Token: token})
	require.NoError(t, err)

	want := func(state, next, retry string) {
		t.Helper()
		res, body := notReadyBody(t, d)
		assert.Equal(t, http.StatusServiceUnavailable, res.StatusCode, state)
		assert.Equal(t, "2", res.Header.Get("Retry-After"), state)
		assert.Equal(t, "no-store", res.Header.Get("Cache-Control"), state)
		assert.Contains(t, res.Header.Get("Content-Type"), "application/json", state)
		assert.Equal(t, map[string]any{
			"code":   "unavailable.workspace_not_ready",
			"reason": "this workspace is not ready: it is " + state,
			"now":    "the workspace is " + state + ", and lists no tools",
			"next":   next,
			"retry":  retry,
			"state":  state,
		}, body, state)
	}
	want("unplaced", recordedUnplace, "yes")
	_, err = c.Setup(context.Background(), control.SetupSpec{Remote: "https://example.test/r.git", Branch: "b", Author: control.Author{Name: "A", Email: "a@example.test"}})
	require.NoError(t, err)
	want("placing", recordedNext, "yes")
	d.Control().Advance()
	want("proving", recordedNext, "yes")
	d.Control().Fail("needs.credential", "the remote asked for a credential and none was given")
	want("failed", recordedFailed, "no")
}

func TestTheSaveRouteSaysNotReadyAsTheMCPRouteDoes(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token})
	req, err := http.NewRequest(http.MethodPost, d.URL()+"/control/save", strings.NewReader(`{"reason":"x"}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	assert.Equal(t, http.StatusServiceUnavailable, res.StatusCode)
	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	assert.Equal(t, "unavailable.workspace_not_ready", body["code"])
	assert.Equal(t, "this workspace is not ready: it is unplaced", body["reason"])
	assert.Equal(t, recordedUnplace, body["next"])
}

func TestTheUnauthorizedAnswerIsTheDaemons(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token})
	res, err := http.Post(d.MCPURL(), "application/json", strings.NewReader(`{}`))
	require.NoError(t, err)
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	assert.Equal(t, http.StatusUnauthorized, res.StatusCode)
	assert.Equal(t, `Bearer realm="workspace"`, res.Header.Get("WWW-Authenticate"))
	assert.Equal(t, "unauthorized: this workspace takes calls that carry its token (Authorization: Bearer <token>)\n", string(raw))
}

// A credential on a tool that takes none, well formed, is refused with the
// registry's words (tool/tool.go, Registry.call, v0.12.0), before the call's
// arguments are read; one that is not well formed is refused by its part
// (tool/credential.go, credentialRefusal and parseCredential). Neither says
// what the credential held.
func TestTheCredentialRefusalsAreTheRegistrysWords(t *testing.T) {
	_, r := ready(t, daemontest.Config{})
	field := "_meta.run.loa.workspace/credential"
	well := map[string]any{"remote": "https://example.test/r.git", "token": gitToken, "operations": []any{"git_push"}, "expires_at": "2026-12-16T10:00:00Z"}

	for name, args := range map[string]map[string]any{"right arguments": {}, "wrong arguments": {"repo": 5}} {
		res := call(t, r, "git_status", args, map[string]any{daemontest.CredentialKey: well})
		ref, isRefusal := res.Refusal()
		require.True(t, isRefusal, "%s: %s", name, res.Text)
		assert.Equal(t, "req.invalid.params", ref.Code, name)
		assert.Equal(t, "git_status takes no credential with its call: `run.loa.workspace/credential` in `_meta` is read by git_fetch, git_push, git_push_plan alone", ref.Reason, name)
		assert.Equal(t, "nothing was done", ref.Now, name)
		assert.Equal(t, "call git_status again without `run.loa.workspace/credential` in its `_meta`", ref.Next, name)
		assert.Equal(t, "no", ref.Retry, name)
		assert.JSONEq(t, `{"field":"`+field+`"}`, string(ref.Details), name)
		assert.NotContains(t, res.Text, gitToken, name)
	}

	res := call(t, r, "git_status", map[string]any{}, map[string]any{daemontest.CredentialKey: map[string]any{"token": gitToken}})
	ref, isRefusal := res.Refusal()
	require.True(t, isRefusal, res.Text)
	assert.Equal(t, "req.invalid.params", ref.Code)
	assert.Equal(t, "the call's credential has no `remote`", ref.Reason)
	assert.Equal(t, "call git_status again with `run.loa.workspace/credential` in `_meta` as an object {remote, token, operations, expires_at} that fits, or without it", ref.Next)
	assert.JSONEq(t, `{"field":"`+field+`.remote"}`, string(ref.Details))
	assert.NotContains(t, res.Text, gitToken)
}
