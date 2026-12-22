package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a call answers when it fails, what a read hands back (a copy, which
// no caller's write reaches the rows through), and what an insert takes from
// its message: the rules the mutation triage of store/memory/coordination.go
// (2026-11-15) found no case asserting.

var readRuleActorScenarios = map[string]func(*testing.T, ActorsStore){
	"RefusedCallsAnswerNothing":                           testRefusedCallsAnswerNothing,
	"TerminateSessionWalksParentsFirst":                   testTerminateSessionWalksParentsFirst,
	"ARenewalOfAClosedActorKeepsNothing":                  testARenewalOfAClosedActorKeepsNothing,
	"ARenewalAfterAClosingStepOrAParentsKillKeepsNothing": testARenewalAfterAClosingStepOrAParentsKillKeepsNothing,
}

var readRuleSessionScenarios = map[string]func(*testing.T, SessionsStore){
	"ReadsReturnCopiesNoWriteReachesTheRows": testReadsReturnCopies,
	"ParticipantsOfNoSessionAreRefused":      testParticipantsOfNoSessionAreRefused,
	"SnapshotWakesAndOwedCallsAreCopies":     testSnapshotWakesAndOwedCallsAreCopies,
}

var readRuleInboxScenarios = map[string]func(*testing.T, InboxStore){
	"InsertIsIdempotentOnTheFirstMessage":    testInsertIsIdempotentOnTheFirstMessage,
	"InsertTakesNoConsumptionFromItsMessage": testInsertTakesNoConsumptionFromItsMessage,
	"InsertAndPeekHandBackCopies":            testInsertAndPeekHandBackCopies,
}

// testRefusedCallsAnswerNothing: a call that is refused or fails answers the
// zero count or position with its error: a count of actors closed, a seq.
func testRefusedCallsAnswerNothing(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	dead, cancel := context.WithCancel(ctx)
	cancel()
	ghost := beside(f.session.ID, "no-such-actor")

	seq, _, err := s.InsertMessage(dead, userMsg(f, f.one, "x", T0()), T0())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.Zero(t, seq, "a refused insert has no seq (done context)")
	seq, _, err = s.InsertMessage(ctx, domain.Message{ID: id("m"), SessionID: f.session.ID, ToAgent: ghost, Kind: domain.KindUserMsg, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	assert.True(t, domain.HasCode(err, "not_found.agent"), "%v", err)
	assert.Zero(t, seq, "a refused insert has no seq (no such actor)")

	n, err := s.TerminateSubtree(dead, f.one.ID, T0())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.Zero(t, n)
	n, err = s.TerminateSubtree(ctx, ghost, T0())
	assert.True(t, domain.HasCode(err, "not_found.agent"), "%v", err)
	assert.Zero(t, n)
	n, err = s.TerminateSession(dead, f.session.ID, T0())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.Zero(t, n)
	n, err = s.TerminateSession(ctx, beside(f.session.ID, "no-such-session"), T0())
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	assert.Zero(t, n)
	n, err = s.KillSubtree(dead, f.one.ID, T0())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.Zero(t, n)
	n, err = s.KillSubtree(ctx, ghost, T0())
	assert.True(t, domain.HasCode(err, "not_found.agent"), "%v", err)
	assert.Zero(t, n)

	err = s.ReleaseLease(ctx, ghost, 1)
	assert.True(t, domain.HasCode(err, "not_found.agent"), "release of an actor nobody holds: %v", err)
	_, err = s.LoadSteps(ctx, ghost, 1)
	assert.True(t, domain.HasCode(err, "not_found.agent"), "the steps of an actor nobody holds: %v", err)

	for _, a := range []domain.Agent{f.one, f.two} {
		assert.Equal(t, domain.AgentInitializing, agentRow(t, s, a.ID).Status, "a refused call closed nothing")
	}
}

// testReadsReturnCopies: what a read hands back is the caller's: writing to
// it changes no row. Checked on the session's pointers (its fork origin, close
// time, archive, outcome), an actor's times, a step's meter, a message's
// delivery and speaker, an owed call's last attempt and what the snapshot
// returns of the wakes.
func testReadsReturnCopies(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	one := bootAgent(t, s, f.one, T0()) // a claim that is done: a last turn
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err) // a lease that lives
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Meter: domain.Meter{"cost_micros": 5}, Done: true}}, T0()))

	forkID := beside(f.session.ID, id("fork"))
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: f.session.ID, At: lastPos(t, s, f.session.ID), NewID: forkID,
		AgentIDs: map[string]string{f.one.ID: beside(forkID, rawID("f1")), f.two.ID: beside(forkID, rawID("f2"))}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)

	later := T0().Add(2 * time.Hour)
	// an actor's times
	_, err = s.KillSubtree(ctx, f.two.ID, T0())
	require.NoError(t, err)
	for _, read := range []struct {
		name string
		get  func() domain.Agent
	}{
		{"GetAgent", func() domain.Agent { return agentRow(t, s, one.ID) }},
		{"ListAgents", func() domain.Agent {
			as, err := s.ListAgents(ctx, f.session.ID)
			require.NoError(t, err)
			for _, a := range as {
				if a.ID == one.ID {
					return a
				}
			}
			t.Fatal("no actor")
			return domain.Agent{}
		}},
	} {
		before := read.get()
		require.NotNil(t, before.LeaseExpiresAt, read.name)
		require.NotNil(t, before.LastTurnAt, read.name)
		want := [2]time.Time{*before.LeaseExpiresAt, *before.LastTurnAt}
		*before.LeaseExpiresAt, *before.LastTurnAt = later, later
		after := read.get()
		assert.Equal(t, want, [2]time.Time{*after.LeaseExpiresAt, *after.LastTurnAt}, "%s: the times are the row's, not the caller's", read.name)
	}
	closed := agentRow(t, s, f.two.ID)
	require.NotNil(t, closed.ClosedAt)
	was := *closed.ClosedAt
	*closed.ClosedAt = later
	require.NotNil(t, agentRow(t, s, f.two.ID).ClosedAt)
	assert.Equal(t, was, *agentRow(t, s, f.two.ID).ClosedAt, "an actor's close time")

	// a step's meter
	steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	assert.Nil(t, steps[0].Notes, "a step with no notes reads back with none")
	require.EqualValues(t, 5, steps[0].Meter["cost_micros"])
	steps[0].Meter["cost_micros"] = 999
	again, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	assert.EqualValues(t, 5, again[0].Meter["cost_micros"], "a step's meter")

	// the session's pointers: a fork's origin, a close time, an outcome, an archive
	fork := sessionRow(t, s, forkID)
	require.NotNil(t, fork.ForkedFrom)
	origin := *fork.ForkedFrom
	fork.ForkedFrom.At = 12345
	assert.Equal(t, origin, *sessionRow(t, s, forkID).ForkedFrom, "a session's origin")

	closeSession(t, s, f.session.ID, T0().Add(time.Minute))
	row := sessionRow(t, s, f.session.ID)
	require.NotNil(t, row.ClosedAt)
	require.NotNil(t, row.Outcome)
	closedAt, outcome := *row.ClosedAt, row.Outcome.EndReason
	*row.ClosedAt = later
	row.Outcome.EndReason = "mutated"
	again2 := sessionRow(t, s, f.session.ID)
	assert.Equal(t, closedAt, *again2.ClosedAt, "a session's close time")
	assert.Equal(t, outcome, again2.Outcome.EndReason, "a session's outcome")
	listed, err := s.FindSessions(ctx, domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	for _, x := range listed {
		if x.ID == f.session.ID {
			*x.ClosedAt = later
		}
	}
	assert.Equal(t, closedAt, *sessionRow(t, s, f.session.ID).ClosedAt, "a listed session's close time")

	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{f.session.ID}})
	require.NoError(t, err)
	rec := domain.SessionArchive{Ref: "ref-" + id("a"), Head: snap.Head, Size: 10, At: later, Outcome: &domain.Outcome{Status: "succeeded", EndReason: "resolved", Artifacts: []string{"a"}}}
	require.NoError(t, s.ArchiveSession(ctx, f.session.ID, rec))
	rec.Outcome.Artifacts[0] = "changed by the caller"
	rec.Outcome.EndReason = "changed by the caller"
	arch := sessionRow(t, s, f.session.ID)
	require.NotNil(t, arch.Archive)
	require.NotNil(t, arch.Archive.Outcome)
	assert.Equal(t, "resolved", arch.Archive.Outcome.EndReason, "the archive kept its own copy of the outcome")
	assert.Equal(t, []string{"a"}, arch.Archive.Outcome.Artifacts)
	ref := arch.Archive.Ref
	arch.Archive.Ref = "changed by the reader"
	arch2 := sessionRow(t, s, f.session.ID)
	assert.Equal(t, ref, arch2.Archive.Ref, "a session's archive")
}

