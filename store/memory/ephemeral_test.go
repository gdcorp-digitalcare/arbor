package memory_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/memory"
)

func TestEphemeralStore_Contract(t *testing.T) {
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		return parkedReaders{memory.NewEphemeralStore()}
	})
}

// parkedReaders tells the suite when every blocking read it started waits,
// from the store's own Waiting by key. The memory store has no connections
// to run out of, so the suite's case about readers and commands holds
// trivially here: it is in the shared suite so that the store the node
// runs on, and this one, answer it alike.
type parkedReaders struct{ *memory.EphemeralStore }

func (p parkedReaders) ReadersWaiting(keys []domain.Key) <-chan struct{} {
	done := make(chan struct{})
	waits := make([]<-chan struct{}, len(keys))
	for i, k := range keys {
		waits[i] = p.Waiting(k)
	}
	go func() {
		for _, w := range waits {
			<-w
		}
		close(done)
	}()
	return done
}

// The failure modes, over the store's Unavailable switch.
func TestEphemeralStore_Faults(t *testing.T) {
	ephemeraltest.RunFaults(t, func(t *testing.T) (domain.EphemeralStore, func(bool)) {
		s := memory.NewEphemeralStore()
		return s, s.Unavailable
	})
}

// FailNext fails one call of the named method and nothing else.
func TestEphemeralFailNextIsOneShotPerMethod(t *testing.T) {
	ctx := context.Background()
	s := memory.NewEphemeralStore()
	key := domain.KVKey("s1", "a1")
	s.FailNext("HashSet", nil)
	err := s.HashSet(ctx, key, "k", "v", 0, ephemeraltest.T0())
	require.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	require.NoError(t, s.Set(ctx, key, []byte("x"), 0, ephemeraltest.T0()), "another method is unaffected")
	require.NoError(t, s.HashSet(ctx, domain.Key{Session: "s1", Name: "hash:board"}, "k", "v", 0, ephemeraltest.T0()), "one shot")
}

// The same, over a server that is up and refuses every call.
func TestEphemeralStore_Refusals(t *testing.T) {
	ephemeraltest.RunRefusals(t, func(t *testing.T) (domain.EphemeralStore, func(bool), func(bool)) {
		s := memory.NewEphemeralStore()
		return s, func(on bool) {
			if on {
				s.Refusing("NOPERM")
			} else {
				s.Refusing("")
			}
		}, s.Unavailable
	})
}

// Refuse is FailNext with a server's refusal: one call, the class named.
func TestEphemeralRefuseIsOneShotAndNotAnOutage(t *testing.T) {
	ctx := context.Background()
	s := memory.NewEphemeralStore()
	key := domain.KVKey("s1", "a1")
	s.Refuse("Set", "OOM")
	err := s.Set(ctx, key, []byte("x"), 0, ephemeraltest.T0())
	require.True(t, domain.HasCode(err, "internal.store"), "%v", err)
	require.False(t, domain.IsRetryable(err))
	require.Equal(t, "oom", domain.As(err).Details[0].Code)
	require.NoError(t, s.Set(ctx, key, []byte("x"), 0, ephemeraltest.T0()), "one shot")
}
