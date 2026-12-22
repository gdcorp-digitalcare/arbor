package tokens

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"

	"github.com/loaapp/arbor/domain"
)

// The assertion and the grant (identity/1 §3, docs/2026-11-11-design-identity.md §9.1).
const (
	// AssertionType is the client assertion's type.
	AssertionType = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"
	// AssertionLife is how long an assertion lives (the contract allows 300
	// seconds).
	AssertionLife = 60 * time.Second
	// DefaultDriftLimit is Config.DriftLimit when it is not positive: the
	// first issuer's tolerance on an assertion's time.
	DefaultDriftLimit = 5 * time.Second
	// BackoffMin and BackoffMax bound the wait after an unavailable
	// issuer before the next attempt: the n-th failure in a row waits a
	// draw from [d/2, d], d = min(BackoffMin·2^(n-1), BackoffMax).
	BackoffMin = time.Second
	BackoffMax = time.Minute
)

// maxBody is the most a token response or a discovery document may weigh.
const maxBody = 1 << 20

// Config is what a Source is built from.
type Config struct {
	// Issuer is the issuer URL (its discovery document under
	// /.well-known/openid-configuration).
	Issuer string
	// TokenEndpoint is the token endpoint's URL; "" reads it from the
	// issuer's discovery document on first use, kept once read.
	TokenEndpoint string
	// Subject is the principal the fleet signs as (service:<uuid>); ""
	// refuses every request (domain.CodeTokenSource).
	Subject string
	// Client is the HTTP client every request goes through (the root's,
	// over the node's egress guard).
	Client *http.Client
	Keys   Keys
	// DriftLimit is how far the token endpoint's Date may be from the
	// node's clock before the source warns: the issuer's tolerance on the
	// assertions the node dates (the issuer file's assertion_skew); zero
	// or negative is DefaultDriftLimit.
	DriftLimit time.Duration
	Clock      domain.Clock
	IDs        domain.IDGen
	Random     domain.Random
	Logger     *slog.Logger
}

// Source is the domain.TokenSource against one issuer. A token is cached
// per request in memory and served while it has more than
// domain.MinValid left. Past two thirds of its life a caller starts a
// refresh and is served the cached token without waiting; with less than
// MinValid left, or none, the caller waits for the fetch. There is no
// timer: a token nobody asks for is not refreshed, and the next caller
// waits. Concurrent callers for one request share one fetch, which runs on
// a context detached from its caller's and cancelled by Close. No
// coordination between nodes: every node fetches its own.
type Source struct {
	cfg   Config
	log   *slog.Logger
	stop  context.Context
	close context.CancelFunc
	wg    sync.WaitGroup

	keyMu sync.Mutex // one first key made at a time by this source

	mu       sync.Mutex
	closed   bool
	endpoint string // the token endpoint, given or discovered
	entries  map[domain.TokenRequest]*entry
	drifting bool
	kid      string // the active key's kid as last read (Kid)
}

var _ domain.TokenSource = (*Source)(nil)

// entry is one request's token and the state of its fetches.
type entry struct {
	tok      domain.AccessToken
	have     bool
	issued   time.Time // the fetch's start, by the node's clock
	flight   *flight
	failures int       // unavailable answers in a row
	retryAt  time.Time // no attempt before, after an unavailable answer
	lastErr  error     // the last attempt's error, while retryAt holds
	refusal  string    // the last refusal's error code, logged once per change
}

type flight struct {
	done chan struct{}
	tok  domain.AccessToken
	err  error
}

