package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The inbox cap, path by path (docs/model.md §2, "the inbox is bounded at the
// client door"; domain.MaxInbox, 1000 unprocessed rows): the cap is the
// client door's alone, InsertMessage. Every message a commit writes, or the
// kernel writes for a close, a terminate, a bounce or a child's event, is
// "bounded by the step" that wrote it (domain/bounds.go) and lands past the
// cap, in every store; a fork's or an import's copy carries the count it was
// made at and the door goes on refusing. The model says no more of the
// kernel's own paths, so these cases pin that the three stores agree.
//
// The cap is a constant, so the case must hold 1000 rows: it fills one inbox
// with one commit of MaxInbox sends (a thousand inserts at the door cost
// more) and runs every path against it, which still costs seconds on SQLite
// under the race detector (about what BoundsAreEnforced costs there).
var inboxCapScenarios = map[string]func(*testing.T, InboxStore){
	"InboxCapByPath": testInboxCapByPath,
}

func pendingOf(t *testing.T, s domain.Inbox, agent string) int {
	t.Helper()
	due, err := s.PeekDue(context.Background(), agent, T0().Add(48*time.Hour))
	require.NoError(t, err)
	return len(due)
}

// commitSends is one commit of a's, claimed and released, that writes out
// and consumes nothing; its error is the commit's.
func commitSends(t *testing.T, s turner, a domain.Agent, at time.Time, out domain.Step) error {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	out.Recorded = raw(`[]`)
	out.Done = true
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: out}, at)
	require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
	return err
}

