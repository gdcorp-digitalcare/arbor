package arbor_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/store/memory"
)

// closeWatch is the kernel's store as App.Run's shutdown sees it: the
// calls the node's loops and the module host's lifecycle pass make (the
// runtime's n.d.Coord calls, the owed lifecycle calls), counted once the
// stores' Close has run.
type closeWatch struct {
	domain.CoordinationStore
	mu     sync.Mutex
	closed bool
	after  map[string]int
}

func (s *closeWatch) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
}

func (s *closeWatch) call(op string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		s.after[op]++
	}
}

func (s *closeWatch) callsAfter() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]int{}
	for k, v := range s.after {
		out[k] = v
	}
	return out
}

func (s *closeWatch) WatchWork(ctx context.Context) (<-chan domain.WorkNotice, error) {
	s.call("WatchWork")
	return s.CoordinationStore.WatchWork(ctx)
}

func (s *closeWatch) WatchEvict(ctx context.Context) (<-chan domain.EvictNotice, error) {
	s.call("WatchEvict")
	return s.CoordinationStore.WatchEvict(ctx)
}

func (s *closeWatch) GetAgent(ctx context.Context, id string) (domain.Agent, error) {
	s.call("GetAgent")
	return s.CoordinationStore.GetAgent(ctx, id)
}

func (s *closeWatch) GetSession(ctx context.Context, id string) (domain.Session, error) {
	s.call("GetSession")
	return s.CoordinationStore.GetSession(ctx, id)
}

func (s *closeWatch) PeekDue(ctx context.Context, agentID string, now time.Time) ([]domain.Message, error) {
	s.call("PeekDue")
	return s.CoordinationStore.PeekDue(ctx, agentID, now)
}

func (s *closeWatch) ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	s.call("ClaimAgent")
	return s.CoordinationStore.ClaimAgent(ctx, agentID, node, ttl, now)
}

func (s *closeWatch) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	s.call("ClaimDue")
	return s.CoordinationStore.ClaimDue(ctx, node, ttl, limit, now)
}

func (s *closeWatch) RenewLeases(ctx context.Context, node string, ids []string, ttl time.Duration, now time.Time) ([]string, error) {
	s.call("RenewLeases")
	return s.CoordinationStore.RenewLeases(ctx, node, ids, ttl, now)
}

func (s *closeWatch) ReleaseLease(ctx context.Context, agentID string, epoch int64) error {
	s.call("ReleaseLease")
	return s.CoordinationStore.ReleaseLease(ctx, agentID, epoch)
}

func (s *closeWatch) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	s.call("CommitStep")
	return s.CoordinationStore.CommitStep(ctx, c, now)
}

func (s *closeWatch) Sweep(ctx context.Context, now time.Time) (domain.SweepResult, error) {
	s.call("Sweep")
	return s.CoordinationStore.Sweep(ctx, now)
}

func (s *closeWatch) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	s.call("StreamBacklog")
	return s.CoordinationStore.StreamBacklog(ctx, q)
}

func (s *closeWatch) MarkDelivered(ctx context.Context, bindingID string, pos int64, now time.Time) error {
	s.call("MarkDelivered")
	return s.CoordinationStore.MarkDelivered(ctx, bindingID, pos, now)
}

func (s *closeWatch) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	s.call("ActorLedger")
	return s.CoordinationStore.ActorLedger(ctx, sessionID, agentID, from, limit, backward)
}

func (s *closeWatch) OwedLifecycleCalls(ctx context.Context, sessionID string, limit int) ([]domain.LifecycleCall, error) {
	s.call("OwedLifecycleCalls")
	return s.CoordinationStore.OwedLifecycleCalls(ctx, sessionID, limit)
}

