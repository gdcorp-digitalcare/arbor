package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// opsToken is an operator's token on n: admin:write and nothing else.
func opsToken(n *arbortest.Node) string {
	return n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminWrite).Token
}

// adminAt runs `arbor admin <args>` against node n as an operator and
// returns what it printed.
func adminAt(t *testing.T, n *arbortest.Node, args ...string) (string, error) {
	t.Helper()
	admin := newAdminCmd(&cliConfig{Server: n.URL(), Token: opsToken(n)})
	admin.SetArgs(args)
	var out bytes.Buffer
	admin.SetOut(&out)
	admin.SetErr(io.Discard)
	err := admin.ExecuteContext(context.Background())
	return out.String(), err
}

// ingressAt runs `arbor ingress <args>` against node n as an operator and
// returns what it printed.
func ingressAt(t *testing.T, n *arbortest.Node, args ...string) (string, error) {
	t.Helper()
	c := newIngressCmd(&cliConfig{Server: n.URL(), Token: opsToken(n)})
	c.SetArgs(args)
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(io.Discard)
	err := c.ExecuteContext(context.Background())
	return out.String(), err
}

func mustAdminAt(t *testing.T, n *arbortest.Node, args ...string) string {
	t.Helper()
	out, err := adminAt(t, n, args...)
	require.NoError(t, err, "arbor admin %v\n%s", args, out)
	return out
}

// `arbor admin tunable list|set|unset` on a real node (the console's ask
// C1): a set value is the fleet's and names who set it, an unset key goes
// back to its default, --json is the route's body, and the node's
// refusals come through with their codes.
func TestAdminTunableSetsAndUnsetsOne(t *testing.T) {
	n := arbortest.New(t)
	key := domain.TunableStallTimeout

	var listed struct {
		Writable bool `json:"writable"`
		Keys     []struct {
			Key string `json:"key"`
		} `json:"keys"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustAdminAt(t, n, "tunable", "list", "--json")), &listed))
	require.True(t, listed.Writable)
	require.Len(t, listed.Keys, len(domain.TunableKeys().All()), "every registered key")
	assert.Contains(t, mustAdminAt(t, n, "tunable", "list"), key+"  2m0s  (default)")

	// a line may end with the nodes still running the old value (whether
	// the node has reflected yet is not this test's to time)
	assert.Regexp(t, "^"+key+`  3m0s  \(set by ops\)(  nodes: .*)?\n$`, mustAdminAt(t, n, "tunable", "set", key, "3m"))
	var row map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustAdminAt(t, n, "tunable", "set", key, "4m", "--json")), &row))
	assert.Equal(t, key, row["key"])
	assert.Equal(t, "4m0s", row["value"])
	assert.Equal(t, true, row["set"])
	assert.Contains(t, mustAdminAt(t, n, "tunable", "list"), key+"  4m0s  (set by ops)")

	assert.Regexp(t, "^"+key+`  2m0s  \(default\)(  nodes: .*)?\n$`, mustAdminAt(t, n, "tunable", "unset", key))

	_, err := adminAt(t, n, "tunable", "set", key, "soon")
	assert.True(t, domain.HasCode(err, "req.invalid"), "a bad value: %v", err)
	_, err = adminAt(t, n, "tunable", "set", "no.such.key", "1")
	assert.True(t, domain.HasCode(err, "not_found"), "an unknown key: %v", err)
	_, err = adminAt(t, n, "tunable", "unset", "no.such.key")
	assert.True(t, domain.HasCode(err, "not_found"), "an unknown key: %v", err)
}

// `arbor admin identity list|invite|revoke|reissue` on a node that
// manages identities (the console's ask C2): an invite prints the code
// and the URL to hand over, the list says who is pending and who is
// revoked, a reissue mints a fresh invite for the same subject.
func TestAdminIdentityInvitesRevokesAndReissues(t *testing.T) {
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.Auth = "users,jwt" }))
	assert.Equal(t, "no managed identities\n", mustAdminAt(t, n, "identity", "list"))

	var invited struct {
		Invite struct {
			Code       string            `json:"code"`
			URL        string            `json:"url"`
			Audience   string            `json:"audience"`
			Name       string            `json:"name"`
			Attributes map[string]string `json:"attributes"`
		} `json:"invite"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustAdminAt(t, n, "identity", "invite", "--audience", "customer", "--name", "Sam",
		"--attr", "groups=players", "--ttl", "10m", "--json")), &invited))
	require.NotEmpty(t, invited.Invite.Code)
	assert.Contains(t, invited.Invite.URL, invited.Invite.Code)
	assert.Equal(t, "customer", invited.Invite.Audience)
	assert.Equal(t, "Sam", invited.Invite.Name)
	assert.Equal(t, map[string]string{"groups": "players"}, invited.Invite.Attributes)

	var listed struct {
		Identities []struct {
			Subject string `json:"subject"`
		} `json:"identities"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustAdminAt(t, n, "identity", "list", "--json")), &listed))
	require.Len(t, listed.Identities, 1)
	subject := listed.Identities[0].Subject
	assert.Equal(t, subject+"  customer  pending  Sam\n", mustAdminAt(t, n, "identity", "list"))

	assert.Equal(t, "revoked "+subject+"\n", mustAdminAt(t, n, "identity", "revoke", subject, "--yes"))
	assert.Equal(t, subject+"  customer  revoked  Sam\n", mustAdminAt(t, n, "identity", "list"))

	out := mustAdminAt(t, n, "identity", "reissue", subject, "--yes")
	assert.Contains(t, out, "invite for Sam (customer), one time, expires ")
	assert.Contains(t, out, "  url:  "+n.URL()+"/ui/join?code=")
	assert.NotContains(t, out, invited.Invite.Code, "a fresh code")
	assert.Equal(t, subject+"  customer  pending  Sam\n", mustAdminAt(t, n, "identity", "list"), "an invite is open again")

	_, err := adminAt(t, n, "identity", "revoke", "u_nobody", "--yes")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	_, err = adminAt(t, n, "identity", "invite", "--audience", "customer", "--attr", "groups")
	assert.True(t, domain.HasCode(err, "req.invalid"), "a malformed --attr: %v", err)
	_, err = adminAt(t, n, "identity", "invite", "--audience", "anonymous")
	assert.True(t, domain.HasCode(err, "req.invalid"), "the node's refusal: %v", err)
}

// A node whose chain runs no users authenticator answers the identity
// commands unavailable.users.
func TestAdminIdentityOnANodeThatManagesNone(t *testing.T) {
	n := arbortest.New(t)
	_, err := adminAt(t, n, "identity", "list")
	assert.True(t, domain.HasCode(err, "unavailable.users"), "%v", err)
}

// `arbor ingress rm` removes an ingress as a one-change draft it
// publishes (the console's ask C3): the removal is in the ingress's log,
// no draft is left behind; a pending draft, a name the app has no ingress
// of and latest are refused, each leaving the ingresses as they were.
func TestIngressRemove(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(arbortest.KeeperApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}})
	svc := domain.WithIdentity(n.Ctx, arbortest.Service)
	cl := newClient(&cliConfig{Server: n.URL(), Token: opsToken(n)})
	_, err := releaseIngress(n.Ctx, cl, app, ingressChange{name: "canary", label: catalog.LabelLatest, hasLabel: true})
	require.NoError(t, err)

	_, err = ingressAt(t, n, "rm", "--app", app, "nope", "--yes")
	assert.True(t, domain.HasCode(err, "not_found.ingress"), "%v", err)
	_, err = ingressAt(t, n, "rm", "--app", app, catalog.IngressLatest, "--yes")
	assert.True(t, domain.HasCode(err, "req.invalid"), "latest follows the label latest: %v", err)
	_, err = n.App.GetDraft.Do(svc, app)
	assert.True(t, domain.HasCode(err, "not_found.draft"), "a refused removal leaves no draft behind: %v", err)
	_, err = n.App.Stores.Catalog.GetIngress(n.Ctx, app, catalog.IngressLatest)
	require.NoError(t, err)

	// somebody's staged change: the removal never publishes it
	require.NoError(t, cl.do(n.Ctx, "PATCH", "/v1/admin/apps/"+app+"/draft",
		map[string]any{"overlay": map[string]any{"app.budget.session_micros": 42}}, nil))
	_, err = ingressAt(t, n, "rm", "--app", app, "canary", "--yes")
	assert.True(t, domain.HasCode(err, "conflict.draft_pending"), "%v", err)
	_, err = n.App.Stores.Catalog.GetIngress(n.Ctx, app, "canary")
	require.NoError(t, err, "still there")
	require.NoError(t, cl.do(n.Ctx, "DELETE", "/v1/admin/apps/"+app+"/draft", nil, nil))

	out, err := ingressAt(t, n, "rm", "--app", app, "canary", "--yes", "--note", "the ramp is over", "--json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"app":"`+app+`","ingress":"canary","removed":true}`, out)
	_, err = n.App.Stores.Catalog.GetIngress(n.Ctx, app, "canary")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	log, err := n.App.Stores.Catalog.IngressLog(n.Ctx, app, "canary")
	require.NoError(t, err)
	require.Len(t, log, 2, "the release and the removal")
	assert.Nil(t, log[1].After, "the removal")
	_, err = n.App.GetDraft.Do(svc, app)
	assert.True(t, domain.HasCode(err, "not_found.draft"), "the one-change draft is published: %v", err)
}

