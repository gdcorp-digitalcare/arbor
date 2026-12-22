package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The cases here hold what domain.PlanFork's own tests hold (the memory and
// the SQLite store copy a fork by it; Postgres writes it by a procedure of
// its own), read back from the forked session through the store's reads, so
// every store answers to them.

// endPos is the position of the session's newest ledger row: after a write,
// the end of it, a position a fork may be taken at.
func endPos(t *testing.T, s domain.Ledger, session string) int64 {
	t.Helper()
	l, err := s.LedgerSince(context.Background(), session, 0, 0)
	require.NoError(t, err)
	require.NotEmpty(t, l)
	return l[len(l)-1].Pos
}

// forkAllAt forks session at at, giving a new id to every actor and every
// binding the session has (those the fork does not copy are not asked for,
// and the ids are not used).
func forkAllAt(t *testing.T, s SessionsStore, session string, at int64) (domain.Session, map[string]string) {
	t.Helper()
	ctx := context.Background()
	agents, err := s.ListAgents(ctx, session)
	require.NoError(t, err)
	ids := map[string]string{}
	for _, a := range agents {
		ids[a.ID] = id("f-" + a.ID)
	}
	return forkWithIDs(t, s, session, at, ids)
}

func forkWithIDs(t *testing.T, s SessionsStore, session string, at int64, ids map[string]string) (domain.Session, map[string]string) {
	t.Helper()
	ctx := context.Background()
	binds, err := s.ListBindings(ctx, session)
	require.NoError(t, err)
	bids := map[string]string{}
	for _, b := range binds {
		bids[b.ID] = id("f-" + b.ID)
	}
	ses, err := s.ForkSession(ctx, domain.ForkCmd{From: session, At: at, NewID: beside(session, id("fork")), AgentIDs: ids, BindingIDs: bids, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err, "fork at %d", at)
	return ses, ids
}

func messageOf(t *testing.T, s domain.Inbox, session, msgID string) domain.Message {
	t.Helper()
	m, ok, err := s.MessageByID(context.Background(), session, msgID)
	require.NoError(t, err)
	require.True(t, ok, "message %s in %s", msgID, session)
	return m
}

// processedRowPos is the position of the row that says the message with seq
// was consumed, in the session's ledger.
func processedRowPos(t *testing.T, s domain.Ledger, session string, seq int64) int64 {
	t.Helper()
	l, err := s.LedgerSince(context.Background(), session, 0, 0)
	require.NoError(t, err)
	for _, e := range l {
		if e.Entry == "processed" && e.Seq == seq {
			return e.Pos
		}
	}
	require.Failf(t, "no processed row", "no row of %s says seq %d was consumed", session, seq)
	return 0
}

// testForkMidConversationLeavesPending: a message the origin consumed after
// the fork point is pending again in the fork, as if never consumed; one
// consumed at or before the fork point stays consumed, at the fork's
// position of the row that consumed it and in the epoch it was consumed in.
func testForkMidConversationLeavesPending(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())

	a := userMsg(f, one, "first", T0())
	aSeq, _, err := s.InsertMessage(ctx, a, T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{aSeq}}}, T0()))
	// the turn goes on: a second message arrives, and the next step consumes it
	b := userMsg(f, one, "second", T0())
	bSeq, _, err := s.InsertMessage(ctx, b, T0())
	require.NoError(t, err)
	arrived := endPos(t, s, s1ID)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{bSeq}, Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	consumed := endPos(t, s, s1ID)
	ob := messageOf(t, s, s1ID, b.ID)
	require.NotNil(t, ob.ProcessedAt)

	// in the middle: the second message had arrived and was not consumed yet
	mid, midIDs := forkAllAt(t, s, s1ID, arrived)
	fa, fb := messageOf(t, s, mid.ID, a.ID), messageOf(t, s, mid.ID, b.ID)
	require.NotNil(t, fa.ProcessedAt, "consumed before the fork point: consumed")
	assert.Equal(t, c.Agent.Epoch, fa.ProcessedEpoch, "in the epoch it was consumed in")
	assert.Equal(t, processedRowPos(t, s, mid.ID, fa.Seq), fa.ProcessedPos, "at the fork's position of the row that consumed it")
	assert.Nil(t, fb.ProcessedAt, "consumed after the fork point: pending again")
	assert.Zero(t, fb.ProcessedPos)
	assert.Zero(t, fb.ProcessedEpoch)
	assert.False(t, fb.Withdrawn)
	due, err := s.PeekDue(ctx, midIDs[one.ID], T0().Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, b.ID, due[0].ID)

	// at the end of the step that consumed it: consumed, nothing pending
	end, endIDs := forkAllAt(t, s, s1ID, consumed)
	fb = messageOf(t, s, end.ID, b.ID)
	require.NotNil(t, fb.ProcessedAt, "consumed at the fork point: consumed")
	assert.Equal(t, processedRowPos(t, s, end.ID, fb.Seq), fb.ProcessedPos)
	assert.Equal(t, c.Agent.Epoch, fb.ProcessedEpoch)
	due, err = s.PeekDue(ctx, endIDs[one.ID], T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, due)

	// the origin's row is as it was
	assert.NotNil(t, messageOf(t, s, s1ID, b.ID).ProcessedAt)
	assert.Equal(t, ob.ProcessedPos, messageOf(t, s, s1ID, b.ID).ProcessedPos)
}

