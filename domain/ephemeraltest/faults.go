package ephemeraltest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// FaultFactory builds a fresh, empty store for one test and a switch that
// takes the store down (true) and brings it back (false): the memory
// store's Unavailable, a Redis server answering every command with an
// error (miniredis SetError).
type FaultFactory func(t *testing.T) (domain.EphemeralStore, func(down bool))

// RunFaults executes the failure-mode scenarios against stores built by f.
// They are the guarantees callers lean on when the ephemeral edge goes
// away (model.md §8 "Ephemeral store down"): every call fails as
// unavailable and retryable, nothing changes, and what was there before
// the outage is there after it.
func RunFaults(t *testing.T, f FaultFactory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, domain.EphemeralStore, func(bool)){
		"UnavailableFailsEveryCallAndChangesNothing": testUnavailable,
	} {
		t.Run(name, func(t *testing.T) {
			s, down := f(t)
			fn(t, s, down)
		})
	}
}

func testUnavailable(t *testing.T, s domain.EphemeralStore, down func(bool)) {
	outbox := domain.OutboxStreamKey("s1", "a1")
	deltas := domain.DeltaStreamKey("s1", "a1")
	scratch := domain.KVKey("s1", "a1")
	cache := domain.ContextKey("s1", "a1")
	explicit := func(e, i int64) *domain.StreamID { return &domain.StreamID{Major: e, Minor: i} }

	_, err := s.AppendStream(ctx, outbox, explicit(3, 0), fields("kind", "reply"), domain.AppendOpts{}, t0)
	require.NoError(t, err)
	_, err = s.AppendStream(ctx, deltas, nil, fields("text", "hel"), domain.AppendOpts{}, t0)
	require.NoError(t, err)
	require.NoError(t, s.HashSet(ctx, scratch, "seen", "4", 0, t0))
	require.NoError(t, s.Set(ctx, cache, []byte(`{"through":2}`), 0, t0))

	down(true)
	unavailable := func(what string, err error) {
		t.Helper()
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: got %v", what, err)
		assert.True(t, domain.IsRetryable(err), "%s: retryable", what)
	}
	_, err = s.AppendStream(ctx, outbox, explicit(3, 1), fields("kind", "lost"), domain.AppendOpts{}, t0)
	unavailable("AppendStream explicit", err)
	_, err = s.AppendStream(ctx, deltas, nil, fields("text", "lost"), domain.AppendOpts{}, t0)
	unavailable("AppendStream auto", err)
	_, err = s.ReadStreams(ctx, []domain.StreamRead{{Key: outbox}}, 10, false, t0)
	unavailable("ReadStreams", err)
	_, err = s.StreamInfo(ctx, outbox, t0)
	unavailable("StreamInfo", err)
	_, err = s.StreamExpiry(ctx, outbox, t0)
	unavailable("StreamExpiry", err)
	unavailable("HashSet", s.HashSet(ctx, scratch, "seen", "lost", 0, t0))
	_, _, err = s.HashGet(ctx, scratch, "seen", t0)
	unavailable("HashGet", err)
	_, err = s.HashGetAll(ctx, scratch, t0)
	unavailable("HashGetAll", err)
	unavailable("HashDel", s.HashDel(ctx, scratch, "seen", t0))
	unavailable("Set", s.Set(ctx, cache, []byte(`lost`), 0, t0))
	_, _, err = s.Get(ctx, cache, t0)
	unavailable("Get", err)
	unavailable("Del", s.Del(ctx, cache))

	down(false)
	all := read1(t, s, outbox, domain.StreamID{}, t0)
	require.Len(t, all, 1, "the failed append wrote nothing")
	assert.Equal(t, "reply", all[0].Fields["kind"])
	assert.Len(t, read1(t, s, deltas, domain.StreamID{}, t0), 1)
	v, ok, err := s.HashGet(ctx, scratch, "seen", t0)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "4", v, "neither the failed set nor the failed delete landed")
	b, ok, err := s.Get(ctx, cache, t0)
	require.NoError(t, err)
	assert.True(t, ok, "the failed Del removed nothing")
	assert.JSONEq(t, `{"through":2}`, string(b))

	// The stream's id fence survived: the id the failed append tried is
	// free, a repeat of the last one is still rejected.
	_, err = s.AppendStream(ctx, outbox, explicit(3, 0), fields("kind", "dup"), domain.AppendOpts{}, t0.Add(time.Second))
	assert.True(t, domain.HasCode(err, domain.CodeStreamID), "the fence stands: %v", err)
	_, err = s.AppendStream(ctx, outbox, explicit(3, 1), fields("kind", "status"), domain.AppendOpts{}, t0.Add(time.Second))
	require.NoError(t, err, "the append the outage refused goes through once the store is back")
}

// RefusalFactory builds a fresh, empty store for one test and two
// switches: refuse takes the server's side of the store to a refusal of
// every call (the server is up and answers each with an error that the same
// call meets again until the call or the configuration changes: a key of
// the wrong kind, a user with no permission: the memory store's Refusing, an
// ACL on a real server, a
// miniredis answering NOPERM), and down is Unavailable's (the server not
// there).
type RefusalFactory func(t *testing.T) (s domain.EphemeralStore, refuse func(on bool), down func(on bool))

