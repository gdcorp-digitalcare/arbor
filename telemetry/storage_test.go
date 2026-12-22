package telemetry_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/telemetry"
)

type fixedStorage struct {
	kind, backend string
	bytes         int64
	err           error
	calls         int
}

func (f *fixedStorage) StorageKind() string    { return f.kind }
func (f *fixedStorage) StorageBackend() string { return f.backend }
func (f *fixedStorage) StorageBytes(context.Context) (int64, error) {
	f.calls++
	return f.bytes, f.err
}

// The node's storage is a gauge by storage.kind and storage.backend,
// measured once per sample; a source that fails to measure records
// nothing that tick rather than a misleading zero.
func TestStorageGaugeSampled(t *testing.T) {
	ctx := context.Background()
	tel := newInMemory(t, telemetry.Config{})
	m := tel.Instruments().WithNode("n1")
	db := &fixedStorage{kind: telemetry.StorageDatabase, backend: "sqlite", bytes: 4096}
	blobs := &fixedStorage{kind: telemetry.StorageBlobs, backend: "s3"}
	broken := &fixedStorage{kind: "other", backend: "x", err: errors.New("gone")}
	m.MeasureStorage(db, blobs, broken)
	require.NoError(t, m.Sample(ctx, t0))
	assert.Equal(t, 1, db.calls, "measured once per sample")

	ws := m.Window(t0.Add(-1))
	got := stat(t, ws, telemetry.MetricNodeStorage, map[string]string{"storage.kind": "database", "node.id": "n1"})
	assert.Equal(t, 4096.0, got.Value)
	assert.Equal(t, "sqlite", got.Attributes["storage.backend"])
	assert.Equal(t, 0.0, stat(t, ws, telemetry.MetricNodeStorage, map[string]string{"storage.kind": "blobs", "storage.backend": "s3"}).Value)
	for _, w := range ws {
		assert.False(t, w.Name == telemetry.MetricNodeStorage && w.Attributes["storage.kind"] == "other", "a failed measure is not recorded")
	}
}
