package tokens_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth/oidc/fakeissuer"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tokens"
)

// The token source (docs/2026-11-11-design-identity.md §9.1, §11 ID6), on the
// injected clock against the fake issuer in process.

func TestATokenIsServedFromTheCache(t *testing.T) {
	r := newRig(t)
	a, err := r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	assert.Equal(t, t0.Add(900*time.Second), a.ExpiresAt)
	r.clock.Advance(5 * time.Minute)
	b, err := r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	assert.Equal(t, a, b)
	assert.Equal(t, 1, r.fetches())
	assert.Equal(t, 1, r.fake.Fetches(fakeissuer.Discovery), "the token endpoint discovered once")
}

// Past two thirds of its life the triggering caller is served from the
// cache while the refresh runs; the refresh lands; the next caller gets the
// new token with no further fetch.
func TestATokenIsRefreshedAtTwoThirdsOfItsLife(t *testing.T) {
	r := newRig(t)
	a, err := r.src.Token(context.Background(), uplink)
	require.NoError(t, err)

	r.clock.Advance(599 * time.Second)
	same, err := r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	assert.Equal(t, a, same)
	tokens.Idle(r.src)
	assert.Equal(t, 1, r.fetches(), "before two thirds, no refresh")

	r.clock.Advance(2 * time.Second) // 601 s of 900
	release := r.fake.Hold()
	served, err := r.src.Token(context.Background(), uplink) // returns while the issuer holds the refresh
	require.NoError(t, err)
	assert.Equal(t, a, served, "the triggering caller is served from the cache and does not wait")
	r.arrived(t)
	again, err := r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	assert.Equal(t, a, again, "while the refresh runs, the cached token")
	release()
	tokens.Idle(r.src)
	assert.Equal(t, 2, r.fetches())

	b, err := r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	assert.NotEqual(t, a.Value, b.Value, "the refreshed token")
	assert.Equal(t, t0.Add(601*time.Second+900*time.Second), b.ExpiresAt)
	tokens.Idle(r.src)
	assert.Equal(t, 2, r.fetches(), "no further fetch")
}

// With MinValid or less left the caller waits for the fetch.
func TestACallerWaitsPastMinValid(t *testing.T) {
	r := newRig(t)
	a, err := r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	r.clock.Set(a.ExpiresAt.Add(-domain.MinValid))
	release := r.fake.Hold()
	c := async(r.src, context.Background(), uplink)
	r.arrived(t)
	select {
	case got := <-c:
		t.Fatalf("answered before the issuer was: %+v", got)
	default:
	}
	release()
	got := await(t, c)
	require.NoError(t, got.err)
	assert.NotEqual(t, a.Value, got.tok.Value)
	assert.Equal(t, a.ExpiresAt.Add(-domain.MinValid).Add(900*time.Second), got.tok.ExpiresAt)
}

// Concurrent callers for one request share one fetch.
func TestConcurrentCallersShareOneFetch(t *testing.T) {
	r := newRig(t)
	release := r.fake.Hold()
	var cs []<-chan result
	for range 5 {
		cs = append(cs, async(r.src, context.Background(), uplink))
	}
	r.arrived(t)
	release()
	var vals []string
	for _, c := range cs {
		got := await(t, c)
		require.NoError(t, got.err)
		vals = append(vals, got.tok.Value)
	}
	for _, v := range vals {
		assert.Equal(t, vals[0], v)
	}
	assert.Equal(t, 1, r.fetches(), "one fetch")
	assert.Len(t, r.fake.TokenRequests(), 1)
}

// A retry is a new assertion with a fresh jti (the issuer accepts one
// once).
func TestARetryCarriesAFreshJTI(t *testing.T) {
	r := newRig(t)
	r.fake.FailNextToken(http.StatusServiceUnavailable)
	_, err := r.src.Token(context.Background(), uplink)
	require.True(t, domain.HasCode(err, domain.CodeTokenIssuer), "got %v", err)
	r.clock.Advance(tokens.BackoffMin)
	_, err = r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	reqs := r.fake.TokenRequests()
	require.Len(t, reqs, 2)
	assert.NotEmpty(t, reqs[0].Claims["jti"])
	assert.NotEqual(t, reqs[0].Claims["jti"], reqs[1].Claims["jti"], "a fresh jti on the retry")
	assert.NotEqual(t, reqs[0].Form.Get("client_assertion"), reqs[1].Form.Get("client_assertion"), "a new assertion")
}

