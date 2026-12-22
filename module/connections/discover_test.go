package connections_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections"
	"github.com/loaapp/arbor/module/connections/fakemcp"
	"github.com/loaapp/arbor/store/memory"
)

// An mcp recipe's discovery and registration (docs/2026-11-10-design-connections.md
// §3) against the fake MCP server and its authorization server.

type mcpFlow struct {
	*fixture
	fake *fakemcp.Fake
}

func newMCPFlow(t *testing.T, edit ...func(*connections.Deps)) *mcpFlow {
	t.Helper()
	clock := memory.NewClock(t0)
	fake := fakemcp.New(clock)
	f := &mcpFlow{fake: fake}
	f.fixture = newFixture(t, append([]func(*connections.Deps){func(d *connections.Deps) {
		d.Clock = clock
		d.Transport = fake.Transport()
	}}, edit...)...)
	f.clock = clock
	require.NoError(t, f.recipes.PutConnectionRecipe(context.Background(), fakemcp.Recipe("fakemcp")))
	return f
}

var mcpDecl = domain.ConnectionDecl{Provider: "fakemcp"}

func TestRegisterDiscoversAndRegisters(t *testing.T) {
	f := newMCPFlow(t)
	ctx := context.Background()
	r, err := f.m.Register(ctx, "fakemcp", "")
	require.NoError(t, err)
	require.NotNil(t, r.Client)
	assert.Equal(t, f.fake.Clients(), []string{r.Client.ClientID}, "one public client, registered")
	assert.Equal(t, domain.ConnectionClient{ClientID: r.Client.ClientID, Issuer: fakemcp.Issuer, AuthorizeURL: fakemcp.Issuer + "/authorize",
		TokenURL: fakemcp.Issuer + "/token", RevokeURL: fakemcp.Issuer + "/revoke", RegistrationURL: fakemcp.Issuer + "/register", RegisteredAt: t0}, *r.Client)
	stored, err := f.recipes.GetConnectionRecipe(ctx, "fakemcp")
	require.NoError(t, err)
	assert.Equal(t, r.Client, stored.Client, "written into the recipe")
	assert.Equal(t, connections.DefaultBy, stored.UpdatedBy)
}

// The first authorize of an unregistered mcp recipe registers it, then
// starts the flow with the registered public client, PKCE and the
// resource indicator; the code is exchanged without a secret, and the
// token refreshes.
func TestTheFirstAuthorizeRegisters(t *testing.T) {
	f := newMCPFlow(t)
	ctx := context.Background()
	a, err := f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "work", Decl: mcpDecl, Session: "s1"})
	require.NoError(t, err)
	require.Len(t, f.fake.Clients(), 1)
	q := mustQuery(t, a.URL)
	assert.Equal(t, f.fake.Clients()[0], q.Get("client_id"))
	assert.Equal(t, fakemcp.MCPURL, q.Get("resource"))
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	back, err := f.fake.Consent(a.URL, "alice@work")
	require.NoError(t, err)
	bq := mustQuery(t, back)
	_, err = f.m.Callback(ctx, connections.CallbackCmd{Code: bq.Get("code"), State: bq.Get("state")})
	require.NoError(t, err)
	tok, err := f.m.Refresh(ctx, alice, "work")
	require.NoError(t, err)
	assert.True(t, f.fake.Live(tok.Access))

	f.clock.Advance(2 * 60 * 60 * 1e9)
	tok, err = f.m.Refresh(ctx, alice, "work")
	require.NoError(t, err, "a public client refreshes with the resource indicator")
	assert.True(t, f.fake.Live(tok.Access))
	assert.Equal(t, 1, f.fake.Calls("refresh"))

	_, err = f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "work", Decl: mcpDecl})
	require.NoError(t, err)
	assert.Equal(t, 1, f.fake.Calls("register"), "registered once")
}

// A server that refuses to register, or offers no registration, is
// answered with what to do: register a client by hand and put its id,
// which keeps the discovered endpoints.
func TestARefusedRegistrationSaysWhatToDo(t *testing.T) {
	f := newMCPFlow(t)
	ctx := context.Background()
	f.fake.RefuseRegistration = true
	_, err := f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "work", Decl: mcpDecl})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, connections.CodeRecipe), "%v", err)
	assert.Contains(t, err.Error(), "invalid_client_metadata")
	assert.Contains(t, err.Error(), "arbor admin recipe register fakemcp --client-id <id>")
	assert.Contains(t, err.Error(), "https://node.example/v1/connections/callback", "the redirect URI to register")

	f.fake.NoRegistration = true
	_, err = f.m.Register(ctx, "fakemcp", "")
	assert.Contains(t, err.Error(), "offers no dynamic client registration")

	r, err := f.m.Register(ctx, "fakemcp", "hand-made-client")
	require.NoError(t, err)
	assert.Equal(t, "hand-made-client", r.Client.ClientID)
	assert.Equal(t, fakemcp.Issuer+"/token", r.Client.TokenURL, "the endpoints discovered all the same")
	assert.Equal(t, 1, f.fake.Calls("register"), "no registration for a client put by hand")
}

