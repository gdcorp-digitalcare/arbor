package arbor_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/auth/oidc/fakeissuer"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/telemetry"
)

// The outside issuer wired into the node (docs/2026-11-11-design-identity.md §11,
// ID5): --identity-issuer names the file, the boot checks it, the chain
// runs it after users and an added authenticator, and its tokens make
// participants.

// issuerBody is a served issuer's file after its issuer line: the first
// issuer's shape (§4.3) for two apps of one tenant.
const issuerBody = `algorithms: [ES256]
token_type: at+jwt
apps: [helpdesk, billing]
claims:
  tid: ` + arbortest.IssuerTenant + `
subject:
  kinds:
    "user:": member
    "agent:": agent
attributes:
  groups: groups
name: name
sign_in: https://id.example.test/t/` + arbortest.IssuerTenant + `/login
`

// helpdeskApp admits its customer and agent roles by groups: an opener
// in customers, a joiner in support-tier2 or support-leads.
const helpdeskApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: {} })
  .wake('chat')
  .participants(['customer', 'agent'])
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'desk: ' + m.body.text });
    }
  });

export default bundle({
  app: 'helpdesk',
  roots: [desk],
  session: { roles: { customer: { max: 1, principal: true }, agent: { max: 3 } }, exposed: [desk] },
});
`

const (
	adaSub = "user:95c9b1d2-3e4f-4a5b-8c6d-7e8f9a0b1c2d"
	bobSub = "user:0d1e2f3a-4b5c-4d6e-8f7a-9b0c1d2e3f4a"
	eveSub = "user:7a8b9c0d-1e2f-4a3b-8c4d-5e6f7a8b9c0d"
)

// outsideNode is a node trusting a served issuer, with the helpdesk app
// published and its role map admitting on groups.
func outsideNode(t *testing.T, opts ...arbortest.Option) (*arbortest.Node, *arbortest.Issuer, string) {
	t.Helper()
	iss := arbortest.ServeIssuer(t, issuerBody)
	n := arbortest.New(t, append([]arbortest.Option{arbortest.WithIssuer(iss)}, opts...)...)
	n.AwaitIssuer()
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(helpdeskApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"customer": {domain.AdmitAttr("groups", "customers")},
		"agent":    {domain.AdmitAttr("groups", "support-tier2"), domain.AdmitAttr("groups", "support-leads")},
	}})
	return n, iss, app
}

// outsideToken is a good token of the issuer's for subject at app now, in
// the groups given, named name ("" none).
func outsideToken(t *testing.T, n *arbortest.Node, iss *arbortest.Issuer, subject, app, name string, groups ...string) string {
	t.Helper()
	change := map[string]any{"tid": arbortest.IssuerTenant, "groups": groups}
	if name != "" {
		change["name"] = name
	}
	return iss.Token(t, iss.Claims(n.Clock.Now(), subject, app, change))
}

func TestOutsideCallersTakePartThroughTheIssuersTokens(t *testing.T) {
	n, iss, app := outsideNode(t)
	sessions := "/v1/apps/" + app + "/sessions/"

	// an outside caller opens through an ingress by a group
	ada := outsideToken(t, n, iss, adaSub, app, "Ada Lovelace", "customers")
	code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/latest/sessions", ada, map[string]any{})
	require.Less(t, code, 300, string(raw))
	sid := arbortest.JSONMap(t, raw)["session_id"].(string)
	require.NotEmpty(t, sid)

	// GET /v1/me describes the token
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", ada, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	me := arbortest.JSONMap(t, raw)
	assert.Equal(t, adaSub, me["subject"])
	assert.Equal(t, "member", me["audience"])
	assert.Equal(t, iss.URL, me["issuer"])
	assert.Equal(t, []any{app}, me["apps"])
	assert.Equal(t, "Ada Lovelace", me["name"])
	assert.Equal(t, map[string]any{"groups": []any{"customers"}}, me["attributes"])
	assert.ElementsMatch(t, []any{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}, me["scopes"], "the session scopes, capped")

	// a second outside caller joins a role by another group
	bob := outsideToken(t, n, iss, bobSub, app, "Bob", "support-leads")
	code, raw = arbortest.HTTP(t, n, http.MethodPost, sessions+sid+"/participants", bob, map[string]any{"role": "agent"})
	require.Equal(t, http.StatusCreated, code, string(raw))
	assert.Equal(t, "Bob", arbortest.JSONMap(t, raw)["participant"].(map[string]any)["name"], "the token's name on the row")

	// a caller lacking the group is refused the role
	eve := outsideToken(t, n, iss, eveSub, app, "Eve", "customers")
	code, raw = arbortest.HTTP(t, n, http.MethodPost, sessions+sid+"/participants", eve, map[string]any{"role": "agent"})
	assert.Equal(t, http.StatusForbidden, code, string(raw))
	assert.Equal(t, domain.CodeForbidden, arbortest.JSONMap(t, raw)["code"])

	// the participants list shows the names; ada reads her own subject and
	// not bob's (domain.Caller.SeesIdentityOf: another participant's identity
	// is the record's)
	code, raw = arbortest.HTTP(t, n, http.MethodGet, sessions+sid+"/participants", ada, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	subjects := map[string]string{}
	for _, p := range arbortest.JSONMap(t, raw)["participants"].([]any) {
		row := p.(map[string]any)
		name, _ := row["name"].(string)
		subject, _ := row["subject"].(string)
		subjects[name] = subject
	}
	assert.Equal(t, map[string]string{"Ada Lovelace": adaSub, "Bob": ""}, subjects)

	// the same caller's second token (a new jti, the same subject) is the
	// same participant
	code, raw = arbortest.HTTP(t, n, http.MethodGet, sessions+sid, ada, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	first := arbortest.JSONMap(t, raw)["session"].(map[string]any)["me"].(map[string]any)["participant"].(map[string]any)["id"]
	again := outsideToken(t, n, iss, adaSub, app, "Ada Lovelace", "customers")
	require.NotEqual(t, ada, again)
	code, raw = arbortest.HTTP(t, n, http.MethodGet, sessions+sid, again, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	assert.Equal(t, first, arbortest.JSONMap(t, raw)["session"].(map[string]any)["me"].(map[string]any)["participant"].(map[string]any)["id"])
	code, raw = arbortest.HTTP(t, n, http.MethodPost, sessions+sid+"/roots/desk/messages", again, map[string]any{"payload": map[string]any{"text": "hello"}})
	assert.Less(t, code, 300, string(raw))

	// a token for another app of the file's is 403 app_claim
	other := outsideToken(t, n, iss, adaSub, "billing", "Ada Lovelace", "customers")
	code, raw = arbortest.HTTP(t, n, http.MethodGet, sessions+sid, other, nil)
	assert.Equal(t, http.StatusForbidden, code, string(raw))
	assert.Contains(t, string(raw), "app_claim")

	// an operator route is 403 outside_identity
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/admin/apps", ada, nil)
	assert.Equal(t, http.StatusForbidden, code, string(raw))
	assert.Contains(t, string(raw), "outside_identity")

	// an expired token is 401
	n.Clock.Advance(20 * time.Minute)
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", ada, nil)
	assert.Equal(t, http.StatusUnauthorized, code, string(raw))
	assert.Equal(t, domain.CodeUnauthenticated, arbortest.JSONMap(t, raw)["code"])

	// the issuer down, a key the node has not cached: 503, retryable; the
	// node's own tokens are not affected
	iss.Fake.Rotate("ES256")
	iss.Fake.Down(true)
	n.Clock.Advance(2 * time.Minute) // past jwks_refetch
	fresh := outsideToken(t, n, iss, adaSub, app, "", "customers")
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", fresh, nil)
	assert.Equal(t, http.StatusServiceUnavailable, code, string(raw))
	assert.Equal(t, "unavailable.identity_issuer", arbortest.JSONMap(t, raw)["code"])
	assert.Equal(t, true, arbortest.JSONMap(t, raw)["retryable"])
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", n.Identity("ops", domain.AudienceEmployee).Token, nil)
	assert.Equal(t, http.StatusOK, code, string(raw))
}

// What the node says about its issuer: GET /v1/capabilities (the chain,
// the tiers, the issuer, its sign-in page) and the node's reflection (the
// key set's state after a good fetch and after a failed one).
func TestTheNodeSaysWhichIssuerItTrusts(t *testing.T) {
	n, iss, _ := outsideNode(t)
	code, raw := arbortest.HTTP(t, n, http.MethodGet, "/v1/capabilities", "", nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	a := arbortest.JSONMap(t, raw)["auth"].(map[string]any)
	assert.Equal(t, []any{"oidc", "jwt"}, a["chain"])
	assert.Equal(t, []any{"enterprise"}, a["tiers"])
	assert.Equal(t, iss.URL, a["issuer"])
	assert.Equal(t, map[string]any{"url": "https://id.example.test/t/" + arbortest.IssuerTenant + "/login"}, a["sign_in"])
	assert.NotContains(t, string(raw), "jwks", "no keys")

	booted := n.Clock.Now()
	st := n.App.Node.Reflection().Issuer
	require.NotNil(t, st)
	assert.Equal(t, domain.NodeIssuer{URL: iss.URL, KeysFetchedAt: booted}, *st, "fetched at boot")
	assert.Empty(t, n.App.Node.Reflection().Warnings)
	assert.Empty(t, healthWarnings(t, n))

	// the fleet listing carries it as the node wrote it
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/admin/nodes", n.Identity("ops", domain.AudienceEmployee).Token, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	nodes := arbortest.JSONMap(t, raw)["nodes"].([]any)
	require.Len(t, nodes, 1)
	assert.Equal(t, iss.URL, nodes[0].(map[string]any)["issuer"].(map[string]any)["url"])

	// a failed fetch: an unknown kid while the issuer is down
	iss.Fake.Rotate("ES256")
	iss.Fake.Down(true)
	n.Clock.Advance(2 * time.Minute)
	code, _ = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", outsideToken(t, n, iss, adaSub, "helpdesk", ""), nil)
	require.Equal(t, http.StatusServiceUnavailable, code)
	st = n.App.Node.Reflection().Issuer
	assert.Equal(t, booted, st.KeysFetchedAt, "the last good fetch stands")
	assert.Equal(t, "discovery: unreachable", st.LastFailure)
	assert.Equal(t, n.Clock.Now(), st.LastFailureAt, "when it failed")
	assert.NotContains(t, st.LastFailure, iss.Host)
	assertIssuerWarning(t, n, n.Clock.Now())

	// a good fetch again: the failure and its time are gone
	iss.Fake.Down(false)
	n.Clock.Advance(2 * time.Minute)
	code, _ = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", outsideToken(t, n, iss, adaSub, "helpdesk", ""), nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, domain.NodeIssuer{URL: iss.URL, KeysFetchedAt: n.Clock.Now()}, *n.App.Node.Reflection().Issuer)
	assert.Empty(t, n.App.Node.Reflection().Warnings, "gone with the next success, no restart")
	assert.Empty(t, healthWarnings(t, n))
}

// healthWarnings is /healthz's operator view's warnings.
func healthWarnings(t *testing.T, n *arbortest.Node) []domain.NodeWarning {
	t.Helper()
	code, raw := arbortest.HTTP(t, n, http.MethodGet, "/healthz", n.Identity("ops", domain.AudienceEmployee).Token, nil)
	require.Equal(t, http.StatusOK, code, string(raw))
	var body struct {
		Warnings []domain.NodeWarning `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(raw, &body), string(raw))
	return body.Warnings
}

