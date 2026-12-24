// Package credentials is the cache every credential source shares
// (docs/2026-12-20-design-credential-sources.md): a token a kind fetches is
// served from memory by its expiry, refreshed once at a time before it runs
// out, and never served past it. It imports domain alone; the kinds
// (credentials/exec, later awsfed) and the in-memory implementation (Memory)
// sit beside it.
//
// The token lives in memory only: not in a log line, an error text or a
// span. Nothing here logs a token, a fetch's error text or what a command
// printed.
package credentials

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// BackoffMin and BackoffMax bound the wait after a failed fetch before the
// next attempt: the n-th failure in a row waits a draw from [d/2, d],
// d = min(BackoffMin·2^(n-1), BackoffMax).
const (
	// MaxLife is the longest life a token is given: a far expires_at is
	// clamped to a day after the fetch.
	MaxLife = 24 * time.Hour
	// DefaultFetchTimeout is the longest one fetch runs.
	DefaultFetchTimeout = time.Minute
	BackoffMin          = time.Second
	BackoffMax          = time.Minute
)

// Fetch asks what mints the token for one request. It returns a token the
// source validates (ValidateToken); a failure is classified by Source (an
// error with code domain.CodeCredentialRefused or an auth. code is kept, any
// other becomes domain.CodeCredentialSource, its text dropped).
type Fetch func(ctx context.Context, in domain.SecretContext) (domain.AccessToken, error)

// Config is what a Source is built from.
type Config struct {
	// Name is the source's name, logged with its failures.
	Name  string
	Fetch Fetch
	// PerApp keys the cache by the request's app: one token for each app
	// that asks. Off, one token serves every app.
	PerApp bool
	Clock  domain.Clock
	// Random draws the backoff's jitter; nil waits the full interval.
	Random domain.Random
	Logger *slog.Logger
	// FetchTimeout bounds one fetch; 0, or more than DefaultFetchTimeout,
	// is DefaultFetchTimeout.
	FetchTimeout time.Duration
}

// Source is the domain.CredentialSource over one Fetch. A token is served
// while at least min(domain.MinValid, a third of its life) is left; past two
// thirds of its life the next caller starts a refresh, one at a time, and is
// served the current token without waiting; with less than that left the
// caller waits for the fetch. A failed fetch serves the cached token only
// until its expiry, then fails with domain.CodeCredentialSource; failures
// back off by the clock. There is no timer and no goroutine kept: a fetch
// runs on one while it lasts, on a context detached from its caller's (the
// callers share it) and cancelled by Close.
type Source struct {
	cfg   Config
	log   *slog.Logger
	stop  context.Context
	close context.CancelFunc
	wg    sync.WaitGroup

	mu      sync.Mutex
	closed  bool
	gen     uint64 // bumped by ExpireAll
	entries map[string]*entry
}

var _ domain.CredentialSource = (*Source)(nil)

type entry struct {
	tok      domain.AccessToken
	have     bool
	issued   time.Time
	flight   *flight
	failures int
	retryAt  time.Time
	lastErr  error
	gen      uint64 // bumped by Expire
}

type flight struct {
	done  chan struct{}
	tok   domain.AccessToken
	err   error
	stale bool // an Expire came after it began: its token is not served
	gen   [2]uint64
}

// New is a Source. It fetches nothing until a caller asks.
func New(cfg Config) *Source {
	stop, cancel := context.WithCancel(context.Background())
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Source{cfg: cfg, log: log, stop: stop, close: cancel, entries: map[string]*entry{}}
}

// Close stops every fetch in flight and returns once each has ended; a
// caller after it is answered unavailable.
func (s *Source) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.close()
	s.wg.Wait()
}

// Expire drops the cached token of the request's key, so the next caller
// fetches (a gateway answered 401 for it). A fetch that began before it is
// not served or cached: its token may be the one the gateway rejected.
func (s *Source) Expire(in domain.SecretContext) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entries[s.key(in)]; e != nil {
		e.have = false
		e.gen++
		e.retryAt, e.failures, e.lastErr = time.Time{}, 0, nil
	}
}

// ExpireAll drops every cached token.
func (s *Source) ExpireAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen++
	for _, e := range s.entries {
		e.have = false
		e.retryAt, e.failures, e.lastErr = time.Time{}, 0, nil
	}
}

