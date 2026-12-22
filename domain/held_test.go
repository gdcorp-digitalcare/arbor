package domain_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestApprovalStateLivesUnderAReservedKey(t *testing.T) {
	at := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	_, ok := domain.ApprovalOf(json.RawMessage(`{"n":0}`))
	assert.False(t, ok, "no approval key")
	_, ok = domain.ApprovalOf(json.RawMessage(`{"approval":{}}`))
	assert.False(t, ok, "a record without a call id is no approval")

	state := domain.WithApproval(json.RawMessage(`{"n":0}`), &domain.ApprovalState{
		CallID: "c2", Tool: "wipe", Arguments: json.RawMessage(`{"disk":"d1"}`), RequestedAt: at, Deadline: at.Add(time.Hour),
	})
	a, ok := domain.ApprovalOf(state)
	require.True(t, ok)
	assert.Equal(t, "c2", a.CallID)
	assert.Equal(t, "wipe", a.Tool)
	assert.JSONEq(t, `{"disk":"d1"}`, string(a.Arguments))
	assert.True(t, at.Equal(a.RequestedAt))
	var obj map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(state, &obj))
	assert.JSONEq(t, `0`, string(obj["n"]), "other keys are kept")
	assert.JSONEq(t, `{"n":0}`, string(domain.WithApproval(state, nil)), "cleared")
}

func approvalMsg(kind domain.MessageKind, payload string) domain.Message {
	return domain.Message{Kind: kind, Payload: json.RawMessage(payload)}
}

func TestApprovalAnswersAndTimeouts(t *testing.T) {
	ans, ok := domain.IsCallAnswer(approvalMsg(domain.KindClientEvent, `{"subtype":"approval","call_id":"c2","approved":true,"note":"go","by":"op-1"}`))
	require.True(t, ok)
	assert.Equal(t, domain.CallAnswer{Subtype: "approval", CallID: "c2", Kind: domain.AnswerApprove, Note: "go", By: "op-1"}, ans)
	assert.True(t, ans.Approved())
	_, ok = domain.IsCallAnswer(approvalMsg(domain.KindClientEvent, `{"subtype":"click","call_id":"c2"}`))
	assert.False(t, ok, "another subtype")
	_, ok = domain.IsCallAnswer(approvalMsg(domain.KindUserMsg, `{"subtype":"approval","call_id":"c2"}`))
	assert.False(t, ok, "only a client event answers")

	id, ok := domain.IsCallTimeout(approvalMsg(domain.KindWake, `{"kind":"approval_timeout","call_id":"c2"}`))
	require.True(t, ok)
	assert.Equal(t, "c2", id)
	_, ok = domain.IsCallTimeout(approvalMsg(domain.KindWake, `{"kind":"join-timeout","join":"j"}`))
	assert.False(t, ok)
}

// An approval's record completes with its own answer or its timeout wake,
// nothing else (the loop passes every other batch; the wake policy holds
// nothing back, docs/2026-10-04-design-agent.md decision 1).
func TestAnApprovalCompletesOnItsAnswerOrItsTimeout(t *testing.T) {
	h, ok := domain.HeldOf(domain.WithApproval(nil, &domain.ApprovalState{CallID: "c2", Tool: "wipe"}))
	require.True(t, ok)
	user := approvalMsg(domain.KindUserMsg, `{"text":"hi"}`)
	assert.False(t, h.Completes([]domain.Message{user}), "a user message does not")
	assert.False(t, h.Completes([]domain.Message{approvalMsg(domain.KindClientEvent, `{"subtype":"approval","call_id":"c9","approved":true}`)}), "another call's answer does not")
	assert.False(t, h.Completes([]domain.Message{approvalMsg(domain.KindWake, `{"kind":"approval_timeout","call_id":"c1"}`)}), "a stale timeout does not")
	assert.False(t, h.Completes([]domain.Message{approvalMsg(domain.KindWake, `{"kind":"checkup","child":"k"}`)}), "a checkup does not")
	assert.True(t, h.Completes([]domain.Message{user, approvalMsg(domain.KindClientEvent, `{"subtype":"approval","call_id":"c2","approved":false}`)}))
	assert.True(t, h.Completes([]domain.Message{approvalMsg(domain.KindWake, `{"kind":"approval_timeout","call_id":"c2"}`)}))
}

