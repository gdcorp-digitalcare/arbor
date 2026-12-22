package auth

import (
	"context"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
)

// IdentityTokenVerifier verifies a managed identity's token; *Issuer is one.
type IdentityTokenVerifier interface {
	VerifyIdentityToken(ctx context.Context, token string) (IdentityClaims, bool, error)
}

// Users is the tier 2 authenticator (model.md §4 "Managed identities"): it
// judges only managed identity tokens (an iid claim) and steps aside for
// everything else, so it goes first in a chain. A verified token is
// followed by one read of the identity row: unknown, revoked, or of an
// older generation (reissued since) is auth.unauthenticated. The identity
// is the row's: subject, audience, the scopes its attributes grant, and its
// attributes; the authorizer adds the audience's scopes as for any caller.
//
// The read is not cached: revoking must stop every token at once, on every
// node, and one primary-key read per request is what tier 2 (a single
// instance, risk-commensurate) can afford.
type Users struct {
	Tokens     IdentityTokenVerifier
	Identities directory.Reader
}

// Authenticate implements domain.Authenticator.
func (u Users) Authenticate(ctx context.Context, cred domain.Credential) (domain.Identity, bool, error) {
	if err := done(ctx); err != nil {
		return domain.Identity{}, true, err
	}
	tok, ok := bearer(cred)
	if !ok {
		return domain.Identity{}, false, nil // not a bearer token: not ours to judge
	}
	c, managed, err := u.Tokens.VerifyIdentityToken(ctx, tok)
	if !managed {
		return domain.Identity{}, false, nil
	}
	if err != nil {
		return domain.Identity{}, true, err
	}
	m, err := u.Identities.GetIdentity(ctx, c.Subject)
	switch {
	case domain.HasCode(err, directory.CodeIdentityNotFound):
		return domain.Identity{}, true, domain.Unauthenticated("the token's identity does not exist")
	case err != nil:
		return domain.Identity{}, true, err
	case m.Revoked():
		return domain.Identity{}, true, domain.Unauthenticated("the token's identity was revoked")
	case m.Generation != c.Generation:
		return domain.Identity{}, true, domain.Unauthenticated("the token was replaced by a reissue; redeem the new invite")
	}
	return m.AsIdentity(), true, nil
}
