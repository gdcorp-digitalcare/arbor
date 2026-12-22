// Package credentialstest is the contract suite of the credential sources
// (docs/2026-12-20-design-credential-sources.md): Run, every
// domain.CredentialSource's scenarios, on credentials.Memory and on each
// kind. A behavior difference between two implementations is a bug in the
// abstraction.
package credentialstest

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// ManualClock is a domain.Clock a test moves.
type ManualClock struct {
	mu  sync.Mutex
	now time.Time
}

// NewManualClock is a clock at a fixed instant.
func NewManualClock() *ManualClock {
	return &ManualClock{now: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)}
}

// Now implements domain.Clock.
func (c *ManualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward.
func (c *ManualClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Env is what the suite hands an implementation's factory: the clock, the
// randomness and the logger it must be built with, and whether its cache
// keys by app.
type Env struct {
	Clock  *ManualClock
	Random domain.Random
	Logger *slog.Logger
	PerApp bool
}

// Harness is one domain.CredentialSource under test, fresh for each
// scenario.
type Harness struct {
	Source domain.CredentialSource
	// Fetches counts the fetches the source made of what mints its tokens
	// (started, not finished).
	Fetches func() int
	// Issue makes the next fetch answer token, valid for life from the
	// clock's now.
	Issue func(token string, life time.Duration)
	// FailNext makes the next fetch fail with err.
	FailNext func(err error)
	// Down makes every fetch fail (true), or succeed again (false).
	Down func(down bool)
	// Hold makes the fetches wait until the returned release is called;
	// started is closed when the first held fetch has begun.
	Hold func() (started <-chan struct{}, release func())
}

// Factory builds a fresh Harness on env.
type Factory func(t *testing.T, env Env) Harness

// Run runs every scenario on a fresh harness from open.
func Run(t *testing.T, open Factory) {
	for _, sc := range []struct {
		name string
		run  func(t *testing.T, open Factory)
	}{
		{"Cached", cached},
		{"OneFetchForConcurrentCallers", singleFlight},
		{"RefreshBeforeExpiryServesTheCurrentToken", refreshBeforeExpiry},
		{"StaleServedOnFailedRefreshUntilExpiryNotAfter", staleUntilExpiry},
		{"BackoffOnTheClock", backoff},
		{"PerAppKeys", perApp},
		{"InvalidTokensRefused", invalidTokens},
		{"NoTokenInLogsOrErrors", noTokenLeaks},
		{"DoneContext", doneContext},
	} {
		t.Run(sc.name, func(t *testing.T) { sc.run(t, open) })
	}
}

func newEnv(perApp bool) (Env, *lockedWriter) {
	w := &lockedWriter{w: &bytes.Buffer{}}
	log := slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return Env{Clock: NewManualClock(), Random: domain.SeededRandom(7), Logger: log, PerApp: perApp}, w
}

type lockedWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func (l *lockedWriter) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.String()
}

func ask(h Harness, app string) (domain.AccessToken, error) {
	return h.Source.Credential(context.Background(), domain.SecretContext{App: app})
}

func must(t *testing.T, h Harness, app string) domain.AccessToken {
	t.Helper()
	tok, err := ask(h, app)
	require.NoError(t, err)
	return tok
}

// settled spins, yielding, until cond holds: a refresh runs on its own
// goroutine and the suite never sleeps.
func settled(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 5_000_000; i++ {
		if cond() {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("never settled: %s", what)
}

func cached(t *testing.T, open Factory) {
	e, _ := newEnv(false)
	h := open(t, e)
	h.Issue("tok-one", 30*time.Minute)
	first := must(t, h, "")
	assert.Equal(t, "tok-one", first.Value)
	assert.Equal(t, e.Clock.Now().Add(30*time.Minute), first.ExpiresAt)
	e.Clock.Advance(5 * time.Minute)
	second := must(t, h, "")
	assert.Equal(t, first, second)
	assert.Equal(t, 1, h.Fetches())
}

func singleFlight(t *testing.T, open Factory) {
	e, _ := newEnv(false)
	h := open(t, e)
	started, release := h.Hold()
	const n = 16
	var wg sync.WaitGroup
	got := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := ask(h, "")
			got[i], errs[i] = tok.Value, err
		}()
	}
	<-started
	release()
	wg.Wait()
	for i := range got {
		require.NoError(t, errs[i])
		assert.Equal(t, got[0], got[i], "every caller gets the one token")
	}
	assert.Equal(t, 1, h.Fetches())
}

func refreshBeforeExpiry(t *testing.T, open Factory) {
	e, _ := newEnv(false)
	h := open(t, e)
	h.Issue("old", 30*time.Minute)
	must(t, h, "")
	e.Clock.Advance(19 * time.Minute) // before two thirds of its life
	assert.Equal(t, "old", must(t, h, "").Value)
	assert.Equal(t, 1, h.Fetches(), "no refresh before two thirds of its life")

	e.Clock.Advance(2 * time.Minute) // past two thirds, 9 minutes left
	started, release := h.Hold()
	h.Issue("new", 30*time.Minute)
	assert.Equal(t, "old", must(t, h, "").Value, "the caller that starts the refresh is served the current token")
	<-started
	assert.Equal(t, "old", must(t, h, "").Value, "so are the others while it runs")
	assert.Equal(t, 2, h.Fetches(), "one refresh at a time")
	release()
	settled(t, "the refreshed token served", func() bool { return must(t, h, "").Value == "new" })
	assert.Equal(t, 2, h.Fetches())
}

func staleUntilExpiry(t *testing.T, open Factory) {
	e, _ := newEnv(false)
	h := open(t, e)
	h.Issue("old", 30*time.Minute)
	first := must(t, h, "")

	e.Clock.Advance(21 * time.Minute) // past two thirds, 9 minutes left
	h.Down(true)
	assert.Equal(t, "old", must(t, h, "").Value, "served while the refresh runs")
	settled(t, "the failed refresh", func() bool { return h.Fetches() == 2 })

	e.Clock.Advance(8*time.Minute + 30*time.Second) // 30 s left, below the minimum: the caller waits for the fetch
	tok, err := ask(h, "")
	require.NoError(t, err, "the cached token is served on a failed refresh until it expires")
	assert.Equal(t, first.Value, tok.Value)

	e.Clock.Advance(31 * time.Second) // expired
	tok, err = ask(h, "")
	require.Error(t, err, "never past its expiry")
	assert.Empty(t, tok.Value)
	assert.True(t, domain.HasCode(err, domain.CodeCredentialSource), "%v", err)
	assert.True(t, domain.IsRetryable(err))

	h.Down(false)
	h.Issue("fresh", time.Hour)
	e.Clock.Advance(time.Minute) // past the backoff
	assert.Equal(t, "fresh", must(t, h, "").Value, "the source recovers")
}

func backoff(t *testing.T, open Factory) {
	e, _ := newEnv(false)
	h := open(t, e)
	h.Down(true)
	_, err := ask(h, "")
	require.True(t, domain.HasCode(err, domain.CodeCredentialSource))
	assert.Equal(t, 1, h.Fetches())
	_, err = ask(h, "")
	require.True(t, domain.HasCode(err, domain.CodeCredentialSource))
	assert.Equal(t, 1, h.Fetches(), "no fetch inside the backoff")

	e.Clock.Advance(time.Second) // the first backoff is at most a second
	_, _ = ask(h, "")
	assert.Equal(t, 2, h.Fetches())
	e.Clock.Advance(999 * time.Millisecond) // the second is at least a second
	_, _ = ask(h, "")
	assert.Equal(t, 2, h.Fetches(), "the backoff doubles")
	e.Clock.Advance(1001 * time.Millisecond) // and at most two
	_, _ = ask(h, "")
	assert.Equal(t, 3, h.Fetches())

	for i := 0; i < 10; i++ { // a minute is the most it ever waits
		e.Clock.Advance(time.Minute)
		_, _ = ask(h, "")
	}
	assert.Equal(t, 13, h.Fetches())
}

func perApp(t *testing.T, open Factory) {
	t.Run("per app", func(t *testing.T) {
		e, _ := newEnv(true)
		h := open(t, e)
		a := must(t, h, "a")
		b := must(t, h, "b")
		assert.NotEqual(t, a.Value, b.Value)
		assert.Equal(t, a, must(t, h, "a"))
		assert.Equal(t, 2, h.Fetches())
	})
	t.Run("one for every app", func(t *testing.T) {
		e, _ := newEnv(false)
		h := open(t, e)
		a := must(t, h, "a")
		assert.Equal(t, a, must(t, h, "b"))
		assert.Equal(t, 1, h.Fetches())
	})
}

func invalidTokens(t *testing.T, open Factory) {
	for name, tc := range map[string]struct {
		token string
		life  time.Duration
	}{
		"a space":         {"two words", time.Hour},
		"a newline":       {"abc\ndef", time.Hour},
		"empty":           {"", time.Hour},
		"too long":        {string(bytes.Repeat([]byte("a"), 8193)), time.Hour},
		"non ascii":       {"tokén", time.Hour},
		"no life":         {"tok", 0},
		"already expired": {"tok", -time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			e, _ := newEnv(false)
			h := open(t, e)
			h.Issue(tc.token, tc.life)
			tok, err := ask(h, "")
			require.Error(t, err)
			assert.Empty(t, tok.Value)
			assert.True(t, domain.HasCode(err, domain.CodeCredentialSource), "%v", err)
			assert.NotContains(t, err.Error(), "two words")
		})
	}
	t.Run("the longest valid", func(t *testing.T) {
		e, _ := newEnv(false)
		h := open(t, e)
		long := string(bytes.Repeat([]byte("a"), 8192))
		h.Issue(long, time.Hour)
		assert.Equal(t, long, must(t, h, "").Value)
	})
}

