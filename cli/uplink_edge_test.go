package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// referenceUplinkEdge is `arbor uplink-edge` in process, built as the
// command builds it (its secret tok-edge), its handler wrapped by wrap: the
// listener's address, which --connect points every connection at.
func referenceUplinkEdge(t *testing.T, wrap func(http.Handler) http.Handler) string {
	t.Helper()
	e, err := newReferenceEdge(referenceEdgeOptions{domain: "uplink.test", callbackHost: "id.uplink.test", token: "tok-edge"})
	require.NoError(t, err)
	var h http.Handler = e
	if wrap != nil {
		h = wrap(h)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	t.Setenv("UPLINK_CONFORMANCE_TOKEN", "support--acme:tok-edge")
	return srv.Listener.Addr().String()
}

func runUplinkConformance(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	root := NewRoot()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	code := execute(context.Background(), root, append([]string{"uplink-edge", "conformance", "--token-env", "UPLINK_CONFORMANCE_TOKEN"}, args...), &stderr)
	return code, stdout.String(), stderr.String()
}

// quick are checks that take no wall-clock wait against an edge by URL
// (IdleStreamReset waits out idle_ms).
var quick = []string{"DialRefusedWithoutToken", "DialRefusedForAnotherApp", "HelloAnsweredWithWelcome", "RequestRoundTrip", "TrickPathsRefused",
	"CallbackForwardedUndeclared", "DroppedSocketMidStream", "TwoFleets", "GoawayDeployHandled"}

func checkArgs(names ...string) []string {
	var out []string
	for _, n := range names {
		out = append(out, "--check", n)
	}
	return out
}

// The command against the reference edge as `arbor uplink-edge` serves it,
// by its addresses: the checks pass, the reference's own are skipped with
// their reason, a line each, then the summary.
func TestUplinkConformanceOfTheReferenceEdge(t *testing.T) {
	addr := referenceUplinkEdge(t, nil)
	code, out, errOut := runUplinkConformance(t, append([]string{"--endpoint", "http://support--acme.uplink.test", "--connect", addr,
		"--callback", "http://id.uplink.test/t/acme/callback"}, checkArgs(quick...)...)...)
	require.Equal(t, 0, code, "%s\n%s", out, errOut)
	assert.Contains(t, out, "http://support--acme.uplink.test: dialed at ws://support--acme.uplink.test/.well-known/loa-uplink\n")
	for _, n := range quick[:len(quick)-1] {
		assert.Contains(t, out, "ok   "+n+"\n")
	}
	assert.Contains(t, out, "skip GoawayDeployHandled: Loa's edge never sends goaway deploy")
	assert.Contains(t, out, "8 passed, 0 failed, 1 skipped\n")
}

// --json is one document; a broken edge exits 1, its failing check named
// with what the protocol expected and what came.
func TestUplinkConformanceOfABrokenEdgeExitsOne(t *testing.T) {
	addr := referenceUplinkEdge(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/admin/nodes" {
				http.NotFound(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	code, out, errOut := runUplinkConformance(t, "--endpoint", "http://support--acme.uplink.test", "--connect", addr, "--check", "HelloAnsweredWithWelcome", "--check", "PathOutsideRulesIs404")
	assert.Equal(t, 1, code, "%s\n%s", out, errOut)
	assert.Contains(t, out, "ok   HelloAnsweredWithWelcome\n")
	assert.Contains(t, out, "FAIL PathOutsideRulesIs404 (§6.2, §6.4)")
	assert.Contains(t, out, `the edge answers 404 in the node's envelope {"code": "not_found.route"`)
	assert.Contains(t, out, "1 passed, 1 failed, 0 skipped\n")
	assert.Contains(t, errOut, CodeConformanceFailed)

	code, out, errOut = runUplinkConformance(t, "--endpoint", "http://support--acme.uplink.test", "--connect", addr, "--check", "PathOutsideRulesIs404", "--check", "Close1001Handled", "--json")
	assert.Equal(t, 1, code)
	var doc struct {
		Endpoint string `json:"endpoint"`
		Dial     string `json:"dial"`
		Checks   []struct {
			Name     string   `json:"name"`
			Status   string   `json:"status"`
			Section  string   `json:"section"`
			Failures []string `json:"failures"`
			Reason   string   `json:"reason"`
		} `json:"checks"`
		Passed, Failed, Skipped int
	}
	require.NoError(t, json.Unmarshal([]byte(out), &doc), out)
	assert.Equal(t, "http://support--acme.uplink.test", doc.Endpoint)
	assert.Equal(t, "ws://support--acme.uplink.test/.well-known/loa-uplink", doc.Dial)
	require.Len(t, doc.Checks, 2)
	assert.Equal(t, "Close1001Handled", doc.Checks[0].Name, "the suite's order")
	assert.Equal(t, "skip", doc.Checks[0].Status)
	assert.Contains(t, doc.Checks[0].Reason, "1001")
	assert.Equal(t, "fail", doc.Checks[1].Status)
	assert.Equal(t, "§6.2, §6.4", doc.Checks[1].Section)
	assert.NotEmpty(t, doc.Checks[1].Failures)
	assert.Equal(t, 1, doc.Failed)
	assert.Equal(t, 1, doc.Skipped)
	var env map[string]any
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(errOut)), &env), errOut)
	assert.Equal(t, CodeConformanceFailed, env["code"])
}

// The refusals: an unknown check names the suite's, no token, an origin
// that is not an app's, and an edge that cannot be reached.
func TestUplinkConformanceRefusals(t *testing.T) {
	t.Setenv("UPLINK_CONFORMANCE_TOKEN", "x")
	code, _, errOut := runUplinkConformance(t, "--endpoint", "http://support--acme.uplink.test", "--check", "Nope", "--json")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "DialRefusedWithoutToken, DialRefusedForAnotherApp")
	assert.Contains(t, errOut, `"field":"check"`)

	code, _, errOut = runUplinkConformance(t, "--endpoint", "http://example.test", "--json")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "endpoint")

	t.Setenv("UPLINK_CONFORMANCE_TOKEN", "")
	code, _, errOut = runUplinkConformance(t, "--endpoint", "http://support--acme.uplink.test", "--json")
	assert.Equal(t, 2, code)
	assert.Contains(t, errOut, "token_env")

	t.Setenv("UPLINK_CONFORMANCE_TOKEN", "x")
	srv := httptest.NewServer(http.NotFoundHandler())
	gone := srv.Listener.Addr().String()
	srv.Close()
	code, _, errOut = runUplinkConformance(t, "--endpoint", "http://support--acme.uplink.test", "--connect", gone, "--json")
	assert.Equal(t, 6, code, errOut)
	assert.Contains(t, errOut, CodeEdgeUnreachable)
}
