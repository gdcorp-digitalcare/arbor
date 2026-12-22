package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"

	"github.com/loaapp/arbor/domain"
)

// CodeIssuerUnavailable is the outside issuer's key set out of reach where
// the node cannot decide (docs/2026-11-11-design-identity.md §7): never fetched, a
// kid it does not hold while the issuer is unreachable, or the cache past
// jwks_max_stale. Retryable (503).
const CodeIssuerUnavailable = "unavailable.identity_issuer"

// maxDocument is the most a discovery document or a key set may weigh.
const maxDocument = 1 << 20

// keySet is the issuer's key set as the node holds it (§4.5), refreshed on
// the request path by the clock, never by a goroutine of its own: a fetch
// starts when a caller needs one (the set never fetched, past its max-age,
// past jwks_max_stale, or a kid it does not hold) and the last attempt was
// at least jwks_refetch ago; concurrent callers share the one fetch in
// flight. Only a caller that cannot be judged from the cache waits for it
// (no set, past jwks_max_stale, a kid it does not hold): past max-age a
// cached kid verifies at once while the refetch runs (stale while
// revalidate), and the new set is swapped in under the mutex when it
// lands; a failed refetch leaves the cached set serving. The fetch runs on a goroutine that ends with its request (the
// client's timeout bounds it, and Close cancels it): a caller whose
// context is done stops waiting and is answered unavailable, and the
// others keep the fetch.
type keySet struct {
	cfg    Config
	client *http.Client
	clock  domain.Clock
	log    *slog.Logger
	stop   context.Context

	mu         sync.Mutex
	keys       []jose.JSONWebKey
	have       bool      // a fetch has succeeded
	fetchedAt  time.Time // the last good fetch
	freshUntil time.Time // its max-age; zero: none given
	attempted  bool
	attemptAt  time.Time // the last fetch started
	lastFailed bool      // the last fetch failed
	failure    string    // its class, while lastFailed (fetchError.class)
	failedAt   time.Time // when it failed, while lastFailed
	flight     *flight
}

// flight is a fetch in flight. background is the boot's (Start): a caller
// with no set to judge by is answered unavailable at once rather than
// held behind it, so a slow issuer at boot holds no request.
type flight struct {
	done       chan struct{}
	background bool
}

func unavailableIssuer(reason string) error {
	return &domain.Error{Code: CodeIssuerUnavailable, Reason: reason, Retryable: true}
}

// lookup is the keys under kid. A kid in the cached set, within
// jwks_max_stale, is answered from the cache at once, past max-age too:
// the refetch then starts and no caller waits for it. An unknown kid
// refetches the set and waits for it, at most
// once per jwks_refetch; within that interval it is refused ("signing key
// not known") when the last fetch succeeded, and unavailable when it
// failed (a new key cannot be told from a forged one).
func (s *keySet) lookup(ctx context.Context, kid string) ([]jose.JSONWebKey, error) {
	tried := false
	for {
		s.mu.Lock()
		now := s.clock.Now()
		stale := s.have && !now.Before(s.fetchedAt.Add(s.cfg.JWKSMaxStale))
		expired := s.have && !s.freshUntil.IsZero() && !now.Before(s.freshUntil)
		keys := s.find(kid)
		may := !s.attempted || !now.Before(s.attemptAt.Add(s.cfg.JWKSRefetch))
		if len(keys) > 0 && !stale {
			// judged from the cache: past max-age the refetch starts (unless
			// one is in flight or the throttle holds it) and nobody waits
			if expired && s.flight == nil && may {
				s.start(ctx, now)
			}
			s.mu.Unlock()
			return keys, nil
		}
		if f := s.flight; f != nil && f.background && !s.have {
			s.mu.Unlock()
			return nil, unavailableIssuer("the identity issuer's key set is being fetched for the first time")
		}
		if f := s.flight; f != nil {
			s.mu.Unlock()
			select {
			case <-f.done:
			case <-ctx.Done():
				return nil, domain.Unavailable("authentication: the caller's context is done", ctx.Err())
			}
			tried = true
			continue
		}
		// no key to judge by (none cached under kid, no set, or past
		// jwks_max_stale): wait for a fetch, at most once per jwks_refetch
		if may && !tried {
			f := s.start(ctx, now)
			s.mu.Unlock()
			select {
			case <-f.done:
			case <-ctx.Done():
				return nil, domain.Unavailable("authentication: the caller's context is done", ctx.Err())
			}
			tried = true
			continue
		}
		have, lastFailed := s.have, s.lastFailed
		s.mu.Unlock()
		switch {
		case !have:
			return nil, unavailableIssuer("the identity issuer's key set has not been fetched")
		case stale:
			return nil, unavailableIssuer("the identity issuer's key set is past its maximum age while the issuer is unreachable")
		case lastFailed:
			return nil, unavailableIssuer("the identity issuer is unreachable and the token's signing key is not known")
		}
		return nil, domain.Unauthenticated("signing key not known")
	}
}