// The assertion and the request as the issuer saw them.
func TestTheAssertionAsTheIssuerSawIt(t *testing.T) {
	r := newRig(t)
	_, err := r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	reqs := r.fake.TokenRequests()
	require.Len(t, reqs, 1)
	q := reqs[0]
	assert.Equal(t, http.StatusOK, q.Status)
	assert.Equal(t, "ES256", q.Alg)
	assert.Equal(t, r.key.Kid, q.Kid, "the key's thumbprint")
	assert.Equal(t, "JWT", q.Typ)
	assert.Equal(t, subject, q.Claims["iss"])
	assert.Equal(t, subject, q.Claims["sub"])
	assert.Equal(t, iss+fakeissuer.TokenPath, q.Claims["aud"], "the token endpoint")
	assert.Equal(t, float64(t0.Unix()), q.Claims["iat"])
	assert.Equal(t, float64(t0.Add(60*time.Second).Unix()), q.Claims["exp"], "60 seconds")
	assert.Equal(t, "client_credentials", q.Form.Get("grant_type"))
	assert.Equal(t, tokens.AssertionType, q.Form.Get("client_assertion_type"))
	assert.Equal(t, "edge:uplink", q.Form.Get("audience"))
	assert.Equal(t, "helpdesk", q.Form.Get("app"))
	assert.Equal(t, "edge.uplink:connect", q.Form.Get("scope"))

	// app and scope are sent only when set
	_, err = r.src.Token(context.Background(), domain.TokenRequest{Audience: "edge:sandbox"})
	require.NoError(t, err)
	q = r.fake.TokenRequests()[1]
	assert.False(t, q.Form.Has("app"))
	assert.False(t, q.Form.Has("scope"))
}

// ExpiresAt is the request's start plus expires_in, so a slow answer errs
// short.
func TestExpiresAtIsFromTheRequestsStart(t *testing.T) {
	r := newRig(t)
	release := r.fake.Hold()
	c := async(r.src, context.Background(), uplink)
	r.arrived(t)
	r.clock.Advance(20 * time.Second)
	release()
	got := await(t, c)
	require.NoError(t, got.err)
	assert.Equal(t, t0.Add(900*time.Second), got.tok.ExpiresAt, "from the start, not the answer")
}

// A 5xx during a refresh: the cached token is served, and the next
// attempt waits its backoff by the clock.
func TestA5xxIsRetriedWithTheCachedTokenServedAndTheBackoffRespected(t *testing.T) {
	r := newRig(t)
	a, err := r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	r.clock.Advance(601 * time.Second)
	r.fake.FailTokens(http.StatusServiceUnavailable)

	got, err := r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	assert.Equal(t, a, got, "the cached token while the refresh fails")
	tokens.Idle(r.src)
	require.Equal(t, 2, r.fetches())

	// the first failure waits a draw from [BackoffMin/2, BackoffMin]
	r.clock.Advance(tokens.BackoffMin/2 - time.Millisecond)
	got, err = r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	assert.Equal(t, a, got)
	tokens.Idle(r.src)
	assert.Equal(t, 2, r.fetches(), "inside the backoff, no attempt")

	r.clock.Advance(tokens.BackoffMin/2 + time.Millisecond) // past the bound
	_, err = r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	tokens.Idle(r.src)
	require.Equal(t, 3, r.fetches(), "past it, the next attempt")

	// the second failure waits a draw from [BackoffMin, 2·BackoffMin]
	r.fake.FailTokens(0)
	r.clock.Advance(tokens.BackoffMin - time.Millisecond)
	_, err = r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	tokens.Idle(r.src)
	assert.Equal(t, 3, r.fetches(), "the backoff grows")
	r.clock.Advance(tokens.BackoffMin + time.Millisecond)
	_, err = r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	tokens.Idle(r.src)
	require.Equal(t, 4, r.fetches())
	b, err := r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	assert.NotEqual(t, a.Value, b.Value, "the refresh landed once the issuer answered")
	assert.Equal(t, 1, r.logs.count(slog.LevelWarn, "unavailable"), "logged when the failures began")
}

