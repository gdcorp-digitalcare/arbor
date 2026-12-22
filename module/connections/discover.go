package connections

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// An mcp recipe's discovery and registration (docs/2026-11-10-design-connections.md
// §3, the MCP authorization spec): the server's protected-resource
// metadata (RFC 9728) names its authorization server, whose metadata (RFC
// 8414, or OpenID Connect discovery) names the endpoints; the node
// registers a public client with PKCE dynamically (RFC 7591), its redirect
// URI the node's callback, and keeps the registration in the recipe's
// client. Authorize then uses it with the resource indicator (RFC 8707)
// the server's URL. A server that registers no clients is answered with a
// clear reason: the admin registers a client by hand at the provider and
// puts its id (Register with a client id), the endpoints still discovered.

// resourceMetadata is the protected-resource metadata (RFC 9728 §2).
type resourceMetadata struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
}

// serverMetadata is the authorization server's (RFC 8414 §2).
type serverMetadata struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint"`
	RevocationEndpoint    string   `json:"revocation_endpoint"`
	ChallengeMethods      []string `json:"code_challenge_methods_supported"`
}

// wellKnown is the well-known URL of base for suffix: RFC 8615's path
// inserted between the host and base's path (RFC 9728 §3.1, RFC 8414 §3.1).
func wellKnown(base, suffix string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%q is not an absolute URL", base)
	}
	path := strings.TrimSuffix(u.Path, "/")
	u.Path, u.RawQuery, u.Fragment = "/.well-known/"+suffix+path, "", ""
	return u.String(), nil
}

// Register discovers the authorization server of mcp recipe name and
// registers this node with it as a public client, the registration written
// into the recipe's client (a registration that was there is replaced).
// clientID, when given, is a client the admin registered by hand: the
// endpoints are discovered and no registration is made. Refused for a
// recipe of another kind, a node with no public URL (a registration needs
// the callback), metadata that does not answer or does not fit, an
// authorization server without S256, or one that refuses to register.
func (m *Module) Register(ctx context.Context, name, clientID string) (domain.ConnectionRecipe, error) {
	recipe, err := m.d.Recipes.GetConnectionRecipe(ctx, name)
	if err != nil {
		return recipe, err
	}
	if recipe.Kind != domain.RecipeMCP || recipe.URL == "" {
		return recipe, domain.Invalid(fmt.Sprintf("recipe %q is not an MCP server's: an oauth2 recipe's client is the admin's to put", name),
			domain.FieldDetail("kind", "mcp", "only an mcp recipe is discovered and registered"))
	}
	callback := m.CallbackURL()
	if callback == "" {
		return recipe, domain.New(CodePublicURL, "this node has no public URL, so it cannot register its callback: start it with --public-url (ARBOR_PUBLIC_URL)").WithRetryable(false)
	}
	md, err := m.discover(ctx, recipe)
	if err != nil {
		return recipe, err
	}
	if clientID == "" {
		if md.RegistrationEndpoint == "" {
			return recipe, domain.New(CodeRecipe, fmt.Sprintf("the authorization server of recipe %q (%s) offers no dynamic client registration: register a client there by hand, its redirect URI %s, and put its id (arbor admin recipe register %s --client-id <id>)",
				name, md.Issuer, callback, name)).WithRetryable(false)
		}
		if clientID, err = m.registerClient(ctx, recipe, md, callback); err != nil {
			return recipe, err
		}
	}
	recipe.Client = &domain.ConnectionClient{ClientID: clientID, Issuer: md.Issuer, AuthorizeURL: md.AuthorizationEndpoint, TokenURL: md.TokenEndpoint,
		RevokeURL: md.RevocationEndpoint, RegistrationURL: md.RegistrationEndpoint, RegisteredAt: m.d.Clock.Now().UTC()}
	recipe.UpdatedAt, recipe.UpdatedBy = recipe.Client.RegisteredAt, m.d.By
	if err := m.d.Recipes.PutConnectionRecipe(ctx, recipe); err != nil {
		return recipe, err
	}
	m.d.Logger.InfoContext(ctx, "connections: registered with an MCP server's authorization server", slog.String("recipe", name), slog.String("issuer", md.Issuer))
	return recipe, nil
}

