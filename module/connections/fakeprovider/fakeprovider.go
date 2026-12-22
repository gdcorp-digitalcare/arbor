// Package fakeprovider is an OAuth 2.1 authorization server in process,
// for the connections module's tests (docs/2026-11-10-design-connections.md §9 N2):
// an authorize endpoint that records the PKCE challenge and answers a code
// by redirect, a token endpoint that checks the client's authentication,
// the grant, the redirect URI and the PKCE verifier and answers an access
// and a refresh token expiring on the injected clock, a refresh grant, a
// revocation endpoint (RFC 7009), and an error mode per endpoint. It is
// reached through Transport, never a socket: no test reaches the network.
package fakeprovider

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Base is the fake's origin: its endpoints are Base + /authorize, /token,
// /revoke.
const Base = "https://auth.fake.invalid"

// The endpoints an error mode names.
const (
	Authorize = "authorize"
	Token     = "token"
	Refresh   = "refresh"
	Revoke    = "revoke"
)

// Failure is how an endpoint fails while armed: an HTTP status and the
// OAuth error and description it answers (authorize redirects with them).
type Failure struct {
	Status      int
	Error       string
	Description string
}

type grant struct {
	clientID, redirectURI, challenge, subject string
	scopes                                    []string
}

// Provider is the fake. Safe for concurrent use.
type Provider struct {
	ClientID     string
	ClientSecret string
	// AuthMethod is the client authentication the token endpoint takes
	// (domain.TokenAuthBasic, the default, or TokenAuthPost).
	AuthMethod string
	// TokenTTL is an access token's life (0: an hour); NoRefresh answers
	// no refresh token.
	TokenTTL  time.Duration
	NoRefresh bool

	clock domain.Clock

	mu       sync.Mutex
	n        int
	codes    map[string]grant
	refresh  map[string]grant
	access   map[string]grant
	expiry   map[string]time.Time
	revoked  []string
	failures map[string]Failure
	calls    map[string]int
}

// New is a fake whose client is (clientID, secret), its tokens expiring on
// clock.
func New(clock domain.Clock, clientID, secret string) *Provider {
	return &Provider{ClientID: clientID, ClientSecret: secret, clock: clock,
		codes: map[string]grant{}, refresh: map[string]grant{}, access: map[string]grant{}, expiry: map[string]time.Time{}, failures: map[string]Failure{}, calls: map[string]int{}}
}

// Recipe is an oauth2 recipe for the fake, named name, its client secret
// the reference given, PKCE on.
func (p *Provider) Recipe(name, secretRef string) domain.ConnectionRecipe {
	return domain.ConnectionRecipe{Name: name, Kind: domain.RecipeOAuth2,
		AuthorizeURL: Base + "/authorize", TokenURL: Base + "/token", RevokeURL: Base + "/revoke",
		ClientID: p.ClientID, ClientSecret: secretRef, TokenAuth: p.AuthMethod,
		Scopes: []string{"read:jira-work", "write:jira-work", "offline_access"}}
}

// Fail arms an endpoint's failure until Heal.
func (p *Provider) Fail(endpoint string, f Failure) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failures[endpoint] = f
}

// Heal disarms an endpoint's failure.
func (p *Provider) Heal(endpoint string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.failures, endpoint)
}

// Calls is how often an endpoint was called (Token: the code exchanges;
// Refresh: the refresh grants).
func (p *Provider) Calls(endpoint string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[endpoint]
}

// Revoked is the tokens revoked, in order.
func (p *Provider) Revoked() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.revoked)
}

// Live reports whether token is an access token the fake issued, not
// revoked and not expired on the fake's clock: what a downstream API would
// accept.
func (p *Provider) Live(token string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.access[token]
	return ok && !slices.Contains(p.revoked, token) && p.clock.Now().Before(p.expiry[token])
}

// SubjectOf is the person an access token was issued to ("" for none).
func (p *Provider) SubjectOf(token string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.access[token].subject
}

// Transport reaches the fake in process.
func (p *Provider) Transport() http.RoundTripper { return transport{p} }

type transport struct{ p *Provider }

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasPrefix(r.URL.String(), Base+"/") {
		return nil, fmt.Errorf("fakeprovider: %s is not the fake's", r.URL.Host)
	}
	w := httptest.NewRecorder()
	t.p.ServeHTTP(w, r)
	return w.Result(), nil
}

