package connections_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections"
	"github.com/loaapp/arbor/module/connections/fakeprovider"
	connmem "github.com/loaapp/arbor/module/connections/store/memory"
	"github.com/loaapp/arbor/secrets"
	secmem "github.com/loaapp/arbor/secrets/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

const clientSecret = "fake-CLIENT-secret-77"

var jiraDecl = domain.ConnectionDecl{Provider: "jira", Scopes: []string{"read:jira-work", "offline_access"}}

// flowFixture is a module over the fake provider: its recipe "jira" put,
// its client secret a record of the environment's scope of the plane.
type flowFixture struct {
	*fixture
	fake *fakeprovider.Provider
	errs []string // every error the flow answered, for the never-a-token check
}

func newFlow(t *testing.T, edit ...func(*connections.Deps, *fakeprovider.Provider)) *flowFixture {
	t.Helper()
	clock := memory.NewClock(t0)
	fake := fakeprovider.New(clock, "client-1", clientSecret)
	f := &flowFixture{fake: fake}
	f.fixture = newFixture(t, func(d *connections.Deps) {
		d.Clock = clock
		d.Transport = fake.Transport()
		d.Resolve = func(ctx context.Context, in domain.SecretContext, ref string) (string, error) {
			v, _, err := d.Secrets.Value(ctx, domain.EnvScope(), strings.TrimPrefix(ref, "secret:"))
			return v, err
		}
		for _, e := range edit {
			e(d, fake)
		}
	})
	f.clock = clock
	_, err := f.plane.Put(context.Background(), domain.EnvScope(), "jira_client", clientSecret, "test")
	require.NoError(t, err)
	require.NoError(t, f.recipes.PutConnectionRecipe(context.Background(), fake.Recipe("jira", "secret:jira_client")))
	return f
}

func (f *flowFixture) note(err error) error {
	if err != nil {
		f.errs = append(f.errs, err.Error())
	}
	return err
}

// connect runs the whole flow for h: authorize, the person's consent at the
// provider, the callback the redirect carries.
func (f *flowFixture) connect(t *testing.T, h connections.Holder, subject string) connections.Connected {
	t.Helper()
	ctx := context.Background()
	a, err := f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: h, Name: "jira", Decl: jiraDecl, Session: "s1", ReturnTo: "https://app.example/done"})
	require.NoError(t, f.note(err))
	back, err := f.fake.Consent(a.URL, subject)
	require.NoError(t, err)
	q := mustQuery(t, back)
	c, err := f.m.Callback(ctx, connections.CallbackCmd{Code: q.Get("code"), State: q.Get("state")})
	require.NoError(t, f.note(err))
	return c
}

func mustQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u.Query()
}

func (f *flowFixture) token(t *testing.T, h connections.Holder) connections.Token {
	t.Helper()
	raw, _, err := f.plane.Value(context.Background(), h.Scope(), "jira")
	require.NoError(t, err)
	var tok connections.Token
	require.NoError(t, json.Unmarshal([]byte(raw), &tok))
	return tok
}

// assertNoSecrets: no error the flow answered carries a token, a code or
// the client secret.
func (f *flowFixture) assertNoSecrets(t *testing.T) {
	t.Helper()
	for _, e := range f.errs {
		for _, marker := range []string{"fake-access", "fake-refresh", "fake-code", clientSecret} {
			assert.NotContains(t, e, marker)
		}
	}
}

var alice = connections.ParticipantHolder("support", "okta|alice")

