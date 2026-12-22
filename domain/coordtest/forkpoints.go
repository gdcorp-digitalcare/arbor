package coordtest

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A fork is taken only at the end of a write (domain.PlanFork): a write is
// one kernel transaction that adds rows to a session's ledger, and its end
// is the highest position it allocated. The ledger read flags every row
// that ends one (LedgerEntry.ForkPoint).

// writeLog records the end of every write a scenario makes: the session's
// head after it (SessionSnapshot.Head), which the write moved.
type writeLog struct {
	t    *testing.T
	s    domain.Ledger
	sid  string
	ends []int64
}

func (w *writeLog) wrote(what string) {
	w.t.Helper()
	snap, err := domain.SessionSnapshotOf(context.Background(), w.s, domain.SnapshotQuery{SessionIDs: []string{w.sid}})
	require.NoError(w.t, err)
	last := int64(0)
	if len(w.ends) > 0 {
		last = w.ends[len(w.ends)-1]
	}
	require.Greater(w.t, snap.Head, last, "%s is a write: it moves the head", what)
	w.ends = append(w.ends, snap.Head)
}

// testForkOnlyAtWriteEnds builds a session with every kind of write (its
// creation, commits of a turn of two steps, a commit that spawns and sends
// to its child, a post, participants joining, identified and leaving,
// facts appended outside a step, a root instance opened, a terminate, a
// closing commit, a fork's own event, a kill with no row of its own and
// one with a child's close, a sweep, the session's terminate and the
// commits that close it), then forks it at every position of its ledger:
// accepted exactly at the write ends, refused elsewhere (req.invalid.params)
// with the nearest write end before and after the position in the detail.
// Every accepted fork copies the origin up to the point, row for row with
// its flags, keeps each copy's own ledger unbroken, and has each copy closed
// exactly when its origin had closed by then.
func testForkOnlyAtWriteEnds(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	w := &writeLog{t: t, s: s, sid: s1ID}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	w.wrote("create")
	one := bootAgent(t, s, f.one, T0())
	w.wrote("one's boot")
	two := bootAgent(t, s, f.two, T0())
	w.wrote("two's boot")
	p, err := s.JoinParticipant(ctx, s1ID, domain.Participant{Role: "guest", Subject: "session:s1", Audience: domain.AudienceAnonymous, JoinedAt: T0()}, 0)
	require.NoError(t, err)
	w.wrote("join")
	_, err = s.IdentifyParticipant(ctx, s1ID, p.ID, "alice", domain.AudienceCustomer, nil, T0())
	require.NoError(t, err)
	w.wrote("identify")

	// a post, then a turn of two steps: the first consumes it, spawns a
	// child and briefs it, the second spawns another and replies
	at := T0().Add(time.Minute)
	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "hi", at), at)
	require.NoError(t, err)
	w.wrote("post")
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	sp := childSpawn(one, at)
	kid := sp.Spawn.Agent
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[{"type":"function_call","name":"spawn"}]`), Consumed: seqs(c.Due), Send: []domain.Send{
			{To: domain.ToOutside, Type: "note", Body: raw(`{"n":1}`)},
			sp,
			{To: domain.Address(kid.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"brief":1}`)},
			{To: domain.ToNoOne, Type: "status", Body: raw(`{"n":2}`)},
		}}}, at))
	w.wrote("a step that spawns")
	sp2 := childSpawn(one, at)
	kid2 := sp2.Spawn.Agent
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[{"type":"message","text":"on it"}]`), Done: true, Send: []domain.Send{sp2, {To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"on it"}`)}}}}, at))
	w.wrote("the final step")
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	require.NoError(t, s.AppendEvents(ctx, s1ID, []domain.LedgerEvent{{AgentID: two.ID, Kind: domain.LedgerEventModuleFailed, Payload: raw(`{}`)}}, at))
	w.wrote("a fact")
	inst, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", "k1"), at)
	require.NoError(t, err)
	require.True(t, created)
	w.wrote("an instance opened")

	// the child is told to close, and closes itself
	_, err = s.TerminateSubtree(ctx, kid.ID, at)
	require.NoError(t, err)
	w.wrote("a terminate")
	kc, ok, err := s.ClaimAgent(ctx, kid.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: kid.ID, Epoch: kc.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Consumed: seqs(kc.Due), Status: domain.AgentClosed, Done: true}}, at))
	w.wrote("a closing commit")
	_, err = s.LeaveParticipant(ctx, s1ID, p.ID, at)
	require.NoError(t, err)
	w.wrote("leave")

	// the origin's record of a fork is a write of its own
	agents := func() []domain.Agent {
		as, err := s.ListAgents(ctx, s1ID)
		require.NoError(t, err)
		return as
	}
	fork := func(pos int64) (domain.ForkCmd, error) {
		t.Helper()
		cmd := domain.ForkCmd{From: s1ID, At: pos, NewID: beside(s1ID, id("fork")), AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "op-1"}
		for _, a := range agents() {
			cmd.AgentIDs[a.ID] = id("f-" + a.ID)
		}
		binds, err := s.ListBindings(ctx, s1ID)
		require.NoError(t, err)
		for _, b := range binds {
			cmd.BindingIDs[b.ID] = id("f-" + b.ID)
		}
		_, err = s.ForkSession(ctx, cmd, T0().Add(10*time.Hour))
		return cmd, err
	}
	_, err = fork(w.ends[len(w.ends)-1])
	require.NoError(t, err)
	w.wrote("the origin's fork event")

	// a root killed writes no row of its own (its close is a position no
	// row holds); a child killed closes at its child_event
	_, err = s.KillSubtree(ctx, inst.ID, at)
	require.NoError(t, err)
	w.wrote("a kill")
	swept := at.Add(2 * time.Hour) // past the second child's lifetime
	res, err := s.Sweep(ctx, swept)
	require.NoError(t, err)
	require.Equal(t, 1, res.Terminated, "the sweep terminates the second child")
	w.wrote("a sweep")
	_, err = s.KillSubtree(ctx, kid2.ID, swept)
	require.NoError(t, err)
	w.wrote("a child killed")

	// the session's terminate, and the commits that close it
	_, err = s.TerminateSession(ctx, s1ID, swept)
	require.NoError(t, err)
	w.wrote("the session's terminate")
	for _, a := range []domain.Agent{two, one} {
		closeByTerminate(t, s, a, swept)
		w.wrote("a root's closing commit")
	}
	origin, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, origin.Status)

	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Ledger: true})
	require.NoError(t, err)
	require.Equal(t, ledger, snap.Entries, "the snapshot's ledger page carries the same flags")
	marked := 0
	for _, e := range ledger {
		assert.Equal(t, slices.Contains(w.ends, e.Pos), e.ForkPoint, "row %d (%s %s): a fork point exactly when a write ends there", e.Pos, e.Entry, e.Kind)
		if e.ForkPoint {
			marked++
		}
	}
	assert.Equal(t, len(w.ends)-1, marked, "every write ends at a row but the kill's, whose close holds none")
	origAgents := map[string]domain.Agent{}
	for _, a := range agents() {
		origAgents[a.ID] = a
	}

	// past the head: refused, the last write end offered
	_, err = fork(ledger[len(ledger)-1].Pos + 1000)
	require.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "%v", err)
	before, after := domain.ForkPointsOf(err)
	assert.Equal(t, w.ends[len(w.ends)-1], before)
	assert.Zero(t, after)

	for _, e := range ledger {
		cmd, err := fork(e.Pos)
		if !slices.Contains(w.ends, e.Pos) {
			require.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "fork at %d (%s %s), inside a write: %v", e.Pos, e.Entry, e.Kind, err)
			wantBefore, wantAfter := domain.NearestForkPoints(w.ends, e.Pos)
			before, after := domain.ForkPointsOf(err)
			assert.Equal(t, [2]int64{wantBefore, wantAfter}, [2]int64{before, after}, "fork at %d: the nearest write ends", e.Pos)
			continue
		}
		require.NoError(t, err, "fork at %d (%s %s), a write's end", e.Pos, e.Entry, e.Kind)
		checkForkCopy(t, s, cmd, ledger, origAgents)
	}
}