// arbor ingress set --help names every kind an ingress speaks (the
// console's ask C4): the kinds the catalog admits, and nothing calls http
// the one built.
func TestIngressSetHelpNamesEveryIngressKind(t *testing.T) {
	c := newIngressSetCmd(&cliConfig{})
	for _, kind := range catalog.IngressKinds() {
		assert.Contains(t, c.Flags().Lookup("kind").Usage, kind)
		assert.Contains(t, c.Long, kind)
		assert.Contains(t, c.Use, kind)
	}
	help := helpText(c)
	assert.NotContains(t, help, "one built")
	assert.NotContains(t, help, "one kind built")
}

// A tunable's line names the nodes that run something other than the
// value shown: a node yet to take a set value, a boot flag over the
// default.
func TestATunablesLineNamesTheNodesThatDiffer(t *testing.T) {
	k := tunableOut{Key: "runtime.stall_timeout", Default: "2m0s", Live: true, Value: "3m0s", Set: true, By: "ops",
		Nodes: map[string]string{"n2": "2m0s", "n1": "3m0s", "n0": "1m0s"}}
	assert.Equal(t, "runtime.stall_timeout  3m0s  (set by ops)  nodes: n0=1m0s, n2=2m0s", k.line())
	k = tunableOut{Key: "runtime.poll_interval", Default: "1s", Nodes: map[string]string{"n1": "1s"}}
	assert.Equal(t, "runtime.poll_interval  1s  (default)  a node reads it at boot", k.line())
}