// Authorize answers the provider's URL: the client, the callback under the
// public URL, the scopes, the state and a S256 challenge, the recipe's own
// parameters; the state is kept by its digest, for ten minutes.
func TestAuthorizeAnswersTheProvidersURL(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	r, err := f.recipes.GetConnectionRecipe(ctx, "jira")
	require.NoError(t, err)
	r.AuthorizeParams = map[string]string{"audience": "api.example", "prompt": "consent"}
	require.NoError(t, f.recipes.PutConnectionRecipe(ctx, r))

	a, err := f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: jiraDecl, Session: "s1"})
	require.NoError(t, err)
	assert.True(t, a.ExpiresAt.Equal(t0.Add(10*time.Minute)))
	assert.True(t, strings.HasPrefix(a.URL, fakeprovider.Base+"/authorize?"))
	q := mustQuery(t, a.URL)
	assert.Equal(t, "code", q.Get("response_type"))
	assert.Equal(t, "client-1", q.Get("client_id"))
	assert.Equal(t, "https://node.example/v1/connections/callback", q.Get("redirect_uri"))
	assert.Equal(t, "read:jira-work offline_access", q.Get("scope"))
	assert.Equal(t, a.State, q.Get("state"))
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	assert.Len(t, q.Get("code_challenge"), 43)
	assert.Equal(t, "api.example", q.Get("audience"))
	assert.NotContains(t, a.URL, clientSecret)

	_, err = f.store.TakeState(ctx, a.State, t0)
	assert.True(t, domain.HasCode(err, connections.CodeStateNotFound), "the state is never stored as itself")
	st, err := f.store.TakeState(ctx, connections.StateID(a.State), t0)
	require.NoError(t, err)
	assert.Equal(t, alice, st.Holder)
	assert.Equal(t, "jira", st.Provider)
}

// The PKCE verifier is sealed by the node's cipher: on an encrypted node
// the stored state holds no verifier in clear, and the flow still
// completes (the provider checks the verifier against the challenge).
func TestTheVerifierIsSealed(t *testing.T) {
	f := newFlow(t, func(d *connections.Deps, _ *fakeprovider.Provider) {
		c, err := secrets.NewEnvelopeCipher(secmem.New(), make([]byte, secrets.RootKeyBytes), d.Clock)
		require.NoError(t, err)
		d.Cipher = c
	})
	ctx := context.Background()
	a, err := f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: jiraDecl})
	require.NoError(t, err)
	// the counter's draws: the state is bytes 1..32, the verifier 33..64
	b := make([]byte, 32)
	for i := range b {
		b[i] = byte(33 + i)
	}
	verifier := base64.RawURLEncoding.EncodeToString(b)
	st, err := f.store.TakeState(ctx, connections.StateID(a.State), t0)
	require.NoError(t, err)
	assert.NotContains(t, string(st.Verifier.Data), verifier)
	require.NoError(t, f.store.PutState(ctx, st))
	back, err := f.fake.Consent(a.URL, "alice")
	require.NoError(t, err)
	q := mustQuery(t, back)
	_, err = f.m.Callback(ctx, connections.CallbackCmd{Code: q.Get("code"), State: q.Get("state")})
	require.NoError(t, err, "the sealed verifier opens for the exchange")
}

// The callback: the code exchanged with the verifier, the token record at
// the holder's scope of the plane, the status beside it; the state taken.
func TestTheCallbackStoresTheTokenAtTheHoldersScope(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	c := f.connect(t, alice, "alice")
	assert.Equal(t, alice, c.Holder)
	assert.Equal(t, "jira", c.Name)
	assert.Equal(t, "s1", c.Session)
	assert.Equal(t, "https://app.example/done", c.ReturnTo)
	assert.Equal(t, 1, f.fake.Calls(fakeprovider.Token))

	tok := f.token(t, alice)
	assert.True(t, f.fake.Live(tok.Access), "the provider's token")
	assert.Equal(t, "alice", f.fake.SubjectOf(tok.Access))
	assert.NotEmpty(t, tok.Refresh)
	assert.True(t, tok.ExpiresAt.Equal(t0.Add(time.Hour)))
	assert.True(t, tok.ObtainedAt.Equal(t0))
	assert.Equal(t, []string{"read:jira-work", "offline_access"}, tok.Scopes)
	rec, err := f.plane.Get(ctx, alice.Scope(), "jira")
	require.NoError(t, err)
	assert.Equal(t, 1, rec.Version, "put the first time")

	st, err := f.store.GetStatus(ctx, alice, "jira")
	require.NoError(t, err)
	assert.Equal(t, "jira", st.Provider)
	assert.True(t, st.ExpiresAt.Equal(t0.Add(time.Hour)))
	assert.True(t, st.Refreshable)
	assert.False(t, st.Expired)

	// a second authorization rotates the record
	f.connect(t, alice, "alice")
	rec, err = f.plane.Get(ctx, alice.Scope(), "jira")
	require.NoError(t, err)
	assert.Equal(t, 2, rec.Version, "rotated after")
	assert.Equal(t, 1, rec.PreviousVersion, "the old token readable for the grace")
	f.assertNoSecrets(t)
}

