//go:build integration

package redis_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/integtest"
	arborredis "github.com/loaapp/arbor/store/redis"
)

func TestEphemeralStore_Contract(t *testing.T) {
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		s, _ := integtest.NewEphemeralStore(t, ephemeraltest.T0())
		return s
	})
}

// The failure modes, over a server that answers every command with an
// error (a failover in progress, a node still loading).
func TestEphemeralStore_Faults(t *testing.T) {
	ephemeraltest.RunFaults(t, func(t *testing.T) (domain.EphemeralStore, func(bool)) {
		s, mr := integtest.NewEphemeralStore(t, ephemeraltest.T0())
		return s, func(down bool) {
			if down {
				mr.SetError("LOADING Redis is loading the dataset in memory (injected)")
			} else {
				mr.SetError("")
			}
		}
	})
}

// The same over a server that is up and answers every command with a
// refusal of its own (a user with no permission).
func TestEphemeralStore_Refusals(t *testing.T) {
	ephemeraltest.RunRefusals(t, func(t *testing.T) (domain.EphemeralStore, func(bool), func(bool)) {
		s, mr := integtest.NewEphemeralStore(t, ephemeraltest.T0())
		return s, func(on bool) {
				if on {
					mr.SetError("NOPERM User default has no permissions to run the command (injected)")
				} else {
					mr.SetError("")
				}
			}, func(down bool) {
				if down {
					mr.SetError("LOADING Redis is loading the dataset in memory (injected)")
				} else {
					mr.SetError("")
				}
			}
	})
}

func TestPhysicalKey_HashTagsSession(t *testing.T) {
	s := arborredis.NewEphemeralStore(nil, "")
	require.Equal(t, "arbor:{s1}:outbox:a1", s.PhysicalKey(domain.OutboxStreamKey("s1", "a1")))
	require.Equal(t, "arbor:{s1}:deltas:a1", s.PhysicalKey(domain.DeltaStreamKey("s1", "a1")))
}

type fixedClock time.Time

func (c fixedClock) Now() time.Time { return time.Time(c) }
