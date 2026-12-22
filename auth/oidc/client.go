package oidc

import (
	"errors"
	"net/http"
	"time"

	"github.com/loaapp/workspace/egress"
)

// DefaultFetchTimeout bounds one fetch of the discovery document or the
// key set.
const DefaultFetchTimeout = 10 * time.Second

// maxRedirects is how many redirects a fetch follows, each one checked
// by the guard as the first request is.
const maxRedirects = 3

// GuardedClient is the client the root hands New: every request, and
// every redirect, checked by the node's egress guard before it is sent
// (https only, unless the operator allows the address with --http-allow;
// a private, loopback or link-local address refused), every connection
// re-checked at the dial, no proxy read from the environment (as
// script/httpmod and module/outbound reach the outside). timeout 0 is
// DefaultFetchTimeout; r nil resolves through the system's resolver.
func GuardedClient(g *egress.Guard, r egress.Resolver, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = DefaultFetchTimeout
	}
	return &http.Client{
		Transport: guarded{g: g, r: r, next: g.Transport()},
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

// guarded checks a request's URL with the guard, then sends it.
type guarded struct {
	g    *egress.Guard
	r    egress.Resolver
	next http.RoundTripper
}

func (t guarded) RoundTrip(req *http.Request) (*http.Response, error) {
	if _, err := t.g.Check(req.Context(), req.URL, t.r); err != nil {
		return nil, err
	}
	return t.next.RoundTrip(req)
}
