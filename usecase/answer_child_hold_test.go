package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/usecase"
)

// childHoldEnv is a session whose root has spawned two children, "kid" and
// "other", and a grandchild "grand" under kid; kid holds an approval
// addressed to its parent, other one addressed to the operators.
func childHoldEnv(t *testing.T) (e *env, session, root, kid, other string, answer usecase.AnswerChildHold) {
	e, session, root, kid, other, _, answer = childHoldEnv3(t)
	return
}

// childHoldEnv3 adds a third child, "plain", whose approval names no addressee.
func childHoldEnv3(t *testing.T) (e *env, session, root, kid, other, plain string, answer usecase.AnswerChildHold) {
	t.Helper()
	e = newEnv(t)
	created := e.createCare(t, customer)
	root = created.Roots["one"]
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, root, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	now := e.clock.Now()
	place := func(id string) string {
		out, perr := domain.PlacedID(domain.PlacementOf(created.Session.ID), id)
		require.NoError(t, perr)
		return out
	}
	kid, other, plain = place("kid"), place("other"), place("plain")
	mk := func(id, parent string) domain.Send {
		return domain.SpawnSend(domain.Agent{ID: id, SessionID: created.Session.ID, ParentID: parent, DefinitionURN: "care:researcher:1", Status: domain.AgentInitializing,
			State: json.RawMessage(`{}`), MaxLifetimeAt: now.Add(time.Hour), CreatedAt: now},
			domain.Message{ID: "boot-" + id, SessionID: created.Session.ID, ToAgent: id, Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: now, CreatedAt: now})
	}
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Done: true, Send: []domain.Send{mk(kid, root), mk(other, root), mk(plain, root)}}}, now))
	require.NoError(t, e.coord.ReleaseLease(ctx, root, c.Agent.Epoch))
	for _, id := range []string{kid, other, plain} {
		e.bootAgent(t, id)
	}
	e.holdCalls(t, kid, domain.HeldCall{CallID: "c1", Tool: "ws_push", Reason: domain.HoldApproval, Prompt: "push b1 (3 files)", Arguments: json.RawMessage(`{"branch":"b1"}`), To: &domain.CallAddressee{Parent: true}})
	e.holdCalls(t, other, domain.HeldCall{CallID: "c2", Tool: "ws_push", Reason: domain.HoldApproval, To: &domain.CallAddressee{Operators: true}})
	e.holdCalls(t, plain, domain.HeldCall{CallID: "c3", Tool: "ws_push", Reason: domain.HoldApproval})
	svc := domain.ServiceIdentity(usecase.RelaySubject)
	answer = usecase.AnswerChildHold{Agents: e.coord, Messages: e.coord, Callers: usecase.Callers{Coord: e.coord}, Post: e.post, Identity: svc}
	return e, created.Session.ID, root, kid, other, plain, answer
}

// The parent answers its child's hold: the approval lands on the child as
// the door's own answer, from the relay, and says for whom it was passed on.
func TestAnswerChildHold_TheParentApproves(t *testing.T) {
	e, s, root, kid, _, answer := childHoldEnv(t)
	decision := e.decide(t, s, root, "approve go ahead")
	require.NoError(t, answer.Do(context.Background(), usecase.ChildHoldAnswer{Session: s, Parent: root, Child: kid, CallID: "c1", Approved: true, Note: "ship it", Decision: decision, Batch: []string{decision}}))
	due := e.dueFor(t, kid)
	require.Len(t, due, 1)
	got, ok := domain.IsCallAnswer(due[0])
	require.True(t, ok)
	assert.True(t, got.Approved())
	assert.Equal(t, "c1", got.CallID)
	assert.Equal(t, "ship it", got.Note)
	assert.Equal(t, "cust-1", got.By, "the answer row says who decided: the speaker of the message that carried the decision")
	assert.Equal(t, usecase.RelaySubject, got.PostedBy, "and who passed it on: the relay")
}

// decide posts the participant's decision to actor to, and returns the message's id.
func (e *env) decide(t *testing.T, session, to, text string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"text": text})
	res, err := call(as(customer), e.post.Coord, session, "", e.post.Do, usecase.PostMessageCmd{AgentID: to, Payload: body})
	require.NoError(t, err)
	return res.MessageID
}

