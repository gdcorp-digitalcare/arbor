package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a step commits that the mutation triage of store/memory/coordination.go
// (2026-11-15) found no case asserting: a message consumed and withdrawn by
// one step, a send that bounces among others that do not, a status that is
// the actor's own, the position of a close that is a session's first row, a
// tell with no one to tell, the epoch of a supervisor's reply, a subscription that
// is refused, a state of one byte and a step's empty notes.
var stepRuleScenarios = map[string]func(*testing.T, StepsStore){
	"AStepThatConsumesAndWithdrawsOneMessage":             testAStepThatConsumesAndWithdrawsOneMessage,
	"ASeqNamedTwiceIsConsumedOnce":                        testASeqNamedTwiceIsConsumedOnce,
	"ABouncedSendDoesNotStopTheSendsAfterIt":              testABouncedSendDoesNotStopTheSendsAfterIt,
	"AStatusTheActorHasWritesNoTerminate":                 testAStatusTheActorHasWritesNoTerminate,
	"ASelfTerminateWithAnotherStatusIsAnOrdinaryMessage":  testASelfTerminateWithAnotherStatusIsAnOrdinaryMessage,
	"TheFirstRowOfASessionCanBeAClosingStep":              testTheFirstRowOfASessionCanBeAClosingStep,
	"ATellOfACapToAClosedEntryRootBouncesNothing":         testATellOfACapToAClosedEntryRootBouncesNothing,
	"ASupervisorsReplyIsAtTheRootsEpoch":                  testASupervisorsReplyIsAtTheRootsEpoch,
	"ASubscriptionWhoseIDIsTakenIsRefused":                testASubscriptionWhoseIDIsTakenIsRefused,
	"AStateOfOneByteAndNoNotes":                           testAStateOfOneByteAndNoNotes,
	"ACommitWithNoLabelsLeavesTheSessionsLabelsAsTheyAre": testACommitWithNoLabelsLeavesTheSessionsLabelsAsTheyAre,
	"ASendToNoActorIsRefusedAndTheCommitWithIt":           testASendToNoActorIsRefusedAndTheCommitWithIt,
}

// testAStepThatConsumesAndWithdrawsOneMessage: a message the step consumes
// and also names in Withdraw is consumed: a processed row, no withdrawn one;
// and the withdrawals after it in the list still stand.
func testAStepThatConsumesAndWithdrawsOneMessage(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "hold", T0())
	later := T0().Add(time.Hour)
	due, other := id("wake"), id("wake")
	setTimer(t, s, one, c, 1, due, T0(), T0(), seqs(c.Due)...)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{{To: domain.Address(one.ID), Type: string(domain.KindWake), Body: raw(`{"kind":"call_timeout"}`), At: later, ID: other}}}}, T0()))
	pendingNow, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	require.Len(t, pendingNow, 1, "the timer that is due")
	timerSeq := pendingNow[0].Seq

	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 3, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{timerSeq}, Withdraw: []string{due, other}, Done: true}}, T0().Add(time.Minute)))
	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var processed, withdrawn []int64
	for _, e := range all {
		switch e.Entry {
		case "processed":
			if e.Seq == timerSeq {
				processed = append(processed, e.Pos)
			}
		case domain.EntryWithdrawn:
			withdrawn = append(withdrawn, e.Seq)
		}
	}
	assert.Len(t, processed, 1, "the due timer is consumed")
	assert.Len(t, withdrawn, 1, "only the pending one is withdrawn")
	notDue, err := s.PeekDue(ctx, one.ID, later.Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, notDue, "the timer named after it is withdrawn too")
}