// find is the keys under kid in the set held. Caller holds mu.
func (s *keySet) find(kid string) []jose.JSONWebKey {
	var out []jose.JSONWebKey
	for _, k := range s.keys {
		if k.KeyID == kid {
			out = append(out, k)
		}
	}
	return out
}

// start begins a fetch. Caller holds mu.
func (s *keySet) start(ctx context.Context, now time.Time) *flight {
	f := &flight{done: make(chan struct{})}
	s.flight, s.attempted, s.attemptAt = f, true, now
	// the fetch keeps the caller's values (its trace) but not its
	// cancellation: other callers may be waiting on it; Close stops it
	fctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stopWatch := context.AfterFunc(s.stop, cancel)
	go func() {
		defer cancel()
		defer stopWatch()
		keys, maxAge, err := s.fetch(fctx)
		s.mu.Lock()
		defer s.mu.Unlock()
		at := s.clock.Now()
		if err != nil {
			s.lastFailed, s.failure, s.failedAt = true, classOf(err), at
			s.log.WarnContext(fctx, "the identity issuer's key set could not be fetched", slog.String("class", err.Error()))
		} else {
			s.keys, s.have, s.fetchedAt, s.lastFailed, s.failure, s.failedAt = keys, true, at, false, "", time.Time{}
			s.freshUntil = time.Time{}
			if maxAge > 0 {
				s.freshUntil = at.Add(maxAge)
			}
		}
		s.flight = nil
		close(f.done)
	}()
	return f
}

// begin starts a fetch now, whatever the interval, and returns at once
// (the root's fetch at boot): a flight already in the air is left alone.
// The fetch is the set's own, stopped by Close; it logs its failure.
func (s *keySet) begin(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.flight == nil {
		s.start(ctx, s.clock.Now()).background = true
	}
}

// refresh fetches the set now, whatever the interval: nil, or why it
// failed.
func (s *keySet) refresh(ctx context.Context) error {
	return s.join(ctx, true)
}

// await is refresh without a fetch of a set held: it joins a flight in the
// air, and starts one only when the set is not held or the last attempt
// failed.
func (s *keySet) await(ctx context.Context) error {
	return s.join(ctx, false)
}