// assertIssuerWarning asserts the reflection and /healthz both carry the
// issuer's warning alone, since the failed attempt at since.
func assertIssuerWarning(t *testing.T, n *arbortest.Node, since time.Time) {
	t.Helper()
	for where, ws := range map[string][]domain.NodeWarning{"reflection": n.App.Node.Reflection().Warnings, "healthz": healthWarnings(t, n)} {
		require.Len(t, ws, 1, where)
		assert.Equal(t, domain.WarningIdentityIssuer, ws[0].Code, where)
		assert.True(t, since.Equal(ws[0].Since), "%s: since the failed attempt: %v", where, ws[0].Since)
		assert.Contains(t, ws[0].Reason, "discovery: unreachable", where)
		assert.NotContains(t, ws[0].Reason, "127.0.0.1", where)
	}
}

// An issuer that was healthy and goes down later: the warning shows from
// the first failed attempt (a refetch past the key set's max-age, the
// cached key still verifying), with no restart.
func TestAnIssuerThatGoesDownLaterIsAWarningFromThen(t *testing.T) {
	iss := arbortest.ServeIssuer(t, issuerBody)
	iss.Fake.SetCacheControl("max-age=300")
	n := arbortest.New(t, arbortest.WithIssuer(iss))
	n.AwaitIssuer()
	assert.Empty(t, n.App.Node.Reflection().Warnings)
	assert.Empty(t, healthWarnings(t, n))

	iss.Fake.Down(true)
	n.Clock.Advance(6 * time.Minute) // past max-age and jwks_refetch
	code, raw := arbortest.HTTP(t, n, http.MethodGet, "/v1/me", outsideToken(t, n, iss, adaSub, "helpdesk", "", "customers"), nil)
	assert.Equal(t, http.StatusOK, code, "the cached key verifies while the refetch runs: %s", raw)
	n.AwaitIssuer()
	assertIssuerWarning(t, n, n.Clock.Now())
}