// The parent's code names the message that carried the decision, never the person: a message that was not
// posted to this parent, by a participant, in this session is refused, and nothing lands.
func TestAnswerChildHold_TheDecisionIsTheMessagesNotTheCodes(t *testing.T) {
	e, s, root, kid, _, answer := childHoldEnv(t)
	var sibling string // another exposed root of the session: a message to it is not a decision for root
	agents, err := e.coord.ListAgents(context.Background(), s)
	require.NoError(t, err)
	for _, a := range agents {
		if a.ParentID == "" && a.ID != root {
			sibling = a.ID
		}
	}
	require.NotEmpty(t, sibling)
	sess, err := e.coord.GetSession(context.Background(), s)
	require.NoError(t, err)
	p := sess.Participants[0]
	// a participant's message, but to another actor
	_, _, err = e.coord.InsertMessage(context.Background(), domain.Message{ID: "said-to-sibling", SessionID: s, ToAgent: sibling, Kind: domain.KindUserMsg,
		Speaker: &domain.Speaker{Participant: p.ID, Role: p.Role}, Payload: json.RawMessage(`{"text":"approve"}`), DeliverAt: e.clock.Now(), CreatedAt: e.clock.Now()}, e.clock.Now())
	require.NoError(t, err)
	forged := map[string]string{
		"a message posted to another actor": "said-to-sibling",
		"a message that does not exist":     "no-such-message",
	}
	// a message from no participant (nothing stamped a speaker on it)
	_, _, err = e.coord.InsertMessage(context.Background(), domain.Message{ID: "nobody-says", SessionID: s, ToAgent: root, Kind: domain.KindUserMsg,
		Payload: json.RawMessage(`{"text":"approve"}`), DeliverAt: e.clock.Now(), CreatedAt: e.clock.Now()}, e.clock.Now())
	require.NoError(t, err)
	forged["a message from no participant"] = "nobody-says"
	// a participant's message to the parent, from a turn before this one: not in the batch
	older := e.decide(t, s, root, "approve")
	// a message the parent sent itself, forwarding a speaker: posted from an actor, not from outside
	_, _, err = e.coord.InsertMessage(context.Background(), domain.Message{ID: "self-sent", SessionID: s, ToAgent: root, FromAgent: root, Kind: domain.KindUserMsg,
		Speaker: &domain.Speaker{Participant: p.ID, Role: p.Role}, Payload: json.RawMessage(`{"text":"approve"}`), DeliverAt: e.clock.Now(), CreatedAt: e.clock.Now()}, e.clock.Now())
	require.NoError(t, err)
	forged["a self-sent user_msg"] = "self-sent"
	for name, id := range forged {
		err := answer.Do(context.Background(), usecase.ChildHoldAnswer{Session: s, Parent: root, Child: kid, CallID: "c1", Approved: true, Decision: id, Batch: []string{id}})
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "auth.forbidden") || domain.HasCode(err, "not_found"), "%s: %v", name, err)
	}
	// the older message is genuine, and is refused only for not being this turn's
	err = answer.Do(context.Background(), usecase.ChildHoldAnswer{Session: s, Parent: root, Child: kid, CallID: "c1", Approved: true, Decision: older, Batch: []string{"this-turns-message"}})
	require.Error(t, err, "a message of an earlier turn is not this turn's decision")
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "%v", err)
	assert.Empty(t, e.dueFor(t, kid), "nothing landed")
	require.NoError(t, answer.Do(context.Background(), usecase.ChildHoldAnswer{Session: s, Parent: root, Child: kid, CallID: "c1", Approved: true, Decision: older, Batch: []string{older}}),
		"the same message, in the batch, is accepted")
}

// Without a decision message the relay answers as itself.
func TestAnswerChildHold_WithoutADecisionTheRelayAnswersAsItself(t *testing.T) {
	e, s, root, kid, _, answer := childHoldEnv(t)
	require.NoError(t, answer.Do(context.Background(), usecase.ChildHoldAnswer{Session: s, Parent: root, Child: kid, CallID: "c1", Approved: true}))
	got, _ := domain.IsCallAnswer(e.dueFor(t, kid)[0])
	assert.Equal(t, usecase.RelaySubject, got.By)
	assert.Empty(t, got.PostedBy)
}

// The parent reads the call it is asked about through the relay (the event on its stream carries none of it):
// the tool, the prompt and the arguments, for a hold addressed to it and no other.
func TestAnswerChildHold_TheParentReadsTheHold(t *testing.T) {
	_, s, root, kid, other, answer := childHoldEnv(t)
	v, err := answer.Hold(context.Background(), usecase.ChildHoldRef{Session: s, Parent: root, Child: kid, CallID: "c1"})
	require.NoError(t, err)
	assert.Equal(t, "ws_push", v.Tool)
	assert.Equal(t, "push b1 (3 files)", v.Prompt)
	assert.JSONEq(t, `{"branch":"b1"}`, string(v.Arguments))
	for name, ref := range map[string]usecase.ChildHoldRef{
		"a sibling":          {Session: s, Parent: other, Child: kid, CallID: "c1"},
		"a stranger":         {Session: s, Parent: "nobody", Child: kid, CallID: "c1"},
		"an operators' hold": {Session: s, Parent: root, Child: other, CallID: "c2"},
		"no such call":       {Session: s, Parent: root, Child: kid, CallID: "nope"},
	} {
		_, err := answer.Hold(context.Background(), ref)
		require.Error(t, err, name)
	}
}

