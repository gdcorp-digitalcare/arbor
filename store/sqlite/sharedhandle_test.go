package sqlite_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	goruntime "runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
)

// K-39 (docs/tasks.md): the planes and the modules open their stores on the
// kernel's handle, (*sqlite.Store).DB(), and do not take the store's mutex.
// These tests ask whether that is a correctness problem (a plane's statement
// inside a kernel transaction or the reverse, SQLITE_BUSY, a lost or torn
// write) and not only a cost. The plane here is what every plane and module
// is on this handle: its own table and its own transactions on DB().

const planeSchema = `CREATE TABLE IF NOT EXISTS k39_plane (id TEXT PRIMARY KEY, v INTEGER NOT NULL)`

func planeStore(t *testing.T) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	_, err = s.DB().Exec(planeSchema)
	require.NoError(t, err)
	return s
}

func planeCount(t *testing.T, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, table string) int {
	t.Helper()
	var n int
	require.NoError(t, q.QueryRowContext(context.Background(), `SELECT count(*) FROM `+table).Scan(&n))
	return n
}

// newSession is a session with a root and its boot, all ids from n.
func newSession(n string) (domain.Session, []domain.Agent, []domain.Message) {
	ses := domain.Session{ID: "s" + n, Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: at0, EntryAgent: "a" + n}
	root := domain.Agent{ID: "a" + n, SessionID: ses.ID, DefinitionURN: "care:front:1", Status: domain.AgentInitializing, MaxLifetimeAt: at0.Add(time.Hour), CreatedAt: at0}
	boot := domain.Message{ID: "b" + n, SessionID: ses.ID, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at0, CreatedAt: at0}
	return ses, []domain.Agent{root}, []domain.Message{boot}
}

func createSession(ctx context.Context, s *sqlite.Store, n string) error {
	ses, roots, boots := newSession(n)
	return s.CreateSession(ctx, ses, roots, boots, nil)
}

func hasSession(ctx context.Context, s *sqlite.Store, n string) bool {
	_, err := s.GetSession(ctx, "s"+n)
	return err == nil
}

// 1. A kernel transaction is open (held inside its transaction by the
// snapshot hook: the store's immediate transaction, mutex and connection
// held) and a plane's transaction begins: it waits in the pool (the pool's
// WaitCount shows it queued), runs no statement until the kernel's
// transaction is over, and then succeeds, whole.
func TestAPlaneWaitsOutAKernelTransactionAndNeverRunsInsideIt(t *testing.T) {
	ctx := context.Background()
	s := planeStore(t)
	require.NoError(t, createSession(ctx, s, "1"))
	g := holdSnapshots(s)

	var kernelOver atomic.Bool
	read := heldSnapshot(s)
	recvT(t, g.entered, "the kernel's transaction held open")

	var insideKernel atomic.Bool // the plane's first statement ran with the kernel's transaction still open
	planeDone := async(func() error {
		tx, err := s.DB().BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		// the first statement of the plane's transaction
		if !kernelOver.Load() {
			insideKernel.Store(true)
		}
		if _, err := tx.Exec(`INSERT INTO k39_plane (id, v) VALUES ('p1', 1), ('p2', 2)`); err != nil {
			return err
		}
		return tx.Commit()
	})
	until(t, "the plane's transaction queued for the connection", func() bool { return s.Contention().Pool.WaitCount == 1 })
	select {
	case err := <-planeDone:
		t.Fatalf("the plane finished (%v) while the kernel's transaction was open", err)
	default:
	}
	assert.Equal(t, 1, s.Contention().Pool.InUse, "the kernel holds the one connection")

	kernelOver.Store(true)
	sendT(t, g.release, "the kernel's transaction to end")
	require.NoError(t, recvT(t, read, "the snapshot"))
	require.NoError(t, recvT(t, planeDone, "the plane's transaction"))
	assert.False(t, insideKernel.Load(), "the plane's statement never ran inside the kernel's transaction")
	assert.Equal(t, 2, planeCount(t, s.DB(), "k39_plane"), "every plane row is there")
	assert.True(t, hasSession(ctx, s, "1"))
}

