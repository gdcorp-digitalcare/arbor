package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a commit's path reads in two statements (docs/tasks.md K-19): the
// check that a binding's id is free, run by every write that makes
// bindings, and the reason a session that closes was ended. The Postgres
// store reads each by a key now; these cases hold what every store
// answers, whichever way it reads: the code of the refusal and the id it
// names, from each way a binding comes in, and the terminate whose reason
// the close records.

// bindingTo is a binding of the session's first root to its second, the
// shape every case here makes.
func bindingTo(f forest, bid string) domain.Binding {
	return domain.Binding{ID: bid, Session: f.session.ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: f.one.ID},
		Types: []string{"reply"}, Target: domain.BindingTarget{Actor: f.two.ID}, Made: domain.MadeByDefinition}
}

// refusedAsTaken asserts err is conflict.duplicate and names the id.
func refusedAsTaken(t *testing.T, err error, bid, how string) {
	t.Helper()
	require.Error(t, err, how)
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "%s: %v", how, err)
	assert.Contains(t, err.Error(), bid, "%s: the refusal names the id", how)
}

// testABindingIDTakenOrRepeatedIsRefusedWhereverItComesIn: a binding id that
// another session's binding holds, or that is repeated in what one write
// makes, is conflict.duplicate naming the id, from a session's create, from
// a spawn's bindings, from a subscription, from a spawn and a subscription
// that share one, from a repeat within a spawn's bindings and from an
// instance's; and nothing of the refused write stands. (A fork's and an
// import's are ForkAndImportRefuseATakenBindingID, a subscription's own
// ASubscriptionWhoseIDIsTakenIsRefused, a repeat within a create's
// CreateRefuses…; the code alone.)
func testABindingIDTakenOrRepeatedIsRefusedWhereverItComesIn(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	holder := newForest(id("ses"))
	taken := id("taken")
	require.NoError(t, s.CreateSession(ctx, holder.session, []domain.Agent{holder.one, holder.two},
		[]domain.Message{boot(holder, holder.one), boot(holder, holder.two)}, []domain.Binding{bindingTo(holder, taken)}))

	// a session's create
	g := newForest(id("ses"))
	refusedAsTaken(t, s.CreateSession(ctx, g.session, []domain.Agent{g.one, g.two},
		[]domain.Message{boot(g, g.one), boot(g, g.two)}, []domain.Binding{bindingTo(g, taken)}), taken, "a create")
	_, err := s.GetSession(ctx, g.session.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "no session of the refused create: %v", err)

	f := createForest(t, s, id("ses"))
	one := bootAgent(t, s, f.one, T0())
	kid := spawnChild(t, s, f, one, T0())
	mine := func(bid string) domain.Binding {
		b := bindingTo(f, bid)
		b.Source.Actor, b.Target.Actor = one.ID, ""
		b.Types, b.StartNow = []string{"reply"}, true
		return b
	}
	spawnWith := func(name string, binds ...domain.Binding) (domain.Agent, domain.Send) {
		c := domain.Agent{ID: id(name), SessionID: f.session.ID, ParentID: one.ID, DefinitionURN: "care:researcher:1",
			Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(6 * time.Hour), CreatedAt: T0()}
		return c, domain.SpawnSend(c, domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: c.ID, FromAgent: one.ID,
			Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}, binds...)
	}
	commit := func(out domain.Step) error {
		c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		out.Recorded, out.Done = raw(`[]`), true
		err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: out}, T0())
		require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
		return err
	}
	nothingSpawned := func(a domain.Agent, how string) {
		t.Helper()
		_, err := s.GetAgent(ctx, a.ID)
		assert.True(t, domain.HasCode(err, "not_found.agent"), "%s: the refused commit spawned nothing: %v", how, err)
	}

	// a spawn's bindings: an id another session holds, and one repeated
	child, send := spawnWith("kid", mine(taken))
	refusedAsTaken(t, commit(domain.Step{Send: []domain.Send{send}}), taken, "a spawn")
	nothingSpawned(child, "a spawn")
	again := id("again")
	child, send = spawnWith("kid", mine(again), mine(again))
	refusedAsTaken(t, commit(domain.Step{Send: []domain.Send{send}}), again, "a spawn that repeats one")
	nothingSpawned(child, "a spawn that repeats one")

	// a subscription of the behavior's own: an id another session holds
	sub := func(bid string) domain.Binding {
		return domain.Binding{ID: bid, Session: f.session.ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: kid.ID},
			Types: []string{"reply"}, Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior}
	}
	refusedAsTaken(t, commit(domain.Step{Subscribe: []domain.Binding{sub(taken)}}), taken, "a subscription")

	// a spawn and a subscription of one commit that share an id
	both := id("both")
	child, send = spawnWith("kid", mine(both))
	refusedAsTaken(t, commit(domain.Step{Send: []domain.Send{send}, Subscribe: []domain.Binding{sub(both)}}), both, "a spawn and a subscription that share one")
	nothingSpawned(child, "a spawn and a subscription that share one")

	// an instance's bindings
	inst := instance(f, "assist", "k", bindingTo(f, taken))
	inst.Bindings[0].Target.Actor = inst.Agent.ID
	_, created, err := s.EnsureRootInstance(ctx, inst, T0())
	refusedAsTaken(t, err, taken, "an instance")
	assert.False(t, created)
	_, err = s.GetAgent(ctx, inst.Agent.ID)
	assert.True(t, domain.HasCode(err, "not_found.agent"), "no instance of the refused write: %v", err)

	// and an id nobody holds is accepted, in each of the ways
	free := id("free")
	child, send = spawnWith("kid", mine(free))
	require.NoError(t, commit(domain.Step{Send: []domain.Send{send}}), "a free id")
	_, err = s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
}

