package arbor_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	connmod "github.com/loaapp/arbor/module/connections"
	"github.com/loaapp/arbor/module/connections/fakeprovider"
)

// The connections flow end to end (docs/2026-11-10-design-connections.md §9 N2), on
// the in-memory stores and on SQLite: a node whose connections module
// reaches the in-process fake provider, a recipe for it with its client
// secret a record of the plane, an app that declares a person's Jira, the
// app's GitHub and a tenant's directory.

const e2eClientSecret = "fake-CLIENT-secret-e2e"

const e2eApp = `import { agent, bundle } from '@arbor/sdk';
const front = agent('front', { instructions: 'Help.' }).wake('chat');
export default bundle({ app: 'support', roots: [front],
  session: { exposed: [front], roles: { user: { max: 4, principal: true }, admin: { max: 2 } }, partition: { by: 'tenant', from: 'identity.partition' } },
  inputs: { tenant: 'string' },
  uses: { connections: {
    jira: { provider: 'fakejira', scopes: ['read:jira-work', 'offline_access'] },
    repo: { provider: 'fakejira', scopes: ['read:jira-work'], as: 'app' },
    team: { provider: 'fakejira', as: 'partition', role: 'admin' },
  } } });
`

// nodeClock is the node's clock, read once the node is built: the fake's
// expiries are the node's injected time.
type nodeClock struct{ n **arbortest.Node }

func (c nodeClock) Now() time.Time { return (*c.n).Clock.Now() }

type connE2E struct {
	n      *arbortest.Node
	fake   *fakeprovider.Provider
	bodies []string // every route body answered, for the never-a-secret check
}

// the stores the flow is proven on
var e2eStores = map[string]func(t *testing.T) []arbortest.Option{
	"memory": func(*testing.T) []arbortest.Option { return nil },
	"sqlite": func(*testing.T) []arbortest.Option { return []arbortest.Option{arbortest.WithSQLite()} },
}

func newE2E(t *testing.T, stores func(t *testing.T) []arbortest.Option, extra ...arbortest.Option) *connE2E {
	t.Helper()
	var n *arbortest.Node
	fake := fakeprovider.New(nodeClock{&n}, "client-e2e", e2eClientSecret)
	opts := append(append(stores(t), extra...), arbortest.WithConfig(func(c *arbor.Config) { c.PublicURL = "https://node.example" }),
		arbortest.WithArborOptions(arbor.WithConnectionsTransport(fake.Transport())))
	n = arbortest.New(t, opts...)
	e := &connE2E{n: n, fake: fake}
	_, err := n.App.SecretPlane.Put(n.Ctx, domain.EnvScope(), "fakejira_client", e2eClientSecret, "test")
	require.NoError(t, err)
	require.NoError(t, n.App.Stores.Catalog.PutConnectionRecipe(n.Ctx, fake.Recipe("fakejira", "secret:fakejira_client")))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(e2eApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"user": {domain.AdmitAudience(domain.AudienceCustomer)}, "admin": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	return e
}

func (e *connE2E) call(t *testing.T, tok, method, path string, body any) (int, map[string]any) {
	t.Helper()
	code, raw := arbortest.HTTP(t, e.n, method, path, tok, body)
	e.bodies = append(e.bodies, string(raw))
	if len(raw) == 0 || raw[0] != '{' {
		return code, map[string]any{"_text": string(raw)}
	}
	return code, arbortest.JSONMap(t, raw)
}

// callback is the browser coming back from the provider to the node: the
// redirect's query, on the node's own server. It does not follow the
// node's redirect onward.
func (e *connE2E) callback(t *testing.T, back string) (*http.Response, string) {
	t.Helper()
	u, err := url.Parse(back)
	require.NoError(t, err)
	require.Equal(t, "/v1/connections/callback", u.Path)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(e.n.URL() + "/v1/connections/callback?" + u.RawQuery)
	require.NoError(t, err)
	defer resp.Body.Close()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		k, rerr := resp.Body.Read(buf)
		b.Write(buf[:k])
		if rerr != nil {
			break
		}
	}
	e.bodies = append(e.bodies, b.String())
	return resp, b.String()
}

