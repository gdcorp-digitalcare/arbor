// Package tokenstest is the contract suites of the token source
// (docs/2026-11-11-design-identity.md §9): Run, every domain.TokenSource's (on
// tokens.Memory and on tokens.Source against the fake issuer), and
// RunKeys, every tokens.Keys' (on tokens.MemoryKeys and on the root's
// over the secret plane). A behavior difference between two
// implementations is a bug in the abstraction.
package tokenstest

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/tokens"
)

// The token source's scenarios, by the names a Harness's NotApplicable
// keys.
const (
	ScenarioGood        = "Good"        // a good request's token, valid at least MinValid
	ScenarioCached      = "Cached"      // a second call served from the cache
	ScenarioRefused     = "Refused"     // the issuer's refusal: auth.token_refused, not retryable
	ScenarioUnavailable = "Unavailable" // the issuer out of reach: unavailable.token_issuer, retryable
	ScenarioDoneContext = "DoneContext" // a done context: unavailable, nothing fetched
	ScenarioTwoRequests = "TwoRequests" // two requests hold two tokens
)

// Harness is one domain.TokenSource under test, fresh for each scenario.
type Harness struct {
	Source domain.TokenSource
	// Now is the clock the source reads.
	Now func() time.Time
	// Request and Other are two different requests the issuer answers.
	Request, Other domain.TokenRequest
	// Fetches counts the fetches the source made of its issuer.
	Fetches func() int
	// Refuse makes the issuer refuse every request with the RFC 6749
	// error code.
	Refuse func(t *testing.T, code string)
	// Down makes the issuer unreachable.
	Down func(t *testing.T)
	// NotApplicable names each scenario that does not apply to this
	// implementation and why. The suite skips such a scenario by this
	// declaration and fails one whose material the harness leaves out
	// without it.
	NotApplicable map[string]string
}

// Run runs every scenario on a fresh harness from open.
func Run(t *testing.T, open func(t *testing.T) Harness) {
	for _, sc := range []struct {
		name string
		run  func(t *testing.T, h Harness)
	}{
		{ScenarioGood, good},
		{ScenarioCached, cached},
		{ScenarioRefused, refused},
		{ScenarioUnavailable, unavailable},
		{ScenarioDoneContext, doneContext},
		{ScenarioTwoRequests, twoRequests},
	} {
		t.Run(sc.name, func(t *testing.T) {
			h := open(t)
			if why, ok := h.NotApplicable[sc.name]; ok {
				require.NotEmpty(t, why, "a scenario declared not applicable says why")
				t.Skipf("not applicable, by the harness's declaration: %s", why)
			}
			require.NotNil(t, h.Source, "the harness gives the implementation")
			require.NotNil(t, h.Now, "the harness gives the source's clock")
			require.NotNil(t, h.Fetches, "the harness counts fetches")
			sc.run(t, h)
		})
	}
}

func good(t *testing.T, h Harness) {
	tok, err := h.Source.Token(context.Background(), h.Request)
	require.NoError(t, err)
	assert.NotEmpty(t, tok.Value)
	assert.Greater(t, tok.ExpiresAt.Sub(h.Now()), domain.MinValid, "valid at least MinValid")
	assert.Equal(t, 1, h.Fetches())
}

func cached(t *testing.T, h Harness) {
	a, err := h.Source.Token(context.Background(), h.Request)
	require.NoError(t, err)
	b, err := h.Source.Token(context.Background(), h.Request)
	require.NoError(t, err)
	assert.Equal(t, a, b, "the cached token")
	assert.Equal(t, 1, h.Fetches(), "one fetch for two calls")
}

func refused(t *testing.T, h Harness) {
	require.NotNil(t, h.Refuse, "the harness makes the issuer refuse, or declares the scenario not applicable")
	h.Refuse(t, "invalid_client")
	_, err := h.Source.Token(context.Background(), h.Request)
	require.Error(t, err)
	require.True(t, domain.HasCode(err, domain.CodeTokenRefused), "got %v", err)
	e := domain.As(err)
	assert.False(t, e.Retryable, "a refusal is not retryable")
	require.NotEmpty(t, e.Details)
	assert.Equal(t, "invalid_client", e.Details[0].Code, "the issuer's error as the detail's code")
}