// Consent is the person's browser at the authorize URL: the fake checks it
// (the client, the response type, a PKCE challenge), mints a code for
// subject, and answers the redirect: the callback URL with the code and the
// state, or with the armed authorize failure's error.
func (p *Provider) Consent(authorizeURL, subject string) (string, error) {
	u, err := url.Parse(authorizeURL)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(authorizeURL, Base+"/authorize") {
		return "", fmt.Errorf("fakeprovider: not the fake's authorize URL")
	}
	q := u.Query()
	redirect, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || q.Get("redirect_uri") == "" {
		return "", fmt.Errorf("fakeprovider: no redirect_uri")
	}
	switch {
	case q.Get("client_id") != p.ClientID:
		return "", fmt.Errorf("fakeprovider: unknown client")
	case q.Get("response_type") != "code":
		return "", fmt.Errorf("fakeprovider: response_type is code")
	case q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256":
		return "", fmt.Errorf("fakeprovider: OAuth 2.1 needs a S256 PKCE challenge")
	}
	back := redirect.Query()
	back.Set("state", q.Get("state"))
	p.mu.Lock()
	p.calls[Authorize]++
	if f, ok := p.failures[Authorize]; ok {
		p.mu.Unlock()
		back.Set("error", f.Error)
		back.Set("error_description", f.Description)
		redirect.RawQuery = back.Encode()
		return redirect.String(), nil
	}
	p.n++
	code := fmt.Sprintf("fake-code-%d", p.n)
	p.codes[code] = grant{clientID: q.Get("client_id"), redirectURI: q.Get("redirect_uri"), challenge: q.Get("code_challenge"),
		subject: subject, scopes: strings.Fields(q.Get("scope"))}
	p.mu.Unlock()
	back.Set("code", code)
	redirect.RawQuery = back.Encode()
	return redirect.String(), nil
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": desc})
}

// ServeHTTP is the token and revocation endpoints.
func (p *Provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "POST only")
		return
	}
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "a form body")
		return
	}
	if !p.clientAuthenticated(r) {
		oauthError(w, http.StatusUnauthorized, "invalid_client", "the client did not authenticate")
		return
	}
	switch r.URL.Path {
	case "/token":
		p.token(w, r)
	case "/revoke":
		p.revoke(w, r)
	default:
		oauthError(w, http.StatusNotFound, "invalid_request", "no such endpoint")
	}
}

func (p *Provider) clientAuthenticated(r *http.Request) bool {
	eq := func(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
	if p.AuthMethod == domain.TokenAuthPost {
		_, basic, _ := r.BasicAuth()
		return basic == "" && eq(r.PostForm.Get("client_id"), p.ClientID) && eq(r.PostForm.Get("client_secret"), p.ClientSecret)
	}
	id, secret, ok := r.BasicAuth()
	return ok && r.PostForm.Get("client_secret") == "" && eq(id, url.QueryEscape(p.ClientID)) && eq(secret, url.QueryEscape(p.ClientSecret))
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	form := r.PostForm
	endpoint := Token
	if form.Get("grant_type") == "refresh_token" {
		endpoint = Refresh
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls[endpoint]++
	if f, ok := p.failures[endpoint]; ok {
		oauthError(w, f.Status, f.Error, f.Description)
		return
	}
	var g grant
	switch endpoint {
	case Token:
		if form.Get("grant_type") != "authorization_code" {
			oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "authorization_code or refresh_token")
			return
		}
		code := form.Get("code")
		got, ok := p.codes[code]
		delete(p.codes, code) // a code is used once
		switch {
		case !ok:
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is unknown or used")
			return
		case form.Get("redirect_uri") != got.redirectURI:
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the redirect URI is not the authorize request's")
			return
		case challengeOf(form.Get("code_verifier")) != got.challenge:
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the PKCE verifier does not match the challenge")
			return
		}
		g = got
	case Refresh:
		got, ok := p.refresh[form.Get("refresh_token")]
		if !ok || slices.Contains(p.revoked, form.Get("refresh_token")) {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token is unknown or revoked")
			return
		}
		delete(p.refresh, form.Get("refresh_token")) // rotated
		g = got
	}
	p.n++
	access := fmt.Sprintf("fake-access-%d", p.n)
	p.access[access] = g
	ttl := p.TokenTTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	p.expiry[access] = p.clock.Now().Add(ttl)
	body := map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int(ttl / time.Second), "scope": strings.Join(g.scopes, " ")}
	if !p.NoRefresh {
		refresh := fmt.Sprintf("fake-refresh-%d", p.n)
		p.refresh[refresh] = g
		body["refresh_token"] = refresh
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(body)
}

func (p *Provider) revoke(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls[Revoke]++
	if f, ok := p.failures[Revoke]; ok {
		oauthError(w, f.Status, f.Error, f.Description)
		return
	}
	tok := r.PostForm.Get("token")
	p.revoked = append(p.revoked, tok)
	// revoking a refresh token revokes the grant's access tokens too
	if g, ok := p.refresh[tok]; ok {
		for a, ag := range p.access {
			if ag.subject == g.subject {
				p.revoked = append(p.revoked, a)
			}
		}
	}
	w.WriteHeader(http.StatusOK)
}

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
