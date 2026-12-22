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

// decideCalls claims agentID and commits what an answering turn's first
// step commits (the loop's decision notes, each {call_id, ...}), and no
// final step: the turn is still running, its state the claimed one, the
// calls in it. The lease is kept.
func (e *env) decideCalls(t *testing.T, agentID string, notes ...domain.Note) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, agentID, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Notes: notes}}, e.clock.Now()))
}

func decisionNote(kind, callID string) domain.Note {
	body, _ := json.Marshal(map[string]any{"call_id": callID, "by": "op-1"})
	return domain.Note{Type: domain.LoopNoteType(kind), Body: body}
}

// H5 (docs/held-calls.md §6): between the answering turn's decision and its
// final step, the committed state still holds the call. The door asks the
// steps since the last final one as well: a call they decided is no longer
// waiting, and a further answer is refused as for a call that is not held
// (conflict.no_pending_call, or no_pending_approval for an approval), with
// a detail that says it was answered. Nothing lands. A call of the same
// record the steps did not decide is answered as before.
func TestPostMessage_AnAnswerAfterTheDecisionIsRefused(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	e.holdCalls(t, one,
		domain.HeldCall{CallID: "c1", Tool: "wipe", Reason: domain.HoldApproval},
		domain.HeldCall{CallID: "c2", Tool: "pick_delivery_slot", Reason: domain.HoldClient},
		domain.HeldCall{CallID: "c3", Tool: "pick_delivery_slot", Reason: domain.HoldClient},
	)
	e.decideCalls(t, one, decisionNote(domain.LedgerEventApprovalGranted, "c1"), decisionNote(domain.LedgerEventCallAnswered, "c2"))
	a, err := e.coord.GetAgent(context.Background(), one)
	require.NoError(t, err)
	require.Len(t, domain.Shown(a).Held, 3, "the committed state still holds every call")

	post := func(id domain.Identity, payload string) error {
		_, err := call(as(id), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent, Payload: json.RawMessage(payload)})
		return err
	}
	answered := domain.Detail{Field: "call_id", Code: "already_answered", Message: "the call is answered; the turn that took the answer is still running"}

	err = post(employee, `{"subtype":"call_answer","call_id":"c1","approved":true}`)
	require.Error(t, err)
	de := domain.As(err)
	assert.Equal(t, domain.CodeNoPendingApproval, de.Code)
	assert.Equal(t, `tool call "c1" is already answered; it is not waiting for approval`, de.Reason)
	assert.False(t, de.Retryable)
	assert.Equal(t, []domain.Detail{answered}, de.Details)

	err = post(customer, `{"subtype":"call_answer","call_id":"c2","result":{"slot":"mon"}}`)
	require.Error(t, err)
	de = domain.As(err)
	assert.Equal(t, domain.CodeNoPendingCall, de.Code)
	assert.Equal(t, `tool call "c2" is already answered; it is not waiting for an answer`, de.Reason)
	assert.Equal(t, []domain.Detail{answered}, de.Details)
	assert.Empty(t, e.dueFor(t, one), "nothing landed")

	require.NoError(t, post(customer, `{"subtype":"call_answer","call_id":"c3","result":{"slot":"fri"}}`), "a call the steps did not decide is answered")
	assert.Len(t, e.dueFor(t, one), 1)
}

// commitFinal claims agentID and commits one final step with notes and,
// when status is set, that status; the state is left as it is (a park, an
// unpark, a pass that recorded nothing).
func (e *env) commitFinal(t *testing.T, agentID string, status domain.AgentStatus, notes ...domain.Note) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, agentID, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Notes: notes, Consumed: seqs, Status: status, Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, agentID, c.Agent.Epoch))
}

