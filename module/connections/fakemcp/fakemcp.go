// Package fakemcp is an MCP server and its authorization server in
// process, for the connections tests (docs/2026-11-10-design-connections.md §9 N3):
// the MCP server's protected-resource metadata (RFC 9728), the
// authorization server's metadata (RFC 8414), dynamic client registration
// (RFC 7591), an authorize step a test consents at as a person, a token
// endpoint for public clients that checks PKCE (S256) and the resource
// indicator (RFC 8707), refresh and revocation; and the MCP server itself
// over streamable HTTP, which checks the bearer on every request (a
// session is its first bearer's, and a request with another is refused)
// and serves two tools: whoami, answering whom the bearer belongs to, and
// searchJiraIssuesUsingJql (the name of Atlassian's), answering the issues
// a test gave that person (SetIssues).
// Reached through Transport, never a socket.
package fakemcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/loaapp/arbor/domain"
)

// The fake's origins: the MCP server's (its endpoint MCPURL) and the
// authorization server's (its issuer Issuer).
const (
	MCPOrigin = "https://mcp.fake.invalid"
	MCPURL    = MCPOrigin + "/v1/mcp"
	Issuer    = "https://auth.mcp.fake.invalid"
	// MetadataURL is the MCP server's protected-resource metadata (RFC
	// 9728 §3.1: the well-known path inserted before the resource's path).
	MetadataURL = MCPOrigin + "/.well-known/oauth-protected-resource/v1/mcp"
)

type client struct {
	redirects []string
	name      string
}

type grant struct {
	clientID, redirect, challenge, subject, resource string
	scopes                                           []string
}

// Fake is the MCP server and its authorization server. Safe for concurrent
// use.
type Fake struct {
	// RefuseRegistration makes the registration endpoint refuse (400
	// invalid_client_metadata); NoRegistration leaves it out of the
	// metadata.
	RefuseRegistration bool
	NoRegistration     bool
	// TokenTTL is an access token's life (0: an hour).
	TokenTTL time.Duration

	clock domain.Clock
	mcp   http.Handler

	mu       sync.Mutex
	n        int
	clients  map[string]client
	codes    map[string]grant
	access   map[string]grant
	refresh  map[string]grant
	expiry   map[string]time.Time
	revoked  map[string]bool
	sessions map[string]string // MCP session id → the subject it was opened for
	issues   map[string][]JiraIssue
	seen     []Request
	calls    map[string]int
}

// JiraIssue is one issue the fake's search answers.
type JiraIssue struct {
	Key     string `json:"key"`
	Summary string `json:"summary"`
	Status  string `json:"status"`
}

// SetIssues gives subject the issues searchJiraIssuesUsingJql answers
// them, whatever the query.
func (f *Fake) SetIssues(subject string, issues ...JiraIssue) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issues[subject] = slices.Clone(issues)
}

// Request is one request the MCP server took: the method, the subject
// its bearer belongs to ("" for none), the MCP session, and its status.
type Request struct {
	Method  string
	Subject string
	Session string
	Status  int
}

// New is a fake whose tokens expire on clock.
func New(clock domain.Clock) *Fake {
	f := &Fake{clock: clock, clients: map[string]client{}, codes: map[string]grant{}, access: map[string]grant{}, refresh: map[string]grant{},
		expiry: map[string]time.Time{}, revoked: map[string]bool{}, sessions: map[string]string{}, calls: map[string]int{},
		issues: map[string][]JiraIssue{}}
	f.mcp = mcp.NewStreamableHTTPHandler(f.serverFor, &mcp.StreamableHTTPOptions{JSONResponse: true, DisableLocalhostProtection: true})
	return f
}

// Recipe is an mcp recipe for the fake's server, named name: its URL only,
// the rest discovered.
func Recipe(name string) domain.ConnectionRecipe {
	return domain.ConnectionRecipe{Name: name, Kind: domain.RecipeMCP, URL: MCPURL}
}

// Transport reaches the fake in process.
func (f *Fake) Transport() http.RoundTripper { return inproc{h: f} }

// Calls is how often an endpoint was called: "register", "token",
// "refresh", "revoke".
func (f *Fake) Calls(endpoint string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[endpoint]
}