// Each holder's record is its own: two people, the app, a partition.
func TestEachHoldersRecordIsSeparate(t *testing.T) {
	f := newFlow(t)
	bob := connections.ParticipantHolder("support", "okta|bob")
	app := connections.AppHolder("support")
	acme := connections.PartitionHolder("support", "acme")
	for h, who := range map[connections.Holder]string{alice: "alice", bob: "bob", app: "admin", acme: "acme-admin"} {
		f.connect(t, h, who)
	}
	seen := map[string]bool{}
	for h, who := range map[connections.Holder]string{alice: "alice", bob: "bob", app: "admin", acme: "acme-admin"} {
		tok := f.token(t, h)
		assert.Equal(t, who, f.fake.SubjectOf(tok.Access), "%v", h)
		assert.False(t, seen[tok.Access], "a token of its own")
		seen[tok.Access] = true
	}
}

// A state is used once and lives ten minutes: a second callback, an
// unknown state and a late one are not_found.connection_state.
func TestAStateIsUsedOnceAndExpires(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	a, err := f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: jiraDecl})
	require.NoError(t, err)
	back, err := f.fake.Consent(a.URL, "alice")
	require.NoError(t, err)
	q := mustQuery(t, back)
	_, err = f.m.Callback(ctx, connections.CallbackCmd{Code: q.Get("code"), State: q.Get("state")})
	require.NoError(t, err)
	_, err = f.m.Callback(ctx, connections.CallbackCmd{Code: q.Get("code"), State: q.Get("state")})
	assert.True(t, domain.HasCode(f.note(err), connections.CodeStateNotFound), "%v", err)
	_, err = f.m.Callback(ctx, connections.CallbackCmd{Code: "x", State: "never-minted"})
	assert.True(t, domain.HasCode(f.note(err), connections.CodeStateNotFound), "%v", err)

	late, err := f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: jiraDecl})
	require.NoError(t, err)
	back, err = f.fake.Consent(late.URL, "alice")
	require.NoError(t, err)
	q = mustQuery(t, back)
	f.clock.Advance(10 * time.Minute)
	_, err = f.m.Callback(ctx, connections.CallbackCmd{Code: q.Get("code"), State: q.Get("state")})
	assert.True(t, domain.HasCode(f.note(err), connections.CodeStateNotFound), "%v", err)
	assert.Equal(t, 1, f.fake.Calls(fakeprovider.Token), "no exchange for a dead state")
	f.assertNoSecrets(t)
}

// A provider's refusal is CodeProvider with its words, never the code: at
// the token endpoint, or redirected from the authorize endpoint; nothing is
// stored.
func TestAProviderRefusalSaysWhyAndStoresNothing(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	f.fake.Fail(fakeprovider.Token, fakeprovider.Failure{Status: 400, Error: "invalid_grant", Description: "the code fake-code-1 was revoked"})
	a, err := f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: jiraDecl})
	require.NoError(t, err)
	back, err := f.fake.Consent(a.URL, "alice")
	require.NoError(t, err)
	q := mustQuery(t, back)
	_, err = f.m.Callback(ctx, connections.CallbackCmd{Code: q.Get("code"), State: q.Get("state")})
	require.True(t, domain.HasCode(f.note(err), connections.CodeProvider), "%v", err)
	assert.Contains(t, err.Error(), "invalid_grant")
	assert.Contains(t, err.Error(), "was revoked")
	assert.NotContains(t, err.Error(), q.Get("code"), "the provider's words, never the code")
	_, _, verr := f.plane.Value(ctx, alice.Scope(), "jira")
	assert.True(t, domain.HasCode(verr, domain.CodeSecretNotFound), "no record")
	_, serr := f.store.GetStatus(ctx, alice, "jira")
	assert.True(t, domain.HasCode(serr, connections.CodeStatusNotFound), "no status")

	f.fake.Heal(fakeprovider.Token)
	f.fake.Fail(fakeprovider.Authorize, fakeprovider.Failure{Error: "access_denied", Description: "the person said no"})
	a, err = f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: jiraDecl})
	require.NoError(t, err)
	back, err = f.fake.Consent(a.URL, "alice")
	require.NoError(t, err)
	q = mustQuery(t, back)
	_, err = f.m.Callback(ctx, connections.CallbackCmd{Error: q.Get("error"), ErrorDescription: q.Get("error_description"), State: q.Get("state")})
	require.True(t, domain.HasCode(f.note(err), connections.CodeProvider), "%v", err)
	assert.Contains(t, err.Error(), "access_denied: the person said no")
	f.assertNoSecrets(t)
}

