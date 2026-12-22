package sqlite_test

import (
	"context"
	"path/filepath"
	goruntime "runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// hangGuard bounds every wait below: a guard against a hang, never a pause.
const hangGuard = 10 * time.Second

var at0 = time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)

// timedStore is a store on a file measured by an injected clock, with the
// long-wait floor given (zero keeps none), and one session s1 whose root a1
// has its boot message due.
func timedStore(t *testing.T, opts ...sqlite.Option) (*sqlite.Store, *memory.Clock) {
	t.Helper()
	clock := memory.NewClock(at0)
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"), append([]sqlite.Option{sqlite.WithClock(clock)}, opts...)...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	seedSession(t, s)
	return s, clock
}

func seedSession(t *testing.T, s *sqlite.Store) {
	t.Helper()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: at0, EntryAgent: "a1"}
	root := domain.Agent{ID: "a1", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentInitializing, MaxLifetimeAt: at0.Add(time.Hour), CreatedAt: at0}
	boot := domain.Message{ID: "b", SessionID: "s1", ToAgent: "a1", Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at0, CreatedAt: at0}
	require.NoError(t, s.CreateSession(context.Background(), ses, []domain.Agent{root}, []domain.Message{boot}, nil))
}

// gate holds every SessionSnapshot inside its transaction (the store's
// mutex and its connection held) until the test lets it go: entered says a
// snapshot is held, a send on release lets one go.
type gate struct {
	entered chan struct{}
	release chan struct{}
}

func holdSnapshots(s *sqlite.Store) *gate {
	g := &gate{entered: make(chan struct{}), release: make(chan struct{})}
	s.BetweenSnapshotReads(func() <-chan struct{} {
		g.entered <- struct{}{}
		<-g.release
		return nil
	})
	return g
}

// heldSnapshot starts a SessionSnapshot in its own goroutine; its error
// arrives on the channel once it returns.
func heldSnapshot(s *sqlite.Store) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := domain.SessionSnapshotOf(context.Background(), s, domain.SnapshotQuery{SessionIDs: []string{"s1"}, Ledger: true})
		done <- err
	}()
	return done
}

func async(f func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	return done
}

