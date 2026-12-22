package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

func TestPostMessage_HappyPath(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	e.clock.Advance(time.Minute)

	ctx := domain.WithTraceContext(as(customer), "00-abc-def-01")
	res, err := call(ctx, e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Payload: json.RawMessage(`{"text":"hi"}`)})
	require.NoError(t, err)
	assert.NotEmpty(t, res.MessageID)
	assert.NotZero(t, res.Seq)

	due := e.dueFor(t, one)
	require.Len(t, due, 1)
	m := due[0]
	assert.Equal(t, res.Seq, m.Seq)
	assert.Equal(t, res.MessageID, m.ID)
	assert.Equal(t, created.Session.ID, m.SessionID)
	assert.Equal(t, one, m.ToAgent)
	assert.Empty(t, m.FromAgent, "client edge")
	assert.Equal(t, domain.KindUserMsg, m.Kind, "kind defaults to user_msg")
	assert.JSONEq(t, `{"text":"hi"}`, string(m.Payload), "the payload as posted: no copy of the speaker (defect pass P5)")
	assert.Equal(t, &domain.Speaker{Participant: "p1", Role: "user"}, m.Speaker, "the creator speaks as p1, on the field the platform writes")
	assert.Equal(t, T0.Add(time.Minute), m.DeliverAt)
	assert.Equal(t, T0.Add(time.Minute), m.CreatedAt)
	assert.Equal(t, "00-abc-def-01", m.TraceContext, "trace context from the command")

	// Explicit kind and trace context, empty payload becomes {}, stamped
	// with the speaker like every client-posted kind.
	res2, err := call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent, TraceContext: "00-111-222-01"})
	require.NoError(t, err)
	assert.Greater(t, res2.Seq, res.Seq)
	due = e.dueFor(t, one)
	require.Len(t, due, 2)
	assert.Equal(t, domain.KindClientEvent, due[1].Kind)
	assert.JSONEq(t, `{}`, string(due[1].Payload))
	assert.Equal(t, &domain.Speaker{Participant: "p1", Role: "user"}, due[1].Speaker)
	assert.Equal(t, "00-111-222-01", due[1].TraceContext)
}

func TestPostMessage_TraceContextFallsBackToContext(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]

	ctx := domain.WithTraceContext(as(customer), "00-ctx-ctx-01")
	res, err := call(ctx, e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, TraceContext: "00-cmd-cmd-01"})
	require.NoError(t, err)
	due := e.dueFor(t, one)
	require.Len(t, due, 2) // boot + ours
	assert.Equal(t, res.Seq, due[1].Seq)
	assert.Equal(t, "00-cmd-cmd-01", due[1].TraceContext, "explicit command value wins")

	_, err = call(ctx, e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one})
	require.NoError(t, err)
	due = e.dueFor(t, one)
	require.Len(t, due, 3)
	assert.Equal(t, "00-ctx-ctx-01", due[2].TraceContext, "otherwise the context's")
}

func TestPostMessage_Authorization(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, cmd := created.Session.ID, usecase.PostMessageCmd{AgentID: created.Roots["one"], Payload: json.RawMessage(`{}`)}

	_, err := call(as(stranger), e.coord, sid, "", e.post.Do, cmd)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "another customer has no grant")

	_, err = call(context.Background(), e.coord, sid, "", e.post.Do, cmd)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "anonymous has no grant on a customer session")

	_, err = call(as(employee), e.coord, sid, "", e.post.Do, cmd)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "an operator posts where a grant says (the configuration's grants are gone)")
	_, err = call(as(service), e.coord, sid, "", e.post.Do, cmd)
	assert.NoError(t, err, "a service reaches every exposed actor")
}

func TestPostMessage_RejectedOnClosingSession(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	_, err := call0(as(customer), e.terminate.Coord, created.Session.ID, e.terminate.Do)
	require.NoError(t, err)

	_, err = call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one})
	assert.Equal(t, domain.CodeSessionClosing, domain.CodeOf(err))
}

func TestPostMessage_RejectedOnClosingAgent(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	two := created.Roots["two"]
	// Terminate only one root; the session itself is still running.
	_, err := e.coord.TerminateSubtree(context.Background(), two, e.clock.Now())
	require.NoError(t, err)
	s, err := e.coord.GetSession(context.Background(), created.Session.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionRunning, s.Status)

	// Arbor's own machinery reaches every root, an internal one included
	// (the customer's grants are on "one")
	_, err = call(as(domain.ServiceIdentity("svc-1")), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: two})
	assert.Equal(t, domain.CodeSessionClosing, domain.CodeOf(err), "closing agent")

	_, err = e.coord.KillSubtree(context.Background(), two, e.clock.Now())
	require.NoError(t, err)
	_, err = call(as(domain.ServiceIdentity("svc-1")), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: two})
	assert.Equal(t, domain.CodeAgentClosed, domain.CodeOf(err), "closed agent")
}