// With no token cached, the caller inside the backoff is answered the
// last failure at once, sending nothing.
func TestInsideTheBackoffACallerWithNoTokenIsAnsweredAtOnce(t *testing.T) {
	r := newRig(t)
	r.fake.FailTokens(http.StatusBadGateway)
	_, err := r.src.Token(context.Background(), uplink)
	require.True(t, domain.HasCode(err, domain.CodeTokenIssuer))
	assert.True(t, domain.As(err).Retryable)
	_, err = r.src.Token(context.Background(), uplink)
	require.True(t, domain.HasCode(err, domain.CodeTokenIssuer))
	assert.Equal(t, 1, r.fetches())
}

// invalid_client is not retried until the next caller asks, and it is
// logged once per change.
func TestInvalidClientIsNotRetriedUntilTheNextCallerAndLoggedOnce(t *testing.T) {
	r := newRig(t)
	r.fake.Unregister(subject, r.key.Kid)
	_, err := r.src.Token(context.Background(), uplink)
	require.True(t, domain.HasCode(err, domain.CodeTokenRefused), "got %v", err)
	assert.False(t, domain.As(err).Retryable)
	r.clock.Advance(time.Hour)
	tokens.Idle(r.src)
	assert.Equal(t, 1, r.fetches(), "nothing retried on its own")
	_, err = r.src.Token(context.Background(), uplink)
	require.True(t, domain.HasCode(err, domain.CodeTokenRefused))
	assert.Equal(t, 2, r.fetches(), "the next caller asks again, no backoff")
	assert.Equal(t, 1, r.logs.count(slog.LevelWarn, "refused"), "logged once")

	// a change of the refusal is logged again
	r.register(t, r.key)
	r.fake.Suspend(true)
	_, err = r.src.Token(context.Background(), uplink)
	require.True(t, domain.HasCode(err, domain.CodeTokenRefused))
	assert.Equal(t, 2, r.logs.count(slog.LevelWarn, "refused"))
}

// Each 4xx's error is the detail's code; the issuer's description never
// travels.
func TestEachRefusalCarriesTheIssuersError(t *testing.T) {
	for _, tc := range []struct {
		code  string
		setup func(r *rig)
		req   domain.TokenRequest
	}{
		{"invalid_client", func(r *rig) { r.fake.Unregister(subject, r.key.Kid) }, uplink},
		{"invalid_target", func(*rig) {}, domain.TokenRequest{Audience: "edge:uplink", App: "billing", Scope: "edge.uplink:connect"}},
		{"invalid_scope", func(r *rig) { r.fake.Scopes(subject, "edge.blobs:use") }, uplink},
		{"access_denied", func(r *rig) { r.fake.Suspend(true) }, uplink},
	} {
		t.Run(tc.code, func(t *testing.T) {
			r := newRig(t)
			tc.setup(r)
			_, err := r.src.Token(context.Background(), tc.req)
			require.Error(t, err)
			e := domain.As(err)
			assert.Equal(t, domain.CodeTokenRefused, e.Code)
			assert.False(t, e.Retryable)
			require.Len(t, e.Details, 1)
			assert.Equal(t, tc.code, e.Details[0].Code)
			assert.NotContains(t, e.Error(), "fakeissuer", "never the issuer's error_description")
			assert.NotContains(t, e.Details[0].Message, "fakeissuer")
			assert.Equal(t, tc.code, r.logs.attr("refused", "error").String())
		})
	}
}

// The token endpoint's Date against the node's clock: a warning once per
// change of state, naming the drift in seconds.
func TestTheDateDriftIsWarnedOncePerChange(t *testing.T) {
	r := newRig(t)
	var mu sync.Mutex
	offset := 45 * time.Second
	r.fake.SetClock(func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return r.clock.Now().Add(offset)
	})
	setOffset := func(d time.Duration) { mu.Lock(); offset = d; mu.Unlock() }
	ask := func(req domain.TokenRequest) {
		t.Helper()
		_, err := r.src.Token(context.Background(), req)
		require.NoError(t, err)
	}
	ask(uplink)
	assert.Equal(t, 1, r.logs.count(slog.LevelWarn, "clock"))
	assert.Equal(t, int64(45), r.logs.attr("clock differs", "drift_seconds").Int64())
	ask(blobs)
	assert.Equal(t, 1, r.logs.count(slog.LevelWarn, "clock"), "not per request")

	setOffset(3 * time.Second)
	ask(domain.TokenRequest{Audience: "edge:sandbox"})
	assert.Equal(t, 1, r.logs.count(slog.LevelInfo, "agrees"), "back within the default 5 seconds")
	setOffset(-40 * time.Second)
	ask(domain.TokenRequest{Audience: "edge:sandbox", App: "helpdesk"})
	assert.Equal(t, 2, r.logs.count(slog.LevelWarn, "clock"), "a change of state warns again")
	assert.Equal(t, int64(-40), r.logs.attr("clock differs", "drift_seconds").Int64())
}

