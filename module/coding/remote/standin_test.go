package remote_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools/mcp"
	"github.com/loaapp/workspace/engine"
)

// A push end to end: the translation over tools/mcp's real caller, against a
// host stood in here, in process, over streamable HTTP as the daemon speaks
// it. The module's own stand-in (module/coding/daemontest, the Workspace
// module's tool set over a real engine) does not serve git_push, which is
// the one tool of the translation it cannot answer; this host answers that
// one alone and is no claim of conformance. Everything else is checked
// against the stand-in (daemontest_test.go).

const hostToken = "wst_E2E-TOKEN-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type host struct {
	mu     sync.Mutex
	metas  []map[string]any
	pushes int
}

func refusalResult(code, reason, now, next string) *sdk.CallToolResult {
	body := map[string]any{"code": code, "reason": reason, "now": now, "next": next, "retry": "no"}
	text := "refused: " + code + "\nreason: " + reason + "\nnow: " + now + "\nnext: " + next + "\nretry: no"
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: text}}, StructuredContent: body}
}

func structured(v map[string]any) *sdk.CallToolResult {
	raw, _ := json.Marshal(v)
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(raw)}}, StructuredContent: json.RawMessage(raw)}
}

func text(s string) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: s}}}
}

func args(req *sdk.CallToolRequest) map[string]any {
	var a map[string]any
	dec := json.NewDecoder(bytes.NewReader(req.Params.Arguments))
	dec.UseNumber()
	_ = dec.Decode(&a)
	return a
}

func newHost(t *testing.T) (*host, remote.Daemon) {
	h := &host{}
	srv := sdk.NewServer(&sdk.Implementation{Name: "workspace", Version: "test"}, nil)
	schema := map[string]any{"type": "object"}
	add := func(name string, fn func(a map[string]any) *sdk.CallToolResult) {
		srv.AddTool(&sdk.Tool{Name: name, InputSchema: schema}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			meta := map[string]any{}
			for k, v := range req.Params.GetMeta() {
				meta[k] = v
			}
			h.metas = append(h.metas, meta)
			return fn(args(req)), nil
		})
	}
	add("git_push", func(map[string]any) *sdk.CallToolResult {
		last := h.metas[len(h.metas)-1]
		if _, ok := last[remote.MetaCredential]; !ok {
			return refusalResult("needs.credential", "the remote asked for a credential and the call carried none", "nothing was pushed", "tell your user that a credential is needed")
		}
		h.pushes++
		return structured(map[string]any{"remote": "origin", "branch": "arbor/s/work", "head": "abcdef0123456789abcdef0123456789abcdef01", "pushed": true})
	})
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, &sdk.StreamableHTTPOptions{Stateless: true})
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	r, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: ts.URL, Token: hostToken, Clock: memory.NewClock(time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	return h, viaMCP{r}
}

// viaMCP is the module's caller of a daemon (tools/mcp's Remote) as the
// translation takes it: the same call, _meta as raw JSON.
type viaMCP struct{ r *mcp.Remote }

func (v viaMCP) Call(ctx context.Context, tool string, a json.RawMessage, meta map[string]json.RawMessage) (remote.Result, error) {
	m := map[string]any{}
	for k, raw := range meta {
		var x any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&x); err != nil {
			return remote.Result{}, err
		}
		m[k] = x
	}
	res, err := v.r.Call(ctx, tool, a, m)
	if err != nil {
		return remote.Result{}, err
	}
	out := remote.Result{Structured: res.Structured, Text: res.Text, IsError: res.IsError}
	if len(res.Meta) > 0 {
		out.Meta = map[string]json.RawMessage{}
		for k, x := range res.Meta {
			raw, _ := json.Marshal(x)
			out.Meta[k] = raw
		}
	}
	return out, nil
}

// A push over the real caller carries the credential in _meta only, and the
// host's refusal without one reaches the actor as the engine's own refusal
// shape.
func TestAPushEndToEndOverMCP(t *testing.T) {
	h, d := newHost(t)
	_, err := doWith(t, d, remote.Request{Call: engine.Call{ID: "p1"}, Op: "push"})
	requireCode(t, err, "needs.credential", false)

	r, err := doWith(t, d, remote.Request{Call: engine.Call{ID: "p2"}, Op: "push", Credential: credential()})
	require.NoError(t, err)
	assert.Equal(t, "pushed arbor/s/work at abcdef012345", result(t, r)["text"])
	assert.Equal(t, 1, h.pushes)
	cred, _ := h.metas[1][remote.MetaCredential].(map[string]any)
	assert.Equal(t, token, cred["token"])
	assert.NotContains(t, h.metas[0], remote.MetaCredential)
}
