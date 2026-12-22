package oidc_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/auth/oidc"
	"github.com/loaapp/arbor/auth/oidc/fakeissuer"
	"github.com/loaapp/arbor/domain"
)

// hangGuard bounds a wait on a goroutine of the test's (never a sleep).
const hangGuard = 10 * time.Second

func TestTheKeySetIsFetchedAtFirstUseAndCached(t *testing.T) {
	e := newEnv(t)
	assert.Equal(t, 0, e.keyFetches(), "New fetches nothing")
	e.warm()
	e.warm()
	e.accepts(e.mint(nil, fakeissuer.WithAlg(jose.EdDSA)))
	assert.Equal(t, 1, e.keyFetches(), "cached in memory")
}

func TestRefreshFetchesAtBootAndAFailureRefusesNoConstruction(t *testing.T) {
	e := newEnv(t)
	e.fake.Down(true)
	err := e.p.Refresh(context.Background())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, oidc.CodeIssuerUnavailable))
	tok := e.mint(nil)
	e.unavailable(tok) // outside tokens are 503 until a fetch succeeds
	e.fake.Down(false)
	require.NoError(t, e.p.Refresh(context.Background()), "Refresh is not throttled")
	before := e.keyFetches()
	e.accepts(tok)
	assert.Equal(t, before, e.keyFetches())
}

func TestARotationIsLearnedByOneRefetch(t *testing.T) {
	e := newEnv(t)
	e.warm()
	e.clock.Advance(e.cfg.JWKSRefetch)
	e.fake.Rotate(jose.ES256)
	e.accepts(e.mint(nil))
	assert.Equal(t, 2, e.keyFetches(), "one refetch learned the new key")
	e.accepts(e.mint(nil, fakeissuer.WithKey(e.fake.Kids()[0])))
	assert.Equal(t, 2, e.keyFetches(), "the old key stays in the set")
}

func TestTheRefetchIsThrottled(t *testing.T) {
	e := newEnv(t)
	e.warm()
	e.clock.Advance(e.cfg.JWKSRefetch)
	e.refuses(e.mint(nil, fakeissuer.Unlisted(), fakeissuer.WithKid("unknown-1")), "signing key not known")
	assert.Equal(t, 2, e.keyFetches(), "an unknown kid refetched once")
	e.refuses(e.mint(nil, fakeissuer.Unlisted(), fakeissuer.WithKid("unknown-2")), "signing key not known")
	assert.Equal(t, 2, e.keyFetches(), "a second unknown kid inside jwks_refetch makes no fetch")
	e.clock.Advance(e.cfg.JWKSRefetch - time.Second)
	e.refuses(e.mint(nil, fakeissuer.Unlisted(), fakeissuer.WithKid("unknown-3")), "signing key not known")
	assert.Equal(t, 2, e.keyFetches())
	e.clock.Advance(time.Second)
	e.refuses(e.mint(nil, fakeissuer.Unlisted(), fakeissuer.WithKid("unknown-4")), "signing key not known")
	assert.Equal(t, 3, e.keyFetches(), "after the interval it fetches")
}

func TestARotationInsideTheIntervalWaitsForIt(t *testing.T) {
	e := newEnv(t)
	e.warm()
	e.fake.Rotate(jose.ES256)
	tok := e.mint(nil)
	e.refuses(tok, "signing key not known")
	e.clock.Advance(e.cfg.JWKSRefetch)
	e.accepts(tok)
}

func TestMaxAgeIsHonouredByTheClock(t *testing.T) {
	e := newEnv(t)
	e.fake.SetCacheControl("public, max-age=300")
	e.warm()
	e.clock.Advance(299 * time.Second)
	e.warm()
	assert.Equal(t, 1, e.keyFetches(), "fresh inside its max-age")
	e.clock.Advance(time.Second)
	e.warm() // served from the cache; the refetch starts
	oidc.AwaitFetch(e.p)
	assert.Equal(t, 2, e.keyFetches(), "refreshed at its max-age")
	e.warm()
	assert.Equal(t, 2, e.keyFetches())
}

func TestNoMaxAgeMeansNoRefreshByTheClock(t *testing.T) {
	e := newEnv(t)
	e.warm()
	e.clock.Advance(time.Hour)
	e.warm()
	assert.Equal(t, 1, e.keyFetches())
}

