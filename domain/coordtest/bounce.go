package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The bounce (domain.Bounces, domain.BounceOf): a message an actor's step
// sent that its addressee will never take comes back to its sender as an
// undeliverable message, in the same write: a commit's send to an actor
// closed at that commit (not stored for it), or a close that finds such a
// message unread (marked processed). The sender's commit is never refused
// for it. Every message is consumed by a turn, refused to its caller, or
// bounced to its sender.

// bounceScenarios are the bounce's contract scenarios, in the Steps group.
var bounceScenarios = map[string]func(*testing.T, StepsStore){
	"BounceASendToAClosedActor":             testBounceAtCommit,
	"BounceAtTheCloseOfAClosingActor":       testBounceAtClose,
	"BounceASendToAClosingActor":            testBounceAtCommitToClosing,
	"BounceNeverATerminateOrABounce":        testBounceNeverTerminateOrBounce,
	"BounceNothingToAClosedSender":          testBounceNothingToAClosedSender,
	"BounceNeverADeliveryOrAnOutsidePost":   testBounceNeverDeliveryOrOutside,
	"BounceADelayedSendAtItsAddresseeClose": testBounceDelayedSend,
	"BounceNeverASpawnsFirstMessage":        testBounceNeverASpawnsFirstMessage,
}

// testBounceNeverASpawnsFirstMessage: a spawn's first message is known by
// its place, not its kind (domain.SpawnMessageID): a child spawned with a
// first message of another kind than boot, closed before it reads it,
// bounces nothing to its parent; a message the parent sent it after, also
// unread, still bounces.
func testBounceNeverASpawnsFirstMessage(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "spawn a kid with a task", T0())
	kid := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	first := domain.Message{ID: id("task"), SessionID: s1ID, ToAgent: kid.ID, FromAgent: one.ID, Kind: "task", Payload: raw(`{"do":"x"}`), DeliverAt: T0(), CreatedAt: T0()}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{domain.SpawnSend(kid, first),
			{To: domain.Address(kid.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"and this"}`)}}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	closeKid(t, s, kid.ID)
	got := bounces(t, s, s1ID, one.ID)
	require.Len(t, got, 1, "the spawn's first message bounces nothing; the peer message does")
	u, err := domain.ParseUndeliverable(got[0].Payload)
	require.NoError(t, err)
	assert.Equal(t, domain.KindPeerMsg, u.Kind)
}

// messagesTo is every message row of the session addressed to agent, in
// ledger order, processed or not.
func messagesTo(t *testing.T, s StepsStore, session, agent string) []domain.LedgerEntry {
	t.Helper()
	all, err := s.LedgerSince(context.Background(), session, 0, 0)
	require.NoError(t, err)
	var out []domain.LedgerEntry
	for _, e := range all {
		if e.Entry == "message" && e.ToAgent == agent {
			out = append(out, e)
		}
	}
	return out
}

// bounces is the undeliverable message rows addressed to agent.
func bounces(t *testing.T, s StepsStore, session, agent string) []domain.LedgerEntry {
	t.Helper()
	var out []domain.LedgerEntry
	for _, e := range messagesTo(t, s, session, agent) {
		if e.Kind == string(domain.KindUndeliverable) {
			out = append(out, e)
		}
	}
	return out
}

// closeKid kills id (closed, by the kernel).
func closeKid(t *testing.T, s StepsStore, id string) {
	t.Helper()
	_, err := s.KillSubtree(context.Background(), id, T0())
	require.NoError(t, err)
	a, err := s.GetAgent(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, domain.AgentClosed, a.Status)
}

// testBounceAtCommit: a parent's send to its closed child is not stored
// for the child; the parent gets one undeliverable in the same commit, due
// at once, from the child, with the payload the contract pins, the send's
// speaker and trace, and a work notice; the commit succeeds and takes no
// sent entry of the parent's own ledger for it. A retried commit is
// refused by its step order and writes no second bounce.
func testBounceAtCommit(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	kid := spawnChild(t, s, f, one, T0())
	closeKid(t, s, kid.ID)
	before := len(messagesTo(t, s, s1ID, kid.ID))
	c, _ := claimed(t, s, f, one, "tell the kid", T0())
	head := c.Agent.LedgerHead
	work := watchWork(t, s)
	bob := &domain.Speaker{Participant: "p-bob", Role: "member"}
	send := domain.Send{To: domain.Address(kid.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"hi"}`), Speaker: bob, Trace: "00-bounce-01"}
	commit := domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{send, {To: domain.ToOutside, Type: "reply", Body: raw(`{}`)}}}}
	require.NoError(t, s.CommitStep(ctx, commit, T0()), "a send to a closed actor never refuses the commit")

	assert.Len(t, messagesTo(t, s, s1ID, kid.ID), before, "nothing is stored for the closed actor")
	due, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	require.Len(t, due, 1, "the sender has its bounce, due at once")
	b := due[0]
	sendID := domain.SendID(one.ID, c.Agent.Epoch, 1, 0)
	assert.Equal(t, domain.KindUndeliverable, b.Kind)
	assert.Equal(t, domain.UndeliverableID(sendID), b.ID)
	assert.Equal(t, kid.ID, b.FromAgent, "from the actor that did not take it")
	assert.Equal(t, one.ID, b.ToAgent)
	assert.Equal(t, bob, b.Speaker, "the original message's speaker")
	assert.Equal(t, "00-bounce-01", b.TraceContext, "and its trace")
	assert.JSONEq(t, `{"reason":"closed","to":{"id":"`+kid.ID+`","definition":"researcher"},"id":"`+sendID+`","kind":"peer_msg","payload":{"text":"hi"}}`, string(b.Payload))
	awaitWork(t, work, one.ID)

	// the bounce is the kernel's row: the commit's own entries are its
	// consumed messages, its step and the reply it wrote
	got, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, head+int64(len(c.Due))+2, got.LedgerHead, "the bounce takes no index of the sender's")
	own, err := s.ActorLedger(ctx, s1ID, one.ID, head+1, 0, false)
	require.NoError(t, err)
	for _, e := range own {
		assert.NotEqual(t, string(domain.KindUndeliverable), e.Type, "no own entry is the bounce")
	}

	err = s.CommitStep(ctx, commit, T0())
	require.Error(t, err, "a retried commit is refused")
	assert.Len(t, bounces(t, s, s1ID, one.ID), 1, "and writes no second bounce")
}