// testTerminateSessionWalksParentsFirst: a session's terminate closes each
// root's subtree top-down, the parent's terminate before its child's, whatever
// their creation times say.
func testTerminateSessionWalksParentsFirst(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: id("child"), SessionID: f.session.ID, ParentID: one.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0().Add(-time.Hour)}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
		Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: child.ID, FromAgent: one.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	n, err := s.TerminateSession(ctx, f.session.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	terminate := func(agent string) int64 {
		t.Helper()
		due, err := s.PeekDue(ctx, agent, T0().Add(time.Hour))
		require.NoError(t, err)
		for _, m := range due {
			if m.Kind == domain.KindTerminate {
				return m.Seq
			}
		}
		t.Fatalf("no terminate for %s", agent)
		return 0
	}
	assert.Less(t, terminate(one.ID), terminate(child.ID), "the parent's terminate is written before its child's")
}

// testARenewalOfAClosedActorKeepsNothing: a closed actor holds no lease for
// any node to renew, whatever the node is called (the empty name among them).
func testARenewalOfAClosedActorKeepsNothing(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	kept, err := s.RenewLeases(ctx, nodeA, []string{one.ID}, ttl, T0())
	require.NoError(t, err)
	assert.Equal(t, []string{one.ID}, kept, "the holder renews")
	_, err = s.KillSubtree(ctx, one.ID, T0())
	require.NoError(t, err)
	_ = c
	for _, node := range []string{nodeA, nodeB, ""} {
		kept, err = s.RenewLeases(ctx, node, []string{one.ID}, ttl, T0())
		require.NoError(t, err)
		assert.Empty(t, kept, "node %q renews nothing of a closed actor", node)
	}
	assert.Nil(t, agentRow(t, s, one.ID).LeaseExpiresAt)
}