// authorize asks the node for an authorize URL as tok and consents at the
// fake as subject: the provider's redirect back.
func (e *connE2E) authorize(t *testing.T, tok, name string, body map[string]any, subject string) string {
	t.Helper()
	code, a := e.call(t, tok, http.MethodPost, "/v1/apps/support/connections/"+name+"/authorize", body)
	require.Equal(t, http.StatusOK, code, "%v", a)
	back, err := e.fake.Consent(a["url"].(string), subject)
	require.NoError(t, err)
	return back
}

func (e *connE2E) connect(t *testing.T, tok, name string, body map[string]any, subject string) {
	t.Helper()
	resp, text := e.callback(t, e.authorize(t, tok, name, body, subject))
	require.Contains(t, []int{http.StatusOK, http.StatusFound}, resp.StatusCode, text)
}

func (e *connE2E) record(t *testing.T, scope domain.ScopeKey, name string) connmod.Token {
	t.Helper()
	raw, _, err := e.n.App.SecretPlane.Value(e.n.Ctx, scope, name)
	require.NoError(t, err)
	var tok connmod.Token
	require.NoError(t, json.Unmarshal([]byte(raw), &tok))
	return tok
}

// assertNoSecrets: no route answered a token, a code, a verifier or the
// client secret.
func (e *connE2E) assertNoSecrets(t *testing.T) {
	t.Helper()
	for _, b := range e.bodies {
		for _, marker := range []string{"fake-access", "fake-refresh", "fake-code", e2eClientSecret, "code_verifier"} {
			assert.NotContains(t, b, marker)
		}
	}
}

// open opens a session of the first member's tenant (the partition is
// their token's claim) as that member, and seats the others in their roles.
type seat struct {
	who  arbortest.Caller
	role string
}

func (e *connE2E) open(t *testing.T, members ...seat) string {
	t.Helper()
	sid := e.n.OpenAs(members[0].who, "support", nil).Session.ID
	for _, m := range members[1:] {
		code, body := e.call(t, m.who.Token, http.MethodPost, "/v1/apps/support/sessions/"+sid+"/participants", map[string]any{"role": m.role})
		require.Equal(t, http.StatusCreated, code, "%s joins as %s: %v", m.who.Subject, m.role, body)
	}
	return sid
}

func connStatusOf(t *testing.T, body map[string]any, name string) map[string]any {
	t.Helper()
	for _, c := range body["connections"].([]any) {
		if m := c.(map[string]any); m["name"] == name {
			return m
		}
	}
	t.Fatalf("no connection %s in %v", name, body)
	return nil
}

// Two people in one session each authorize their own Jira: the URL, the
// provider's consent, the callback (302 to return_to), each one's record
// at their own scope of the plane and their own status; neither sees the
// other's. Then one revokes hers.
func TestConnectionsPeopleConnectTheirOwn(t *testing.T) {
	for name, stores := range e2eStores {
		t.Run(name, func(t *testing.T) {
			e := newE2E(t, stores)
			alice := e.n.IdentityIn("acme", "cust-alice", domain.AudienceCustomer)
			bob := e.n.IdentityIn("acme", "cust-bob", domain.AudienceCustomer)
			sid := e.open(t, seat{alice, "user"}, seat{bob, "user"})

			code, list := e.call(t, alice.Token, http.MethodGet, "/v1/apps/support/connections", nil)
			require.Equal(t, http.StatusOK, code, "%v", list)
			assert.Equal(t, false, connStatusOf(t, list, "jira")["connected"], "not yet")

			back := e.authorize(t, alice.Token, "jira", map[string]any{"session": sid, "return_to": "https://app.example/done"}, "alice@jira")
			resp, _ := e.callback(t, back)
			assert.Equal(t, http.StatusFound, resp.StatusCode)
			assert.Equal(t, "https://app.example/done", resp.Header.Get("Location"))
			e.connect(t, bob.Token, "jira", map[string]any{"session": sid}, "bob@jira")

			a := e.record(t, domain.ParticipantScope("support", "cust-alice"), "jira")
			b := e.record(t, domain.ParticipantScope("support", "cust-bob"), "jira")
			assert.Equal(t, "alice@jira", e.fake.SubjectOf(a.Access), "alice's record is alice's token")
			assert.Equal(t, "bob@jira", e.fake.SubjectOf(b.Access))
			assert.NotEqual(t, a.Access, b.Access)

			code, list = e.call(t, alice.Token, http.MethodGet, "/v1/apps/support/connections", nil)
			require.Equal(t, http.StatusOK, code)
			jira := connStatusOf(t, list, "jira")
			assert.Equal(t, true, jira["connected"])
			assert.Equal(t, []any{"read:jira-work", "offline_access"}, jira["scopes"])
			assert.NotEmpty(t, jira["expires_at"])
			assert.NotEmpty(t, jira["obtained_at"])

			code, rev := e.call(t, alice.Token, http.MethodDelete, "/v1/apps/support/connections/jira", nil)
			require.Equal(t, http.StatusOK, code, "%v", rev)
			assert.Equal(t, true, rev["at_provider"])
			assert.Contains(t, e.fake.Revoked(), a.Refresh)
			_, _, err := e.n.App.SecretPlane.Value(e.n.Ctx, domain.ParticipantScope("support", "cust-alice"), "jira")
			assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound), "alice's record is gone")
			assert.Equal(t, b.Access, e.record(t, domain.ParticipantScope("support", "cust-bob"), "jira").Access, "bob's stays")
			_, list = e.call(t, alice.Token, http.MethodGet, "/v1/apps/support/connections", nil)
			assert.Equal(t, false, connStatusOf(t, list, "jira")["connected"])
			_, list = e.call(t, bob.Token, http.MethodGet, "/v1/apps/support/connections", nil)
			assert.Equal(t, true, connStatusOf(t, list, "jira")["connected"])
			e.assertNoSecrets(t)
		})
	}
}

