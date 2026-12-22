package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// parkRecord is the agent's park: ok when its status is parked, with the
// facts of its last park ledger event (domain.Park). Nothing is read from
// the state.
func (h *harness) parkRecord(agentID string) (domain.Park, bool) {
	h.t.Helper()
	a := h.agent(agentID)
	if a.Status != domain.AgentParked {
		return domain.Park{}, false
	}
	return domain.LastParks(h.parkEvents(a.SessionID))[agentID], true
}

// ---- a park is a status ---------------------------------------------------------

// A crash under onCrash: park sets the status to parked in the same commit
// as the park ledger event, which carries the facts: reason, the error, the
// step, when. The behavior's own state is untouched and carries nothing
// about the park. (This replaces TestParkWritesTheParkRecord: the park was a
// record in the state and the status stayed running.)
func TestParkSetsTheStatus(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)

	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentParked, a.Status)
	assert.JSONEq(t, `{"n":0}`, string(a.State), "the behavior's state is untouched, and carries no record")
	p, ok := h.parkRecord(f.root.ID)
	require.True(t, ok)
	assert.Equal(t, "crash", p.Reason)
	assert.Equal(t, "boom", p.Error)
	assert.Equal(t, 1, p.Step)
	assert.True(t, h.clock.Now().Equal(p.At))
	assert.True(t, p.Final())

	events := h.parkEvents(f.session.ID)
	require.Len(t, events, 1, "the status and the event land together")
	var payload map[string]any
	require.NoError(t, json.Unmarshal(events[0].Payload, &payload))
	assert.Equal(t, p.Error, payload["error"])
	assert.Equal(t, p.Reason, payload["reason"])
}

// The park that spends lifetime.max_retries says so in plain words: never
// "budget", which is money (§10).
func TestMaxRetriesParkSaysNoRetriesLeft(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":1}`)
	f := h.createForest(mods)
	h.bootDirect(f)

	ctx := context.Background()
	seq := h.post(f, "hi", h.clock.Now())
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}, Send: crashMarker(c.Agent.Epoch, 1)}}, h.clock.Now()))
	require.NoError(t, h.coord.ReleaseLease(ctx, f.root.ID, c.Agent.Epoch))

	h.start()
	h.node.Kick()
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)

	want := "crashed 1 times; no retries left (lifetime.max_retries = 1)"
	p, ok := h.parkRecord(f.root.ID)
	require.True(t, ok)
	assert.Equal(t, "max_retries", p.Reason)
	assert.Equal(t, want, p.Error)
	events := h.parkEvents(f.session.ID)
	require.Len(t, events, 1)
	assert.Contains(t, string(events[0].Payload), want)
	assert.NotContains(t, string(events[0].Payload), "budget")
}

// ---- a parked agent is not claimable: it stays parked until terminated -----

// parkRoot runs one turn that crashes under onCrash: park and waits for the
// parked agent to be handed back (it is not held as an idle resident).
func (h *harness) parkRoot(f forest) domain.Park {
	h.t.Helper()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "hi", h.clock.Now())
	recv(h.t, h.beh.started, "Receive")
	recv(h.t, h.beh.steps, "step 1")
	assert.Equal(h.t, exitParked, recv(h.t, h.turnEnds, "park").Outcome)
	assert.Equal(h.t, f.root.ID, recv(h.t, h.hibernates, "a parked agent gives its lease back at once"))
	p, ok := h.parkRecord(f.root.ID)
	require.True(h.t, ok)
	return p
}

