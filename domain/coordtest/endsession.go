package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// testARootEndsItsSession: a root whose definition declares that it ends
// its own session (domain.AddressEndSession on its row, model.md §7.5)
// commits, in one step, its outcome, a terminate to every other live root
// and its own closing. The kernel closes each terminated root and its
// subtree as it closes a child; the session closes in the write that ends
// its last actor, with the root's outcome and the lifecycle calls a close
// owes. A message of any other kind to a root it holds no address of is
// refused, and a root without the declaration may not terminate another.
func testARootEndsItsSession(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	f.session.Params = raw(usesParams)
	f.session.Partition = "ashfall"
	f.session.Revision = 3
	f.one.Granted = domain.RootGrants(f.one, domain.AgentDef{EndsSession: true})
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	child := spawnChild(t, s, f, two, T0())
	require.Equal(t, []domain.Address{domain.AddressEndSession}, one.Granted, "the row keeps its grant")

	// a root without the declaration terminates no other root
	c2, ok, err := s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c2.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true,
		Send: []domain.Send{domain.TerminateSend(one.ID)}}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "an ordinary root: %v", err)
	require.NoError(t, s.ReleaseLease(ctx, two.ID, c2.Agent.Epoch))

	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	// the grant reaches the session with terminate alone
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true,
		Send: []domain.Send{{To: domain.Address(two.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"hi"}`)}}}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "a message of another kind: %v", err)

	now := T0().Add(time.Minute)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due),
		Status: domain.AgentClosing, Done: true, Send: []domain.Send{
			domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: domain.KindOutcome, Payload: raw(`{"status":"succeeded","end_reason":"resolved","summary":"ticket filed"}`)}),
			domain.TerminateSend(two.ID),
			domain.MessageSend(domain.Message{ID: id("t"), SessionID: s1ID, ToAgent: one.ID, FromAgent: one.ID, Kind: domain.KindTerminate, Payload: raw(`{"reason":"resolved"}`), DeliverAt: now, CreatedAt: now}),
		}}}, now))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	for _, a := range []domain.Agent{one, two, child} {
		got, err := s.GetAgent(ctx, a.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.AgentClosing, got.Status, "%s closes: the root itself, the root it terminated, that root's subtree", a.ID)
	}
	assert.Empty(t, owedCalls(t, s, s1ID), "a session not yet closed owes nothing")

	// each runs its final turn; the last one closes the session
	for i, a := range []domain.Agent{child, two, one} {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, now)
		require.NoError(t, err)
		require.True(t, ok, "%s is claimable for its final turn", a.ID)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due),
			Status: domain.AgentClosed, Done: true}}, now))
		ses, err := s.GetSession(ctx, s1ID)
		require.NoError(t, err)
		if i < 2 {
			assert.Equal(t, domain.SessionRunning, ses.Status, "still running while %s is not closed", one.ID)
			continue
		}
		assert.Equal(t, domain.SessionClosed, ses.Status, "closed in the write that ends its last actor")
	}
	assert.Equal(t, owedFor(s1ID, domain.ModuleSessionClosed), withoutIDs(t, owedCalls(t, s, s1ID)), "the close owes what any close owes")
	outcomes := outcomeRows(t, s, s1ID)
	require.Len(t, outcomes, 1, "the root's outcome stands alone")
	assert.JSONEq(t, `{"status":"succeeded","end_reason":"resolved","summary":"ticket filed"}`, string(outcomes[0].Payload))
}

// testAnEndReachesARootOpenedAfterItsRead: the end is decided where it is
// atomic (domain.EndSessionSend, ExpandEndSession). The ending root reads
// the session's rows, an instanced root opens, and only then the end
// commits: the commit's terminates are the rows as the commit finds them,
// so the late root closes with the rest, its terminate is the ending
// root's message, and a root that ends nothing may not send one.
func testAnEndReachesARootOpenedAfterItsRead(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	f.one.Granted = domain.RootGrants(f.one, domain.AgentDef{EndsSession: true})
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	child := spawnChild(t, s, f, one, T0())

	// a root that does not end its session holds no @end-session
	c2, ok, err := s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c2.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true,
		Send: []domain.Send{domain.EndSessionSend("")}}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "an ordinary root: %v", err)
	require.NoError(t, s.ReleaseLease(ctx, two.ID, c2.Agent.Epoch))

	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	read, err := s.ListAgents(ctx, f.session.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{two.ID, child.ID}, domain.EndSessionTargets(one, read), "what the ending turn read")

	late, created, err := s.EnsureRootInstance(ctx, instance(f, "assist", "p9"), T0().Add(time.Second))
	require.NoError(t, err)
	require.True(t, created)

	now := T0().Add(time.Minute)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due),
		Status: domain.AgentClosing, Done: true, Send: []domain.Send{
			domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: domain.KindOutcome, Payload: raw(`{"status":"succeeded","end_reason":"resolved"}`)}),
			domain.TerminateSend(two.ID), // one the turn named itself is not sent twice
			domain.EndSessionSend(""),
			domain.MessageSend(domain.Message{ID: id("t"), SessionID: f.session.ID, ToAgent: one.ID, FromAgent: one.ID, Kind: domain.KindTerminate, Payload: raw(`{"reason":"resolved"}`), DeliverAt: now, CreatedAt: now}),
		}}}, now))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	for _, a := range []domain.Agent{one, two, child, late} {
		got, err := s.GetAgent(ctx, a.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.AgentClosing, got.Status, "%s closes, the root opened after the read among them", a.ID)
	}
	for _, a := range []domain.Agent{two, child, late} {
		due, err := s.PeekDue(ctx, a.ID, now)
		require.NoError(t, err)
		var from []string
		for _, m := range due {
			if m.Kind == domain.KindTerminate {
				from = append(from, m.FromAgent)
			}
		}
		assert.Equal(t, []string{one.ID}, from, "%s hears one terminate, the ending root's", a.ID)
	}
	due, err := s.PeekDue(ctx, late.ID, now)
	require.NoError(t, err)
	var ids []string
	for _, m := range due {
		if m.Kind == domain.KindTerminate {
			ids = append(ids, m.ID)
		}
	}
	assert.Equal(t, []string{domain.EndSessionSendID(one.ID, c.Agent.Epoch, 1, 2, late.ID)}, ids, "the id every store gives it")
}

// testSendIDsAreNumberedBeforeTheEndExpands: a send the commit left without
// an id is numbered by its place among the sends as the step wrote them
// (domain.SendID), whatever an end before it expands to under the store's
// lock, so the id is the same in every store and does not depend on how
// many roots the end reached.
func testSendIDsAreNumberedBeforeTheEndExpands(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := newForest(id("ses"))
	f.one.Granted = domain.RootGrants(f.one, domain.AgentDef{EndsSession: true})
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	spawnChild(t, s, f, one, T0()) // a third target: the end expands to two terminates, the child's among them

	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	now := T0().Add(time.Minute)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due),
		Status: domain.AgentClosing, Done: true, Send: []domain.Send{
			domain.EndSessionSend(""),
			domain.MessageSend(domain.Message{SessionID: f.session.ID, ToAgent: one.ID, FromAgent: one.ID, Kind: domain.KindWake, Payload: raw(`{"kind":"after"}`), DeliverAt: now, CreatedAt: now}),
		}}}, now))

	due, err := s.PeekDue(ctx, one.ID, now)
	require.NoError(t, err)
	var ids []string
	for _, m := range due {
		if m.Kind == domain.KindWake {
			ids = append(ids, m.ID)
		}
	}
	assert.Equal(t, []string{domain.SendID(one.ID, c.Agent.Epoch, 1, 1)}, ids, "the wake is the step's second send, the end's terminates notwithstanding")
}
