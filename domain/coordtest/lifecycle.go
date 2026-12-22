package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The lifecycle calls the kernel owes the resource modules
// (domain.LifecycleCall): each of a session's ends writes one row per
// module its app uses in the same transaction as the end itself, the rows
// outlive the session, and an acknowledgment removes one, idempotently.

var lifecycleScenarios = map[string]func(*testing.T, SessionsStore){
	"LifecycleCallsAreOwedAtEachEnd":      testLifecycleCallsOwed,
	"LifecycleCallsOwedByEveryCloseWrite": testLifecycleCallsEveryClose,
	"LifecycleCallsAreAtomicWithTheEnd":   testLifecycleCallsAtomic,
	"AckLifecycleCallIsIdempotent":        testAckLifecycleCall,
	"DeferLifecycleCallGoesToTheBack":     testDeferLifecycleCallGoesToTheBack,
}

// usesParams are the params of a session whose app uses two modules.
const usesParams = `{"greeting":true,"uses":{"memory":{},"artifacts":{"kinds":{"scene":{}}}}}`

// usingForest is createForest for an app that uses the memory and
// artifacts modules, in partition ashfall, at revision 3.
func usingForest(t *testing.T, s domain.Sessions, sessionID string) forest {
	t.Helper()
	f := newForest(sessionID)
	f.session.Params = raw(usesParams)
	f.session.Partition = "ashfall"
	f.session.Revision = 3
	require.NoError(t, s.CreateSession(context.Background(), f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	return f
}

// owedCalls is OwedLifecycleCalls of one session ("" every one), whole.
func owedCalls(t *testing.T, s domain.Sessions, sessionID string) []domain.LifecycleCall {
	t.Helper()
	cs, err := s.OwedLifecycleCalls(context.Background(), sessionID, 0)
	require.NoError(t, err)
	return cs
}

// withoutIDs is cs with each id zeroed, after checking they increase.
func withoutIDs(t *testing.T, cs []domain.LifecycleCall) []domain.LifecycleCall {
	t.Helper()
	out := make([]domain.LifecycleCall, 0, len(cs))
	for i, c := range cs {
		require.NotZero(t, c.ID, "the store gives every owed call an id")
		if i > 0 {
			require.Greater(t, c.ID, cs[i-1].ID, "oldest first, by id")
		}
		c.ID = 0
		out = append(out, c)
	}
	return out
}

// owedFor is the rows a call owes session s (as usingForest made it), one
// per module, in name order.
func owedFor(sessionID, call string) []domain.LifecycleCall {
	return []domain.LifecycleCall{
		{Session: sessionID, App: "care", Partition: "ashfall", Revision: 3, Module: "artifacts", Call: call},
		{Session: sessionID, App: "care", Partition: "ashfall", Revision: 3, Module: "memory", Call: call},
	}
}

func idsOf(cs []domain.LifecycleCall) []int64 {
	out := make([]int64, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

// closeByCommit ends the session's two roots: two killed, one terminated
// and closed by its own final commit (the write that closes the session).
func closeByCommit(t *testing.T, s SessionsStore, f forest, now time.Time) {
	t.Helper()
	ctx := context.Background()
	_, err := s.KillSubtree(ctx, f.two.ID, now)
	require.NoError(t, err)
	_, err = s.TerminateSubtree(ctx, f.one.ID, now)
	require.NoError(t, err)
	assert.Empty(t, owedCalls(t, s, f.session.ID), "a session not yet closed owes nothing")
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, now))
	ses, err := s.GetSession(ctx, f.session.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, ses.Status)
}

// Each end owes one call per module the app uses, carrying the session as
// it was: the close (session_closed), a fork (session_forked on the fork,
// with its origin, position and actor renames), an archive and a purge
// (session_deleted, which supersedes the session's other owed calls). The
// purge's rows outlive the session. A session whose app uses no module
// owes nothing; an archive repeated with the same record owes nothing new.
func testLifecycleCallsOwed(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := usingForest(t, s, s1ID)
	plain := createForest(t, s, plainID)
	assert.Empty(t, owedCalls(t, s, ""), "creating owes nothing")

	closeByCommit(t, s, f, T0().Add(time.Minute))
	closed := owedCalls(t, s, s1ID)
	assert.Equal(t, owedFor(s1ID, domain.ModuleSessionClosed), withoutIDs(t, closed))

	// a fork of the closed session, at its last row: the fork owes forked;
	// its actors were closed at the fork point, so it is born closed and
	// owes the close too, after the fork's
	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	at := ledger[len(ledger)-1].Pos
	renames := map[string]string{f.one.ID: id("fone"), f.two.ID: id("ftwo")}
	fork, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: at, NewID: f1ID, AgentIDs: renames, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	forked := owedFor(f1ID, domain.ModuleSessionForked)
	for i := range forked {
		forked[i].From, forked[i].At, forked[i].Actors = s1ID, at, renames
	}
	assert.Equal(t, append(forked, owedFor(f1ID, domain.ModuleSessionClosed)...), withoutIDs(t, owedCalls(t, s, fork.ID)))
	assert.Equal(t, closed, owedCalls(t, s, s1ID), "the origin owes what it owed")

	// terminating the closed fork owes nothing more
	_, err = s.TerminateSession(ctx, f1ID, T0().Add(2*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, append(forked, owedFor(f1ID, domain.ModuleSessionClosed)...), withoutIDs(t, owedCalls(t, s, f1ID)))

	// archiving owes deleted, and the close it supersedes is owed no more
	rec := archiveOf(t, s, s1ID, "art_1", T0().Add(3*time.Hour))
	require.NoError(t, s.ArchiveSession(ctx, s1ID, rec))
	archived := owedCalls(t, s, s1ID)
	assert.Equal(t, owedFor(s1ID, domain.ModuleSessionDeleted), withoutIDs(t, archived))
	assert.Greater(t, archived[0].ID, closed[1].ID, "a new row is the newest")
	require.NoError(t, s.ArchiveSession(ctx, s1ID, rec), "the same archive again is a no-op")
	assert.Equal(t, archived, owedCalls(t, s, s1ID), "and owes nothing new")

	// the purge owes deleted again (once per module), and its rows outlive the session
	deleted, err := s.DeleteSession(ctx, s1ID)
	require.NoError(t, err)
	require.True(t, deleted)
	_, err = s.GetSession(ctx, s1ID)
	require.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	purged := owedCalls(t, s, s1ID)
	purgedCall := domain.LifecycleCall{Session: s1ID, App: purged[0].App, Partition: purged[0].Partition, Revision: purged[0].Revision, Call: domain.ModuleSessionPurged}
	assert.Equal(t, append(owedFor(s1ID, domain.ModuleSessionDeleted), purgedCall), withoutIDs(t, purged), "the purged session's calls are still owed, with all they need, and the purge-only call (for no module in particular) beside them")
	assert.Greater(t, purged[0].ID, archived[1].ID, "the purge's rows replace the archive's")
	again, err := s.DeleteSession(ctx, s1ID)
	require.NoError(t, err)
	assert.False(t, again)
	assert.Equal(t, purged, owedCalls(t, s, s1ID), "a purge of no session owes nothing")

	// a session whose app uses no module owes nothing at any end
	closeSession(t, s, plain.session.ID, T0().Add(time.Hour))
	_, err = s.DeleteSession(ctx, plain.session.ID)
	require.NoError(t, err)
	plainOwed := owedCalls(t, s, plain.session.ID)
	require.Len(t, plainOwed, 1, "only the purge-only call, which reaches modules whatever the app uses")
	assert.Equal(t, domain.ModuleSessionPurged, plainOwed[0].Call)
	assert.Empty(t, plainOwed[0].Module)

	// every session's, oldest first; a limit takes the oldest
	all := owedCalls(t, s, "")
	assert.Equal(t, append(append(owedCalls(t, s, f1ID), purged...), plainOwed...), all)
	two, err := s.OwedLifecycleCalls(ctx, "", 2)
	require.NoError(t, err)
	assert.Equal(t, all[:2], two)
	none, err := s.OwedLifecycleCalls(ctx, "never", 0)
	require.NoError(t, err)
	assert.Empty(t, none)
}

// Every write that closes a session owes the close, whichever it is: a
// kill of its last actor, a fork of actors all closed at its fork point
// (born closed), and the sweep's end of an actor past its lifetime
// followed by its final commit.
func testLifecycleCallsEveryClose(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	killed := usingForest(t, s, killedID)
	closeSession(t, s, killedID, T0().Add(time.Minute))
	assert.Equal(t, owedFor(killedID, domain.ModuleSessionClosed), withoutIDs(t, owedCalls(t, s, killedID)), "a kill")

	// a fork whose actors were all closed at the fork point: born closed,
	// the fork's own write owes the close (a terminate after it, nothing)
	at := lastPos(t, s, killedID)
	_, err := s.ForkSession(ctx, domain.ForkCmd{From: killedID, At: at, NewID: idleID, AgentIDs: map[string]string{killed.one.ID: id("fone"), killed.two.ID: id("ftwo")}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	calls := withoutIDs(t, owedCalls(t, s, idleID))
	require.Len(t, calls, 4)
	assert.Equal(t, owedFor(idleID, domain.ModuleSessionClosed), calls[2:], "a fork born closed")
	n, err := s.TerminateSession(ctx, idleID, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Len(t, owedCalls(t, s, idleID), 4, "the terminate of a closed fork owes nothing")

	// the sweep ends actors past their lifetime; their final commits close the session
	swept := usingForest(t, s, "swept")
	one := bootAgent(t, s, swept.one, T0())
	two := bootAgent(t, s, swept.two, T0())
	late := T0().Add(7 * time.Hour)
	_, err = s.Sweep(ctx, late)
	require.NoError(t, err)
	assert.Empty(t, owedCalls(t, s, "swept"), "closing is not closed")
	for _, a := range []domain.Agent{one, two} {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, late)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, late))
	}
	assert.Equal(t, owedFor("swept", domain.ModuleSessionClosed), withoutIDs(t, owedCalls(t, s, "swept")), "the last final commit")
}

func lastPos(t *testing.T, s domain.Ledger, sessionID string) int64 {
	t.Helper()
	l, err := s.LedgerSince(context.Background(), sessionID, 0, 0)
	require.NoError(t, err)
	require.NotEmpty(t, l)
	return l[len(l)-1].Pos
}

// A lifecycle change and the calls it owes are one write: a change that is
// refused or fails (a cancelled call stands in for any failure that never
// reached the store) owes nothing, and one that stands owes them all.
func testLifecycleCallsAtomic(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	dead, cancel := context.WithCancel(ctx)
	cancel()
	unavailable := func(what string, err error) {
		t.Helper()
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", what, err)
	}
	f := usingForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	_, err := s.KillSubtree(ctx, f.two.ID, T0())
	require.NoError(t, err)

	// the closing commit, failed, then made
	_, err = s.TerminateSubtree(ctx, one.ID, T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	closing := domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}
	unavailable("a closing commit", s.CommitStep(dead, closing, T0()))
	assert.Empty(t, owedCalls(t, s, ""), "a failed close owes nothing")
	require.NoError(t, s.CommitStep(ctx, closing, T0()))
	closed := owedCalls(t, s, "")
	require.Len(t, closed, 2)

	// a kill that would close, failed
	g := usingForest(t, s, s2ID)
	_, err = s.KillSubtree(ctx, g.two.ID, T0())
	require.NoError(t, err)
	_, err = s.KillSubtree(dead, g.one.ID, T0())
	unavailable("a closing kill", err)
	assert.Empty(t, owedCalls(t, s, s2ID))

	// a fork: failed, refused (no such position), then made
	at := lastPos(t, s, s1ID)
	cmd := domain.ForkCmd{From: s1ID, At: at, NewID: f1ID, AgentIDs: map[string]string{f.one.ID: id("fone"), f.two.ID: id("ftwo")}, By: "op-1"}
	_, err = s.ForkSession(dead, cmd, T0().Add(time.Hour))
	unavailable("a fork", err)
	bad := cmd
	bad.At = at + 1000
	_, err = s.ForkSession(ctx, bad, T0().Add(time.Hour))
	require.Error(t, err)
	assert.Empty(t, owedCalls(t, s, f1ID), "a fork that does not stand owes nothing")
	_, err = s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Len(t, owedCalls(t, s, f1ID), 4, "the fork's calls and, born closed (its actors were), the close's")

	// an archive: failed, refused (stale; a session not closed), then made
	rec := archiveOf(t, s, s1ID, "art_1", T0().Add(time.Hour))
	unavailable("an archive", s.ArchiveSession(dead, s1ID, rec))
	stale := rec
	stale.Head--
	assert.True(t, domain.HasCode(s.ArchiveSession(ctx, s1ID, stale), domain.CodeArchiveStale))
	assert.True(t, domain.HasCode(s.ArchiveSession(ctx, s2ID, archiveOf(t, s, s2ID, "art_2", T0())), domain.CodeSessionOpen))
	assert.Equal(t, closed, owedCalls(t, s, s1ID), "an archive that does not stand owes nothing and supersedes nothing")
	assert.Empty(t, owedCalls(t, s, s2ID))
	require.NoError(t, s.ArchiveSession(ctx, s1ID, rec))
	archived := owedCalls(t, s, s1ID)
	assert.Equal(t, owedFor(s1ID, domain.ModuleSessionDeleted), withoutIDs(t, archived))

	// a purge: failed, refused (a session not closed), then made
	_, err = s.DeleteSession(dead, s1ID)
	unavailable("a purge", err)
	_, err = s.DeleteSession(ctx, s2ID)
	assert.True(t, domain.HasCode(err, domain.CodeSessionOpen), "%v", err)
	assert.Equal(t, archived, owedCalls(t, s, s1ID), "a purge that does not stand owes nothing new")
	assert.Empty(t, owedCalls(t, s, s2ID))
	deleted, err := s.DeleteSession(ctx, s1ID)
	require.NoError(t, err)
	require.True(t, deleted)
	assert.NotEqual(t, idsOf(archived), idsOf(owedCalls(t, s, s1ID)))
}

// An acknowledgment removes one owed call and nothing else; acknowledging
// it again, or an id never owed, is a no-op. A cancelled list or
// acknowledgment is unavailable and changes nothing.
func testAckLifecycleCall(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	usingForest(t, s, s1ID)
	usingForest(t, s, s2ID)
	closeSession(t, s, s1ID, T0().Add(time.Minute))
	closeSession(t, s, s2ID, T0().Add(time.Minute))
	all := owedCalls(t, s, "")
	require.Len(t, all, 4)

	dead, cancel := context.WithCancel(ctx)
	cancel()
	_, err := s.OwedLifecycleCalls(dead, "", 0)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.HasCode(s.AckLifecycleCall(dead, all[1].Session, all[1].ID), domain.CodeUnavailable))
	assert.Equal(t, all, owedCalls(t, s, ""), "a cancelled ack acknowledges nothing")

	require.NoError(t, s.AckLifecycleCall(ctx, all[1].Session, all[1].ID))
	want := []domain.LifecycleCall{all[0], all[2], all[3]}
	assert.Equal(t, want, owedCalls(t, s, ""))
	require.NoError(t, s.AckLifecycleCall(ctx, all[1].Session, all[1].ID), "again: a no-op")
	require.NoError(t, s.AckLifecycleCall(ctx, s2ID, all[0].ID), "an id under another session: a no-op")
	require.NoError(t, s.AckLifecycleCall(ctx, all[3].Session, all[3].ID+1000), "an id never owed: a no-op")
	assert.Equal(t, want, owedCalls(t, s, ""))
	assert.Equal(t, []domain.LifecycleCall{all[0]}, owedCalls(t, s, s1ID))

	// ids are never reused: a call owed after the newest was acknowledged is newer still
	require.NoError(t, s.AckLifecycleCall(ctx, all[3].Session, all[3].ID))
	require.NoError(t, s.ArchiveSession(ctx, s2ID, archiveOf(t, s, s2ID, "art_2", T0().Add(time.Hour))))
	fresh := owedCalls(t, s, s2ID)
	require.Len(t, fresh, 2)
	assert.Greater(t, fresh[0].ID, all[3].ID)
}