func TestPostMessage_RejectedKind(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	for _, k := range []domain.MessageKind{domain.KindBoot, domain.KindTerminate, domain.KindWake, domain.KindChildReport, domain.KindWiretap, domain.KindNote, "custom"} {
		_, err := call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: k})
		require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "kind %s: %v", k, err)
		assert.Equal(t, "kind", domain.As(err).Details[0].Field)
	}
	assert.Len(t, e.dueFor(t, one), 1, "nothing but the boot message landed")
}

func TestPostMessage_PayloadMustBeObject(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	for _, bad := range []string{`[1]`, `"s"`, `1`, `null`, `{oops`} {
		_, err := call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Payload: json.RawMessage(bad)})
		require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "payload %s: %v", bad, err)
		assert.Equal(t, "payload", domain.As(err).Details[0].Field)
	}
}

func TestPostMessage_NotFound(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)

	_, err := call(as(customer), e.post.Coord, "nope", "", e.post.Do, usecase.PostMessageCmd{AgentID: created.Roots["one"]})
	assert.Equal(t, "not_found.session", domain.CodeOf(err))

	_, err = call(as(service), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: "nope"})
	assert.Equal(t, "not_found.agent", domain.CodeOf(err))

	// An agent that exists but belongs to another session is not found either.
	other, err := e.create.Do(as(stranger), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	_, err = call(as(service), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: other.Roots["one"]})
	assert.Equal(t, "not_found.agent", domain.CodeOf(err))
}

// A parked agent is not claimable (model.md §7.2), so a message to it would
// wait forever: the post is refused with the park's reason and error, a
// conflict that retrying does not cure. Terminating the session still works.
func TestPostMessage_RejectedOnParkedAgent(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, one, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	park := domain.Park{Reason: "max_retries", Error: "crashed 3 times; no retries left (lifetime.max_retries = 3)", Step: 1}
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: one, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), Status: domain.AgentParked, Send: []domain.Send{domain.EventSend(parkEvent(park))}, Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, one, c.Agent.Epoch))

	// a participant reads that the agent is unavailable, never why (the park's
	// error can be a provider's body)
	_, err = call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Payload: json.RawMessage(`{"text":"hi"}`)})
	require.Error(t, err)
	assert.Equal(t, domain.CodeParked, domain.CodeOf(err))
	assert.True(t, domain.HasCode(err, "conflict"), "409 at the edge")
	assert.Equal(t, "agent is unavailable", domain.As(err).Reason)
	assert.Empty(t, domain.As(err).Details)
	assert.NotContains(t, err.Error(), "crashed")

	// an operator (on a development node, where it posts) reads the park's
	// facts
	dev := e.post
	dev.Dev = true
	_, err = call(as(employee), e.post.Coord, created.Session.ID, "", dev.Do, usecase.PostMessageCmd{AgentID: one, Payload: json.RawMessage(`{"text":"hi"}`)})
	require.Error(t, err)
	assert.Equal(t, domain.CodeParked, domain.CodeOf(err))
	de := domain.As(err)
	assert.Equal(t, "agent is parked: max_retries: crashed 3 times; no retries left (lifetime.max_retries = 3)", de.Reason)
	assert.False(t, de.Retryable, "retrying does not unpark it")
	require.Len(t, de.Details, 1)
	assert.Equal(t, "reason", de.Details[0].Field)
	assert.Equal(t, "max_retries", de.Details[0].Code)
	assert.Equal(t, park.Error, de.Details[0].Message)
	assert.Empty(t, e.dueFor(t, one), "nothing landed")

	_, err = call0(as(customer), e.terminate.Coord, created.Session.ID, e.terminate.Do)
	assert.NoError(t, err, "a parked agent's session can still be terminated")
	a, err := e.coord.GetAgent(ctx, one)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, a.Status, "the terminate reaches the parked agent")
}

// parkFor commits a step that parks the agent with the park's event, its
// state (and so any calls it holds) kept as it was (step 1 of a new claim).
func (e *env) parkFor(t *testing.T, agentID string, park domain.Park) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, agentID, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), Status: domain.AgentParked, Send: []domain.Send{domain.EventSend(parkEvent(park))}, Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, agentID, c.Agent.Epoch))
}