// testABouncedSendDoesNotStopTheSendsAfterIt: a send to a closed actor comes
// back to its sender (and takes no grant to the closed one); the sends after
// it in the same step are delivered as if it had not been there.
func testABouncedSendDoesNotStopTheSendsAfterIt(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	k1 := bootAgent(t, s, spawnChildNamed(t, s, f, one, T0(), "k1"), T0())
	k2 := bootAgent(t, s, spawnChildNamed(t, s, f, one, T0(), "k2"), T0())
	k3 := bootAgent(t, s, spawnChildNamed(t, s, f, one, T0(), "k3"), T0())
	_, err := s.KillSubtree(ctx, k1.ID, T0())
	require.NoError(t, err)

	toClosed, toLive := peerSend(k1.ID, time.Time{}), peerSend(k2.ID, time.Time{})
	toClosed.Grant = []domain.Address{domain.Address(k3.ID)}
	toLive.Grant = []domain.Address{domain.Address(k3.ID)}
	require.NoError(t, commitSends(t, s, one, T0(), domain.Step{Send: []domain.Send{toClosed, toLive}}))

	due, err := s.PeekDue(ctx, k2.ID, T0())
	require.NoError(t, err)
	var peer int
	for _, m := range due {
		if m.Kind == domain.KindPeerMsg {
			peer++
		}
	}
	assert.Equal(t, 1, peer, "the send after the bounced one is delivered")
	assert.Contains(t, agentRow(t, s, k2.ID).Granted, domain.Address(k3.ID), "and its grant stands")
	assert.NotContains(t, agentRow(t, s, k1.ID).Granted, domain.Address(k3.ID), "a closed actor takes no grant")
	back, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	var bounced int
	for _, m := range back {
		if m.Kind == domain.KindUndeliverable {
			bounced++
		}
	}
	assert.Equal(t, 1, bounced, "the send to the closed actor comes back to its sender")
}

// testAStatusTheActorHasWritesNoTerminate: a commit that names the status the
// actor has changes nothing: a closing actor's commit of closing sends it no
// second terminate.
func testAStatusTheActorHasWritesNoTerminate(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	_, err := s.TerminateSubtree(ctx, one.ID, T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	var terminates int
	for _, m := range c.Due {
		if m.Kind == domain.KindTerminate {
			terminates++
		}
	}
	require.Equal(t, 1, terminates, "the terminate that closes it")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosing}}, T0()))
	assert.Equal(t, domain.AgentClosing, agentRow(t, s, one.ID).Status)
	left, err := s.PeekDue(ctx, one.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, left, "no terminate beside the one it consumed")
}

// testASelfTerminateWithAnotherStatusIsAnOrdinaryMessage: the terminate an
// actor sends itself ends it only when the commit moves it to closing; with
// another status it is a message like any other.
func testASelfTerminateWithAnotherStatusIsAnOrdinaryMessage(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	self := domain.Send{To: domain.Address(one.ID), Type: string(domain.KindTerminate), Body: raw(`{"reason":"resolved"}`)}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentParked, Done: true, Send: []domain.Send{self}}}, T0()))
	assert.Equal(t, domain.AgentParked, agentRow(t, s, one.ID).Status, "the status the commit named")
}

// testTheFirstRowOfASessionCanBeAClosingStep: a root's close is at its closing
// step's row, also when that is the first row the session holds.
func testTheFirstRowOfASessionCanBeAClosingStep(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	f.one.Status = domain.AgentClosing // it has been told, and nothing else was written
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one}, nil, nil))
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true}}, T0()))
	rows, err := s.LedgerSince(ctx, f.session.ID, 0, 0)
	require.NoError(t, err)
	steps := rowsOfEntry(rows, domain.EntryStep)
	require.Len(t, steps, 1)
	got := agentRow(t, s, f.one.ID)
	require.Equal(t, domain.AgentClosed, got.Status)
	assert.Equal(t, steps[0].Pos, got.ClosedPos, "its close is its closing step's row")
}

// testATellOfACapToAClosedEntryRootBouncesNothing: a tell cap's message goes to
// the session's entry root while it lives; once it is closed it is told to
// no one, and no bounce comes back to the actor whose commit reached the cap.
func testATellOfACapToAClosedEntryRootBouncesNothing(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := newForest(id("steps"))
	f.session.Caps = domain.StepsConfig{Cap: 3, Grace: 2}.Caps()
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	bootAgent(t, s, f.one, T0()) // steps 1
	_, err := s.KillSubtree(ctx, f.one.ID, T0())
	require.NoError(t, err)
	two := bootAgent(t, s, f.two, T0()) // steps 2
	meterStep(t, s, two.ID, T0(), nil)  // steps 3: the cap
	facts, err := s.LedgerEvents(ctx, f.session.ID, []string{domain.TypeCapReached}, 0, 100)
	require.NoError(t, err)
	require.Len(t, facts, 1, "the crossing is written as a fact")
	due, err := s.PeekDue(ctx, two.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, due, "nothing was sent to the closed root, so nothing came back")
}