// What a flow cannot start from: no public URL, a recipe absent or not
// completed, an mcp recipe whose server cannot be discovered (since N3 its
// first authorize discovers and registers it: discover_test.go).
func TestAuthorizeRefusals(t *testing.T) {
	ctx := context.Background()
	f := newFlow(t, func(d *connections.Deps, _ *fakeprovider.Provider) { d.PublicURL = "" })
	_, err := f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: jiraDecl})
	assert.True(t, domain.HasCode(err, connections.CodePublicURL), "%v", err)
	assert.Contains(t, err.Error(), "--public-url")

	f = newFlow(t)
	_, err = f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: domain.ConnectionDecl{Provider: "nope"}})
	assert.True(t, domain.HasCode(err, domain.CodeRecipeNotFound), "%v", err)
	require.NoError(t, f.recipes.PutConnectionRecipe(ctx, domain.ConnectionRecipe{Name: "github", Kind: domain.RecipeOAuth2, AuthorizeURL: "https://g/a", TokenURL: "https://g/t", Shipped: true}))
	_, err = f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: domain.ConnectionDecl{Provider: "github"}})
	assert.True(t, domain.HasCode(err, connections.CodeRecipe), "%v", err)
	require.NoError(t, f.recipes.PutConnectionRecipe(ctx, domain.ConnectionRecipe{Name: "mcp", Kind: domain.RecipeMCP, URL: "https://mcp.example"}))
	_, err = f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: domain.ConnectionDecl{Provider: "mcp"}})
	assert.True(t, domain.HasCode(err, connections.CodeProvider), "a server that does not answer its discovery: %v", err)
	assert.True(t, domain.IsRetryable(err))
	_, err = f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: connections.Holder{App: "support", Kind: domain.HolderParticipant}, Name: "jira", Decl: jiraDecl})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a participant holder names its subject: %v", err)
	_, err = f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: jiraDecl, ReturnTo: "javascript:alert(1)"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// An mcp recipe its node registered with authorizes with the registered
// client, PKCE and the resource indicator.
func TestAnMCPRecipeUsesItsRegisteredClient(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	require.NoError(t, f.recipes.PutConnectionRecipe(ctx, domain.ConnectionRecipe{Name: "jira-mcp", Kind: domain.RecipeMCP, URL: "https://mcp.example/v1/mcp",
		Client: &domain.ConnectionClient{ClientID: "client-1", AuthorizeURL: fakeprovider.Base + "/authorize", TokenURL: fakeprovider.Base + "/token"}}))
	a, err := f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: domain.ConnectionDecl{Provider: "jira-mcp"}})
	require.NoError(t, err)
	q := mustQuery(t, a.URL)
	assert.Equal(t, "https://mcp.example/v1/mcp", q.Get("resource"))
	assert.Equal(t, "client-1", q.Get("client_id"))
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
}

// The token endpoint's client authentication as the recipe says: post puts
// the id and secret in the body (the fake refuses either form it was not
// told to take).
func TestTheClientAuthenticatesAsTheRecipeSays(t *testing.T) {
	f := newFlow(t, func(_ *connections.Deps, fake *fakeprovider.Provider) { fake.AuthMethod = domain.TokenAuthPost })
	ctx := context.Background()
	r, err := f.recipes.GetConnectionRecipe(ctx, "jira")
	require.NoError(t, err)
	assert.Equal(t, domain.TokenAuthPost, r.TokenAuth)
	f.connect(t, alice, "alice")

	r.TokenAuth = domain.TokenAuthBasic
	require.NoError(t, f.recipes.PutConnectionRecipe(ctx, r))
	a, err := f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: jiraDecl})
	require.NoError(t, err)
	back, err := f.fake.Consent(a.URL, "alice")
	require.NoError(t, err)
	q := mustQuery(t, back)
	_, err = f.m.Callback(ctx, connections.CallbackCmd{Code: q.Get("code"), State: q.Get("state")})
	require.True(t, domain.HasCode(f.note(err), connections.CodeProvider), "basic where post is expected: %v", err)
	assert.Contains(t, err.Error(), "invalid_client")
	f.assertNoSecrets(t)
}

