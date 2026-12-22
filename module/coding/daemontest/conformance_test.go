package daemontest_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/workspace/conformance"

	"github.com/loaapp/arbor/module/coding/daemontest"
)

// bearer puts the token on every request.
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// The Workspace module's own checker, at the version this module pins, run
// against the stand-in's endpoint as it runs against a daemon's (the
// daemon's test of the same name, daemon/daemon_test.go there): every check
// the stand-in's tools can be held to passes, or is skipped saying why, and
// the stand-in lists the tools it serves. What the pinned
// version predates (the control routes, a call's credential) the checker does
// not know, and these tests hold the stand-in to the shapes recorded from the
// daemon's source instead (door_test.go).
func TestTheWorkspaceCheckerPassesTheStandIn(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token, WatchEvery: 100 * time.Millisecond, RealTimers: true, Snapshots: true})
	d.Ready()
	report, err := conformance.Run(context.Background(), conformance.Options{
		Endpoint: d.MCPURL(), Scratch: ".conformance-standin", ID: "test", Version: "test", Commit: true,
		HTTPClient: &http.Client{Transport: bearer{token}},
	})
	require.NoError(t, err)
	for _, c := range report.Checks {
		if c.Status == conformance.Skipped {
			t.Logf("skipped %s: %s", c.Name, c.Reason)
			continue
		}
		assert.Equal(t, conformance.Passed, c.Status, "%s: %s %v", c.Name, c.Reason, c.Failures)
	}
	assert.ElementsMatch(t, d.ToolNames(), report.Tools, "the tools served are the tools listed")
}