func peerSend(to string, at time.Time) domain.Send {
	return domain.Send{To: domain.Address(to), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"x"}`), At: at}
}

func spawnChildNamed(t *testing.T, s turner, f forest, parent domain.Agent, now time.Time, name string) domain.Agent {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, parent.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: id(name), SessionID: f.session.ID, ParentID: parent.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: now.Add(time.Hour), CreatedAt: now}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: parent.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: child.ID, FromAgent: parent.ID, Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: now, CreatedAt: now})}}}, now))
	require.NoError(t, s.ReleaseLease(ctx, parent.ID, c.Agent.Epoch))
	got, err := s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
	return got
}

func testInboxCapByPath(t *testing.T, s InboxStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	kid := bootAgent(t, s, spawnChild(t, s, f, one, T0()), T0())

	// kid's inbox is full: one commit of its parent's
	fill := make([]domain.Send, domain.MaxInbox)
	for i := range fill {
		fill[i] = peerSend(kid.ID, time.Time{})
	}
	require.NoError(t, commitSends(t, s, one, T0(), domain.Step{Send: fill}))
	require.Equal(t, domain.MaxInbox, pendingOf(t, s, kid.ID))

	// past is a path that lands in kid's inbox: no error, delta more rows
	have := domain.MaxInbox
	past := func(path string, err error, delta int) {
		t.Helper()
		require.NoError(t, err, path)
		have += delta
		assert.Equal(t, have, pendingOf(t, s, kid.ID), "%s: the kernel's own write is not capped", path)
	}

	// the client door refuses, retryably, and stores nothing
	seq, _, err := s.InsertMessage(ctx, userMsg(f, kid, "x", T0()), T0())
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInboxFull), "%v", err)
	assert.True(t, domain.As(err).Retryable)
	assert.Zero(t, seq, "a refused insert has no seq")
	assert.Equal(t, have, pendingOf(t, s, kid.ID), "the refused insert stored nothing")
	// the cap is per actor: another's inbox takes the message the full one refused
	_, _, err = s.InsertMessage(ctx, userMsg(f, f.two, "x", T0()), T0())
	require.NoError(t, err, "the cap counts one actor's rows, not the session's")

	// a commit's send to another actor, now and delayed
	past("commit send to a child", commitSends(t, s, one, T0(), domain.Step{Send: []domain.Send{peerSend(kid.ID, time.Time{})}}), 1)
	past("commit delayed send to a child", commitSends(t, s, one, T0(), domain.Step{Send: []domain.Send{peerSend(kid.ID, T0().Add(time.Hour))}}), 1)

	// a fork and an import of the full session copy what is pending and the
	// door goes on refusing there (only the spawn's binding exists)
	led, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	fork := domain.ForkCmd{From: s1ID, At: led[len(led)-1].Pos, NewID: beside(s1ID, id("fork")), By: "op-1",
		AgentIDs:   map[string]string{f.one.ID: beside(s1ID, rawID("fag")), f.two.ID: beside(s1ID, rawID("fag")), kid.ID: beside(s1ID, rawID("fag"))},
		BindingIDs: map[string]string{domain.SpawnBindingID(kid.ID): beside(s1ID, rawID("fbind"))}}
	_, err = s.ForkSession(ctx, fork, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, have, pendingOf(t, s, fork.AgentIDs[kid.ID]), "a fork copies the unprocessed rows it was made at")
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("m"), SessionID: fork.NewID, ToAgent: fork.AgentIDs[kid.ID], Kind: domain.KindUserMsg, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeInboxFull), "the door refuses a fork's full inbox: %v", err)

	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Ledger: true, Outside: true, Bindings: true})
	require.NoError(t, err)
	arc := domain.Archive{Session: snap.Session, Head: snap.Head, Actors: snap.Agents, Bindings: snap.Bindings, Entries: snap.Entries, Outside: snap.Outside}
	for _, ag := range snap.Agents {
		own, err := s.ActorLedger(ctx, s1ID, ag.ID, 0, 0, false)
		require.NoError(t, err)
		arc.Index = append(arc.Index, domain.IndexRowsOf(ag.ID, own)...)
	}
	imp := importCmd(arc)
	_, err = s.ImportSession(ctx, imp, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, have, pendingOf(t, s, imp.AgentIDs[kid.ID]), "an import copies the unprocessed rows it was made at")
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("m"), SessionID: imp.NewID, ToAgent: imp.AgentIDs[kid.ID], Kind: domain.KindUserMsg, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeInboxFull), "the door refuses an import's full inbox: %v", err)

	// a commit's send to itself: now, a timer, the retry wake
	past("commit send to itself", commitSends(t, s, kid, T0(), domain.Step{Send: []domain.Send{peerSend(kid.ID, time.Time{})}}), 1)
	past("commit timer to itself", commitSends(t, s, kid, T0(), domain.Step{Send: []domain.Send{peerSend(kid.ID, T0().Add(time.Hour))}}), 1)
	past("commit retry wake to itself", commitSends(t, s, kid, T0(), domain.Step{Send: []domain.Send{domain.MessageSend(domain.Message{ID: id("retry"), SessionID: s1ID, ToAgent: kid.ID, FromAgent: kid.ID, Kind: domain.KindWake, Payload: raw(`{"kind":"retry","attempt":1}`), DeliverAt: T0().Add(time.Minute), CreatedAt: T0()})}}), 1)

	// kid's own children: a child that closes with a message of kid's
	// unread, then a send to it once closed, a child that closes by its own
	// commit, a child that reports
	g1 := bootAgent(t, s, spawnChildNamed(t, s, f, kid, T0(), "g1"), T0())
	require.NoError(t, commitSends(t, s, kid, T0(), domain.Step{Send: []domain.Send{peerSend(g1.ID, time.Time{})}}))
	_, err = s.KillSubtree(ctx, g1.ID, T0())
	past("kill of a child: its event, and a bounce of the message it never read", err, 2)
	past("bounce of a send to a closed child", commitSends(t, s, kid, T0(), domain.Step{Send: []domain.Send{peerSend(g1.ID, time.Time{})}}), 1)
	g2 := bootAgent(t, s, spawnChildNamed(t, s, f, kid, T0(), "g2"), T0())
	_, err = s.TerminateSubtree(ctx, g2.ID, T0())
	require.NoError(t, err)
	past("a child's own close (child_event)", commitSends(t, s, g2, T0(), domain.Step{Status: domain.AgentClosed}), 1)
	g3 := bootAgent(t, s, spawnChildNamed(t, s, f, kid, T0(), "g3"), T0())
	past("a child's report through its binding", commitSends(t, s, g3, T0(), domain.Step{Send: []domain.Send{domain.ReportSend(raw(`{"text":"hi"}`))}}), 1)

	// the kernel's terminate, of the actor and of its session
	_, err = s.TerminateSubtree(ctx, kid.ID, T0())
	past("terminate of the actor", err, 1)
	_, err = s.TerminateSession(ctx, s1ID, T0())
	require.NoError(t, err)
	assert.GreaterOrEqual(t, pendingOf(t, s, kid.ID), have, "terminate of the session writes nothing the cap refuses")
}
