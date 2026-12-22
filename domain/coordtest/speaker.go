package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The speaker (docs/model.md §4.1 "The identity a turn runs as"): a
// message carries who spoke on a field the platform writes
// (domain.Message.Speaker), stored with the message in every store. A post
// from outside carries it as inserted; every send of a step carries the
// one the runtime set on it (domain.Send.Speaker), a spawn's boot, a send
// to an actor and a timer to oneself alike; an outbox row keeps its own
// (domain.OutboxEvent.Speaker), and a binding's delivery of the row
// carries it, so a child's report speaks as who woke the child. The ledger
// shows it on the message and outbox rows, and a fork and an import carry
// it (the fork fixture's speakers, checked by ForkSession and
// ImportRoundTrip through ledgerShape).

var (
	alice = &domain.Speaker{Participant: "p1", Role: "user"}
	bob   = &domain.Speaker{Participant: "p2", Role: "agent"}
)

// testAMessageKeepsItsSpeaker: an inserted message reads back with its
// speaker, one without reads back with none, and a commit's sends to an
// actor keep theirs: the boot of a spawn, a message to the child, a timer
// to the sender itself.
func testAMessageKeepsItsSpeaker(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	said := userMsg(f, one, "hi", T0())
	said.Speaker = alice
	_, _, err := s.InsertMessage(ctx, said, T0())
	require.NoError(t, err)
	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "anon", T0()), T0())
	require.NoError(t, err)
	due, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	require.Len(t, due, 2)
	assert.Equal(t, alice, due[0].Speaker, "an inserted message keeps its speaker")
	assert.Nil(t, due[1].Speaker, "and one without has none")

	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, c.Due, 2)
	assert.Equal(t, alice, c.Due[0].Speaker, "a claim's batch carries it")

	sp := childSpawn(one, T0())
	sp.Speaker = bob
	child := sp.Spawn.Agent
	later := T0().Add(time.Minute)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Send: []domain.Send{sp}}}, T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{
			{To: domain.Address(child.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"go"}`), Speaker: bob},
			{To: domain.Address(one.ID), Type: string(domain.KindWake), Body: raw(`{"kind":"checkup"}`), At: later, Speaker: alice},
			{To: domain.Address(child.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"nobody"}`)},
		}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	got, err := s.PeekDue(ctx, child.ID, T0())
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, domain.KindBoot, got[0].Kind)
	assert.Equal(t, bob, got[0].Speaker, "a spawn's boot keeps the send's speaker")
	assert.Equal(t, bob, got[1].Speaker, "a send to an actor keeps it")
	assert.Nil(t, got[2].Speaker, "a send with none has none")
	timer, err := s.PeekDue(ctx, one.ID, later)
	require.NoError(t, err)
	require.Len(t, timer, 1)
	assert.Equal(t, domain.KindWake, timer[0].Kind)
	assert.Equal(t, alice, timer[0].Speaker, "a timer to oneself keeps it")
}

// testADeliveryCarriesItsEntrysSpeaker: a child's report, an entry of its
// own outbox with the speaker of the turn that sent it, reaches its parent
// through the spawn binding with that speaker; the ledger shows it on the
// outbox row and on the delivered message, and on nothing else.
func testADeliveryCarriesItsEntrysSpeaker(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnChild(t, s, f, one, T0())
	cc, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	report := domain.ReportSend(raw(`{"text":"done"}`))
	report.Speaker = bob
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: cc.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(cc.Due), Status: domain.AgentRunning, Done: true, Send: []domain.Send{report}}}, T0()))

	due, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	var got *domain.Message
	for i := range due {
		if due[i].Kind == domain.KindChildReport {
			got = &due[i]
		}
	}
	require.NotNil(t, got, "the spawn binding delivers the report")
	require.NotNil(t, got.Via)
	assert.Equal(t, bob, got.Speaker, "the delivery carries the entry's speaker")

	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var outbox, delivered bool
	for _, e := range all {
		switch {
		case e.Entry == "outbox" && e.Kind == string(domain.KindChildReport):
			outbox = true
			assert.Equal(t, bob, e.Speaker, "the outbox row shows its speaker")
		case e.Entry == "message" && e.Seq == got.Seq:
			delivered = true
			assert.Equal(t, bob, e.Speaker, "the delivered message shows it")
		default:
			assert.Nil(t, e.Speaker, "%s %s at %d has no speaker", e.Entry, e.Kind, e.Pos)
		}
	}
	assert.True(t, outbox)
	assert.True(t, delivered)
}

