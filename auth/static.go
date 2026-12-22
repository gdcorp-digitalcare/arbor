package auth

import (
	"context"
	"slices"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// CodeAuthenticatorUnavailable is a provider that cannot decide (its store
// or its key set unreachable): retryable (docs/2026-11-11-design-identity.md §2.2,
// point 4).
const CodeAuthenticatorUnavailable = "unavailable.authenticator"

// Static is the in-memory authenticator (docs/2026-11-11-design-identity.md §2.3): a
// table from bearer token to identity, for tests and for a composer that
// wants fixed credentials. A bearer token it does not hold is not its to
// judge. It models the failures a real provider has: Unavailable (every
// call unavailable.authenticator), FailNext (the next call fails),
// Expire (that token is now auth.unauthenticated, "token expired") and
// Revoke (that token is now auth.unauthenticated, "token revoked"). Safe
// for concurrent use; the zero value is not, use NewStatic.
type Static struct {
	mu       sync.Mutex
	table    map[string]domain.Identity
	expired  map[string]bool
	revoked  map[string]bool
	down     bool
	failNext error
}

// NewStatic is a Static over a copy of table (token to identity).
func NewStatic(table map[string]domain.Identity) *Static {
	s := &Static{table: map[string]domain.Identity{}, expired: map[string]bool{}, revoked: map[string]bool{}}
	for tok, id := range table {
		s.table[tok] = id
	}
	return s
}

// Put adds or replaces token's identity; a token put again is neither
// expired nor revoked.
func (s *Static) Put(token string, id domain.Identity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.table[token] = id
	delete(s.expired, token)
	delete(s.revoked, token)
}

// Unavailable makes every call fail as unavailable.authenticator (true) or
// work again (false).
func (s *Static) Unavailable(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
}

// FailNext makes the next call fail once with err; nil fails it as
// unavailable.authenticator.
func (s *Static) FailNext(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		err = unavailableAuthenticator("static authenticator unavailable (injected)")
	}
	s.failNext = err
}

// Expire makes token expired: auth.unauthenticated, "token expired".
func (s *Static) Expire(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expired[token] = true
}

// Revoke makes token revoked: auth.unauthenticated, "token revoked".
func (s *Static) Revoke(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revoked[token] = true
}

// Authenticate implements domain.Authenticator.
func (s *Static) Authenticate(ctx context.Context, c domain.Credential) (domain.Identity, bool, error) {
	if err := done(ctx); err != nil {
		return domain.Identity{}, true, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return domain.Identity{}, true, unavailableAuthenticator("static authenticator unavailable")
	}
	if err := s.failNext; err != nil {
		s.failNext = nil
		return domain.Identity{}, true, err
	}
	tok, ok := bearer(c)
	if !ok {
		return domain.Identity{}, false, nil
	}
	id, ok := s.table[tok]
	switch {
	case !ok:
		return domain.Identity{}, false, nil
	case s.revoked[tok]:
		return domain.Identity{}, true, domain.Unauthenticated("token revoked")
	case s.expired[tok]:
		return domain.Identity{}, true, domain.Unauthenticated("token expired")
	}
	id.Scopes, id.Attributes, id.Apps = slices.Clone(id.Scopes), cloneAttributes(id.Attributes), slices.Clone(id.Apps)
	return id, true, nil
}

func unavailableAuthenticator(reason string) error {
	return &domain.Error{Code: CodeAuthenticatorUnavailable, Reason: reason, Retryable: true}
}

// cloneAttributes copies an identity's attributes, each list its own, so a
// caller changing what it was handed changes nothing kept here.
func cloneAttributes(a map[string][]string) map[string][]string {
	if a == nil {
		return nil
	}
	out := make(map[string][]string, len(a))
	for k, v := range a {
		out[k] = slices.Clone(v)
	}
	return out
}
