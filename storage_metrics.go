package arbor

import (
	"context"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
	s3store "github.com/loaapp/arbor/store/s3"
	"github.com/loaapp/arbor/telemetry"
)

// The node's storage as a metric (telemetry.MetricNodeStorage): the root
// knows which stores it opened, so it wires one source per kind it can
// name. A store that names its file (the SQLite store's Path) or its
// directory (the local artifact store's Root) is measured on disk; an S3
// blob store reads its bucket's prefix (s3store.Usage), at most every
// bucketMeasureEvery since listing a bucket is not free; a database server
// reads zero under its backend, since the node does not hold it; the
// memory stores read zero as "memory". A
// store this function does not recognize (a test's wrapper) is not
// measured.

// filePather is a coordination store backed by one file on this node.
type filePather interface{ Path() string }

// dirRooter is an artifact store backed by one directory on this node.
type dirRooter interface{ Root() string }

type storageSource struct {
	kind, backend string
	measure       func(ctx context.Context) (int64, error)
}

func (s storageSource) StorageKind() string    { return s.kind }
func (s storageSource) StorageBackend() string { return s.backend }
func (s storageSource) StorageBytes(ctx context.Context) (int64, error) {
	if s.measure == nil {
		return 0, nil
	}
	return s.measure(ctx)
}

// bucketMeasureEvery is how often the gauge lists an S3 blob store's
// prefix; between, it reads the last answer.
const bucketMeasureEvery = 10 * time.Minute

// bucketMeter is an S3 blob store's usage, read at most every
// bucketMeasureEvery on the node's clock.
type bucketMeter struct {
	s     *s3store.ArtifactStore
	clock domain.Clock
	mu    sync.Mutex
	at    time.Time
	bytes int64
}

func (b *bucketMeter) measure(ctx context.Context) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock.Now()
	if !b.at.IsZero() && now.Sub(b.at) < bucketMeasureEvery {
		return b.bytes, nil
	}
	n, err := b.s.Usage(ctx)
	if err != nil {
		return 0, err
	}
	b.at, b.bytes = now, n
	return n, nil
}

func storageSources(st Stores, clock domain.Clock) []telemetry.StorageSource {
	var out []telemetry.StorageSource
	switch c := st.Coord.(type) {
	case filePather:
		if path := c.Path(); path != "" && path != ":memory:" {
			out = append(out, storageSource{kind: telemetry.StorageDatabase, backend: "sqlite",
				measure: func(context.Context) (int64, error) { return telemetry.FileBytes(path, path+"-wal") }})
		} else {
			out = append(out, storageSource{kind: telemetry.StorageDatabase, backend: "memory"})
		}
	case *postgres.CoordinationStore:
		out = append(out, storageSource{kind: telemetry.StorageDatabase, backend: "postgres"})
	case *memory.CoordinationStore:
		out = append(out, storageSource{kind: telemetry.StorageDatabase, backend: "memory"})
	}
	switch a := st.Artifacts.(type) {
	case dirRooter:
		root := a.Root()
		out = append(out, storageSource{kind: telemetry.StorageBlobs, backend: "localfs",
			measure: func(context.Context) (int64, error) { return telemetry.DirBytes(root) }})
	case *s3store.ArtifactStore:
		m := &bucketMeter{s: a, clock: clock}
		out = append(out, storageSource{kind: telemetry.StorageBlobs, backend: "s3", measure: m.measure})
	case *memory.ArtifactStore:
		out = append(out, storageSource{kind: telemetry.StorageBlobs, backend: "memory"})
	}
	return out
}