// checkForkCopy: the fork cmd made copies the origin (ledger, its rows as
// LedgerSince read them, and its agents as they are) up to cmd.At, row for
// row with their flags; each copy's own ledger is unbroken; each copy is
// closed exactly when its origin had closed by cmd.At; the fork is born
// closed exactly when every copy is.
func checkForkCopy(t *testing.T, s SessionsStore, cmd domain.ForkCmd, ledger []domain.LedgerEntry, origin map[string]domain.Agent) {
	t.Helper()
	ctx := context.Background()
	fl, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	var want []domain.LedgerEntry
	for _, e := range ledger {
		if e.Pos <= cmd.At {
			want = append(want, e)
		}
	}
	require.Len(t, fl, len(want)+1, "fork at %d: the forked event, then every row up to it", cmd.At)
	assert.Equal(t, domain.LedgerEventForked, fl[0].Kind)
	assert.False(t, fl[0].ForkPoint, "fork at %d: the forked event ends no write", cmd.At)
	consumed := map[int64]bool{} // the arrivals consumed by the fork point
	for _, e := range want {
		if e.Entry == "processed" {
			consumed[e.Seq] = true
		}
	}
	for i, oe := range want {
		fe := fl[i+1]
		wantShape, gotShape := shapeOf(t, oe, cmd.AgentIDs), shapeOf(t, fe, nil)
		if oe.Entry == "message" && !consumed[oe.Seq] {
			// an arrival's epoch is its consumer's: one consumed after the
			// fork point is not consumed in the fork (or drained by a close)
			wantShape.Epoch, gotShape.Epoch = 0, 0
		}
		assert.Equal(t, wantShape, gotShape, "fork at %d, row %d (%s %s)", cmd.At, oe.Pos, oe.Entry, oe.Kind)
		assert.Equal(t, oe.Pos, fe.OriginPos, "fork at %d: row %d keeps its origin position", cmd.At, oe.Pos)
		assert.Equal(t, oe.ForkPoint, fe.ForkPoint, "fork at %d: row %d keeps its flag", cmd.At, oe.Pos)
	}
	assert.True(t, fl[len(fl)-1].ForkPoint, "fork at %d: the fork's own write ends at its last copy", cmd.At)

	agents, err := s.ListAgents(ctx, cmd.NewID)
	require.NoError(t, err)
	allClosed := len(agents) > 0
	for _, a := range agents {
		own, err := s.ActorLedger(ctx, cmd.NewID, a.ID, 0, 0, false)
		require.NoError(t, err)
		assert.Equal(t, int64(len(own)), a.LedgerHead, "fork at %d: %s's head counts its own rows", cmd.At, a.ID)
		for i, r := range own {
			assert.Equal(t, int64(i+1), r.Index, "fork at %d: %s's own ledger is unbroken", cmd.At, a.ID)
		}
		var o domain.Agent
		for old, n := range cmd.AgentIDs {
			if n == a.ID {
				o = origin[old]
			}
		}
		require.NotEmpty(t, o.ID, "fork at %d: %s copies an origin actor", cmd.At, a.ID)
		closed := o.ClosedPos > 0 && o.ClosedPos <= cmd.At
		assert.Equal(t, closed, a.Status == domain.AgentClosed, "fork at %d: %s (origin %s closed at %d) is %s", cmd.At, a.ID, o.ID, o.ClosedPos, a.Status)
		allClosed = allClosed && closed
	}
	ses, err := s.GetSession(ctx, cmd.NewID)
	require.NoError(t, err)
	assert.Equal(t, allClosed, ses.Status == domain.SessionClosed, "fork at %d: born closed exactly when every copy is", cmd.At)
	if allClosed {
		assert.Len(t, outcomeRows(t, s, cmd.NewID), 1, "fork at %d: born closed with the copied outcome", cmd.At)
	}
}
