package arbor

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/localfs"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/telemetry"
)

// A single node's storage reaches the gauge: the SQLite file with its WAL
// and the artifact directory's total, measured on the sample; the memory
// stores are measured as zero under their backend.
func TestStorageSourcesMeasureTheNodesDisk(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sqlite.Open(filepath.Join(dir, "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	blobs, err := localfs.NewArtifactStore(filepath.Join(dir, "artifacts"), memory.NewIDGen("tmp"))
	require.NoError(t, err)
	_, err = blobs.Put(ctx, "s1", "text/plain", make([]byte, 1000), "a1", time.Unix(0, 0))
	require.NoError(t, err)

	tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(ctx) })
	m := tel.Instruments().WithNode("n1")
	m.MeasureStorage(storageSources(Stores{Coord: db, Artifacts: blobs}, memory.NewClock(time.Unix(0, 0)))...)
	t0 := time.Date(2026, 10, 11, 0, 0, 0, 0, time.UTC)
	require.NoError(t, m.Sample(ctx, t0))

	want, err := telemetry.FileBytes(filepath.Join(dir, "arbor.db"), filepath.Join(dir, "arbor.db-wal"))
	require.NoError(t, err)
	got := map[string]telemetry.WindowStat{}
	for _, w := range m.Window(t0.Add(-time.Second)) {
		if w.Name == telemetry.MetricNodeStorage {
			got[w.Attributes["storage.kind"]] = w
		}
	}
	require.Contains(t, got, "database")
	require.Contains(t, got, "blobs")
	assert.Positive(t, got["database"].Value)
	assert.Equal(t, float64(want), got["database"].Value, "the file and its WAL")
	assert.Equal(t, "sqlite", got["database"].Attributes["storage.backend"])
	assert.GreaterOrEqual(t, got["blobs"].Value, 1000.0, "the bytes and their metadata")
	assert.Equal(t, "localfs", got["blobs"].Attributes["storage.backend"])

	mem := storageSources(Stores{Coord: memory.NewCoordinationStore(), Artifacts: memory.NewArtifactStore()}, memory.NewClock(time.Unix(0, 0)))
	require.Len(t, mem, 2)
	for _, s := range mem {
		n, err := s.StorageBytes(ctx)
		require.NoError(t, err)
		assert.Zero(t, n)
		assert.Equal(t, "memory", s.StorageBackend())
	}
}