// testAForkKeepsTheSpeakers: a fork's copied messages read back with their
// speakers, a due one in the fork's inbox too (the ledger's rows are
// ForkSession's, through ledgerShape).
func testAForkKeepsTheSpeakers(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	said := userMsg(f, one, "hi", T0())
	said.Speaker = alice
	_, _, err := s.InsertMessage(ctx, said, T0())
	require.NoError(t, err)
	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	ids := map[string]string{f.one.ID: id("fone"), f.two.ID: id("ftwo")}
	binds, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	bids := map[string]string{}
	for _, b := range binds {
		bids[b.ID] = id("fbind")
	}
	cmd := domain.ForkCmd{From: s1ID, At: ledger[len(ledger)-1].Pos, NewID: beside(s1ID, id("fork")), AgentIDs: ids, BindingIDs: bids, By: "op-1"}
	_, err = s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	due, err := s.PeekDue(ctx, ids[f.one.ID], T0().Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, alice, due[0].Speaker, "the fork's copy keeps its speaker")
}

var speakerInboxScenarios = map[string]func(*testing.T, InboxStore){
	"AMessageKeepsItsSpeaker": testAMessageKeepsItsSpeaker,
}

var speakerBindingScenarios = map[string]func(*testing.T, BindingsStore){
	"ADeliveryCarriesItsEntrysSpeaker": testADeliveryCarriesItsEntrysSpeaker,
	"APostOutsideCarriesItsSpeaker":    testAPostOutsideCarriesItsSpeaker,
	"APostOutsideCarriesItsMessageID":  testAPostOutsideCarriesItsMessageID,
}

// testAPostOutsideCarriesItsSpeaker (defect pass P5): the speaker is the
// message's field alone, so the outside read's posted entry carries it as
// the field (OutsideEntry.Speaker), and a post nobody's participant made
// carries none.
func testAPostOutsideCarriesItsSpeaker(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	said := userMsg(f, one, "hi", T0())
	said.Speaker = alice
	_, _, err := s.InsertMessage(ctx, said, T0())
	require.NoError(t, err)
	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "anon", T0()), T0())
	require.NoError(t, err)
	out, err := s.OutsideSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var posted []domain.OutsideEntry
	for _, e := range out {
		if e.Entry == domain.OutsidePosted {
			posted = append(posted, e)
		}
	}
	require.Len(t, posted, 2)
	assert.Equal(t, alice, posted[0].Speaker, "a post carries its speaker")
	assert.Nil(t, posted[1].Speaker, "and one without has none")
}

// testAPostOutsideCarriesItsMessageID: the outside read's posted entry names
// the message it shows (OutsideEntry.MessageID, the id MessageByID answers
// by, and a post's 202 carries), so a reader of the outbox asks for that
// message; no other entry carries one.
func testAPostOutsideCarriesItsMessageID(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	said := userMsg(f, one, "hi", T0())
	seq, _, err := s.InsertMessage(ctx, said, T0())
	require.NoError(t, err)
	out, err := s.OutsideSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var posted int
	for _, e := range out {
		if e.Entry == domain.OutsidePosted {
			posted++
			assert.Equal(t, seq, e.Pos)
			assert.Equal(t, said.ID, e.MessageID, "a post carries its message's id")
			m, ok, err := s.MessageByID(ctx, s1ID, e.MessageID)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, seq, m.Seq, "the id names the same message")
			continue
		}
		assert.Empty(t, e.MessageID, "%s %s at %d carries no message id", e.Entry, e.Kind, e.Pos)
	}
	assert.Equal(t, 1, posted)
}

var speakerSessionScenarios = map[string]func(*testing.T, SessionsStore){
	"AForkKeepsTheSpeakers": testAForkKeepsTheSpeakers,
}
