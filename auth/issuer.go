// Package auth mints and verifies the self-signed JWTs the protocol edge
// authenticates with. It implements domain.TokenIssuer for the anonymous
// session token and maps a verified token to a domain.Identity, unioning the
// token's own scopes with the coarse scopes its audience is entitled to.
package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
)

// DefaultSessionTTL is how long a minted anonymous session token lives.
const DefaultSessionTTL = 24 * time.Hour

// DefaultIdentityTTL is how long a managed identity's token lives (model.md
// §4, tier 2): long, because revocation, not expiry, is how it ends.
const DefaultIdentityTTL = 365 * 24 * time.Hour

// ScopeResolver maps a verified identity to the coarse scopes it holds by
// virtue of who it is (as opposed to scopes carried in the token itself).
type ScopeResolver interface {
	Scopes(identity domain.Identity) []string
}

// StaticScopes resolves scopes by audience alone.
type StaticScopes map[domain.Audience][]string

// Scopes implements ScopeResolver.
func (s StaticScopes) Scopes(id domain.Identity) []string {
	return slices.Clone(s[id.Audience])
}

// Option configures an Issuer.
type Option func(*Issuer)

// WithSessionTTL overrides DefaultSessionTTL for minted session tokens.
func WithSessionTTL(ttl time.Duration) Option { return func(i *Issuer) { i.sessionTTL = ttl } }

// WithIdentityTTL overrides DefaultIdentityTTL for managed identity tokens;
// zero or less keeps the default.
func WithIdentityTTL(ttl time.Duration) Option {
	return func(i *Issuer) {
		if ttl > 0 {
			i.identityTTL = ttl
		}
	}
}

// WithScopes overrides the resolver used to derive scopes on Verify.
func WithScopes(r ScopeResolver) Option { return func(i *Issuer) { i.scopes = r } }

// Issuer signs and verifies HS256 tokens with one shared secret.
type Issuer struct {
	secret      []byte
	issuer      string
	clock       domain.Clock
	sessionTTL  time.Duration
	identityTTL time.Duration
	scopes      ScopeResolver
}

// NewIssuer builds an Issuer. The clock is the only source of time for both
// minting and expiry checks.
func NewIssuer(secret []byte, issuer string, clock domain.Clock, opts ...Option) *Issuer {
	i := &Issuer{secret: secret, issuer: issuer, clock: clock, sessionTTL: DefaultSessionTTL, identityTTL: DefaultIdentityTTL, scopes: DefaultScopes()}
	for _, o := range opts {
		o(i)
	}
	return i
}

var _ domain.TokenIssuer = (*Issuer)(nil)

// claims is the token body. Audience is a single string on the wire.
type claims struct {
	jwt.RegisteredClaims
	SessionID string   `json:"sid,omitempty"`
	Scopes    []string `json:"scopes,omitempty"`
	// IID marks a managed identity's token (= its subject) and Gen the
	// identity's generation when it was minted: only the users
	// authenticator accepts such a token, after reading the identity row.
	IID string `json:"iid,omitempty"`
	Gen int    `json:"gen,omitempty"`
	// Partition is the token's partition claim (domain.Identity.Partition,
	// docs/2026-10-04-design-access.md §6): the one partition its holder stands in.
	Partition string `json:"partition,omitempty"`
	// Name is the holder's display name (domain.Identity.Name): a
	// development token minted with a name carries it. Display only.
	Name string `json:"name,omitempty"`
}

// MintSessionToken implements domain.TokenIssuer: subject session:<id>,
// audience anonymous, sid = the session id.
func (i *Issuer) MintSessionToken(_ context.Context, sessionID string) (string, error) {
	c := i.base(domain.SessionTokenSubject(sessionID), domain.AudienceAnonymous, i.sessionTTL)
	c.SessionID = sessionID
	return i.sign(c)
}

// TokenOption adds to a user token what only some tokens carry.
type TokenOption func(*claims)

// InPartition binds the token to a partition (the partition claim,
// docs/2026-10-04-design-access.md §6): a BFF decides once, when it mints the token,
// which partition its holder stands in, and the node refuses an open, a
// post or a partition-scoped read anywhere else (domain.Identity.StandsIn).
func InPartition(partition string) TokenOption {
	return func(c *claims) { c.Partition = partition }
}

// WithName carries a display name in the token (domain.Identity.Name): a
// development token minted with a name shows it (GET /v1/me). Verify reads
// it back when it is within a display name's bound
// (directory.ValidateIdentityName) and drops it otherwise.
func WithName(name string) TokenOption {
	return func(c *claims) { c.Name = name }
}

// MintUserToken mints a token for a named subject. Scopes are carried in the
// token and unioned with the audience's resolver scopes on Verify; opts add
// a partition claim (InPartition).
func (i *Issuer) MintUserToken(_ context.Context, subject string, audience domain.Audience, scopes []string, ttl time.Duration, opts ...TokenOption) (string, error) {
	if d := domain.AudienceDetail("audience", audience); d != nil {
		return "", domain.Invalid("malformed audience", *d)
	}
	c := i.base(subject, audience, ttl)
	c.Scopes = slices.Clone(scopes)
	for _, o := range opts {
		o(&c)
	}
	if c.Partition != "" && !domain.ValidPartition(c.Partition) {
		return "", domain.Invalid("malformed partition claim", domain.FieldDetail("partition", "format.partition", "a partition matches "+domain.PartitionPattern))
	}
	return i.sign(c)
}

// MintToken is MintUserToken with no partition claim and an optional name
// ("" for none): the shape a use case names (usecase.UserTokens, a
// development node's participant token).
func (i *Issuer) MintToken(ctx context.Context, subject string, audience domain.Audience, scopes []string, ttl time.Duration, name string) (string, error) {
	var opts []TokenOption
	if name != "" {
		opts = append(opts, WithName(name))
	}
	return i.MintUserToken(ctx, subject, audience, scopes, ttl, opts...)
}