// New is a Source over cfg. It fetches nothing until a caller asks.
func New(cfg Config) *Source {
	stop, cancel := context.WithCancel(context.Background())
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Source{cfg: cfg, log: log, stop: stop, close: cancel, endpoint: cfg.TokenEndpoint, entries: map[domain.TokenRequest]*entry{}}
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

// noSubject is the source with no principal subject.
func noSubject() error {
	return domain.New(domain.CodeTokenSource, "the token source has no principal subject: the node signs as no principal at the issuer (identity_client)").
		WithDetails(domain.FieldDetail("identity_client", "required", "the principal the fleet signs as, service:<uuid>")).WithRetryable(false)
}

// IssuerUnavailable is domain.CodeTokenIssuer's error.
func IssuerUnavailable(reason string) error {
	return &domain.Error{Code: domain.CodeTokenIssuer, Reason: reason, Retryable: true}
}

// refusalWords are the issuer's RFC 6749 errors the node knows, and what
// each means for it.
func refusalWords(code string) string {
	switch code {
	case "invalid_client":
		return "the fleet's key is not registered for the principal, or the principal is disabled"
	case "invalid_target":
		return "the principal is not one of the app's nodes"
	case "invalid_scope":
		return "a scope the principal may not be given"
	case "access_denied":
		return "the tenant is suspended"
	}
	return "the issuer's error"
}

// errorCode is an issuer's error code as the node keeps it: RFC 6749's
// shape (lower case and underscores), else "unknown".
var errorCode = regexp.MustCompile(`^[a-z_]{1,64}$`)

// Refused is domain.CodeTokenRefused's error with the issuer's error as
// its detail's code; never the issuer's error_description, which may hold
// what should not travel.
func Refused(code string) error {
	if !errorCode.MatchString(code) {
		code = "unknown"
	}
	return &domain.Error{Code: domain.CodeTokenRefused, Reason: "the identity issuer refused the token request (" + code + ")",
		Details: []domain.Detail{{Code: code, Message: refusalWords(code)}}}
}

// Token implements domain.TokenSource.
func (s *Source) Token(ctx context.Context, r domain.TokenRequest) (domain.AccessToken, error) {
	if err := ctx.Err(); err != nil {
		return domain.AccessToken{}, domain.Unavailable("token source: the caller's context is done", err)
	}
	if s.cfg.Subject == "" {
		return domain.AccessToken{}, noSubject()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return domain.AccessToken{}, domain.Unavailable("the token source is closed", nil)
	}
	e := s.entries[r]
	if e == nil {
		e = &entry{}
		s.entries[r] = e
	}
	now := s.cfg.Clock.Now()
	if e.have && e.tok.ExpiresAt.Sub(now) > domain.MinValid {
		// served from the cache; past two thirds of its life a refresh
		// starts, unless one runs or a backoff holds it, and nobody waits
		if e.flight == nil && !now.Before(e.refreshAt()) && !now.Before(e.retryAt) {
			s.start(ctx, r, e)
		}
		tok := e.tok
		s.mu.Unlock()
		return tok, nil
	}
	f := e.flight
	if f == nil {
		if e.lastErr != nil && now.Before(e.retryAt) {
			err := e.lastErr
			s.mu.Unlock()
			return domain.AccessToken{}, err
		}
		f = s.start(ctx, r, e)
	}
	s.mu.Unlock()
	select {
	case <-f.done:
	case <-ctx.Done():
		return domain.AccessToken{}, domain.Unavailable("token source: the caller's context is done", ctx.Err())
	}
	if f.err != nil {
		return domain.AccessToken{}, f.err
	}
	return f.tok, nil
}

// refreshAt is two thirds of the token's life.
func (e *entry) refreshAt() time.Time {
	return e.issued.Add(e.tok.ExpiresAt.Sub(e.issued) * 2 / 3)
}

// start begins a fetch for r. Caller holds mu, and the source is open.
func (s *Source) start(ctx context.Context, r domain.TokenRequest, e *entry) *flight {
	f := &flight{done: make(chan struct{})}
	e.flight = f
	// the fetch keeps the caller's values (its trace) but not its
	// cancellation: other callers may wait on it; Close stops it
	fctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stopWatch := context.AfterFunc(s.stop, cancel)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		defer stopWatch()
		tok, issued, d, err := s.fetch(fctx, r)
		if err != nil && s.stop.Err() != nil {
			err = domain.Unavailable("the token source is closed", nil)
		}
		s.mu.Lock()
		s.settle(fctx, r, e, tok, issued, d, err)
		f.tok, f.err = tok, err
		e.flight = nil
		s.mu.Unlock()
		close(f.done)
	}()
	return f
}

// drift is the difference the fetch measured between the token endpoint's
// Date and the node's clock, positive when the issuer's is ahead; measured
// is false when the response carried no parseable Date (or there was no
// response).
type drift struct {
	d        time.Duration
	measured bool
}

