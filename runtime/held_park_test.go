package runtime

import (
	"context"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// holdCall commits the holding step of a client call c1 as the loop does:
// the record in the state (and the projection the listing reads), and its
// timeout wake due at the call's expiry. It returns the wake's seq.
func (h *harness) holdCall(f forest, expires time.Time) int64 {
	h.t.Helper()
	ctx := context.Background()
	wakeID := id("wake")
	held := domain.WithHeld(raw(`{}`), &domain.HoldState{Calls: []domain.HeldCall{{CallID: "c1", Tool: "pick_delivery_slot", Reason: domain.HoldClient,
		Arguments: raw(`{}`), RequestedAt: h.clock.Now(), ExpiresAt: expires, Wake: wakeID}}})
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(h.t, err)
	require.True(h.t, ok)
	wake := domain.Message{ID: wakeID, SessionID: f.session.ID, ToAgent: f.root.ID, FromAgent: f.root.ID, Kind: domain.KindWake,
		Payload: raw(`{"kind":"call_timeout","call_id":"c1","text":"nobody answered pick_delivery_slot in time"}`), DeliverAt: expires, CreatedAt: h.clock.Now()}
	require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB,
		Out: domain.Step{Recorded: raw(`[]`), State: held, Projection: domain.ProjectAgent(held), Send: []domain.Send{domain.MessageSend(wake)}, Done: true}}, h.clock.Now()))
	require.NoError(h.t, h.coord.ReleaseLease(ctx, f.root.ID, c.Agent.Epoch))
	for _, m := range h.inbox(f.root.ID) {
		if m.ID == wakeID {
			return m.Seq
		}
	}
	h.t.Fatal("the timeout wake is not pending")
	return 0
}

// crashOnce is one answering turn that crashed before its first commit, as
// the runtime records one under onCrash retry: a non-final marker step that
// consumes nothing. The next claim resumes the epoch.
func (h *harness) crashOnce(f forest) {
	h.t.Helper()
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(h.t, err)
	require.True(h.t, ok)
	require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB,
		Out: domain.Step{Recorded: raw(`[]`), Send: crashMarker(c.Agent.Epoch, 1)}}, h.clock.Now()))
	require.NoError(h.t, h.coord.ReleaseLease(ctx, f.root.ID, c.Agent.Epoch))
}

func isPending(ms []domain.Message, seq int64) bool {
	for _, m := range ms {
		if m.Seq == seq {
			return true
		}
	}
	return false
}

func (h *harness) operatorUnpark(f forest) {
	h.t.Helper()
	_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{ID: id("unpark"), SessionID: f.session.ID, ToAgent: f.root.ID,
		Kind: domain.KindUnpark, Payload: raw(`{"by":"operator","reason":"max_retries"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()}, h.clock.Now())
	require.NoError(h.t, err)
}

// H8 (docs/held-calls.md §6): the turn that answers a held call crashes
// before its first commit until the actor is parked at max retries. The
// park consumed the batch: the answer, accepted at the door, was lost while
// the call stayed held. A held call's answer is not the park's to consume:
// it stays in the inbox, the call stays held and listed, and the turn after
// the unpark takes it.
func TestAMaxRetriesParkKeepsAHeldCallsAnswer(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":1}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.holdCall(f, h.clock.Now().Add(30*time.Minute))
	answer, _, err := h.coord.InsertMessage(context.Background(), domain.Message{ID: id("answer"), SessionID: f.session.ID, ToAgent: f.root.ID, Kind: domain.KindClientEvent,
		Payload: raw(`{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"fri"},"by":"ada"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()}, h.clock.Now())
	require.NoError(t, err)
	other := h.post(f, "hurry", h.clock.Now())
	h.crashOnce(f)

	h.start()
	h.node.Kick()
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "the max-retries park").Outcome)
	// The parked resident gives its lease back before anything is posted
	// to it: an unpark inserted while it is still on its way out is heard
	// by nobody (docs/wake-path.md O, W2), and under the fake timers no
	// poll comes to find it.
	require.Equal(t, f.root.ID, recv(t, h.hibernates, "the parked resident gives its lease back"))
	p, ok := h.parkRecord(f.root.ID)
	require.True(t, ok)
	require.Equal(t, "max_retries", p.Reason)
	inbox := h.inbox(f.root.ID)
	require.True(t, isPending(inbox, answer), "the accepted answer is not consumed by the park")
	assert.False(t, isPending(inbox, other), "the rest of the batch is, as before")
	a := h.agent(f.root.ID)
	require.Len(t, domain.Shown(a).Held, 1, "the call is still held and listed")

	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	h.operatorUnpark(f)
	// Two claimers, the unpark's notice and this Kick, and either may claim
	// first: whichever does, the other finds the actor leased or resident
	// and claims nothing (claimMu), and the behavior no longer fails, so
	// the unpark turn ends final and the turn after the unpark takes the answer. Both orders were
	// forced once (the Kick alone with DropWorkNotices, the notice alone
	// with no Kick): the same result.
	h.node.Kick()
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the unpark turn").Outcome)
	tc := recv(t, h.beh.started, "the turn after the unpark")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, answer, tc.Batch[0].Seq, "it takes the answer")
}