// The app's connection is an admin's: authorized with holder app, its
// record at the app's scope; a participant may not. A tenant's is the
// session's partition's, by a member of the declared role.
func TestConnectionsTheAppsAndAPartitions(t *testing.T) {
	for name, stores := range e2eStores {
		t.Run(name, func(t *testing.T) {
			e := newE2E(t, stores)
			ops := e.n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminWrite, domain.ScopeAdminRead, domain.ScopeSessionsWrite, domain.ScopeSessionsRead)
			alice := e.n.Identity("cust-alice", domain.AudienceCustomer)
			code, refused := e.call(t, alice.Token, http.MethodPost, "/v1/apps/support/connections/repo/authorize", map[string]any{})
			assert.Equal(t, http.StatusForbidden, code, "%v", refused)

			resp, text := e.callback(t, e.authorize(t, ops.Token, "repo", map[string]any{"holder": "app"}, "the-app"))
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Contains(t, text, "connected repo")
			app := e.record(t, domain.AppScope("support"), "repo")
			assert.Equal(t, "the-app", e.fake.SubjectOf(app.Access))
			code, list := e.call(t, ops.Token, http.MethodGet, "/v1/apps/support/connections?holder=app", nil)
			require.Equal(t, http.StatusOK, code, "%v", list)
			assert.Equal(t, true, connStatusOf(t, list, "repo")["connected"])

			// the tenant's: alice is a user, carol the tenant's admin
			alice = e.n.IdentityIn("acme", "cust-alice", domain.AudienceCustomer)
			carol := e.n.IdentityIn("acme", "cust-carol", domain.AudienceCustomer)
			sid := e.open(t, seat{alice, "user"}, seat{carol, "admin"})
			code, refused = e.call(t, alice.Token, http.MethodPost, "/v1/apps/support/connections/team/authorize", map[string]any{"session": sid})
			assert.Equal(t, http.StatusForbidden, code, "a user is not the tenant's admin: %v", refused)
			e.connect(t, carol.Token, "team", map[string]any{"session": sid}, "acme-directory")
			tenant := e.record(t, domain.PartitionScope("support", "acme"), "team")
			assert.Equal(t, "acme-directory", e.fake.SubjectOf(tenant.Access))
			e.assertNoSecrets(t)
		})
	}
}

