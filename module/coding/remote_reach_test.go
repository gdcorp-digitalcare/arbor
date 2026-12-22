package coding_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/tools/mcp"
)

// toStandin sends every request to the stand-in daemon, whatever host it
// names, and records the headers it carried.
type toStandin struct {
	to   *url.URL
	mu   sync.Mutex
	hdrs []http.Header
	// before, when set, runs before each request is forwarded (a test's other node, acting between two reads)
	before func(*http.Request)
}

func (t *toStandin) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.hdrs = append(t.hdrs, req.Header.Clone())
	before := t.before
	t.mu.Unlock()
	if before != nil {
		before(req)
	}
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host, out.Host = t.to.Scheme, t.to.Host, t.to.Host
	return http.DefaultTransport.RoundTrip(out)
}

func (t *toStandin) headers() []http.Header {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]http.Header(nil), t.hdrs...)
}

// A host whose Access names a token header, a signer and a remote address is
// reached by both the MCP dialer and the control client through the one value
// the provisioner returned and the row kept: the address says what the
// provisioner said, the token rides in the named header, the guard's client
// (Deps.HostClient) is the one that is asked, and the row holds no secret.
func TestAHostIsReachedHowItsProvisionerSaidAndTheRowKeptIt(t *testing.T) {
	h := newHostsOf(t, daemontest.Config{TokenHeader: "X-Workspace-Token"})
	h.d.Control().TakesTokenIn("X-Workspace-Token")
	access := provision.Access{TokenHeader: "X-Workspace-Token", Signer: provision.SignByBackend}
	h.prov.SetAccess(access)
	h.prov.RouteTo(func(provision.HostRef) string { return "https://hosts.example.test" })
	standin, err := url.Parse(h.d.URL())
	require.NoError(t, err)
	via := &toStandin{to: standin}

	var mu sync.Mutex
	var dialed, controlled []coding.DaemonAddress
	base := h.deps("node-a")
	base.Dial = func(ctx context.Context, to coding.DaemonAddress) (coding.Daemon, error) {
		mu.Lock()
		dialed = append(dialed, to)
		mu.Unlock()
		hc := &http.Client{Transport: via}
		r, err := mcp.Dial(ctx, mcp.RemoteConfig{URL: h.d.MCPURL(), Token: to.Token, TokenHeader: to.TokenHeader, Client: hc, Clock: h.clock})
		if err != nil {
			return nil, err
		}
		return rwsDaemon{r}, nil
	}
	base.HostClient = func(_ context.Context, to coding.DaemonAddress) (*http.Client, error) {
		mu.Lock()
		controlled = append(controlled, to)
		mu.Unlock()
		return &http.Client{Transport: via}, nil
	}
	a, err := coding.New(base)
	require.NoError(t, err)
	a.OpenOn(provision.MemoryBackend)
	h.nodes["node-a"] = a

	h.begin(a, "p.w1")
	w := h.up(a, "p.w1")

	// the row keeps the transport in its endpoint field, and no secret
	tr, err := provision.DecodeTransport(w.Host.Endpoint)
	require.NoError(t, err)
	assert.Equal(t, provision.NewTransport("https://hosts.example.test", access), tr)
	assert.True(t, strings.HasPrefix(w.Host.Endpoint, "{"), w.Host.Endpoint)
	assert.NotContains(t, w.Host.Endpoint, hostToken)

	// an operation dials with the address the transport says
	r, err := h.call(a, "p.w1", "write", map[string]any{"path": "a.txt", "content": "x\n"})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, dialed)
	to := dialed[0]
	assert.Equal(t, "https://hosts.example.test/mcp", to.Endpoint)
	assert.Equal(t, "X-Workspace-Token", to.TokenHeader)
	assert.Equal(t, provision.SignByBackend, to.Signer)
	assert.False(t, to.Provisioned, "a remote host is never the loopback a local backend published")

	// the control routes were called through the host client, the token in the named header alone
	require.NotEmpty(t, controlled)
	assert.Equal(t, "https://hosts.example.test", controlled[0].Endpoint)
	assert.Equal(t, provision.SignByBackend, controlled[0].Signer)
	var sawControl bool
	for _, hd := range via.headers() {
		assert.Empty(t, hd.Get("Authorization"), "the token rides in the host's own header")
		if hd.Get("X-Workspace-Token") == hostToken {
			sawControl = true
		}
	}
	assert.True(t, sawControl)
	_ = w
}

