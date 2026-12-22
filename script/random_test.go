package script_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/store/memory"
)

// randomBundle draws Math.random three times while the manifest is built:
// the same VM setup every activation gets (Loader.newRuntime).
const randomBundle = `var __arbor_app = { default: { manifest() { return { draws: [Math.random(), Math.random(), Math.random()] }; } } };`

func drawsUnder(t *testing.T, r domain.Random) []float64 {
	t.Helper()
	l, err := script.NewLoader(script.Options{Clock: memory.NewClock(time.Unix(0, 0)), IDs: memory.NewIDGen("t"), Random: r})
	require.NoError(t, err)
	raw, err := script.ExtractManifest(context.Background(), l, []byte(randomBundle))
	require.NoError(t, err)
	var out struct{ Draws []float64 }
	require.NoError(t, json.Unmarshal(raw, &out))
	require.Len(t, out.Draws, 3)
	return out.Draws
}

// Math.random in the sandbox draws from the injected Random, so a script
// tool (dice in a bundle) is deterministic under a seeded source.
func TestMathRandomDrawsFromTheInjectedSource(t *testing.T) {
	a := drawsUnder(t, domain.SeededRandom(5))
	b := drawsUnder(t, domain.SeededRandom(5))
	assert.Equal(t, a, b, "the same seed, the same draws")
	want := domain.SeededRandom(5)
	for i, got := range a {
		assert.Equal(t, domain.Float64(want), got, "draw %d is the injected source's", i)
	}
	assert.NotEqual(t, a, drawsUnder(t, domain.SeededRandom(6)))
}
