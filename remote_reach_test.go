package arbor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/store/memory"
)

// signedStandin is a daemon behind a front door that wants a signature in
// X-Sig and takes the daemon's token in X-Workspace-Token, never in
// Authorization; it serves the MCP tool "echo" and one control route.
func signedStandin(t *testing.T) (url string, requests *atomic.Int32) {
	t.Helper()
	srv := sdk.NewServer(&sdk.Implementation{Name: "workspace", Version: "test"}, nil)
	srv.AddTool(&sdk.Tool{Name: "echo", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "{}"}}, StructuredContent: map[string]any{}}, nil
	})
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, &sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	requests = &atomic.Int32{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch {
		case r.Header.Get("X-Sig") != "signed":
			http.Error(w, "forbidden: unsigned", http.StatusForbidden)
		case r.Header.Get("X-Workspace-Token") != dialerToken || r.Header.Get("Authorization") != "":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case r.URL.Path == "/control/status":
			_, _ = io.WriteString(w, `{"state":"ready"}`)
		default:
			h.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts.URL, requests
}

type headerSigner struct{ calls atomic.Int32 }

func (s *headerSigner) Sign(_ context.Context, req *http.Request) error {
	s.calls.Add(1)
	req.Header.Set("X-Sig", "signed")
	return nil
}

func reachFor(t *testing.T, signers map[provision.SignerKind]provision.Signer, allow ...string) *remoteReach {
	t.Helper()
	r, err := newRemoteReach(Config{HTTPAllow: allow}, Deps{CodingHosts: &CodingHosts{Signers: signers}}, memory.NewClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)))
	require.NoError(t, err)
	return r
}

func remoteAddress(url string, signer provision.SignerKind) codingmod.DaemonAddress {
	// the shape the module builds from a Remote host's Access (addressOf)
	return codingmod.DaemonAddress{Endpoint: url + "/mcp", Token: dialerToken, TokenHeader: "X-Workspace-Token", Signer: signer, Provisioned: false}
}

// A host the backend signs for is reached with its signature and its token
// in the header its transport names, by both the MCP dialer and the control
// routes' client, through the one path.
func TestASignedHostIsReachedByTheDialerAndTheControlClient(t *testing.T) {
	url, _ := signedStandin(t)
	s := &headerSigner{}
	r := reachFor(t, map[provision.SignerKind]provision.Signer{provision.SignByBackend: s}, "127.0.0.1/32")
	to := remoteAddress(url, provision.SignByBackend)

	d, err := r.dial(context.Background(), to)
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })
	res, err := d.Call(context.Background(), "echo", json.RawMessage(`{}`), nil)
	require.NoError(t, err)
	assert.False(t, res.IsError)

	hc, err := r.client(context.Background(), codingmod.DaemonAddress{Endpoint: url, Token: dialerToken, TokenHeader: "X-Workspace-Token", Signer: provision.SignByBackend})
	require.NoError(t, err)
	req, _ := http.NewRequest(http.MethodGet, url+"/control/status", nil)
	req.Header.Set("X-Workspace-Token", dialerToken)
	resp, err := hc.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Positive(t, s.calls.Load())
}

// A kind the node has no signer for is refused before anything is sent, never
// sent unsigned; a kind that is not one is refused too.
func TestAHostWhoseSignerTheNodeLacksIsNeverSentUnsigned(t *testing.T) {
	url, requests := signedStandin(t)
	r := reachFor(t, nil, "127.0.0.1/32")
	_, err := r.dial(context.Background(), remoteAddress(url, provision.SignByBackend))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, codingmod.CodeRemote), domain.CodeOf(err))
	assert.False(t, domain.IsRetryable(err))
	_, err = r.client(context.Background(), remoteAddress(url, "mystery"))
	assert.True(t, domain.HasCode(err, "req.invalid"), domain.CodeOf(err))
	assert.Zero(t, requests.Load())
}

// The guard still judges a signed, remote host: loopback it was not told to
// allow is refused, for the dialer and the control client, and no signature is made.
func TestTheGuardStillSeesAHostThatIsSigned(t *testing.T) {
	url, requests := signedStandin(t)
	s := &headerSigner{}
	r := reachFor(t, map[provision.SignerKind]provision.Signer{provision.SignByBackend: s})
	_, err := r.dial(context.Background(), remoteAddress(url, provision.SignByBackend))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeHTTPHost), domain.CodeOf(err))
	_, err = r.client(context.Background(), remoteAddress(url, provision.SignByBackend))
	assert.True(t, domain.HasCode(err, domain.CodeHTTPHost), domain.CodeOf(err))
	assert.Zero(t, requests.Load())
	assert.Zero(t, s.calls.Load())
}

// Neither the MCP caller nor the control routes' client follows a redirect: the token header and the
// body go to the host configured and nowhere else.
func TestNeitherPathFollowsARedirect(t *testing.T) {
	var second atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { second.Add(1) }))
	defer other.Close()
	var first atomic.Int32
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first.Add(1)
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer front.Close()
	s := &headerSigner{}
	r := reachFor(t, map[provision.SignerKind]provision.Signer{provision.SignByBackend: s}, "127.0.0.1/32")
	to := codingmod.DaemonAddress{Endpoint: front.URL + "/mcp", Token: dialerToken, TokenHeader: "X-Workspace-Token", Signer: provision.SignByBackend}

	_, err := r.dial(context.Background(), to)
	require.Error(t, err)
	hc, err := r.client(context.Background(), to)
	require.NoError(t, err)
	req, _ := http.NewRequest(http.MethodPut, front.URL+"/control/setup", strings.NewReader(`{"credential":"x"}`))
	req.Header.Set("X-Workspace-Token", dialerToken)
	resp, err := hc.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode, "the redirect is the answer, not followed")
	assert.Zero(t, second.Load(), "nothing reached the redirect's target")
	assert.Positive(t, first.Load())
}
