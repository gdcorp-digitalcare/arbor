package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// transientErr stands in for the model package's error: not a domain error,
// but it says it is retryable, which is how the gateway's exhaustion reads
// when the last candidate failed transiently or was rate limited.
type transientErr struct{ msg string }

func (e transientErr) Error() string   { return e.msg }
func (e transientErr) Retryable() bool { return true }

// parkEvents are the session's park ledger events, oldest first.
func (h *harness) parkEvents(sessionID string) []domain.LedgerEntry {
	h.t.Helper()
	all, err := h.coord.LedgerSince(context.Background(), sessionID, 0, 1000)
	require.NoError(h.t, err)
	var out []domain.LedgerEntry
	for _, e := range all {
		if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventPark {
			out = append(out, e)
		}
	}
	return out
}

// retryWake is the one pending retry wake in an agent's inbox.
func (h *harness) retryWake(agentID string) (domain.Message, domain.RetryPayload) {
	h.t.Helper()
	var wakes []domain.Message
	for _, m := range h.inbox(agentID) {
		if _, ok := domain.IsRetryWake(m); ok {
			wakes = append(wakes, m)
		}
	}
	require.Len(h.t, wakes, 1, "exactly one retry wake pending")
	p, _ := domain.IsRetryWake(wakes[0])
	return wakes[0], p
}

// retryState is the attempt of the agent's pending retry wake, or 0 when
// none is pending. The state never carries one: a retry is a wake.
func (h *harness) retryState(agentID string) int {
	h.t.Helper()
	assert.NotContains(h.t, string(h.agent(agentID).State), `"retry"`, "a retry is a wake, never a state record")
	r, ok := domain.PendingRetryOf(h.inbox(agentID))
	if !ok {
		return 0
	}
	return r.Attempt
}

// fireRetryWake moves the clock to the pending wake and returns the turn the
// wake starts. Two paths lead there and both are correct: the idle timer
// fires, the resident gives its lease back and the poll claims the wake; or
// the notice for the wake the park commit staged reaches the resident late
// (after the advance), wakes it, and it finds the wake due and runs it in
// place. Which one wins is up to the scheduler.
//
// A hibernate event may be stale: when the dispatcher's own poll tick (fired
// by the same Fire) claims the released agent, the turn's start and the
// hibernate hook race, and a previous call can return on the start with the
// hibernate still buffered. Kicking on that stale event polls while THIS
// cycle's resident still holds the lease (ClaimDue skips it), and if the
// dispatcher's tick also ran before the release nothing polls again. So every
// hibernate gets a Kick, until the start arrives: the hook runs after the
// release, so the hibernate of this cycle always leads to a Kick that sees
// the lease free.
func (h *harness) fireRetryWake(f forest) domain.Activation {
	h.t.Helper()
	wake, _ := h.retryWake(f.root.ID)
	recv(h.t, h.idles, "idle wait armed")
	h.clock.Advance(wake.DeliverAt.Sub(h.clock.Now()))
	require.GreaterOrEqual(h.t, h.timers.Fire(), 1)
	deadline := time.After(waitFor)
	for {
		select {
		case tc := <-h.beh.started:
			return tc
		case <-h.hibernates:
			h.node.Kick()
		case <-deadline:
			h.t.Fatalf("timed out waiting for Receive on the retry wake")
			return domain.Activation{}
		}
	}
}

// ---- a provider failure past maxRetries parks with a retry wake -------------

