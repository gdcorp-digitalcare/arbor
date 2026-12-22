package httpapi

import (
	"net"
	"net/http"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// HeaderOnBehalfOf names the subject a service acts for (auth.Delegation,
// docs/2026-10-04-design-access.md §4 "Decided" 2): the edge reads it into its own
// argument, never into the credential.
const HeaderOnBehalfOf = "X-Arbor-On-Behalf-Of"

// headerDPoP is RFC 9449's proof-of-possession header, read into
// Credential.Proof as sent.
const headerDPoP = "DPoP"

// credentialOf reads a request's authorization material once
// (docs/2026-11-11-design-identity.md §2.1): the Authorization header's scheme
// (lower-cased) and token, the DPoP header as sent, and whether the
// request came from the loopback interface with no forwarding header. A
// header that is not "<scheme> <token>" is auth.unauthenticated, before
// any authenticator runs.
func credentialOf(r *http.Request) (domain.Credential, error) {
	c := domain.Credential{
		Proof: r.Header.Get(headerDPoP),
		Local: r.Header.Get("Forwarded") == "" && r.Header.Get("X-Forwarded-For") == "" && loopback(r.RemoteAddr),
	}
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if h == "" {
		return c, nil
	}
	scheme, tok, ok := strings.Cut(h, " ")
	tok = strings.TrimSpace(tok)
	if !ok || scheme == "" || tok == "" {
		return domain.Credential{}, domain.Unauthenticated(`authorization header must be "<scheme> <token>"`)
	}
	c.Scheme, c.Token = strings.ToLower(scheme), tok
	return c, nil
}

// loopback says whether a remote address (host:port) is the loopback
// interface, as auth.IsLoopback does.
func loopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	return domain.IsLoopbackHost(strings.Trim(host, "[]"))
}

// authenticate is who the request's caller is: its credential, read once,
// through the node's chain behind delegation.
func (s *Server) authenticate(r *http.Request) (domain.Identity, bool, error) {
	c, err := credentialOf(r)
	if err != nil {
		return domain.Identity{}, true, err
	}
	return s.deps.Authentication.Authenticate(r.Context(), c, strings.TrimSpace(r.Header.Get(HeaderOnBehalfOf)))
}