// No --identity-issuer: nothing about the node changes.
func TestNoIssuerChangesNothing(t *testing.T) {
	n := arbortest.New(t)
	code, raw := arbortest.HTTP(t, n, http.MethodGet, "/v1/capabilities", "", nil)
	require.Equal(t, http.StatusOK, code)
	a := arbortest.JSONMap(t, raw)["auth"].(map[string]any)
	assert.Equal(t, []any{"jwt"}, a["chain"])
	assert.Equal(t, []any{}, a["tiers"])
	assert.NotContains(t, a, "issuer")
	assert.NotContains(t, a, "sign_in")
	assert.Nil(t, n.App.Node.Reflection().Issuer)
	assert.Empty(t, n.App.Node.Reflection().Warnings)
}

// The boot refuses an issuer file it cannot read, parse or accept, each
// with req.invalid naming the key, and the path where the file is at
// fault.
func TestTheBootRefusesABadIssuerFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
		return p
	}
	good := "issuer: https://id.example.test/t/1\n" + issuerBody
	for _, tc := range []struct {
		name   string
		file   string
		cfg    func(*arbor.Config)
		field  string
		inPath bool
	}{
		{name: "a missing file", file: filepath.Join(dir, "absent.yaml"), field: "identity_issuer", inPath: true},
		{name: "a malformed file", file: write("malformed.yaml", "issuer: [\n"), field: "identity_issuer", inPath: true},
		{name: "an unknown key", file: write("unknown.yaml", good+"issuers: [x]\n"), field: "identity_issuer", inPath: true},
		{name: "service as a kind's audience", file: write("service.yaml", strings.Replace(good, `"agent:": agent`, `"agent:": service`, 1)), field: "subject.kinds", inPath: true},
		{name: "an outside audience among the operator audiences", file: write("operator.yaml", good),
			cfg: func(c *arbor.Config) { c.OperatorAudiences = []domain.Audience{domain.AudienceEmployee, "member"} }, field: "subject.kinds"},
		{name: "an outside audience given admin:read", file: write("scopes.yaml", good),
			cfg: func(c *arbor.Config) {
				c.AudienceScopes = map[domain.Audience][]string{"agent": {domain.ScopeSessionsRead, domain.ScopeAdminRead}}
			}, field: "subject.kinds"},
		{name: "sign_in not https", file: write("signin.yaml", strings.Replace(good, "sign_in: https://", "sign_in: http://", 1)), field: "sign_in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := arbor.Config{InMemory: true, NodeID: "n", Behavior: "echo", Secret: "s", IdentityIssuer: tc.file}
			if tc.cfg != nil {
				tc.cfg(&cfg)
			}
			a, err := arbor.New(context.Background(), cfg)
			if a != nil {
				_ = a.Stores.Close(context.Background())
			}
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "req.invalid: %v", err)
			var fields []string
			for _, d := range domain.As(err).Details {
				fields = append(fields, d.Field)
			}
			assert.Contains(t, fields, tc.field, "%v", err)
			if tc.inPath {
				assert.Contains(t, domain.As(err).Reason, tc.file, "the reason names the file")
			}
		})
	}
}

