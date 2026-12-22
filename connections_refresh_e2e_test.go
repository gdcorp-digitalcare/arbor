package arbor_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections/fakeprovider"
	"github.com/loaapp/arbor/usecase"
)

// waitExchanges waits for k answered http.exchange events of endpoint whose
// reply has been emitted, and asserts the last acted for alice@jira's
// bearer (the downstream answered 200).
func (e *n3E2E) waitExchanges(t *testing.T, endpoint string, k int) {
	t.Helper()
	r := e.n.WaitLedger(e.sid, func(r usecase.ReadLedgerResult) bool {
		n := 0
		for _, x := range events(r, "http.exchange") {
			if x["endpoint"] == endpoint && x["result"] != nil {
				n++
			}
		}
		return n >= k && arbortest.Quiet(r)
	})
	var last map[string]any
	for _, x := range events(r, "http.exchange") {
		if x["endpoint"] == endpoint && x["result"] != nil {
			last = x
		}
	}
	require.NotNil(t, last)
	assert.EqualValues(t, 200, last["result"].(map[string]any)["status"], "%v", last)
	assert.Equal(t, "cust-alice", last["acted_for"])
}

// The refresh path exercised at the egress (docs/2026-11-10-design-connections.md
// §4 step 3; the live test's run was too short to reach it): a token of
// two minutes on the node's clock, an arbor:http use within a minute of its
// expiry refreshes it (the status's obtained_at moves, the plane's record
// rotates, the downstream sees the new bearer), the status says a refresh
// token is held (refresh: true, never the token); a refresh the provider
// refuses expires the connection and the next use holds again.
func TestConnectionsRefreshAtTheEgress(t *testing.T) {
	for name, stores := range e2eStores {
		t.Run(name, func(t *testing.T) {
			e := newN3(t, stores)
			e.fp.TokenTTL = 2 * time.Minute
			alice := e.n.IdentityIn("acme", "cust-alice", domain.AudienceCustomer)
			e.sid = e.n.OpenAs(alice, e.app, nil).Session.ID
			scope := domain.ParticipantScope(e.app, "cust-alice")
			status := func() map[string]any {
				t.Helper()
				code, list := e.ctlr.call(t, alice.Token, http.MethodGet, "/v1/apps/"+e.app+"/connections?session="+e.sid, nil)
				require.Equal(t, http.StatusOK, code, "%v", list)
				return connStatusOf(t, list, "jira")
			}

			e.n.Say(e.sid, "worker", "who am I at jira", alice)
			held := e.waitHeld(t, alice, "jira", 1)
			back, err := e.fp.Consent(held["url"].(string), "alice@jira")
			require.NoError(t, err)
			resp, text := e.ctlr.callback(t, back)
			require.Equal(t, http.StatusOK, resp.StatusCode, text)
			e.waitReply(t, alice, "alice@jira")
			first := status()
			assert.Equal(t, true, first["connected"])
			assert.Equal(t, true, first["refresh"], "the provider answered a refresh token")
			obtained, err := time.Parse(time.RFC3339Nano, first["obtained_at"].(string))
			require.NoError(t, err)
			expires, err := time.Parse(time.RFC3339Nano, first["expires_at"].(string))
			require.NoError(t, err)
			assert.Equal(t, 2*time.Minute, expires.Sub(obtained), "the provider's lifetime")
			old := e.ctlr.record(t, scope, "jira")
			assert.Equal(t, 0, e.fp.Calls(fakeprovider.Refresh))

			// a use not yet within a minute of expiry: the token as it is
			e.n.Clock.Advance(30 * time.Second)
			e.n.Say(e.sid, "worker", "who am I at jira, now", alice)
			e.waitExchanges(t, "jira", 2)
			assert.Equal(t, 0, e.fp.Calls(fakeprovider.Refresh), "not due")

			// within a minute of expiry: the next use refreshes first
			e.n.Clock.Advance(time.Minute)
			e.n.Say(e.sid, "worker", "who am I at jira, later", alice)
			e.waitExchanges(t, "jira", 3)
			assert.Equal(t, 1, e.fp.Calls(fakeprovider.Refresh), "refreshed once, under the lease")
			second := status()
			assert.Equal(t, true, second["connected"])
			assert.Equal(t, true, second["refresh"])
			moved, err := time.Parse(time.RFC3339Nano, second["obtained_at"].(string))
			require.NoError(t, err)
			assert.True(t, moved.After(obtained), "obtained_at moved: %v → %v", obtained, moved)
			now := e.ctlr.record(t, scope, "jira")
			assert.NotEqual(t, old.Access, now.Access)
			assert.True(t, e.fp.Live(now.Access))
			rec, err := e.n.App.SecretPlane.Get(e.n.Ctx, scope, "jira")
			require.NoError(t, err)
			assert.Equal(t, 2, rec.Version, "the plane's record rotated")

			// the next refresh is refused: expired, and the next use holds
			e.fp.Fail(fakeprovider.Refresh, fakeprovider.Failure{Status: 400, Error: "invalid_grant", Description: "the refresh token was revoked"})
			e.n.Clock.Advance(90 * time.Second)
			e.n.Say(e.sid, "worker", "who am I at jira, at last", alice)
			e.waitHeld(t, alice, "jira", 2)
			assert.Equal(t, 2, e.fp.Calls(fakeprovider.Refresh))
			last := status()
			assert.Equal(t, true, last["expired"])
			assert.Equal(t, false, last["connected"])
			e.assertNoTokens(t)
		})
	}
}
