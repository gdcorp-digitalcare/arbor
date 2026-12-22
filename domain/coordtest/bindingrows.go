package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a binding delivers and what the outside reads, which the mutation
// triage of store/memory/coordination.go (2026-11-15) found no case
// asserting: a definition binding with descendants, a binding made at a
// position, the first row of a ledger, an advanced clock's fact, and the
// boundaries of the outside read.
var bindingRowScenarios = map[string]func(*testing.T, BindingsStore){
	"BindingDefinitionWithDescendantsHearsAChild":      testBindingDefinitionWithDescendantsHearsAChild,
	"ABindingMadeAtAPositionDeliversOnlyWhatFollowsIt": testABindingMadeAtAPositionDeliversOnlyWhatFollowsIt,
	"TheFirstRowOfALedgerIsDeliveredAndRead":           testTheFirstRowOfALedgerIsDeliveredAndRead,
	"AnAdvancedClocksFactReachesTheSessionsBindings":   testAnAdvancedClocksFactReachesTheSessionsBindings,
	"OutsideReadsKeepTheirBoundaries":                  testOutsideReadsKeepTheirBoundaries,
}

// testBindingDefinitionWithDescendantsHearsAChild: a binding on a definition
// with its descendants hears the subtree of every root of that definition: a
// child's entry arrives, one level down.
func testBindingDefinitionWithDescendantsHearsAChild(t *testing.T, s BindingsStore) {
	f := tapForest(t, s, id("ses"), domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindDefinition, Definition: "one", Descendants: true},
		Types: []string{"progress"}, Made: domain.MadeByDefinition})
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	kid := bootAgent(t, s, spawnChild(t, s, f, one, T0()), T0())
	emit(t, s, kid, T0(), out("progress", `{"n":1}`), out("other", `{}`))
	got := delivered(t, s, two.ID, T0())
	require.Equal(t, []string{"outbox:progress"}, deliveryKinds(got), "the child's entry, by type")
	assert.Equal(t, 1, got[0].Via.Depth, "one level below the root it watches")
	assert.Equal(t, kid.ID, got[0].FromAgent)
}

// testABindingMadeAtAPositionDeliversOnlyWhatFollowsIt: a subscription made
// with a position of its own starts there and delivers nothing at its making,
// the entries past the position already written included; what is written
// after it is delivered when it is past the binding's position and not
// before.
func testABindingMadeAtAPositionDeliversOnlyWhatFollowsIt(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	one := bootAgent(t, s, f.one, T0())
	kid := bootAgent(t, s, spawnChild(t, s, f, one, T0()), T0())
	emit(t, s, kid, T0(), out("reply", `{"n":1}`))
	emit(t, s, kid, T0(), out("reply", `{"n":2}`))
	rows, err := s.LedgerSince(ctx, f.session.ID, 0, 0)
	require.NoError(t, err)
	var replies []int64
	for _, r := range rowsOfEntry(rows, "outbox") {
		if r.Kind == "reply" {
			replies = append(replies, r.Pos)
		}
	}
	require.Len(t, replies, 2)
	behind := domain.Binding{ID: id("sub"), Session: f.session.ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: kid.ID}, Types: []string{"reply"},
		Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior, Position: replies[0]}
	ahead := behind
	ahead.ID, ahead.Position = id("sub"), 1<<40
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Subscribe: []domain.Binding{behind, ahead}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	assert.Empty(t, delivered(t, s, one.ID, T0()), "nothing is delivered at the making of a binding that has a position")

	emit(t, s, kid, T0(), out("reply", `{"n":3}`))
	got := delivered(t, s, one.ID, T0())
	require.Len(t, got, 1, "the entry written after it, by the binding behind it only")
	assert.Equal(t, behind.ID, got[0].Via.Binding)
	assert.JSONEq(t, `{"n":3}`, string(got[0].Payload))
}

// testTheFirstRowOfALedgerIsDelivered: a session that has written nothing but
// a participant's join has that fact for its first row; a binding made
// with history delivers it, and the events read finds it.
func testTheFirstRowOfALedgerIsDeliveredAndRead(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	f.session.Participants = []domain.Participant{{ID: "p1", Role: "customer", Subject: domain.SessionTokenSubject(f.session.ID), Audience: domain.AudienceAnonymous, JoinedAt: T0()}}
	b := domain.Binding{ID: id("bind"), Session: f.session.ID, Source: domain.BindingSource{Kind: domain.BindSession}, Types: domain.SessionFactTypes(),
		Target: domain.BindingTarget{Actor: f.one.ID}, Made: domain.MadeByDefinition}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, nil, []domain.Binding{b}))
	got := delivered(t, s, f.one.ID, T0())
	require.Equal(t, []string{"event:participant_joined"}, deliveryKinds(got), "the join, though nothing was written before it")
	events, err := s.LedgerEvents(ctx, f.session.ID, []string{domain.LedgerEventParticipantJoined}, 0, 0)
	require.NoError(t, err)
	require.Len(t, events, 1)
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{f.session.ID}, EventKinds: []string{domain.LedgerEventParticipantJoined}})
	require.NoError(t, err)
	assert.Len(t, snap.Events, 1, "and the snapshot's events, from the first row")
}