// holdCallsAsCommitted is holdCalls with the holding step's notes: the
// request of each call, as the loop records it.
func (e *env) holdCallsAsCommitted(t *testing.T, agentID string, calls ...domain.HeldCall) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, agentID, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	var notes []domain.Note
	for _, h := range calls {
		kind := domain.LedgerEventCallRequested
		if h.Reason == domain.HoldApproval {
			kind = domain.LedgerEventApprovalRequested
		}
		notes = append(notes, decisionNote(kind, h.CallID))
	}
	held := domain.WithHeld(json.RawMessage(`{}`), &domain.HoldState{Calls: calls})
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Notes: notes, State: held, Projection: domain.ProjectAgent(held), Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, agentID, c.Agent.Epoch))
}

// H26 (docs/held-calls.md §6): the answering turn decided the approval and
// crashed, the turn that resumed it parked (parked_resume, max retries),
// and an operator unparked the actor. A park never touches the state: the
// call is still in the committed record, its decision behind two final
// steps. The door reads the steps since the call was held and refuses a
// fresh approval as it does during the answering turn (H5).
func TestPostMessage_AnApprovalAfterAParkOfADecidedCallIsRefused(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	e.holdCallsAsCommitted(t, one, domain.HeldCall{CallID: "c2", Tool: "wipe", Reason: domain.HoldApproval})
	e.decideCalls(t, one, decisionNote(domain.LedgerEventApprovalGranted, "c2"))
	ctx := context.Background()
	a, err := e.coord.GetAgent(ctx, one)
	require.NoError(t, err)
	require.NoError(t, e.coord.ReleaseLease(ctx, one, a.Epoch)) // the node died
	e.commitFinal(t, one, domain.AgentParked)                   // the resumed turn parked
	now := e.clock.Now()
	_, _, err = e.coord.InsertMessage(ctx, domain.Message{ID: "unpark-1", SessionID: created.Session.ID, ToAgent: one, Kind: domain.KindUnpark,
		Payload: json.RawMessage(`{"by":"operator","reason":"parked_resume"}`), DeliverAt: now, CreatedAt: now}, now)
	require.NoError(t, err)
	e.commitFinal(t, one, domain.AgentRunning) // the unpark's turn
	a, err = e.coord.GetAgent(ctx, one)
	require.NoError(t, err)
	require.Equal(t, domain.AgentRunning, a.Status)
	require.Len(t, domain.Shown(a).Held, 1, "the park left the call in the committed record")

	_, err = call(as(employee), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent,
		Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"c2","approved":true}`)})
	require.Error(t, err)
	de := domain.As(err)
	assert.Equal(t, domain.CodeNoPendingApproval, de.Code)
	assert.Equal(t, []domain.Detail{{Field: "call_id", Code: "already_answered", Message: "the call is answered; the turn that took the answer is still running"}}, de.Details)
	assert.Empty(t, e.dueFor(t, one), "nothing landed")
}

// The door's read is bounded by the step that held the calls: a decision of
// the same call id before it (an earlier hold that reused the id) is not
// this hold's, and the answer is accepted.
func TestPostMessage_TheDoorReadsNoFurtherBackThanTheHold(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	e.commitFinal(t, one, "", decisionNote(domain.LedgerEventCallAnswered, "c2")) // an earlier hold's
	e.holdCallsAsCommitted(t, one, domain.HeldCall{CallID: "c2", Tool: "pick_delivery_slot", Reason: domain.HoldClient})
	e.commitFinal(t, one, "") // a pass
	_, err := call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent,
		Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"c2","result":{"slot":"fri"}}`)})
	require.NoError(t, err)
	assert.Len(t, e.dueFor(t, one), 1)
}