// The root's shutdown order (App.Run): the node is cancelled and waited
// for (within shutdownGrace, components.wait: lifecycle_test.go), and only
// then are the stores closed; once they are, nothing calls the kernel's
// store. A change that closes the stores before the node has stopped fails
// here: the close finds the node still running.
func TestRunClosesTheStoresOnlyAfterTheNodeStopped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	coord := &closeWatch{CoordinationStore: memory.NewCoordinationStore(), after: map[string]int{}}
	var a *arbor.App
	closes := 0
	nodeStoppedAtClose := true
	closing := func(context.Context) error {
		closes++
		select {
		case <-a.Node.Stopped():
		default:
			nodeStoppedAtClose = false
		}
		coord.close()
		return nil
	}
	cfg := arbor.Config{Ephemeral: "memory", DataDir: t.TempDir(), Listen: "127.0.0.1:0", Auth: "jwt", Secret: "s", NodeID: "n", Behavior: "echo"}
	a, err := arbor.New(ctx, cfg, arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), closing))
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	select {
	case <-a.Node.Ready():
	case <-time.After(20 * time.Second):
		t.Fatal("the node did not start")
	}
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return after the cancel")
	}

	assert.Equal(t, 1, closes, "the stores are closed once")
	assert.True(t, nodeStoppedAtClose, "the stores are closed only after the node has stopped, at every close")
	assert.Empty(t, coord.callsAfter(), "nothing calls the kernel's store once it is closed")
}

// stuckPoll is the kernel's store with a claim poll that does not return
// until released, its context ignored: a node that cannot stop.
type stuckPoll struct {
	domain.CoordinationStore
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (s *stuckPoll) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	s.once.Do(func() { close(s.entered) })
	<-s.release
	return s.CoordinationStore.ClaimDue(ctx, node, ttl, limit, now)
}

// graceWatch is the root's timers as the test sees them: each wait armed is
// told on armed, and fired says whether the test has fired them yet.
type graceWatch struct {
	*runtime.FakeTimers
	armed chan time.Duration
	fired atomic.Bool
}

func (g *graceWatch) After(d time.Duration) <-chan time.Time {
	ch := g.FakeTimers.After(d)
	g.armed <- d
	return ch
}

// The shutdown's grace (shutdownGrace, ten seconds, waited on the root's
// timers): a node that does not stop holds Run's close of the stores for
// the whole grace and not past it. The stores close only once the grace has
// run out, and Run then returns with the node still running.
func TestRunClosesTheStoresWhenTheGraceRunsOutAndNotBefore(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	coord := &stuckPoll{CoordinationStore: memory.NewCoordinationStore(), entered: make(chan struct{}), release: make(chan struct{})}
	defer close(coord.release)
	clock := memory.NewClock(time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC))
	timers := &graceWatch{FakeTimers: runtime.NewFakeTimers(clock), armed: make(chan time.Duration, 64)}
	var closes atomic.Int32
	closedBeforeGrace := false
	closing := func(context.Context) error {
		closes.Add(1)
		if !timers.fired.Load() {
			closedBeforeGrace = true
		}
		return nil
	}
	cfg := arbor.Config{Ephemeral: "memory", DataDir: t.TempDir(), Listen: "127.0.0.1:0", Auth: "jwt", Secret: "s", NodeID: "n", Behavior: "echo"}
	a, err := arbor.New(ctx, cfg, arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), closing), arbor.WithTimers(timers))
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	select {
	case <-coord.entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the node's poll did not start")
	}
	cancel()
	for {
		var d time.Duration
		select {
		case d = <-timers.armed:
		case <-time.After(20 * time.Second):
			t.Fatal("Run armed no grace after the cancel")
		}
		if d == 10*time.Second {
			break
		}
	}
	select {
	case <-a.Node.Stopped():
		t.Fatal("the node stopped though its poll is stuck")
	default:
	}
	assert.Zero(t, closes.Load(), "the stores are not closed while the grace runs")

	timers.fired.Store(true)
	clock.Advance(10 * time.Second)
	require.Positive(t, timers.Fire(), "the grace's timer is due")
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return once the grace ran out")
	}
	assert.EqualValues(t, 1, closes.Load(), "the stores are closed once, when the grace runs out")
	assert.False(t, closedBeforeGrace, "never before the grace has run out")
	select {
	case <-a.Node.Stopped():
		t.Fatal("the node stopped though its poll is stuck: the grace was not what Run waited out")
	default:
	}
}