func TestTheIssuerDownWithTheKidCachedVerifies(t *testing.T) {
	e := newEnv(t)
	e.fake.SetCacheControl("max-age=300")
	e.warm()
	e.fake.Down(true)
	e.clock.Advance(time.Hour) // past max-age: a refetch is tried, fails, and the cache serves
	e.warm()
	e.clock.Advance(time.Second)
	e.warm()
}

func TestTheIssuerDownWithTheKidNotCachedIsUnavailable(t *testing.T) {
	e := newEnv(t)
	e.warm()
	e.fake.Down(true)
	e.clock.Advance(e.cfg.JWKSRefetch)
	e.fake.Rotate(jose.ES256)
	tok := e.mint(nil)
	e.unavailable(tok) // the refetch failed: a new key cannot be told from a forged one
	e.unavailable(e.mint(nil, fakeissuer.Unlisted(), fakeissuer.WithKid("another")))
	e.fake.Down(false)
	e.clock.Advance(e.cfg.JWKSRefetch)
	e.accepts(tok) // learned once the issuer is back
}

func TestPastMaxStaleEveryTokenIsUnavailable(t *testing.T) {
	e := newEnv(t)
	e.warm()
	e.fake.Down(true)
	e.clock.Advance(e.cfg.JWKSMaxStale - time.Second)
	tok := e.mint(nil)
	e.accepts(tok)
	e.clock.Advance(time.Second)
	e.unavailable(e.mint(nil)) // a cached kid too
	e.fake.Down(false)
	e.clock.Advance(e.cfg.JWKSRefetch)
	e.warm()
}

func TestAKeyDroppedFromTheSetStopsVerifyingAtTheNextRefetch(t *testing.T) {
	e := newEnv(t)
	e.fake.SetCacheControl("max-age=300")
	tok := e.mint(nil)
	e.accepts(tok)
	e.fake.Drop(e.fake.Kid(jose.ES256))
	e.accepts(tok) // until the next refetch
	e.clock.Advance(300 * time.Second)
	e.accepts(tok) // past max-age the cached set serves while the refetch runs
	oidc.AwaitFetch(e.p)
	e.refuses(tok, "signing key not known")
	assert.Equal(t, 2, e.keyFetches())
	e.accepts(e.mint(nil, fakeissuer.WithAlg(jose.EdDSA)))
}

func TestAKeySetThatChangesBetweenTwoFetches(t *testing.T) {
	e := newEnv(t)
	first := e.fake.Kid(jose.ES256)
	second := e.fake.Rotate(jose.ES256)
	e.fake.ServeSequence([]string{first}, []string{second})
	byFirst := e.mint(nil, fakeissuer.WithKey(first))
	bySecond := e.mint(nil, fakeissuer.WithKey(second))
	e.accepts(byFirst)
	e.refuses(bySecond, "signing key not known")
	e.clock.Advance(e.cfg.JWKSRefetch)
	e.accepts(bySecond)
	e.refuses(byFirst, "signing key not known")
	assert.Equal(t, 2, e.keyFetches())
}

func TestConcurrentCallersOnAColdCacheShareOneFetch(t *testing.T) {
	e := newEnv(t)
	release := e.fake.Hold()
	const n = 8
	toks := make([]string, n)
	for i := range toks {
		toks[i] = e.mint(nil)
	}
	var wg sync.WaitGroup
	errs := make([]error, n)
	start := func(i int) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, errs[i] = e.auth(toks[i])
		}()
	}
	start(0)
	select {
	case <-e.fake.Arrived():
	case <-time.After(hangGuard):
		t.Fatal("the first fetch never reached the issuer")
	}
	for i := 1; i < n; i++ {
		start(i)
	}
	release()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(hangGuard):
		t.Fatal("the callers never returned")
	}
	for i, err := range errs {
		assert.NoError(t, err, "caller %d", i)
	}
	assert.Equal(t, 1, e.keyFetches(), "one fetch for every caller")
	assert.Equal(t, 1, e.discoveryFetches())
}