// timerFixture is a session whose actor one sent itself a timer under an
// id built from its own id (domain.SendID), due an hour on.
func timerFixture(t *testing.T, s SessionsStore) (session string, one domain.Agent, timer domain.Message, fireAt time.Time) {
	t.Helper()
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one = bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	fireAt = T0().Add(time.Hour)
	timer = domain.Message{ID: domain.SendID(one.ID, c.Agent.Epoch, 1, 0), SessionID: f.session.ID, ToAgent: one.ID, FromAgent: one.ID,
		Kind: domain.KindUserMsg, Payload: raw(`{"text":"tick"}`), DeliverAt: fireAt, CreatedAt: T0()}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.MessageSend(timer)}, Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	return f.session.ID, one, timer, fireAt
}

// forkAndWithdrawTimer forks session at its end, checks the timer (under
// timerID in session, held by actor oneID) is the fork's under its re-keyed
// id, then has the fork's actor withdraw it by that id: it is withdrawn and
// does not fire, and the origin's timer is as it was. It returns the fork,
// its actor and the timer's id there.
func forkAndWithdrawTimer(t *testing.T, s SessionsStore, session, oneID, timerID string, fireAt time.Time) (fork domain.Session, forkOne, forkTimer string) {
	t.Helper()
	fk, ids := forkAllAt(t, s, session, endPos(t, s, session))
	forkTimer = domain.RekeyIDs(timerID, ids)
	require.NotEqual(t, timerID, forkTimer, "the id names the actor, so it is the fork's")
	got := messageOf(t, s, fk.ID, forkTimer)
	assert.Equal(t, ids[oneID], got.ToAgent)
	assert.Equal(t, ids[oneID], got.FromAgent)
	assert.Nil(t, got.ProcessedAt)
	return fk, ids[oneID], forkTimer
}

// withdrawTimer is the actor's own step withdrawing the timer by id.
func withdrawTimer(t *testing.T, s SessionsStore, session, agentID, timerID string, fireAt time.Time) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, agentID, nodeA, ttl, T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Withdraw: []string{timerID}, Done: true}}, T0().Add(time.Minute)))
	require.NoError(t, s.ReleaseLease(ctx, agentID, c.Agent.Epoch))
	assert.True(t, messageOf(t, s, session, timerID).Withdrawn, "the timer is withdrawn")
	due, err := s.PeekDue(ctx, agentID, fireAt.Add(time.Hour))
	require.NoError(t, err)
	for _, m := range due {
		assert.NotEqual(t, timerID, m.ID, "the timer does not fire")
	}
}

// testForkRekeysAMessageIDThatNamesAnActor: a timer an actor sent itself
// under an id built from its own id (domain.SendID) is the fork's under the
// fork's id, the one the actor's re-keyed state holds, so the actor
// withdraws it in the fork by that id and it does not fire.
func testForkRekeysAMessageIDThatNamesAnActor(t *testing.T, s SessionsStore) {
	session, one, timer, fireAt := timerFixture(t, s)
	fk, forkOne, forkTimer := forkAndWithdrawTimer(t, s, session, one.ID, timer.ID, fireAt)
	withdrawTimer(t, s, fk.ID, forkOne, forkTimer, fireAt)
	assert.False(t, messageOf(t, s, session, timer.ID).Withdrawn, "the origin's timer is as it was")
}

// testForkOfAForkRekeysAMessageIDOnce: a fork of a fork holds the timer
// under the id the second fork's actor has, and withdraws it by it.
func testForkOfAForkRekeysAMessageIDOnce(t *testing.T, s SessionsStore) {
	session, one, timer, fireAt := timerFixture(t, s)
	f1, one1, timer1 := forkAndWithdrawTimer(t, s, session, one.ID, timer.ID, fireAt)
	f2, one2, timer2 := forkAndWithdrawTimer(t, s, f1.ID, one1, timer1, fireAt)
	assert.NotEqual(t, timer1, timer2)
	withdrawTimer(t, s, f2.ID, one2, timer2, fireAt)
	assert.False(t, messageOf(t, s, f1.ID, timer1).Withdrawn, "the first fork's timer is as it was")
	assert.False(t, messageOf(t, s, session, timer.ID).Withdrawn, "the origin's timer is as it was")
}