// testBounceAtClose: a send to a live actor is stored; when that actor is
// terminated and closes without reading it, the sender gets its bounce in
// the closing write, and the message is processed.
func testBounceAtClose(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	kid := spawnChild(t, s, f, one, T0())
	c, _ := claimed(t, s, f, one, "tell the kid", T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
			Send: []domain.Send{{To: domain.Address(kid.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"late"}`)}}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	assert.Empty(t, bounces(t, s, s1ID, one.ID), "a live actor's inbox takes a send")
	_, err := s.TerminateSubtree(ctx, kid.ID, T0())
	require.NoError(t, err)

	cc, ok, err := s.ClaimAgent(ctx, kid.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	var term, peer []domain.Message
	for _, m := range cc.Due {
		if m.Kind == domain.KindTerminate {
			term = append(term, m)
		} else if m.Kind == domain.KindPeerMsg {
			peer = append(peer, m)
		}
	}
	require.Len(t, peer, 1, "the send is in the closing actor's inbox")
	work := watchWork(t, s)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: kid.ID, Epoch: cc.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(term), Status: domain.AgentClosed, Done: true}}, T0()))
	due := dueBounces(t, s, one.ID)
	require.Len(t, due, 1)
	assert.Equal(t, domain.UndeliverableID(peer[0].ID), due[0].ID)
	assert.Equal(t, kid.ID, due[0].FromAgent)
	assert.JSONEq(t, `{"reason":"closed","to":{"id":"`+kid.ID+`","definition":"researcher"},"id":"`+peer[0].ID+`","kind":"peer_msg","payload":{"text":"late"}}`, string(due[0].Payload))
	awaitWork(t, work, one.ID)
	left, err := s.PeekDue(ctx, kid.ID, T0())
	require.NoError(t, err)
	assert.Empty(t, left, "the close processed it")
}

// testBounceAtCommitToClosing (defect pass P6): a send to a closing actor
// bounces at the commit as a send to a closed one does: nothing is stored for
// it (its close consumes nothing unread, because nothing lands), and the
// sender has its undeliverable at once; a terminate to it is not stored and
// bounces nothing.
func testBounceAtCommitToClosing(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	kid := spawnChild(t, s, f, one, T0())
	_, err := s.TerminateSubtree(ctx, kid.ID, T0())
	require.NoError(t, err)
	before := len(messagesTo(t, s, s1ID, kid.ID))
	c, _ := claimed(t, s, f, one, "tell the kid", T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
			Send: []domain.Send{{To: domain.Address(kid.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"late"}`)}, domain.TerminateSend(kid.ID)}}}, T0()),
		"a send to a closing actor never refuses the commit")
	assert.Len(t, messagesTo(t, s, s1ID, kid.ID), before, "nothing is stored for the closing actor")
	due := dueBounces(t, s, one.ID)
	require.Len(t, due, 1, "the message bounces at once; the terminate bounces nothing")
	sendID := domain.SendID(one.ID, c.Agent.Epoch, 1, 0)
	assert.Equal(t, domain.UndeliverableID(sendID), due[0].ID)
	assert.Equal(t, kid.ID, due[0].FromAgent)
	assert.JSONEq(t, `{"reason":"closed","to":{"id":"`+kid.ID+`","definition":"researcher"},"id":"`+sendID+`","kind":"peer_msg","payload":{"text":"late"}}`, string(due[0].Payload))

	cc, ok, err := s.ClaimAgent(ctx, kid.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, onlyKind(cc.Due, domain.KindPeerMsg), "the closing actor's inbox holds nothing it was sent while closing")
	assert.Len(t, onlyKind(cc.Due, domain.KindTerminate), 1, "its terminate alone: the parent's is not stored")
}