// A parked agent is not claimable (model.md §7.2): the next message
// addressed to it, by notice or by the poll, does not claim it, and it
// stays parked. This replaces the earlier contract
// (TestAUserMessageClaimsAParkedAgent: the next message claimed a parked
// agent and ran a fresh turn, which re-crashed on every message for a
// deterministic failure). An explicit unpark waits for session upgrade
// (docs/tasks.md §9).
func TestTheNextMessageDoesNotClaimAParkedAgent(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	first := h.parkRoot(f)
	assert.Equal(t, 0, h.node.Residents(), "not held as a resident")
	h.beh.set(func(b *fakeBehavior) { b.fail = nil })

	seq := h.post(f, "again", h.clock.Now()) // a notice
	h.report(f, id("child"))                 // a child's report, also a notice
	h.node.Kick()                            // and the poll
	h.stop()                                 // every claim attempt has run

	assert.Empty(t, h.beh.started, "no turn: a parked agent is not claimed by the next message")
	a := h.agent(f.root.ID)
	assert.Empty(t, a.LeaseHolder, "no lease")
	assert.EqualValues(t, 2, a.Epoch, "no claim since the park (boot was 1, the parked turn 2)")
	again, ok := h.parkRecord(f.root.ID)
	require.True(t, ok, "still parked")
	assert.Equal(t, first, again)
	require.Len(t, h.parkEvents(f.session.ID), 1)
	inbox := h.inbox(f.root.ID)
	require.Len(t, inbox, 2, "what was addressed to it waits, unprocessed")
	assert.Equal(t, seq, inbox[0].Seq)
}

// A terminate claims a parked agent and runs the closing path: parked ->
// closing (the store's terminate) -> closed (the final step), and the parent
// hears of the close as a child_event.
func TestATerminateClosesAParkedChild(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{child: true, modules: parked()})
	h.bootDirect(f)
	h.start()
	h.parkRoot(f)
	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true})

	_, err := h.coord.TerminateSubtree(context.Background(), f.root.ID, h.clock.Now())
	require.NoError(t, err)
	tc := recv(t, h.beh.started, "Receive on the terminate")
	assert.Equal(t, domain.AgentClosing, tc.Agent.Status, "the terminate moved it from parked to closing")
	assert.Empty(t, unfinishedOf(t, tc))
	var kinds []domain.MessageKind
	for _, m := range tc.Batch {
		kinds = append(kinds, m.Kind)
	}
	assert.Contains(t, kinds, domain.KindTerminate)
	recv(t, h.beh.steps, "the closing step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "closed").Outcome)

	a := h.agent(f.root.ID)
	assert.Equal(t, domain.AgentClosed, a.Status)
	var events []string
	for _, m := range h.inbox(f.parent.ID) {
		if m.Kind == domain.KindChildEvent {
			events = append(events, payloadOf(t, m)["event"].(string))
		}
	}
	assert.Equal(t, []string{"parked", string(domain.ChildEventClosed)}, events, "the parent heard of the park, then of the close")
}

// A parked root does not keep its session alive: the sweeper works on the
// row's timestamps, not on the wake policy, so lifetime.max still
// terminates it, the terminate claims it, and the session closes with its
// outcome.
func TestTheSweeperClosesAParkedRoot(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.parkRoot(f)
	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true})

	h.clock.Advance(6 * time.Hour) // the root's max_lifetime_at
	h.node.Sweep()
	recv(t, h.beh.started, "Receive on the sweeper's terminate")
	recv(t, h.beh.steps, "the closing step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "closed").Outcome)

	assert.Equal(t, domain.AgentClosed, h.agent(f.root.ID).Status)
	ses, err := h.coord.GetSession(context.Background(), f.session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, ses.Status)
	var outcome *domain.LedgerEntry
	all, err := h.coord.LedgerSince(context.Background(), f.session.ID, 0, 1000)
	require.NoError(t, err)
	for i := range all {
		if all[i].Kind == domain.KindOutcome {
			outcome = &all[i]
		}
	}
	require.NotNil(t, outcome, "the session's outcome is recorded")
	assert.Contains(t, string(outcome.Payload), domain.EndReasonMaxLifetime)
}

// A provider park that stages a retry wake does not park: the agent stays
// running, between attempts, with the wake pending. Once the retry wakes are
// spent the park is for good and the status is parked.
func TestProviderParkWithAWakeIsNotParked(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"park","retry_wakes":1}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.fail = domain.Unavailable("model gateway", errors.New("no candidate served the call"))
	})
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "park").Outcome)
	assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status, "a retry wake is pending: retrying, not parked")
	assert.Equal(t, 1, h.retryState(f.root.ID))

	h.fireRetryWake(f)
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "park for good").Outcome)
	p, ok := h.parkRecord(f.root.ID)
	require.True(t, ok, "past retry_wakes the park is for good")
	assert.Equal(t, "crash", p.Reason)
	assert.Contains(t, p.Error, "no candidate served the call")
}