// An interrupted call held as an approval (the resume rule's ask) is an
// ordinary held approval at the door: its first answer is accepted, and
// once the answering turn has committed its decision a second is refused
// as already answered, whichever of the three answers either is
// (approved, denied, or the result of a call that had completed).
func TestPostMessage_ASecondAnswerToAnInterruptedCallIsRefused(t *testing.T) {
	answers := map[string]string{
		"approved":  `{"subtype":"call_answer","call_id":"k1","approved":true}`,
		"denied":    `{"subtype":"call_answer","call_id":"k1","approved":false}`,
		"completed": `{"subtype":"call_answer","call_id":"k1","result":{"charged":1200}}`,
	}
	for name, second := range answers {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			created := e.createCare(t, customer)
			one := created.Roots["one"]
			e.bootAgent(t, one)
			e.holdCallsAsCommitted(t, one, domain.HeldCall{CallID: "k1", Tool: "charge", Reason: domain.HoldApproval, Interrupted: true,
				Prompt: domain.InterruptedPrompt("charge"), To: &domain.CallAddressee{Operators: true}})
			post := func(payload string) error {
				_, err := call(as(employee), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent, Payload: json.RawMessage(payload)})
				return err
			}
			require.NoError(t, post(answers["approved"]), "the first answer is accepted")
			e.decideCalls(t, one, decisionNote(domain.LedgerEventApprovalGranted, "k1"))
			err := post(second)
			require.Error(t, err)
			de := domain.As(err)
			assert.Contains(t, []string{domain.CodeNoPendingApproval, domain.CodeNoPendingCall}, de.Code)
			assert.Equal(t, []domain.Detail{{Field: "call_id", Code: "already_answered", Message: "the call is answered; the turn that took the answer is still running"}}, de.Details)
		})
	}
}

// K-63: an answer retried after the turn that took it settled the call (the
// final step consumed the answer and removed the hold from the state) is
// found in the actor's own ledger by its call id: the same answer from the
// same answerer is the repeat (the stored message), another is refused as
// answered, and a call never answered is still not waiting.
func TestPostMessage_AnAnswerRetriedAfterTheCallSettledIsRepeated(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	e.holdCallsAsCommitted(t, one, domain.HeldCall{CallID: "c2", Tool: "pick_delivery_slot", Reason: domain.HoldClient})
	post := func(payload string) (usecase.PostMessageResult, error) {
		return call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent, Payload: json.RawMessage(payload)})
	}
	const answer = `{"subtype":"call_answer","call_id":"c2","result":{"slot":"fri"}}`
	first, err := post(answer)
	require.NoError(t, err)

	// the answering turn takes the answer and settles the call: the final
	// step consumes it and the state no longer holds the call
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, one, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	require.Equal(t, []int64{first.Seq}, seqs)
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: one, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Notes: []domain.Note{decisionNote(domain.LedgerEventCallAnswered, "c2")},
			State: json.RawMessage(`{}`), Projection: domain.ProjectAgent(json.RawMessage(`{}`)), Consumed: seqs, Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, one, c.Agent.Epoch))
	a, err := e.coord.GetAgent(ctx, one)
	require.NoError(t, err)
	require.Empty(t, domain.Shown(a).Held, "the settling turn removed the hold")

	again, err := post(`{"subtype":"call_answer","call_id":"c2","result":{ "slot": "fri" }}`)
	require.NoError(t, err, "the retry of an answer that landed and settled the call is answered")
	assert.Equal(t, first.Seq, again.Seq)
	assert.Empty(t, again.MessageID, "the ledger does not keep a message's id: the seq names the stored message")
	assert.Empty(t, e.dueFor(t, one), "nothing landed twice")

	_, err = post(`{"subtype":"call_answer","call_id":"c2","result":{"slot":"mon"}}`)
	require.Error(t, err)
	assert.Equal(t, domain.CodeNoPendingCall, domain.As(err).Code, "another answer is refused as answered")
	assert.Equal(t, "already_answered", domain.As(err).Details[0].Code)

	_, err = post(`{"subtype":"call_answer","call_id":"never","result":{"slot":"fri"}}`)
	require.Error(t, err)
	assert.Equal(t, domain.CodeNoPendingCall, domain.As(err).Code)
	assert.Equal(t, "not_pending", domain.As(err).Details[0].Code, "a call never answered is not waiting")
}