func TestASlowIssuerAndADoneContext(t *testing.T) {
	e := newEnv(t)
	release := e.fake.Hold()
	ctx, cancel := context.WithCancel(context.Background())
	tok := e.mint(nil)
	got := make(chan error, 1)
	go func() {
		_, _, err := e.p.Authenticate(ctx, bearer(tok))
		got <- err
	}()
	select {
	case <-e.fake.Arrived():
	case <-time.After(hangGuard):
		t.Fatal("the fetch never reached the issuer")
	}
	cancel()
	select {
	case err := <-got:
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "a done context is unavailable: %v", err)
	case <-time.After(hangGuard):
		t.Fatal("a done context did not stop the wait")
	}
	release()
	e.accepts(tok) // the fetch the cancelled caller started was kept
	assert.Equal(t, 1, e.keyFetches())
}

func TestCloseStopsAFetchInFlight(t *testing.T) {
	e := newEnv(t)
	e.fake.Hold()
	got := make(chan error, 1)
	tok := e.mint(nil)
	go func() {
		_, _, err := e.auth(tok)
		got <- err
	}()
	select {
	case <-e.fake.Arrived():
	case <-time.After(hangGuard):
		t.Fatal("the fetch never reached the issuer")
	}
	e.p.Close()
	select {
	case err := <-got:
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, oidc.CodeIssuerUnavailable), "%v", err)
	case <-time.After(hangGuard):
		t.Fatal("Close did not stop the fetch")
	}
}

func TestTheJWKSKeyGivenSkipsDiscovery(t *testing.T) {
	e := newEnv(t, func(c *oidc.Config) { c.JWKS = issuerURL + fakeissuer.KeysPath })
	e.warm()
	e.clock.Advance(e.cfg.JWKSRefetch)
	e.refuses(e.mint(nil, fakeissuer.Unlisted(), fakeissuer.WithKid("unknown")), "signing key not known")
	assert.Equal(t, 0, e.discoveryFetches())
	assert.Equal(t, 2, e.keyFetches())
}

func TestJWKSUnsetReadsJWKSURIAtEachFetch(t *testing.T) {
	e := newEnv(t)
	e.warm()
	assert.Equal(t, 1, e.discoveryFetches())
	e.clock.Advance(e.cfg.JWKSRefetch)
	e.refuses(e.mint(nil, fakeissuer.Unlisted(), fakeissuer.WithKid("unknown")), "signing key not known")
	assert.Equal(t, 2, e.discoveryFetches(), "read again at the refetch")
	assert.Equal(t, 2, e.keyFetches())
}

func TestADiscoveryDocumentNotFoundIsUnavailable(t *testing.T) {
	e := newEnv(t, func(c *oidc.Config) { c.Issuer = issuerURL + "/sub" })
	tok, err := e.fake.Mint(e.claims(map[string]any{"iss": issuerURL + "/sub"}))
	require.NoError(t, err)
	e.unavailable(tok) // the fake serves no discovery under /sub: a 404 is a fetch that failed
}

// Past max-age, a caller whose kid is cached verifies from the cache at
// once while the refetch runs; once it lands, the new set is in use.
func TestPastMaxAgeACachedKidVerifiesWhileTheRefetchRuns(t *testing.T) {
	e := newEnv(t)
	e.fake.SetCacheControl("max-age=300")
	old := e.fake.Kid(jose.ES256)
	byOld := e.mint(nil)
	e.accepts(byOld)
	e.fake.Rotate(jose.ES256)
	e.fake.Drop(old)
	byNew := e.mint(nil)
	e.clock.Advance(300 * time.Second)
	release := e.fake.Hold()
	got := make(chan error, 1)
	go func() {
		_, _, err := e.auth(byOld)
		got <- err
	}()
	select {
	case <-e.fake.Arrived():
	case <-time.After(hangGuard):
		t.Fatal("the refetch never reached the issuer")
	}
	select {
	case err := <-got:
		assert.NoError(t, err, "the cached kid verified while the refetch was held")
	case <-time.After(hangGuard):
		t.Fatal("a caller with a cached kid waited for the refetch")
	}
	release()
	oidc.AwaitFetch(e.p)
	assert.Equal(t, 2, e.keyFetches())
	e.accepts(byNew)
	assert.Equal(t, 2, e.keyFetches(), "the rotated key came with the refetch: no further fetch")
	e.refuses(byOld, "signing key not known")
	assert.Equal(t, 2, e.keyFetches())
}

