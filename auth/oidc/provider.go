// Package oidc is the generic OIDC implementation (docs/2026-11-11-design-identity.md
// §4): a domain.Authenticator that verifies JWT access tokens from one
// outside issuer, configured as data (Config, read from the node's
// --identity-issuer file), never coded per provider. JOSE (the key set,
// compact JWS parsing, signature verification) is go-jose/v4's; what is
// ours is policy: when the key set is refetched, reading jwks_uri from the
// discovery document, and the mapping of claims to a domain.Identity. Its
// in-process counterpart for tests is auth/oidc/fakeissuer.
//
// It imports domain and the workspace module's egress (the address guard) only.
package oidc

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/loaapp/arbor/domain"
)

// ExtType is the type of the extension an outside identity carries when
// its token has a cnf claim (domain.Identity.Ext, Ext).
const ExtType = "oidc"

// Ext is the token's confirmation claim (RFC 7800 cnf: the key the token
// is bound to), carried as raw JSON and unverified: no rule reads it, and
// a token with cnf is judged as the bearer token it also is until an
// implementation checks a proof against it (docs/2026-11-11-design-identity.md §12).
type Ext struct {
	Confirmation json.RawMessage
}

// MaxAttributeValue is the longest value an attribute may carry, in bytes.
const MaxAttributeValue = 256

// Provider verifies one outside issuer's JWT access tokens. It handles the
// bearer scheme alone, and of those only the tokens whose iss is its
// issuer. Safe for concurrent use.
type Provider struct {
	cfg   Config
	clock domain.Clock
	log   *slog.Logger
	keys  *keySet
	algs  []jose.SignatureAlgorithm
	close context.CancelFunc
}

// New is the provider over a checked configuration (Config.Check), the
// node's clock, the client the key set is fetched with (GuardedClient over
// the node's egress guard) and a logger (nil discards). It fetches
// nothing: the key set is read at first use, or by Refresh at boot, and a
// failure there refuses no construction (outside tokens are 503 until a
// fetch succeeds).
func New(cfg Config, clock domain.Clock, client *http.Client, log *slog.Logger) *Provider {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if client == nil {
		client = &http.Client{}
	}
	stop, cancel := context.WithCancel(context.Background())
	p := &Provider{cfg: cfg, clock: clock, log: log, close: cancel}
	for _, a := range cfg.Algorithms {
		p.algs = append(p.algs, jose.SignatureAlgorithm(a))
	}
	p.keys = &keySet{cfg: cfg, client: client, clock: clock, log: log, stop: stop}
	return p
}

// Start begins a fetch of the key set now and returns at once: the root's
// call at boot, so a slow or absent issuer delays no start. The fetch is
// the provider's own (Close stops it) and logs its failure; until a fetch
// succeeds an outside token is unavailable.identity_issuer, and while this
// one is in flight with no set yet held a caller is answered so at once.
func (p *Provider) Start(ctx context.Context) { p.keys.begin(ctx) }

// Refresh fetches the key set now and waits for it: nil, or
// unavailable.identity_issuer.
func (p *Provider) Refresh(ctx context.Context) error { return p.keys.refresh(ctx) }

// Await waits for the key set: it joins a fetch in the air, returns at once
// when the set is held, and fetches one only when the set was never got
// (or the last attempt failed) and nothing is in the air. Unlike Refresh it
// never fetches a set it holds.
func (p *Provider) Await(ctx context.Context) error { return p.keys.await(ctx) }

// Close stops a fetch in flight; the provider answers unavailable for a
// key set it then never got.
func (p *Provider) Close() { p.close() }

// State is the key set's state (KeySetState), for the node's reflection.
func (p *Provider) State() KeySetState { return p.keys.state() }

// Issuer is the issuer URL the provider trusts.
func (p *Provider) Issuer() string { return p.cfg.Issuer }

// recognitionAlgorithms are every JWS algorithm name RFC 7518 registers,
// none among them: the second parse of a token that did not parse under
// the configured algorithms, whose only purpose is to read its iss and so
// tell a token of this issuer's with a refused alg (refused, 401) from
// another issuer's (stepped aside from). Nothing parsed under these is
// ever verified.
func recognitionAlgorithms() []jose.SignatureAlgorithm {
	return []jose.SignatureAlgorithm{"none",
		jose.HS256, jose.HS384, jose.HS512, jose.RS256, jose.RS384, jose.RS512,
		jose.ES256, jose.ES384, jose.ES512, jose.PS256, jose.PS384, jose.PS512, jose.EdDSA}
}