// Refresh: a token not due is answered as it is; one expiring within a
// minute is refreshed, the plane's record rotated and the status moved.
func TestRefreshRotatesATokenAboutToExpire(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	f.connect(t, alice, "alice")
	first := f.token(t, alice)

	got, err := f.m.Refresh(ctx, alice, "jira")
	require.NoError(t, err)
	assert.Equal(t, first.Access, got.Access, "not due: as it is")
	assert.Equal(t, 0, f.fake.Calls(fakeprovider.Refresh))

	f.clock.Advance(59*time.Minute + 30*time.Second)
	got, err = f.m.Refresh(ctx, alice, "jira")
	require.NoError(t, err)
	assert.NotEqual(t, first.Access, got.Access)
	assert.True(t, f.fake.Live(got.Access))
	assert.Equal(t, 1, f.fake.Calls(fakeprovider.Refresh))
	assert.Equal(t, got.Access, f.token(t, alice).Access, "the plane's record")
	rec, err := f.plane.Get(ctx, alice.Scope(), "jira")
	require.NoError(t, err)
	assert.Equal(t, 2, rec.Version, "rotated")
	st, err := f.store.GetStatus(ctx, alice, "jira")
	require.NoError(t, err)
	assert.True(t, st.ExpiresAt.Equal(f.clock.Now().Add(time.Hour)))
	assert.Empty(t, st.Owner, "the lease released")
	assert.Equal(t, "connection token", strings.Trim(got.String(), "[]"), "a token prints as a placeholder")
}

// A refresh the provider refuses marks the connection expired; the next
// use is not_found.connection until the holder authorizes again. A
// provider that does not answer leaves it as it was.
func TestARefusedRefreshExpiresTheConnection(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	f.connect(t, alice, "alice")
	f.clock.Advance(59*time.Minute + 30*time.Second)

	f.fake.Fail(fakeprovider.Refresh, fakeprovider.Failure{Status: 503, Error: "temporarily_unavailable"})
	_, err := f.m.Refresh(ctx, alice, "jira")
	require.True(t, domain.HasCode(f.note(err), connections.CodeProvider), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	st, err := f.store.GetStatus(ctx, alice, "jira")
	require.NoError(t, err)
	assert.False(t, st.Expired, "a provider down expires nothing")
	assert.Empty(t, st.Owner, "and lets the lease go")

	f.fake.Fail(fakeprovider.Refresh, fakeprovider.Failure{Status: 400, Error: "invalid_grant", Description: "refresh token revoked"})
	_, err = f.m.Refresh(ctx, alice, "jira")
	require.True(t, domain.HasCode(f.note(err), connections.CodeNotConnected), "%v", err)
	assert.Contains(t, err.Error(), "expired")
	st, err = f.store.GetStatus(ctx, alice, "jira")
	require.NoError(t, err)
	assert.True(t, st.Expired)
	_, err = f.m.Refresh(ctx, alice, "jira")
	assert.True(t, domain.HasCode(f.note(err), connections.CodeNotConnected), "%v", err)
	assert.Equal(t, 2, f.fake.Calls(fakeprovider.Refresh), "an expired connection is not refreshed again")

	f.fake.Heal(fakeprovider.Refresh)
	f.connect(t, alice, "alice")
	_, err = f.m.Refresh(ctx, alice, "jira")
	require.NoError(t, err, "authorized again")

	_, err = f.m.Refresh(ctx, connections.ParticipantHolder("support", "okta|nobody"), "jira")
	assert.True(t, domain.HasCode(f.note(err), connections.CodeNotConnected), "%v", err)
	f.assertNoSecrets(t)
}

// Two nodes' modules on one store and one plane refresh one record once.
func TestTwoNodesRefreshARecordOnce(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	f.connect(t, alice, "alice")
	second, err := connections.New(connections.Deps{Store: f.store, Clock: f.clock, Secrets: f.plane, Recipes: f.recipes, Entropy: &counter{n: 200},
		PublicURL: "https://node.example", Node: "n2", Transport: f.fake.Transport(),
		Resolve: func(ctx context.Context, _ domain.SecretContext, ref string) (string, error) {
			v, _, err := f.plane.Value(ctx, domain.EnvScope(), strings.TrimPrefix(ref, "secret:"))
			return v, err
		}})
	require.NoError(t, err)
	f.clock.Advance(59*time.Minute + 30*time.Second)
	nodes := []*connections.Module{f.m, second, f.m, second}
	toks := make([]connections.Token, len(nodes))
	errs := make([]error, len(nodes))
	var wg sync.WaitGroup
	for i, m := range nodes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			toks[i], errs[i] = m.Refresh(ctx, alice, "jira")
		}()
	}
	wg.Wait()
	for i := range nodes {
		require.NoError(t, errs[i])
		assert.True(t, f.fake.Live(toks[i].Access), "every caller holds a live token")
	}
	assert.Equal(t, 1, f.fake.Calls(fakeprovider.Refresh), "one node refreshed")
}