// An answer to a call held by an actor parked for a fault is refused as
// any post to it is (conflict.parked), but says so: the call's actor is
// parked and is unparked before the call can be answered (a detail on
// call_id, code actor_parked, a client branches on). A participant still
// reads that the agent is unavailable, never why; an operator reads the
// park's facts. A plain message keeps the refusal it had.
func TestPostMessage_AnswerToAParkedActorsCall(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	e.holdCalls(t, one, domain.HeldCall{CallID: "c2", Tool: "pick_delivery_slot", Reason: domain.HoldClient})
	park := domain.Park{Reason: "max_retries", Error: "crashed 3 times; no retries left (lifetime.max_retries = 3)", Step: 2}
	e.parkFor(t, one, park)
	a, err := e.coord.GetAgent(context.Background(), one)
	require.NoError(t, err)
	require.Equal(t, domain.AgentParked, a.Status)
	require.Len(t, domain.Shown(a).Held, 1, "the parked actor still holds its call")
	answer := json.RawMessage(`{"subtype":"call_answer","call_id":"c2","result":{"slot":"fri-09"}}`)
	parkedDetail := domain.Detail{Field: "call_id", Code: "actor_parked", Message: "the call's actor is parked; it is unparked before the call can be answered", Value: "c2"}

	_, err = call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent, Payload: answer})
	require.Error(t, err)
	de := domain.As(err)
	assert.Equal(t, domain.CodeParked, de.Code)
	assert.Equal(t, "agent is unavailable; the call can be answered once it is available again", de.Reason)
	assert.Equal(t, []domain.Detail{parkedDetail}, de.Details)
	assert.NotContains(t, err.Error(), "crashed")
	assert.NotContains(t, err.Error(), "max_retries")

	// an operator answers a held call as itself, no post grant needed
	_, err = call(as(employee), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent, Payload: answer})
	require.Error(t, err)
	de = domain.As(err)
	assert.Equal(t, domain.CodeParked, de.Code)
	assert.Equal(t, "agent is parked: max_retries: crashed 3 times; no retries left (lifetime.max_retries = 3); unpark it before this call can be answered", de.Reason)
	assert.False(t, de.Retryable, "retrying does not unpark it")
	assert.Equal(t, []domain.Detail{{Field: "reason", Code: "max_retries", Message: park.Error}, parkedDetail}, de.Details)

	// a plain message, and a client event that answers no held call, keep
	// the refusal of any post to a parked actor
	for _, cmd := range []usecase.PostMessageCmd{
		{AgentID: one, Payload: json.RawMessage(`{"text":"hi"}`)},
		{AgentID: one, Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"c9","result":{}}`)},
	} {
		_, err = call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, cmd)
		assert.Equal(t, domain.CodeParked, domain.CodeOf(err))
		assert.Equal(t, "agent is unavailable", domain.As(err).Reason)
		assert.Empty(t, domain.As(err).Details)
	}
	assert.Empty(t, e.dueFor(t, one), "nothing landed")
}

// An actor the model being out of reach parked for good is not at fault:
// an answer to its call brings it back as any message does (an unpark
// lands ahead of the answer).
func TestPostMessage_AnswerToAResumablyParkedActorsCall(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	e.holdCalls(t, one, domain.HeldCall{CallID: "c2", Tool: "pick_delivery_slot", Reason: domain.HoldClient})
	park := domain.Park{Reason: "model_unavailable", Error: "chat: quota (HTTP 429)", Step: 2, RetryAttempt: 6, RetryExhausted: true}
	require.True(t, park.Resumable(), "the fixture's park is resumable")
	e.parkFor(t, one, park)
	_, err := call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"c2","result":{"slot":"fri-09"}}`)})
	require.NoError(t, err)
	due := e.dueFor(t, one)
	require.Len(t, due, 2)
	assert.Equal(t, domain.KindUnpark, due[0].Kind, "the unpark lands ahead of the answer")
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"c2","kind":"result","result":{"slot":"fri-09"},"by":"cust-1"}`, string(due[1].Payload))
}

// parkEvent is the park ledger event the runtime's park commits
// ({error, reason, step} plus the retry decision).
func parkEvent(p domain.Park) domain.LedgerEventInput {
	body := map[string]any{"error": p.Error, "reason": p.Reason, "step": p.Step}
	if !p.RetryAt.IsZero() {
		body["retry_attempt"], body["retry_at"] = p.RetryAttempt, p.RetryAt
	}
	if p.RetryExhausted {
		body["retry_attempt"], body["retry_exhausted"] = p.RetryAttempt, true
	}
	raw, _ := json.Marshal(body)
	return domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: raw}
}

// An approval answer (a client_event of subtype approval, model.md §7.3c)
// is checked against the call waiting for one: it must name that call and
// say approved or not. The answerer is the caller's identity, never what
// the payload claims.
func TestPostMessage_ApprovalAnswer(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, one, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: one, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), State: domain.WithApproval(json.RawMessage(`{}`), &domain.ApprovalState{CallID: "c2", Tool: "wipe", RequestedAt: e.clock.Now()}), Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, one, c.Agent.Epoch))
	post := func(payload string) error {
		_, err := call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent, Payload: json.RawMessage(payload)})
		return err
	}

	err = post(`{"subtype":"approval","call_id":"c9","approved":true}`)
	assert.Equal(t, domain.CodeNoPendingApproval, domain.CodeOf(err))
	assert.True(t, domain.HasCode(err, "conflict"), "409 at the edge")
	assert.True(t, domain.HasCode(post(`{"subtype":"approval","call_id":"c2"}`), "req.invalid"), "approved is required")
	assert.Empty(t, e.dueFor(t, one), "nothing landed")

	require.NoError(t, post(`{"subtype":"approval","call_id":"c2","approved":false,"note":" too risky ","by":"someone-else","extra":1}`))
	due := e.dueFor(t, one)
	require.Len(t, due, 1)
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"c2","kind":"deny","note":"too risky","by":"cust-1"}`, string(due[0].Payload), "it lands normalized (model.md §7.3c)")

	require.NoError(t, post(`{"subtype":"click"}`), "other client events are not approval answers")
}