// claimSet is a token's payload as JSON values by claim name.
type claimSet map[string]json.RawMessage

// UnmarshalJSON reads the payload with numbers kept as written.
func (c *claimSet) UnmarshalJSON(b []byte) error {
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	*c = m
	return nil
}

// Authenticate implements domain.Authenticator: docs/2026-11-11-design-identity.md
// §4.4's nine steps in order.
func (p *Provider) Authenticate(ctx context.Context, c domain.Credential) (domain.Identity, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.Identity{}, true, domain.Unavailable("authentication: the caller's context is done", err)
	}
	if c.Scheme != domain.CredentialBearer || c.Token == "" {
		return domain.Identity{}, false, nil
	}
	// 1. Whose it is: iss read before verifying, through the library.
	tok, err := jwt.ParseSigned(c.Token, p.algs)
	if err != nil {
		if !p.names(c.Token) {
			return domain.Identity{}, false, nil
		}
		return p.refuse(ctx, "", "token algorithm not accepted")
	}
	var unverified claimSet
	if err := tok.UnsafeClaimsWithoutVerification(&unverified); err != nil || !p.isIssuer(unverified) {
		return domain.Identity{}, false, nil
	}
	id, sub, err := p.verify(ctx, tok)
	if err != nil {
		if domain.HasCode(err, domain.CodeUnauthenticated) {
			return p.refuse(ctx, sub, domain.As(err).Reason)
		}
		p.log.WarnContext(ctx, "outside token not judged", slog.String("class", domain.As(err).Reason))
		return domain.Identity{}, true, err
	}
	return id, true, nil
}

// names says whether a token that does not parse under the configured
// algorithms still names this issuer: parsed again under every registered
// algorithm name (none included), its unverified iss read. A token that
// does not parse even so is not recognizably this issuer's.
func (p *Provider) names(token string) bool {
	tok, err := jwt.ParseSigned(token, recognitionAlgorithms())
	if err != nil {
		return false
	}
	var cs claimSet
	return tok.UnsafeClaimsWithoutVerification(&cs) == nil && p.isIssuer(cs)
}

func (p *Provider) isIssuer(cs claimSet) bool {
	iss, ok := str(cs["iss"])
	return ok && iss == p.cfg.Issuer
}

// refuse logs a refusal's class (and the subject when one was read) and
// answers it.
func (p *Provider) refuse(ctx context.Context, subject, reason string) (domain.Identity, bool, error) {
	attrs := []any{slog.String("class", reason)}
	if subject != "" {
		attrs = append(attrs, slog.String("subject", subject))
	}
	p.log.InfoContext(ctx, "outside token refused", attrs...)
	return domain.Identity{}, true, domain.Unauthenticated(reason)
}

func unauth(reason string) error { return domain.Unauthenticated(reason) }

// verify is steps 2 to 9 over a token whose unverified iss is this
// issuer's; sub is the subject once read, for the refusal's log line.
func (p *Provider) verify(ctx context.Context, tok *jwt.JSONWebToken) (id domain.Identity, sub string, err error) {
	// 2. The header: alg (the parse allowed only the configured ones),
	// typ, kid.
	if len(tok.Headers) != 1 {
		return id, "", unauth("token header malformed")
	}
	h := tok.Headers[0]
	if p.cfg.TokenType != "" {
		typ, _ := h.ExtraHeaders[jose.HeaderType].(string)
		if !sameType(typ, p.cfg.TokenType) {
			return id, "", unauth("token type not accepted")
		}
	}
	if h.KeyID == "" {
		return id, "", unauth("token names no signing key")
	}
	// 3. The key, and the signature.
	keys, err := p.keys.lookup(ctx, h.KeyID)
	if err != nil {
		return id, "", err
	}
	var cs claimSet
	verified, mismatch := false, false
	for _, k := range keys {
		if k.Algorithm != "" && k.Algorithm != h.Algorithm {
			mismatch = true
			continue
		}
		if err := tok.Claims(k.Key, &cs); err == nil {
			verified = true
			break
		}
	}
	switch {
	case !verified && mismatch && len(keys) == 1:
		return id, "", unauth("token algorithm does not match its signing key")
	case !verified:
		return id, "", unauth("token signature not valid")
	}
	return p.mapClaims(cs)
}