// endRoots ends a session whose roots both ran: its own terminate, then
// each root closed in turn.
func endRoots(t *testing.T, s SessionsStore, f forest) domain.Session {
	t.Helper()
	ctx := context.Background()
	at := T0().Add(2 * time.Hour)
	_, err := s.TerminateSession(ctx, f.session.ID, at)
	require.NoError(t, err)
	for _, a := range []domain.Agent{f.two, f.one} {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, at)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, at))
	}
	got := sessionRow(t, s, f.session.ID)
	require.Equal(t, domain.SessionClosed, got.Status)
	require.NotNil(t, got.Outcome, "the close writes an outcome")
	return got
}

// testTheReasonASessionEndedIsTheEntryRootsFirstTerminate: a session that
// closes with no outcome staged records the first terminate its entry root
// heard (by arrival, whoever sent it): not another actor's, however much
// older, and not a later one of its own; a first one with no reason
// records a crash, whatever a later one says.
func testTheReasonASessionEndedIsTheEntryRootsFirstTerminate(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	term := func(f forest, to domain.Agent, reason string) {
		t.Helper()
		_, _, err := s.InsertMessage(ctx, domain.Message{ID: id("t"), SessionID: f.session.ID, ToAgent: to.ID, Kind: domain.KindTerminate,
			Payload: raw(reason), DeliverAt: T0(), CreatedAt: T0()}, T0())
		require.NoError(t, err)
	}

	// another actor's terminate is older; the entry root's first is its own
	f := createForest(t, s, id("ses"))
	one, two := bootAgent(t, s, f.one, T0()), bootAgent(t, s, f.two, T0())
	term(f, two, `{"reason":"failed"}`)
	term(f, one, `{"reason":"resolved"}`)
	term(f, one, `{"reason":"max_lifetime"}`)
	assert.Equal(t, domain.EndReasonResolved, endRoots(t, s, f).Outcome.EndReason, "the entry root's first terminate")

	// a first terminate with no reason is a crash, whatever follows
	g := createForest(t, s, id("ses"))
	bootAgent(t, s, g.two, T0())
	gone := bootAgent(t, s, g.one, T0())
	term(g, gone, `{}`)
	term(g, gone, `{"reason":"resolved"}`)
	assert.Equal(t, domain.EndReasonCrashed, endRoots(t, s, g).Outcome.EndReason, "a first terminate with no reason")
}