// Refresh under the lease: two nodes' modules on one store and one plane
// refresh a record about to expire once between them, and each caller is
// answered a live token.
func TestConnectionsTwoNodesRefreshOnce(t *testing.T) {
	for name, stores := range e2eStores {
		t.Run(name, func(t *testing.T) {
			e := newE2E(t, stores)
			e.fake.TokenTTL = 2 * time.Minute
			alice := e.n.Identity("cust-alice", domain.AudienceCustomer)
			e.connect(t, alice.Token, "jira", map[string]any{}, "alice@jira")
			_, list := e.call(t, alice.Token, http.MethodGet, "/v1/apps/support/connections", nil)
			before := connStatusOf(t, list, "jira")
			assert.Equal(t, true, before["refresh"])
			second, err := connmod.New(connmod.Deps{Store: e.n.App.Connections.Store(), Clock: e.n.Clock, Secrets: e.n.App.SecretPlane,
				Recipes: e.n.App.Stores.Catalog, Cipher: e.n.App.Cipher, Entropy: strings.NewReader(strings.Repeat("x", 1024)),
				PublicURL: "https://node.example", Node: "node-two", Transport: e.fake.Transport(),
				Resolve: func(ctx context.Context, in domain.SecretContext, ref string) (string, error) {
					return e.n.App.Secrets.ResolveIn(ctx, in, strings.TrimPrefix(ref, "secret:"))
				}})
			require.NoError(t, err)
			e.n.Clock.Advance(90 * time.Second)
			h := connmod.ParticipantHolder("support", "cust-alice")
			nodes := []*connmod.Module{e.n.App.Connections, second, e.n.App.Connections, second}
			toks := make([]connmod.Token, len(nodes))
			errs := make([]error, len(nodes))
			var wg sync.WaitGroup
			for i, m := range nodes {
				wg.Add(1)
				go func() {
					defer wg.Done()
					toks[i], errs[i] = m.Refresh(e.n.Ctx, h, "jira")
				}()
			}
			wg.Wait()
			for i := range nodes {
				require.NoError(t, errs[i])
				assert.True(t, e.fake.Live(toks[i].Access), "every caller holds a live token")
			}
			assert.Equal(t, 1, e.fake.Calls(fakeprovider.Refresh), "one node refreshed")
			rec, err := e.n.App.SecretPlane.Get(e.n.Ctx, h.Scope(), "jira")
			require.NoError(t, err)
			assert.Equal(t, 2, rec.Version, "the record rotated once")
			_, list = e.call(t, alice.Token, http.MethodGet, "/v1/apps/support/connections", nil)
			after := connStatusOf(t, list, "jira")
			assert.NotEqual(t, before["obtained_at"], after["obtained_at"], "obtained_at moved: %v → %v", before, after)
			assert.Equal(t, true, after["refresh"])
		})
	}
}

// The callback's refusals: an unknown or expired state is 404 with the
// API's envelope; a provider's refusal is 502 with its words, never the
// code; and nothing is stored.
func TestConnectionsCallbackRefusals(t *testing.T) {
	for name, stores := range e2eStores {
		t.Run(name, func(t *testing.T) {
			e := newE2E(t, stores)
			alice := e.n.Identity("cust-alice", domain.AudienceCustomer)

			resp, text := e.callback(t, "https://node.example/v1/connections/callback?code=fake-code-x&state=never")
			assert.Equal(t, http.StatusNotFound, resp.StatusCode)
			assert.Contains(t, text, `"code":"not_found.connection_state"`)

			back := e.authorize(t, alice.Token, "jira", map[string]any{}, "alice@jira")
			e.n.Clock.Advance(11 * time.Minute)
			resp, text = e.callback(t, back)
			assert.Equal(t, http.StatusNotFound, resp.StatusCode, "expired: %s", text)

			e.fake.Fail(fakeprovider.Token, fakeprovider.Failure{Status: 400, Error: "invalid_grant", Description: "the authorization was withdrawn"})
			back = e.authorize(t, alice.Token, "jira", map[string]any{}, "alice@jira")
			resp, text = e.callback(t, back)
			assert.Equal(t, http.StatusBadGateway, resp.StatusCode)
			assert.Contains(t, text, `"code":"unavailable.connection_provider"`)
			assert.Contains(t, text, "the authorization was withdrawn")
			code := mustQueryOf(t, back).Get("code")
			assert.NotContains(t, text, code)
			_, _, err := e.n.App.SecretPlane.Value(e.n.Ctx, domain.ParticipantScope("support", "cust-alice"), "jira")
			assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound), "nothing stored")
			e.assertNoSecrets(t)
		})
	}
}