// sameType compares a typ header with the configured one as RFC 7515
// §4.1.9 says: case-insensitive, "application/" optional.
func sameType(got, want string) bool {
	norm := func(s string) string {
		s = strings.ToLower(s)
		return strings.TrimPrefix(s, "application/")
	}
	return got != "" && norm(got) == norm(want)
}

// mapClaims is steps 4 to 9 over the verified claims.
func (p *Provider) mapClaims(cs claimSet) (domain.Identity, string, error) {
	var id domain.Identity
	// 4. The claims.
	if !p.isIssuer(cs) {
		return id, "", unauth("token issuer not recognized")
	}
	for _, k := range sortedKeys(p.cfg.Claims) {
		if v, ok := str(cs[k]); !ok || v != p.cfg.Claims[k] {
			if k == "tid" {
				return id, "", unauth("token tenant not recognized")
			}
			return id, "", unauth("token claim " + k + " not recognized")
		}
	}
	apps, err := p.apps(cs["aud"])
	if err != nil {
		return id, "", err
	}
	if raw, ok := cs["app"]; ok {
		app, isStr := str(raw)
		if !isStr || !slices.Contains(apps, app) {
			return id, "", unauth("token app claim disagrees with its audience")
		}
	}
	now := p.clock.Now()
	exp, ok, err := date(cs, "exp")
	switch {
	case err != nil:
		return id, "", err
	case !ok:
		return id, "", unauth("token has no expiry")
	case !now.Before(exp.Add(p.cfg.Skew)):
		return id, "", unauth("token expired")
	}
	iat, ok, err := date(cs, "iat")
	switch {
	case err != nil:
		return id, "", err
	case !ok:
		return id, "", unauth("token has no issue time")
	case iat.After(now.Add(p.cfg.Skew)):
		return id, "", unauth("token issued in the future")
	}
	nbf, ok, err := date(cs, "nbf")
	switch {
	case err != nil:
		return id, "", err
	case ok && nbf.After(now.Add(p.cfg.Skew)):
		return id, "", unauth("token not yet valid")
	}
	if jti, ok := str(cs["jti"]); !ok || jti == "" {
		return id, "", unauth("token has no id")
	}
	sub, ok := str(cs[p.cfg.Subject.Claim])
	if !ok || sub == "" {
		return id, "", unauth("token has no subject")
	}
	// 5. The subject.
	aud, ok := p.kind(sub)
	if !ok {
		return id, sub, unauth("token subject kind not recognized")
	}
	id = domain.Identity{Subject: p.cfg.Subject.Prefix + sub, Audience: aud, Issuer: p.cfg.Issuer, Apps: apps}
	// 6. The actor.
	actor, err := p.actor(cs)
	if err != nil {
		return domain.Identity{}, sub, err
	}
	id.Actor = actor
	// 7. The attributes.
	for _, name := range sortedKeys(p.cfg.Attributes) {
		raw, ok := cs[p.cfg.Attributes[name]]
		if !ok {
			continue
		}
		vals, err := p.values(raw)
		if err != nil {
			return domain.Identity{}, sub, err
		}
		if len(vals) == 0 {
			continue
		}
		if id.Attributes == nil {
			id.Attributes = map[string][]string{}
		}
		id.Attributes[name] = vals
	}
	// 8. The name: dropped when it fails, never a refusal.
	if p.cfg.Name != "" {
		if name, ok := str(cs[p.cfg.Name]); ok && domain.ValidDisplayName(name) {
			id.Name = name
		}
	}
	if p.cfg.Partition != "" {
		if raw, ok := cs[p.cfg.Partition]; ok {
			part, isStr := str(raw)
			if !isStr || !domain.ValidPartition(part) {
				return domain.Identity{}, sub, unauth("token partition claim malformed")
			}
			id.Partition = part
		}
	}
	// 9. The confirmation, carried unverified.
	if raw, ok := cs["cnf"]; ok && !isNull(raw) {
		id.Ext = []domain.Ext{{Type: ExtType, Data: Ext{Confirmation: slices.Clone(raw)}}}
	}
	return id, sub, nil
}