// Without a host client the node cannot reach a host that is not on this
// machine or is signed for: the control client is never built over the
// unguarded default transport.
func TestARemoteHostIsNeverReachedOverTheUnguardedControlTransport(t *testing.T) {
	h := newHosts(t)
	h.prov.SetAccess(provision.Access{})
	h.prov.RouteTo(func(provision.HostRef) string { return "https://hosts.example.test" })
	a := h.node("node-a")
	h.open(a, "p.w1")
	// no HostClient: the sweep's control calls are refused, the daemon never reached
	require.NoError(t, a.Reconcile(context.Background()))
	assert.Empty(t, h.d.Requests())
	assert.Empty(t, h.d.Control().Requests())
}

// A Docker-like host (the zero Access) is stored as the bare URL it always
// was and dialled as a published loopback.
func TestAHostWithNoAccessIsTheBareURLAndAPublishedLoopback(t *testing.T) {
	h := newHosts(t)
	var got coding.DaemonAddress
	base := h.deps("node-a")
	inner := base.Dial
	base.Dial = func(ctx context.Context, to coding.DaemonAddress) (coding.Daemon, error) {
		got = to
		return inner(ctx, to)
	}
	a, err := coding.New(base)
	require.NoError(t, err)
	a.OpenOn(provision.MemoryBackend)
	h.nodes["node-a"] = a
	w := h.up(a, "p.w1")
	assert.Equal(t, h.d.URL(), w.Host.Endpoint)
	r, err := h.call(a, "p.w1", "write", map[string]any{"path": "a.txt", "content": "x\n"})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.Equal(t, h.d.URL()+"/mcp", got.Endpoint)
	assert.True(t, got.Provisioned)
	assert.Empty(t, got.TokenHeader)
	assert.Equal(t, provision.SignNone, got.Signer)
}

// A row whose endpoint field this node cannot read (not a URL, an object with a field the node never
// writes, a signer kind outside the closed set) is refused readably and finally, not as an internal
// error, and the sweep loses the host so that the next operation builds another.
func TestARowWhoseAddressDoesNotParseLosesItsHostReadably(t *testing.T) {
	for name, field := range map[string]string{
		"not a url":           "::not a url",
		"unknown field":       `{"endpoint":"https://hosts.example.test","token":"wst_x"}`,
		"unknown signer":      `{"endpoint":"https://hosts.example.test","signer":"any"}`,
		"truncated":           `{"endpoint":"https://hosts.example.test"`,
		"not local over http": `{"endpoint":"http://hosts.example.test"}`,
		"signed and local":    `{"endpoint":"https://hosts.example.test","signer":"backend","local":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			h := newHosts(t)
			a := h.node("node-a")
			w := h.up(a, "p.w1")
			// the row is damaged under the node
			_, swapped, err := h.store.SetHost(ctx, "p.w1", w.Host.Version, func() coding.HostPlacement { x := w.Host; x.Endpoint = field; return x }())
			require.NoError(t, err)
			require.True(t, swapped)

			r, err := h.call(a, "p.w1", "write", map[string]any{"path": "a.txt", "content": "x\n"})
			require.NoError(t, err)
			require.NotNil(t, r.Error, "an operation on an unreadable address is refused")
			assert.NotContains(t, r.Error.Code, "internal", r.Error.Code)
			assert.NotContains(t, r.Error.Reason, "wst_")

			h.clock.Advance(2 * time.Hour) // the open host's next look
			require.NoError(t, a.Reconcile(ctx))
			lost := h.row("p.w1")
			assert.Equal(t, coding.HostLost, lost.Host.State)
			assert.Contains(t, lost.Host.Reason, "could not be read")
			assert.Empty(t, lost.Host.Endpoint)
		})
	}
}

// A provisioner whose answer does not fit (a header the transport sets itself) fails the provision
// readably: the row never holds the address, and the host is destroyed, not lost a pass later for a
// reason that hides this one.
func TestAnAddressTheProvisionerAnswersThatDoesNotFitIsRefusedBeforeItIsStored(t *testing.T) {
	h := newHosts(t)
	h.prov.SetAccess(provision.Access{TokenHeader: "Content-Type"})
	h.prov.RouteTo(func(provision.HostRef) string { return "https://hosts.example.test" })
	a := h.node("node-a")
	h.open(a, "p.w1")
	require.NoError(t, a.Reconcile(context.Background()))
	w := h.row("p.w1")
	assert.Equal(t, coding.HostLost, w.Host.State)
	assert.Contains(t, w.Host.Reason, "does not fit")
	assert.Contains(t, w.Host.Reason, "Content-Type")
	assert.NotContains(t, w.Host.Endpoint, "Content-Type")
	assert.Equal(t, 1, h.prov.Calls(provision.OpDestroy))
}
