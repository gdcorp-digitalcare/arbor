package httpmod

import (
	"context"
	"errors"
	"net/url"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/egress"
)

// The address guard (docs/2026-10-10-design-http.md §4) is package egress's, shared
// with the outbound target's webhooks: a call reaches the public internet
// over https and nothing else, unless the operator allows more
// (--http-allow); the node's own address is refused even when allowed.
// Here its refusals become arbor:http's codes.

// newGuard is the guard over the operator's exemptions and the node's own
// addresses; a bad --http-allow entry is req.invalid.
func newGuard(allow, self []string) (*egress.Guard, error) {
	g, err := egress.New(allow, self)
	var bad *egress.BadAllow
	if errors.As(err, &bad) {
		return nil, domain.Invalid("--http-allow takes CIDRs and host:port pairs",
			domain.FieldDetail("http_allow", "format", bad.Error()))
	}
	return g, err
}

// portOf is u's port, or its scheme's.
func portOf(u *url.URL) string { return egress.PortOf(u) }

// guardError is a guard's refusal as a call's failure: a refused target
// is auth.forbidden.http_host, a host that does not resolve a connect
// failure, a URL the guard cannot judge req.invalid.http.
func guardError(err error) error {
	var (
		refused    *egress.Refused
		unresolved *egress.Unresolved
		bad        *egress.BadTarget
	)
	switch {
	case errors.As(err, &refused):
		return hostRefused(refused.Reason)
	case errors.As(err, &unresolved):
		return connectFailed(unresolved.Error(), unresolved.Err)
	case errors.As(err, &bad):
		return invalid("url", bad.Reason)
	}
	return err
}

// check is the guard on a URL about to be sent: its scheme, the operator's
// host:port exemptions, and every address its host resolves to. allowed
// says whether the target is one the operator allowed (it gets baggage).
// A name that does not resolve is a connect failure.
func (m *Module) check(ctx context.Context, u *url.URL) (allowed bool, err error) {
	allowed, err = m.guard.Check(ctx, u, m.cfg.Resolver)
	if err != nil {
		return false, guardError(err)
	}
	return allowed, nil
}