// testBounceNeverTerminateOrBounce: a terminate to a closed actor is not
// stored and bounces nothing; a bounce left unread by a sender that closes
// bounces nothing.
func testBounceNeverTerminateOrBounce(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	kid := spawnChild(t, s, f, one, T0())
	closeKid(t, s, kid.ID)
	before := len(messagesTo(t, s, s1ID, kid.ID))
	c, _ := claimed(t, s, f, one, "end the kid", T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due),
			Send: []domain.Send{domain.TerminateSend(kid.ID)}}}, T0()))
	assert.Len(t, messagesTo(t, s, s1ID, kid.ID), before, "a terminate to a closed actor is not stored")
	assert.Empty(t, bounces(t, s, s1ID, one.ID), "and bounces nothing")

	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Done: true,
			Send: []domain.Send{{To: domain.Address(kid.ID), Type: string(domain.KindPeerMsg), Body: raw(`{}`)}}}}, T0()))
	require.Len(t, bounces(t, s, s1ID, one.ID), 1)
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	all := func() int {
		l, err := s.LedgerSince(ctx, s1ID, 0, 0)
		require.NoError(t, err)
		n := 0
		for _, e := range l {
			if e.Entry == "message" && e.Kind == string(domain.KindUndeliverable) {
				n++
			}
		}
		return n
	}
	_, err := s.KillSubtree(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Equal(t, 1, all(), "a bounce left unread at its sender's close bounces nothing")
}