// The issuer unreachable at boot is a warning, never a refused boot: the
// node serves its own callers, and outside tokens are 503 until a fetch
// succeeds.
func TestAnUnreachableIssuerAtBootIsAWarning(t *testing.T) {
	iss := arbortest.ServeIssuer(t, issuerBody)
	iss.Fake.Down(true)
	n := arbortest.New(t, arbortest.WithIssuer(iss))
	n.AwaitIssuer()
	ws := n.App.Node.Reflection().Warnings
	require.Len(t, ws, 1)
	assert.Equal(t, domain.WarningIdentityIssuer, ws[0].Code)
	assert.NotContains(t, ws[0].Reason, iss.Host)
	assertIssuerWarning(t, n, n.Clock.Now())
	assert.Equal(t, "discovery: unreachable", n.App.Node.Reflection().Issuer.LastFailure)
	assert.True(t, n.App.Node.Reflection().Issuer.KeysFetchedAt.IsZero())

	code, raw := arbortest.HTTP(t, n, http.MethodGet, "/v1/me", outsideToken(t, n, iss, adaSub, "helpdesk", "", "customers"), nil)
	assert.Equal(t, http.StatusServiceUnavailable, code, string(raw))
	assert.Equal(t, "unavailable.identity_issuer", arbortest.JSONMap(t, raw)["code"])
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", n.Identity("ops", domain.AudienceEmployee).Token, nil)
	assert.Equal(t, http.StatusOK, code, string(raw))

	// the issuer comes back: the next fetch succeeds and the warning goes,
	// no restart
	iss.Fake.Down(false)
	n.Clock.Advance(2 * time.Minute) // past jwks_refetch
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", outsideToken(t, n, iss, adaSub, "helpdesk", "", "customers"), nil)
	assert.Equal(t, http.StatusOK, code, string(raw))
	assert.Empty(t, n.App.Node.Reflection().Warnings)
	assert.Empty(t, healthWarnings(t, n))
}