func TestCheckApprovalAnswer(t *testing.T) {
	pending := domain.Agent{State: domain.WithApproval(nil, &domain.ApprovalState{CallID: "c2", Tool: "wipe"})}
	no, yes := false, true
	ans, err := domain.CheckCallAnswer(pending, as(domain.Session{}, domain.Identity{Subject: "op-1"}), domain.AnswerInput{CallID: "c2", Approved: &no, Note: "no"})
	require.NoError(t, err)
	assert.Equal(t, "c2", ans.CallID)
	assert.False(t, ans.Approved())
	assert.Equal(t, domain.CallAnswer{Subtype: domain.ClientEventCallAnswer, CallID: "c2", Kind: domain.AnswerDeny, Note: "no", By: "op-1"}, ans)

	_, err = domain.CheckCallAnswer(pending, domain.Caller{}, domain.AnswerInput{CallID: "c2"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "approved is required")
	_, err = domain.CheckCallAnswer(pending, domain.Caller{}, domain.AnswerInput{Approved: &yes})
	assert.True(t, domain.HasCode(err, "req.invalid"), "call_id is required")
	_, err = domain.CheckCallAnswer(pending, domain.Caller{}, domain.AnswerInput{CallID: "c9", Approved: &yes})
	assert.True(t, domain.HasCode(err, domain.CodeNoPendingApproval), "not the pending call")
	_, err = domain.CheckCallAnswer(domain.Agent{}, domain.Caller{}, domain.AnswerInput{CallID: "c2", Approved: &yes})
	assert.True(t, domain.HasCode(err, domain.CodeNoPendingApproval), "nothing pending")
	_, err = domain.CheckCallAnswer(pending, domain.Caller{}, domain.AnswerInput{CallID: "c2", Approved: &yes, Result: json.RawMessage(`1`)})
	assert.True(t, domain.HasCode(err, "req.invalid"), "an approval takes no result")
}

var heldAt = time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)

// An approval (WithApproval) is a view of one held call of reason
// approval; the record is the agent's own state, and clears to nothing.
func TestApprovalIsAViewOfAHeldCall(t *testing.T) {
	old := domain.WithApproval(json.RawMessage(`{"n":0}`), &domain.ApprovalState{
		CallID: "c2", Tool: "wipe", Arguments: json.RawMessage(`{"disk":"d1"}`), RequestedAt: heldAt, Deadline: heldAt.Add(time.Hour),
		Held: []domain.Item{domain.UserText("hurry")},
	})
	h, ok := domain.HeldOf(old)
	require.True(t, ok)
	require.Len(t, h.Calls, 1)
	c := h.Calls[0]
	assert.Equal(t, domain.HeldCall{CallID: "c2", Tool: "wipe", Reason: domain.HoldApproval, Arguments: json.RawMessage(`{"disk":"d1"}`), RequestedAt: heldAt, ExpiresAt: heldAt.Add(time.Hour)}, c)
	require.Len(t, h.Items, 1)

	h.Calls = append(h.Calls, domain.HeldCall{CallID: "c3", Tool: "pick", Reason: domain.HoldClient})
	next := domain.WithHeld(old, &h)
	var obj map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(next, &obj))
	assert.NotContains(t, obj, "approval", "no loose key")
	assert.Contains(t, obj, domain.StateKeyAgent)
	again, ok := domain.HeldOf(next)
	require.True(t, ok)
	assert.Len(t, again.Calls, 2)
	assert.JSONEq(t, `{"n":0}`, string(domain.WithHeld(next, nil)), "cleared")
	assert.JSONEq(t, `{"n":0}`, string(domain.WithHeld(next, &domain.HoldState{})), "an empty record is no record")
}