// ---- a request the provider rejects as invalid parks at once ------------------

// internal.request_invalid (loop.CodeRequestInvalid), not retryable, is a bug:
// the same request fails the same way on every attempt. Under the retry
// policy it parks on the first crash instead of re-sending the request until
// lifetime.max_retries, with its own reason and no retry wake.
func TestRequestInvalidParksOnTheFirstCrash(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":3}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	cause := domain.New(domain.CodeRequestInvalid, "the model request was rejected as invalid").
		WithCause(errors.New("responses: invalid (HTTP 400): tools[0].parameters is not a schema")).WithRetryable(false)
	h.beh.set(func(b *fakeBehavior) { b.fail = cause })
	seq := h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "parked on the first crash").Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "no crash marker: the park is the turn's only step")
	assert.True(t, st[0].Final)
	assert.Equal(t, []int64{seq}, st[0].Processed, "the rejected batch is consumed, not re-sent")
	assert.Equal(t, "request_invalid", h.eventOf(st[0], domain.LedgerEventPark)["reason"])

	p, ok := h.parkRecord(f.root.ID)
	require.True(t, ok)
	assert.Equal(t, "request_invalid", p.Reason)
	assert.Equal(t, cause.Error(), p.Error)
	assert.Contains(t, p.Error, "tools[0].parameters is not a schema")
	events := h.parkEvents(f.session.ID)
	require.Len(t, events, 1)
	assert.Contains(t, string(events[0].Payload), `"reason":"request_invalid"`)
	assert.Equal(t, 0, h.retryState(f.root.ID), "no retry wake: not an outage")
	assert.Empty(t, h.inbox(f.root.ID), "nothing pending")
	assert.Equal(t, 0, h.agent(f.root.ID).FailedTurns, "no resumed claim was ever counted; the park's final commit leaves it 0")
}

// ---- a typed reply that ran out of its retries parks at once ---------------------

// model.invalid_reply (domain.CodeInvalidReply), not retryable: the loop
// already asked the model again as often as the agent's declaration allows.
// Under the retry policy it parks on the first crash, with its own reason and
// no retry wake, instead of spending every retry again lifetime.max_retries
// times over.
func TestInvalidReplyParksOnTheFirstCrash(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":3}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	cause := domain.New(domain.CodeInvalidReply, "the model's reply broke the agent's reply schema 3 times, past its 2 retries (urgency is required)").WithRetryable(false)
	h.beh.set(func(b *fakeBehavior) { b.fail = cause })
	seq := h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "parked on the first crash").Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "no crash marker: the park is the turn's only step")
	assert.True(t, st[0].Final)
	assert.Equal(t, []int64{seq}, st[0].Processed, "the batch is consumed, not re-sent")
	assert.Equal(t, "invalid_reply", h.eventOf(st[0], domain.LedgerEventPark)["reason"])

	p, ok := h.parkRecord(f.root.ID)
	require.True(t, ok)
	assert.Equal(t, "invalid_reply", p.Reason)
	assert.Equal(t, cause.Error(), p.Error)
	assert.Contains(t, p.Error, "urgency is required")
	assert.Equal(t, 0, h.retryState(f.root.ID), "no retry wake: not an outage")
	assert.Empty(t, h.inbox(f.root.ID), "nothing pending")
}

// A retryable error carrying the same code is not a bug report: it goes
// through the crash policy as before.
func TestRetryableRequestInvalidFollowsThePolicy(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":3}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.fail = domain.New(domain.CodeRequestInvalid, "flaky").WithRetryable(true)
	})
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "crash marker under retry").Outcome)
	_, ok := h.parkRecord(f.root.ID)
	assert.False(t, ok)
}

