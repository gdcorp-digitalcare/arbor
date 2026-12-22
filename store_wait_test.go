package arbor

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
	"github.com/loaapp/arbor/telemetry"
)

const storeWaitGuard = 10 * time.Second

var waitT0 = time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)

// waitUntil spins (yielding) until cond holds, failing past the guard.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	guard := time.After(storeWaitGuard)
	for !cond() {
		select {
		case <-guard:
			t.Fatalf("timed out waiting for %s", what)
		default:
			goruntime.Gosched()
		}
	}
}

func errOf(f func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	return done
}

func recvErr(t *testing.T, ch <-chan error, what string) {
	t.Helper()
	select {
	case err := <-ch:
		require.NoError(t, err, what)
	case <-time.After(storeWaitGuard):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// waitedStore is a SQLite store measured by its own clock, with a session.
func waitedStore(t *testing.T, opts ...sqlite.Option) (*sqlite.Store, *memory.Clock) {
	t.Helper()
	clock := memory.NewClock(waitT0)
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"), append([]sqlite.Option{sqlite.WithClock(clock)}, opts...)...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	require.NoError(t, s.CreateSession(context.Background(), domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"},
		Status: domain.SessionRunning, CreatedAt: waitT0}, nil, nil, nil))
	return s, clock
}

// waitBehindAModule makes a ListAgents wait d for the store's mutex behind
// a GetSession that holds it while it waits for the one connection, which
// a resource module's transaction on the shared handle holds: what the
// node sees of a holder from outside the store.
func waitBehindAModule(t *testing.T, s *sqlite.Store, clock *memory.Clock, d time.Duration) {
	t.Helper()
	ctx := context.Background()
	module, err := s.DB().BeginTx(ctx, nil)
	require.NoError(t, err)
	waits := s.Contention().Pool.WaitCount
	holder := errOf(func() error { _, err := s.GetSession(ctx, "s1"); return err })
	waitUntil(t, "the holder waiting for the connection", func() bool { return s.Contention().Pool.WaitCount == waits+1 })
	waiter := errOf(func() error { _, err := s.ListAgents(ctx, "s1"); return err })
	waitUntil(t, "the waiter waiting for the mutex", func() bool { return s.Contention().Waiters == 1 })
	clock.Advance(d)
	require.NoError(t, module.Rollback())
	recvErr(t, holder, "the holder")
	recvErr(t, waiter, "the waiter")
}

// The node's reflection carries the SQLite store's queue when the root
// opened the store itself (with the node's clock) and when the store was
// handed in opened with a clock; not on a memory store, nor on a SQLite one
// with no clock to measure by.
func TestTheReflectionCarriesTheStoreWaitOfASQLiteNode(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	a, err := New(ctx, Config{Store: "sqlite:" + filepath.Join(dir, "arbor.db"), Ephemeral: "memory", DataDir: dir, Secret: "test"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Stores.Close(ctx) })
	_, err = a.Stores.Coord.FindSessions(ctx, domain.SessionFilter{Limit: 1})
	require.NoError(t, err)
	w := a.Node.Reflection().StoreWait
	require.NotNil(t, w, "the root opened the store with the node's clock")
	found := false
	for _, m := range w.Methods {
		found = found || (m.Method == "FindSessions" && m.Calls >= 1)
	}
	assert.True(t, found, "FindSessions among %+v", w.Methods)
	assert.Nil(t, w.Holder, "free between calls")

	mem, err := New(ctx, Config{InMemory: true, Secret: "test"})
	require.NoError(t, err)
	assert.Nil(t, mem.Node.Reflection().StoreWait, "a memory store keeps no such account")

	timed, _ := waitedStore(t)
	in, err := New(ctx, Config{Secret: "test"}, WithStores(timed, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil))
	require.NoError(t, err)
	assert.NotNil(t, in.Node.Reflection().StoreWait, "handed in with a clock")

	untimed, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = untimed.Close() })
	bare, err := New(ctx, Config{Secret: "test"}, WithStores(untimed, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil))
	require.NoError(t, err)
	assert.Nil(t, bare.Node.Reflection().StoreWait, "no clock, nothing measured")
}

