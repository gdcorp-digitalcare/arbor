package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The failure-mode scenarios: what a caller can rely on when part of the
// system fails. The memory store injects these faults on demand
// (FailNext, FailCommitWhen, DropWorkNotices, BlockNext); here each is reached the
// way every implementation can be driven to it, and the scenario asserts
// the guarantee the node's handling of the fault leans on.

// A renewal that did not happen (the call failed, the node stalled) lets
// the lease lapse at its TTL; another node takes the agent. The old
// holder learns it from the renewal, which no longer reports the agent,
// and the epoch fence turns away anything it still tries: its commit
// writes nothing, its release takes nothing.
func testLostLease(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	cA, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cA.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[{"a":1}]`), Consumed: []int64{seq}}}, T0()))

	// node-a's renewal fails (a cancelled call stands in for any failure
	// that never reached the store): the lease is not extended.
	dead, cancel := context.WithCancel(ctx)
	cancel()
	_, err = s.RenewLeases(dead, nodeA, []string{one.ID}, ttl, T0().Add(ttl/3))
	require.Error(t, err)
	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, T0().Add(ttl), *a.LeaseExpiresAt, "a failed renewal extends nothing")

	_, ok, err = s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0().Add(ttl-time.Second))
	require.NoError(t, err)
	assert.False(t, ok, "the lease is live until its TTL")
	evict := watchEvict(t, s)
	cB, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0().Add(ttl))
	require.NoError(t, err)
	require.True(t, ok, "a lapsed lease is taken")
	assert.Equal(t, cA.Agent.Epoch+1, cB.Agent.Epoch)
	n := collect(t, evict, 1)
	assert.Equal(t, domain.EvictNotice{AgentID: one.ID, NewEpoch: cB.Agent.Epoch}, n[0], "the old holder is told (best effort)")

	renewed, err := s.RenewLeases(ctx, nodeA, []string{one.ID}, ttl, T0().Add(ttl+time.Second))
	require.NoError(t, err)
	assert.Empty(t, renewed, "the renewal reports the lease lost: the agent is missing from what renewed")
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cA.Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{Recorded: raw(`[{"a":2}]`), State: raw(`{"late":true}`), Done: true}}, T0().Add(ttl+time.Second))
	assert.True(t, domain.HasCode(err, domain.CodeStaleEpoch), "the old holder's commit is fenced: %v", err)
	assert.True(t, domain.HasCode(s.ReleaseLease(ctx, one.ID, cA.Agent.Epoch), domain.CodeStaleEpoch))

	steps, err := s.LoadSteps(ctx, one.ID, cA.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 1, "the fenced step wrote nothing")
	a, err = s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(a.State))
	assert.Equal(t, nodeB, a.LeaseHolder, "the new holder's lease is untouched")
	assert.Equal(t, T0().Add(2*ttl), *a.LeaseExpiresAt)
	require.Len(t, cB.Resume, 1, "the new holder resumes the old holder's committed step")
}

// A renewal whose context ends while the call waits (a connection that never
// answers, ended by the caller's deadline) is refused as unavailable, and
// retryable, and extends nothing; a renewal after it extends the lease as
// usual. The node's renewal runs under a deadline of its own and leans on
// this: a renewal that hangs is a failed renewal. The memory store injects
// the wait (BlockNext); any store reaches the refusal by a context whose
// deadline has already passed.
func testARenewalPastItsDeadline(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	_, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	_, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)

	at := T0().Add(ttl / 3)
	if b, injects := s.(interface{ BlockNext(string) <-chan struct{} }); injects {
		waiting := b.BlockNext("RenewLeases")
		call, cancel := context.WithCancel(ctx)
		errc := make(chan error, 1)
		go func() {
			_, err := s.RenewLeases(call, nodeA, []string{one.ID}, ttl, at)
			errc <- err
		}()
		select {
		case <-waiting:
		case <-time.After(10 * time.Second):
			cancel()
			require.FailNow(t, "the renewal never waited")
		}
		cancel() // the caller's deadline
		select {
		case err = <-errc:
		case <-time.After(10 * time.Second):
			require.FailNow(t, "the renewal never returned once its context ended")
		}
	} else {
		past, cancel := context.WithDeadline(ctx, time.Unix(0, 0))
		_, err = s.RenewLeases(past, nodeA, []string{one.ID}, ttl, at)
		cancel()
	}
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, T0().Add(ttl), *a.LeaseExpiresAt, "a renewal past its deadline extends nothing")

	kept, err := s.RenewLeases(ctx, nodeA, []string{one.ID}, ttl, at)
	require.NoError(t, err)
	assert.Equal(t, []string{one.ID}, kept)
	a, err = s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, at.Add(ttl), *a.LeaseExpiresAt, "the next renewal extends the lease")
}

// A work notice is best effort: one raised while nobody listened, or
// dropped on the way, is gone. The poll (ClaimDue) finds the work anyway:
// a due message with no notice, and a message that falls due later (no
// notice is ever raised at its due time) once it is due.
func testPollWithoutNotice(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())

	// Nobody is listening when the message lands.
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	later, _, err := s.InsertMessage(ctx, userMsg(f, two, "later", T0().Add(time.Minute)), T0())
	require.NoError(t, err)
	work := watchWork(t, s)

	claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, T0().Add(time.Second))
	require.NoError(t, err)
	require.Len(t, claims, 1, "the poll finds the due message nobody was told of")
	assert.Equal(t, one.ID, claims[0].Agent.ID)
	assert.Equal(t, []int64{seq}, seqs(claims[0].Due))
	assertQuiet(t, s, work)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: claims[0].Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}, Done: true}}, T0().Add(time.Second)))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, claims[0].Agent.Epoch))
	work = watchWork(t, s) // the final commit's own notices are not the point

	claims, err = s.ClaimDue(ctx, nodeA, ttl, 10, T0().Add(time.Minute-time.Second))
	require.NoError(t, err)
	assert.Empty(t, claims, "not due yet")
	claims, err = s.ClaimDue(ctx, nodeA, ttl, 10, T0().Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, claims, 1, "the poll finds it at its due time; no notice is raised then")
	assert.Equal(t, two.ID, claims[0].Agent.ID)
	assert.Equal(t, []int64{later}, seqs(claims[0].Due))
	assertQuiet(t, s, work)
}

// A checkpoint the store refused (a commit failing on the Nth step; a
// cancelled call stands in for any failure that never reached the store)
// leaves exactly the steps before it. The next claim resumes from the
// last committed step: Resume holds steps 1..N-1, the batch step 1
// consumed stays processed, the crash counts toward failed_turns, and the
// new epoch starts at step 1.
func testRefusedCheckpoint(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	cA, _, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	step := func(n int, state string) domain.StepCommit {
		c := domain.StepCommit{AgentID: one.ID, Epoch: cA.Agent.Epoch, Step: n, Node: nodeA, Out: domain.Step{Recorded: raw(`[{"step":` + string(rune('0'+n)) + `}]`), State: raw(state)}}
		if n == 1 {
			c.Out.Consumed = []int64{seq}
		}
		return c
	}
	require.NoError(t, s.CommitStep(ctx, step(1, `{"n":1}`), T0()))
	require.NoError(t, s.CommitStep(ctx, step(2, `{"n":2}`), T0()))
	dead, cancel := context.WithCancel(ctx)
	cancel()
	require.Error(t, s.CommitStep(dead, step(3, `{"n":3}`), T0()), "the third checkpoint is refused")

	steps, err := s.LoadSteps(ctx, one.ID, cA.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 2, "the refused step left nothing")
	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"n":2}`, string(a.State), "the state is the last committed step's")
	failed := a.FailedTurns

	// The crash path: the holder hands the lease back; the next claim resumes.
	require.NoError(t, s.ReleaseLease(ctx, one.ID, cA.Agent.Epoch))
	claims, err := s.ClaimDue(ctx, nodeB, ttl, 10, T0().Add(time.Second))
	require.NoError(t, err)
	require.Len(t, claims, 1, "an unfinished turn is due work with an empty inbox")
	cB := claims[0]
	require.Len(t, cB.Resume, 2, "Resume is steps 1..N-1")
	assert.JSONEq(t, `[{"step":2}]`, string(cB.Resume[1].Entries))
	assert.Empty(t, cB.Due, "the batch step 1 consumed stays processed")
	assert.Equal(t, failed+1, cB.Agent.FailedTurns, "the crash counts toward lifetime.maxRetries")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cB.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[{"step":3}]`), State: raw(`{"n":3}`), Done: true}}, T0().Add(time.Second)), "the new epoch redoes the lost step as its step 1")
}

// A call the store applied whose reply the caller never got (the commit
// reached the database, the connection dropped before its answer): the
// memory store injects it (FailCommitAfterApply, FailNextAfterApply); any
// store reaches it by a call whose reply is dropped. What stood is the
// store's: a commit that applied is on the ledger once, and the same
// commit again is refused (a conflict), never applied twice; a claim that
// applied is the node's lease at the next epoch, which no other node takes
// before its TTL and the node's own next claim takes over.
func testAppliedButTheReplyLost(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)

	claimFaults, injects := s.(interface{ FailNextAfterApply(string, error) })
	if injects {
		claimFaults.FailNextAfterApply("ClaimAgent", nil)
		_, _, err = s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
		require.Error(t, err, "the claim's reply is lost")
	} else {
		_, _, err = s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0()) // its reply dropped
		require.NoError(t, err)
	}
	a, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, nodeA, a.LeaseHolder, "the claim stood")
	assert.EqualValues(t, one.Epoch+1, a.Epoch)
	claims, err := s.ClaimDue(ctx, nodeB, ttl, 10, T0().Add(ttl-time.Second))
	require.NoError(t, err)
	for _, c := range claims {
		assert.NotEqual(t, one.ID, c.Agent.ID, "no other node takes the lease before its TTL")
	}
	_, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0().Add(ttl-time.Second))
	require.NoError(t, err)
	assert.False(t, ok, "nor claims it")
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(time.Second))
	require.NoError(t, err)
	require.True(t, ok, "the node's own claim takes its lease over")
	assert.EqualValues(t, one.Epoch+2, c.Agent.Epoch)

	commit := domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"a":1}]`), Consumed: []int64{seq}, State: raw(`{"n":1}`), Done: true}}
	if ff, ok := s.(interface{ FailCommitAfterApply(error) }); ok {
		ff.FailCommitAfterApply(nil)
		require.Error(t, s.CommitStep(ctx, commit, T0().Add(time.Second)), "the commit's reply is lost")
	} else {
		require.NoError(t, s.CommitStep(ctx, commit, T0().Add(time.Second)))
	}
	steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 1, "the commit stood")
	assert.True(t, steps[0].Final)
	a, err = s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"n":1}`, string(a.State))
	due, err := s.PeekDue(ctx, one.ID, T0().Add(time.Second))
	require.NoError(t, err)
	assert.Empty(t, due, "its message is consumed")

	err = s.CommitStep(ctx, commit, T0().Add(2*time.Second))
	assert.True(t, domain.HasCode(err, "conflict"), "the same commit again is refused: %v", err)
	steps, err = s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	assert.Len(t, steps, 1, "and applied once")
}

// watchDropper is a store a test can drop its watches' listener on: the
// memory store's DropWatches, and the Postgres store's in its own tests
// (the listener's backend terminated). A store whose watch is in process
// (SQLite) has no listener to lose; on it, and on a store reached through
// its interface alone, the scenario ends the first watch by its context,
// so only the second half (a new watch works) is that store's to show.
type watchDropper interface {
	DropWatches()
}

// A watch whose listener is lost (its connection dropped under a live
// caller) ends: its channel closes though the caller's context is live,
// as a cancelled watch's does. A watch opened afterwards hears work and
// evict notices as usual. The node leans on both: a closed channel with
// its context live means the listener went, and a new watch brings the
// notices back.
func testLostWatch(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	first, cancel := context.WithCancel(ctx)
	defer cancel()
	work, err := s.WatchWork(first)
	require.NoError(t, err)
	evict, err := s.WatchEvict(first)
	require.NoError(t, err)
	if d, ok := s.(watchDropper); ok {
		d.DropWatches()
	} else {
		cancel()
	}
	assertClosed(t, work, "the work watch")
	assertClosed(t, evict, "the evict watch")

	work = watchWork(t, s)
	evict = watchEvict(t, s)
	f := createForest(t, s, s1ID)
	assert.Equal(t, map[string]bool{f.one.ID: true, f.two.ID: true}, agentIDs(collect(t, work, 2)), "a new watch hears the boots' notices")
	one := bootAgent(t, s, f.one, T0())
	cA, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	cB, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0().Add(ttl))
	require.NoError(t, err)
	require.True(t, ok, "a lapsed lease is taken")
	assert.Greater(t, cB.Agent.Epoch, cA.Agent.Epoch)
	assert.Equal(t, domain.EvictNotice{AgentID: one.ID, NewEpoch: cB.Agent.Epoch}, collect(t, evict, 1)[0], "a new watch hears the evict notice")
}

// watchSilencer is a store whose open watches can be made deaf without
// closing them, as a half-open LISTEN connection is (K-64), and whose own
// ping tick ends the deaf ones: the memory store's SilenceWatches and
// PingWatches, the Postgres store's in its own tests (a connection behind a
// proxy gone silent, the store's ping trigger fired). A store with no
// listener to go silent ends the first watch by its context, so only the
// half every store shares (a watch opened afterwards works) is its own.
type watchSilencer interface {
	SilenceWatches()
	PingWatches()
}

// A watch whose connection went silent (open, hearing nothing, nobody
// told) is ended by the store's ping: its channel closes while the
// caller's context is live, as a lost listener's does, so the node's reopen
// brings the notices back. A watch that hears is not touched by the ping,
// and a notice raised after it is heard. Until the ping the deaf watch stays
// open (that is the defect: no loss is seen), and it heard nothing.
func testSilentWatch(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	deaf, cancel := context.WithCancel(ctx)
	defer cancel()
	deafWork, err := s.WatchWork(deaf)
	require.NoError(t, err)
	deafEvict, err := s.WatchEvict(deaf)
	require.NoError(t, err)
	sil, silent := s.(watchSilencer)
	if silent {
		sil.SilenceWatches()
	}
	work := watchWork(t, s)
	evict := watchEvict(t, s)

	f := createForest(t, s, s1ID)
	assert.Equal(t, map[string]bool{f.one.ID: true, f.two.ID: true}, agentIDs(collect(t, work, 2)), "a watch that hears is told the boots")
	if silent {
		select {
		case _, ok := <-deafWork:
			require.Failf(t, "silent", "the deaf work watch heard (open: %v)", ok)
		default:
		}
		select {
		case _, ok := <-deafEvict:
			require.Failf(t, "silent", "the deaf evict watch was ended or heard (open: %v)", ok)
		default:
		}
		sil.PingWatches()
	} else {
		cancel()
	}
	assertClosed(t, deafWork, "the deaf work watch")
	assertClosed(t, deafEvict, "the deaf evict watch")

	one := bootAgent(t, s, f.one, T0())
	cA, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	cB, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0().Add(ttl))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Greater(t, cB.Agent.Epoch, cA.Agent.Epoch)
	assert.Equal(t, domain.EvictNotice{AgentID: one.ID, NewEpoch: cB.Agent.Epoch}, collect(t, evict, 1)[0], "the watch that heard still hears after the ping")
}

// assertClosed drains ch until it closes, with a hang guard.
func assertClosed[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-timeout:
			require.Failf(t, "timeout", "%s never closed", what)
			return
		}
	}
}
