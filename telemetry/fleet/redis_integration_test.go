//go:build integration

package fleet_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry/fleet"
	"github.com/loaapp/arbor/telemetry/telemetrytest"
)

// failOnce fails the next ReadStreams of the Redis store it wraps: the
// one-shot fault miniredis has no switch for.
type failOnce struct {
	domain.EphemeralStore
	mu   sync.Mutex
	next bool
	mark bool
}

func (f *failOnce) arm() { f.mu.Lock(); f.next = true; f.mu.Unlock() }

func (f *failOnce) armMark() { f.mu.Lock(); f.mark = true; f.mu.Unlock() }

// HashSet fails once when armMark was called: the erased mark's write.
func (f *failOnce) HashSet(ctx context.Context, key domain.Key, field, value string, ttl time.Duration, now time.Time) error {
	f.mu.Lock()
	fail := f.mark
	f.mark = false
	f.mu.Unlock()
	if fail {
		return domain.Unavailable("redis hset (injected)", nil)
	}
	return f.EphemeralStore.HashSet(ctx, key, field, value, ttl, now)
}

func (f *failOnce) ReadStreams(ctx context.Context, reads []domain.StreamRead, limit int, block bool, now time.Time) ([]domain.StreamBatch, error) {
	f.mu.Lock()
	fail := f.next
	f.next = false
	f.mu.Unlock()
	if fail {
		return nil, domain.Unavailable("redis xread (injected)", nil)
	}
	return f.EphemeralStore.ReadStreams(ctx, reads, limit, block, now)
}

func redisDown(mr interface{ SetError(string) }) func(bool) {
	return func(down bool) {
		if down {
			mr.SetError("LOADING Redis is loading the dataset in memory (injected)")
		} else {
			mr.SetError("")
		}
	}
}

// The fleet's trace store on Redis (miniredis): the suite the memory
// ephemeral store passes, unchanged.
func TestTraces_RedisContract(t *testing.T) {
	mk := func(t *testing.T) telemetrytest.TraceStore {
		eph, mr := integtest.NewEphemeralStore(t, telemetrytest.T0())
		f := &failOnce{EphemeralStore: eph}
		clock := memory.NewClock(telemetrytest.T0())
		s := fleet.NewTraces(f, clock, 0)
		return telemetrytest.TraceStore{Reader: s, Writer: s, Down: redisDown(mr), FailNext: f.arm, FailNextMark: f.armMark, Advance: clock.Advance}
	}
	telemetrytest.RunTraces(t, mk)
	telemetrytest.RunTraceFilter(t, mk)
	telemetrytest.RunBound(t, mk, telemetrytest.Bound{Traces: fleet.MaxIndexEntries, SpansPerTrace: 2, Logs: fleet.MaxLogEntries, ForgetsByAge: true})
}

// A session's index is bounded and a trace trimmed off it is deleted (Redis).
func TestTraces_RedisSessionIndexTrim(t *testing.T) {
	telemetrytest.RunSessionIndexTrim(t, func(t *testing.T) telemetrytest.TraceStore {
		eph, _ := integtest.NewEphemeralStore(t, telemetrytest.T0())
		s := fleet.NewTraces(eph, memory.NewClock(telemetrytest.T0()), 0)
		return telemetrytest.TraceStore{Reader: s, Writer: s}
	}, fleet.MaxIndexEntries)
}

// The fleet's metrics component on Redis (miniredis).
func TestSeries_RedisContract(t *testing.T) {
	telemetrytest.RunSeries(t, func(t *testing.T) telemetrytest.SeriesStore {
		eph, mr := integtest.NewEphemeralStore(t, telemetrytest.T0())
		f := &failOnce{EphemeralStore: eph}
		s := fleet.NewSeries(f, memory.NewClock(telemetrytest.T0()), telemetrytest.SeriesNode)
		return telemetrytest.SeriesStore{Reader: s, Writer: s, Down: redisDown(mr), FailNext: f.arm}
	})
}