func (s *Source) key(in domain.SecretContext) string {
	if s.cfg.PerApp {
		return in.App
	}
	return ""
}

func closedErr() error { return domain.Unavailable("the credential source is closed", nil) }

func doneErr(err error) error {
	return domain.Unavailable("credential source: the caller's context is done", err)
}

// Credential implements domain.CredentialSource.
func (s *Source) Credential(ctx context.Context, in domain.SecretContext) (domain.AccessToken, error) {
	for {
		tok, retry, err := s.credential(ctx, in)
		if !retry {
			return tok, err
		}
	}
}

// credential is one pass; retry is true when the flight it waited on was
// overtaken by an Expire.
func (s *Source) credential(ctx context.Context, in domain.SecretContext) (tok domain.AccessToken, retry bool, err error) {
	if err := ctx.Err(); err != nil {
		return domain.AccessToken{}, false, doneErr(err)
	}
	k := s.key(in)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return domain.AccessToken{}, false, closedErr()
	}
	now := s.cfg.Clock.Now()
	e := s.entries[k]
	if e == nil {
		s.prune(now)
		e = &entry{}
		s.entries[k] = e
	}
	valid := e.have && now.Before(e.tok.ExpiresAt)
	if valid {
		left := e.tok.ExpiresAt.Sub(now)
		life := e.tok.ExpiresAt.Sub(e.issued)
		if left >= min(domain.MinValid, life/3) {
			// served from the cache; past two thirds of its life a refresh
			// starts, unless one runs or a backoff holds it, and nobody waits
			if e.flight == nil && !now.Before(e.refreshAt()) && !now.Before(e.retryAt) {
				s.start(ctx, in, e)
			}
			tok := e.tok
			s.mu.Unlock()
			return tok, false, nil
		}
	}
	f := e.flight
	if f == nil {
		if now.Before(e.retryAt) {
			// inside a failure's backoff: the cached token while it lasts,
			// else the failure as it was stored
			if valid {
				tok := e.tok
				s.mu.Unlock()
				return tok, false, nil
			}
			err := e.lastErr
			s.mu.Unlock()
			if err == nil {
				err = domain.New(domain.CodeCredentialSource, "the credential source failed and is backing off").WithRetryable(true)
			}
			return domain.AccessToken{}, false, err
		}
		f = s.start(ctx, in, e)
	}
	s.mu.Unlock()
	select {
	case <-f.done:
	case <-ctx.Done():
		return domain.AccessToken{}, false, doneErr(ctx.Err())
	}
	if f.stale {
		return domain.AccessToken{}, true, nil
	}
	if f.err == nil {
		return f.tok, false, nil
	}
	// a failed fetch: the cached token until it expires, never after
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.have && s.cfg.Clock.Now().Before(e.tok.ExpiresAt) {
		return e.tok, false, nil
	}
	return domain.AccessToken{}, false, f.err
}

// prune drops the entries that hold no valid token, no flight and no
// backoff, so a per-app cache does not grow with every app that ever asked.
// Caller holds mu.
func (s *Source) prune(now time.Time) {
	for k, e := range s.entries {
		if e.flight == nil && !(e.have && now.Before(e.tok.ExpiresAt)) && !now.Before(e.retryAt) {
			delete(s.entries, k)
		}
	}
}

// refreshAt is two thirds of the token's life.
func (e *entry) refreshAt() time.Time {
	return e.issued.Add(e.tok.ExpiresAt.Sub(e.issued) / 3 * 2)
}

// start begins a fetch for e. Caller holds mu, and the source is open.
func (s *Source) start(ctx context.Context, in domain.SecretContext, e *entry) *flight {
	f := &flight{done: make(chan struct{}), gen: [2]uint64{s.gen, e.gen}}
	e.flight = f
	// the fetch keeps the caller's values (its trace) but not its
	// cancellation: other callers wait on it; Close stops it
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.fetchTimeout())
	stopWatch := context.AfterFunc(s.stop, cancel)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		defer stopWatch()
		issued := s.cfg.Clock.Now()
		tok, err := s.cfg.Fetch(fctx, in)
		if err == nil {
			now := s.cfg.Clock.Now()
			if err = ValidateToken(tok, now); err == nil && tok.ExpiresAt.After(now.Add(MaxLife)) {
				tok.ExpiresAt = now.Add(MaxLife)
			}
		}
		if err != nil {
			tok = domain.AccessToken{}
			err = s.classify(err)
			if s.stop.Err() != nil {
				err = closedErr()
			}
		}
		s.mu.Lock()
		if f.gen != [2]uint64{s.gen, e.gen} {
			f.stale = true // an Expire came after this fetch began
		} else {
			s.settle(fctx, in, e, tok, issued, err)
		}
		f.tok, f.err = tok, err
		e.flight = nil
		s.mu.Unlock()
		close(f.done)
	}()
	return f
}