// A hold that names no addressee is anyone's who may post, not the parent's: the relay refuses it, and
// says what it waits on (Describe is safe on no addressee).
func TestAnswerChildHold_AHoldWithNoAddresseeIsRefused(t *testing.T) {
	e, s, root, _, _, plain, answer := childHoldEnv3(t)
	err := answer.Do(context.Background(), usecase.ChildHoldAnswer{Session: s, Parent: root, Child: plain, CallID: "c3", Approved: true})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "%v", err)
	assert.Contains(t, domain.As(err).Reason, "anyone who may post")
	assert.Empty(t, e.dueFor(t, plain))
}

// The door honours ByParent only when the command carries it: an answer posted by the relay's identity
// to a hold addressed to the parent, without AsParent, is the service's own (the floor), and a participant
// delegated by it is refused.
func TestAnswerChildHold_TheDoorNeedsTheParentsMark(t *testing.T) {
	e, s, _, kid, _, _ := childHoldEnv(t)
	sess, _ := e.coord.GetSession(context.Background(), s)
	p := sess.Participants[0]
	ctx := domain.WithIdentity(context.Background(), domain.Delegated(domain.Identity{Subject: p.Subject, Audience: p.Audience}, domain.ServiceIdentity(usecase.RelaySubject)))
	c, err := usecase.Callers{Coord: e.coord}.Session(ctx, s)
	require.NoError(t, err)
	_, err = e.post.Do(ctx, c, usecase.PostMessageCmd{AgentID: kid, Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"c1","approved":true}`)})
	require.Error(t, err, "no AsParent: a participant, delegated or not, is not the holder's parent")
	assert.Empty(t, e.dueFor(t, kid))
	_, err = e.post.Do(ctx, c, usecase.PostMessageCmd{AgentID: kid, Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"c1","approved":true}`), AsParent: "somebody-else"})
	require.Error(t, err, "AsParent names an actor that is not the holder's parent")
	assert.Empty(t, e.dueFor(t, kid))
}

func TestAnswerChildHold_TheParentDenies(t *testing.T) {
	e, s, root, kid, _, answer := childHoldEnv(t)
	require.NoError(t, answer.Do(context.Background(), usecase.ChildHoldAnswer{Session: s, Parent: root, Child: kid, CallID: "c1"}))
	got, _ := domain.IsCallAnswer(e.dueFor(t, kid)[0])
	assert.Equal(t, domain.AnswerDeny, got.Kind)
}

// Nobody else answers it this way: not the child itself, a sibling, a
// stranger, and not a hold addressed to someone else; nothing lands.
func TestAnswerChildHold_OnlyTheParentAnswersAHoldAddressedToIt(t *testing.T) {
	e, s, root, kid, other, answer := childHoldEnv(t)
	for name, in := range map[string]usecase.ChildHoldAnswer{
		"the child itself":         {Session: s, Parent: kid, Child: kid, CallID: "c1", Approved: true},
		"a sibling":                {Session: s, Parent: other, Child: kid, CallID: "c1", Approved: true},
		"a stranger":               {Session: s, Parent: "nobody", Child: kid, CallID: "c1", Approved: true},
		"another session":          {Session: "s-elsewhere", Parent: root, Child: kid, CallID: "c1", Approved: true},
		"a hold for the operators": {Session: s, Parent: root, Child: other, CallID: "c2", Approved: true},
	} {
		err := answer.Do(context.Background(), in)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "auth.forbidden"), "%s: %v", name, err)
	}
	assert.Empty(t, e.dueFor(t, kid))
	assert.Empty(t, e.dueFor(t, other))

	err := answer.Do(context.Background(), usecase.ChildHoldAnswer{Session: s, Parent: root, Child: kid, CallID: "c-none", Approved: true})
	assert.True(t, domain.HasCode(err, domain.CodeNoPendingApproval), "a call that is not waiting: %v", err)
}

// A second answer is the door's one-winner rule: the first stands.
func TestAnswerChildHold_ASecondAnswerIsRefused(t *testing.T) {
	e, s, root, kid, _, answer := childHoldEnv(t)
	in := usecase.ChildHoldAnswer{Session: s, Parent: root, Child: kid, CallID: "c1", Approved: true}
	require.NoError(t, answer.Do(context.Background(), in))
	in.Approved = false
	_ = answer.Do(context.Background(), in)
	require.Len(t, e.dueFor(t, kid), 1, "one answer landed")
	got, _ := domain.IsCallAnswer(e.dueFor(t, kid)[0])
	assert.True(t, got.Approved(), "the first stands")
}
