package domain_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

var inboxAt = time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)

func strp(s string) *string { return &s }

// refuse adds, accept removes, set replaces; no roles means every declared
// one; what refuses nobody is no control at all.
func TestApplyInbox_RefuseAddsAcceptRemovesSetReplaces(t *testing.T) {
	declared := []string{"customer", "employee", "vendor"}
	s, err := domain.ApplyInbox(nil, domain.InboxChange{Op: domain.InboxRefuse, Roles: []string{"customer"}, Reason: strp("resolved"), Message: strp("This conversation is closed.")}, declared, domain.InboxBySelf, inboxAt)
	require.NoError(t, err)
	assert.Equal(t, &domain.InboxState{Refuse: []string{"customer"}, Reason: "resolved", Message: "This conversation is closed.", At: inboxAt, By: domain.InboxBySelf}, s)
	assert.True(t, s.Refuses("customer"))
	assert.False(t, s.Refuses("employee"))
	assert.False(t, s.Refuses(""), "a caller who holds no role is never refused")
	var none *domain.InboxState
	assert.False(t, none.Refuses("customer"), "no control refuses nobody")

	later := inboxAt.Add(time.Minute)
	s2, err := domain.ApplyInbox(s, domain.InboxChange{Op: domain.InboxRefuse, Roles: []string{"vendor", "vendor"}}, declared, domain.InboxBySelf, later)
	require.NoError(t, err)
	assert.Equal(t, []string{"customer", "vendor"}, s2.Refuse, "a second refuse adds")
	assert.Equal(t, "This conversation is closed.", s2.Message, "the words it is not given stay")
	assert.Equal(t, []string{"customer"}, s.Refuse, "the control it was given is not changed")

	all, err := domain.ApplyInbox(nil, domain.InboxChange{Op: domain.InboxRefuse, All: true}, declared, domain.InboxBySelf, inboxAt)
	require.NoError(t, err)
	assert.Equal(t, declared, all.Refuse, "no roles: every declared role, as a plain list")
	one, err := domain.ApplyInbox(all, domain.InboxChange{Op: domain.InboxAccept, Roles: []string{"employee"}}, declared, domain.InboxBySelf, later)
	require.NoError(t, err)
	assert.Equal(t, []string{"customer", "vendor"}, one.Refuse, "accept(['employee']) after refuse() reopens one")
	cleared, err := domain.ApplyInbox(one, domain.InboxChange{Op: domain.InboxAccept, All: true}, declared, domain.InboxBySelf, later)
	require.NoError(t, err)
	assert.Nil(t, cleared, "accept() clears the list: no control")
	gone, err := domain.ApplyInbox(one, domain.InboxChange{Op: domain.InboxAccept, Roles: []string{"customer", "vendor"}}, declared, domain.InboxBySelf, later)
	require.NoError(t, err)
	assert.Nil(t, gone)

	set, err := domain.ApplyInbox(s2, domain.InboxChange{Op: domain.InboxReplace, Roles: []string{"employee"}}, declared, domain.InboxByOperator, later)
	require.NoError(t, err)
	assert.Equal(t, &domain.InboxState{Refuse: []string{"employee"}, At: later, By: domain.InboxByOperator}, set, "a set replaces the list and the words")
	open, err := domain.ApplyInbox(s2, domain.InboxChange{Op: domain.InboxReplace, Roles: []string{}}, declared, domain.InboxByOperator, later)
	require.NoError(t, err)
	assert.Nil(t, open)
}

