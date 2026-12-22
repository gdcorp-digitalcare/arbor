package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Waiting is the behavior's (docs/2026-10-04-design-agent.md decision 1): the wake
// policy never reads an agent's held calls. Whatever is due claims it as
// for any agent (the loop passes a batch that does not answer every held
// call, loop/held_pass_test.go); an answer or a timeout wake, read off the
// message, claims at once.
func TestDefaultPolicyReadsNoHeldCalls(t *testing.T) {
	p := DefaultPolicy{}
	a := domain.Agent{Status: domain.AgentRunning, State: domain.WithApproval(raw(`{"n":0}`), &domain.ApprovalState{CallID: "c2", Tool: "wipe", Deadline: t0.Add(time.Hour)})}
	for _, m := range []domain.Message{
		{Kind: domain.KindUserMsg, DeliverAt: t0},
		{Kind: domain.KindChildReport, DeliverAt: t0},
		{Kind: domain.KindWake, DeliverAt: t0, Payload: raw(`{"kind":"checkup","child":"k"}`)},
		{Kind: domain.KindWake, DeliverAt: t0, Payload: raw(`{"kind":"approval_timeout","call_id":"c1"}`)},
		{Kind: domain.KindClientEvent, DeliverAt: t0, Payload: raw(`{"subtype":"approval","call_id":"c1","approved":true}`)},
		{Kind: domain.KindClientEvent, DeliverAt: t0, Payload: raw(`{"subtype":"click"}`)},
	} {
		assert.True(t, p.ShouldClaim(a, domain.DefaultWake(), []domain.Message{m}, nil, t0), string(m.Kind)+" "+string(m.Payload)+" claims")
		plain := domain.Agent{Status: domain.AgentRunning, State: raw(`{"n":0}`)}
		assert.Equal(t, p.ShouldClaim(plain, domain.DefaultWake(), []domain.Message{m}, nil, t0), p.ShouldClaim(a, domain.DefaultWake(), []domain.Message{m}, nil, t0),
			"the held calls change nothing the policy decides")
	}
}

// An agent's held call's timeout wake is a future-dated message in its
// inbox: a resident's idle window ends when it comes due (idleFor's next
// timer), not at a deadline read from the agent's state.
func TestIdleIsCutAtTheHeldCallsTimeoutWake(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.LeaseTTL = time.Hour
		c.IdleHibernate = time.Hour
	})
	f := h.createForestWith(forestOpts{state: domain.WithApproval(raw(`{"n":0}`), &domain.ApprovalState{CallID: "c2", Tool: "wipe", Deadline: t0.Add(5 * time.Minute)})})
	h.stopped = true // the node is never started: idleFor reads the store only
	idle, _ := h.node.idleFor(context.Background(), &resident{id: f.root.ID}, t0)
	assert.Equal(t, time.Hour, idle, "the state's deadline is not read")
	_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{
		ID: id("wake"), SessionID: f.session.ID, ToAgent: f.root.ID, FromAgent: f.root.ID, Kind: domain.KindWake,
		Payload: raw(`{"kind":"approval_timeout","call_id":"c2"}`), DeliverAt: t0.Add(5 * time.Minute), CreatedAt: t0,
	}, t0)
	require.NoError(t, err)
	idle, _ = h.node.idleFor(context.Background(), &resident{id: f.root.ID}, t0)
	assert.Equal(t, 5*time.Minute, idle)
}