// The lease's loser, when the token already expired, is told to retry.
func TestALostLeaseOnAnExpiredTokenIsRetryable(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	f.connect(t, alice, "alice")
	f.clock.Advance(2 * time.Hour)
	won, err := f.store.ClaimRefresh(ctx, alice, "jira", "elsewhere", f.clock.Now().Add(time.Minute), f.clock.Now())
	require.NoError(t, err)
	require.True(t, won)
	_, err = f.m.Refresh(ctx, alice, "jira")
	assert.True(t, domain.HasCode(err, connections.CodeRefreshing), "%v", err)
	assert.True(t, domain.IsRetryable(err))
}

// A token with nothing to refresh it is answered while it lives and expires
// the connection after; Expire is the egress's word on a refused token.
func TestATokenWithoutARefreshTokenExpires(t *testing.T) {
	f := newFlow(t, func(_ *connections.Deps, fake *fakeprovider.Provider) { fake.NoRefresh = true })
	ctx := context.Background()
	f.connect(t, alice, "alice")
	f.clock.Advance(59*time.Minute + 30*time.Second)
	_, err := f.m.Refresh(ctx, alice, "jira")
	require.NoError(t, err, "still alive")
	f.clock.Advance(time.Minute)
	_, err = f.m.Refresh(ctx, alice, "jira")
	assert.True(t, domain.HasCode(err, connections.CodeNotConnected), "%v", err)

	f.connect(t, alice, "alice")
	require.NoError(t, f.m.Expire(ctx, alice, "jira"))
	_, err = f.m.Refresh(ctx, alice, "jira")
	assert.True(t, domain.HasCode(err, connections.CodeNotConnected), "%v", err)
	assert.True(t, domain.HasCode(f.m.Expire(ctx, connections.AppHolder("support"), "jira"), connections.CodeNotConnected))
}

// Revoke: the provider told (the refresh token), the record and the status
// gone; a second is not_found.connection. A provider that refuses the
// revocation does not keep the record.
func TestRevoke(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	f.connect(t, alice, "alice")
	tok := f.token(t, alice)
	out, err := f.m.Revoke(ctx, alice, "jira")
	require.NoError(t, err)
	assert.True(t, out.AtProvider)
	assert.Equal(t, []string{tok.Refresh, tok.Access}, f.fake.Revoked(), "the refresh token, and with it the grant's access")
	_, _, err = f.plane.Value(ctx, alice.Scope(), "jira")
	assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound))
	_, err = f.store.GetStatus(ctx, alice, "jira")
	assert.True(t, domain.HasCode(err, connections.CodeStatusNotFound))
	_, err = f.m.Revoke(ctx, alice, "jira")
	assert.True(t, domain.HasCode(err, connections.CodeNotConnected), "%v", err)

	f.connect(t, alice, "alice")
	f.fake.Fail(fakeprovider.Revoke, fakeprovider.Failure{Status: 500, Error: "server_error"})
	out, err = f.m.Revoke(ctx, alice, "jira")
	require.NoError(t, err)
	assert.False(t, out.AtProvider)
	_, _, err = f.plane.Value(ctx, alice.Scope(), "jira")
	assert.True(t, domain.HasCode(err, domain.CodeSecretNotFound), "removed all the same")

	r, err := f.recipes.GetConnectionRecipe(ctx, "jira")
	require.NoError(t, err)
	r.RevokeURL = ""
	require.NoError(t, f.recipes.PutConnectionRecipe(ctx, r))
	f.connect(t, alice, "alice")
	out, err = f.m.Revoke(ctx, alice, "jira")
	require.NoError(t, err)
	assert.False(t, out.AtProvider, "no revocation endpoint: the record only")
}