// An unpark message (tasks 28c) claims a parked agent and runs a turn of its
// own, without the behavior: it commits parked -> running, an unpark ledger
// event and the platform task status "unparked", consuming only the unpark.
// What waited for the agent is then claimed as usual, the next turn, and
// the behavior sees it; the unpark itself never reaches the behavior.
func TestAnUnparkReturnsAParkedAgentToService(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.parkRoot(f)
	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	waiting := h.post(f, "are you back?", h.clock.Now())

	_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{ID: id("unpark"), SessionID: f.session.ID, ToAgent: f.root.ID,
		Kind: domain.KindUnpark, Payload: raw(`{"by":"operator","reason":"crash"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()}, h.clock.Now())
	require.NoError(t, err)
	// Two claimers, the unpark's notice and this Kick, and either may claim
	// first: whichever does, the other finds the actor leased or resident
	// and claims nothing (claimMu), and the behavior no longer fails, so the unpark turn and the next turn run the same either way. Both orders were forced
	// once (the Kick alone with DropWorkNotices, the notice alone with no
	// Kick): the same result.
	h.node.Kick()

	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "the unpark turn").Outcome)
	tc := recv(t, h.beh.started, "the next turn runs on what waited")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, waiting, tc.Batch[0].Seq)
	assert.Equal(t, domain.AgentRunning, tc.Agent.Status)
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "answered").Outcome)

	assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status)
	_, parkedNow := h.parkRecord(f.root.ID)
	assert.False(t, parkedNow, "no park record once unparked")
	ev := h.events(f.session.ID, domain.LedgerEventUnpark)
	require.Len(t, ev, 1)
	assert.JSONEq(t, `{"by":"operator","reason":"crash"}`, string(ev[0].Payload))
	assert.Empty(t, h.inbox(f.root.ID))
}

// lifetime.maxRetries of 0 is the default, three (domain.LifetimeOf): a
// turn resumed after two crashes still runs its behavior, and one resumed
// after three parks without running it. (A negative count, which skipped
// the park, is refused where the bundle and the settings are checked.)
func TestAZeroMaxRetriesTakesTheDefault(t *testing.T) {
	for _, c := range []struct {
		crashes int
		parks   bool
	}{{2, false}, {3, true}} {
		t.Run(fmt.Sprintf("after %d crashes", c.crashes), func(t *testing.T) {
			h := newHarness(t, nil)
			mods := exposed()
			mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":0}`)
			f := h.createForest(mods)
			h.bootDirect(f)
			ctx := context.Background()
			seq := h.post(f, "hi", h.clock.Now())
			for i := 0; i < c.crashes; i++ {
				// asserted the retry at once (K-40: a repeated crash waits its backoff)
				h.advanceToNotBefore(f.session.ID, f.root.ID)
				cl, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
				require.NoError(t, err)
				require.True(t, ok)
				var consumed []int64
				if i == 0 {
					consumed = []int64{seq}
				}
				require.NoError(t, coordtest.CommitStamped(ctx, h.coord, nil, domain.StepCommit{AgentID: f.root.ID, Epoch: cl.Agent.Epoch, Step: 1, Node: nodeB,
					Out: domain.Step{Recorded: raw(`[]`), Consumed: consumed, Send: crashMarker(cl.Agent.Epoch, 1)}}, h.clock.Now()))
				require.NoError(t, h.coord.ReleaseLease(ctx, f.root.ID, cl.Agent.Epoch))
			}
			h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Done: true})
			h.start()
			// asserted the retry at once (K-40: a repeated crash waits its backoff)
			h.advanceToNotBefore(f.session.ID, f.root.ID)
			h.node.Kick()
			if !c.parks {
				recv(t, h.beh.started, "the behavior runs: retries are left")
				assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
				return
			}
			assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)
			p, ok := h.parkRecord(f.root.ID)
			require.True(t, ok)
			assert.Equal(t, "max_retries", p.Reason)
			assert.Equal(t, "crashed 3 times; no retries left (lifetime.max_retries = 3)", p.Error)
		})
	}
}