// testBounceNothingToAClosedSender: a child's message to its parent, unread
// when the parent closes, bounces nothing when the child is closed already
// (there is nobody to tell); a live child gets its bounce.
func testBounceNothingToAClosedSender(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	gone := spawnChild(t, s, f, one, T0())
	live := spawnChild(t, s, f, one, T0())
	for _, k := range []domain.Agent{gone, live} {
		ck, ok, err := s.ClaimAgent(ctx, k.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: k.ID, Epoch: ck.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(ck.Due), Status: domain.AgentRunning, Done: true,
				Send: []domain.Send{{To: domain.Address(one.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"up":"` + k.ID + `"}`)}}}}, T0()))
		require.NoError(t, s.ReleaseLease(ctx, k.ID, ck.Agent.Epoch))
	}
	closeKid(t, s, gone.ID)
	_, err := s.KillSubtree(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Empty(t, bounces(t, s, s1ID, gone.ID), "a closed sender gets nothing")
	// the kill closes the parent before its children (parents first): the
	// live child is closing-or-alive when its parent closes, and is told
	got := bounces(t, s, s1ID, live.ID)
	require.Len(t, got, 1, "a sender alive at the close gets its bounce")
	assert.Equal(t, one.ID, got[0].FromAgent)
	assert.JSONEq(t, `{"up":"`+live.ID+`"}`, string(mustPayload(t, got[0]).Payload))
}

// testBounceNeverDeliveryOrOutside: a binding's delivery and an outside
// post left unread at a close bounce nothing.
func testBounceNeverDeliveryOrOutside(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	kid := spawnChild(t, s, f, one, T0())
	ck, ok, err := s.ClaimAgent(ctx, kid.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: kid.ID, Epoch: ck.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(ck.Due), Status: domain.AgentRunning, Done: true,
			Send: []domain.Send{domain.ReportSend(raw(`{"found":1}`))}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, kid.ID, ck.Agent.Epoch))
	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "unread", T0()), T0())
	require.NoError(t, err)
	due, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	var via bool
	for _, m := range due {
		via = via || (m.Via != nil && m.FromAgent == kid.ID)
	}
	require.True(t, via, "the parent holds the child's report, delivered by its spawn binding")
	_, err = s.KillSubtree(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Empty(t, bounces(t, s, s1ID, kid.ID), "a delivery is not a send")
	for _, a := range []string{one.ID, kid.ID, f.two.ID} {
		assert.Empty(t, bounces(t, s, s1ID, a), "nothing bounces to %s", a)
	}
}

// testBounceDelayedSend: a send due later to an actor that closes before
// it is due bounces at the close, due at once.
func testBounceDelayedSend(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	kid := spawnChild(t, s, f, one, T0())
	c, _ := claimed(t, s, f, one, "later", T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
			Send: []domain.Send{{To: domain.Address(kid.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"in an hour"}`), At: T0().Add(time.Hour)}}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	assert.Empty(t, bounces(t, s, s1ID, one.ID))
	closeKid(t, s, kid.ID)
	due := dueBounces(t, s, one.ID)
	require.Len(t, due, 1, "the close bounced the send not yet due, due at once")
	assert.Equal(t, domain.UndeliverableID(domain.SendID(one.ID, c.Agent.Epoch, 1, 0)), due[0].ID)
}

// dueBounces is the undeliverable messages due for agent at T0().
func dueBounces(t *testing.T, s StepsStore, agent string) []domain.Message {
	t.Helper()
	due, err := s.PeekDue(context.Background(), agent, T0())
	require.NoError(t, err)
	return onlyKind(due, domain.KindUndeliverable)
}

func mustPayload(t *testing.T, e domain.LedgerEntry) domain.Undeliverable {
	t.Helper()
	u, err := domain.ParseUndeliverable(e.Payload)
	require.NoError(t, err)
	return u
}

// bounceForkScenarios are the bounce's scenarios in the Sessions group.
var bounceForkScenarios = map[string]func(*testing.T, SessionsStore){
	"ForkCopiesABounce":                testForkCopiesABounce,
	"ImportDerivesTheIndexPastABounce": testImportDerivesTheIndexPastABounce,
}

// testImportDerivesTheIndexPastABounce: an archive with no index gives
// each actor the own ledger the kernel wrote, a bounce indexed by no one,
// though the bounce a root's closing step writes follows that step in its
// write and names that root as its sender; and a child's child_event after
// its closing step indexed by no one either.
func testImportDerivesTheIndexPastABounce(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	f.one.Granted = []domain.Address{domain.Address(f.two.ID)} // one may address two
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	gone := spawnChild(t, s, f, one, T0())
	_, err := s.KillSubtree(ctx, gone.ID, T0())
	require.NoError(t, err)
	_, err = s.TerminateSubtree(ctx, two.ID, T0())
	require.NoError(t, err)
	c, _ := claimed(t, s, f, one, "tell them", T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{
			{To: domain.Address(gone.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"gone"}`)},
			{To: domain.Address(two.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"closing"}`)},
		}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	ct, ok, err := s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: ct.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(onlyKind(ct.Due, domain.KindTerminate)), Status: domain.AgentClosed, Done: true}}, T0()))
	require.Len(t, bounces(t, s, s1ID, one.ID), 2, "both at the commit: to a closed actor and to a closing one (defect pass P6)")

	// a child that closes by its own closing step: the kernel's child_event
	// after that step is indexed to no one, the child's derived index
	// likewise (defect pass P8)
	kid := spawnChild(t, s, f, one, T0())
	_, err = s.TerminateSubtree(ctx, kid.ID, T0())
	require.NoError(t, err)
	ck, ok, err := s.ClaimAgent(ctx, kid.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: kid.ID, Epoch: ck.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(ck.Due), Status: domain.AgentClosed, Done: true}}, T0()))

	arc := archiveFrom(t, s, s1ID)
	bare := arc
	bare.Index = nil
	cmd := importCmd(bare)
	_, err = s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	checkImportCopy(t, s, cmd, arc)
}

