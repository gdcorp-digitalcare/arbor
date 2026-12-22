package usecase

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// DefaultDevTokenTTL is how long a development token lives: a working day
// and some, as a session token does.
const DefaultDevTokenTTL = 24 * time.Hour

// UserTokens mints a token for a named subject in an audience, carrying
// scopes and a display name ("" for none; auth.Issuer's MintToken).
type UserTokens interface {
	MintToken(ctx context.Context, subject string, audience domain.Audience, scopes []string, ttl time.Duration, name string) (string, error)
}

// DevToken is a minted development token and whose it is.
type DevToken struct {
	Token    string
	Subject  string
	Audience domain.Audience
}

// MintDevToken mints a participant's token on a development node (POST
// /v1/dev/tokens, field report 2026-10-28 finding 10): the console's "join
// as" and arbor dev token, so one person can be several participants. A
// node not in development mode refuses it with auth.forbidden, as it does a
// plain fork. Who may ask is the route's (operators with admin:write).
type MintDevToken struct {
	Dev    bool
	Tokens UserTokens
	TTL    time.Duration // 0 = DefaultDevTokenTTL
}

const devTokensDevOnly = "a participant's token is minted on a development node only (--dev)"

// Do runs the use case.
func (u MintDevToken) Do(ctx context.Context, req domain.DevTokenRequest) (DevToken, error) {
	if !u.Dev {
		return DevToken{}, domain.New(domain.CodeForbidden, devTokensDevOnly)
	}
	req, err := req.Normalize()
	if err != nil {
		return DevToken{}, err
	}
	ttl := u.TTL
	if ttl <= 0 {
		ttl = DefaultDevTokenTTL
	}
	tok, err := u.Tokens.MintToken(ctx, req.Subject, req.Audience, domain.DevTokenScopes(), ttl, req.Name)
	if err != nil {
		return DevToken{}, err
	}
	return DevToken{Token: tok, Subject: req.Subject, Audience: req.Audience}, nil
}