// The chain's order (§2.5, §4.4): users, an added authenticator, the
// outside issuer, then the rest as --auth gives them; the tiers they
// amount to.
func TestTheOutsideIssuerRunsAfterUsersAndAnAddedAuthenticator(t *testing.T) {
	iss := arbortest.ServeIssuer(t, issuerBody)
	n := arbortest.New(t, arbortest.WithIssuer(iss),
		arbortest.WithConfig(func(c *arbor.Config) { c.Auth = "users,local,jwt" }),
		arbortest.WithArborOptions(arbor.WithAuthenticator(auth.NewStatic(map[string]domain.Identity{"composer": {Subject: "c", Audience: "player"}}))))
	code, raw := arbortest.HTTP(t, n, http.MethodGet, "/v1/capabilities", "", nil)
	require.Equal(t, http.StatusOK, code)
	a := arbortest.JSONMap(t, raw)["auth"].(map[string]any)
	assert.Equal(t, []any{"users", "custom", "oidc", "local", "jwt"}, a["chain"])
	assert.Equal(t, []any{"local", "custom", "enterprise", "none"}, a["tiers"])
}

// Telemetry (§10): the counter arbor.auth.verify by the link and its
// outcome, nothing carrying a subject; a key set fetch is an
// arbor.auth.jwks span with the host and no path.
func TestAuthenticationIsCountedByLinkAndOutcome(t *testing.T) {
	n, iss, app := outsideNode(t)
	ok := outsideToken(t, n, iss, adaSub, app, "Ada Lovelace", "customers")
	code, _ := arbortest.HTTP(t, n, http.MethodGet, "/v1/me", ok, nil)
	require.Equal(t, http.StatusOK, code)
	expired := iss.Token(t, iss.Claims(n.Clock.Now().Add(-time.Hour), adaSub, app, map[string]any{"tid": arbortest.IssuerTenant}))
	code, _ = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", expired, nil)
	require.Equal(t, http.StatusUnauthorized, code)
	code, _ = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", n.Identity("ops", domain.AudienceEmployee).Token, nil)
	require.Equal(t, http.StatusOK, code)

	ms, err := n.App.Telemetry.Metrics(n.Ctx)
	require.NoError(t, err)
	got := map[string]float64{}
	for _, m := range ms {
		if m.Name != telemetry.MetricAuthVerify {
			continue
		}
		got[m.Attributes[string(telemetry.KeyAuthProvider)]+"/"+m.Attributes[string(telemetry.KeyAuthOutcome)]] += m.Value
		for k, v := range m.Attributes {
			assert.NotContains(t, v, "user:", "no subject on %s", k)
			assert.NotContains(t, v, "Ada", "no name on %s", k)
		}
		assert.ElementsMatch(t, []string{string(telemetry.KeyAuthProvider), string(telemetry.KeyAuthOutcome)}, keysOf(m.Attributes), "two dimensions alone")
	}
	assert.Equal(t, 1.0, got["oidc/ok"], "%v", got)
	assert.Equal(t, 1.0, got["oidc/expired"], "%v", got)
	assert.Equal(t, 1.0, got["jwt/ok"], "%v", got)
	assert.NotContains(t, got, "oidc/aside", "a link that steps aside is not counted")

	require.NoError(t, n.App.Telemetry.ForceFlush(n.Ctx))
	spans := n.App.Telemetry.Store().Spans(telemetry.Query{NamePrefix: telemetry.SpanAuthJWKS})
	require.NotEmpty(t, spans, "the boot's fetch")
	for _, s := range spans {
		assert.Equal(t, "127.0.0.1", s.Attr(telemetry.KeyServerAddress))
		assert.Equal(t, "ok", s.Attr(telemetry.KeyAuthOutcome))
		assert.Empty(t, s.Attr(telemetry.KeyURLPath))
		for k, v := range s.Attributes {
			assert.NotContains(t, v, arbortest.IssuerTenant, "no path on %s", k)
		}
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// slowCounter is the reference module whose name is read only once the
// issuer's boot fetch is held at its gate: so a boot refused by a later
// check (two modules of one name) is refused while that fetch is in
// flight, deterministically.
type slowCounter struct {
	*moduletest.Counter
	once    *sync.Once
	arrived <-chan struct{}
}

func (c slowCounter) Name() string {
	c.once.Do(func() {
		select {
		case <-c.arrived:
		case <-time.After(10 * time.Second):
		}
	})
	return c.Counter.Name()
}

// A boot that fails after the outside issuer is built closes its
// provider: the fetch the boot started, held at the issuer's gate, is
// cancelled, never left to outlive the refused node.
func TestABootRefusedAfterTheIssuerIsBuiltClosesIt(t *testing.T) {
	iss := arbortest.ServeIssuer(t, issuerBody)
	iss.Fake.Hold()
	slow := slowCounter{Counter: moduletest.NewCounter(), once: &sync.Once{}, arrived: iss.Fake.Arrived()}
	logs := &lineSignal{want: "could not be fetched", got: make(chan string, 4)}
	_, err := arbor.New(context.Background(), arbor.Config{InMemory: true, NodeID: "n", Behavior: "echo", Secret: "s",
		IdentityIssuer: iss.File, HTTPAllow: []string{iss.Host}, LogWriter: logs},
		arbor.WithModule(slow), arbor.WithModule(moduletest.NewCounter()))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "two modules of one name", "refused after the issuer was built")
	select {
	case <-iss.Fake.Abandoned():
	case <-time.After(20 * time.Second):
		t.Fatal("the boot's fetch outlived the refused boot")
	}
	// cancelled by Close, not ended by the client's own timeout
	select {
	case line := <-logs.got:
		assert.Contains(t, line, "context canceled", "the provider was closed: %s", line)
		assert.NotContains(t, line, "Timeout")
	case <-time.After(20 * time.Second):
		t.Fatal("the fetch's failure was not logged")
	}
}

// lineSignal is a log sink that sends each line holding want on got.
type lineSignal struct {
	mu   sync.Mutex
	want string
	buf  []byte
	got  chan string
}

func (l *lineSignal) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	for {
		i := strings.IndexByte(string(l.buf), '\n')
		if i < 0 {
			break
		}
		line := string(l.buf[:i])
		l.buf = l.buf[i+1:]
		if strings.Contains(line, l.want) {
			select {
			case l.got <- line:
			default:
			}
		}
	}
	return len(p), nil
}