// testAnAdvancedClocksFactReachesTheSessionsBindings: the clock_advanced fact
// is written in the advance's own write, so the session's bindings match
// it; a timer its sender withdrew is not moved, nor counted among those it
// made due.
func testAnAdvancedClocksFactReachesTheSessionsBindings(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	tap := domain.Binding{ID: id("bind"), Session: f.session.ID, Source: domain.BindingSource{Kind: domain.BindSession}, Types: []string{domain.LedgerEventClockAdvanced},
		Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByDefinition, StartNow: true}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{tap}))
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())

	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	wid := id("wake")
	hour := T0().Add(time.Hour)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{{To: domain.Address(one.ID), Type: string(domain.KindWake), Body: raw(`{"kind":"call_timeout"}`), At: hour, ID: wid}}}}, T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Withdraw: []string{wid}, Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	seq := messageSeq(t, s, f.session.ID, wid, hour)

	work := watchWork(t, s)
	adv, err := s.AdvanceClock(ctx, f.session.ID, 2*time.Hour, T0())
	require.NoError(t, err)
	assert.Equal(t, domain.ClockAdvance{Offset: 2 * time.Hour, Due: 0}, adv, "a withdrawn timer is not made due")
	got := delivered(t, s, two.ID, T0())
	require.Equal(t, []string{"event:clock_advanced"}, deliveryKinds(got), "the fact reaches the binding in the advance's own write")
	awaitWork(t, work, two.ID)
	row := messageRow(t, s, f.session.ID, seq)
	require.NotNil(t, row.DeliverAt)
	assert.True(t, row.DeliverAt.Equal(hour), "the withdrawn timer's due is as it was: %v", row.DeliverAt)
}

// testOutsideReadsKeepTheirBoundaries: the read of the outside is paged by a
// position that is exclusive for every kind of row it holds (a fact, a post,
// a stream's entry), is cut by a limit of one and not by a limit past its
// rows, and holds nothing an actor said to another actor, nor a fact an
// actor published, however the kind is spelled.
func testOutsideReadsKeepTheirBoundaries(t *testing.T, s BindingsStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	f.session.Participants = []domain.Participant{{ID: "p1", Role: "customer", Subject: domain.SessionTokenSubject(f.session.ID), Audience: domain.AudienceAnonymous, JoinedAt: T0()}}
	tap := domain.Binding{ID: id("bind"), Session: f.session.ID, Source: domain.BindingSource{Kind: domain.BindSession},
		Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByDefinition}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{tap}))
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	kid := bootAgent(t, s, spawnChild(t, s, f, one, T0()), T0())

	_, _, err := s.InsertMessage(ctx, userMsg(f, one, "hello", T0()), T0())
	require.NoError(t, err)
	// an event no actor wrote, of a kind a client posts: delivered to the tap, never read as a post
	require.NoError(t, s.AppendEvents(ctx, f.session.ID, []domain.LedgerEvent{{Kind: string(domain.KindClientEvent), Payload: raw(`{}`)}}, T0()))
	// what actors say: a peer message of a client's kind, a fact of a session fact's kind
	emit(t, s, one, T0(), domain.Send{To: domain.Address(kid.ID), Type: string(domain.KindUserMsg), Body: raw(`{"text":"between actors"}`)},
		fact(domain.LedgerEventParticipantJoined, `{}`), out("status", `{}`))
	emit(t, s, kid, T0(), out("progress", `{}`))
	_ = two

	all, err := s.OutsideSince(ctx, f.session.ID, 0, 0)
	require.NoError(t, err)
	kinds := make([]string, 0, len(all))
	for _, e := range all {
		kinds = append(kinds, e.Entry+":"+e.Kind)
	}
	assert.Equal(t, []string{"fact:participant_joined", "posted:user_msg", "emitted:status"}, kinds,
		"the creator's join, the client's post, the root's stream: no message between actors, no fact an actor published, no delivery of a session event")

	for i, e := range all {
		rest, err := s.OutsideSince(ctx, f.session.ID, e.Pos, 0)
		require.NoError(t, err)
		if i+1 == len(all) {
			assert.Empty(t, rest, "after the last row")
			continue
		}
		assert.Equal(t, all[i+1:], rest, "after %s at %d: the row at the position is not read again", e.Entry, e.Pos)
	}
	one1, err := s.OutsideSince(ctx, f.session.ID, 0, 1)
	require.NoError(t, err)
	assert.Equal(t, all[:1], one1, "a limit of one")
	wide, err := s.OutsideSince(ctx, f.session.ID, 0, 100)
	require.NoError(t, err)
	assert.Equal(t, all, wide, "a limit past the rows")
}
