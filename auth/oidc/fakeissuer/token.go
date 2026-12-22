package fakeissuer

import (
	"crypto"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// The token endpoint (identity/1 §3, docs/2026-11-11-design-identity.md §9.1): a
// client_credentials grant whose client authenticates with a
// private_key_jwt assertion signed ES256 by a key registered for its
// principal. The fake verifies the assertion through go-jose as the
// contract says and answers RFC 6749's errors.

// The assertion type the grant names.
const AssertionType = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"

// DefaultTokenLife is a minted token's expires_in unless SetTokenLife
// changes it.
const DefaultTokenLife = 900 * time.Second

// MaxAssertionLife is the longest an assertion may live (exp - iat).
const MaxAssertionLife = 300 * time.Second

// assertionSkew is how far in the future an assertion's iat may be.
const assertionSkew = 60 * time.Second

// defaultNow is the fake's clock until SetClock: a fixed instant, since
// the fake never reads the wall clock.
func defaultNow() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }

// principal is one registered client: its public keys by kid, the apps it
// is one of the nodes of, and the scopes it may be given (nil: any).
type principal struct {
	keys   map[string]crypto.PublicKey
	apps   []string
	scopes []string
}

// TokenRequest is one request the token endpoint saw, for a test to read:
// the form as sent, the assertion's header and claims as parsed (verified
// or not), and the answer's status and RFC 6749 error ("" on success).
type TokenRequest struct {
	Form   url.Values
	Alg    string
	Kid    string
	Typ    string
	Claims map[string]any
	Status int
	Error  string
}

// tokenState is the token endpoint's part of the fake. Guarded by the
// issuer's mutex.
type tokenState struct {
	clock      func() time.Time
	principals map[string]*principal
	suspended  bool
	life       time.Duration
	failNext   int
	failAll    int
	jtis       map[string]bool
	requests   []TokenRequest
}

func (i *Issuer) tokens() *tokenState {
	if i.tok.principals == nil {
		i.tok.principals = map[string]*principal{}
		i.tok.jtis = map[string]bool{}
	}
	return &i.tok
}

// SetClock makes now the fake's clock: the token endpoint's judgement of
// an assertion's time, a minted token's iat, and the Date header of every
// response. Until it is set the clock stands at a fixed instant.
func (i *Issuer) SetClock(now func() time.Time) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.tokens().clock = now
}

// Now is the fake's clock.
func (i *Issuer) Now() time.Time {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.now()
}

// now is the fake's clock. Caller holds mu.
func (i *Issuer) now() time.Time {
	if i.tok.clock == nil {
		return defaultNow()
	}
	return i.tok.clock()
}

// Register adds pub as a key of the principal subject (creating it) and
// returns its kid, the key's RFC 7638 thumbprint.
func (i *Issuer) Register(subject string, pub crypto.PublicKey) (string, error) {
	jwk := jose.JSONWebKey{Key: pub}
	if !jwk.Valid() || !jwk.IsPublic() {
		return "", errors.New("fakeissuer: register a public key")
	}
	tp, err := jwk.Thumbprint(crypto.SHA256)
	if err != nil {
		return "", err
	}
	kid := base64.RawURLEncoding.EncodeToString(tp)
	i.mu.Lock()
	defer i.mu.Unlock()
	p := i.principal(subject)
	p.keys[kid] = pub
	return kid, nil
}

// principal is subject's record, made when absent. Caller holds mu.
func (i *Issuer) principal(subject string) *principal {
	ts := i.tokens()
	p := ts.principals[subject]
	if p == nil {
		p = &principal{keys: map[string]crypto.PublicKey{}}
		ts.principals[subject] = p
	}
	return p
}

// Unregister removes the key kid from the principal subject.
func (i *Issuer) Unregister(subject, kid string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if p := i.tokens().principals[subject]; p != nil {
		delete(p.keys, kid)
	}
}

// Serve makes the principal subject one of the nodes of apps (identity/1
// §6): a request for one of them is answered, for any other app
// invalid_target.
func (i *Issuer) Serve(subject string, apps ...string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	p := i.principal(subject)
	for _, a := range apps {
		if !slices.Contains(p.apps, a) {
			p.apps = append(p.apps, a)
		}
	}
}