func (s *Source) fetchTimeout() time.Duration {
	if d := s.cfg.FetchTimeout; d > 0 && d <= DefaultFetchTimeout {
		return d
	}
	return DefaultFetchTimeout
}

// classify is a fetch's failure as the source answers it: a refusal and an
// auth. error as they are (they are ours and carry no token), anything else
// domain.CodeCredentialSource with its own text dropped, since what a
// command or an issuer said may hold the token.
func (s *Source) classify(err error) error {
	if de := domain.As(err); de != nil {
		switch {
		case de.Code == domain.CodeCredentialSource:
			return err
		case de.Code == domain.CodeCredentialRefused || domain.HasCode(err, "auth"):
			// rebuilt from codes alone: the code, a fixed reason and the
			// details' codes and fields (fixed strings); the free text of
			// the reason and of each detail may hold what an issuer echoed
			out := domain.New(de.Code, "the credential source was refused").WithRetryable(false)
			for _, d := range de.Details {
				out = out.WithDetails(domain.Detail{Field: d.Field, Code: d.Code})
			}
			return out
		}
	}
	return domain.New(domain.CodeCredentialSource, "the credential source could not fetch a token").WithRetryable(true)
}

// settle records a fetch's outcome on e. Caller holds mu.
func (s *Source) settle(ctx context.Context, in domain.SecretContext, e *entry, tok domain.AccessToken, issued time.Time, err error) {
	if err == nil {
		e.tok, e.have, e.issued = tok, true, issued
		e.failures, e.retryAt, e.lastErr = 0, time.Time{}, nil
		return
	}
	// a failure, refused or unavailable, backs off: the next requests are
	// answered the stored error until the clock passes it
	e.failures++
	e.retryAt, e.lastErr = s.cfg.Clock.Now().Add(s.backoff(e.failures)), err
	if e.failures == 1 {
		s.log.WarnContext(ctx, "the credential source could not fetch a token", slog.String("credential", s.cfg.Name), slog.String("app", in.App), slog.String("code", domain.CodeOf(err)))
	}
}

// backoff is the wait after the n-th failure in a row: a draw from
// [d/2, d], d = min(BackoffMin·2^(n-1), BackoffMax).
func (s *Source) backoff(n int) time.Duration {
	d := BackoffMax
	if n < 7 {
		d = min(BackoffMin<<(n-1), BackoffMax)
	}
	half := d / 2
	if s.cfg.Random == nil {
		return d
	}
	return half + time.Duration(s.cfg.Random.Intn(int(d-half)+1))
}

// maxToken is the most a token may weigh.
const maxToken = 8192

// validShape is true for 1 to maxToken visible ASCII characters
// ([\x21-\x7e]), so a token cannot split a header.
func validShape(v string) bool {
	if len(v) < 1 || len(v) > maxToken {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return false
		}
	}
	return true
}

// ValidateToken is nil for a token of 1 to 8192 visible ASCII characters
// (no whitespace or control character) whose expiry is after now.
func ValidateToken(tok domain.AccessToken, now time.Time) error {
	if !validShape(tok.Value) {
		return domain.New(domain.CodeCredentialSource, "the credential source answered a token that is not 1 to 8192 visible ASCII characters").
			WithRetryable(true).WithDetails(domain.Detail{Code: "invalid_token", Message: "a token has no whitespace or control character"})
	}
	if tok.ExpiresAt.IsZero() || !tok.ExpiresAt.After(now) {
		return domain.New(domain.CodeCredentialSource, "the credential source answered a token with no expiry in the future").
			WithRetryable(true).WithDetails(domain.Detail{Code: "invalid_expiry", Message: "a token carries its expiry, and it is in the future"})
	}
	return nil
}
