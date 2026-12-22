package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// recording records the credentials that reach it and steps aside.
type recording struct{ seen *[]domain.Credential }

func (r recording) Authenticate(_ context.Context, c domain.Credential) (domain.Identity, bool, error) {
	*r.seen = append(*r.seen, c)
	return domain.Identity{}, false, nil
}

func chainOf(links ...domain.Authenticator) httpapi.Authentication {
	return auth.Delegation{Next: auth.Chain{Links: links}}
}

// A header that is not "<scheme> <token>" is the edge's to refuse: 401
// before any authenticator runs.
func TestAMalformedAuthorizationHeaderIs401BeforeAnyAuthenticator(t *testing.T) {
	for _, h := range []string{"Bearer", "Bearer ", "garbage", " token", "Bearer  "} {
		e := newEnv(t)
		var seen []domain.Credential
		e.deps.Authentication = chainOf(recording{&seen})
		rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, header("Authorization", h))
		require.Equal(t, http.StatusUnauthorized, rec.Code, "%q: %s", h, rec.Body)
		assert.Equal(t, domain.CodeUnauthenticated, decode(t, rec)["code"], h)
		assert.Empty(t, seen, "%q: no authenticator ran", h)
	}
}

// A credential presented under a scheme no authenticator handles is 401,
// never anonymous: a caller never loses its credential silently.
func TestADPoPCredentialNoAuthenticatorHandlesIs401(t *testing.T) {
	e := newEnv(t)
	e.deps.Authentication = chainOf(auth.Builtin(auth.Local{Token: "s3cret", TrustLoopback: true}), auth.Builtin(auth.None{}))
	rec := do(t, e.handler(), http.MethodGet, "/v1/me", nil, header("Authorization", "DPoP eyJ.a.b"), header("DPoP", "eyJ.proof.c"))
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	body := decode(t, rec)
	assert.Equal(t, domain.CodeUnauthenticated, body["code"])
	assert.Equal(t, "credential scheme not accepted", body["reason"])

	rec = do(t, e.handler(), http.MethodGet, "/v1/me", nil)
	assert.Equal(t, http.StatusOK, rec.Code, "no credential at all is anonymous, as before: %s", rec.Body)
	assert.Equal(t, "anonymous", decode(t, rec)["subject"])
}

// The edge builds the credential once: the scheme lower-cased, the token
// and the DPoP proof as sent, and Local only for a loopback request that
// carries no forwarding header; the delegation header is its own argument.
func TestTheEdgeBuildsTheCredential(t *testing.T) {
	e := newEnv(t)
	var seen []domain.Credential
	e.deps.Authentication = chainOf(recording{&seen})
	h := e.handler()
	remote := func(addr string) reqOpt { return func(r *http.Request) { r.RemoteAddr = addr } }

	do(t, h, http.MethodGet, "/v1/me", nil, header("Authorization", "DPoP  tok-1 "), header("DPoP", "proof-1"), remote("10.0.0.7:1"))
	do(t, h, http.MethodGet, "/v1/me", nil, remote("127.0.0.1:5000"))
	do(t, h, http.MethodGet, "/v1/me", nil, remote("[::1]:5000"))
	do(t, h, http.MethodGet, "/v1/me", nil, remote("127.0.0.1:5000"), header("X-Forwarded-For", "10.0.0.7"))
	do(t, h, http.MethodGet, "/v1/me", nil, remote("127.0.0.1:5000"), header("Forwarded", "for=10.0.0.7"))
	do(t, h, http.MethodGet, "/v1/me", nil, remote("10.0.0.7:5000"))
	assert.Equal(t, []domain.Credential{
		{Scheme: "dpop", Token: "tok-1", Proof: "proof-1"},
		{Local: true},
		{Local: true},
		{},
		{},
		{},
	}, seen)

	assert.Equal(t, auth.HeaderOnBehalfOf, httpapi.HeaderOnBehalfOf, "one header, read at the edge, named in delegation's refusals")
}
