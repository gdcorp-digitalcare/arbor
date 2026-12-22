package domain

import (
	"context"
	"time"
)

// Token acquisition (docs/2026-11-11-design-identity.md §9): the node's own
// credential at an outside issuer. A caller asks for an access token by
// audience, app and scope; the implementation (package tokens) signs a
// client assertion with the fleet's key, asks the issuer's token endpoint
// and caches what it gets.

// TokenRequest is what a caller asks a TokenSource for: one cached token
// per distinct request.
type TokenRequest struct {
	Audience string // "edge:uplink"
	App      string // the app the token acts for, "" for none
	Scope    string // space separated; "" asks for none in particular
}

// AccessToken is a token a TokenSource answers: its value and when it
// expires by the node's clock (the request's start plus the issuer's
// expires_in, so a slow answer errs short).
type AccessToken struct {
	Value     string
	ExpiresAt time.Time
}

// TokenSource is the node's own credential at an outside issuer: a caller
// asks for a token by audience and app and gets one valid for at least
// MinValid, fetched or from its cache.
type TokenSource interface {
	Token(ctx context.Context, r TokenRequest) (AccessToken, error)
}

// MinValid is the least life a token a TokenSource answers has left; a
// cached token with less is not served, and its caller waits for a fetch.
const MinValid = 2 * time.Minute

// The token source's error codes.
const (
	// CodeTokenIssuer is the issuer out of reach or answering what is not
	// a token (a transport failure, a 5xx, a body that is not the token
	// response): retryable.
	CodeTokenIssuer = "unavailable.token_issuer"
	// CodeTokenRefused is a 4xx from the token endpoint: the issuer's
	// RFC 6749 error (invalid_client, invalid_target, invalid_scope,
	// access_denied) is the first detail's code; never retryable, since
	// asking again the same way gets the same answer.
	CodeTokenRefused = "auth.token_refused"
	// CodeTokenSource is a token source that cannot ask at all on this
	// node: no principal subject, or the fleet's key refused because the
	// node stores secrets in clear. Not retryable: the node's
	// configuration has to change.
	CodeTokenSource = "unavailable.token_source"
)