// Under the retry policy the model being out of reach crashes the turn until
// the retry budget is spent; the park that follows is not a bundle bug, so the
// agent is not parked dead: the park commit also stages a self-addressed wake
// with a backoff that doubles per attempt; the attempt rides on the wake (the
// next is one more than the one the retry turn consumed) and the agent stays
// running, its state untouched.
func TestProviderFailurePastMaxRetriesParksWithRetryWake(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.LeaseTTL = time.Hour }) // the clock jumps minutes at a time
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":1}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = transientErr{"responses: transient (HTTP 503)"} })
	seq := h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "crash under retry").Outcome)
	marker := h.steps(f.root.ID, 2)
	require.Len(t, marker, 1)
	assert.True(t, h.crashOf(marker[0]).Provider, "the crash marker records that the provider failed")

	h.node.Kick() // budget spent: the reclaim parks without running the behavior
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "park").Outcome)
	select {
	case <-h.beh.started:
		t.Fatal("the behavior ran although the retry budget was spent")
	default:
	}
	parkedAt := h.clock.Now()
	st := h.steps(f.root.ID, 3)
	require.Len(t, st, 1)
	assert.True(t, st[0].Final)
	assert.Empty(t, st[0].Processed, "a retry leaves the batch unprocessed: the wake re-delivers it")
	due, err := h.coord.PeekDue(context.Background(), f.root.ID, h.clock.Now())
	require.NoError(t, err)
	assert.Contains(t, seqsOf(due), seq, "the user message is still in the inbox for the retried turn")
	assert.Equal(t, "max_retries", h.eventOf(st[0], domain.LedgerEventPark)["reason"])

	wake, p := h.retryWake(f.root.ID)
	assert.Equal(t, f.root.ID, wake.FromAgent, "self-addressed")
	assert.Equal(t, f.root.ID, wake.ToAgent)
	assert.True(t, parkedAt.Add(time.Minute).Equal(wake.DeliverAt), "first attempt: +1m, got %s", wake.DeliverAt.Sub(parkedAt))
	assert.Equal(t, 1, p.Attempt)
	assert.Equal(t, "max_retries", p.Reason)
	assert.Equal(t, domain.Duration(time.Minute), p.Backoff)
	assert.Equal(t, "crashed 1 times; no retries left (lifetime.max_retries = 1)", p.Error, "the wake carries the cause")
	assert.Equal(t, 1, h.retryState(f.root.ID))
	assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status, "between attempts, not parked")
	assert.JSONEq(t, `{"n":0}`, string(h.agent(f.root.ID).State), "nothing in the state")
	events := h.parkEvents(f.session.ID)
	require.Len(t, events, 1)
	assert.Contains(t, string(events[0].Payload), `"retry_attempt":1`)

	// The wake fires: the turn runs again and fails the same way; the second
	// park backs off twice as long.
	tc := h.fireRetryWake(f)
	require.Len(t, tc.Batch, 2, "the wake re-delivers the batch the park left unprocessed")
	assert.Equal(t, domain.KindUserMsg, tc.Batch[0].Kind, "the user's message, so the retried turn has what to answer")
	assert.Equal(t, domain.KindWake, tc.Batch[1].Kind)
	assert.Empty(t, unfinishedOf(t, tc), "the park was final: a fresh epoch, not a resume")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "crash again").Outcome)
	h.node.Kick()
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "park again").Outcome)
	parkedAt = h.clock.Now()
	wake, p = h.retryWake(f.root.ID)
	assert.True(t, parkedAt.Add(2*time.Minute).Equal(wake.DeliverAt), "second attempt: +2m, got %s", wake.DeliverAt.Sub(parkedAt))
	assert.Equal(t, 2, p.Attempt, "one more than the wake the retry turn consumed")
	assert.Equal(t, domain.Duration(2*time.Minute), p.Backoff)
	assert.Equal(t, 2, h.retryState(f.root.ID))

	// The provider is back: the turn succeeds and the count resets.
	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	h.fireRetryWake(f)
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "final").Outcome)
	assert.Equal(t, 0, h.retryState(f.root.ID))
	assert.JSONEq(t, `{"n":0}`, string(h.agent(f.root.ID).State), "the reserved key is gone; the rest of the state stands")
	assert.Empty(t, h.inbox(f.root.ID), "no wake pending")
}

// ---- a pending retry wake holds the agent ---------------------------------------

// While a retry wake is pending, what else arrives does not claim the agent:
// the batch the park left unprocessed is due at once and would re-run the
// turn before the backoff. The hold reads the inbox (domain.RetryHolds), not
// the state; the wake claims everything once due. (This replaces
// TestDefaultPolicyHoldsUntilTheRetryIsDue: the hold was the wake policy's,
// over a retry record in the state.)
func TestAPendingRetryWakeHoldsTheAgent(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.LeaseTTL = time.Hour })
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"park","retry_wakes":2}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.fail = domain.Unavailable("model gateway", errors.New("no candidate served the call"))
	})
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "retry park").Outcome)
	require.Equal(t, 1, h.retryState(f.root.ID))

	h.beh.set(func(b *fakeBehavior) { b.fail = nil })
	h.post(f, "are you there?", h.clock.Now()) // a notice
	// Both claim, either first, and neither may run a turn: the retry wake
	// is not due, so the poll finds nothing and the notice's claim finds
	// the actor held. Both orders were forced once (the Kick alone with
	// DropWorkNotices, the notice alone with no Kick): the same result.
	h.node.Kick() // and the poll
	// No pause to see nothing happen: a turn that ran now would be the
	// first Receive the wake below finds, over the two messages without
	// the wake, and the batch of three it requires says none did.
	select {
	case tc := <-h.beh.started:
		t.Fatalf("a turn ran before the retry wake was due: %v", tc.Batch)
	default:
	}

	tc := h.fireRetryWake(f)
	require.Len(t, tc.Batch, 3, "the wake brings the held batch and what arrived since")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "final").Outcome)
	assert.Equal(t, 0, h.retryState(f.root.ID))
}