// Clients is the registered clients' ids.
func (f *Fake) Clients() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for id := range f.clients {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// Requests is every request the MCP server took, in order.
func (f *Fake) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

// Invalidate makes every access token of subject refused, as a downstream
// that revoked them would (a 401 on the next request).
func (f *Fake) Invalidate(subject string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for tok, g := range f.access {
		if g.subject == subject {
			f.revoked[tok] = true
		}
	}
}

// Issue mints an access token for subject directly, as if the flow had
// run: for a test of a client that holds tokens it did not obtain itself.
func (f *Fake) Issue(subject string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	tok := fmt.Sprintf("fake-mcp-access-%d", f.n)
	ttl := f.TokenTTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	f.access[tok], f.expiry[tok] = grant{subject: subject, resource: MCPURL}, f.clock.Now().Add(ttl)
	return tok
}

// Live reports whether token is an access token the fake would take now.
func (f *Fake) Live(token string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.liveLocked(token)
}

func (f *Fake) liveLocked(token string) bool {
	g, ok := f.access[token]
	return ok && !f.revoked[token] && f.clock.Now().Before(f.expiry[token]) && g.resource == MCPURL
}

// Consent is the person's browser at the authorize URL: the fake checks
// the client is registered with the redirect, the S256 challenge and the
// resource, mints a code for subject, and answers the redirect back.
func (f *Fake) Consent(authorizeURL, subject string) (string, error) {
	u, err := url.Parse(authorizeURL)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(authorizeURL, Issuer+"/authorize?") {
		return "", fmt.Errorf("fakemcp: not the fake's authorize URL")
	}
	q := u.Query()
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.clients[q.Get("client_id")]
	switch {
	case !ok:
		return "", fmt.Errorf("fakemcp: client %q is not registered", q.Get("client_id"))
	case !slices.Contains(c.redirects, q.Get("redirect_uri")):
		return "", fmt.Errorf("fakemcp: redirect %q is not the client's", q.Get("redirect_uri"))
	case q.Get("response_type") != "code":
		return "", fmt.Errorf("fakemcp: response_type is code")
	case q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256":
		return "", fmt.Errorf("fakemcp: a S256 PKCE challenge is required")
	case q.Get("resource") != MCPURL:
		return "", fmt.Errorf("fakemcp: the resource indicator is %q, not the server's", q.Get("resource"))
	}
	f.n++
	code := fmt.Sprintf("fake-mcp-code-%d", f.n)
	f.codes[code] = grant{clientID: q.Get("client_id"), redirect: q.Get("redirect_uri"), challenge: q.Get("code_challenge"), subject: subject,
		resource: q.Get("resource"), scopes: strings.Fields(q.Get("scope"))}
	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		return "", err
	}
	bq := back.Query()
	bq.Set("code", code)
	bq.Set("state", q.Get("state"))
	back.RawQuery = bq.Encode()
	return back.String(), nil
}

// ServeHTTP is both origins.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Host == hostOf(MCPOrigin) && r.URL.Path == "/.well-known/oauth-protected-resource/v1/mcp":
		writeJSON(w, http.StatusOK, map[string]any{"resource": MCPURL, "authorization_servers": []string{Issuer}, "bearer_methods_supported": []string{"header"},
			"scopes_supported": []string{"read:me"}})
	case r.Host == hostOf(MCPOrigin) && r.URL.Path == "/v1/mcp":
		f.serveMCP(w, r)
	case r.Host == hostOf(Issuer) && r.URL.Path == "/.well-known/oauth-authorization-server":
		md := map[string]any{"issuer": Issuer, "authorization_endpoint": Issuer + "/authorize", "token_endpoint": Issuer + "/token",
			"revocation_endpoint": Issuer + "/revoke", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
			"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"}}
		if !f.NoRegistration {
			md["registration_endpoint"] = Issuer + "/register"
		}
		writeJSON(w, http.StatusOK, md)
	case r.Host == hostOf(Issuer) && r.URL.Path == "/register" && r.Method == http.MethodPost:
		f.register(w, r)
	case r.Host == hostOf(Issuer) && r.URL.Path == "/token" && r.Method == http.MethodPost:
		f.token(w, r)
	case r.Host == hostOf(Issuer) && r.URL.Path == "/revoke" && r.Method == http.MethodPost:
		f.revoke(w, r)
	default:
		http.NotFound(w, r)
	}
}