// A message that comes due between the wake policy's read of the inbox and
// the idle window's is future-dated to the first and due to the second: no
// timer to cut the hold at, and never offered to the policy, so the
// resident would hold its lease the whole window over a due message the
// poll cannot claim. idleFor reports it, and the resident asks again.
func TestAMessageDueSinceThePolicyWasAskedIsReported(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.LeaseTTL = time.Hour
		c.IdleHibernate = time.Hour
	})
	f := h.createForest(nil)
	h.stopped = true // the node is never started: idleFor reads the store only
	_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{
		ID: id("wake"), SessionID: f.session.ID, ToAgent: f.root.ID, FromAgent: f.root.ID, Kind: domain.KindWake,
		Payload: raw(`{"kind":"timer"}`), DeliverAt: t0.Add(10 * time.Second), CreatedAt: t0,
	}, t0)
	require.NoError(t, err)
	asked := h.clock.Now()
	_, missed := h.node.idleFor(context.Background(), &resident{id: f.root.ID}, asked)
	assert.False(t, missed, "still future-dated: the hold is cut at it")
	h.clock.Advance(12 * time.Second) // the clock passes the due time after the policy was asked
	idle, missed := h.node.idleFor(context.Background(), &resident{id: f.root.ID}, asked)
	assert.True(t, missed, "it came due since the policy was asked")
	assert.Equal(t, time.Hour, idle, "the hold is not ended: the resident asks again in place")
	_, missed = h.node.idleFor(context.Background(), &resident{id: f.root.ID}, h.clock.Now())
	assert.False(t, missed, "a policy asked after it came due has seen it")
}

// An answer to a held call is addressed to a turn that ended to wait for
// exactly it, so it claims the agent at once, past its wake batch and its
// debounce, whatever the reason: read off the message, not the state.
func TestAnAnswerToAHeldCallWakesABatchingAgentAtOnce(t *testing.T) {
	p := DefaultPolicy{}
	batching := domain.WakeConfig{Debounce: domain.Duration(5 * time.Second), DebounceInitial: domain.Duration(5 * time.Second),
		On: []domain.MessageKind{domain.KindUserMsg}, Batch: &domain.WakeBatch{Count: 10, Within: domain.Duration(time.Minute)}}
	for _, reason := range []domain.HoldReason{domain.HoldApproval, domain.HoldClient, domain.HoldExternal} {
		a := domain.Agent{Status: domain.AgentRunning, State: domain.WithHeld(raw(`{}`), &domain.HoldState{Calls: []domain.HeldCall{{CallID: "c1", Reason: reason}}})}
		ans := domain.Message{Kind: domain.KindClientEvent, DeliverAt: t0, Payload: raw(`{"subtype":"call_answer","call_id":"c1","kind":"result","result":1}`)}
		assert.Zero(t, p.Linger(a, batching, []domain.Message{ans}), "%s: no debounce for an answer", reason)
		assert.True(t, p.ShouldClaim(a, batching, []domain.Message{ans}, nil, t0), "%s: the answer claims past the batch", reason)
		user := domain.Message{Kind: domain.KindUserMsg, DeliverAt: t0}
		assert.False(t, p.ShouldClaim(a, batching, []domain.Message{user}, nil, t0), "%s: anything else batches as ever", reason)
	}
	timeout := domain.Message{Kind: domain.KindWake, DeliverAt: t0, Payload: raw(`{"kind":"call_timeout","call_id":"c1"}`)}
	assert.Zero(t, p.Linger(domain.Agent{}, batching, []domain.Message{timeout}), "a timeout wake: no debounce")
	// with no answer due the same config batches as ever
	idle := domain.Agent{Status: domain.AgentRunning, TurnCount: 3}
	assert.Equal(t, 5*time.Second, p.Linger(idle, batching, []domain.Message{{Kind: domain.KindUserMsg}}))
}

// wake({ immediate: [...] }): a client_event of a listed subtype skips the
// On list and the batch; others still wait.
func TestImmediateClientEventsSkipTheBatch(t *testing.T) {
	p := DefaultPolicy{}
	cfg := domain.WakeConfig{On: []domain.MessageKind{domain.KindUserMsg}, Batch: &domain.WakeBatch{Count: 10}, Immediate: []string{"end_evening"}}
	a := domain.Agent{Status: domain.AgentRunning}
	end := domain.Message{Kind: domain.KindClientEvent, DeliverAt: t0, Payload: raw(`{"subtype":"end_evening"}`)}
	click := domain.Message{Kind: domain.KindClientEvent, DeliverAt: t0, Payload: raw(`{"subtype":"click"}`)}
	user := domain.Message{Kind: domain.KindUserMsg, DeliverAt: t0}
	assert.True(t, p.ShouldClaim(a, cfg, []domain.Message{user, end}, nil, t0))
	assert.False(t, p.ShouldClaim(a, cfg, []domain.Message{user, click}, nil, t0), "an unlisted subtype waits for the batch")
}