// A role the app does not declare is refused where it is named, with the
// field; `*` is not a role; the words have limits.
func TestApplyInbox_RefusesAnUndeclaredRole(t *testing.T) {
	declared := []string{"customer", "employee"}
	for _, r := range []string{"admin", "*", ""} {
		_, err := domain.ApplyInbox(nil, domain.InboxChange{Op: domain.InboxRefuse, Roles: []string{"customer", r}}, declared, domain.InboxBySelf, inboxAt)
		require.Error(t, err, r)
		assert.True(t, domain.HasCode(err, "req.invalid"), r)
		var de *domain.Error
		require.ErrorAs(t, err, &de)
		require.Len(t, de.Details, 1)
		assert.Equal(t, "roles[1]", de.Details[0].Field)
		assert.Equal(t, "not_declared", de.Details[0].Code)
	}
	_, err := domain.ApplyInbox(nil, domain.InboxChange{Op: domain.InboxAccept, Roles: []string{"admin"}}, declared, domain.InboxBySelf, inboxAt)
	assert.True(t, domain.HasCode(err, "req.invalid"), "accept checks the roles too")
	_, err = domain.ApplyInbox(nil, domain.InboxChange{Op: domain.InboxRefuse, All: true, Reason: strp("two\nlines")}, declared, domain.InboxBySelf, inboxAt)
	assert.True(t, domain.HasCode(err, "req.invalid"), "a reason is one line")
	_, err = domain.ApplyInbox(nil, domain.InboxChange{Op: domain.InboxRefuse, All: true, Message: strp(strings.Repeat("a", domain.MaxInboxMessage+1))}, declared, domain.InboxBySelf, inboxAt)
	assert.True(t, domain.HasCode(err, "req.invalid"), "a message has a limit")
	_, err = domain.ApplyInbox(nil, domain.InboxChange{Op: "close"}, declared, domain.InboxBySelf, inboxAt)
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

// The control sits in the agent's own state beside the platform's other
// keys and is projected as the status is; a read shows it from the
// projection, never the state.
func TestInbox_ProjectedAsTheStatusIs(t *testing.T) {
	in := &domain.InboxState{Refuse: []string{"customer"}, Message: "Closed.", At: inboxAt, By: domain.InboxBySelf}
	state := domain.UpdateAgentState(json.RawMessage(`{"n":1}`), func(s *domain.AgentState) { s.Inbox = in })
	assert.Equal(t, in, domain.InboxOf(domain.Agent{State: state}))
	assert.Nil(t, domain.InboxOf(domain.Agent{State: json.RawMessage(`{"n":1}`)}))
	a := domain.Agent{Status: domain.AgentRunning, State: state}
	assert.Nil(t, domain.Shown(a).Inbox, "the state is not read")
	a.Projection = domain.ProjectAgent(state)
	assert.Equal(t, in, domain.Shown(a).Inbox)
	a.Status = domain.AgentParked
	assert.Equal(t, in, domain.Shown(a).Inbox, "the lifecycle goes over the status, not the inbox")
	cleared := domain.UpdateAgentState(state, func(s *domain.AgentState) { s.Inbox = nil })
	assert.JSONEq(t, `{"n":1}`, string(cleared), "nothing else kept: the key goes")

	// an actor's projection is its own: the host keeps the control in it
	assert.JSONEq(t, `{"open":2,"inbox":{"refuse":["customer"],"message":"Closed.","at":"2026-11-06T12:00:00Z","by":"self"}}`,
		string(domain.WithProjectedInbox(json.RawMessage(`{"open":2}`), in)))
	assert.JSONEq(t, `{"open":2}`, string(domain.WithProjectedInbox(json.RawMessage(`{"open":2,"inbox":{"refuse":["x"]}}`), nil)))
	assert.JSONEq(t, `{"inbox":{"refuse":["customer"],"message":"Closed.","at":"2026-11-06T12:00:00Z","by":"self"}}`, string(domain.WithProjectedInbox(nil, in)))
	assert.JSONEq(t, `[1,2]`, string(domain.WithProjectedInbox(json.RawMessage(`[1,2]`), in)), "a projection that is no object is the actor's alone")
	assert.Equal(t, in, domain.AgentProjectionOf(domain.WithProjectedInbox(json.RawMessage(`{"open":2}`), in)).Inbox)
}

// Every change is an `inbox` entry for no participant; reopening says so
// with an empty list.
func TestInboxSend_IsAnEntryForNoParticipant(t *testing.T) {
	in := &domain.InboxState{Refuse: []string{"customer"}, Reason: "resolved", Message: "Closed.", At: inboxAt, By: domain.InboxByOperator}
	s := domain.InboxSend("a", in, "", time.Time{})
	assert.Equal(t, domain.ToNoOne, s.To)
	assert.Equal(t, domain.LedgerEventInbox, s.Type)
	assert.JSONEq(t, `{"agent_id":"a","refuse":["customer"],"reason":"resolved","message":"Closed.","by":"operator","at":"2026-11-06T12:00:00Z"}`, string(s.Body))
	open := domain.InboxSend("a", nil, domain.InboxBySelf, inboxAt)
	assert.JSONEq(t, `{"agent_id":"a","refuse":[],"by":"self","at":"2026-11-06T12:00:00Z"}`, string(open.Body))

	assert.False(t, domain.InboxChanged(nil, nil))
	assert.True(t, domain.InboxChanged(nil, in))
	same := *in
	same.At = inboxAt.Add(time.Hour)
	assert.False(t, domain.InboxChanged(in, &same), "when it was set is no change")
	same.By = domain.InboxBySelf
	assert.True(t, domain.InboxChanged(in, &same), "who set it is")
}

// The refusal: a conflict, not retryable, the actor's message its reason,
// the role and the words in its details.
func TestInboxRefusal(t *testing.T) {
	err := domain.InboxRefusal(&domain.InboxState{Refuse: []string{"customer"}, Reason: "resolved", Message: "This conversation is closed."}, "customer")
	assert.Equal(t, domain.CodeInboxRefused, err.Code)
	assert.True(t, domain.HasCode(err, "conflict"), "409 at the edge")
	assert.False(t, err.Retryable)
	assert.Equal(t, "This conversation is closed.", err.Reason)
	assert.Equal(t, []domain.Detail{
		{Field: "role", Code: "refused", Message: "the role the actor refuses", Value: "customer"},
		{Field: "reason", Code: "inbox_reason", Message: "resolved"},
		{Field: "message", Code: "inbox_message", Message: "This conversation is closed."},
	}, err.Details)
	bare := domain.InboxRefusal(&domain.InboxState{Refuse: []string{"customer"}}, "customer")
	assert.Contains(t, bare.Reason, "customer")
	assert.Len(t, bare.Details, 1)
	assert.True(t, domain.AlwaysWakes(domain.Message{Kind: domain.KindInbox}), "an operator's write wakes whatever the wake config lists")
	assert.Equal(t, []string{"customer", "employee"}, domain.InboxRoles(domain.Manifest{Session: domain.SessionDecl{Roles: map[string]domain.ParticipantRole{"employee": {}, "customer": {Principal: true}}}}))
	assert.Equal(t, []string{domain.ImplicitParticipantRole}, domain.InboxRoles(domain.Manifest{}))
}