// apps are the configured apps aud names (a string or an array of
// strings), in the file's order; none is a refusal.
func (p *Provider) apps(raw json.RawMessage) ([]string, error) {
	var auds []string
	if s, ok := str(raw); ok {
		auds = []string{s}
	} else if err := json.Unmarshal(raw, &auds); err != nil || raw == nil {
		return nil, unauth("token audience malformed")
	}
	var out []string
	for _, app := range p.cfg.Apps {
		want := strings.ReplaceAll(p.cfg.Audience, AppPlaceholder, app)
		if slices.Contains(auds, want) && !slices.Contains(out, app) {
			out = append(out, app)
		}
	}
	if len(out) == 0 {
		return nil, unauth("token audience names no app of this node")
	}
	return out, nil
}

// kind is the audience of a subject by its longest listed prefix.
func (p *Provider) kind(sub string) (domain.Audience, bool) {
	best, found := "", false
	for prefix := range p.cfg.Subject.Kinds {
		if strings.HasPrefix(sub, prefix) && (!found || len(prefix) > len(best)) {
			best, found = prefix, true
		}
	}
	return p.cfg.Subject.Kinds[best], found
}

// actor is step 6: with actor configured, the claim path's subject, when
// present, with its own kind's audience; a nested act refused; with actor
// not configured, a token carrying act refused.
func (p *Provider) actor(cs claimSet) (*domain.IdentityRef, error) {
	if p.cfg.Actor == "" {
		if raw, ok := cs["act"]; ok && !isNull(raw) {
			return nil, unauth("token actor not accepted")
		}
		return nil, nil
	}
	path := strings.Split(p.cfg.Actor, ".")
	raw, ok := cs[path[0]]
	if !ok || isNull(raw) {
		return nil, nil
	}
	cur := raw
	for i, seg := range path[1:] {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(cur, &obj); err != nil || obj == nil {
			return nil, unauth("token actor malformed")
		}
		if i == 0 {
			if nested, ok := obj[path[0]]; ok && !isNull(nested) {
				return nil, unauth("token actor nested")
			}
		}
		if cur, ok = obj[seg]; !ok {
			return nil, unauth("token actor malformed")
		}
	}
	sub, ok := str(cur)
	if !ok || sub == "" {
		return nil, unauth("token actor malformed")
	}
	aud, ok := p.kind(sub)
	if !ok {
		return nil, unauth("token actor kind not recognized")
	}
	return &domain.IdentityRef{Subject: p.cfg.Subject.Prefix + sub, Audience: aud}, nil
}

// values is an attribute claim's values: a string or a list of strings, at
// most max_values, each at most MaxAttributeValue bytes and free of
// control characters.
func (p *Provider) values(raw json.RawMessage) ([]string, error) {
	var vals []string
	if s, ok := str(raw); ok {
		vals = []string{s}
	} else if err := json.Unmarshal(raw, &vals); err != nil {
		return nil, unauth("token attribute malformed")
	}
	if len(vals) > p.cfg.MaxValues {
		return nil, unauth("token attribute has too many values")
	}
	for _, v := range vals {
		if len(v) > MaxAttributeValue || strings.ContainsFunc(v, unicode.IsControl) {
			return nil, unauth("token attribute value malformed")
		}
	}
	return vals, nil
}

// str is a JSON string's value; ok false for anything else.
func str(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

// date is a NumericDate claim (RFC 7519 §2): ok false when absent, a
// refusal when it is not a finite number.
func date(cs claimSet, name string) (time.Time, bool, error) {
	raw, ok := cs[name]
	if !ok {
		return time.Time{}, false, nil
	}
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return time.Time{}, false, unauth("token claim " + name + " malformed")
	}
	if n, ok = v.(json.Number); !ok {
		return time.Time{}, false, unauth("token claim " + name + " malformed")
	}
	f, err := n.Float64()
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 1<<40 {
		return time.Time{}, false, unauth("token claim " + name + " malformed")
	}
	sec, frac := math.Modf(f)
	return time.Unix(int64(sec), int64(frac*1e9)).UTC(), true, nil
}