func hostOf(origin string) string { return strings.TrimPrefix(origin, "https://") }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func (f *Fake) register(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RedirectURIs []string `json:"redirect_uris"`
		ClientName   string   `json:"client_name"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
		GrantTypes   []string `json:"grant_types"`
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["register"]++
	if f.RefuseRegistration {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "this server registers no clients dynamically")
		return
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.RedirectURIs) == 0 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris is required")
		return
	}
	if in.AuthMethod != "none" {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "only public clients (token_endpoint_auth_method none) register here")
		return
	}
	f.n++
	id := fmt.Sprintf("fake-mcp-client-%d", f.n)
	f.clients[id] = client{redirects: in.RedirectURIs, name: in.ClientName}
	writeJSON(w, http.StatusCreated, map[string]any{"client_id": id, "redirect_uris": in.RedirectURIs, "token_endpoint_auth_method": "none",
		"grant_types": in.GrantTypes, "client_name": in.ClientName})
}

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (f *Fake) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "a form body")
		return
	}
	form := r.PostForm
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, _, basic := r.BasicAuth(); basic || form.Get("client_secret") != "" {
		oauthError(w, http.StatusUnauthorized, "invalid_client", "a public client sends no secret")
		return
	}
	if _, ok := f.clients[form.Get("client_id")]; !ok {
		oauthError(w, http.StatusUnauthorized, "invalid_client", "unknown client")
		return
	}
	if form.Get("resource") != MCPURL {
		oauthError(w, http.StatusBadRequest, "invalid_target", "the resource indicator names no resource of this server")
		return
	}
	var g grant
	switch form.Get("grant_type") {
	case "authorization_code":
		f.calls["token"]++
		got, ok := f.codes[form.Get("code")]
		delete(f.codes, form.Get("code"))
		switch {
		case !ok:
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is unknown or used")
			return
		case got.clientID != form.Get("client_id") || got.redirect != form.Get("redirect_uri"):
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is another client's or another redirect's")
			return
		case challengeOf(form.Get("code_verifier")) != got.challenge:
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the PKCE verifier does not match the challenge")
			return
		}
		g = got
	case "refresh_token":
		f.calls["refresh"]++
		got, ok := f.refresh[form.Get("refresh_token")]
		if !ok || f.revoked[form.Get("refresh_token")] {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token is unknown or revoked")
			return
		}
		delete(f.refresh, form.Get("refresh_token"))
		g = got
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "authorization_code or refresh_token")
		return
	}
	f.n++
	access, refresh := fmt.Sprintf("fake-mcp-access-%d", f.n), fmt.Sprintf("fake-mcp-refresh-%d", f.n)
	ttl := f.TokenTTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	f.access[access], f.refresh[refresh], f.expiry[access] = g, g, f.clock.Now().Add(ttl)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int(ttl / time.Second), "refresh_token": refresh,
		"scope": strings.Join(g.scopes, " ")})
}

func (f *Fake) revoke(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["revoke"]++
	tok := r.PostForm.Get("token")
	f.revoked[tok] = true
	if g, ok := f.refresh[tok]; ok {
		for a, ag := range f.access {
			if ag.subject == g.subject {
				f.revoked[a] = true
			}
		}
	}
	w.WriteHeader(http.StatusOK)
}

// subjectKey carries the bearer's subject to the server a request opens.
type subjectKey struct{}

// serveMCP checks the bearer on every request, then serves the MCP
// endpoint: an unknown, expired or revoked bearer is 401 with the
// metadata's URL (RFC 9728 §5.1), a session another bearer's subject
// opened is 403.
func (f *Fake) serveMCP(w http.ResponseWriter, r *http.Request) {
	bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	session := r.Header.Get("Mcp-Session-Id")
	f.mu.Lock()
	live := bearer != "" && f.liveLocked(bearer)
	subject := ""
	if live {
		subject = f.access[bearer].subject
	}
	status := http.StatusOK
	switch {
	case !live:
		status = http.StatusUnauthorized
	case session != "" && f.sessions[session] != "" && f.sessions[session] != subject:
		status = http.StatusForbidden
	}
	f.seen = append(f.seen, Request{Method: r.Method, Subject: subject, Session: session, Status: status})
	f.mu.Unlock()
	switch status {
	case http.StatusUnauthorized:
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", resource_metadata="`+MetadataURL+`"`)
		http.Error(w, "the bearer is missing, unknown, expired or revoked", http.StatusUnauthorized)
		return
	case http.StatusForbidden:
		http.Error(w, "this session is another person's", http.StatusForbidden)
		return
	}
	rec := &sessionRecorder{ResponseWriter: w}
	f.mcp.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), subjectKey{}, subject)))
	if id := rec.Header().Get("Mcp-Session-Id"); id != "" && session == "" {
		f.mu.Lock()
		f.sessions[id] = subject
		f.mu.Unlock()
	}
}

// sessionRecorder lets serveMCP read the session id a response named.
type sessionRecorder struct{ http.ResponseWriter }

func (s *sessionRecorder) Flush() {
	if fl, ok := s.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

// serverFor is the MCP server of a request: its whoami answers the subject
// whose bearer opened the session.
func (f *Fake) serverFor(r *http.Request) *mcp.Server {
	subject, _ := r.Context().Value(subjectKey{}).(string)
	s := mcp.NewServer(&mcp.Implementation{Name: "fakemcp", Version: "1"}, nil)
	s.AddTool(&mcp.Tool{Name: "whoami", Description: "Who the caller is at the fake service.", InputSchema: json.RawMessage(`{"type":"object"}`),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{StructuredContent: map[string]any{"subject": subject}}, nil
		})
	s.AddTool(&mcp.Tool{Name: "searchJiraIssuesUsingJql", Description: "Search the caller's Jira issues with JQL.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"jql":{"type":"string"}},"required":["jql"]}`),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			f.mu.Lock()
			issues := slices.Clone(f.issues[subject])
			f.mu.Unlock()
			if issues == nil {
				issues = []JiraIssue{}
			}
			return &mcp.CallToolResult{StructuredContent: map[string]any{"issues": issues, "total": len(issues)}}, nil
		})
	return s
}