// join waits for the flight in the air, else starts one when always is
// set or the set is not held (or the last attempt failed): nil, or why the
// set could not be fetched.
func (s *keySet) join(ctx context.Context, always bool) error {
	s.mu.Lock()
	f := s.flight
	if f == nil {
		if !always && s.have && !s.lastFailed {
			s.mu.Unlock()
			return nil
		}
		f = s.start(ctx, s.clock.Now())
	}
	s.mu.Unlock()
	select {
	case <-f.done:
	case <-ctx.Done():
		return domain.Unavailable("the identity issuer's key set: the caller's context is done", ctx.Err())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastFailed || !s.have {
		return unavailableIssuer("the identity issuer's key set could not be fetched")
	}
	return nil
}

// KeySetState is the key set as the node holds it, for the node's
// reflection: when the last fetch succeeded (zero: never) and, while the
// last attempt failed, that failure's class ("discovery: unreachable",
// "key set: status 503") and when it failed (zero once a fetch
// succeeded). Never a URL, a query, a token or a body; never a key.
type KeySetState struct {
	FetchedAt time.Time
	Failure   string
	FailedAt  time.Time
}

// state is the set's KeySetState.
func (s *keySet) state() KeySetState {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := KeySetState{}
	if s.have {
		st.FetchedAt = s.fetchedAt
	}
	if s.lastFailed {
		st.Failure, st.FailedAt = s.failure, s.failedAt
	}
	return st
}

// fetchError is a fetch's failure: its class ("<what>: <kind>", bounded
// and never a URL, since the issuer's path may hold a tenant id) and,
// for the log alone, what the transport said; never a body.
type fetchError struct{ class, detail string }

func (e fetchError) Error() string {
	if e.detail == "" {
		return e.class
	}
	return e.class + ": " + e.detail
}

// classOf is a fetch failure's class.
func classOf(err error) string {
	var fe fetchError
	if errors.As(err, &fe) {
		return fe.class
	}
	return "fetch failed"
}

// fetch reads the key set: from jwks when configured, else from the
// jwks_uri of the issuer's discovery document, read again at each fetch.
func (s *keySet) fetch(ctx context.Context) ([]jose.JSONWebKey, time.Duration, error) {
	keysURL := s.cfg.JWKS
	if keysURL == "" {
		var doc struct {
			Issuer  string `json:"issuer"`
			JWKSURI string `json:"jwks_uri"`
		}
		if _, err := s.get(ctx, strings.TrimSuffix(s.cfg.Issuer, "/")+"/.well-known/openid-configuration", "discovery", &doc); err != nil {
			return nil, 0, err
		}
		if doc.Issuer != s.cfg.Issuer {
			return nil, 0, fetchError{class: "discovery: the document's issuer is not the configured issuer"}
		}
		if u, err := url.Parse(doc.JWKSURI); err != nil || !u.IsAbs() || u.Host == "" {
			return nil, 0, fetchError{class: "discovery: no jwks_uri"}
		}
		keysURL = doc.JWKSURI
	}
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	h, err := s.get(ctx, keysURL, "key set", &set)
	if err != nil {
		return nil, 0, err
	}
	if set.Keys == nil {
		return nil, 0, fetchError{class: "key set: no keys member"}
	}
	var keys []jose.JSONWebKey
	for _, raw := range set.Keys {
		var k jose.JSONWebKey
		// a key the library cannot read, a private or symmetric one, or one
		// for encryption is not a signing key of this issuer's: skipped
		if err := k.UnmarshalJSON(raw); err != nil || !k.Valid() || !k.IsPublic() || k.KeyID == "" || (k.Use != "" && k.Use != "sig") {
			continue
		}
		keys = append(keys, k)
	}
	return keys, maxAge(h.Get("Cache-Control")), nil
}

// get reads one JSON document into v.
func (s *keySet) get(ctx context.Context, u, what string, v any) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fetchError{class: what + ": a URL that cannot be requested"}
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fetchError{class: what + ": unreachable", detail: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fetchError{class: fmt.Sprintf("%s: status %d", what, resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDocument+1))
	if err != nil {
		return nil, fetchError{class: what + ": the body could not be read"}
	}
	if len(body) > maxDocument {
		return nil, fetchError{class: what + ": the document is too large"}
	}
	if err := json.Unmarshal(body, v); err != nil {
		return nil, fetchError{class: what + ": not a JSON document"}
	}
	return resp.Header, nil
}

// maxAge is the max-age directive of a Cache-Control header, 0 for none.
func maxAge(cc string) time.Duration {
	for _, d := range strings.Split(cc, ",") {
		name, val, ok := strings.Cut(strings.TrimSpace(d), "=")
		if !ok || !strings.EqualFold(name, "max-age") {
			continue
		}
		n, err := strconv.ParseInt(strings.Trim(val, `"`), 10, 64)
		if err != nil || n <= 0 {
			return 0
		}
		return time.Duration(n) * time.Second
	}
	return 0
}
