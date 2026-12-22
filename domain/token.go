package domain

import "context"

// TokenIssuer mints bearer tokens. The session token is how anonymous
// callers hold an identity: subject SessionTokenSubject(id), audience
// anonymous. Verification is the protocol layer's job.
type TokenIssuer interface {
	MintSessionToken(ctx context.Context, sessionID string) (string, error)
}