// Past max-age, a caller whose kid is not cached cannot be judged from the
// cache: it waits for the refetch.
func TestPastMaxAgeAnUnknownKidWaitsForTheRefetch(t *testing.T) {
	e := newEnv(t)
	e.fake.SetCacheControl("max-age=300")
	e.warm()
	e.fake.Rotate(jose.ES256)
	byNew := e.mint(nil)
	e.clock.Advance(300 * time.Second)
	release := e.fake.Hold()
	got := make(chan error, 1)
	go func() {
		_, _, err := e.auth(byNew)
		got <- err
	}()
	select {
	case <-e.fake.Arrived():
	case <-time.After(hangGuard):
		t.Fatal("the refetch never reached the issuer")
	}
	select {
	case err := <-got:
		t.Fatalf("an unknown kid was answered before the refetch landed: %v", err)
	default:
	}
	release()
	select {
	case err := <-got:
		assert.NoError(t, err)
	case <-time.After(hangGuard):
		t.Fatal("the caller never returned")
	}
	assert.Equal(t, 2, e.keyFetches())
}

// A refetch past max-age that fails leaves the cached set serving, and the
// next is held to jwks_refetch.
func TestPastMaxAgeAFailedRefetchLeavesTheCacheServing(t *testing.T) {
	e := newEnv(t)
	e.fake.SetCacheControl("max-age=300")
	e.warm()
	e.fake.Down(true)
	e.clock.Advance(300 * time.Second)
	e.warm()
	oidc.AwaitFetch(e.p)
	e.warm()
	e.fake.Down(false)
	e.warm()
	oidc.AwaitFetch(e.p)
	assert.Equal(t, 1, e.keyFetches(), "inside jwks_refetch after the failed attempt: no fetch")
	e.clock.Advance(e.cfg.JWKSRefetch)
	e.warm()
	oidc.AwaitFetch(e.p)
	assert.Equal(t, 2, e.keyFetches())
}

// The key set's state, what the node's reflection shows: the time of the
// last good fetch and, while the last attempt failed, that failure's
// class; never a URL (the issuer's path holds a tenant id) and no key.
func TestTheKeySetsStateIsTheLastGoodFetchAndTheLastFailuresClass(t *testing.T) {
	e := newEnv(t)
	assert.Equal(t, oidc.KeySetState{}, e.p.State(), "nothing fetched yet")

	require.NoError(t, e.p.Refresh(context.Background()))
	at := e.clock.Now()
	assert.Equal(t, oidc.KeySetState{FetchedAt: at}, e.p.State())

	e.clock.Advance(e.cfg.JWKSRefetch)
	e.fake.Down(true)
	require.Error(t, e.p.Refresh(context.Background()))
	st := e.p.State()
	assert.Equal(t, at, st.FetchedAt, "the last good fetch stands")
	assert.Equal(t, "discovery: unreachable", st.Failure)
	assert.NotContains(t, st.Failure, "example.test")
	assert.NotContains(t, st.Failure, tenant)

	e.fake.Down(false)
	require.NoError(t, e.p.Refresh(context.Background()))
	assert.Equal(t, oidc.KeySetState{FetchedAt: e.clock.Now()}, e.p.State(), "a good fetch clears the failure")
}

// Each class of a failed fetch, as the state names it.
func TestAFailedFetchsClassNamesWhatFailed(t *testing.T) {
	e := newEnv(t, func(c *oidc.Config) { c.JWKS = issuerURL + "/nowhere" })
	require.Error(t, e.p.Refresh(context.Background()))
	assert.Equal(t, "key set: status 404", e.p.State().Failure)
}

// Start begins the boot's fetch and returns at once (the root's call at
// boot): while it is in flight and no set was ever fetched, an outside
// token is unavailable at once, never held behind it; once it lands the
// token verifies with nothing restarted. Close stops it.
func TestStartFetchesWithoutWaitingAndCallersAreNotHeldBehindIt(t *testing.T) {
	e := newEnv(t)
	release := e.fake.Hold()
	e.p.Start(context.Background())
	select {
	case <-e.fake.Arrived():
	case <-time.After(hangGuard):
		t.Fatal("Start's fetch never reached the issuer")
	}
	tok := e.mint(nil)
	e.unavailable(tok)
	assert.Equal(t, oidc.KeySetState{}, e.p.State(), "nothing fetched yet")
	release()
	oidc.AwaitFetch(e.p)
	e.accepts(tok)
	assert.Equal(t, 1, e.keyFetches(), "the boot's one fetch")
}

