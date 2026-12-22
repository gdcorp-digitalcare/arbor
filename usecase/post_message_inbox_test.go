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

// refuse commits a step on agentID that sets its inbox control to in, as
// the actor's own step does (its state's key and its projection).
func (e *env) refuse(t *testing.T, agentID string, in *domain.InboxState) {
	t.Helper()
	ctx := context.Background()
	a, err := e.coord.GetAgent(ctx, agentID)
	require.NoError(t, err)
	c, ok, err := e.coord.ClaimAgent(ctx, agentID, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	state := domain.UpdateAgentState(a.State, func(s *domain.AgentState) { s.Inbox = in })
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{
		Recorded: json.RawMessage(`[]`), State: state, Projection: domain.ProjectAgent(state), Done: true,
		Send: []domain.Send{domain.InboxSend(agentID, in, domain.InboxBySelf, e.clock.Now())}}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, agentID, c.Agent.Epoch))
}

func postedKinds(t *testing.T, e *env, agentID string) []domain.MessageKind {
	t.Helper()
	var out []domain.MessageKind
	for _, m := range e.dueFor(t, agentID) {
		if m.Via == nil {
			out = append(out, m.Kind)
		}
	}
	return out
}

// The inbox control (model.md §2.2): a user message from a role the actor
// refuses is turned away at the door with conflict.inbox_refused, the
// actor's words its reason and in its details, and nothing lands. Another
// role's post lands, and so does a client event from the refused role; a
// service and an operator are not roles and are never refused, but a
// service posting as the refused participant is that participant's post.
func TestPostMessage_RefusedByTheInboxControl(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, customer)
	sid, front := res.Session.ID, res.Roots["front"]
	e.bootAgent(t, front)
	_, err := call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "staff-1"})
	require.NoError(t, err)
	post := func(id domain.Identity, asP string, kind domain.MessageKind, payload string) error {
		_, err := call(as(id), e.post.Coord, sid, asP, e.post.Do, usecase.PostMessageCmd{AgentID: front, Kind: kind, Payload: json.RawMessage(payload)})
		return err
	}
	require.NoError(t, post(customer, "", "", `{"text":"hello"}`), "open: accepted")

	e.refuse(t, front, &domain.InboxState{Refuse: []string{"customer"}, Reason: "resolved", Message: "This conversation is closed.", At: T0, By: domain.InboxBySelf})
	err = post(customer, "", "", `{"text":"one more thing"}`)
	require.Error(t, err)
	assert.Equal(t, domain.CodeInboxRefused, domain.CodeOf(err))
	assert.True(t, domain.HasCode(err, "conflict"), "409 at the edge")
	assert.False(t, domain.IsRetryable(err))
	de := domain.As(err)
	assert.Equal(t, "This conversation is closed.", de.Reason)
	assert.Equal(t, []domain.Detail{
		{Field: "role", Code: "refused", Message: "the role the actor refuses", Value: "customer"},
		{Field: "reason", Code: "inbox_reason", Message: "resolved"},
		{Field: "message", Code: "inbox_message", Message: "This conversation is closed."},
	}, de.Details)
	// the refused message is not stored; the door's record of the refusal
	// is, for the actor's next step to count (domain.KindInboxRefused)
	assert.Equal(t, []domain.MessageKind{domain.KindUserMsg, domain.KindInboxRefused}, postedKinds(t, e.env, front), "the message accepted before, and the refusal's record")
	var rec domain.Message
	for _, m := range e.dueFor(t, front) {
		if m.Kind == domain.KindInboxRefused {
			rec = m
		}
	}
	assert.JSONEq(t, `{"role":"customer","at":"`+e.clock.Now().UTC().Format(time.RFC3339Nano)+`"}`, string(rec.Payload))
	assert.NotContains(t, string(rec.Payload), "one more thing", "the refused words are not kept")
	assert.True(t, domain.AlwaysWakes(rec), "the record wakes the actor to count it")

	err = post(service, "p1", "", `{"text":"for the customer"}`)
	assert.Equal(t, domain.CodeInboxRefused, domain.CodeOf(err), "a service posting as the customer posts the customer's message")
	require.NoError(t, post(customer, "", domain.KindClientEvent, `{"subtype":"rpg.roll","total":9}`), "a client event still lands")
	require.NoError(t, post(service, "", "", `{"text":"from the backend"}`), "a service is no role")
	require.NoError(t, post(staffID, "", "", `{"text":"the staff"}`), "another role lands")
	assert.Equal(t, []domain.MessageKind{domain.KindUserMsg, domain.KindInboxRefused, domain.KindClientEvent, domain.KindUserMsg, domain.KindUserMsg}, postedKinds(t, e.env, front),
		"a second refusal while the first's record is unconsumed records nothing more")
	// every refusal is a ledger event, outside any step: who, the role,
	// the control's words; never the refused text
	evs, err := e.coord.LedgerEvents(context.Background(), sid, []string{domain.LedgerEventRefusedAtDoor}, 0, 0)
	require.NoError(t, err)
	require.Len(t, evs, 2, "both refusals")
	for _, ev := range evs {
		assert.Equal(t, front, ev.FromAgent)
		var p domain.RefusedAtDoorPayload
		require.NoError(t, json.Unmarshal(ev.Payload, &p))
		assert.Equal(t, domain.RefusedAtDoorPayload{Participant: "p1", Role: "customer", Reason: "resolved", Message: "This conversation is closed.", At: p.At}, p)
		assert.NotContains(t, string(ev.Payload), "one more thing")
		assert.NotContains(t, string(ev.Payload), "for the customer")
	}

	// a staff member is refused now and the customer is not: but a staff member is an
	// operator (sessions:read_all), and an operator is never refused
	e.refuse(t, front, &domain.InboxState{Refuse: []string{"staff"}, At: T0, By: domain.InboxByOperator})
	require.NoError(t, post(customer, "", "", `{"text":"thanks"}`))
	require.NoError(t, post(staffID, "", "", `{"text":"still here"}`))
	e.refuse(t, front, nil)
	require.NoError(t, post(customer, "", "", `{"text":"open again"}`))
}