// There is no import case for a message id that names an actor: an archive
// carries no message ids (ForkSourceOf mints <session>:m<pos>), by design
// (docs/bugs.md F-14), so an import holds nothing under a SendID id to
// re-key or withdraw.

// testForkClosedActorsDrainedInboxStaysDrained: a message a close drained
// (consumed by no step: a consumed mark and no position) stays drained in a
// fork taken where its actor was closed, and is not withdrawn; taken before
// the close, the actor is alive and the message pending. A message waiting
// for an actor that is alive is pending whichever way.
func testForkClosedActorsDrainedInboxStaysDrained(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	child := bootAgent(t, s, spawnChild(t, s, f, one, T0()), T0())

	peer := domain.Message{ID: id("peer"), SessionID: s1ID, ToAgent: child.ID, FromAgent: one.ID, Kind: domain.KindPeerMsg,
		Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}
	_, _, err := s.InsertMessage(ctx, peer, T0())
	require.NoError(t, err)
	waiting := userMsg(f, two, "still here", T0())
	_, _, err = s.InsertMessage(ctx, waiting, T0())
	require.NoError(t, err)
	beforeClose := endPos(t, s, s1ID)

	// the close consumes its terminate and drains what else was pending
	_, err = s.TerminateSubtree(ctx, child.ID, T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	var terminate []int64
	for _, m := range c.Due {
		if m.Kind == domain.KindTerminate {
			terminate = append(terminate, m.Seq)
		}
	}
	require.Len(t, terminate, 1)
	require.Len(t, c.Due, 2, "the peer message is due beside the terminate")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: terminate, Status: domain.AgentClosed, Done: true}}, T0()))
	closed := endPos(t, s, s1ID)
	drained := messageOf(t, s, s1ID, peer.ID)
	require.NotNil(t, drained.ProcessedAt, "the close drained it")
	require.Zero(t, drained.ProcessedPos, "no step consumed it")

	// taken where the child was closed: drained, not withdrawn, not pending
	fork, ids := forkAllAt(t, s, s1ID, closed)
	fp := messageOf(t, s, fork.ID, peer.ID)
	require.NotNil(t, fp.ProcessedAt, "a closed actor's drained inbox stays drained")
	assert.Zero(t, fp.ProcessedPos)
	assert.False(t, fp.Withdrawn, "drained is not withdrawn")
	fc, err := s.GetAgent(ctx, ids[child.ID])
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, fc.Status)
	due, err := s.PeekDue(ctx, ids[child.ID], T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, due)
	// what waited for an actor that is alive is pending
	assert.Nil(t, messageOf(t, s, fork.ID, waiting.ID).ProcessedAt)

	// taken before the close: the actor is alive and the message pending
	early, eids := forkAllAt(t, s, s1ID, beforeClose)
	assert.Nil(t, messageOf(t, s, early.ID, peer.ID).ProcessedAt, "the close is after the fork point: not drained")
	fc, err = s.GetAgent(ctx, eids[child.ID])
	require.NoError(t, err)
	assert.NotEqual(t, domain.AgentClosed, fc.Status)
	due, err = s.PeekDue(ctx, eids[child.ID], T0().Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, peer.ID, due[0].ID)
	assert.Nil(t, messageOf(t, s, early.ID, waiting.ID).ProcessedAt)
}