// H8's other half: the timeout wake was in the parked turn's batch too, and
// the park consumed it; nothing would ever time the call out. The wake is
// left with the call: after the unpark, however late, the call times out.
func TestAMaxRetriesParkKeepsAHeldCallsTimeout(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":1}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	wake := h.holdCall(f, h.clock.Now().Add(10*time.Minute))
	h.clock.Advance(11 * time.Minute) // the timeout is due: the answering turn takes it, and crashes
	h.crashOnce(f)

	h.start()
	h.node.Kick()
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "the max-retries park").Outcome)
	// The parked resident gives its lease back before anything is posted
	// to it: an unpark inserted while it is still on its way out is heard
	// by nobody (docs/wake-path.md O, W2), and under the fake timers no
	// poll comes to find it.
	require.Equal(t, f.root.ID, recv(t, h.hibernates, "the parked resident gives its lease back"))
	require.True(t, isPending(h.inbox(f.root.ID), wake), "the timeout wake is not consumed by the park")
	require.Len(t, domain.Shown(h.agent(f.root.ID)).Held, 1, "the call is still held")

	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	h.clock.Advance(24 * time.Hour)
	h.operatorUnpark(f)
	// Two claimers, the unpark's notice and this Kick, and either may claim
	// first: whichever does, the other finds the actor leased or resident
	// and claims nothing (claimMu), and the behavior no longer fails, so
	// the unpark turn ends final and the turn after the unpark takes the timeout. Both orders were
	// forced once (the Kick alone with DropWorkNotices, the notice alone
	// with no Kick): the same result.
	h.node.Kick()
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the unpark turn").Outcome)
	tc := recv(t, h.beh.started, "the turn after the unpark")
	require.Len(t, tc.Batch, 1)
	id, ok := domain.IsCallTimeout(tc.Batch[0])
	assert.True(t, ok && id == "c1", "it takes the timeout: the call times out")
}

// The park keeps exactly what settles a call the actor holds, wherever it
// sits in the batch: the answer for the held call is left, after a message
// of another kind as well as before one, and an answer for a call the actor
// does not hold (it settles nothing) is consumed with the rest.
func TestAMaxRetriesParkKeepsOnlyWhatSettlesAHeldCall(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":1}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.holdCall(f, h.clock.Now().Add(30*time.Minute))
	answerFor := func(callID string) int64 {
		seq, _, err := h.coord.InsertMessage(context.Background(), domain.Message{ID: id("answer"), SessionID: f.session.ID, ToAgent: f.root.ID, Kind: domain.KindClientEvent,
			Payload: raw(`{"subtype":"call_answer","call_id":"` + callID + `","kind":"result","result":{"slot":"fri"},"by":"ada"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()}, h.clock.Now())
		require.NoError(t, err)
		return seq
	}
	first := h.post(f, "hurry", h.clock.Now()) // ahead of the answer in the batch
	answer := answerFor("c1")
	stale := answerFor("c9") // no call c9 is held
	h.crashOnce(f)

	h.start()
	h.node.Kick()
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "the max-retries park").Outcome)
	require.Equal(t, f.root.ID, recv(t, h.hibernates, "the parked resident gives its lease back"))
	inbox := h.inbox(f.root.ID)
	assert.True(t, isPending(inbox, answer), "the held call's answer is left, though a message of another kind came first")
	assert.False(t, isPending(inbox, first), "the rest of the batch is consumed")
	assert.False(t, isPending(inbox, stale), "an answer that settles nothing is consumed")
}