// testForkCopiesABounce: a fork past a bounce copies it as it copies any
// message: due for the fork's sender, from the fork's closed actor, its
// payload's ids re-keyed to the fork's.
func testForkCopiesABounce(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	kid := spawnChild(t, s, f, one, T0())
	_, err := s.KillSubtree(ctx, kid.ID, T0())
	require.NoError(t, err)
	c, _ := claimed(t, s, f, one, "tell the kid", T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
			Send: []domain.Send{{To: domain.Address(kid.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"hi"}`)}}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	sent := domain.SendID(one.ID, c.Agent.Epoch, 1, 0)

	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	cmd := domain.ForkCmd{From: s1ID, At: ledger[len(ledger)-1].Pos, NewID: beside(s1ID, id("fork")), AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "op-1"}
	agents, err := s.ListAgents(ctx, s1ID)
	require.NoError(t, err)
	for _, a := range agents {
		cmd.AgentIDs[a.ID] = id("f-" + a.ID)
	}
	binds, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	for _, b := range binds {
		cmd.BindingIDs[b.ID] = id("f-" + b.ID)
	}
	_, err = s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	due, err := s.PeekDue(ctx, cmd.AgentIDs[one.ID], T0().Add(time.Hour))
	require.NoError(t, err)
	got := onlyKind(due, domain.KindUndeliverable)
	require.Len(t, got, 1, "the fork's sender holds its bounce")
	assert.Equal(t, cmd.AgentIDs[kid.ID], got[0].FromAgent)
	u, err := domain.ParseUndeliverable(got[0].Payload)
	require.NoError(t, err)
	assert.Equal(t, cmd.AgentIDs[kid.ID], u.To.ID, "re-keyed with every id of the fork")
	assert.Equal(t, domain.KindPeerMsg, u.Kind)
	assert.Equal(t, domain.UndeliverableClosed, u.Reason)
	assert.Contains(t, u.ID, cmd.AgentIDs[one.ID], "the original's id names the fork's sender (%s)", sent)
	assert.JSONEq(t, `{"text":"hi"}`, string(u.Payload))
}
