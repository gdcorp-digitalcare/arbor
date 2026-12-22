package domain

import "context"

// Credential is the request's authorization material, as the edge read it
// (docs/2026-11-11-design-identity.md §2.1). The edge builds it once per request, so
// no authenticator parses a header.
type Credential struct {
	// Scheme is the Authorization header's scheme, lower-cased ("bearer",
	// "dpop", ...), "" when the request has no Authorization header. A
	// header that is not "<scheme> <token>" never reaches an
	// authenticator: the edge refuses it (auth.unauthenticated).
	Scheme string
	// Token is the header's credential after the scheme, as sent.
	Token string
	// Proof is the request's proof-of-possession header as sent (RFC
	// 9449's DPoP header), "" when it sends none. No authenticator reads
	// it yet.
	Proof string
	// Local is true when the request came from the loopback interface and
	// carries no forwarding header (Forwarded, X-Forwarded-For): the one
	// fact the local profile's loopback trust needs.
	Local bool
}

// Presented says whether the request presented a credential at all (an
// Authorization header).
func (c Credential) Presented() bool { return c.Scheme != "" }

// CredentialBearer is the scheme of a bearer token (RFC 6750), the one
// every built-in authenticator handles.
const CredentialBearer = "bearer"

// Authenticator turns a credential into the caller's identity. ok false:
// the credential is not this authenticator's to judge, and the next one
// looks. ok with an error: it was, and it failed.
//
// The contract every implementation keeps (docs/2026-11-11-design-identity.md §2.2,
// checked by auth/authtest): it answers who presented the credential and
// never what that caller may do; it steps aside from a credential it does
// not recognize with no error and no side effect, and only the local
// profile's loopback trust handles an empty credential; the identity it
// answers is well formed (a subject, a well-formed audience that is never
// anonymous or authenticated, Internal false); a recognized credential
// that fails is auth.unauthenticated with a reason that never echoes it,
// and a provider that cannot decide is unavailable (retryable), never
// auth.forbidden; time is the injected clock; a done context is refused
// as unavailable and reads nothing; nothing of the credential is logged or
// recorded but its class of failure.
type Authenticator interface {
	Authenticate(ctx context.Context, c Credential) (id Identity, ok bool, err error)
}
