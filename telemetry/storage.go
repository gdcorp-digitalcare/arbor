package telemetry

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
)

// The node's storage (MetricNodeStorage) by storage.kind.
const (
	StorageDatabase = "database" // the coordination store's file (SQLite with its WAL); 0 on a server
	StorageBlobs    = "blobs"    // the artifact store's directory, or its S3 bucket's prefix
)

// StorageSource measures one kind of what a node keeps on its own disk.
// The root wires one per store it can measure (Metrics.MeasureStorage);
// a backend the node cannot measure (a database server) reports zero, and
// its backend says why; an S3 blob store reads its bucket's prefix.
type StorageSource interface {
	StorageKind() string    // StorageDatabase | StorageBlobs
	StorageBackend() string // sqlite | postgres | localfs | memory | s3
	StorageBytes(ctx context.Context) (int64, error)
}

// MeasureStorage sets the sources Sample measures each tick (replacing any
// set before): each is read once per sample and recorded as
// MetricNodeStorage by its kind and backend. A source whose measure fails
// is skipped that tick.
func (m *Metrics) MeasureStorage(srcs ...StorageSource) {
	if m == nil {
		return
	}
	m.shared.mu.Lock()
	m.shared.storage = append([]StorageSource(nil), srcs...)
	m.shared.mu.Unlock()
}

func (m *Metrics) sampleStorage(ctx context.Context) {
	s := m.shared
	s.mu.Lock()
	srcs := s.storage
	s.mu.Unlock()
	for _, src := range srcs {
		n, err := src.StorageBytes(ctx)
		if err != nil {
			continue
		}
		s.storageBytes.Record(ctx, n, m.attrs(Dims{}, KeyStorageKind.String(src.StorageKind()), KeyStorageBackend.String(src.StorageBackend())))
	}
}

// FileBytes is the total size of the files named; one that does not exist
// counts zero (a WAL between checkpoints may be absent).
func FileBytes(paths ...string) (int64, error) {
	var total int64
	for _, p := range paths {
		fi, err := os.Stat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return 0, err
		}
		total += fi.Size()
	}
	return total, nil
}

// DirBytes is the total size of the regular files under dir; a missing dir
// is zero.
func DirBytes(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			if os.IsNotExist(err) { // removed mid-walk
				return nil
			}
			return err
		}
		total += fi.Size()
		return nil
	})
	return total, err
}