// ---- retry wakes are bounded -------------------------------------------------

// Under the park policy a provider failure parks at once, with a wake. Past
// lifetime.retry_wakes the park is for good: no wake, the park event says so,
// and the parent hears of it as before. While a wake is pending the parent is
// not told: the child is between attempts, not failed.
func TestRetryWakesExhaustedParksForGood(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.LeaseTTL = time.Hour })
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"park","retry_wakes":1}`)
	f := h.createForestWith(forestOpts{modules: mods, child: true})
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.fail = domain.Unavailable("model gateway", errors.New("no candidate served the call"))
	})
	h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "park").Outcome)
	wake, p := h.retryWake(f.root.ID)
	assert.True(t, h.clock.Now().Add(time.Minute).Equal(wake.DeliverAt))
	assert.Equal(t, 1, p.Attempt)
	assert.Equal(t, "crash", p.Reason, "the wake carries the park event's reason")
	assert.Empty(t, h.inbox(f.parent.ID), "the parent is not told while a retry is pending")

	h.fireRetryWake(f)
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "park for good").Outcome)

	assert.Empty(t, h.inbox(f.root.ID), "no further wake: the retry wakes are spent")
	assert.Equal(t, 0, h.retryState(f.root.ID), "no retry pending")
	assert.Equal(t, domain.AgentParked, h.agent(f.root.ID).Status, "parked for good")
	events := h.parkEvents(f.session.ID)
	require.Len(t, events, 2)
	assert.NotContains(t, string(events[0].Payload), "retry wakes exhausted")
	assert.Contains(t, string(events[1].Payload), "retry wakes exhausted")
	var payload map[string]any
	require.NoError(t, json.Unmarshal(events[1].Payload, &payload))
	assert.Equal(t, true, payload["retry_exhausted"])
	assert.Equal(t, float64(2), payload["retry_attempt"])
	assert.Equal(t, domain.ModelUnavailablePausedMessage, payload["message"], "participants are told the next message tries again")

	told := h.inbox(f.parent.ID)
	require.Len(t, told, 1, "the parent hears of the final park")
	assert.Equal(t, domain.KindChildEvent, told[0].Kind)
	assert.Equal(t, domain.ChildEventParked, payloadOf(t, told[0])["event"])
	assert.Equal(t, "provider_error", payloadOf(t, told[0])["exit_reason"])

	// Nothing re-claims it: another poll finds no due work.
	h.clock.Advance(time.Hour)
	h.node.Kick()
	select {
	case <-h.beh.started:
		t.Fatal("the behavior ran after the park for good")
	default:
	}
}

// ---- a bundle error parks without a wake, as before -------------------------

func TestBundleErrorParksWithoutRetryWake(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("TypeError: cannot read properties of undefined") })
	h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "park").Outcome)
	assert.Empty(t, h.inbox(f.root.ID), "no retry wake for a bundle bug")
	assert.Equal(t, 0, h.retryState(f.root.ID))
	// The park sets the status and nothing else.
	assert.JSONEq(t, `{"n":0}`, string(h.agent(f.root.ID).State), "no change to the behavior's state")
	assert.Equal(t, domain.AgentParked, h.agent(f.root.ID).Status, "parked for good")
	events := h.parkEvents(f.session.ID)
	require.Len(t, events, 1)
	assert.NotContains(t, string(events[0].Payload), "retry")
}

// ---- a max-retries park after bundle crashes is not a provider park ---------

func TestMaxRetriesAfterBundleCrashesParksWithoutRetryWake(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":1}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "crash").Outcome)
	assert.False(t, h.crashOf(h.steps(f.root.ID, 2)[0]).Provider)
	h.node.Kick()
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "park").Outcome)
	assert.Empty(t, h.inbox(f.root.ID), "no retry wake")
	assert.Equal(t, 0, h.retryState(f.root.ID))
}

func seqsOf(ms []domain.Message) []int64 {
	out := make([]int64, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Seq)
	}
	return out
}

// notRetryableModelErr is a model error that says it is not worth retrying
// (a provider's 400): it carries Retryable, answering false.
type notRetryableModelErr struct{}

func (notRetryableModelErr) Error() string   { return "chat: bad request (HTTP 400)" }
func (notRetryableModelErr) Retryable() bool { return false }

// A model error that says it is not retryable is the bundle's crash, not
// the model out of reach (providerFailure): the crash marker does not call
// it a provider error, so a park at max_retries stages no retry wake for it.
func TestAModelErrorThatIsNotRetryableIsNoProviderFailure(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = notRetryableModelErr{} })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "turn end").Outcome)
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	p := h.crashOf(st[0])
	assert.Equal(t, domain.TurnEndCrash, p.Reason)
	assert.False(t, p.Provider, "not a provider failure")
}
