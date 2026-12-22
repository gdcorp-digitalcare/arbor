package arbortest

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// wallClock is the wall clock, for the SQLite store's measurements alone.
type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

// OpenSQLite opens the kernel's SQLite store at path (a fresh file under
// t.TempDir() when path is ""), measuring its calls as a node's store does
// (docs/read-write.md §8: the waits for its lock and its connection, the
// holder, the long waits past the node's default threshold), and fails the
// test on an error. It closes nothing: the caller closes the store as it
// would one it opened itself (or hands it to a node whose stores close it).
//
// The clock it gives the store is the wall clock, not the harness's
// injected one: the store's waits are real waits on a real mutex, and a
// test that hangs on a runner hangs in real time while the injected clock
// stands still, so measured by it every wait and the holder's time would
// read zero exactly when the dump is needed. The store reads its clock for
// these measurements and nothing else (store/sqlite contention.go; pinned
// by TestTheStoresClockReachesNoRowAndNoAnswer): every time it writes or
// answers is the now its caller passed, so the wall clock reaches no row.
// No test may assert on the value of a duration measured this way, only on
// its presence and form.
func OpenSQLite(t testing.TB, path string) *sqlite.Store {
	t.Helper()
	if path == "" {
		path = filepath.Join(t.TempDir(), "arbor.db")
	}
	s, err := sqlite.Open(path, sqlite.WithClock(wallClock{}), sqlite.WithLongWait(runtime.DefaultConfig("").StoreWait))
	if err != nil {
		t.Fatalf("arbortest: open sqlite at %s: %v", path, err)
	}
	return s
}

// WithSQLite boots the node on the local profile's kernel: a fresh SQLite
// coordination store (OpenSQLite), closed with the node's stores, beside
// the memory ephemeral and artifact stores. A WithArborOptions store
// still wins.
func WithSQLite() Option { return func(o *options) { o.sqlite = true } }

// sqliteStores is the stores WithSQLite boots on.
func sqliteStores(t testing.TB) arbor.Option {
	s := OpenSQLite(t, "")
	return arbor.WithStores(s, memory.NewEphemeralStore(), memory.NewArtifactStore(), func(context.Context) error { return s.Close() })
}