func TestRegisterRefusals(t *testing.T) {
	ctx := context.Background()
	f := newMCPFlow(t, func(d *connections.Deps) { d.PublicURL = "" })
	_, err := f.m.Register(ctx, "fakemcp", "")
	assert.True(t, domain.HasCode(err, connections.CodePublicURL), "%v", err)

	f = newMCPFlow(t)
	require.NoError(t, f.recipes.PutConnectionRecipe(ctx, domain.ConnectionRecipe{Name: "github", Kind: domain.RecipeOAuth2, AuthorizeURL: "https://g/a", TokenURL: "https://g/t"}))
	_, err = f.m.Register(ctx, "github", "")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = f.m.Register(ctx, "nope", "")
	assert.True(t, domain.HasCode(err, domain.CodeRecipeNotFound), "%v", err)

	require.NoError(t, f.recipes.PutConnectionRecipe(ctx, domain.ConnectionRecipe{Name: "elsewhere", Kind: domain.RecipeMCP, URL: fakemcp.MCPOrigin + "/other"}))
	_, err = f.m.Register(ctx, "elsewhere", "")
	assert.True(t, domain.HasCode(err, connections.CodeRecipe), "metadata not where the spec puts it: %v", err)
	assert.False(t, strings.Contains(err.Error(), "fake-mcp-access"))
}

// atlassianShape answers discovery as Atlassian's remote MCP server is
// documented to (docs/live/connections-atlassian-2026-11-10.md §1, read
// 2026-11-10 from github.com/atlassian/atlassian-mcp-server/issues/205):
// the protected-resource metadata at the path-inserted well-known URL
// names an authorization server whose issuer has a path (a tenant), its
// RFC 8414 metadata at the path-inserted URL with that issuer, its
// registration under the issuer's path, its authorize and token
// endpoints at the origin. bareIssuer answers the metadata with the
// origin as its issuer, the mismatch Atlassian shipped until 2026-10.
type atlassianShape struct {
	bareIssuer bool
	registered int
}

const (
	atlMCP    = "https://mcp.atl.invalid/v2/mcp"
	atlIssuer = "https://auth.atl.invalid/TENANT1"
)

func (a *atlassianShape) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	write := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch r.URL.Host + r.URL.Path {
	case "mcp.atl.invalid/.well-known/oauth-protected-resource/v2/mcp":
		write(map[string]any{"resource": atlMCP, "authorization_servers": []string{atlIssuer}})
	case "auth.atl.invalid/.well-known/oauth-authorization-server/TENANT1":
		iss := atlIssuer
		if a.bareIssuer {
			iss = "https://auth.atl.invalid"
		}
		write(map[string]any{"issuer": iss, "authorization_endpoint": "https://auth.atl.invalid/authorize",
			"token_endpoint": "https://auth.atl.invalid/oauth/token", "registration_endpoint": atlIssuer + "/dcr/register",
			"code_challenge_methods_supported": []string{"S256"}})
	case "auth.atl.invalid/TENANT1/dcr/register":
		a.registered++
		w.WriteHeader(http.StatusCreated)
		write(map[string]any{"client_id": "atl-client-1"})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
	return w.Result(), nil
}

// Atlassian's shape: an issuer with a path is read at RFC 8414's
// path-inserted URL, its registration under that path, and the recipe's
// client keeps the endpoints at the origin; the issuer Atlassian shipped
// until 2026-10 (the bare origin) is refused, naming both.
func TestRegisterAgainstAnIssuerWithAPath(t *testing.T) {
	ctx := context.Background()
	atl := &atlassianShape{}
	f := newFixture(t, func(d *connections.Deps) { d.Transport = atl })
	require.NoError(t, f.recipes.PutConnectionRecipe(ctx, domain.ConnectionRecipe{Name: "atlassian-mcp", Kind: domain.RecipeMCP, URL: atlMCP}))
	r, err := f.m.Register(ctx, "atlassian-mcp", "")
	require.NoError(t, err)
	assert.Equal(t, 1, atl.registered)
	assert.Equal(t, domain.ConnectionClient{ClientID: "atl-client-1", Issuer: atlIssuer, AuthorizeURL: "https://auth.atl.invalid/authorize",
		TokenURL: "https://auth.atl.invalid/oauth/token", RegistrationURL: atlIssuer + "/dcr/register", RegisteredAt: r.Client.RegisteredAt}, *r.Client)
	a, err := f.m.Authorize(ctx, connections.AuthorizeCmd{Holder: alice, Name: "jira", Decl: domain.ConnectionDecl{Provider: "atlassian-mcp"}})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(a.URL, "https://auth.atl.invalid/authorize?"), a.URL)
	assert.Equal(t, atlMCP, mustQuery(t, a.URL).Get("resource"), "the resource indicator is the server's URL")

	atl.bareIssuer = true
	_, err = f.m.Register(ctx, "atlassian-mcp", "")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, connections.CodeRecipe), "%v", err)
	assert.Contains(t, err.Error(), `names issuer "https://auth.atl.invalid", not "`+atlIssuer+`"`)
}