// offsetIssuer sets the fake issuer's clock d from the node's.
func (r *rig) offsetIssuer(d time.Duration) {
	r.fake.SetClock(func() time.Time { return r.clock.Now().Add(d) })
}

// The limit is Config.DriftLimit, by default tokens.DefaultDriftLimit (5
// seconds, the outside issuer's tolerance on an assertion): a drift of
// more than it warns, a drift of it does not.
func TestTheDriftLimitIsTheConfiguredOne(t *testing.T) {
	assert.Equal(t, 5*time.Second, tokens.DefaultDriftLimit)
	for _, tc := range []struct {
		name   string
		limit  time.Duration
		offset time.Duration
		warns  bool
	}{
		{"the default, 6 seconds ahead", 0, 6 * time.Second, true},
		{"the default, 6 seconds behind", 0, -6 * time.Second, true},
		{"the default, 5 seconds ahead", 0, 5 * time.Second, false},
		{"the default, 5 seconds behind", 0, -5 * time.Second, false},
		{"a negative limit is the default", -time.Second, 6 * time.Second, true},
		{"30 seconds, 20 seconds ahead", 30 * time.Second, 20 * time.Second, false},
		{"30 seconds, 31 seconds ahead", 30 * time.Second, 31 * time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.offsetIssuer(tc.offset)
			src := r.sourceWith(t, func(c *tokens.Config) { c.DriftLimit = tc.limit })
			_, err := src.Token(context.Background(), uplink)
			require.NoError(t, err)
			if tc.warns {
				assert.Equal(t, 1, r.logs.count(slog.LevelWarn, "clock differs"))
				assert.Equal(t, int64(tc.offset/time.Second), r.logs.attr("clock differs", "drift_seconds").Int64())
			} else {
				assert.Zero(t, r.logs.count(slog.LevelWarn, "clock differs"))
			}
		})
	}
}

// A refusal's log line names the drift measured on its own response,
// whatever the limit: signed, positive when the issuer's clock is ahead.
func TestARefusalNamesTheMeasuredDrift(t *testing.T) {
	for _, offset := range []time.Duration{12 * time.Second, -12 * time.Second} {
		t.Run(offset.String(), func(t *testing.T) {
			r := newRig(t)
			r.offsetIssuer(offset)
			r.fake.Unregister(subject, r.key.Kid)
			_, err := r.src.Token(context.Background(), uplink)
			require.True(t, domain.HasCode(err, domain.CodeTokenRefused), "%v", err)
			assert.Equal(t, 1, r.logs.count(slog.LevelWarn, "refused the token request"))
			assert.Equal(t, "invalid_client", r.logs.attr("refused the token request", "error").String())
			require.True(t, r.logs.has("refused the token request", "drift_seconds"))
			assert.Equal(t, int64(offset/time.Second), r.logs.attr("refused the token request", "drift_seconds").Int64())
			assert.Equal(t, 1, r.logs.count(slog.LevelWarn, "clock differs"), "past the default limit, the drift warning too")
		})
	}

	// within the limit the refusal still names it
	r := newRig(t)
	r.offsetIssuer(2 * time.Second)
	r.fake.Unregister(subject, r.key.Kid)
	_, err := r.src.Token(context.Background(), uplink)
	require.True(t, domain.HasCode(err, domain.CodeTokenRefused))
	assert.Equal(t, int64(2), r.logs.attr("refused the token request", "drift_seconds").Int64())
	assert.Zero(t, r.logs.count(slog.LevelWarn, "clock differs"))
}

// noDate is a transport that drops the Date header from every response.
type noDate struct{ next http.RoundTripper }