// 2. The reverse: a plane's transaction is open and has written, and a
// kernel write waits for the connection (holding the store's mutex, the
// pool's WaitCount shows it queued), then succeeds once the plane has
// committed. Inside the plane's transaction the kernel's rows are not there
// until the plane is over, and the kernel's commit lands after the plane's.
func TestAKernelWriteWaitsOutAPlaneTransactionAndLandsAfterIt(t *testing.T) {
	ctx := context.Background()
	s := planeStore(t)
	plane, err := s.DB().BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = plane.Exec(`INSERT INTO k39_plane (id, v) VALUES ('p1', 1)`)
	require.NoError(t, err)

	kernel := async(func() error { return createSession(ctx, s, "1") })
	until(t, "the kernel's write queued for the connection", func() bool { return s.Contention().Pool.WaitCount == 1 })
	c := s.Contention()
	require.NotNil(t, c.Holder)
	assert.Equal(t, "CreateSession", c.Holder.Method, "it holds the store's mutex while it waits for the connection")
	select {
	case err := <-kernel:
		t.Fatalf("the kernel's write finished (%v) while the plane's transaction was open", err)
	default:
	}
	// still inside the plane's transaction: the kernel has written nothing
	assert.Zero(t, planeCount(t, plane, "session WHERE id = 's1'"), "the kernel's row is not there inside the plane's transaction")
	_, err = plane.Exec(`INSERT INTO k39_plane (id, v) VALUES ('p2', 2)`)
	require.NoError(t, err, "the plane goes on using its transaction with the kernel waiting")
	assert.Zero(t, planeCount(t, plane, "session WHERE id = 's1'"), "and still not")
	require.NoError(t, plane.Commit())

	require.NoError(t, recvT(t, kernel, "the kernel's write"), "no SQLITE_BUSY: it waited in the pool, not in SQLite")
	assert.True(t, hasSession(ctx, s, "1"), "the kernel's write is there")
	assert.Equal(t, 2, planeCount(t, s.DB(), "k39_plane"), "the plane's rows are there")
	assert.EqualValues(t, 1, s.Contention().Pool.WaitCount, "the only wait was the kernel's, for the connection")
}

// 2b. A kernel call whose context is cancelled while it waits for the
// connection a plane holds is told the store is unavailable (retryable) and
// changes nothing; the store's mutex is free after, and the next kernel call
// and the plane's own commit both succeed.
func TestAKernelCallCancelledWhileWaitingOnAPlaneIsUnavailable(t *testing.T) {
	ctx := context.Background()
	s := planeStore(t)
	plane, err := s.DB().BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = plane.Exec(`INSERT INTO k39_plane (id, v) VALUES ('p1', 1)`)
	require.NoError(t, err)

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	kernel := async(func() error { return createSession(cctx, s, "2") })
	until(t, "the kernel's write queued for the connection", func() bool { return s.Contention().Pool.WaitCount == 1 })
	cancel()
	err = recvT(t, kernel, "the cancelled kernel write")
	require.Error(t, err)
	t.Logf("the cancelled wait returned code %q: %v", domain.CodeOf(err), err)
	assert.True(t, domain.HasCode(err, "unavailable"), "got %q", domain.CodeOf(err))
	assert.True(t, domain.IsRetryable(err))

	after := s.Contention()
	assert.Nil(t, after.Holder, "the store's mutex was given back")
	assert.Zero(t, after.Waiters)

	require.NoError(t, plane.Commit(), "the plane's transaction was not disturbed")
	assert.False(t, hasSession(ctx, s, "2"), "the cancelled write changed nothing")
	require.NoError(t, createSession(ctx, s, "3"), "the next kernel call works")
	assert.True(t, hasSession(ctx, s, "3"))
	assert.Equal(t, 1, planeCount(t, s.DB(), "k39_plane"))
}

// 2c. A plane's call cancelled while it waits on a kernel transaction gets
// the context's error and the kernel's transaction goes on untouched.
func TestAPlaneCancelledWhileWaitingOnAKernelTransactionLeavesItAlone(t *testing.T) {
	ctx := context.Background()
	s := planeStore(t)
	require.NoError(t, createSession(ctx, s, "1"))
	g := holdSnapshots(s)
	read := heldSnapshot(s)
	recvT(t, g.entered, "the kernel's transaction held open")

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	plane := async(func() error {
		_, err := s.DB().ExecContext(cctx, `INSERT INTO k39_plane (id, v) VALUES ('p1', 1)`)
		return err
	})
	until(t, "the plane queued for the connection", func() bool { return s.Contention().Pool.WaitCount == 1 })
	cancel()
	assert.ErrorIs(t, recvT(t, plane, "the cancelled plane call"), context.Canceled)

	sendT(t, g.release, "the kernel's transaction to end")
	require.NoError(t, recvT(t, read, "the snapshot"), "the kernel's call was not disturbed")
	assert.Zero(t, planeCount(t, s.DB(), "k39_plane"), "the cancelled statement never ran")
}

