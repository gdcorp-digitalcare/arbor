package arbor_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/store/memory"
)

// New is Build with the seams open: what an option brings is what the node
// runs on, and what it leaves out comes from the config.
func TestNewTakesTheSeamsFromOptions(t *testing.T) {
	fixed := memory.NewClock(time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC))
	ids := memory.NewIDGen("opt")
	coord, eph, arts := memory.NewCoordinationStore(), memory.NewEphemeralStore(), memory.NewArtifactStore()
	closed := false
	a, err := arbor.New(context.Background(), arbor.Config{Behavior: "echo", Secret: "test", NodeID: "opts"},
		arbor.WithStores(coord, eph, arts, func(context.Context) error { closed = true; return nil }),
		arbor.WithClock(fixed), arbor.WithIDs(ids), nil)
	require.NoError(t, err)
	assert.Same(t, coord, a.Stores.Coord)
	assert.Same(t, eph, a.Opened.Ephemeral)
	assert.Same(t, arts, a.Stores.Artifacts)
	assert.Equal(t, fixed, a.Clock)
	assert.Equal(t, ids, a.IDs)
	assert.NotNil(t, a.Handler)
	require.NoError(t, a.Stores.Close(context.Background()))
	assert.True(t, closed, "the composer's close runs at shutdown")

	// nothing given: the config's defaults, as the binary has them
	b, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "plain"})
	require.NoError(t, err)
	assert.NotNil(t, b.Stores.Coord)
	assert.IsType(t, arbor.SystemClock{}, b.Clock)
}
