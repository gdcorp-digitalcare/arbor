package tokens_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tokens"
	"github.com/loaapp/arbor/tokens/tokenstest"
)

func TestTheContractOnMemory(t *testing.T) {
	tokenstest.Run(t, func(t *testing.T) tokenstest.Harness {
		clock := memory.NewClock(t0)
		m := tokens.NewMemory(clock)
		return tokenstest.Harness{Source: m, Now: clock.Now, Request: uplink, Other: blobs, Fetches: m.Fetches,
			Refuse: func(_ *testing.T, code string) { m.Refuse(code) },
			Down:   func(*testing.T) { m.Unavailable(true) }}
	})
}

func TestTheContractOnSourceAgainstTheFakeIssuer(t *testing.T) {
	tokenstest.Run(t, func(t *testing.T) tokenstest.Harness {
		r := newRig(t)
		return tokenstest.Harness{Source: r.src, Now: r.clock.Now, Request: uplink, Other: blobs, Fetches: r.fetches,
			Refuse: func(_ *testing.T, code string) {
				require.Equal(t, "invalid_client", code, "the fake refuses invalid_client by an unregistered key")
				r.fake.Unregister(subject, r.key.Kid)
			},
			Down: func(*testing.T) { r.fake.Down(true) }}
	})
}

func TestTheKeysContractOnMemoryKeys(t *testing.T) {
	tokenstest.RunKeys(t, func(*testing.T) tokens.Keys { return tokens.NewMemoryKeys() })
}

func TestMemoryKeysFaults(t *testing.T) {
	ctx := context.Background()
	ks := tokens.NewMemoryKeys()
	k, err := tokens.NewKey()
	require.NoError(t, err)
	ks.FailNext(tokens.OpPut)
	err = ks.Put(ctx, k)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
	require.NoError(t, ks.Put(ctx, k), "once")
	ks.Unavailable(true)
	for _, op := range []func() error{
		func() error { _, err := ks.Get(ctx, k.Kid); return err },
		func() error { _, err := ks.List(ctx); return err },
		func() error { _, err := ks.Active(ctx); return err },
		func() error { return ks.SetActive(ctx, k.Kid, "") },
		func() error { _, err := ks.Delete(ctx, k.Kid); return err },
	} {
		err := op()
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "got %v", err)
		assert.True(t, domain.As(err).Retryable)
	}
	ks.Unavailable(false)
	got, err := ks.Get(ctx, k.Kid)
	require.NoError(t, err)
	assert.Equal(t, k.Kid, got.Kid)
}

func TestMemoryFaults(t *testing.T) {
	clock := memory.NewClock(t0)
	m := tokens.NewMemory(clock)
	m.FailNext(nil)
	_, err := m.Token(context.Background(), uplink)
	assert.True(t, domain.HasCode(err, domain.CodeTokenIssuer), "got %v", err)
	_, err = m.Token(context.Background(), uplink)
	require.NoError(t, err, "once")
	m.Refuse("access_denied")
	_, err = m.Token(context.Background(), blobs)
	assert.True(t, domain.HasCode(err, domain.CodeTokenRefused))
	assert.Equal(t, "access_denied", domain.As(err).Details[0].Code)
	m.Refuse("")
	clock.Advance(tokens.DefaultMemoryLife - domain.MinValid)
	_, err = m.Token(context.Background(), uplink)
	require.NoError(t, err)
	assert.Equal(t, 4, m.Fetches(), "past MinValid a token is fetched again")
}

func TestAKeysStoredFormRoundTripsAndIsChecked(t *testing.T) {
	k, err := tokens.NewKey()
	require.NoError(t, err)
	s, err := tokens.EncodeKey(k)
	require.NoError(t, err)
	back, err := tokens.DecodeKey(k.Kid, s)
	require.NoError(t, err)
	assert.True(t, k.Private.Equal(back.Private))
	other, err := tokens.NewKey()
	require.NoError(t, err)
	_, err = tokens.DecodeKey(other.Kid, s)
	assert.Error(t, err, "stored under another kid")
	jwk := k.PublicJWK()
	assert.True(t, jwk.IsPublic())
	assert.Equal(t, k.Kid, jwk.KeyID)
	assert.Equal(t, "ES256", jwk.Algorithm)
}
