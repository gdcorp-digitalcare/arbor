package connections

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Token is a holder's token record: the secret plane's value under the
// connection's name at the holder's scope, as JSON. It prints as a
// placeholder, so a log line or an error that names one by mistake carries
// no token.
type Token struct {
	Access     string    `json:"access"`
	Refresh    string    `json:"refresh,omitempty"`
	ExpiresAt  time.Time `json:"expires_at,omitzero"`
	Scopes     []string  `json:"scopes"`
	ObtainedAt time.Time `json:"obtained_at"`
}

const tokenShown = "[connection token]"

func (Token) String() string            { return tokenShown }
func (Token) GoString() string          { return tokenShown }
func (Token) LogValue() slog.Value      { return slog.StringValue(tokenShown) }
func (t Token) live(now time.Time) bool { return t.ExpiresAt.IsZero() || now.Before(t.ExpiresAt) }

// The flow's codes.
const (
	// CodeNotConnected is a holder's connection that is not authorized, or
	// whose authorization expired (a refresh the provider refused): the
	// holder authorizes again.
	CodeNotConnected = "not_found.connection"
	// CodeProvider is the provider refusing a code exchange or a refresh,
	// or not answering: the edge answers it 502, with the provider's words.
	CodeProvider = domain.CodeConnectionProvider
	// CodeRecipe is a recipe a flow cannot start from (a template with no
	// client; an mcp recipe its node has not registered with yet).
	CodeRecipe = "unavailable.connection_recipe"
	// CodePublicURL is a node with no public URL: no provider can reach
	// its callback.
	CodePublicURL = "unavailable.public_url"
	// CodeRefreshing is a token another node is refreshing, already
	// expired: retry.
	CodeRefreshing = "unavailable.connection_refreshing"
)

// NotConnected is the error for a connection the holder has not
// authorized, or whose authorization expired.
func NotConnected(name string, expired bool) error {
	why := "is not authorized for this holder: authorize it"
	if expired {
		why = "expired (the provider refused its refresh): authorize it again"
	}
	return domain.New(CodeNotConnected, "connection "+name+" "+why).WithRetryable(false)
}

// AuthorizeCmd starts a holder's authorization of a declared connection:
// the declaration (its recipe, its scopes), the session it was asked from
// (the record of where the flow began; "" for none) and where the
// callback sends the person after (an absolute http or https URL; "" for
// the plain "connected" answer).
type AuthorizeCmd struct {
	Holder   Holder
	Name     string
	Decl     domain.ConnectionDecl
	Session  string
	ReturnTo string
}

// Authorization is where the person goes to authorize: the provider's
// authorize URL with the client, the scopes, the PKCE challenge, the state
// and the callback; the state (also in the URL); when it expires.
type Authorization struct {
	URL       string    `json:"url"`
	State     string    `json:"state"`
	ExpiresAt time.Time `json:"expires_at"`
}

// endpoints is where a recipe's flow goes.
type endpoints struct {
	authorize, token, revoke string
	clientID, secretRef      string
	tokenAuth                string // basic | post | "" (a public client: its id in the body)
	pkce                     bool
	params                   map[string]string
	resource                 string // RFC 8707's resource indicator (mcp)
}

func endpointsOf(r domain.ConnectionRecipe) (endpoints, error) {
	switch r.Kind {
	case domain.RecipeOAuth2:
		if !r.Complete() {
			return endpoints{}, domain.New(CodeRecipe, fmt.Sprintf("recipe %q has no client yet: an admin completes it with the client registered at the provider (arbor admin recipe set %s --client-id … --client-secret secret:…)", r.Name, r.Name)).WithRetryable(false)
		}
		auth := r.TokenAuthMethod()
		if r.ClientSecret == "" {
			auth = ""
		}
		return endpoints{authorize: r.AuthorizeURL, token: r.TokenURL, revoke: r.RevokeURL, clientID: r.ClientID, secretRef: r.ClientSecret,
			tokenAuth: auth, pkce: r.UsesPKCE(), params: r.AuthorizeParams}, nil
	case domain.RecipeMCP:
		c := r.Client
		if c == nil || c.ClientID == "" || c.AuthorizeURL == "" || c.TokenURL == "" {
			return endpoints{}, domain.New(CodeRecipe, fmt.Sprintf("recipe %q is an MCP server's: the node discovers its authorization server and registers with it on first use, which this node has not done yet", r.Name)).WithRetryable(false)
		}
		return endpoints{authorize: c.AuthorizeURL, token: c.TokenURL, revoke: c.RevokeURL, clientID: c.ClientID, pkce: true, resource: r.URL}, nil
	}
	return endpoints{}, domain.New(CodeRecipe, fmt.Sprintf("recipe %q has kind %q, which this node does not run", r.Name, r.Kind)).WithRetryable(false)
}