func (n noDate) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := n.next.RoundTrip(req)
	if resp != nil {
		resp.Header.Del("Date")
	}
	return resp, err
}

// A refusal whose response carries no Date names no drift.
func TestARefusalWithoutADateNamesNoDrift(t *testing.T) {
	r := newRig(t)
	r.offsetIssuer(12 * time.Second)
	r.fake.Unregister(subject, r.key.Kid)
	src := r.sourceWith(t, func(c *tokens.Config) { c.Client = &http.Client{Transport: noDate{r.fake.Transport()}} })
	_, err := src.Token(context.Background(), uplink)
	require.True(t, domain.HasCode(err, domain.CodeTokenRefused), "%v", err)
	assert.Equal(t, 1, r.logs.count(slog.LevelWarn, "refused the token request"))
	assert.False(t, r.logs.has("refused the token request", "drift_seconds"), "no Date, no drift")
	assert.Zero(t, r.logs.count(slog.LevelWarn, "clock differs"))
}

// Two sources starting at once on one empty Keys: both generate, one key
// wins, the loser drops its own and signs with the winner's.
func TestTwoSourcesStartingAtOnceEndWithOneKey(t *testing.T) {
	r := newRig(t)
	keys := tokens.NewMemoryKeys()
	keys.Race(tokens.OpPut, 2) // both have read no active key and made one before either writes
	a, b := r.source(t, keys, ""), r.source(t, keys, "")
	ca, cb := async(a, context.Background(), uplink), async(b, context.Background(), uplink)
	await(t, ca)
	await(t, cb) // refused: the key is not registered; what matters is which key signed
	held, err := keys.List(context.Background())
	require.NoError(t, err)
	require.Len(t, held, 1, "one key")
	assert.True(t, held[0].Active)
	assert.Equal(t, 2, keys.Calls(tokens.OpPut), "both generated and put")
	reqs := r.fake.TokenRequests()
	require.Len(t, reqs, 2)
	for _, q := range reqs {
		assert.Equal(t, held[0].Kid, q.Kid, "both sign with the winner's key")
	}
	assert.Equal(t, 1, r.logs.count(slog.LevelInfo, "fleet's key was made"))
}

// A second source on the same Keys signs with the first's key.
func TestASecondSourceSignsWithTheFirstsKey(t *testing.T) {
	r := newRig(t)
	keys := tokens.NewMemoryKeys()
	first := r.source(t, keys, "")
	_, err := first.Token(context.Background(), uplink)
	require.True(t, domain.HasCode(err, domain.CodeTokenRefused), "the new key is not registered yet (invalid_client): %v", err)
	made, err := keys.Active(context.Background())
	require.NoError(t, err)
	r.register(t, made) // the operator registers it (§9.3)

	second := r.source(t, keys, "")
	_, err = second.Token(context.Background(), uplink)
	require.NoError(t, err)
	reqs := r.fake.TokenRequests()
	assert.Equal(t, made.Kid, reqs[len(reqs)-1].Kid)
	held, err := keys.List(context.Background())
	require.NoError(t, err)
	assert.Len(t, held, 1)
}

// The active key is read at each assertion: a change reaches the next one
// without a new source.
func TestAChangeOfTheActiveKeyReachesTheNextAssertion(t *testing.T) {
	r := newRig(t)
	_, err := r.src.Token(context.Background(), uplink)
	require.NoError(t, err)
	next, err := tokens.NewKey()
	require.NoError(t, err)
	require.NoError(t, r.keys.Put(context.Background(), next))
	r.register(t, next)
	require.NoError(t, r.keys.SetActive(context.Background(), next.Kid, r.key.Kid))
	_, err = r.src.Token(context.Background(), blobs)
	require.NoError(t, err)
	reqs := r.fake.TokenRequests()
	require.Len(t, reqs, 2)
	assert.Equal(t, r.key.Kid, reqs[0].Kid)
	assert.Equal(t, next.Kid, reqs[1].Kid)
}