// testForkCopiesNothingOfAnActorItDoesNotCopy: an actor spawned after the
// fork point is not copied, and nothing of its own is: not the actor, its
// boot, the rows of its steps and its outbox, nor its cost in the fork's
// meter. A fork is not asked for an id for it.
func testForkCopiesNothingOfAnActorItDoesNotCopy(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	at := endPos(t, s, s1ID)
	atLedger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	before, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)

	// the actor spawned after the fork point runs a turn of its own, with a
	// cost, an outbox row and an event
	now := T0().Add(time.Minute)
	child := spawnChild(t, s, f, one, now)
	boots, err := s.PeekDue(ctx, child.ID, now)
	require.NoError(t, err)
	require.Len(t, boots, 1)
	cc, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: cc.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Consumed: seqs(cc.Due), Status: domain.AgentRunning, Done: true, Meter: domain.Meter{domain.CounterCostMicros: 1000},
		Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: child.ID, Epoch: cc.Agent.Epoch, Kind: "note", Payload: raw(`{"n":1}`)}),
			domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: raw(`{"tool":"x"}`)})}}}, now))
	require.NoError(t, s.ReleaseLease(ctx, child.ID, cc.Agent.Epoch))
	after, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	require.Greater(t, after.Meter.Get(domain.CounterCostMicros), before.Meter.Get(domain.CounterCostMicros), "the origin carries the child's cost")

	fork, _ := forkWithIDs(t, s, s1ID, at, map[string]string{one.ID: id("fone"), two.ID: id("ftwo")})
	agents, err := s.ListAgents(ctx, fork.ID)
	require.NoError(t, err)
	assert.Len(t, agents, 2, "the child is not copied")
	_, ok, err = s.MessageByID(ctx, fork.ID, boots[0].ID)
	require.NoError(t, err)
	assert.False(t, ok, "its boot is not copied")
	got, err := s.GetSession(ctx, fork.ID)
	require.NoError(t, err)
	assert.Equal(t, before.Meter.Get(domain.CounterCostMicros), got.Meter.Get(domain.CounterCostMicros), "its step is not the fork's cost")
	fl, err := s.LedgerSince(ctx, fork.ID, 0, 0)
	require.NoError(t, err)
	require.Len(t, fl, len(atLedger)+1, "the forked event, then the origin's rows up to the fork point and no more")
	for _, e := range fl {
		assert.NotEqual(t, child.ID, e.FromAgent, "row %d (%s %s)", e.Pos, e.Entry, e.Kind)
		assert.NotEqual(t, child.ID, e.ToAgent, "row %d (%s %s)", e.Pos, e.Entry, e.Kind)
		assert.False(t, e.Entry == "message" && e.Kind == string(domain.KindBoot) && e.Payload != nil && normJSON(t, e.Payload) == normJSON(t, boots[0].Payload), "row %d is not its boot", e.Pos)
		if e.Step != nil {
			assert.NotEqual(t, child.ID, e.Step.AgentID)
		}
	}
	backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: fork.ID})
	require.NoError(t, err)
	assert.Empty(t, backlog)

	// taken after it, the child is copied and its cost carried: the case holds something
	later, _ := forkAllAt(t, s, s1ID, endPos(t, s, s1ID))
	agents, err = s.ListAgents(ctx, later.ID)
	require.NoError(t, err)
	assert.Len(t, agents, 3)
	got, err = s.GetSession(ctx, later.ID)
	require.NoError(t, err)
	assert.Equal(t, after.Meter.Get(domain.CounterCostMicros), got.Meter.Get(domain.CounterCostMicros))
}

// cursorAt is where a binding's cursor stands in a fork whose ledger is fl
// (the forked event, then the copies, each with the position it had in the
// origin) when it stood at origin in the origin's: at the copy of the last
// row at or before it; ok is false when it stood before every copied row.
func cursorAt(fl []domain.LedgerEntry, origin int64) (pos int64, ok bool) {
	for _, e := range fl[1:] {
		if e.OriginPos <= origin {
			pos, ok = e.Pos, true
		}
	}
	return pos, ok
}