func heldAgent(calls ...domain.HeldCall) domain.Agent {
	return domain.Agent{Status: domain.AgentRunning, State: domain.WithHeld(nil, &domain.HoldState{Calls: calls})}
}

// Several held calls: the record completes only when every one of them is
// resolved, by the batch or by an answer recorded from an earlier batch
// (the loop passes until then).
func TestHeldRecordCompletesWhenEveryCallIsResolved(t *testing.T) {
	h := domain.HoldState{Calls: []domain.HeldCall{{CallID: "c1", Reason: domain.HoldApproval}, {CallID: "c2", Reason: domain.HoldClient}}}
	ans1 := approvalMsg(domain.KindClientEvent, `{"subtype":"call_answer","call_id":"c1","kind":"approve"}`)
	ans2 := approvalMsg(domain.KindClientEvent, `{"subtype":"call_answer","call_id":"c2","kind":"result","result":{"slot":"9am"}}`)
	out2 := approvalMsg(domain.KindWake, `{"kind":"call_timeout","call_id":"c2"}`)
	assert.False(t, h.Completes([]domain.Message{ans1}), "one answer of two waits")
	assert.False(t, h.Completes([]domain.Message{ans2}))
	assert.True(t, h.Completes([]domain.Message{ans2, ans1}))
	assert.True(t, h.Completes([]domain.Message{ans1, out2}), "a timeout resolves its call")
	assert.False(t, h.Completes([]domain.Message{approvalMsg(domain.KindUserMsg, `{}`)}))
	h.Answers = []domain.HeldAnswer{domain.AnswerOf(ans1)}
	assert.True(t, h.Completes([]domain.Message{ans2}), "an answer recorded by an earlier pass counts")
	assert.False(t, h.Completes(nil))
}

func TestCallAnswersAndTimeoutsOfEveryReason(t *testing.T) {
	ans, ok := domain.IsCallAnswer(approvalMsg(domain.KindClientEvent, `{"subtype":"call_answer","call_id":"c2","kind":"result","result":{"slot":"9am"},"by":"p1"}`))
	require.True(t, ok)
	assert.Equal(t, domain.AnswerResult, ans.Kind)
	assert.JSONEq(t, `{"slot":"9am"}`, string(ans.Result))
	_, ok = domain.IsCallAnswer(approvalMsg(domain.KindClientEvent, `{"subtype":"call_answer","call_id":"c2"}`))
	assert.False(t, ok, "an answer has a kind")
	id, ok := domain.IsCallTimeout(approvalMsg(domain.KindWake, `{"kind":"call_timeout","call_id":"c4"}`))
	require.True(t, ok)
	assert.Equal(t, "c4", id)
}