// MintIdentityToken mints a managed identity's long-lived token: subject and
// iid = the identity's subject, its audience, gen = its generation, no
// scopes (the users authenticator reads them off the row on every request).
func (i *Issuer) MintIdentityToken(_ context.Context, m directory.ManagedIdentity) (string, error) {
	if m.Subject == "" || m.Generation < 1 {
		return "", domain.Internal("minting a token for an identity that was never redeemed", nil)
	}
	c := i.base(m.Subject, m.Audience, i.identityTTL)
	c.IID, c.Gen = m.Subject, m.Generation
	return i.sign(c)
}

// IdentityClaims are what a managed identity's token says: whose it is and
// the generation it was minted for.
type IdentityClaims struct {
	Subject    string
	Audience   domain.Audience
	Generation int
}

// VerifyIdentityToken is the users authenticator's verification. managed is
// false, with no error, for anything that is not a managed identity's token
// (another kind of Arbor token, a static token, garbage): the next
// authenticator judges it. A managed token is fully verified (signature,
// issuer, expiry) and every failure is auth.unauthenticated.
func (i *Issuer) VerifyIdentityToken(_ context.Context, token string) (IdentityClaims, bool, error) {
	var peek claims
	if _, _, err := jwt.NewParser().ParseUnverified(token, &peek); err != nil || peek.IID == "" {
		return IdentityClaims{}, false, nil
	}
	c, err := i.parse(token)
	if err != nil {
		return IdentityClaims{}, true, err
	}
	if c.IID == "" || c.IID != c.Subject || c.Gen < 1 {
		return IdentityClaims{}, true, domain.Unauthenticated("token is not a valid managed identity token")
	}
	return IdentityClaims{Subject: c.IID, Audience: domain.Audience(c.Audience[0]), Generation: c.Gen}, true, nil
}

func (i *Issuer) base(subject string, audience domain.Audience, ttl time.Duration) claims {
	now := i.clock.Now()
	return claims{RegisteredClaims: jwt.RegisteredClaims{
		Issuer:    i.issuer,
		Subject:   subject,
		Audience:  jwt.ClaimStrings{string(audience)},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
	}}
}

func (i *Issuer) sign(c claims) (string, error) {
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(i.secret)
	if err != nil {
		return "", domain.Internal("signing token", err)
	}
	return tok, nil
}

// Verify parses and validates a token and builds the caller's identity. Every
// failure is auth.unauthenticated with a reason; the cause is kept for logs.
func (i *Issuer) Verify(_ context.Context, token string) (domain.Identity, error) {
	c, err := i.parse(token)
	if err != nil {
		return domain.Identity{}, err
	}
	if c.IID != "" {
		// only the users authenticator may accept it: it alone checks the
		// identity row for revocation
		return domain.Identity{}, domain.Unauthenticated("a managed identity's token needs the users authenticator, which this node does not run")
	}
	id := domain.Identity{Subject: c.Subject, Audience: domain.Audience(c.Audience[0]), Partition: c.Partition}
	// a name is for display: one past the bound is dropped, never a
	// reason to refuse the token
	if c.Name != "" && directory.ValidateIdentityName(c.Name) == nil {
		id.Name = c.Name
	}
	id.Scopes = union(c.Scopes, i.scopes.Scopes(id))
	return id, nil
}

// parse validates a token (algorithm, signature, issuer, expiry, subject, one
// well-formed audience: the set is open, model.md §4) and returns its claims.
func (i *Issuer) parse(token string) (claims, error) {
	if token == "" {
		return claims{}, domain.Unauthenticated("missing token")
	}
	var c claims
	_, err := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithTimeFunc(i.clock.Now),
		jwt.WithIssuer(i.issuer),
		jwt.WithExpirationRequired(),
	).ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return i.secret, nil })
	if err != nil {
		return claims{}, domain.Unauthenticated(reason(err)).WithCause(err)
	}
	if c.Subject == "" {
		return claims{}, domain.Unauthenticated("token has no subject")
	}
	if len(c.Audience) != 1 {
		return claims{}, domain.Unauthenticated("token must name exactly one audience")
	}
	aud := domain.Audience(c.Audience[0])
	if !domain.ValidAudience(aud) {
		return claims{}, domain.Unauthenticated(fmt.Sprintf("malformed audience %q", aud))
	}
	if c.Partition != "" && !domain.ValidPartition(c.Partition) {
		return claims{}, domain.Unauthenticated("malformed partition claim")
	}
	return c, nil
}

// reason turns a jwt error into a plain-language reason that says what class
// of failure happened without echoing the token.
func reason(err error) string {
	switch {
	case errors.Is(err, jwt.ErrTokenExpired):
		return "token expired"
	case errors.Is(err, jwt.ErrTokenNotValidYet):
		return "token not valid yet"
	case errors.Is(err, jwt.ErrTokenSignatureInvalid), errors.Is(err, jwt.ErrSignatureInvalid):
		return "token signature invalid"
	case errors.Is(err, jwt.ErrTokenInvalidIssuer):
		return "token issuer not recognized"
	case errors.Is(err, jwt.ErrTokenRequiredClaimMissing):
		return "token missing a required claim"
	case errors.Is(err, jwt.ErrTokenMalformed):
		return "token malformed"
	default:
		return "token invalid"
	}
}

// union merges scope lists, dropping duplicates and empty strings, sorted so
// the result is deterministic.
func union(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		for _, s := range l {
			if s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	slices.Sort(out)
	return out
}
