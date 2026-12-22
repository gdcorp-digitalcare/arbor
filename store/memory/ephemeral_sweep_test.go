package memory_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/memory"
)

func held(t *testing.T, s *memory.EphemeralStore) int {
	t.Helper()
	n, err := s.KeyCount()
	require.NoError(t, err)
	return n
}

// One call drops at most the sweep's budget of the keys past their TTL (64),
// whatever there are, and the calls that follow drop the rest: no pass walks
// the whole store.
func TestEphemeralSweepIsBoundedAPass(t *testing.T) {
	s := memory.NewEphemeralStore()
	ctx := t.Context()
	t0 := ephemeraltest.T0()
	const n, budget = 200, 64
	for i := range n {
		require.NoError(t, s.Set(ctx, domain.Key{Session: "s", Name: fmt.Sprintf("v%03d", i)}, []byte("x"), time.Minute, t0))
	}
	keep := domain.Key{Session: "s", Name: "keep"}
	require.NoError(t, s.Set(ctx, keep, []byte("k"), 0, t0))
	require.Equal(t, n+1, held(t, s))

	later := t0.Add(time.Hour)
	probe := func() { _, _, err := s.Get(ctx, keep, later); require.NoError(t, err) }
	probe()
	assert.Equal(t, n+1-budget, held(t, s), "one call drops the budget and no more")
	probe()
	probe()
	assert.Equal(t, n+1-3*budget, held(t, s))
	probe()
	assert.Equal(t, 1, held(t, s), "the fourth call drops the last 8; the key with no TTL stays")
	probe()
	assert.Equal(t, 1, held(t, s))
}

// An entry of the index the key has outlived does not take the key: one
// rewritten with a later TTL, one whose TTL was lifted, one deleted and made
// again, a stream appended to.
func TestEphemeralSweepLeavesAKeyItsEntryNoLongerDescribes(t *testing.T) {
	s := memory.NewEphemeralStore()
	ctx := t.Context()
	t0 := ephemeraltest.T0()
	val := domain.Key{Session: "s", Name: "rewritten"}
	lifted := domain.Key{Session: "s", Name: "lifted"}
	remade := domain.Key{Session: "s", Name: "remade"}
	hash := domain.Key{Session: "s", Name: "hash"}
	stream := domain.OutboxStreamKey("s", "a")
	other := domain.Key{Session: "s", Name: "other"}

	require.NoError(t, s.Set(ctx, val, []byte("1"), time.Minute, t0))
	require.NoError(t, s.Set(ctx, val, []byte("2"), 10*time.Minute, t0.Add(30*time.Second)))
	require.NoError(t, s.Set(ctx, lifted, []byte("1"), time.Minute, t0))
	require.NoError(t, s.Set(ctx, lifted, []byte("2"), 0, t0))
	require.NoError(t, s.Set(ctx, remade, []byte("1"), time.Minute, t0))
	require.NoError(t, s.Del(ctx, remade))
	require.NoError(t, s.Set(ctx, remade, []byte("2"), time.Hour, t0))
	require.NoError(t, s.HashSet(ctx, hash, "f", "1", time.Minute, t0))
	require.NoError(t, s.HashSet(ctx, hash, "f", "2", 10*time.Minute, t0.Add(30*time.Second)))
	_, err := s.AppendStream(ctx, stream, nil, map[string]string{"t": "1"}, domain.AppendOpts{TTL: time.Minute}, t0)
	require.NoError(t, err)
	_, err = s.AppendStream(ctx, stream, nil, map[string]string{"t": "2"}, domain.AppendOpts{TTL: 10 * time.Minute}, t0.Add(30*time.Second))
	require.NoError(t, err)
	require.Equal(t, 5, held(t, s))

	// past the first TTLs (1 min) but not the rewritten ones (10 min)
	at := t0.Add(5 * time.Minute)
	require.NoError(t, s.Set(ctx, other, []byte("o"), time.Hour, at))
	assert.Equal(t, 6, held(t, s), "none of the five is taken by an entry that no longer describes it")
	got, ok, err := s.Get(ctx, val, at)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "2", string(got))

	// past the rewritten TTLs: the three that still have one go, the lifted and the remade stay
	at = t0.Add(30 * time.Minute)
	require.NoError(t, s.Set(ctx, other, []byte("o"), time.Hour, at))
	assert.Equal(t, 3, held(t, s), "the value, the hash and the stream are gone; the lifted, the remade and the other remain")
	_, ok, err = s.Get(ctx, lifted, at)
	require.NoError(t, err)
	assert.True(t, ok, "its TTL was lifted")

	// and when the remade key's own TTL has passed
	require.NoError(t, s.Set(ctx, other, []byte("o"), time.Hour, t0.Add(2*time.Hour)))
	assert.Equal(t, 2, held(t, s), "the remade key goes at its own TTL; the lifted one never")
}