// settle records a fetch's outcome on e, d the drift measured on that
// fetch's own response. Caller holds mu.
func (s *Source) settle(ctx context.Context, r domain.TokenRequest, e *entry, tok domain.AccessToken, issued time.Time, d drift, err error) {
	switch {
	case err == nil:
		e.tok, e.have, e.issued = tok, true, issued
		e.failures, e.retryAt, e.lastErr, e.refusal = 0, time.Time{}, nil, ""
	case domain.HasCode(err, domain.CodeTokenRefused):
		// not retried until the next caller asks: no backoff
		e.failures, e.retryAt, e.lastErr = 0, time.Time{}, nil
		code := ""
		if det := domain.As(err).Details; len(det) > 0 {
			code = det[0].Code
		}
		if code != e.refusal {
			e.refusal = code
			attrs := []any{slog.String("audience", r.Audience), slog.String("app", r.App), slog.String("error", code)}
			if d.measured {
				// whatever the limit: an invalid_client may be the clock
				attrs = append(attrs, slog.Int64("drift_seconds", int64(d.d/time.Second)))
			}
			s.log.WarnContext(ctx, "the identity issuer refused the token request", attrs...)
		}
	case domain.HasCode(err, domain.CodeTokenIssuer):
		e.failures++
		e.retryAt, e.lastErr = s.cfg.Clock.Now().Add(s.backoff(e.failures)), err
		if e.failures == 1 {
			s.log.WarnContext(ctx, "the identity issuer's token endpoint is unavailable",
				slog.String("audience", r.Audience), slog.String("app", r.App), slog.String("reason", domain.As(err).Reason))
		}
	default:
		// the keys' failure, the source closed: answered as it is, the
		// next caller tries again
		e.lastErr = nil
	}
}

// backoff is the wait after the n-th unavailable answer in a row: a draw
// from [d/2, d], d = min(BackoffMin·2^(n-1), BackoffMax).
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

// fetch asks the token endpoint for r with a new assertion: the token, the
// request's start by the node's clock, and the drift measured on the
// token endpoint's response.
func (s *Source) fetch(ctx context.Context, r domain.TokenRequest) (domain.AccessToken, time.Time, drift, error) {
	start := s.cfg.Clock.Now()
	var d drift
	endpoint, err := s.tokenEndpoint(ctx)
	if err != nil {
		return domain.AccessToken{}, start, d, err
	}
	key, err := s.activeKey(ctx)
	if err != nil {
		return domain.AccessToken{}, start, d, err
	}
	assertion, err := s.assertion(key, endpoint, start)
	if err != nil {
		return domain.AccessToken{}, start, d, err
	}
	form := url.Values{
		"grant_type":            {"client_credentials"},
		"client_assertion_type": {AssertionType},
		"client_assertion":      {assertion},
		"audience":              {r.Audience},
	}
	if r.App != "" {
		form.Set("app", r.App)
	}
	if r.Scope != "" {
		form.Set("scope", r.Scope)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return domain.AccessToken{}, start, d, IssuerUnavailable("the token endpoint is not a URL that can be requested")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.cfg.Client.Do(req)
	if err != nil {
		return domain.AccessToken{}, start, d, IssuerUnavailable("the token endpoint is unreachable: " + transportClass(err))
	}
	defer resp.Body.Close()
	d = s.checkDate(ctx, resp.Header.Get("Date"))
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return domain.AccessToken{}, start, d, IssuerUnavailable("the token endpoint's answer could not be read")
	}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		var out struct {
			AccessToken string `json:"access_token"`
			TokenType   string `json:"token_type"`
			ExpiresIn   int64  `json:"expires_in"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			return domain.AccessToken{}, start, d, IssuerUnavailable("the token endpoint's answer is not a token response")
		}
		if out.AccessToken == "" || out.ExpiresIn <= 0 {
			return domain.AccessToken{}, start, d, IssuerUnavailable("the token endpoint's answer has no token or no positive expires_in")
		}
		return domain.AccessToken{Value: out.AccessToken, ExpiresAt: start.Add(time.Duration(out.ExpiresIn) * time.Second)}, start, d, nil
	case resp.StatusCode >= 400 && resp.StatusCode < 500:
		var out struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &out)
		return domain.AccessToken{}, start, d, Refused(out.Error)
	}
	return domain.AccessToken{}, start, d, IssuerUnavailable(fmt.Sprintf("the token endpoint answered status %d", resp.StatusCode))
}

// transportClass is a transport failure's class, never its URL (the
// issuer's path may hold a tenant id).
func transportClass(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	return err.Error()
}

// checkDate measures the token endpoint's Date against the node's clock
// and warns, once per change of state, when they differ by more than the
// drift limit (Config.DriftLimit): an assertion dated by a clock further
// off than the issuer tolerates is refused. Date has one-second
// resolution, so the warning is for a drift of more than the limit, and a
// drift of the limit itself, or within a second of it, may not warn. The
// drift is returned, measured or not, for the fetch that read it.
func (s *Source) checkDate(ctx context.Context, date string) drift {
	if date == "" {
		return drift{}
	}
	at, err := http.ParseTime(date)
	if err != nil {
		return drift{}
	}
	limit := s.cfg.DriftLimit
	if limit <= 0 {
		limit = DefaultDriftLimit
	}
	d := at.Sub(s.cfg.Clock.Now())
	off := d > limit || d < -limit
	s.mu.Lock()
	changed := off != s.drifting
	s.drifting = off
	s.mu.Unlock()
	switch {
	case changed && off:
		s.log.WarnContext(ctx, "the node's clock differs from the identity issuer's: an assertion it dates may be refused",
			slog.Int64("drift_seconds", int64(d/time.Second)))
	case changed:
		s.log.InfoContext(ctx, "the node's clock agrees with the identity issuer's again")
	}
	return drift{d: d, measured: true}
}

// tokenEndpoint is the token endpoint: given, or read from the issuer's
// discovery document once.
func (s *Source) tokenEndpoint(ctx context.Context) (string, error) {
	s.mu.Lock()
	ep := s.endpoint
	s.mu.Unlock()
	if ep != "" {
		return ep, nil
	}
	u := strings.TrimSuffix(s.cfg.Issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", IssuerUnavailable("discovery: the issuer is not a URL that can be requested")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.cfg.Client.Do(req)
	if err != nil {
		return "", IssuerUnavailable("discovery: unreachable: " + transportClass(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", IssuerUnavailable(fmt.Sprintf("discovery: status %d", resp.StatusCode))
	}
	var doc struct {
		Issuer        string `json:"issuer"`
		TokenEndpoint string `json:"token_endpoint"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&doc); err != nil {
		return "", IssuerUnavailable("discovery: not a JSON document")
	}
	if doc.Issuer != s.cfg.Issuer {
		return "", IssuerUnavailable("discovery: the document's issuer is not the configured issuer")
	}
	if t, err := url.Parse(doc.TokenEndpoint); err != nil || !t.IsAbs() || t.Host == "" {
		return "", IssuerUnavailable("discovery: no token_endpoint")
	}
	s.mu.Lock()
	s.endpoint = doc.TokenEndpoint
	s.mu.Unlock()
	return doc.TokenEndpoint, nil
}

