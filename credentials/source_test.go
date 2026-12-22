package credentials_test

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/credentials"
	"github.com/loaapp/arbor/credentials/credentialstest"
	"github.com/loaapp/arbor/domain"
)

func newSource(fetch credentials.Fetch, mod func(*credentials.Config)) (*credentials.Source, *credentialstest.ManualClock) {
	clock := credentialstest.NewManualClock()
	cfg := credentials.Config{Name: "t", Fetch: fetch, Clock: clock, Random: domain.SeededRandom(3), Logger: slog.New(slog.DiscardHandler)}
	if mod != nil {
		mod(&cfg)
	}
	return credentials.New(cfg), clock
}

func askOnce(s *credentials.Source, app string) (domain.AccessToken, error) {
	return s.Credential(context.Background(), domain.SecretContext{App: app})
}

// A far expires_at is clamped to a day: it cannot overflow the refresh
// point and make every request fetch.
func TestAFarExpiryIsServedFromTheCache(t *testing.T) {
	var fetches atomic.Int32
	s, clock := newSource(func(ctx context.Context, in domain.SecretContext) (domain.AccessToken, error) {
		fetches.Add(1)
		return domain.AccessToken{Value: "far", ExpiresAt: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)}, nil
	}, nil)
	for i := 0; i < 50; i++ {
		tok, err := askOnce(s, "")
		require.NoError(t, err)
		assert.Equal(t, "far", tok.Value)
		assert.False(t, tok.ExpiresAt.After(clock.Now().Add(credentials.MaxLife)), "the expiry is clamped to the longest life")
		clock.Advance(time.Minute)
	}
	s.Close() // waits for any fetch the loop started
	assert.Equal(t, int32(1), fetches.Load())
}

func TestAHungFetchEndsAtItsTimeout(t *testing.T) {
	s, _ := newSource(func(ctx context.Context, in domain.SecretContext) (domain.AccessToken, error) {
		<-ctx.Done()
		return domain.AccessToken{}, ctx.Err()
	}, func(c *credentials.Config) { c.FetchTimeout = 20 * time.Millisecond })
	defer s.Close()
	res := make(chan error, 1)
	go func() { _, err := askOnce(s, ""); res <- err }()
	select {
	case err := <-res:
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, domain.CodeCredentialSource), "%v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("a hung fetch held the flight")
	}
}

// gatedFetch blocks its first fetch until released and answers "old", then
// "new".
type gatedFetch struct {
	n       atomic.Int32
	started chan struct{}
	release chan struct{}
}

func newGated() *gatedFetch {
	return &gatedFetch{started: make(chan struct{}), release: make(chan struct{})}
}

func (g *gatedFetch) fetch(ctx context.Context, in domain.SecretContext) (domain.AccessToken, error) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	if g.n.Add(1) == 1 {
		close(g.started)
		<-g.release
		return domain.AccessToken{Value: "old", ExpiresAt: now.Add(time.Hour)}, nil
	}
	return domain.AccessToken{Value: "new", ExpiresAt: now.Add(time.Hour)}, nil
}

func TestAFetchBeforeAnExpireDoesNotRecacheTheRejectedToken(t *testing.T) {
	for name, expire := range map[string]func(*credentials.Source){
		"Expire":    func(s *credentials.Source) { s.Expire(domain.SecretContext{}) },
		"ExpireAll": func(s *credentials.Source) { s.ExpireAll() },
	} {
		t.Run(name, func(t *testing.T) {
			g := newGated()
			s, _ := newSource(g.fetch, nil)
			defer s.Close()
			var wg sync.WaitGroup
			var got domain.AccessToken
			var err error
			wg.Add(1)
			go func() { defer wg.Done(); got, err = askOnce(s, "") }()
			<-g.started
			expire(s)
			close(g.release)
			wg.Wait()
			require.NoError(t, err)
			assert.Equal(t, "new", got.Value, "the token the 401 rejected is not served")
			again, err := askOnce(s, "")
			require.NoError(t, err)
			assert.Equal(t, "new", again.Value)
			assert.Equal(t, int32(2), g.n.Load())
		})
	}
}

func TestARefusalBacksOffToo(t *testing.T) {
	const planted = "PLANTED-0123456789abcdef"
	var fetches atomic.Int32
	s, clock := newSource(func(ctx context.Context, in domain.SecretContext) (domain.AccessToken, error) {
		fetches.Add(1)
		return domain.AccessToken{}, domain.New(domain.CodeCredentialRefused, "refused "+planted).
			WithDetails(domain.Detail{Code: "x", Message: planted})
	}, nil)
	defer s.Close()
	_, err := askOnce(s, "")
	require.True(t, domain.HasCode(err, domain.CodeCredentialRefused), "%v", err)
	assert.False(t, domain.IsRetryable(err))
	assert.NotContains(t, err.Error(), planted, "the error is rebuilt from its code alone")
	for _, d := range domain.As(err).Details {
		assert.NotContains(t, d.Message+d.Code, planted)
	}
	for i := 0; i < 5; i++ {
		_, err = askOnce(s, "")
		require.True(t, domain.HasCode(err, domain.CodeCredentialRefused), "%v", err)
	}
	assert.Equal(t, int32(1), fetches.Load(), "no refetch inside the backoff")
	clock.Advance(time.Second)
	_, _ = askOnce(s, "")
	assert.Equal(t, int32(2), fetches.Load())
	clock.Advance(999 * time.Millisecond)
	_, _ = askOnce(s, "")
	assert.Equal(t, int32(2), fetches.Load(), "it grows like the retryable one")
	clock.Advance(1001 * time.Millisecond)
	_, _ = askOnce(s, "")
	assert.Equal(t, int32(3), fetches.Load())
}

func TestForbiddenIsRebuiltFromItsCode(t *testing.T) {
	const planted = "PLANTED-0123456789abcdef"
	s, _ := newSource(func(ctx context.Context, in domain.SecretContext) (domain.AccessToken, error) {
		return domain.AccessToken{}, domain.Forbidden("no " + planted).
			WithDetails(domain.FieldDetail("command", "outside_exec_dir", "text "+planted))
	}, nil)
	defer s.Close()
	_, err := askOnce(s, "")
	require.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.NotContains(t, err.Error(), planted)
	de := domain.As(err)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "outside_exec_dir", de.Details[0].Code, "the detail's code survives")
	assert.Equal(t, "command", de.Details[0].Field)
	assert.NotContains(t, de.Details[0].Message, planted)
}

func TestEntriesWithNothingLeftArePruned(t *testing.T) {
	s, clock := newSource(func(ctx context.Context, in domain.SecretContext) (domain.AccessToken, error) {
		return domain.AccessToken{Value: "t-" + in.App, ExpiresAt: clock0().Add(time.Hour)}, nil
	}, func(c *credentials.Config) { c.PerApp = true })
	defer s.Close()
	_, _ = askOnce(s, "a")
	_, _ = askOnce(s, "b")
	assert.Equal(t, 2, s.Entries())
	clock.Advance(2 * time.Hour) // both tokens have expired
	_, _ = askOnce(s, "c")
	assert.Equal(t, 1, s.Entries(), "a and b held no token, no flight and no backoff")
}

func clock0() time.Time { return time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC) }