// testARenewalAfterAClosingStepOrAParentsKillKeepsNothing: the two other
// ways an actor closes keep nothing to renew either: its own step that
// commits the close (the holder renews nothing after it), and a kill of its
// parent, which closes the subtree (the child's holder renews nothing).
func testARenewalAfterAClosingStepOrAParentsKillKeepsNothing(t *testing.T, s ActorsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	// running closes through closing: a step that starts the close, then
	// the step that ends it
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosing}}, T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true}}, T0()))
	for _, node := range []string{nodeA, nodeB, ""} {
		kept, err := s.RenewLeases(ctx, node, []string{one.ID}, ttl, T0())
		require.NoError(t, err)
		assert.Empty(t, kept, "node %q renews nothing of an actor its own step closed", node)
	}
	assert.Nil(t, agentRow(t, s, one.ID).LeaseExpiresAt)

	two := bootAgent(t, s, f.two, T0())
	child := spawnChild(t, s, f, two, T0())
	_, ok, err = s.ClaimAgent(ctx, child.ID, nodeB, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	kept, err := s.RenewLeases(ctx, nodeB, []string{child.ID}, ttl, T0())
	require.NoError(t, err)
	assert.Equal(t, []string{child.ID}, kept, "the child's holder renews")
	_, err = s.KillSubtree(ctx, two.ID, T0())
	require.NoError(t, err)
	for _, node := range []string{nodeA, nodeB, ""} {
		kept, err = s.RenewLeases(ctx, node, []string{child.ID}, ttl, T0())
		require.NoError(t, err)
		assert.Empty(t, kept, "node %q renews nothing of a child its parent's kill closed", node)
	}
	assert.Nil(t, agentRow(t, s, child.ID).LeaseExpiresAt)
}