// discover reads the recipe's server's protected-resource metadata, then
// its authorization server's.
func (m *Module) discover(ctx context.Context, recipe domain.ConnectionRecipe) (serverMetadata, error) {
	prmURL, err := wellKnown(recipe.URL, "oauth-protected-resource")
	if err != nil {
		return serverMetadata{}, domain.Invalid("the recipe's url", domain.FieldDetail("url", "format.url", err.Error()))
	}
	root, _ := url.Parse(recipe.URL)
	root.Path, root.RawQuery = "/.well-known/oauth-protected-resource", ""
	var prm resourceMetadata
	if err := m.getFirst(ctx, "the MCP server's protected-resource metadata", &prm, prmURL, root.String()); err != nil {
		return serverMetadata{}, err
	}
	if prm.Resource != "" && strings.TrimSuffix(prm.Resource, "/") != strings.TrimSuffix(recipe.URL, "/") {
		return serverMetadata{}, domain.New(CodeRecipe, fmt.Sprintf("the MCP server's metadata names resource %q, not the recipe's url %q (RFC 9728 §3.3): check the recipe's url", prm.Resource, recipe.URL)).WithRetryable(false)
	}
	if len(prm.AuthorizationServers) == 0 {
		return serverMetadata{}, domain.New(CodeRecipe, "the MCP server's metadata names no authorization server").WithRetryable(false)
	}
	issuer := prm.AuthorizationServers[0]
	oauth, err := wellKnown(issuer, "oauth-authorization-server")
	if err != nil {
		return serverMetadata{}, domain.New(CodeRecipe, fmt.Sprintf("the authorization server %q is not a URL", issuer)).WithRetryable(false)
	}
	oidc, _ := wellKnown(issuer, "openid-configuration")
	var md serverMetadata
	if err := m.getFirst(ctx, "the authorization server's metadata", &md, oauth, oidc, strings.TrimSuffix(issuer, "/")+"/.well-known/openid-configuration"); err != nil {
		return serverMetadata{}, err
	}
	switch {
	case strings.TrimSuffix(md.Issuer, "/") != strings.TrimSuffix(issuer, "/"):
		return serverMetadata{}, domain.New(CodeRecipe, fmt.Sprintf("the authorization server's metadata names issuer %q, not %q (RFC 8414 §3.3)", md.Issuer, issuer)).WithRetryable(false)
	case md.AuthorizationEndpoint == "" || md.TokenEndpoint == "":
		return serverMetadata{}, domain.New(CodeRecipe, "the authorization server's metadata names no authorize or token endpoint").WithRetryable(false)
	case !slices.Contains(md.ChallengeMethods, "S256"):
		return serverMetadata{}, domain.New(CodeRecipe, "the authorization server does not offer PKCE with S256 (code_challenge_methods_supported), which an MCP client requires").WithRetryable(false)
	}
	return md, nil
}

// getFirst reads the first of urls that answers 200 with JSON into out.
func (m *Module) getFirst(ctx context.Context, what string, out any, urls ...string) error {
	var last string
	for _, u := range urls {
		if u == "" {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Accept", "application/json")
		resp, err := m.client.Do(req)
		if err != nil {
			return domain.New(CodeProvider, what+" did not answer: "+redactURLError(err)).WithRetryable(true)
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK && rerr == nil && json.Unmarshal(body, out) == nil {
			return nil
		}
		last = fmt.Sprintf("%s answered %d", u, resp.StatusCode)
		if resp.StatusCode >= 500 {
			return domain.New(CodeProvider, what+": "+last).WithRetryable(true)
		}
	}
	return domain.New(CodeRecipe, what+" is not where the spec puts it ("+last+")").WithRetryable(false)
}

// registerClient registers a public client with PKCE (RFC 7591), its
// redirect the node's callback, and answers its id.
func (m *Module) registerClient(ctx context.Context, recipe domain.ConnectionRecipe, md serverMetadata, callback string) (string, error) {
	in := map[string]any{"client_name": "Arbor", "redirect_uris": []string{callback}, "grant_types": []string{"authorization_code", "refresh_token"},
		"response_types": []string{"code"}, "token_endpoint_auth_method": "none"}
	if len(recipe.Scopes) > 0 {
		in["scope"] = strings.Join(recipe.Scopes, " ")
	}
	raw, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, md.RegistrationEndpoint, bytes.NewReader(raw))
	if err != nil {
		return "", domain.Internal("connections: the registration's request", nil)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := m.client.Do(req)
	if err != nil {
		return "", domain.New(CodeProvider, "the authorization server did not answer the registration: "+redactURLError(err)).WithRetryable(true)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	var out struct {
		ClientID    string `json:"client_id"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &out)
	if resp.StatusCode/100 != 2 || out.ClientID == "" {
		words := strings.TrimSpace(out.Error + ": " + out.Description)
		if out.Error == "" {
			words = fmt.Sprintf("http_%d", resp.StatusCode)
		}
		err := domain.New(CodeRecipe, fmt.Sprintf("the authorization server of recipe %q refused to register this node (%s): register a client there by hand, its redirect URI %s, and put its id (arbor admin recipe register %s --client-id <id>)",
			recipe.Name, words, callback, recipe.Name)).WithRetryable(resp.StatusCode >= 500)
		return "", err
	}
	return out.ClientID, nil
}