func unavailable(t *testing.T, h Harness) {
	require.NotNil(t, h.Down, "the harness makes the issuer unreachable, or declares the scenario not applicable")
	h.Down(t)
	_, err := h.Source.Token(context.Background(), h.Request)
	require.Error(t, err)
	require.True(t, domain.HasCode(err, domain.CodeTokenIssuer), "got %v", err)
	assert.True(t, domain.As(err).Retryable, "unavailable is retryable")
}

func doneContext(t *testing.T, h Harness) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := h.Source.Token(ctx, h.Request)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	assert.Equal(t, 0, h.Fetches(), "nothing fetched")
}

func twoRequests(t *testing.T, h Harness) {
	require.NotEqual(t, h.Request, h.Other, "the harness gives two different requests")
	a, err := h.Source.Token(context.Background(), h.Request)
	require.NoError(t, err)
	b, err := h.Source.Token(context.Background(), h.Other)
	require.NoError(t, err)
	assert.NotEqual(t, a.Value, b.Value, "a token per request")
	assert.Equal(t, 2, h.Fetches())
	a2, err := h.Source.Token(context.Background(), h.Request)
	require.NoError(t, err)
	b2, err := h.Source.Token(context.Background(), h.Other)
	require.NoError(t, err)
	assert.Equal(t, a, a2)
	assert.Equal(t, b, b2)
	assert.Equal(t, 2, h.Fetches(), "each held")
}

