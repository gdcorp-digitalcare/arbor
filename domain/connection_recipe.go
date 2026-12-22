package domain

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A connection recipe (docs/2026-11-10-design-connections.md §3) is how a provider
// authorizes: an environment record an admin puts beside the model
// providers, read by every node, named by a bundle's declared connections
// (uses.connections.<name>.provider). It lives in domain, not the catalog,
// because the connections module reads it and a module imports domain only;
// the catalog stores it (catalog.ConnectionRecipe is this type).

// The recipe kinds.
const (
	// RecipeOAuth2 is a provider the admin pre-registered a client at: its
	// authorize, token and (optional) revoke URLs, the client id, the
	// client secret by reference.
	RecipeOAuth2 = "oauth2"
	// RecipeMCP is a remote MCP server whose authorization server is
	// discovered (RFC 9728, RFC 8414) and which the node registers itself
	// with (RFC 7591): its URL alone; Client is what the registration found.
	RecipeMCP = "mcp"
)

// The token endpoint's client authentication: HTTP Basic (RFC 6749
// §2.3.1, the default) or the client's id and secret in the form body.
const (
	TokenAuthBasic = "basic"
	TokenAuthPost  = "post"
)

// ConnectionRecipe is one provider recipe. The JSON form is the wire's and
// the stored body's.
type ConnectionRecipe struct {
	Name string `json:"name"` // ValidRecipeName: "github", "atlassian-mcp"
	Kind string `json:"kind"` // oauth2 | mcp
	// oauth2: where a person authorizes, where the code is exchanged and a
	// token refreshed, where one is revoked (optional: RFC 7009).
	AuthorizeURL string `json:"authorize_url,omitempty"`
	TokenURL     string `json:"token_url,omitempty"`
	RevokeURL    string `json:"revoke_url,omitempty"`
	// ClientID is the client the admin registered at the provider;
	// ClientSecret its secret, a reference ("secret:<name>", "${NAME}")
	// resolved at the exchange, never a literal.
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	// Scopes is what the provider offers, as the admin lists it: a
	// declaration asking for one the list lacks is warned of at publish.
	// Empty: any.
	Scopes []string `json:"scopes,omitempty"`
	// PKCE is whether the flow sends a PKCE challenge (RFC 7636; S256):
	// nil is true. An mcp recipe always does.
	PKCE *bool `json:"pkce,omitempty"`
	// TokenAuth is how the client authenticates at the token endpoint:
	// basic (the default) or post.
	TokenAuth string `json:"token_auth,omitempty"`
	// AuthorizeParams are further parameters the provider's authorize URL
	// needs (Atlassian's audience and prompt, Google's access_type).
	AuthorizeParams map[string]string `json:"authorize_params,omitempty"`
	// URL is an mcp recipe's server; Client what the node's registration
	// with its authorization server found (written by the module, never by
	// an admin's put).
	URL    string            `json:"url,omitempty"`
	Client *ConnectionClient `json:"client,omitempty"`
	// Shipped marks a recipe Arbor ships (module/connections/recipes) as
	// the node loaded it: a template an admin completes with a client id
	// and secret. An admin's put clears it.
	Shipped   bool      `json:"shipped,omitempty"`
	Note      string    `json:"note,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
	UpdatedBy string    `json:"updated_by,omitempty"`
}

// ConnectionClient is an mcp recipe's registered client: what the
// authorization server's metadata named and the registration answered.
type ConnectionClient struct {
	ClientID        string    `json:"client_id"`
	Issuer          string    `json:"issuer,omitempty"`
	AuthorizeURL    string    `json:"authorize_url,omitempty"`
	TokenURL        string    `json:"token_url,omitempty"`
	RevokeURL       string    `json:"revoke_url,omitempty"`
	RegistrationURL string    `json:"registration_url,omitempty"`
	RegisteredAt    time.Time `json:"registered_at,omitzero"`
}

// RecipeNamePattern is a recipe's name: a provider's or a module's shape,
// '-' allowed.
const RecipeNamePattern = `^[a-z][a-z0-9_-]{0,31}$`

var recipeNameRE = regexp.MustCompile(RecipeNamePattern)

// ValidRecipeName reports whether name is a recipe's name.
func ValidRecipeName(name string) bool { return recipeNameRE.MatchString(name) }

// CodeRecipeNotFound is a recipe by name that does not exist.
const CodeRecipeNotFound = "not_found.connection_recipe"

// RecipeNotFound is the error for name.
func RecipeNotFound(name string) error {
	return New(CodeRecipeNotFound, fmt.Sprintf("connection recipe %q not found", name)).WithRetryable(false)
}

// UsesPKCE is whether the flow sends a PKCE challenge.
func (r ConnectionRecipe) UsesPKCE() bool {
	return r.Kind == RecipeMCP || r.PKCE == nil || *r.PKCE
}

// TokenAuthMethod is the token endpoint's client authentication.
func (r ConnectionRecipe) TokenAuthMethod() string {
	if r.TokenAuth == "" {
		return TokenAuthBasic
	}
	return r.TokenAuth
}

// Offers is whether the recipe offers scope: it lists it, or lists none.
func (r ConnectionRecipe) Offers(scope string) bool {
	return len(r.Scopes) == 0 || slices.Contains(r.Scopes, scope)
}

// Complete is whether a flow can start from the recipe: an oauth2 recipe
// with its client id, an mcp recipe with its URL.
func (r ConnectionRecipe) Complete() bool {
	if r.Kind == RecipeMCP {
		return strings.TrimSpace(r.URL) != ""
	}
	return strings.TrimSpace(r.ClientID) != "" && r.AuthorizeURL != "" && r.TokenURL != ""
}

// Validate checks a recipe before it is put.
func (r ConnectionRecipe) Validate() error {
	var ds []Detail
	if !ValidRecipeName(r.Name) {
		ds = append(ds, FieldDetail("name", "format", "a recipe's name: a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-'"))
	}
	url := func(field, v string, required bool) {
		switch {
		case strings.TrimSpace(v) == "":
			if required {
				ds = append(ds, FieldDetail(field, "required", "an "+r.Kind+" recipe names its "+strings.ReplaceAll(field, "_", " ")))
			}
		case !httpURL(v):
			ds = append(ds, FieldDetail(field, "format.url", "an absolute http or https URL"))
		}
	}
	switch r.Kind {
	case RecipeOAuth2:
		url("authorize_url", r.AuthorizeURL, true)
		url("token_url", r.TokenURL, true)
		url("revoke_url", r.RevokeURL, false)
		if strings.TrimSpace(r.ClientID) == "" {
			ds = append(ds, FieldDetail("client_id", "required", "an oauth2 recipe names the client registered at the provider"))
		}
	case RecipeMCP:
		url("url", r.URL, true)
	default:
		ds = append(ds, FieldDetail("kind", "enum", "a recipe's kind is oauth2 or mcp"))
	}
	if r.ClientSecret != "" && !IsSecretRef(r.ClientSecret) {
		ds = append(ds, FieldDetail("client_secret", "reference",
			"a client secret is a reference (secret:<name> to a record of the secret plane, or ${NAME}), never the secret itself"))
	}
	ds = append(ds, NodeSecretRefDetails("client_secret", r.ClientSecret)...)
	switch r.TokenAuth {
	case "", TokenAuthBasic, TokenAuthPost:
	default:
		ds = append(ds, FieldDetail("token_auth", "enum", "token_auth is basic or post"))
	}
	seen := map[string]bool{}
	for i, s := range r.Scopes {
		at := fmt.Sprintf("scopes[%d]", i)
		switch {
		case !ValidOAuthScope(s):
			ds = append(ds, FieldDetail(at, "format", "a scope is printable, with no space or quote"))
		case seen[s]:
			ds = append(ds, FieldDetail(at, "duplicate", fmt.Sprintf("scope %q is listed twice", s)))
		}
		seen[s] = true
	}
	for k := range r.AuthorizeParams {
		if strings.TrimSpace(k) == "" {
			ds = append(ds, FieldDetail("authorize_params", "format", "a parameter has a name"))
		}
	}
	if len(ds) > 0 {
		return Invalid("invalid connection recipe", ds...)
	}
	return nil
}

// ValidOAuthScope is RFC 6749 §3.3's scope token: printable ASCII but for
// space, '"' and '\'.
func ValidOAuthScope(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < 0x21 || c > 0x7e || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

func httpURL(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}