func recvT[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(hangGuard):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func sendT(t *testing.T, ch chan<- struct{}, what string) {
	t.Helper()
	select {
	case ch <- struct{}{}:
	case <-time.After(hangGuard):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// until spins (yielding) until cond holds, failing past the hang guard.
func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	guard := time.After(hangGuard)
	for !cond() {
		select {
		case <-guard:
			t.Fatalf("timed out waiting for %s", what)
		default:
			goruntime.Gosched()
		}
	}
}

func methodOf(t *testing.T, c sqlite.Contention, name string) sqlite.MethodCalls {
	t.Helper()
	for _, m := range c.Methods {
		if m.Method == name {
			return m
		}
	}
	t.Fatalf("no calls of %s in %+v", name, c.Methods)
	return sqlite.MethodCalls{}
}

// A reader that holds the store's mutex while a commit waits: the
// snapshot names the reader as the holder, since when, and one waiter; once
// both are done, the commit's wait for the mutex is what the clock moved
// while it waited, the reader's work is what it moved while it held, and
// the commit's wait is a long one naming the reader and how long it had
// held when the commit began to wait. Contention answered all along while
// the mutex was held.
func TestContentionNamesTheHolderAndTheWaiters(t *testing.T) {
	ctx := context.Background()
	s, clock := timedStore(t, sqlite.WithLongWait(250*time.Millisecond))
	c, ok, err := s.ClaimAgent(ctx, "a1", "n1", time.Minute, at0)
	require.NoError(t, err)
	require.True(t, ok)
	g := holdSnapshots(s)

	read := heldSnapshot(s)
	recvT(t, g.entered, "the snapshot holding the store")
	// Contention does not wait on the mutex: read in its own goroutine while
	// the snapshot holds it (blocked in the hook), it answers before the
	// hang guard
	held := recvT(t, async2(s.Contention), "Contention while the mutex is held")
	require.NotNil(t, held.Holder, "the snapshot holds the mutex")
	assert.Equal(t, "SessionSnapshot", held.Holder.Method)
	assert.Equal(t, at0, held.Holder.Since)
	assert.Zero(t, held.Holder.Held, "the clock has not moved since it took the mutex")
	assert.Zero(t, held.Waiters)

	clock.Advance(100 * time.Millisecond)
	commit := async(func() error {
		return s.CommitStep(ctx, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{
			Recorded: []byte(`[{"type":"message","role":"assistant","content":"hi"}]`), Consumed: []int64{c.Due[0].Seq}, Status: domain.AgentRunning,
		}}, at0)
	})
	until(t, "the commit waiting on the mutex", func() bool { return s.Contention().Waiters == 1 })
	snap := s.Contention()
	assert.Equal(t, 1, snap.Waiters)
	assert.Equal(t, "SessionSnapshot", snap.Holder.Method, "still the holder")
	assert.Equal(t, 100*time.Millisecond, snap.Holder.Held, "how long it has held, by the store's clock")

	clock.Advance(300 * time.Millisecond)
	sendT(t, g.release, "the snapshot to let go")
	require.NoError(t, recvT(t, read, "the snapshot"))
	require.NoError(t, recvT(t, commit, "the commit"))

	after := s.Contention()
	assert.Nil(t, after.Holder, "free")
	assert.Zero(t, after.Waiters)
	assert.True(t, after.Timed)
	cs := methodOf(t, after, "CommitStep")
	assert.EqualValues(t, 1, cs.Calls)
	assert.Equal(t, 300*time.Millisecond, cs.MutexWait)
	assert.Equal(t, 300*time.Millisecond, cs.MaxMutexWait)
	assert.Zero(t, cs.ConnWait)
	assert.Zero(t, cs.Work, "the clock did not move while the commit held")
	ss := methodOf(t, after, "SessionSnapshot")
	assert.EqualValues(t, 1, ss.Calls)
	assert.Zero(t, ss.MutexWait)
	assert.Equal(t, 400*time.Millisecond, ss.Work, "from its begin to its release")
	assert.Equal(t, 400*time.Millisecond, ss.MaxWork)
	assert.EqualValues(t, 1, methodOf(t, after, "ClaimAgent").Calls)
	assert.EqualValues(t, 1, methodOf(t, after, "CreateSession").Calls)

	assert.Equal(t, []sqlite.LongWait{{Seq: 1, Method: "CommitStep", At: at0.Add(100 * time.Millisecond), Waited: 300 * time.Millisecond,
		Holder: "SessionSnapshot", Held: 100 * time.Millisecond}}, s.LongWaitsAfter(0))
	assert.Empty(t, s.LongWaitsAfter(1), "none since the last one read")
}

func async2[T any](f func() T) <-chan T {
	done := make(chan T, 1)
	go func() { done <- f() }()
	return done
}

// A call that waits for the connection (a module's transaction holds it on
// the shared handle) while it holds the mutex: its three durations are the
// wait for the mutex, the wait for the connection and the work, and they add
// up to its whole span; the pool's statistics are carried beside them.
func TestTheThreeDurationsAddUpAndThePoolIsCarried(t *testing.T) {
	ctx := context.Background()
	s, clock := timedStore(t)
	g := holdSnapshots(s)
	module, err := s.DB().BeginTx(ctx, nil)
	require.NoError(t, err)

	start := clock.Now()
	read := heldSnapshot(s)
	until(t, "the snapshot waiting for the connection", func() bool { return s.Contention().Pool.WaitCount == 1 })
	c := s.Contention()
	require.NotNil(t, c.Holder)
	assert.Equal(t, "SessionSnapshot", c.Holder.Method, "it holds the mutex while it waits for the connection")
	clock.Advance(40 * time.Millisecond)
	require.NoError(t, module.Rollback())
	recvT(t, g.entered, "the snapshot holding the store")
	clock.Advance(60 * time.Millisecond)
	sendT(t, g.release, "the snapshot to let go")
	require.NoError(t, recvT(t, read, "the snapshot"))
	span := clock.Now().Sub(start)

	after := s.Contention()
	ss := methodOf(t, after, "SessionSnapshot")
	assert.Zero(t, ss.MutexWait)
	assert.Equal(t, 40*time.Millisecond, ss.ConnWait)
	assert.Equal(t, 40*time.Millisecond, ss.MaxConnWait)
	assert.Equal(t, 60*time.Millisecond, ss.Work)
	assert.Equal(t, span, ss.MutexWait+ss.ConnWait+ss.Work, "the three add up to the call's span")
	assert.EqualValues(t, 1, after.Pool.WaitCount)
	assert.Positive(t, after.Pool.WaitDuration, "database/sql's own measure of the wait")
	assert.Equal(t, 1, after.Pool.MaxOpenConnections)
	assert.Equal(t, 1, after.Pool.OpenConnections)
	assert.Zero(t, after.Pool.InUse)
	assert.Equal(t, 1, after.Pool.Idle)
}

// waitBehind makes call wait d on the mutex behind a held snapshot.
func waitBehind(t *testing.T, s *sqlite.Store, clock *memory.Clock, g *gate, d time.Duration, call func() error) {
	t.Helper()
	read := heldSnapshot(s)
	recvT(t, g.entered, "the snapshot holding the store")
	done := async(call)
	until(t, "the call waiting on the mutex", func() bool { return s.Contention().Waiters == 1 })
	clock.Advance(d)
	sendT(t, g.release, "the snapshot to let go")
	require.NoError(t, recvT(t, read, "the snapshot"))
	require.NoError(t, recvT(t, done, "the call"))
}

// Per method the sums and the maxima; a wait at the floor is kept as a long
// one, below it is not; each long one has its sequence number, so a reader
// takes the ones after the last it read.
func TestTheMaximaAndTheLongWaitFloor(t *testing.T) {
	ctx := context.Background()
	s, clock := timedStore(t, sqlite.WithLongWait(250*time.Millisecond))
	g := holdSnapshots(s)
	get := func() error { _, err := s.GetSession(ctx, "s1"); return err }
	waitBehind(t, s, clock, g, 300*time.Millisecond, get)
	waitBehind(t, s, clock, g, 250*time.Millisecond, get)
	waitBehind(t, s, clock, g, 249*time.Millisecond, get)

	c := s.Contention()
	gs := methodOf(t, c, "GetSession")
	assert.EqualValues(t, 3, gs.Calls)
	assert.Equal(t, 799*time.Millisecond, gs.MutexWait)
	assert.Equal(t, 300*time.Millisecond, gs.MaxMutexWait)
	ss := methodOf(t, c, "SessionSnapshot")
	assert.EqualValues(t, 3, ss.Calls)
	assert.Equal(t, 799*time.Millisecond, ss.Work)
	assert.Equal(t, 300*time.Millisecond, ss.MaxWork)
	assert.Equal(t, "CreateSession", c.Methods[0].Method, "sorted by method")

	long := s.LongWaitsAfter(0)
	require.Len(t, long, 2, "at the floor and above, not below")
	assert.Equal(t, []uint64{1, 2}, []uint64{long[0].Seq, long[1].Seq})
	assert.Equal(t, []time.Duration{300 * time.Millisecond, 250 * time.Millisecond}, []time.Duration{long[0].Waited, long[1].Waited})
	for _, w := range long {
		assert.Equal(t, "GetSession", w.Method)
		assert.Equal(t, "SessionSnapshot", w.Holder)
		assert.Zero(t, w.Held, "the holder had just taken the mutex")
	}
	after := s.LongWaitsAfter(1)
	require.Len(t, after, 1)
	assert.EqualValues(t, 2, after[0].Seq)

	// the floor moves live (the node's tunable): below the old one is kept now
	s.SetLongWait(100 * time.Millisecond)
	waitBehind(t, s, clock, g, 150*time.Millisecond, get)
	after = s.LongWaitsAfter(2)
	require.Len(t, after, 1)
	assert.Equal(t, 150*time.Millisecond, after[0].Waited)
}

// The long waits are a bounded list of the last ones; zero, or no floor,
// keeps none.
func TestTheLongWaitsAreBounded(t *testing.T) {
	ctx := context.Background()
	s, clock := timedStore(t, sqlite.WithLongWait(time.Millisecond))
	g := holdSnapshots(s)
	get := func() error { _, err := s.GetSession(ctx, "s1"); return err }
	for range sqlite.MaxLongWaits + 1 {
		waitBehind(t, s, clock, g, time.Millisecond, get)
	}
	long := s.LongWaitsAfter(0)
	require.Len(t, long, sqlite.MaxLongWaits)
	assert.EqualValues(t, 2, long[0].Seq, "the oldest went")
	assert.EqualValues(t, sqlite.MaxLongWaits+1, long[len(long)-1].Seq)

	none, clock := timedStore(t)
	g = holdSnapshots(none)
	waitBehind(t, none, clock, g, time.Second, func() error { _, err := none.GetSession(ctx, "s1"); return err })
	assert.Empty(t, none.LongWaitsAfter(0), "no floor: none kept")
	assert.Equal(t, time.Second, methodOf(t, none.Contention(), "GetSession").MutexWait, "measured all the same")
}

// Without a clock the store counts its calls and names its holder, and
// every duration is zero: it never falls back to the wall clock.
func TestWithoutAClockTheCountsAreRightAndTheDurationsZero(t *testing.T) {
	ctx := context.Background()
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"), sqlite.WithLongWait(time.Nanosecond))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	seedSession(t, s)
	g := holdSnapshots(s)
	read := heldSnapshot(s)
	recvT(t, g.entered, "the snapshot holding the store")
	held := s.Contention()
	require.NotNil(t, held.Holder)
	assert.Equal(t, "SessionSnapshot", held.Holder.Method)
	assert.True(t, held.Holder.Since.IsZero())
	assert.Zero(t, held.Holder.Held, "no clock, no duration")
	sendT(t, g.release, "the snapshot to let go")
	require.NoError(t, recvT(t, read, "the snapshot"))
	for range 3 {
		_, err := s.GetSession(ctx, "s1")
		require.NoError(t, err)
	}
	_, err = s.GetSession(ctx, "nope")
	require.Error(t, err)

	c := s.Contention()
	assert.False(t, c.Timed)
	assert.Nil(t, c.Holder)
	gs := methodOf(t, c, "GetSession")
	assert.EqualValues(t, 4, gs.Calls, "a call that failed counts too")
	for _, m := range c.Methods {
		assert.Zero(t, m.MutexWait+m.ConnWait+m.Work+m.MaxMutexWait+m.MaxConnWait+m.MaxWork, m.Method)
	}
	assert.Empty(t, s.LongWaitsAfter(0))
	assert.Equal(t, 1, c.Pool.MaxOpenConnections, "the pool's statistics are carried")
}
