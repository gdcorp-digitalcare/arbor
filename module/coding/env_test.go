package coding_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/sandboxtest"
	"github.com/loaapp/workspace/egress"
	"github.com/loaapp/workspace/engine/proxy"
	"github.com/loaapp/workspace/engine/sandbox"

	"github.com/loaapp/arbor/domain"
)

// TestMain lets the test binary be bubblewrap's helper, as the arbor binary
// is on a node.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == sandbox.HelperArg {
		os.Exit(sandbox.HelperMain(os.Args[2:]))
	}
	os.Exit(m.Run())
}

// hosts resolves the test's names to loopback.
type hosts map[string]string

func (h hosts) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	ip, ok := h[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
}

type secretsMap map[string]string

func (s secretsMap) resolve(_ context.Context, _ domain.SecretContext, ref string) (string, error) {
	name, ok := strings.CutPrefix(ref, "secret:")
	if !ok {
		return ref, nil // a literal is itself
	}
	v, ok := s[name]
	if !ok {
		return "", fmt.Errorf("no secret %s", name)
	}
	return v, nil
}

func shortTemp(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "cw")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// helperArgv is this test binary as bubblewrap's helper.
func helperArgv(t *testing.T) []string {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	return []string{exe, sandbox.HelperArg}
}

// probes are the machine's sandboxes as the engine detects them, for
// sandboxtest's decision.
func probes(t *testing.T) []sandboxtest.Probe {
	t.Helper()
	var out []sandboxtest.Probe
	for _, p := range sandbox.Detect(context.Background(), sandbox.DetectOptions{GOOS: runtime.GOOS, Temp: t.TempDir(), Helper: helperArgv(t)}) {
		out = append(out, sandboxtest.Probe{Name: p.Name, Available: p.Available, Reason: p.Reason})
	}
	return out
}

// strategies are none and the machine's OS sandbox when it has one. The
// list is sandboxtest's: a strategy ARBOR_REQUIRE_SANDBOX names that did
// not probe available fails the test, never a shorter list.
func strategies(t *testing.T) []string {
	t.Helper()
	out := []string{sandbox.None}
	for _, name := range sandboxtest.Available(t, probes(t)) {
		if name != sandbox.None {
			out = append(out, name)
		}
	}
	return out
}

// needs runs the rest of the test only where strategy runs (sandboxtest's
// decision: a skip, or a failure where ARBOR_REQUIRE_SANDBOX names it).
func needs(t *testing.T, strategy, why string) {
	t.Helper()
	sandboxtest.Need(t, strategy, probes(t), why)
}

// shellFixture is a git fixture whose module has the node's sandboxes (none
// allowed beside the OS's), a proxy over a guard that lets the test's
// loopback upstreams through as an operator's --http-allow would, and the
// test's secrets.
type shellFixture struct {
	*gitFixture
	px      *proxy.Proxy
	secrets secretsMap
}

func newShellFixture(t *testing.T, sec secretsMap, names hosts) *shellFixture {
	t.Helper()
	return newShellFixtureAllowing(t, sec, names, sandbox.Seatbelt, sandbox.Bubblewrap, sandbox.None)
}

// newShellFixtureAllowing is newShellFixture on a node whose --coding-sandbox
// lists exactly these strategies (a nil list: no node at all).
func newShellFixtureAllowing(t *testing.T, sec secretsMap, names hosts, allowed ...string) *shellFixture {
	t.Helper()
	f := newGitFixture(t)
	g, err := egress.New([]string{"127.0.0.0/8"}, nil)
	require.NoError(t, err)
	px := proxy.New(proxy.Options{Guard: g, Resolver: names})
	probes := sandbox.Detect(context.Background(), sandbox.DetectOptions{GOOS: runtime.GOOS, Temp: t.TempDir(), Helper: helperArgv(t)})
	var node *sandbox.Node
	if allowed != nil {
		node = sandbox.NewNode(probes, allowed, helperArgv(t))
	}
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots},
		Sandbox: node, Proxy: px, Runtime: shortTemp(t), PATH: "/usr/bin:/bin:/usr/sbin:/sbin", Secrets: sec.resolve})
	require.NoError(t, err)
	f.m = m
	return &shellFixture{gitFixture: f, px: px, secrets: sec}
}