func noTokenLeaks(t *testing.T, open Factory) {
	const planted = "PLANTED-d41d8cd98f00b204e9800998ecf8427e"
	e, logs := newEnv(false)
	h := open(t, e)
	h.Issue(planted, 30*time.Minute)
	assert.Equal(t, planted, must(t, h, "").Value)

	h.FailNext(errors.New("upstream said " + planted))
	e.Clock.Advance(25 * time.Minute) // a refresh that fails
	_, err := ask(h, "")
	require.NoError(t, err)
	settled(t, "the failed refresh", func() bool { return h.Fetches() == 2 })

	var seen []string
	h.Down(true)
	e.Clock.Advance(20 * time.Minute) // expired: an error
	_, err = ask(h, "")
	require.Error(t, err)
	seen = append(seen, err.Error(), domain.As(err).Reason)

	h.Down(false)
	h.FailNext(errors.New("upstream said " + planted))
	e.Clock.Advance(time.Minute)
	_, err = ask(h, "")
	require.Error(t, err)
	seen = append(seen, err.Error())
	for _, d := range domain.As(err).Details {
		seen = append(seen, d.Message, d.Code)
	}
	for _, s := range seen {
		assert.NotContains(t, s, planted)
	}
	assert.NotContains(t, logs.String(), planted, "no log line holds a token or what a source said")
}

func doneContext(t *testing.T, open Factory) {
	t.Run("done before", func(t *testing.T) {
		e, _ := newEnv(false)
		h := open(t, e)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := h.Source.Credential(ctx, domain.SecretContext{})
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
		assert.True(t, domain.IsRetryable(err))
		assert.Equal(t, 0, h.Fetches(), "nothing is fetched for a done context")
	})
	t.Run("done while waiting", func(t *testing.T) {
		e, _ := newEnv(false)
		h := open(t, e)
		started, release := h.Hold()
		defer release()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			_, err := h.Source.Credential(ctx, domain.SecretContext{})
			done <- err
		}()
		<-started
		cancel()
		err := <-done
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	})
}