// testParticipantsOfNoSessionAreRefused: leaving or being identified in a
// session nobody holds is not_found.session.
func testParticipantsOfNoSessionAreRefused(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	ghost := sid("care", id("no-such-session"))
	_, err := s.LeaveParticipant(ctx, ghost, "p1", T0())
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	_, err = s.IdentifyParticipant(ctx, ghost, "p1", "subject-1", "customer", nil, T0())
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
}

// testInsertIsIdempotentOnTheFirstMessage: the first message of a
// session is found by its id as any is.
func testInsertIsIdempotentOnTheFirstMessage(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	first := boot(f, f.one)
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{first, boot(f, f.two)}, nil))
	due, err := s.PeekDue(ctx, f.one.ID, T0())
	require.NoError(t, err)
	require.Len(t, due, 1)

	again, _, err := s.InsertMessage(ctx, first, T0())
	require.NoError(t, err)
	assert.Equal(t, due[0].Seq, again, "the very first message answers its own seq")
	after, err := s.PeekDue(ctx, f.one.ID, T0())
	require.NoError(t, err)
	assert.Len(t, after, 1, "and is not stored twice")

}

func pendingOfAt(t *testing.T, s domain.Inbox, agent string) []domain.Message {
	t.Helper()
	due, err := s.PeekDue(context.Background(), agent, T0().Add(48*time.Hour))
	require.NoError(t, err)
	return due
}

// testInsertTakesNoConsumptionFromItsMessage: what says a message was
// consumed is the store's to write: a message handed in with such fields is
// inserted pending.
func testInsertTakesNoConsumptionFromItsMessage(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	at := T0()
	m := userMsg(f, f.one, "x", T0())
	m.ProcessedAt, m.ProcessedEpoch, m.ProcessedPos, m.Withdrawn = &at, 7, 99, true
	seq, _, err := s.InsertMessage(ctx, m, T0())
	require.NoError(t, err)
	var got *domain.Message
	for _, d := range pendingOfAt(t, s, f.one.ID) {
		if d.Seq == seq {
			d := d
			got = &d
		}
	}
	require.NotNil(t, got, "the message is pending, not consumed")
	assert.Nil(t, got.ProcessedAt)
	assert.Zero(t, got.ProcessedEpoch)
	assert.Zero(t, got.ProcessedPos)
	assert.False(t, got.Withdrawn)
}

// testInsertAndPeekHandBackCopies: a message is copied in (its delivery and
// speaker are the store's own once inserted) and copied out.
func testInsertAndPeekHandBackCopies(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	via := &domain.Delivery{Binding: id("bind"), Made: domain.MadeByBehavior, Entry: domain.BoundOutbox, Pos: 3}
	sp := &domain.Speaker{Participant: "p1", Role: "customer"}
	m := userMsg(f, f.one, "x", T0())
	m.Via, m.Speaker = via, sp
	seq, _, err := s.InsertMessage(ctx, m, T0())
	require.NoError(t, err)
	find := func() domain.Message {
		t.Helper()
		for _, d := range pendingOfAt(t, s, f.one.ID) {
			if d.Seq == seq {
				return d
			}
		}
		t.Fatal("not pending")
		return domain.Message{}
	}
	// the message as a value, its pointers' targets copied out: what a later
	// read is compared with must not move with the rows
	flat := func(m domain.Message) [4]string {
		out := [4]string{"", "", "", ""}
		if m.Via != nil {
			out[0], out[1] = m.Via.Binding, string(m.Via.Entry)+itoa(m.Via.Pos)
		}
		if m.Speaker != nil {
			out[2], out[3] = m.Speaker.Participant, m.Speaker.Role
		}
		return out
	}
	before := flat(find())

	via.Binding, via.Pos = "changed by the caller", 999
	sp.Participant = "changed by the caller"
	assert.Equal(t, before, flat(find()), "what the caller does to its message after the insert changes the stored one in no way")

	got := find()
	if got.Via != nil {
		got.Via.Binding = "changed by the reader"
	}
	if got.Speaker != nil {
		got.Speaker.Participant = "changed by the reader"
	}
	assert.Equal(t, before, flat(find()), "what the reader does to what it read changes the stored one in no way")
}

