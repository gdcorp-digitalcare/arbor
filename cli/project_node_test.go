package cli

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// fakeNode is a node that names project (none when empty) on /healthz and
// answers every other path with an empty JSON object, counting both.
type fakeNode struct {
	*httptest.Server
	probes, requests atomic.Int64
}

func newFakeNode(t *testing.T, project string) *fakeNode {
	t.Helper()
	n := &fakeNode{}
	n.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", httpapi.ServerHeaderPrefix+"test")
		if project != "" {
			w.Header().Set(httpapi.ProjectHeader, project)
		}
		if r.URL.Path == httpapi.HealthPath {
			n.probes.Add(1)
			_, _ = w.Write([]byte("ok\n"))
			return
		}
		n.requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	t.Cleanup(n.Close)
	return n
}

func (n *fakeNode) port(t *testing.T) int {
	t.Helper()
	i := strings.LastIndex(n.URL, ":")
	p, err := strconv.Atoi(n.URL[i+1:])
	require.NoError(t, err)
	return p
}

// A project command whose local node names another project is refused
// before any request but the probe, with both projects named and the way to
// the right node.
func TestAProjectCommandRefusesAnotherProjectsLocalNode(t *testing.T) {
	t.Setenv("ARBOR_SERVER", "")
	dir, _ := newProject(t, "hello")
	other := newFakeNode(t, "elsewhere")
	withDevPort(t, dir, other.port(t))

	for _, args := range [][]string{{"release", "list"}, {"settings", "get"}} {
		_, _, err := runArbor(t, "", args...)
		require.Error(t, err, "%v", args)
		assert.True(t, domain.HasCode(err, "conflict.other_project"), "%v: %v", args, err)
		e := domain.As(err)
		assert.False(t, e.Retryable)
		assert.Equal(t, "the node at "+other.URL+" serves the project elsewhere, not hello: "+
			"set ARBOR_DEV_PORT or dev.port in arbor.yaml to the port of hello's node, or run arbor dev watch in hello's directory", e.Reason)
	}
	assert.Zero(t, other.requests.Load(), "nothing but the probe reached the other project's node")
	assert.Equal(t, int64(2), other.probes.Load())
}

// A node that names this project passes, and so does a node that names none
// (serve, node, a node dev watch found already answering).
func TestAProjectCommandAcceptsItsOwnAndAnUnnamedNode(t *testing.T) {
	t.Setenv("ARBOR_SERVER", "")
	for _, named := range []string{"hello", ""} {
		dir, _ := newProject(t, "hello")
		n := newFakeNode(t, named)
		withDevPort(t, dir, n.port(t))
		_, errOut, err := runArbor(t, "", "release", "list")
		require.NoError(t, err, "named %q: %s", named, errOut)
		assert.Equal(t, int64(1), n.requests.Load(), "named %q", named)
	}
}

// --server names a node outright: it is not --env local, so it is not
// checked (the row's words: a project command resolving local).
func TestAServerGivenOnTheCommandLineIsNotChecked(t *testing.T) {
	t.Setenv("ARBOR_SERVER", "")
	newProject(t, "hello")
	other := newFakeNode(t, "elsewhere")
	_, errOut, err := runArbor(t, "", "release", "list", "--server", other.URL)
	require.NoError(t, err, errOut)
	assert.Zero(t, other.probes.Load(), "no probe for --server")
	assert.Equal(t, int64(1), other.requests.Load())
}

// The probe is one request per command, not one per request, and a node
// nothing answers is left to the command's own request (unavailable.local_node).
func TestTheProbeIsOncePerClient(t *testing.T) {
	t.Setenv("ARBOR_SERVER", "")
	dir, _ := newProject(t, "hello")
	n := newFakeNode(t, "hello")
	withDevPort(t, dir, n.port(t))
	root := newRoot()
	cmd, _, err := root.Find([]string{"release", "list"})
	require.NoError(t, err)
	p, err := findProject()
	require.NoError(t, err)
	cfg := &cliConfig{}
	c, _, err := cfg.nodeClient(cmd, p, "local")
	require.NoError(t, err)
	for i := 0; i < 3; i++ {
		require.NoError(t, c.do(context.Background(), "GET", "/v1/releases", nil, nil))
	}
	_, err = c.get(context.Background(), "/v1/releases")
	require.NoError(t, err)
	assert.Equal(t, int64(1), n.probes.Load(), "one probe for four requests")
	assert.Equal(t, int64(4), n.requests.Load())
}

// flakyProbe is a transport that refuses the first failProbes calls to
// /healthz as a transport error (an unanswered probe) and passes everything
// else on; failAll refuses every call. probes counts the /healthz calls.
type flakyProbe struct {
	next       http.RoundTripper
	failProbes int64
	failAll    bool
	probes     atomic.Int64
}

func (f *flakyProbe) RoundTrip(r *http.Request) (*http.Response, error) {
	if f.failAll {
		if r.URL.Path == httpapi.HealthPath {
			f.probes.Add(1)
		}
		return nil, errors.New("no answer")
	}
	if r.URL.Path == httpapi.HealthPath && f.probes.Add(1) <= f.failProbes {
		return nil, errors.New("no answer")
	}
	return f.next.RoundTrip(r)
}

func localClient(t *testing.T, n *fakeNode, rt *flakyProbe) *client {
	t.Helper()
	dir, _ := newProject(t, "hello")
	withDevPort(t, dir, n.port(t))
	root := newRoot()
	cmd, _, err := root.Find([]string{"release", "list"})
	require.NoError(t, err)
	p, err := findProject()
	require.NoError(t, err)
	cfg := &cliConfig{}
	c, _, err := cfg.nodeClient(cmd, p, "local")
	require.NoError(t, err)
	rt.next = http.DefaultTransport
	c.http = &http.Client{Transport: rt}
	return c
}

// A probe that goes unanswered is not a pass: the next request probes again,
// and a node that then names another project refuses it.
func TestAnUnansweredProbeIsRetriedBeforeTheNextRequest(t *testing.T) {
	t.Setenv("ARBOR_SERVER", "")
	other := newFakeNode(t, "elsewhere")
	rt := &flakyProbe{failProbes: 1}
	c := localClient(t, other, rt)

	require.NoError(t, c.do(context.Background(), "GET", "/v1/releases", nil, nil), "the command's own request goes on when the probe was unanswered")
	err := c.do(context.Background(), "GET", "/v1/releases", nil, nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "conflict.other_project"), "%v", err)
	assert.Equal(t, int64(1), other.requests.Load(), "the second request never reached the other project's node")
	assert.Equal(t, int64(2), rt.probes.Load(), "one probe per request at most")

	err = c.do(context.Background(), "GET", "/v1/releases", nil, nil)
	assert.True(t, domain.HasCode(err, "conflict.other_project"), "%v", err)
	assert.Equal(t, int64(2), rt.probes.Load(), "an answered probe settles the command")
}

// A probe nothing answers leaves each request failing as the request itself
// does, one probe per request.
func TestAProbeThatNeverAnswersLeavesEachRequestFailing(t *testing.T) {
	t.Setenv("ARBOR_SERVER", "")
	n := newFakeNode(t, "hello")
	rt := &flakyProbe{failAll: true}
	c := localClient(t, n, rt)
	for i := 0; i < 2; i++ {
		err := c.do(context.Background(), "GET", "/v1/releases", nil, nil)
		require.Error(t, err)
		assert.False(t, domain.HasCode(err, "conflict.other_project"), "%v", err)
	}
	assert.Equal(t, int64(2), rt.probes.Load())
	assert.Zero(t, n.requests.Load())
}
