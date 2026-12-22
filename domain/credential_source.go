package domain

import "context"

// Credential sources (docs/2026-12-20-design-credential-sources.md): a
// bearer token the node mints dynamically for a model gateway's header,
// cached in memory by its expiry. The contract is here; the cache and the
// kinds are package credentials.

// CredentialSource answers the token a request carries. The caller never
// stores the token: it asks again for each request, and the source serves
// it from its cache. A token is never served past its expiry, even when a
// refresh failed: the answer is then CodeCredentialSource.
type CredentialSource interface {
	Credential(ctx context.Context, in SecretContext) (AccessToken, error)
}

// The credential sources' error codes.
const (
	// CodeCredentialSource is a source that could not answer: its command
	// failed or timed out, its issuer is out of reach, its answer was not a
	// valid token, or the context was done; and no cached token is still
	// valid. Retryable.
	CodeCredentialSource = "unavailable.credential_source"
	// CodeCredentialRefused is a source refused by what it asks (an
	// issuer's 4xx): asking again the same way gets the same answer, so it
	// is not retryable.
	CodeCredentialRefused = "auth.credential_refused"
	// CodeCredentialHost is a request for a host a credential source does
	// not declare in its hosts: the token is never sent there.
	CodeCredentialHost = "auth.forbidden.credential_host"
)