// testSnapshotWakesAndOwedCallsAreCopies: the snapshot's wakes are the
// session's pending wake messages alone, and, with the owed calls (their last
// attempt, and a successor or an export that is none), are the reader's to
// change.
func testSnapshotWakesAndOwedCallsAreCopies(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	g := createForest(t, s, id("ses"))
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	gone := bootAgent(t, s, g.one, T0())
	wake := func(to domain.Agent, kind domain.MessageKind, at time.Time) int64 {
		t.Helper()
		seq, _, err := s.InsertMessage(ctx, domain.Message{ID: id("w"), SessionID: to.SessionID, ToAgent: to.ID, Kind: kind, Payload: raw(`{}`), DeliverAt: at, CreatedAt: T0(),
			Via: &domain.Delivery{Binding: "b", Made: domain.MadeByBehavior, Entry: domain.BoundOutbox, Pos: 4}, Speaker: &domain.Speaker{Participant: "p1", Role: "customer"}}, T0())
		require.NoError(t, err)
		return seq
	}
	pending := wake(one, domain.KindWake, T0().Add(time.Hour))
	wake(gone, domain.KindWake, T0().Add(time.Hour))   // another session's
	wake(one, domain.KindUserMsg, T0().Add(time.Hour)) // not a wake
	consumed := wake(two, domain.KindWake, T0())
	c, ok, err := s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.Contains(t, seqs(c.Due), consumed)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true}}, T0()))

	snap := func() []domain.Message {
		t.Helper()
		got, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{f.session.ID}, Wakes: true})
		require.NoError(t, err)
		return got.Wakes
	}
	wakes := snap()
	require.Len(t, wakes, 1, "the session's own pending wake, and no other row")
	assert.Equal(t, pending, wakes[0].Seq)
	if wakes[0].Via != nil {
		wakes[0].Via.Binding = "changed by the reader"
	}
	if wakes[0].Speaker != nil {
		wakes[0].Speaker.Participant = "changed by the reader"
	}
	again := snap()
	require.Len(t, again, 1)
	if again[0].Via != nil {
		assert.Equal(t, "b", again[0].Via.Binding, "a wake's delivery")
	}
	if again[0].Speaker != nil {
		assert.Equal(t, "p1", again[0].Speaker.Participant, "a wake's speaker")
	}

	// the owed calls: a session closed that uses modules owes one each
	u := usingForest(t, s, id("ses"))
	closeSession(t, s, u.session.ID, T0().Add(time.Minute))
	owed := owedCalls(t, s, u.session.ID)
	require.NotEmpty(t, owed)
	for _, c := range owed {
		assert.Nil(t, c.Successor, "no successor to carry")
		assert.Nil(t, c.Export, "no export to carry")
	}
	attempted := T0().Add(time.Hour)
	require.NoError(t, s.DeferLifecycleCall(ctx, u.session.ID, owed[0].ID, attempted))
	attemptedOf := func() *time.Time {
		t.Helper()
		for _, c := range owedCalls(t, s, u.session.ID) {
			if c.ID == owed[0].ID {
				return c.AttemptedAt
			}
		}
		t.Fatal("the call is no longer owed")
		return nil
	}
	got := attemptedOf()
	require.NotNil(t, got)
	assert.True(t, got.Equal(attempted))
	*got = T0().Add(48 * time.Hour)
	again2 := attemptedOf()
	require.NotNil(t, again2)
	assert.True(t, again2.Equal(attempted), "an owed call's last attempt is the reader's copy")

	// an import owes each module what it exported, a one-byte document too
	arc := archiveFrom(t, s, u.session.ID)
	cmd := importCmd(arc)
	cmd.Archive.Modules = []domain.ModuleExport{{Module: "memory", Data: raw(`7`)}}
	_, err = s.ImportSession(ctx, cmd, T0().Add(3*time.Hour))
	require.NoError(t, err)
	exports := map[string]string{}
	for _, c := range owedCalls(t, s, cmd.NewID) {
		if c.Call == domain.ModuleSessionImported {
			exports[c.Module] = string(c.Export)
			if c.Module != "memory" {
				assert.Nil(t, c.Export, "a module that exported nothing carries none")
			}
		}
	}
	assert.Equal(t, "7", exports["memory"], "the export that is one byte long")
}