// The reflection's account orders the methods by their total wait and
// keeps at most MaxStoreWaitMethods of them, in milliseconds.
func TestTheStoreWaitOrdersTheMethodsByTheirWait(t *testing.T) {
	s, clock := waitedStore(t)
	waitBehindAModule(t, s, clock, 300*time.Millisecond)
	w := storeWaitOf(s)()
	require.NotNil(t, w)
	require.GreaterOrEqual(t, len(w.Methods), 2)
	assert.Equal(t, "GetSession", w.Methods[0].Method, "300ms for the connection")
	assert.Equal(t, 300.0, w.Methods[0].ConnWaitMS)
	assert.Equal(t, 300.0, w.Methods[0].MaxConnWaitMS)
	assert.Equal(t, "ListAgents", w.Methods[1].Method, "300ms for the mutex")
	assert.Equal(t, 300.0, w.Methods[1].MutexWaitMS)
	assert.EqualValues(t, 1, w.PoolWaits)
	assert.Positive(t, w.PoolWaitMS)

	held := storeWaitFrom(sqlite.Contention{Timed: true, Holder: &sqlite.Holder{Method: "SessionSnapshot", Since: waitT0, Held: 1500 * time.Millisecond}})
	assert.Equal(t, &domain.NodeStoreHolder{Method: "SessionSnapshot", Since: waitT0, HeldMS: 1500}, held.Holder, "the store's own measure of the hold")

	many := sqlite.Contention{Timed: true}
	for _, m := range []string{"A", "B", "C", "D", "E", "F", "G", "H", "I", "J"} {
		many.Methods = append(many.Methods, sqlite.MethodCalls{Method: m, Calls: 1, MutexWait: time.Duration(len(many.Methods)) * time.Millisecond})
	}
	got := storeWaitFrom(many)
	require.Len(t, got.Methods, domain.MaxStoreWaitMethods)
	assert.Equal(t, "J", got.Methods[0].Method, "the longest wait first")
}

// A call that waited past the node's threshold is handed to the node once,
// with its method, its wait, the holder and how long that had held; one
// below the threshold is not; the threshold the node passes reaches the
// store at once (the tunable is live).
func TestALongStoreWaitPastTheThresholdReachesTheNode(t *testing.T) {
	s, clock := waitedStore(t, sqlite.WithLongWait(250*time.Millisecond))
	since := storeLongWaits(s)

	clock.Advance(50 * time.Millisecond)
	start := clock.Now()
	waitBehindAModule(t, s, clock, 300*time.Millisecond)
	assert.Equal(t, []domain.StoreLongWait{{Method: "ListAgents", At: start, Waited: 300 * time.Millisecond, Holder: "GetSession"}}, since(250*time.Millisecond))
	assert.Empty(t, since(250*time.Millisecond), "handed once")

	waitBehindAModule(t, s, clock, 200*time.Millisecond)
	assert.Empty(t, since(250*time.Millisecond), "below the threshold")

	assert.Empty(t, since(100*time.Millisecond), "a lower threshold counts from now on")
	waitBehindAModule(t, s, clock, 150*time.Millisecond)
	got := since(100 * time.Millisecond)
	require.Len(t, got, 1)
	assert.Equal(t, 150*time.Millisecond, got[0].Waited)
}

// The store's calls reach the metrics from its totals at every sample: the
// calls, their work, and their waits by phase, by method.
func TestTheStoreCallMetricsMove(t *testing.T) {
	ctx := context.Background()
	s, clock := waitedStore(t)
	tel, err := telemetry.New(ctx, telemetry.Config{ServiceName: "test", InMemory: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tel.Shutdown(ctx) })
	m := tel.Instruments().WithNode("n1")
	m.MeasureStoreCalls(storeCallTotals(s))
	require.NoError(t, m.Sample(ctx, waitT0))
	value := func(name string, attrs map[string]string) float64 {
		for _, w := range m.Window(waitT0.Add(-time.Second)) {
			ok := w.Name == name
			for k, v := range attrs {
				ok = ok && w.Attributes[k] == v
			}
			if ok {
				return w.Value
			}
		}
		return 0
	}
	assert.Equal(t, 1.0, value(telemetry.MetricStoreCalls, map[string]string{"store.method": "CreateSession"}))
	assert.Zero(t, value(telemetry.MetricStoreCalls, map[string]string{"store.method": "ListAgents"}))

	waitBehindAModule(t, s, clock, 300*time.Millisecond)
	require.NoError(t, m.Sample(ctx, waitT0.Add(time.Minute)))
	assert.Equal(t, 1.0, value(telemetry.MetricStoreCalls, map[string]string{"store.method": "ListAgents"}))
	assert.InDelta(t, 0.3, value(telemetry.MetricStoreCallWait, map[string]string{"store.method": "ListAgents", "store.phase": "mutex"}), 1e-9)
	assert.InDelta(t, 0.3, value(telemetry.MetricStoreCallWait, map[string]string{"store.method": "GetSession", "store.phase": "connection"}), 1e-9)
	assert.Zero(t, value(telemetry.MetricStoreCallTime, map[string]string{"store.method": "GetSession"}), "the clock did not move while it worked")
}