// The operator's write (POST …/agents/{agent}/inbox): a platform message
// to the actor carrying the whole list, "all" expanded to the declared
// roles; an undeclared role is refused with its field; a parked or closed
// actor refuses it as a post would be refused.
func TestSetInbox_LeavesAMessageForTheActor(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, customer)
	sid, front := res.Session.ID, res.Roots["front"]
	e.bootAgent(t, front)
	set := usecase.SetInbox{Coord: e.coord, Clock: e.clock, IDs: e.ids}

	out, err := call(as(employee), e.coord, sid, "", set.Do, usecase.SetInboxCmd{AgentID: front, Refuse: []string{"staff", "customer"}, Reason: "resolved", Message: "Closed."})
	require.NoError(t, err)
	assert.Equal(t, domain.InboxSet{Refuse: []string{"customer", "staff"}, Reason: "resolved", Message: "Closed."}, out.Inbox)
	due := e.dueFor(t, front)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindInbox, due[0].Kind)
	assert.Equal(t, out.MessageID, due[0].ID)
	assert.Empty(t, due[0].FromAgent, "from outside")
	assert.Nil(t, due[0].Speaker, "an operator is no role")
	assert.JSONEq(t, `{"refuse":["customer","staff"],"reason":"resolved","message":"Closed."}`, string(due[0].Payload))
	assert.Nil(t, domain.InboxOf(mustAgent(t, e.env, front)), "the actor's step sets it, not the write")

	out, err = call(as(employee), e.coord, sid, "", set.Do, usecase.SetInboxCmd{AgentID: front, All: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"customer", "observer", "staff"}, out.Inbox.Refuse, "all: every declared role")
	out, err = call(as(employee), e.coord, sid, "", set.Do, usecase.SetInboxCmd{AgentID: front})
	require.NoError(t, err)
	assert.Equal(t, []string{}, out.Inbox.Refuse, "none: accept everyone")

	_, err = call(as(employee), e.coord, sid, "", set.Do, usecase.SetInboxCmd{AgentID: front, Refuse: []string{"customer", "admin"}})
	assert.Equal(t, []string{"refuse[1]:not_declared"}, codesOf(err))
	_, err = call(as(employee), e.coord, sid, "", set.Do, usecase.SetInboxCmd{AgentID: front, All: true, Refuse: []string{"customer"}})
	assert.True(t, domain.HasCode(err, "req.invalid"), "all or a list, not both")
	_, err = call(as(employee), e.coord, sid, "", set.Do, usecase.SetInboxCmd{AgentID: "nobody"})
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)

	e.park(t, front)
	_, err = call(as(employee), e.coord, sid, "", set.Do, usecase.SetInboxCmd{AgentID: front, All: true})
	assert.Equal(t, domain.CodeParked, domain.CodeOf(err))
}

// park commits a step that parks agentID, with its park event.
func (e *env) park(t *testing.T, agentID string) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, agentID, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	park := domain.Park{Reason: "max_retries", Error: "crashed 3 times", Step: 1}
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), Status: domain.AgentParked, Send: []domain.Send{domain.EventSend(parkEvent(park))}, Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, agentID, c.Agent.Epoch))
}