func TestCheckCallAnswerForAClientCall(t *testing.T) {
	s := domain.Session{Participants: []domain.Participant{
		{ID: "p1", Role: "customer", Subject: "ada", Audience: domain.AudienceCustomer},
		{ID: "p2", Role: "staff", Subject: "bob", Audience: domain.AudienceCustomer},
	}}
	a := heldAgent(domain.HeldCall{CallID: "c2", Tool: "pick_delivery_slot", Reason: domain.HoldClient, To: &domain.CallAddressee{Participant: "p1"}})
	ada := domain.Identity{Subject: "ada", Audience: domain.AudienceCustomer}
	bob := domain.Identity{Subject: "bob", Audience: domain.AudienceCustomer}
	op := domain.Identity{Subject: "op-1", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}} // an operator: it reads any session

	ans, err := domain.CheckCallAnswer(a, as(s, ada), domain.AnswerInput{CallID: "c2", Result: json.RawMessage(`{"slot":"9am"}`)})
	require.NoError(t, err)
	assert.Equal(t, domain.CallAnswer{Subtype: "call_answer", CallID: "c2", Kind: domain.AnswerResult, Result: json.RawMessage(`{"slot":"9am"}`), By: "ada"}, ans)

	_, err = domain.CheckCallAnswer(a, as(s, bob), domain.AnswerInput{CallID: "c2", Result: json.RawMessage(`{}`)})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "another participant may not answer: %v", err)

	ans, err = domain.CheckCallAnswer(a, as(s, op), domain.AnswerInput{CallID: "c2", Error: ptr("no slot fits")})
	require.NoError(t, err, "an operator answers for the addressee")
	assert.Equal(t, domain.AnswerFail, ans.Kind)
	assert.Equal(t, "no slot fits", ans.Note)
	assert.Equal(t, "op-1", ans.PostedBy)

	yes := true
	_, err = domain.CheckCallAnswer(a, as(s, ada), domain.AnswerInput{CallID: "c2", Approved: &yes})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a client call is not approved")
	_, err = domain.CheckCallAnswer(a, as(s, ada), domain.AnswerInput{CallID: "c2"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "result or error is required")
	_, err = domain.CheckCallAnswer(a, as(s, ada), domain.AnswerInput{CallID: "c9", Result: json.RawMessage(`1`)})
	assert.True(t, domain.HasCode(err, domain.CodeNoPendingCall))

	role := heldAgent(domain.HeldCall{CallID: "c3", Reason: domain.HoldClient, To: &domain.CallAddressee{Role: "staff"}})
	_, err = domain.CheckCallAnswer(role, as(s, bob), domain.AnswerInput{CallID: "c3", Result: json.RawMessage(`1`)})
	assert.NoError(t, err, "a holder of the role answers")
	anyone := heldAgent(domain.HeldCall{CallID: "c4", Reason: domain.HoldClient})
	_, err = domain.CheckCallAnswer(anyone, as(s, bob), domain.AnswerInput{CallID: "c4", Result: json.RawMessage(`1`)})
	assert.NoError(t, err, "an unaddressed call takes anyone who may post")
}

// An interrupted call held as an approval (the resume rule's ask) is
// answered as any approval, by the same addressee: approved runs it again,
// denied does not. A third answer fits the same shape: a result, without
// approved, says the call had already completed (null: its result is not
// known); an ordinary approval still takes no result.
func TestCheckCallAnswerForAnInterruptedCall(t *testing.T) {
	s := domain.Session{Participants: []domain.Participant{{ID: "p1", Role: "customer", Subject: "ada", Audience: domain.AudienceCustomer}}}
	ops := &domain.CallAddressee{Operators: true}
	a := heldAgent(domain.HeldCall{CallID: "c2", Tool: "charge", Reason: domain.HoldApproval, Interrupted: true, To: ops})
	op := domain.Identity{Subject: "op-1", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}
	ada := domain.Identity{Subject: "ada", Audience: domain.AudienceCustomer}
	yes := true

	ans, err := domain.CheckCallAnswer(a, as(s, op), domain.AnswerInput{CallID: "c2", Approved: &yes})
	require.NoError(t, err)
	assert.Equal(t, domain.AnswerApprove, ans.Kind)

	ans, err = domain.CheckCallAnswer(a, as(s, op), domain.AnswerInput{CallID: "c2", Result: json.RawMessage(`{"charged":true}`), Note: "it went through"})
	require.NoError(t, err, "it already completed, with its result")
	assert.Equal(t, domain.CallAnswer{Subtype: domain.ClientEventCallAnswer, CallID: "c2", Kind: domain.AnswerResult, Result: json.RawMessage(`{"charged":true}`), Note: "it went through", By: "op-1", ByPrivileged: true}, ans, "an operator's answer is stamped privileged")

	var in domain.AnswerInput
	require.NoError(t, json.Unmarshal([]byte(`{"call_id":"c2","result":null}`), &in))
	ans, err = domain.CheckCallAnswer(a, as(s, op), in)
	require.NoError(t, err, "it already completed, its result not given")
	assert.Equal(t, domain.AnswerResult, ans.Kind)
	assert.JSONEq(t, `null`, string(ans.Result))

	_, err = domain.CheckCallAnswer(a, as(s, ada), domain.AnswerInput{CallID: "c2", Result: json.RawMessage(`{}`)})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "who may answer is the approval's rule: %v", err)
	_, err = domain.CheckCallAnswer(a, as(s, op), domain.AnswerInput{CallID: "c2", Approved: &yes, Result: json.RawMessage(`{}`)})
	assert.True(t, domain.HasCode(err, "req.invalid"), "approved or a result, not both")
	_, err = domain.CheckCallAnswer(a, as(s, op), domain.AnswerInput{CallID: "c2", Error: ptr("x")})
	assert.True(t, domain.HasCode(err, "req.invalid"), "an interrupted call is not failed by its answerer")

	plain := heldAgent(domain.HeldCall{CallID: "c3", Tool: "charge", Reason: domain.HoldApproval, To: ops})
	_, err = domain.CheckCallAnswer(plain, as(s, op), domain.AnswerInput{CallID: "c3", Result: json.RawMessage(`{}`)})
	assert.True(t, domain.HasCode(err, "req.invalid"), "an ordinary approval takes no result")
}