// A node with no public URL refuses to start a flow, saying why.
func TestConnectionsNeedAPublicURL(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(connectedApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: userRoles()})
	r, err := n.App.Stores.Catalog.GetConnectionRecipe(n.Ctx, "atlassian")
	require.NoError(t, err)
	r.ClientID = "c"
	require.NoError(t, n.App.Stores.Catalog.PutConnectionRecipe(n.Ctx, r))
	alice := n.Identity("cust-alice", domain.AudienceCustomer)
	code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/support/connections/jira/authorize", alice.Token, map[string]any{})
	assert.Equal(t, http.StatusServiceUnavailable, code)
	body := arbortest.JSONMap(t, raw)
	assert.Equal(t, connmod.CodePublicURL, body["code"])
	assert.Contains(t, body["reason"], "--public-url")
}

// A participant's erase removes their record and their status, nobody
// else's.
func TestConnectionsAParticipantsEraseRemovesThem(t *testing.T) {
	for name, stores := range e2eStores {
		t.Run(name, func(t *testing.T) {
			e := newE2E(t, stores)
			alice := e.n.Identity("cust-alice", domain.AudienceCustomer)
			bob := e.n.Identity("cust-bob", domain.AudienceCustomer)
			e.connect(t, alice.Token, "jira", map[string]any{}, "alice@jira")
			e.connect(t, bob.Token, "jira", map[string]any{}, "bob@jira")
			ops := e.n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
			code, body := e.call(t, ops.Token, http.MethodDelete, "/v1/admin/apps/support/participants/cust-alice/data", nil)
			require.Equal(t, http.StatusOK, code, "%v", body)
			_, _, err := e.n.App.SecretPlane.Value(e.n.Ctx, domain.ParticipantScope("support", "cust-alice"), "jira")
			assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound), "her record is gone")
			_, list := e.call(t, alice.Token, http.MethodGet, "/v1/apps/support/connections", nil)
			assert.Equal(t, false, connStatusOf(t, list, "jira")["connected"], "and her status")
			_, list = e.call(t, bob.Token, http.MethodGet, "/v1/apps/support/connections", nil)
			assert.Equal(t, true, connStatusOf(t, list, "jira")["connected"], "bob's stay")
		})
	}
}

func mustQueryOf(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u.Query()
}

// A recipe's client secret reads a process variable only when the node
// lists it: one that got past the write (stored directly) naming an
// unlisted or a reserved variable is refused at the exchange, before the
// process is asked, and nobody is connected; the listed one connects.
func TestConnectionsTheClientSecretReadsOnlyTheVariablesTheNodeLists(t *testing.T) {
	env := &processEnv{vars: map[string]string{"LISTED_KEY": e2eClientSecret, "UNLISTED_KEY": "unlisted-value", "ARBOR_SECRET": "token-secret", "AWS_SECRET_ACCESS_KEY": "aws-value"}}
	e := newE2E(t, e2eStores["memory"], arbortest.WithArborOptions(arbor.WithEnvLookup(env.lookup)), arbortest.WithConfig(func(c *arbor.Config) { c.EnvRefs = "LISTED_KEY" }))
	alice := e.n.IdentityIn("acme", "cust-alice", domain.AudienceCustomer)
	sid := e.open(t, seat{alice, "user"})
	put := func(secret string) {
		require.NoError(t, e.n.App.Stores.Catalog.PutConnectionRecipe(e.n.Ctx, e.fake.Recipe("fakejira", secret)))
	}

	for _, ref := range []string{"${UNLISTED_KEY}", "${ARBOR_SECRET}", "secret:ARBOR_SECRET", "secret:AWS_SECRET_ACCESS_KEY", "secret:UNLISTED_KEY"} {
		put(ref)
		env.reads = nil
		resp, _ := e.callback(t, e.authorize(t, alice.Token, "jira", map[string]any{"session": sid}, "alice@jira"))
		assert.GreaterOrEqual(t, resp.StatusCode, 400, "%s: the exchange is refused", ref)
		assert.Empty(t, env.reads, "%s read the process environment", ref)
		_, list := e.call(t, alice.Token, http.MethodGet, "/v1/apps/support/connections", nil)
		assert.Equal(t, false, connStatusOf(t, list, "jira")["connected"], ref)
	}
	put("${LISTED_KEY}")
	e.connect(t, alice.Token, "jira", map[string]any{"session": sid}, "alice@jira")
	require.NotEmpty(t, env.reads)
	for _, r := range env.reads {
		assert.Equal(t, "LISTED_KEY", r)
	}
	e.assertNoSecrets(t)
}