// Scopes limits the scopes the principal subject may be given (none
// given: any); a request for another is invalid_scope.
func (i *Issuer) Scopes(subject string, scopes ...string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.principal(subject).scopes = append([]string{}, scopes...)
}

// Suspend makes the tenant suspended (every authenticated request
// access_denied, 403) or active again.
func (i *Issuer) Suspend(suspended bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.tokens().suspended = suspended
}

// SetTokenLife sets a minted token's expires_in (DefaultTokenLife when 0).
func (i *Issuer) SetTokenLife(d time.Duration) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.tokens().life = d
}

// FailNextToken makes the next token request answer status (a 5xx) with
// no token.
func (i *Issuer) FailNextToken(status int) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.tokens().failNext = status
}

// FailTokens makes every token request answer status until FailTokens(0).
func (i *Issuer) FailTokens(status int) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.tokens().failAll = status
}

// TokenRequests is every request the token endpoint answered, in order.
func (i *Issuer) TokenRequests() []TokenRequest {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Clone(i.tok.requests)
}

// tokenRefusal is one RFC 6749 error answer.
type tokenRefusal struct {
	status int
	code   string
	why    string
}

// token answers the token endpoint.
func (i *Issuer) token(w http.ResponseWriter, r *http.Request) {
	rec := TokenRequest{}
	answer := func(status int, body map[string]any) {
		rec.Status = status
		if e, ok := body["error"].(string); ok {
			rec.Error = e
		}
		i.mu.Lock()
		i.tok.requests = append(i.tok.requests, rec)
		i.mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	refuse := func(f tokenRefusal) {
		// the description names the fake, so a test can tell it never
		// travels past the token source
		answer(f.status, map[string]any{"error": f.code, "error_description": "fakeissuer: " + f.why})
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		refuse(tokenRefusal{http.StatusMethodNotAllowed, "invalid_request", "the token endpoint takes a POST"})
		return
	}
	if err := r.ParseForm(); err != nil {
		refuse(tokenRefusal{http.StatusBadRequest, "invalid_request", "the body is not a form"})
		return
	}
	rec.Form = r.PostForm
	inspect(r.PostForm.Get("client_assertion"), &rec)
	i.mu.Lock()
	ts := i.tokens()
	fail := ts.failAll
	if ts.failNext != 0 {
		fail, ts.failNext = ts.failNext, 0
	}
	i.mu.Unlock()
	if fail != 0 {
		answer(fail, map[string]any{"error": "temporarily_unavailable"})
		return
	}
	f := r.PostForm
	switch {
	case f.Get("grant_type") != "client_credentials":
		refuse(tokenRefusal{http.StatusBadRequest, "unsupported_grant_type", "the grant is client_credentials"})
		return
	case f.Get("client_assertion_type") != AssertionType || f.Get("client_assertion") == "":
		refuse(tokenRefusal{http.StatusBadRequest, "invalid_request", "the client authenticates with a jwt-bearer assertion"})
		return
	case f.Get("audience") == "":
		refuse(tokenRefusal{http.StatusBadRequest, "invalid_request", "the request names an audience"})
		return
	}
	subject, refusal := i.authenticate(f.Get("client_assertion"))
	if refusal != nil {
		refuse(*refusal)
		return
	}
	i.mu.Lock()
	p := i.tokens().principals[subject]
	suspended, life, now := i.tok.suspended, i.tok.life, i.now()
	apps, scopes := slices.Clone(p.apps), slices.Clone(p.scopes)
	i.mu.Unlock()
	if suspended {
		refuse(tokenRefusal{http.StatusForbidden, "access_denied", "the tenant is suspended"})
		return
	}
	app := f.Get("app")
	if app != "" && !slices.Contains(apps, app) {
		refuse(tokenRefusal{http.StatusBadRequest, "invalid_target", "the principal is not one of the app's nodes"})
		return
	}
	scope := f.Get("scope")
	if scopes != nil {
		for _, s := range strings.Fields(scope) {
			if !slices.Contains(scopes, s) {
				refuse(tokenRefusal{http.StatusBadRequest, "invalid_scope", "a scope the principal may not be given"})
				return
			}
		}
	}
	if life <= 0 {
		life = DefaultTokenLife
	}
	claims := map[string]any{"iss": i.url, "sub": subject, "aud": f.Get("audience"),
		"iat": now.Unix(), "exp": now.Add(life).Unix(), "jti": i.NextJTI()}
	if app != "" {
		claims["app"] = app
	}
	if scope != "" {
		claims["scope"] = scope
	}
	tok, err := i.Mint(claims)
	if err != nil {
		answer(http.StatusInternalServerError, map[string]any{"error": "server_error"})
		return
	}
	answer(http.StatusOK, map[string]any{"access_token": tok, "token_type": "Bearer", "expires_in": int64(life / time.Second)})
}

// authenticate verifies the client assertion (identity/1 §3): ES256
// only, its kid a registered key of the principal's, iss and sub the
// principal, aud the token endpoint, exp in the future and at most 300
// seconds after iat, iat not in the future, a jti accepted once. It
// answers the principal's subject or invalid_client.
func (i *Issuer) authenticate(assertion string) (string, *tokenRefusal) {
	bad := func(why string) (string, *tokenRefusal) {
		return "", &tokenRefusal{http.StatusUnauthorized, "invalid_client", why}
	}
	jws, err := jose.ParseSignedCompact(assertion, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil {
		return bad("the assertion is not an ES256 JWS")
	}
	if len(jws.Signatures) != 1 {
		return bad("the assertion has one signature")
	}
	h := jws.Signatures[0].Header

	i.mu.Lock()
	var subject string
	var pub crypto.PublicKey
	for s, p := range i.tokens().principals {
		if k, ok := p.keys[h.KeyID]; ok {
			subject, pub = s, k
		}
	}
	now := i.now()
	i.mu.Unlock()
	if pub == nil {
		return bad("the assertion's kid is not a registered key")
	}
	payload, err := jws.Verify(pub)
	if err != nil {
		return bad("the assertion's signature does not verify")
	}
	var c struct {
		Iss string          `json:"iss"`
		Sub string          `json:"sub"`
		Aud json.RawMessage `json:"aud"`
		Iat *int64          `json:"iat"`
		Exp *int64          `json:"exp"`
		Jti string          `json:"jti"`
	}
	if err := json.Unmarshal(payload, &c); err != nil {
		return bad("the assertion's claims are not a JSON object")
	}
	if c.Iss != subject || c.Sub != subject {
		return bad("the assertion's iss and sub are the principal whose key signed it")
	}
	var aud string
	if json.Unmarshal(c.Aud, &aud) != nil || aud != i.url+TokenPath {
		return bad("the assertion's aud is the token endpoint")
	}
	if c.Iat == nil || c.Exp == nil || c.Jti == "" {
		return bad("the assertion has iat, exp and jti")
	}
	iat, exp := time.Unix(*c.Iat, 0), time.Unix(*c.Exp, 0)
	switch {
	case !now.Before(exp):
		return bad("the assertion has expired")
	case exp.Sub(iat) > MaxAssertionLife:
		return bad("the assertion lives longer than 300 seconds")
	case iat.After(now.Add(assertionSkew)):
		return bad("the assertion is issued in the future")
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	key := subject + "\x00" + c.Jti
	if i.tok.jtis[key] {
		return bad("the assertion was used before")
	}
	i.tok.jtis[key] = true
	return subject, nil
}

// inspect records an assertion's header and claims as they read, before
// any judgement of them (a test reads what was sent, refused or not).
func inspect(assertion string, rec *TokenRequest) {
	parts := strings.Split(assertion, ".")
	if len(parts) != 3 {
		return
	}
	if raw, err := base64.RawURLEncoding.DecodeString(parts[0]); err == nil {
		var hdr map[string]any
		if json.Unmarshal(raw, &hdr) == nil {
			rec.Alg, _ = hdr["alg"].(string)
			rec.Kid, _ = hdr["kid"].(string)
			rec.Typ, _ = hdr["typ"].(string)
		}
	}
	if raw, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
		var claims map[string]any
		if json.Unmarshal(raw, &claims) == nil {
			rec.Claims = claims
		}
	}
}
