package arbor

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// The circuit board keeps the circuits that are not closed, each since it
// left closed (a move between open and half-open keeps the time), and a
// close drops it: what the breaker's hook pushes into the reflection.
func TestCircuitBoardKeepsWhatIsNotClosed(t *testing.T) {
	t0 := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	clock := memory.NewClock(t0)
	b := newCircuitBoard(clock)
	b.changed("openai/gpt", "open")
	clock.Advance(time.Minute)
	b.changed("openai/gpt", "half_open")
	b.changed("anthropic/claude", "throttled")
	assert.Equal(t, []domain.NodeCircuit{{Key: "anthropic/claude", State: "throttled", Since: t0.Add(time.Minute)}, {Key: "openai/gpt", State: "half_open", Since: t0}}, b.list())
	b.changed("openai/gpt", "closed")
	assert.Equal(t, []domain.NodeCircuit{{Key: "anthropic/claude", State: "throttled", Since: t0.Add(time.Minute)}}, b.list())
}

// The store probes answer for the stores a node runs on, each by its
// backend; a store down fails its ping, and an artifact the store does
// not hold is an answer.
func TestStoreProbesPingEachStore(t *testing.T) {
	eph, arts := memory.NewEphemeralStore(), memory.NewArtifactStore()
	st := Stores{Coord: memory.NewCoordinationStore(), Ephemeral: eph, Artifacts: arts}
	probes := storeProbes(st, st, nil, memory.NewClock(time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)))
	require.Len(t, probes, 3)
	for _, p := range probes {
		assert.Equal(t, "memory", p.Backend, p.Kind)
		assert.NoError(t, p.Ping(context.Background()), p.Kind)
	}
	eph.Unavailable(true)
	arts.Unavailable(true)
	assert.Error(t, probes[1].Ping(context.Background()), "the ephemeral store down")
	assert.Error(t, probes[2].Ping(context.Background()), "the artifact store down")
}