func TestCheckCallAnswerForAnExternalCall(t *testing.T) {
	a := heldAgent(domain.HeldCall{CallID: "c5", Reason: domain.HoldExternal, Correlation: "job-7", TokenHash: domain.HashCallToken("s3cret")})
	cust := domain.Identity{Subject: "ada", Audience: domain.AudienceCustomer}
	svc := domain.Identity{Subject: "exporter", Audience: domain.AudienceService}
	ans, err := domain.CheckCallAnswer(a, as(domain.Session{}, svc), domain.AnswerInput{CallID: "c5", Result: json.RawMessage(`{"url":"x"}`)})
	require.NoError(t, err)
	assert.Equal(t, domain.AnswerComplete, ans.Kind)
	_, err = domain.CheckCallAnswer(a, as(domain.Session{}, cust), domain.AnswerInput{CallID: "c5", Result: json.RawMessage(`{}`)})
	assert.True(t, domain.HasCode(err, "auth.forbidden"))
	ans, err = domain.CheckCallAnswer(a, as(domain.Session{}, cust), domain.AnswerInput{CallID: "c5", Error: ptr("render failed"), Token: "s3cret"})
	require.NoError(t, err, "the token's holder answers")
	assert.Equal(t, domain.AnswerFail, ans.Kind)
	raw, _ := json.Marshal(ans)
	assert.NotContains(t, string(raw), "s3cret", "the token is never stored")
}

func TestAHoldIsAnErrorTheLoopRecognizes(t *testing.T) {
	var err error = &domain.Hold{Reason: domain.HoldApproval, Prompt: "refund over $100"}
	h, ok := domain.AsHold(fmt.Errorf("wrapped: %w", err))
	require.True(t, ok)
	assert.Equal(t, "refund over $100", h.Prompt)
	_, ok = domain.AsHold(errors.New("plain"))
	assert.False(t, ok)
}

// DecidedCalls reads the loop's decision notes off steps, by call id: every
// decision kind, nothing else (a request, another note, a body without a
// call id).
func TestDecidedCallsReadsTheDecisionNotes(t *testing.T) {
	note := func(kind, body string) domain.Note {
		return domain.Note{Type: domain.LoopNoteType(kind), Body: json.RawMessage(body)}
	}
	steps := []domain.TurnStep{
		{Notes: []domain.Note{note(domain.LedgerEventApprovalGranted, `{"call_id":"a"}`), note(domain.LedgerEventApprovalRequested, `{"call_id":"r"}`)}},
		{Notes: []domain.Note{note(domain.LedgerEventApprovalDenied, `{"call_id":"b"}`), note(domain.LedgerEventApprovalTimedOut, `{"call_id":"c"}`),
			note(domain.LedgerEventCallAnswered, `{"call_id":"d"}`), note(domain.LedgerEventCallTimedOut, `{"call_id":"e"}`),
			note(domain.LedgerEventCallAnswered, `{}`), {Type: "app.call_answered", Body: json.RawMessage(`{"call_id":"x"}`)}}},
	}
	assert.Equal(t, map[string]bool{"a": true, "b": true, "c": true, "d": true, "e": true}, domain.DecidedCalls(steps))
	assert.Empty(t, domain.DecidedCalls(nil))
}