// testASupervisorsReplyIsAtTheRootsEpoch: an outbox entry the supervisor writes on
// another root's stream is at that root's epoch, not the supervisor's.
func testASupervisorsReplyIsAtTheRootsEpoch(t *testing.T, s StepsStore) {
	ctx := context.Background()
	one, _, supervisor, _ := supervisorForest(t, s, s1ID)
	for i := 0; i < 3; i++ {
		c, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	}
	rootEpoch := agentRow(t, s, one.ID).Epoch
	cr, ok, err := s.ClaimAgent(ctx, supervisor.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NotEqual(t, rootEpoch, cr.Agent.Epoch)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: supervisor.ID, Epoch: cr.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true,
		Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Kind: "reply", Payload: raw(`{"text":"x"}`)})}}}, T0()))
	rows, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var reply *domain.LedgerEntry
	for _, e := range rowsOfEntry(rows, "outbox") {
		if e.Kind == "reply" {
			e := e
			reply = &e
		}
	}
	require.NotNil(t, reply)
	assert.Equal(t, rootEpoch, reply.Epoch, "the root's epoch")
}

// testASubscriptionWhoseIDIsTakenIsRefused: a subscription made under the id
// of a binding that exists is conflict.duplicate and the commit stands for
// nothing.
func testASubscriptionWhoseIDIsTakenIsRefused(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	kid := spawnChild(t, s, f, one, T0())
	sub := domain.Binding{ID: id("sub"), Session: s1ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: kid.ID},
		Types: []string{"reply"}, Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior}
	commit := func(step int, c domain.Claim) error {
		return s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: step, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Subscribe: []domain.Binding{sub}}}, T0())
	}
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, commit(1, c))
	err = commit(2, c)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "%v", err)
	steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	assert.Len(t, steps, 1, "the refused commit recorded no step")
}

// testAStateOfOneByteAndNoNotes: a state is whatever document the commit
// holds, one byte of JSON too; a step committed with an empty list of notes
// reads back with none.
func testAStateOfOneByteAndNoNotes(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), State: raw(`7`), Notes: []domain.Note{}, Done: true}}, T0()))
	assert.Equal(t, "7", string(agentRow(t, s, one.ID).State))
	steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	assert.Nil(t, steps[0].Notes, "an empty list of notes reads back as none")
}

// testASeqNamedTwiceIsConsumedOnce: a message a step names twice among those
// it consumes is consumed once: one processed row, one entry in the actor's
// own ledger.
func testASeqNamedTwiceIsConsumedOnce(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, seq := claimed(t, s, f, one, "twice", T0())
	require.Equal(t, []int64{seq}, seqs(c.Due))
	received := func() int {
		t.Helper()
		own, err := s.ActorLedger(ctx, s1ID, one.ID, 0, 0, false)
		require.NoError(t, err)
		var n int
		for _, e := range own {
			if e.Kind == domain.ActorReceived {
				n++
			}
		}
		return n
	}
	before := received()
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq, seq}, Done: true}}, T0()))
	rows, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var processed int
	for _, e := range rowsOfEntry(rows, "processed") {
		if e.Seq == seq {
			processed++
		}
	}
	assert.Equal(t, 1, processed, "one consumption row")
	assert.Equal(t, before+1, received(), "and one entry of the actor's own ledger")
}

// testACommitWithNoLabelsLeavesTheSessionsLabelsAsTheyAre: a session that
// has no labels has none after a commit that sets none.
func testACommitWithNoLabelsLeavesTheSessionsLabelsAsTheyAre(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	f.session.Labels = nil
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	before := sessionRow(t, s, f.session.ID)
	assert.Empty(t, before.Labels)
	bootAgent(t, s, f.one, T0())
	after := sessionRow(t, s, f.session.ID)
	assert.Equal(t, before.Labels, after.Labels, "a commit that sets no label changes none: %v then %v", before.Labels, after.Labels)
}

// testASendToNoActorIsRefusedAndTheCommitWithIt: a message, a terminate or a
// grant addressed to an actor nobody holds refuses the whole commit, whose
// other rows are not written.
func testASendToNoActorIsRefusedAndTheCommitWithIt(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	ghost := beside(s1ID, "no-such-actor")
	for name, send := range map[string]domain.Send{
		"a message":   peerSend(ghost, time.Time{}),
		"a terminate": domain.TerminateSend(ghost),
	} {
		c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Done: true, State: raw(`{"x":1}`), Send: []domain.Send{out("reply", `{}`), send}}}, T0())
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "%s: %v", name, err)
		steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
		require.NoError(t, err)
		assert.Empty(t, steps, "%s: nothing of the commit was written", name)
		require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	}
	assert.JSONEq(t, `{}`, string(agentRow(t, s, one.ID).State))
}