// The boot does not wait on the issuer: with its first fetch held, the
// node is built and answers its own callers, an outside token is 503 at
// once, and once the fetch lands the same token is accepted, no restart.
func TestTheBootDoesNotWaitOnTheIssuer(t *testing.T) {
	iss := arbortest.ServeIssuer(t, issuerBody)
	release := iss.Fake.Hold()
	n := arbortest.New(t, arbortest.WithIssuer(iss))
	select {
	case <-iss.Fake.Arrived():
	case <-time.After(10 * time.Second):
		t.Fatal("the boot's fetch never reached the issuer")
	}
	code, raw := arbortest.HTTP(t, n, http.MethodGet, "/v1/me", n.Identity("ops", domain.AudienceEmployee).Token, nil)
	assert.Equal(t, http.StatusOK, code, string(raw))
	tok := outsideToken(t, n, iss, adaSub, "helpdesk", "Ada Lovelace", "customers")
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", tok, nil)
	assert.Equal(t, http.StatusServiceUnavailable, code, string(raw))
	assert.Equal(t, "unavailable.identity_issuer", arbortest.JSONMap(t, raw)["code"])
	assert.True(t, n.App.Node.Reflection().Issuer.KeysFetchedAt.IsZero(), "not yet fetched")
	select {
	case <-iss.Fake.Abandoned():
		t.Fatal("the boot waited on the issuer's fetch until it gave up")
	default:
	}
	assert.Empty(t, n.App.Node.Reflection().Warnings, "pending is not a failure")
	assert.Empty(t, healthWarnings(t, n), "pending is not a failure")

	release()
	n.AwaitIssuer()
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", tok, nil)
	assert.Equal(t, http.StatusOK, code, string(raw))
	assert.Equal(t, n.Clock.Now(), n.App.Node.Reflection().Issuer.KeysFetchedAt)
	assert.Equal(t, 1, iss.Fake.Fetches(fakeissuer.Keys), "the boot's one fetch, landed")
	assert.Empty(t, n.App.Node.Reflection().Warnings)
	assert.Empty(t, healthWarnings(t, n))
}
