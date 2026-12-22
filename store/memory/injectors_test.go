package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The memory store's own fault injectors and watches (FailNext,
// FailNextAfterApply, DropWorkNotices, BetweenSnapshotReads, the watch's
// buffer): the surface the runtime's fault tests stand on, held here since
// no contract case can reach it. The mutation triage of 2026-11-15
// (docs/2026-11-15-report-mutation-triage-kernel-c.md) found each of these
// lines running under tests that asserted nothing it did.

var injectorT0 = time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)

// oneRoot is a running session of one root, booted and not claimed.
func oneRoot(t *testing.T, s *CoordinationStore, id string) domain.Agent {
	t.Helper()
	ses := domain.Session{ID: id, Definition: domain.Definition{App: "care", Release: "1.0.0", Params: json.RawMessage(`{}`)},
		Status: domain.SessionRunning, CreatedAt: injectorT0}
	root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "care:one:1", Status: domain.AgentInitializing, State: json.RawMessage(`{}`),
		MaxLifetimeAt: injectorT0.Add(time.Hour), CreatedAt: injectorT0}
	boot := domain.Message{ID: id + "-boot", SessionID: id, ToAgent: root.ID, Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: injectorT0, CreatedAt: injectorT0}
	require.NoError(t, s.CreateSession(context.Background(), ses, []domain.Agent{root}, []domain.Message{boot}, nil))
	return root
}

func TestFailNextRefusesEnsureRootInstanceAndTheNextCallWorks(t *testing.T) {
	ctx := context.Background()
	s := NewCoordinationStore()
	oneRoot(t, s, "s1")
	inst := domain.RootInstance{Definition: "assist",
		Agent: domain.Agent{ID: "i1", SessionID: "s1", DefinitionURN: "care:assist:1", InstanceKey: "k", Status: domain.AgentInitializing, State: json.RawMessage(`{}`),
			MaxLifetimeAt: injectorT0.Add(time.Hour), CreatedAt: injectorT0},
		Boot: domain.Message{ID: "i1-boot", SessionID: "s1", ToAgent: "i1", Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: injectorT0, CreatedAt: injectorT0}}
	s.FailNext("EnsureRootInstance", nil)
	_, created, err := s.EnsureRootInstance(ctx, inst, injectorT0)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.False(t, created)
	_, err = s.GetAgent(ctx, "i1")
	assert.True(t, domain.HasCode(err, "not_found.agent"), "the refused call wrote nothing: %v", err)
	_, created, err = s.EnsureRootInstance(ctx, inst, injectorT0)
	require.NoError(t, err)
	assert.True(t, created)
}

func TestReleaseLeaseHonoursFailNextAndFailNextAfterApply(t *testing.T) {
	ctx := context.Background()
	s := NewCoordinationStore()
	root := oneRoot(t, s, "s1")
	c, ok, err := s.ClaimAgent(ctx, root.ID, "node-a", time.Minute, injectorT0)
	require.NoError(t, err)
	require.True(t, ok)

	s.FailNext("ReleaseLease", nil)
	require.Error(t, s.ReleaseLease(ctx, root.ID, c.Agent.Epoch))
	got, err := s.GetAgent(ctx, root.ID)
	require.NoError(t, err)
	assert.Equal(t, "node-a", got.LeaseHolder, "a refused release changed nothing")

	s.FailNextAfterApply("ReleaseLease", nil)
	require.Error(t, s.ReleaseLease(ctx, root.ID, c.Agent.Epoch), "the reply is lost")
	got, err = s.GetAgent(ctx, root.ID)
	require.NoError(t, err)
	assert.Empty(t, got.LeaseHolder, "but the release was applied")
}

func TestClaimsHonourFailNextAndFailNextAfterApply(t *testing.T) {
	ctx := context.Background()
	s := NewCoordinationStore()
	root := oneRoot(t, s, "s1")

	s.FailNext("ClaimAgent", nil)
	c, ok, err := s.ClaimAgent(ctx, root.ID, "node-a", time.Minute, injectorT0)
	require.Error(t, err)
	assert.False(t, ok)
	assert.Empty(t, c.Agent.ID)
	got, err := s.GetAgent(ctx, root.ID)
	require.NoError(t, err)
	assert.Zero(t, got.Epoch, "a refused claim claimed nothing")

	s.FailNextAfterApply("ClaimAgent", nil)
	c, ok, err = s.ClaimAgent(ctx, root.ID, "node-a", time.Minute, injectorT0)
	require.Error(t, err)
	assert.False(t, ok, "the winner is not told")
	assert.Empty(t, c.Agent.ID)
	assert.Empty(t, c.Due)
	got, err = s.GetAgent(ctx, root.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, got.Epoch, "the claim was applied")
	require.NoError(t, s.ReleaseLease(ctx, root.ID, 1))

	s.FailNext("ClaimDue", nil)
	out, err := s.ClaimDue(ctx, "node-a", time.Minute, 0, injectorT0)
	require.Error(t, err)
	assert.Empty(t, out)
	got, err = s.GetAgent(ctx, root.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, got.Epoch, "a refused poll claimed nothing")

	s.FailNextAfterApply("ClaimDue", nil)
	out, err = s.ClaimDue(ctx, "node-a", time.Minute, 0, injectorT0)
	require.Error(t, err)
	assert.Nil(t, out, "the claims are not handed back")
	got, err = s.GetAgent(ctx, root.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 2, got.Epoch, "but they were applied")
	assert.Equal(t, "node-a", got.LeaseHolder)
}