// Status lists a holder's connections, never a token.
func TestStatusIsNeverAToken(t *testing.T) {
	f := newFlow(t)
	f.connect(t, alice, "alice")
	all, err := f.m.Status(context.Background(), alice)
	require.NoError(t, err)
	require.Len(t, all, 1)
	raw, err := json.Marshal(all)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "fake-access")
	assert.NotContains(t, string(raw), "fake-refresh")
	none, err := f.m.Status(context.Background(), connections.ParticipantHolder("support", "okta|bob"))
	require.NoError(t, err)
	assert.Empty(t, none)
}

// The store down fails the flow without a word of a token.
func TestTheStoreDown(t *testing.T) {
	f := newFlow(t)
	f.store.FailNext(connmem.OpPutState, 1)
	_, err := f.m.Authorize(context.Background(), connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: jiraDecl})
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
}

// racingStore runs before once, as the first ClaimRefresh is asked: another
// node's whole refresh between this node's read of the status and its claim.
type racingStore struct {
	connections.Store
	once   sync.Once
	before func()
}

func (s *racingStore) ClaimRefresh(ctx context.Context, h connections.Holder, name, node string, until, now time.Time) (bool, error) {
	s.once.Do(s.before)
	return s.Store.ClaimRefresh(ctx, h, name, node, until, now)
}

// A node whose claim comes after another node's finished refresh answers
// that refresh's token and leaves its status as written: the stale status
// it read first is never written back over it (found by N5's two-node
// test: obtained_at and expires_at went back to the first token's).
func TestALateClaimKeepsTheOtherNodesStatus(t *testing.T) {
	f := newFlow(t)
	ctx := context.Background()
	f.connect(t, alice, "alice")
	resolve := func(ctx context.Context, _ domain.SecretContext, ref string) (string, error) {
		v, _, err := f.plane.Value(ctx, domain.EnvScope(), strings.TrimPrefix(ref, "secret:"))
		return v, err
	}
	other, err := connections.New(connections.Deps{Store: f.store, Clock: f.clock, Secrets: f.plane, Recipes: f.recipes, Entropy: &counter{n: 200},
		PublicURL: "https://node.example", Node: "n2", Transport: f.fake.Transport(), Resolve: resolve})
	require.NoError(t, err)
	var theirs connections.Token
	race := &racingStore{Store: f.store}
	race.before = func() {
		var err error
		theirs, err = other.Refresh(ctx, alice, "jira")
		require.NoError(t, err)
	}
	late, err := connections.New(connections.Deps{Store: race, Clock: f.clock, Secrets: f.plane, Recipes: f.recipes, Entropy: &counter{n: 100},
		PublicURL: "https://node.example", Node: "n3", Transport: f.fake.Transport(), Resolve: resolve})
	require.NoError(t, err)

	f.clock.Advance(59*time.Minute + 30*time.Second)
	now := f.clock.Now()
	got, err := late.Refresh(ctx, alice, "jira")
	require.NoError(t, err)
	assert.Equal(t, theirs.Access, got.Access, "the other node's token")
	assert.Equal(t, 1, f.fake.Calls(fakeprovider.Refresh), "refreshed once")
	st, err := f.store.GetStatus(ctx, alice, "jira")
	require.NoError(t, err)
	assert.True(t, st.ObtainedAt.Equal(now), "obtained_at is the refresh's: %v", st.ObtainedAt)
	assert.True(t, st.ExpiresAt.Equal(now.Add(time.Hour)), "expires_at is the new token's: %v", st.ExpiresAt)
	assert.Empty(t, st.Owner, "the lease released")
}
