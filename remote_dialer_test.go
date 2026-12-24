package arbor

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/store/memory"
)

// bodyLog is the request bodies the stand-in saw.
type bodyLog struct {
	mu sync.Mutex
	b  []string
}

func (l *bodyLog) add(s string) { l.mu.Lock(); l.b = append(l.b, s); l.mu.Unlock() }
func (l *bodyLog) has(sub string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.b {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

const dialerToken = "wst_DIALERTOKEN-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// daemonStandin is a daemon endpoint on loopback: the token checked, one
// tool that answers the arguments and the _meta it was sent.
func daemonStandin(t *testing.T) (url string, requests *atomic.Int32, bodies *bodyLog) {
	t.Helper()
	srv := sdk.NewServer(&sdk.Implementation{Name: "workspace", Version: "test"}, nil)
	srv.AddTool(&sdk.Tool{Name: "echo", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var args any
		_ = json.Unmarshal(req.Params.Arguments, &args)
		out := map[string]any{"args": args, "call": req.Params.GetMeta()["run.loa.workspace/call"]}
		raw, _ := json.Marshal(out)
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(raw)}}, StructuredContent: out,
			Meta: sdk.Meta{"run.loa.workspace/repeated": true}}, nil
	})
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, &sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	requests = &atomic.Int32{}
	bodies = &bodyLog{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		b, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(b))
		bodies.add(string(b))
		if r.Header.Get("Authorization") != "Bearer "+dialerToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts.URL, requests, bodies
}

func dialerFor(t *testing.T, allow ...string) func(context.Context, codingmod.DaemonAddress) (codingmod.Daemon, error) {
	t.Helper()
	dial, err := newRemoteDialer(Config{HTTPAllow: allow}, Deps{}, memory.NewClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)))
	require.NoError(t, err)
	return dial
}

// A host a provisioner of this node published on loopback is reached over
// http; the call's _meta goes with it and the result's comes back.
func TestTheDialerReachesTheLoopbackAProvisionerPublished(t *testing.T) {
	url, _, _ := daemonStandin(t)
	d, err := dialerFor(t)(context.Background(), codingmod.DaemonAddress{Endpoint: url, Token: dialerToken, Provisioned: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })

	res, err := d.Call(context.Background(), "echo", json.RawMessage(`{"path":"a"}`),
		map[string]json.RawMessage{"run.loa.workspace/call": json.RawMessage(`"c-1"`)})
	require.NoError(t, err)
	assert.False(t, res.IsError)
	assert.JSONEq(t, `{"args":{"path":"a"},"call":"c-1"}`, string(res.Structured))
	assert.JSONEq(t, string(res.Structured), res.Text)
	assert.JSONEq(t, `true`, string(res.Meta["run.loa.workspace/repeated"]))
}

// The same address, said by nobody to be a provisioner's, is the guard's:
// loopback is refused, over http or not, and nothing is sent.
func TestTheDialerRefusesLoopbackThatNoProvisionerPublished(t *testing.T) {
	url, requests, _ := daemonStandin(t)
	_, err := dialerFor(t)(context.Background(), codingmod.DaemonAddress{Endpoint: url, Token: dialerToken})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeHTTPHost), domain.CodeOf(err), "the address guard's own code")
	assert.False(t, domain.IsRetryable(err))
	assert.NotContains(t, err.Error(), dialerToken)
	assert.Zero(t, requests.Load(), "nothing reached the address")
}

// "Provisioned" opens loopback and nothing more: a private address is
// still the guard's, whatever the module says.
func TestProvisionedDoesNotWidenPastLoopback(t *testing.T) {
	for _, endpoint := range []string{"http://10.1.2.3:7443/mcp", "https://192.168.1.5/mcp", "http://169.254.169.254/mcp", "http://localhost:7443/mcp"} {
		_, err := dialerFor(t)(context.Background(), codingmod.DaemonAddress{Endpoint: endpoint, Token: dialerToken, Provisioned: true})
		require.Error(t, err, endpoint)
		assert.True(t, domain.HasCode(err, domain.CodeHTTPHost), "%s: %s", endpoint, domain.CodeOf(err))
		assert.False(t, domain.IsRetryable(err), endpoint)
	}
}

// What the operator allowed with --http-allow is reachable, as it is for
// arbor:http.
func TestTheDialerHonoursTheOperatorsAllowList(t *testing.T) {
	url, _, _ := daemonStandin(t)
	d, err := dialerFor(t, "127.0.0.1/32")(context.Background(), codingmod.DaemonAddress{Endpoint: url, Token: dialerToken})
	require.NoError(t, err)
	_ = d.Close()
}

// A refusal of the token is the host's, not retryable, and holds no token.
func TestTheDialersErrorsCarryTheCallersCodesAndNoToken(t *testing.T) {
	url, _, _ := daemonStandin(t)
	_, err := dialerFor(t)(context.Background(), codingmod.DaemonAddress{Endpoint: url, Token: "wst_WRONG-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Provisioned: true})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "auth.forbidden.workspace_host"))
	assert.NotContains(t, err.Error(), "wst_WRONG")
	assert.NotContains(t, err.Error(), dialerToken)
}

// The address prints without its token.
func TestADaemonAddressPrintsWithoutItsToken(t *testing.T) {
	a := codingmod.DaemonAddress{Endpoint: "http://127.0.0.1:7443/mcp", Token: dialerToken}
	for _, got := range []string{a.String(), a.GoString()} {
		assert.NotContains(t, got, dialerToken)
	}
}

// A number in a call's _meta goes out as it was written, not as a float.
func TestTheDialerSendsMetaNumbersExactly(t *testing.T) {
	url, _, bodies := daemonStandin(t)
	d, err := dialerFor(t)(context.Background(), codingmod.DaemonAddress{Endpoint: url, Token: dialerToken, Provisioned: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })
	_, err = d.Call(context.Background(), "echo", nil, map[string]json.RawMessage{"n": json.RawMessage(`9007199254740993`)})
	require.NoError(t, err)
	assert.True(t, bodies.has(`"n":9007199254740993`))
}

// Closing the caller closes the connections it kept.
func TestTheLoopbackTransportHasAnIdleBound(t *testing.T) {
	c, err := workspaceHostClient(context.Background(), nil, nil, codingmod.DaemonAddress{Endpoint: "http://127.0.0.1:1/mcp", Provisioned: true})
	require.NoError(t, err)
	tr, ok := c.Transport.(*http.Transport)
	require.True(t, ok)
	assert.NotZero(t, tr.IdleConnTimeout)
}