// StateID is a state's digest, the key it is stored under.
func StateID(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}

func (m *Module) random(n int) (string, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(m.d.Entropy, b); err != nil {
		return "", domain.Internal("connections: draw entropy", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func verifierID(id string) string { return "connections_state/" + id }

// CallbackURL is the node's callback, "" when the node has no public URL.
func (m *Module) CallbackURL() string {
	if m.d.PublicURL == "" {
		return ""
	}
	return m.d.PublicURL + CallbackPath
}

// Authorize starts cmd's flow: a state (stored by its digest, ten minutes)
// and a PKCE verifier (sealed under the app's scope), and the URL the
// person opens. Refused when the node has no public URL, the recipe is
// absent or cannot start a flow, or the holder is malformed.
func (m *Module) Authorize(ctx context.Context, cmd AuthorizeCmd) (Authorization, error) {
	if err := cmd.Holder.Check(); err != nil {
		return Authorization{}, err
	}
	if !domain.ValidConnectionName(cmd.Name) {
		return Authorization{}, domain.Invalid("invalid connection name", domain.FieldDetail("name", "format", "a connection's name"))
	}
	if err := checkReturnTo(cmd.ReturnTo); err != nil {
		return Authorization{}, err
	}
	callback := m.CallbackURL()
	if callback == "" {
		return Authorization{}, domain.New(CodePublicURL, "this node has no public URL, so a provider cannot reach its callback: start it with --public-url (ARBOR_PUBLIC_URL), and register <public-url>"+CallbackPath+" at the provider").WithRetryable(false)
	}
	recipe, err := m.d.Recipes.GetConnectionRecipe(ctx, cmd.Decl.Provider)
	if err != nil {
		return Authorization{}, err
	}
	if recipe.Kind == domain.RecipeMCP && (recipe.Client == nil || recipe.Client.ClientID == "") {
		// an MCP server's recipe registers on its first authorize
		if recipe, err = m.Register(ctx, recipe.Name, ""); err != nil {
			return Authorization{}, err
		}
	}
	ep, err := endpointsOf(recipe)
	if err != nil {
		return Authorization{}, err
	}
	state, err := m.random(32)
	if err != nil {
		return Authorization{}, err
	}
	now := m.d.Clock.Now().UTC()
	st := State{ID: StateID(state), Holder: cmd.Holder, Name: cmd.Name, Provider: recipe.Name, Session: cmd.Session, Scopes: slices.Clone(cmd.Decl.Scopes),
		RedirectURI: callback, ReturnTo: cmd.ReturnTo, CreatedAt: now, ExpiresAt: now.Add(m.d.StateTTL)}
	q := url.Values{}
	if ep.pkce {
		verifier, err := m.random(32)
		if err != nil {
			return Authorization{}, err
		}
		if st.Verifier, err = m.d.Cipher.Encrypt(ctx, domain.AppScope(cmd.Holder.App), verifierID(st.ID), []byte(verifier)); err != nil {
			return Authorization{}, err
		}
		q.Set("code_challenge", challengeOf(verifier))
		q.Set("code_challenge_method", "S256")
	}
	u, err := url.Parse(ep.authorize)
	if err != nil {
		return Authorization{}, domain.Internal("connections: the recipe's authorize URL", err)
	}
	for k, vs := range u.Query() {
		q[k] = vs
	}
	for k, v := range ep.params {
		q.Set(k, v)
	}
	q.Set("response_type", "code")
	q.Set("client_id", ep.clientID)
	q.Set("redirect_uri", callback)
	q.Set("state", state)
	if len(cmd.Decl.Scopes) > 0 {
		q.Set("scope", strings.Join(cmd.Decl.Scopes, " "))
	}
	if ep.resource != "" {
		q.Set("resource", ep.resource)
	}
	u.RawQuery = q.Encode()
	if err := m.d.Store.PutState(ctx, st); err != nil {
		return Authorization{}, err
	}
	return Authorization{URL: u.String(), State: state, ExpiresAt: st.ExpiresAt}, nil
}

func checkReturnTo(v string) error {
	if v == "" {
		return nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return domain.Invalid("return_to is an absolute http or https URL", domain.FieldDetail("return_to", "format.url", "where the callback sends the person after"))
	}
	return nil
}

// CallbackCmd is what the provider's redirect carried: a code and the
// state, or the provider's error and its description.
type CallbackCmd struct {
	Code             string
	State            string
	Error            string
	ErrorDescription string
}

// Connected is a finished authorization: whose, which, where the person
// goes next.
type Connected struct {
	Holder    Holder
	Name      string
	Session   string
	ReturnTo  string
	Scopes    []string
	ExpiresAt time.Time
	// Answered is how many held calls waiting on the holder's connection
	// the callback answered (Deps.Answer), Unanswered how many it could not
	// (answered or timed out meanwhile, their session gone).
	Answered, Unanswered int
}

// Callback finishes a flow: the state taken (once; not_found.connection_state
// when unknown or expired), the code exchanged at the token endpoint with
// the verifier, the token record written to the plane at the holder's
// scope (Put the first time, Rotate after), the status written. A provider
// that refuses, or redirected with an error, is CodeProvider with its
// words, never the code.
func (m *Module) Callback(ctx context.Context, cmd CallbackCmd) (Connected, error) {
	if cmd.State == "" {
		return Connected{}, StateNotFound()
	}
	now := m.d.Clock.Now().UTC()
	st, err := m.d.Store.TakeState(ctx, StateID(cmd.State), now)
	if err != nil {
		return Connected{}, err
	}
	out := Connected{Holder: st.Holder, Name: st.Name, Session: st.Session, ReturnTo: st.ReturnTo}
	if cmd.Error != "" {
		return out, providerError("the provider refused the authorization", cmd.Error, cmd.ErrorDescription, cmd.Code)
	}
	if cmd.Code == "" {
		return out, domain.Invalid("the provider's redirect carried no code", domain.FieldDetail("code", "required", "the authorization code"))
	}
	_, ep, secret, err := m.clientOf(ctx, st.Holder, st.Provider)
	if err != nil {
		return out, err
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {cmd.Code}, "redirect_uri": {st.RedirectURI}}
	var verifier string
	if len(st.Verifier.Data) > 0 || st.Verifier.KeyID != "" {
		v, err := m.d.Cipher.Decrypt(ctx, domain.AppScope(st.Holder.App), verifierID(st.ID), st.Verifier)
		if err != nil {
			return out, err
		}
		verifier = string(v)
		form.Set("code_verifier", verifier)
	}
	if ep.resource != "" {
		form.Set("resource", ep.resource)
	}
	tok, err := m.exchange(ctx, ep, secret, form, "the provider refused the code exchange", cmd.Code, verifier)
	if err != nil {
		return out, err
	}
	if len(tok.Scopes) == 0 {
		tok.Scopes = slices.Clone(st.Scopes)
	}
	tok.ObtainedAt = now
	if err := m.writeToken(ctx, st.Holder, st.Name, tok); err != nil {
		return out, err
	}
	if err := m.d.Store.PutStatus(ctx, statusOf(st.Holder, st.Name, st.Provider, tok, now)); err != nil {
		return out, err
	}
	out.Scopes, out.ExpiresAt = tok.Scopes, tok.ExpiresAt
	m.d.Logger.InfoContext(ctx, "connections: authorized", slog.String("app", st.Holder.App), slog.String("holder", string(st.Holder.Kind)), slog.String("connection", st.Name))
	out.Answered, out.Unanswered = m.answerWaits(ctx, st.Holder, st.Name, now)
	return out, nil
}

// answerWaits answers every held call waiting on h's connection name (a
// hold the credential seam answered, recorded as a Wait): each a
// call_answer to its actor through Deps.Answer, whatever session the
// authorization was started from. A call that cannot be answered (it was
// answered, or timed out, or its session is gone) is logged and dropped:
// the connection stands either way.
func (m *Module) answerWaits(ctx context.Context, h Holder, name string, now time.Time) (answered, unanswered int) {
	if m.d.Answer == nil {
		return 0, 0
	}
	waits, err := m.d.Store.TakeWaits(ctx, h, name, now)
	if err != nil {
		m.d.Logger.WarnContext(ctx, "connections: the held calls waiting on the connection were not read; they wait until their timeout", slog.String("connection", name), slog.Any("error", err))
		return 0, 0
	}
	for _, w := range waits {
		if err := m.d.Answer(ctx, w); err != nil {
			unanswered++
			m.d.Logger.InfoContext(ctx, "connections: a held call waiting on the connection was not answered", slog.String("connection", name),
				slog.String("session", w.Session), slog.String("call", w.CallID), slog.String("why", domain.CodeOf(err)))
			continue
		}
		answered++
	}
	return answered, unanswered
}

func statusOf(h Holder, name, provider string, tok Token, now time.Time) Status {
	return Status{Holder: h, Name: name, Provider: provider, Scopes: slices.Clone(tok.Scopes), ObtainedAt: tok.ObtainedAt, ExpiresAt: tok.ExpiresAt,
		Refreshable: tok.Refresh != "", UpdatedAt: now}
}

// clientOf is the recipe named, its endpoints and its client secret resolved
// in the holder's app.
func (m *Module) clientOf(ctx context.Context, h Holder, provider string) (domain.ConnectionRecipe, endpoints, string, error) {
	recipe, err := m.d.Recipes.GetConnectionRecipe(ctx, provider)
	if err != nil {
		return recipe, endpoints{}, "", err
	}
	ep, err := endpointsOf(recipe)
	if err != nil {
		return recipe, ep, "", err
	}
	if ep.secretRef == "" {
		return recipe, ep, "", nil
	}
	if m.d.Resolve == nil {
		return recipe, ep, "", domain.Unavailable("connections: this node resolves no secret references", nil).WithRetryable(false)
	}
	secret, err := m.d.Resolve(ctx, domain.SecretContext{App: h.App}, ep.secretRef)
	if err != nil || secret == "" {
		return recipe, ep, "", domain.New(CodeRecipe, fmt.Sprintf("recipe %q's client secret (%s) does not resolve: set it (arbor admin secret set)", recipe.Name, ep.secretRef)).WithRetryable(false)
	}
	return recipe, ep, secret, nil
}

// writeToken is tok at the holder's scope: a rotation of the record there,
// or the first put.
func (m *Module) writeToken(ctx context.Context, h Holder, name string, tok Token) error {
	raw, err := json.Marshal(tok)
	if err != nil {
		return domain.Internal("connections: encode the token record", err)
	}
	_, err = m.d.Secrets.Rotate(ctx, h.Scope(), name, string(raw), m.d.By)
	if domain.HasCode(err, domain.CodeSecretNotFound) {
		_, err = m.d.Secrets.Put(ctx, h.Scope(), name, string(raw), m.d.By)
	}
	return err
}

func (m *Module) readToken(ctx context.Context, h Holder, name string) (Token, bool, error) {
	raw, _, err := m.d.Secrets.Value(ctx, h.Scope(), name)
	if domain.HasCode(err, domain.CodeSecretNotFound) {
		return Token{}, false, nil
	}
	if err != nil {
		return Token{}, false, err
	}
	var tok Token
	if err := json.Unmarshal([]byte(raw), &tok); err != nil {
		return Token{}, false, domain.Internal("connections: the token record does not decode", nil)
	}
	return tok, true, nil
}

// tokenAnswer is a token endpoint's answer (RFC 6749 §5.1).
type tokenAnswer struct {
	AccessToken  string          `json:"access_token"`
	RefreshToken string          `json:"refresh_token"`
	ExpiresIn    json.RawMessage `json:"expires_in"`
	Scope        string          `json:"scope"`
	Error        string          `json:"error"`
	Description  string          `json:"error_description"`
}

const maxAnswer = 1 << 20

// post sends form to an endpoint with the client's authentication.
func (m *Module) post(ctx context.Context, endpoint string, ep endpoints, secret string, form url.Values) (int, []byte, error) {
	switch ep.tokenAuth {
	case domain.TokenAuthPost:
		form.Set("client_id", ep.clientID)
		form.Set("client_secret", secret)
	case "":
		form.Set("client_id", ep.clientID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, domain.Internal("connections: the endpoint's request", nil)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if ep.tokenAuth == domain.TokenAuthBasic {
		req.SetBasicAuth(url.QueryEscape(ep.clientID), url.QueryEscape(secret))
	}
	resp, err := m.client.Do(req)
	if err != nil {
		// the transport's error names the endpoint, never the body
		return 0, nil, domain.New(CodeProvider, "the provider did not answer: "+redactURLError(err)).WithRetryable(true)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return 0, nil, domain.New(CodeProvider, "the provider's answer could not be read").WithRetryable(true)
	}
	return resp.StatusCode, body, nil
}

func redactURLError(err error) string {
	if ue, ok := err.(*url.Error); ok {
		return ue.Op + " " + ue.URL + ": " + ue.Err.Error()
	}
	return err.Error()
}

// exchange posts a grant to the token endpoint and reads the token it
// answers; a refusal is CodeProvider with the provider's words, every
// value of hide (the code, the verifier, a refresh token) struck from them.
func (m *Module) exchange(ctx context.Context, ep endpoints, secret string, form url.Values, what string, hide ...string) (Token, error) {
	hide = append(hide, secret, form.Get("refresh_token"))
	status, body, err := m.post(ctx, ep.token, ep, secret, form)
	if err != nil {
		return Token{}, err
	}
	var a tokenAnswer
	if jerr := json.Unmarshal(body, &a); jerr != nil {
		// a provider answering a form (GitHub without Accept honoured)
		if q, qerr := url.ParseQuery(string(body)); qerr == nil && q.Get("access_token")+q.Get("error") != "" {
			a = tokenAnswer{AccessToken: q.Get("access_token"), RefreshToken: q.Get("refresh_token"), Scope: q.Get("scope"),
				Error: q.Get("error"), Description: q.Get("error_description")}
			if v := q.Get("expires_in"); v != "" {
				a.ExpiresIn = json.RawMessage(strconv.Quote(v))
			}
		} else if status/100 == 2 {
			return Token{}, providerError(what, "invalid_response", "the token endpoint's answer is not JSON", hide...)
		}
	}
	if status/100 != 2 || a.Error != "" || a.AccessToken == "" {
		code, desc := a.Error, a.Description
		if code == "" {
			code, desc = "http_"+strconv.Itoa(status), http.StatusText(status)
		}
		err := providerError(what, code, desc, hide...)
		if status >= 500 {
			err = domain.As(err).WithRetryable(true)
		}
		return Token{}, err
	}
	now := m.d.Clock.Now().UTC()
	tok := Token{Access: a.AccessToken, Refresh: a.RefreshToken, Scopes: splitScopes(a.Scope)}
	if secs := expiresIn(a.ExpiresIn); secs > 0 {
		tok.ExpiresAt = now.Add(time.Duration(secs) * time.Second)
	}
	return tok, nil
}

func expiresIn(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		if v, err := n.Int64(); err == nil {
			return v
		}
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			return v
		}
	}
	return 0
}

// splitScopes reads a granted scope: space-separated (RFC 6749), or
// comma-separated as GitHub writes it.
func splitScopes(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == ',' })
}

// providerError is a provider's refusal in its own words, each value of
// hide struck from them.
func providerError(what, code, desc string, hide ...string) error {
	words := strings.TrimSpace(code)
	if d := strings.TrimSpace(desc); d != "" {
		words += ": " + d
	}
	for _, h := range hide {
		if len(h) >= 4 {
			words = strings.ReplaceAll(words, h, "[redacted]")
		}
	}
	if len(words) > 500 {
		words = words[:500]
	}
	return domain.New(CodeProvider, what+": "+words).WithRetryable(false)
}