// RunKeys runs the Keys contract on a fresh, empty implementation from
// open.
func RunKeys(t *testing.T, open func(t *testing.T) tokens.Keys) {
	ctx := context.Background()
	newKey := func(t *testing.T) tokens.Key {
		k, err := tokens.NewKey()
		require.NoError(t, err)
		return k
	}
	t.Run("PutAndGet", func(t *testing.T) {
		ks, k := open(t), newKey(t)
		_, err := ks.Get(ctx, k.Kid)
		assert.True(t, domain.HasCode(err, tokens.CodeKeyNotFound), "got %v", err)
		require.NoError(t, ks.Put(ctx, k))
		got, err := ks.Get(ctx, k.Kid)
		require.NoError(t, err)
		assert.Equal(t, k.Kid, got.Kid)
		assert.True(t, k.Private.Equal(got.Private), "the private key read back")
		assert.False(t, got.Active, "a put key is pending")
		assert.Equal(t, tokens.StatePending, got.State())
	})
	t.Run("PutIfAbsent", func(t *testing.T) {
		ks, k := open(t), newKey(t)
		require.NoError(t, ks.Put(ctx, k))
		err := ks.Put(ctx, k)
		assert.True(t, domain.HasCode(err, tokens.CodeKeyExists), "got %v", err)
	})
	t.Run("PutRefusesAKidThatIsNotTheThumbprint", func(t *testing.T) {
		ks, k := open(t), newKey(t)
		k.Kid = newKey(t).Kid
		err := ks.Put(ctx, k)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "got %v", err)
	})
	t.Run("OneWinnerOfTwoPuts", func(t *testing.T) {
		ks, k := open(t), newKey(t)
		errs := race(2, func() error { return ks.Put(ctx, k) })
		assert.ElementsMatch(t, []string{"", tokens.CodeKeyExists}, codes(errs))
	})
	t.Run("ActiveSetAndRead", func(t *testing.T) {
		ks, a, b := open(t), newKey(t), newKey(t)
		_, err := ks.Active(ctx)
		assert.True(t, domain.HasCode(err, tokens.CodeKeyNotFound), "none active: got %v", err)
		err = ks.SetActive(ctx, a.Kid, "")
		assert.True(t, domain.HasCode(err, tokens.CodeKeyNotFound), "a kid not held: got %v", err)
		require.NoError(t, ks.Put(ctx, a))
		require.NoError(t, ks.Put(ctx, b))
		require.NoError(t, ks.SetActive(ctx, a.Kid, ""))
		got, err := ks.Active(ctx)
		require.NoError(t, err)
		assert.Equal(t, a.Kid, got.Kid)
		assert.True(t, got.Active)
		assert.Equal(t, tokens.StateActive, got.State())
		one, err := ks.Get(ctx, a.Kid)
		require.NoError(t, err)
		assert.True(t, one.Active, "Get marks the active key")

		err = ks.SetActive(ctx, b.Kid, "")
		assert.True(t, domain.HasCode(err, tokens.CodeActiveChanged), "expected none, one is active: got %v", err)
		require.NoError(t, ks.SetActive(ctx, b.Kid, a.Kid), "a rotation names the active key it replaces")
		got, err = ks.Active(ctx)
		require.NoError(t, err)
		assert.Equal(t, b.Kid, got.Kid)
	})
	t.Run("OneWinnerOfTwoFirstActives", func(t *testing.T) {
		ks, a, b := open(t), newKey(t), newKey(t)
		require.NoError(t, ks.Put(ctx, a))
		require.NoError(t, ks.Put(ctx, b))
		var mu sync.Mutex
		kids := []string{a.Kid, b.Kid}
		errs := race(2, func() error {
			mu.Lock()
			kid := kids[0]
			kids = kids[1:]
			mu.Unlock()
			return ks.SetActive(ctx, kid, "")
		})
		assert.ElementsMatch(t, []string{"", tokens.CodeActiveChanged}, codes(errs))
		_, err := ks.Active(ctx)
		require.NoError(t, err)
	})
	t.Run("List", func(t *testing.T) {
		ks := open(t)
		empty, err := ks.List(ctx)
		require.NoError(t, err)
		assert.NotNil(t, empty, "never nil")
		assert.Empty(t, empty)
		a, b := newKey(t), newKey(t)
		require.NoError(t, ks.Put(ctx, a))
		require.NoError(t, ks.Put(ctx, b))
		require.NoError(t, ks.SetActive(ctx, b.Kid, ""))
		got, err := ks.List(ctx)
		require.NoError(t, err)
		require.Len(t, got, 2)
		want := []string{a.Kid, b.Kid}
		sort.Strings(want)
		assert.Equal(t, want, []string{got[0].Kid, got[1].Kid}, "by kid")
		for _, k := range got {
			assert.Equal(t, k.Kid == b.Kid, k.Active, "%s", k.Kid)
			assert.NotNil(t, k.Private)
		}
	})
	t.Run("Delete", func(t *testing.T) {
		ks, a, b := open(t), newKey(t), newKey(t)
		ok, err := ks.Delete(ctx, a.Kid)
		require.NoError(t, err)
		assert.False(t, ok, "none to delete")
		require.NoError(t, ks.Put(ctx, a))
		require.NoError(t, ks.Put(ctx, b))
		require.NoError(t, ks.SetActive(ctx, a.Kid, ""))
		_, err = ks.Delete(ctx, a.Kid)
		assert.True(t, domain.HasCode(err, tokens.CodeActiveChanged), "the active key is not deleted: got %v", err)
		ok, err = ks.Delete(ctx, b.Kid)
		require.NoError(t, err)
		assert.True(t, ok)
		_, err = ks.Get(ctx, b.Kid)
		assert.True(t, domain.HasCode(err, tokens.CodeKeyNotFound))
		got, err := ks.List(ctx)
		require.NoError(t, err)
		assert.Len(t, got, 1)
	})
	t.Run("DoneContext", func(t *testing.T) {
		ks := open(t)
		done, cancel := context.WithCancel(ctx)
		cancel()
		err := ks.Put(done, newKey(t))
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
		got, err := ks.List(ctx)
		require.NoError(t, err)
		assert.Empty(t, got, "nothing written")
	})
}

// race runs f n times at once and answers each error.
func race(n int, f func() error) []error {
	var wg sync.WaitGroup
	errs := make([]error, n)
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = f()
		}()
	}
	close(start)
	wg.Wait()
	return errs
}

// codes is each error's code, "" for none.
func codes(errs []error) []string {
	out := make([]string, len(errs))
	for i, err := range errs {
		if err != nil {
			out[i] = domain.CodeOf(err)
		}
	}
	return out
}