// activeKey is the fleet's active key, read at each assertion. When there
// is none it makes the first (EnsureKey, one at a time on this source),
// so of two sources starting at once one key wins and the loser drops its
// own and uses the winner's. The kid read is kept for Kid.
func (s *Source) activeKey(ctx context.Context) (Key, error) {
	k, err := s.cfg.Keys.Active(ctx)
	if err != nil && domain.HasCode(err, CodeKeyNotFound) {
		s.keyMu.Lock()
		k, err = EnsureKey(ctx, s.cfg.Keys, s.log)
		s.keyMu.Unlock()
	}
	if err != nil {
		return Key{}, err
	}
	s.mu.Lock()
	s.kid = k.Kid
	s.mu.Unlock()
	return k, nil
}

// Ensure makes the fleet's key when there is none, as the first assertion
// would, and reads the active key, sending nothing: the node calls it at
// boot, so the operator sees the key (arbor admin fleet-key list) before
// any token is asked for.
func (s *Source) Ensure(ctx context.Context) (Key, error) {
	if err := ctx.Err(); err != nil {
		return Key{}, domain.Unavailable("token source: the caller's context is done", err)
	}
	return s.activeKey(ctx)
}

// Kid is the kid of the active key as the source last read it: at Ensure,
// or at the last assertion it signed; "" before either. A read of memory
// alone, never of the keys: a change of the active key made elsewhere
// shows here at the source's next assertion.
func (s *Source) Kid() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.kid
}

// assertion is the client assertion (identity/1 §3): ES256 by the key,
// kid its thumbprint, typ JWT; iss and sub the principal, aud the token
// endpoint, iat now, exp AssertionLife later, a fresh jti.
func (s *Source) assertion(k Key, endpoint string, now time.Time) (string, error) {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: k.Private, KeyID: k.Kid}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		return "", domain.Internal("the client assertion could not be signed", err)
	}
	payload, err := json.Marshal(struct {
		Iss string `json:"iss"`
		Sub string `json:"sub"`
		Aud string `json:"aud"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
		Jti string `json:"jti"`
	}{s.cfg.Subject, s.cfg.Subject, endpoint, now.Unix(), now.Add(AssertionLife).Unix(), s.cfg.IDs.NewID()})
	if err != nil {
		return "", domain.Internal("the client assertion could not be encoded", err)
	}
	jws, err := signer.Sign(payload)
	if err != nil {
		return "", domain.Internal("the client assertion could not be signed", err)
	}
	return jws.CompactSerialize()
}