// RunRefusals executes the scenarios of a server that answers but refuses.
// A refusal is the server's answer to the call, not an outage: it is
// internal.store (never unavailable), not retryable, so nothing that
// retries an outage retries it for ever; it changes nothing; and it does not
// make an outage anything but unavailable and retryable, nor the reverse.
func RunRefusals(t *testing.T, f RefusalFactory) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, domain.EphemeralStore, func(bool), func(bool)){
		"ARefusalIsNotAnOutageAndChangesNothing": testRefusal,
	} {
		t.Run(name, func(t *testing.T) {
			s, refuse, down := f(t)
			fn(t, s, refuse, down)
		})
	}
}

func testRefusal(t *testing.T, s domain.EphemeralStore, refuse, down func(bool)) {
	outbox := domain.OutboxStreamKey("s1", "a1")
	deltas := domain.DeltaStreamKey("s1", "a1")
	scratch := domain.KVKey("s1", "a1")
	cache := domain.ContextKey("s1", "a1")
	explicit := func(e, i int64) *domain.StreamID { return &domain.StreamID{Major: e, Minor: i} }

	_, err := s.AppendStream(ctx, outbox, explicit(3, 0), fields("kind", "reply"), domain.AppendOpts{}, t0)
	require.NoError(t, err)
	require.NoError(t, s.HashSet(ctx, scratch, "seen", "4", 0, t0))
	require.NoError(t, s.Set(ctx, cache, []byte(`{"through":2}`), 0, t0))

	refuse(true)
	refused := func(what string, err error) {
		t.Helper()
		require.Error(t, err, what)
		assert.True(t, domain.HasCode(err, "internal"), "%s: got %v", what, err)
		assert.False(t, domain.HasCode(err, domain.CodeUnavailable), "%s: a refusal is not an outage: %v", what, err)
		assert.False(t, domain.IsRetryable(err), "%s: a refusal the same call meets again is never retryable", what)
		if de := domain.As(err); de != nil {
			require.NotEmpty(t, de.Details, "%s: the reply's class is in the details", what)
			assert.NotEmpty(t, de.Details[0].Code, what)
		}
	}
	// writes
	_, err = s.AppendStream(ctx, outbox, explicit(3, 1), fields("kind", "lost"), domain.AppendOpts{}, t0)
	refused("AppendStream explicit", err)
	_, err = s.AppendStream(ctx, deltas, nil, fields("text", "lost"), domain.AppendOpts{}, t0)
	refused("AppendStream auto", err)
	refused("HashSet", s.HashSet(ctx, scratch, "seen", "lost", 0, t0))
	refused("HashDel", s.HashDel(ctx, scratch, "seen", t0))
	refused("Set", s.Set(ctx, cache, []byte(`lost`), 0, t0))
	refused("Del", s.Del(ctx, cache))
	// reads
	_, err = s.ReadStreams(ctx, []domain.StreamRead{{Key: outbox}}, 10, false, t0)
	refused("ReadStreams", err)
	_, err = s.ReadStreams(ctx, []domain.StreamRead{{Key: outbox}}, 10, true, t0)
	refused("ReadStreams (blocking)", err)
	_, err = s.StreamInfo(ctx, outbox, t0)
	refused("StreamInfo", err)
	_, err = s.StreamExpiry(ctx, outbox, t0)
	refused("StreamExpiry", err)
	_, _, err = s.HashGet(ctx, scratch, "seen", t0)
	refused("HashGet", err)
	_, err = s.HashGetAll(ctx, scratch, t0)
	refused("HashGetAll", err)
	_, _, err = s.Get(ctx, cache, t0)
	refused("Get", err)

	// an outage over a server that refuses is still an outage
	refuse(false)
	down(true)
	_, _, err = s.Get(ctx, cache, t0)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "down: got %v", err)
	assert.True(t, domain.IsRetryable(err), "down is retryable")
	down(false)

	all := read1(t, s, outbox, domain.StreamID{}, t0)
	require.Len(t, all, 1, "the refused append wrote nothing")
	assert.Equal(t, "reply", all[0].Fields["kind"])
	assert.Empty(t, read1(t, s, deltas, domain.StreamID{}, t0), "the refused automatic append wrote nothing")
	v, ok, err := s.HashGet(ctx, scratch, "seen", t0)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "4", v, "neither the refused set nor the refused delete landed")
	b, ok, err := s.Get(ctx, cache, t0)
	require.NoError(t, err)
	assert.True(t, ok, "the refused Del removed nothing")
	assert.JSONEq(t, `{"through":2}`, string(b))
	_, err = s.AppendStream(ctx, outbox, explicit(3, 0), fields("kind", "dup"), domain.AppendOpts{}, t0)
	assert.True(t, domain.HasCode(err, domain.CodeStreamID), "the fence stands: %v", err)
	_, err = s.AppendStream(ctx, outbox, explicit(3, 1), fields("kind", "status"), domain.AppendOpts{}, t0)
	require.NoError(t, err, "the append the refusal turned away goes through once it is lifted")
}