func TestRenewLeasesAfterApplyKeepsNothingToTellButRenews(t *testing.T) {
	ctx := context.Background()
	s := NewCoordinationStore()
	root := oneRoot(t, s, "s1")
	_, ok, err := s.ClaimAgent(ctx, root.ID, "node-a", time.Minute, injectorT0)
	require.NoError(t, err)
	require.True(t, ok)
	later := injectorT0.Add(30 * time.Second)
	s.FailNextAfterApply("RenewLeases", nil)
	kept, err := s.RenewLeases(ctx, "node-a", []string{root.ID}, time.Minute, later)
	require.Error(t, err)
	assert.Nil(t, kept, "a lost reply names nothing renewed")
	got, err := s.GetAgent(ctx, root.ID)
	require.NoError(t, err)
	require.NotNil(t, got.LeaseExpiresAt)
	assert.True(t, got.LeaseExpiresAt.Equal(later.Add(time.Minute)), "the renewal was applied: %v", got.LeaseExpiresAt)
}

func TestSnapshotAndEvictWatchHonourFailNext(t *testing.T) {
	ctx := context.Background()
	s := NewCoordinationStore()
	oneRoot(t, s, "s1")
	s.FailNext("SessionSnapshot", nil)
	_, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{"s1"}})
	require.Error(t, err)
	_, err = domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{"s1"}})
	require.NoError(t, err, "the fault is spent")

	s.FailNext("WatchEvict", nil)
	_, err = s.WatchEvict(ctx)
	require.Error(t, err)
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := s.WatchEvict(wctx)
	require.NoError(t, err)
	assert.NotNil(t, ch)
}

// BetweenSnapshotReads sets a hook the snapshot runs once, after its read of
// the ledger and before the rest.
func TestBetweenSnapshotReadsRunsOncePerSnapshot(t *testing.T) {
	ctx := context.Background()
	s := NewCoordinationStore()
	oneRoot(t, s, "s1")
	calls := 0
	done := make(chan struct{})
	close(done)
	s.BetweenSnapshotReads(func() <-chan struct{} { calls++; return done })
	_, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{"s1"}, Ledger: true, Steps: true})
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
	_, err = domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{"s1"}})
	require.NoError(t, err)
	assert.Equal(t, 2, calls, "once for each snapshot")
}

// drained is what a watch holds now, without waiting: a notice is sent
// inside the call that raises it, so one that is coming is already there.
func drained[T any](ch <-chan T) []T {
	var out []T
	for {
		select {
		case v, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, v)
		default:
			return out
		}
	}
}

func TestDropWorkNoticesLosesTheNextNAndThenNoMore(t *testing.T) {
	ctx := context.Background()
	s := NewCoordinationStore()
	root := oneRoot(t, s, "s1")
	other := oneRoot(t, s, "s2")
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := s.WatchWork(wctx)
	require.NoError(t, err)
	post := func(to domain.Agent, id string) {
		t.Helper()
		_, _, err := s.InsertMessage(ctx, domain.Message{ID: id, SessionID: to.SessionID, ToAgent: to.ID, Kind: domain.KindUserMsg, Payload: json.RawMessage(`{}`), DeliverAt: injectorT0, CreatedAt: injectorT0}, injectorT0)
		require.NoError(t, err)
	}
	drained(ch) // the boots' notices

	s.DropWorkNotices(1)
	post(root, "a")
	post(other, "b")
	got := drained(ch)
	require.Len(t, got, 1, "the first notice is lost, the second is not")
	assert.Equal(t, other.ID, got[0].AgentID)

	s.DropWorkNotices(-1)
	post(root, "c")
	post(other, "d")
	assert.Empty(t, drained(ch), "every notice is lost until told otherwise")
	s.DropWorkNotices(0)
	post(root, "e")
	assert.Len(t, drained(ch), 1)
}

// A watch under more notices than the old buffer (256) loses none for a
// distinct actor: the notices wait in the watch, a set keyed by actor and
// hint, and arrive in the order raised (K-57; the contract's scenarios say
// the same on every store).
func TestAWatchUnderMoreNoticesThanTheOldBufferLosesNoneForADistinctActor(t *testing.T) {
	ctx := context.Background()
	s := NewCoordinationStore()
	const actors = 300
	var roots []domain.Agent
	for i := 0; i < actors; i++ {
		roots = append(roots, oneRoot(t, s, fmt.Sprintf("s%d", i)))
	}
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := s.WatchWork(wctx)
	require.NoError(t, err)
	for i, r := range roots {
		_, _, err := s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("m-%d", i), SessionID: r.SessionID, ToAgent: r.ID, Kind: domain.KindUserMsg, Payload: json.RawMessage(`{}`), DeliverAt: injectorT0, CreatedAt: injectorT0}, injectorT0)
		require.NoError(t, err)
	}
	for i, r := range roots {
		select {
		case n := <-ch:
			assert.Equal(t, r.ID, n.AgentID, "notice %d, in the order raised", i)
		case <-time.After(10 * time.Second):
			require.Failf(t, "timeout", "notice %d of %d never came", i, actors)
		}
	}
}