// Vacuity: the same scenario at SQLite's level. A second connection to the
// same file (outside the pool, as another process would be) holds the write
// lock; the pool's one connection then does hit SQLITE_BUSY, for a kernel
// write and for a plane's, once its busy_timeout (cut to 50 ms for the test)
// has run out. So tests 1 and 2 above do see the difference between waiting
// in the pool and waiting in SQLite: when the holder is on the pool, no error.
func TestVacuity_ABusyHolderOutsideThePoolDoesSurfaceBusy(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "arbor.db")
	s, err := sqlite.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	_, err = s.DB().Exec(planeSchema)
	require.NoError(t, err)
	_, err = s.DB().Exec(`PRAGMA busy_timeout = 50`) // the pool's one connection lives on (no lifetime)
	require.NoError(t, err)

	other, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(50)&_txlock=immediate")
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })
	hold, err := other.BeginTx(ctx, nil) // BEGIN IMMEDIATE: the write lock
	require.NoError(t, err)

	kerr := createSession(ctx, s, "9")
	require.Error(t, kerr, "a holder outside the pool makes a kernel write fail")
	t.Logf("kernel write under an outside writer: code %q: %v", domain.CodeOf(kerr), kerr)
	assert.Contains(t, kerr.Error(), "locked")
	_, perr := s.DB().ExecContext(ctx, `INSERT INTO k39_plane (id, v) VALUES ('p1', 1)`)
	require.Error(t, perr, "and a plane's write")
	t.Logf("plane write under an outside writer: %v", perr)
	assert.Contains(t, perr.Error(), "locked")

	require.NoError(t, hold.Rollback())
	require.NoError(t, createSession(ctx, s, "9"), "free again")
	_, err = s.DB().ExecContext(ctx, `INSERT INTO k39_plane (id, v) VALUES ('p1', 1)`)
	require.NoError(t, err)
}

// 3. Many goroutines of each at once: kernel writes (CreateSession, a
// transaction of several inserts) and reads beside planes' transactions of
// several statements. No call errors, every row is there, and no plane
// transaction ever saw a kernel commit inside it (the count of sessions it
// reads at its start and its end, with a yield between, is the same; and
// the plane's own count of rows inside its transaction is only its own).
func TestManyKernelWritesAndPlaneWritesNeverTearOrLose(t *testing.T) {
	ctx := context.Background()
	s := planeStore(t)
	const kernelN, planeN, perTx = 24, 24, 3

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, kernelN*2+planeN*2)
	var torn atomic.Int64
	for i := range kernelN {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			n := fmt.Sprint(i + 1)
			if err := createSession(ctx, s, n); err != nil {
				errs <- fmt.Errorf("kernel write %s: %w", n, err)
				return
			}
			if !hasSession(ctx, s, n) {
				errs <- fmt.Errorf("kernel write %s lost", n)
			}
		}()
	}
	for i := range planeN {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tx, err := s.DB().BeginTx(ctx, nil)
			if err != nil {
				errs <- fmt.Errorf("plane begin %d: %w", i, err)
				return
			}
			defer tx.Rollback()
			before := planeCount(t, tx, "session")
			for j := range perTx {
				if _, err := tx.Exec(`INSERT INTO k39_plane (id, v) VALUES (?, ?)`, fmt.Sprintf("p%d-%d", i, j), j); err != nil {
					errs <- fmt.Errorf("plane insert %d/%d: %w", i, j, err)
					return
				}
				if j == 1 {
					for range 50 {
						goruntime.Gosched() // a yield point, never a pause
					}
				}
			}
			if after := planeCount(t, tx, "session"); after != before {
				torn.Add(1)
			}
			if err := tx.Commit(); err != nil {
				errs <- fmt.Errorf("plane commit %d: %w", i, err)
			}
		}()
	}
	close(start)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	recvT(t, done, "every goroutine")
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	assert.Zero(t, torn.Load(), "a kernel commit never landed inside a plane's transaction")
	assert.Equal(t, kernelN, planeCount(t, s.DB(), "session"), "every kernel write is there")
	assert.Equal(t, planeN*perTx, planeCount(t, s.DB(), "k39_plane"), "every plane row is there")
	assert.Equal(t, planeN*perTx, planeCount(t, s.DB(), "k39_plane WHERE v >= 0"))
	c := s.Contention()
	assert.Nil(t, c.Holder)
	assert.Zero(t, c.Waiters)
	assert.Positive(t, c.Pool.WaitCount, "the calls did queue on the one connection (the test is not vacuous)")
}