// Close cancels a fetch in flight and returns once it has ended.
func TestCloseCancelsAFetchInFlight(t *testing.T) {
	r := newRig(t)
	release := r.fake.Hold()
	defer release()
	c := async(r.src, context.Background(), uplink)
	r.arrived(t)
	closed := make(chan struct{})
	go func() { r.src.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return while a fetch was held")
	}
	got := await(t, c)
	require.Error(t, got.err)
	assert.True(t, domain.HasCode(got.err, domain.CodeUnavailable), "got %v", got.err)
	_, err := r.src.Token(context.Background(), uplink)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "closed: %v", err)
	assert.Equal(t, 0, r.fetches(), "nothing answered")
}

// A caller whose context is done stops waiting; the fetch goes on for the
// others.
func TestACallerWhoseContextEndsStopsWaiting(t *testing.T) {
	r := newRig(t)
	release := r.fake.Hold()
	ctx, cancel := context.WithCancel(context.Background())
	c := async(r.src, ctx, uplink)
	r.arrived(t)
	other := async(r.src, context.Background(), uplink)
	cancel()
	got := await(t, c)
	assert.True(t, domain.HasCode(got.err, domain.CodeUnavailable), "got %v", got.err)
	release()
	ok := await(t, other)
	require.NoError(t, ok.err)
	assert.Equal(t, 1, r.fetches())
}

func TestASourceWithNoSubjectRefusesEveryRequest(t *testing.T) {
	r := newRig(t)
	s := tokens.New(tokens.Config{Issuer: iss, Client: r.fake.Client(), Keys: r.keys, Clock: r.clock, IDs: memory.NewIDGen("j"), Random: domain.SeededRandom(1)})
	t.Cleanup(s.Close)
	_, err := s.Token(context.Background(), uplink)
	require.Error(t, err)
	e := domain.As(err)
	assert.Equal(t, domain.CodeTokenSource, e.Code)
	assert.False(t, e.Retryable)
	require.NotEmpty(t, e.Details)
	assert.Equal(t, "identity_client", e.Details[0].Field)
	assert.Equal(t, 0, r.fetches()+r.fake.Fetches(fakeissuer.Discovery), "nothing sent")
}

func TestAGivenTokenEndpointIsNotDiscovered(t *testing.T) {
	r := newRig(t)
	s := tokens.New(tokens.Config{Issuer: iss, TokenEndpoint: iss + fakeissuer.TokenPath, Subject: subject, Client: r.fake.Client(), Keys: r.keys,
		Clock: r.clock, IDs: memory.NewIDGen("j"), Random: domain.SeededRandom(1)})
	t.Cleanup(s.Close)
	_, err := s.Token(context.Background(), uplink)
	require.NoError(t, err)
	assert.Equal(t, 0, r.fake.Fetches(fakeissuer.Discovery))
}

func TestTheKeysFailingIsAnsweredAndNothingIsSent(t *testing.T) {
	r := newRig(t)
	r.keys.Unavailable(true)
	_, err := r.src.Token(context.Background(), uplink)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	assert.Equal(t, 0, r.fetches())
	r.keys.Unavailable(false)
	_, err = r.src.Token(context.Background(), uplink)
	require.NoError(t, err, "the next caller asks again")
}

// A transport failure, and an answer that is not the token response, are
// unavailable.token_issuer.
func TestAnAnswerThatIsNotATokenIsUnavailable(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":           `<html>`,
		"no token":           `{"token_type":"Bearer","expires_in":900}`,
		"no positive expiry": `{"access_token":"x","token_type":"Bearer","expires_in":0}`,
		"a string expiry":    `{"access_token":"x","token_type":"Bearer","expires_in":"900"}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			s := tokens.New(tokens.Config{Issuer: iss, TokenEndpoint: iss + "/token", Subject: subject, Client: client, Keys: r.keys,
				Clock: r.clock, IDs: memory.NewIDGen("j"), Random: domain.SeededRandom(1)})
			t.Cleanup(s.Close)
			_, err := s.Token(context.Background(), uplink)
			assert.True(t, domain.HasCode(err, domain.CodeTokenIssuer), "got %v", err)
			assert.True(t, domain.As(err).Retryable)
		})
	}
	t.Run("down", func(t *testing.T) {
		r := newRig(t)
		r.fake.Down(true)
		_, err := r.src.Token(context.Background(), uplink)
		assert.True(t, domain.HasCode(err, domain.CodeTokenIssuer), "got %v", err)
		assert.NotContains(t, domain.As(err).Error(), "/t/", "never the issuer's path")
	})
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