func TestCloseStopsTheBootsFetch(t *testing.T) {
	e := newEnv(t)
	e.fake.Hold()
	e.p.Start(context.Background())
	select {
	case <-e.fake.Arrived():
	case <-time.After(hangGuard):
		t.Fatal("Start's fetch never reached the issuer")
	}
	e.p.Close()
	done := make(chan struct{})
	go func() { oidc.AwaitFetch(e.p); close(done) }()
	select {
	case <-done:
	case <-time.After(hangGuard):
		t.Fatal("Close did not stop the boot's fetch")
	}
	assert.NotEmpty(t, e.p.State().Failure)
}

// A failed attempt's state carries its time beside its class, and the
// class is one of the bounded words: never the URL, a query, a token or
// a response's body, whatever the failure carried.
func TestAFailuresStateIsItsClassAndItsTime(t *testing.T) {
	const secret = "eyJhbGciOiJFUzI1NiJ9.c2VjcmV0.sig"
	jwks := issuerURL + "/jwks?tenant=" + tenant + "&token=" + secret
	for _, tc := range []struct {
		name  string
		rt    roundTrip
		class string
	}{
		{"a transport error naming the URL", func(r *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("dial %s: refused (%s)", r.URL, secret)
		}, "key set: unreachable"},
		{"a 503 with a body", respond(http.StatusServiceUnavailable, "upstream "+secret+" failed"), "key set: status 503"},
		{"a 200 that is not JSON", respond(http.StatusOK, "<html>"+secret+"</html>"), "key set: not a JSON document"},
		{"a document too large", respond(http.StatusOK, strings.Repeat("x", 1<<20+1)), "key set: the document is too large"},
		{"no keys member", respond(http.StatusOK, `{"token":"`+secret+`"}`), "key set: no keys member"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, func(c *oidc.Config) { c.JWKS = jwks })
			p := oidc.New(e.cfg, e.clock, &http.Client{Transport: tc.rt}, nil)
			t.Cleanup(p.Close)
			require.Error(t, p.Refresh(context.Background()))
			st := p.State()
			assert.Equal(t, tc.class, st.Failure)
			assert.Equal(t, e.clock.Now(), st.FailedAt)
			for _, leak := range []string{"example.test", tenant, "token=", secret, "http"} {
				assert.NotContains(t, st.Failure, leak)
			}
		})
	}
	e := newEnv(t)
	require.NoError(t, e.p.Refresh(context.Background()))
	assert.True(t, e.p.State().FailedAt.IsZero(), "a good fetch: no failure time")
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respond(status int, body string) roundTrip {
	return func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: r}, nil
	}
}

// Await joins the fetch in the air, and fetches nothing once the set has
// landed: a caller that comes after the boot's held fetch landed (the
// harness's AwaitIssuer on a loaded runner, flakes.md 2026-12-13) makes no
// second fetch, as Refresh would.
func TestAwaitJoinsTheFlightAndFetchesNothingOnceLanded(t *testing.T) {
	e := newEnv(t)
	release := e.fake.Hold()
	e.p.Start(context.Background())
	select {
	case <-e.fake.Arrived():
	case <-time.After(hangGuard):
		t.Fatal("the boot's fetch never reached the issuer")
	}
	release()
	oidc.AwaitFetch(e.p) // the boot's fetch has landed before anyone awaits it
	require.False(t, e.p.State().FetchedAt.IsZero(), "the boot's fetch landed")

	ctx, cancel := context.WithTimeout(context.Background(), hangGuard)
	defer cancel()
	require.NoError(t, e.p.Await(ctx))
	assert.Equal(t, 1, e.keyFetches(), "the boot's one fetch, and none after it")
}

// Await on a set never fetched and no flight in the air fetches it.
func TestAwaitFetchesASetItDoesNotHold(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), hangGuard)
	defer cancel()
	require.NoError(t, e.p.Await(ctx))
	assert.Equal(t, 1, e.keyFetches())
	assert.False(t, e.p.State().FetchedAt.IsZero())
}