// testForkMapsBindingCursorsToItsPositions: a fork copies the bindings of the
// actors it copies with their ends under the fork's ids and each cursor at
// the fork's position of the row it stood at: at the copy of the last row at
// or before it, at the last copied row when it stood past the fork point,
// at the forked event (before every copied row) when it stood at nothing.
func testForkMapsBindingCursorsToItsPositions(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	origin, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	tap := bindingByID(t, s, s1ID, fx.tap.ID)
	require.Greater(t, tap.Position, fx.step1, "the tap's cursor stands past the first step: the fork at it has a cursor beyond the fork point")
	require.LessOrEqual(t, tap.Position, fx.at)

	for _, at := range []int64{fx.at, fx.step1} {
		cmd, ids := fx.forkCmd(at)
		fork, err := s.ForkSession(ctx, cmd, T0().Add(time.Hour))
		require.NoError(t, err)
		fl, err := s.LedgerSince(ctx, fork.ID, 0, 0)
		require.NoError(t, err)
		got, err := s.ListBindings(ctx, fork.ID)
		require.NoError(t, err)
		byID := map[string]domain.Binding{}
		for _, b := range got {
			assert.Equal(t, fork.ID, b.Session)
			byID[b.ID] = b
		}
		copied := 0
		for _, ob := range origin {
			fb, ok := byID[cmd.BindingIDs[ob.ID]]
			if !ok {
				continue
			}
			copied++
			if want, ok := cursorAt(fl, ob.Position); ok {
				assert.Equal(t, want, fb.Position, "fork at %d: %s stood at %d", at, ob.ID, ob.Position)
			} else {
				assert.Equal(t, fl[0].Pos, fb.Position, "fork at %d: %s stood at nothing: at the forked event, before every copied row", at, ob.ID)
			}
			assert.Equal(t, ob.Types, fb.Types, "its types are the origin's")
			assert.Equal(t, ob.Made, fb.Made)
		}
		assert.Equal(t, len(got), copied, "fork at %d: every binding of the fork is a copy", at)
		ftap := byID[cmd.BindingIDs[tap.ID]]
		assert.Equal(t, domain.BindingSource{Kind: domain.BindActor, Actor: ids[fx.f.one.ID], Descendants: true}, ftap.Source)
		assert.Equal(t, domain.BindingTarget{Actor: ids[fx.f.two.ID]}, ftap.Target)
		if at == fx.step1 {
			assert.Equal(t, fl[len(fl)-1].Pos, ftap.Position, "a cursor beyond the fork point stands at its last position")
		} else {
			at, ok := cursorAt(fl, tap.Position)
			require.True(t, ok)
			assert.Equal(t, at, ftap.Position)
			assert.Greater(t, ftap.Position, fl[0].Pos, "the cursor stands at a row delivered")
		}
	}
	after, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, origin, after, "the origin's bindings are not touched")
}

// testForkParkAndUnparkByPosition: an actor is parked in a fork exactly when
// the newest of its park and unpark rows at or before the fork point is a
// park that staged no retry wake. An unpark message that has arrived is no
// unpark: the unpark's row is the commit that consumed it.
func testForkParkAndUnparkByPosition(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	park := func(a domain.Agent, payload string, status domain.AgentStatus) {
		t.Helper()
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Status: status, Done: true,
			Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: raw(payload)})}}}, T0()))
		require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
	}
	plain := `{"error":"boom","reason":"crash","step":1}`
	retry := `{"error":"503","reason":"crash","step":1,"retry_attempt":1,"retry_at":"2026-09-13T12:01:00Z"}`

	park(two, retry, "")
	afterRetryPark := endPos(t, s, s1ID)
	park(one, plain, domain.AgentParked)
	parked := endPos(t, s, s1ID)

	// an unpark arrives, then the commit that consumes it
	_, _, err := s.InsertMessage(ctx, domain.Message{ID: id("unpark"), SessionID: s1ID, ToAgent: one.ID, Kind: domain.KindUnpark,
		Payload: raw(`{"by":"operator"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	arrived := endPos(t, s, s1ID)
	claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, T0())
	require.NoError(t, err)
	require.Len(t, claims, 1)
	require.Equal(t, one.ID, claims[0].Agent.ID)
	var unpark []int64
	for _, m := range claims[0].Due {
		if m.Kind == domain.KindUnpark {
			unpark = append(unpark, m.Seq)
		}
	}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: claims[0].Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: unpark, Status: domain.AgentRunning, Done: true,
		Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventUnpark, Payload: raw(`{"by":"operator"}`)})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, claims[0].Agent.Epoch))
	unparked := endPos(t, s, s1ID)

	// parked again: the newest of the two rows wins
	park(one, plain, domain.AgentParked)
	reparked := endPos(t, s, s1ID)

	status := func(at int64) map[string]domain.AgentStatus {
		t.Helper()
		_, ids := forkAllAt(t, s, s1ID, at)
		out := map[string]domain.AgentStatus{}
		for old, n := range ids {
			a, err := s.GetAgent(ctx, n)
			require.NoError(t, err)
			out[old] = a.Status
		}
		return out
	}
	run := domain.AgentRunning
	assert.Equal(t, map[string]domain.AgentStatus{one.ID: run, two.ID: run}, status(afterRetryPark), "a park that staged a retry wake is not a park")
	assert.Equal(t, map[string]domain.AgentStatus{one.ID: domain.AgentParked, two.ID: run}, status(parked), "a park with none")
	assert.Equal(t, map[string]domain.AgentStatus{one.ID: domain.AgentParked, two.ID: run}, status(arrived), "an unpark that has arrived is not an unpark")
	assert.Equal(t, map[string]domain.AgentStatus{one.ID: run, two.ID: run}, status(unparked), "unparked")
	assert.Equal(t, map[string]domain.AgentStatus{one.ID: domain.AgentParked, two.ID: run}, status(reparked), "the newest of the park and the unpark wins")
}
