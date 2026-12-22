package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// view/chat is the board: the exposed roots with the roles their door
// refuses and the route a post takes, the roles, the actors, who reads
// it and whether the node is a development node, and from the ledger's
// window each root's conversation (what the outside said, the root's
// replies, who joined) and each actor's inbox and outbox, every item
// with the session step that consumed or wrote it.
func TestSessionChat_TheBoard(t *testing.T) {
	f := newJournalFixture()
	f.rows[1].Payload = json.RawMessage(`{"participant":"p1","role":"customer"}`)
	f.session.Participants = []domain.Participant{{ID: "p1", Role: "customer", Subject: "ana", Audience: domain.AudienceCustomer, JoinedAt: f.session.CreatedAt}}
	f.agents[0].State = domain.WithAgentState(nil, domain.AgentState{Inbox: &domain.InboxState{Refuse: []string{"guest"}, By: domain.InboxBySelf}})
	views := f.views()
	views.Get = func(context.Context, domain.Caller) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: f.session, Agents: f.agents, Head: 15, Roots: map[string]string{"front": "front-1"},
			Roles: map[string]domain.SessionRole{"customer": {Max: 1, Join: domain.ParticipantJoinSelf, Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceCustomer)}}}}, nil
	}
	views.Dev = true
	ops := domain.SessionCaller(employee, f.session)
	v, err := views.Chat(context.Background(), ops, usecase.ChatViewQuery{})
	require.NoError(t, err)

	assert.True(t, v.Dev.On)
	assert.Equal(t, usecase.ChatYou{Subject: employee.Subject, Audience: employee.Audience}, v.You)
	assert.Equal(t, []usecase.ChatRole{{Name: "customer", Admits: []domain.Admit{domain.AdmitAudience(domain.AudienceCustomer)}, Join: domain.ParticipantJoinSelf, Max: 1}}, v.Roles)
	assert.Equal(t, []usecase.ChatRoot{{Name: "front", Agent: "front-1", Kind: domain.DefinitionAgent, Refuses: []string{"guest"}, Post: usecase.RoutePostToRoot}}, v.Roots)
	require.Len(t, v.Actors, 3)
	assert.True(t, v.Actors[0].Root)
	assert.False(t, v.Actors[1].Root, "scout is front's child")
	assert.Empty(t, v.Actors[0].ParentID, "a root has none")
	for _, a := range v.Actors {
		if a.ID == "scout-1" {
			assert.Equal(t, "front-1", a.ParentID, "a child names its parent, as view/activity's actors do")
		}
	}
	require.Len(t, v.Participants, 1)
	assert.Equal(t, f.rows[2].At, *v.Participants[0].LastActiveAt, "the participant's last message")

	require.Len(t, v.Conversations, 1)
	conv := v.Conversations[0]
	var whats []string
	for _, it := range conv.Items {
		whats = append(whats, it.What)
	}
	assert.Equal(t, []string{"joined", "said", "reply"}, whats)
	said := conv.Items[1]
	assert.Equal(t, &domain.Speaker{Participant: "p1", Role: "customer"}, said.Speaker)
	assert.EqualValues(t, 1, said.SessionStep, "the step that consumed it")
	assert.EqualValues(t, 4, conv.Items[2].SessionStep, "the step that wrote it")
	assert.Equal(t, &domain.Speaker{Participant: "p1", Role: "customer"}, conv.Items[0].Speaker, "who joined")

	require.Len(t, v.Streams, 3)
	front, scout, arch := v.Streams[0], v.Streams[1], v.Streams[2]
	var out []string
	for _, it := range front.Outbox {
		out = append(out, it.What+":"+it.Kind+it.Tool)
	}
	assert.Equal(t, []string{"call:function_calllookup", "message:peer_msg", "reply:reply"}, out)
	require.Len(t, arch.Inbox, 1)
	assert.Equal(t, "peer_msg", arch.Inbox[0].Kind)
	assert.EqualValues(t, 2, arch.Inbox[0].SessionStep, "consumed by archivist's step")
	require.Len(t, arch.Outbox, 1)
	assert.Equal(t, "failed", arch.Outbox[0].What)
	assert.Equal(t, &usecase.ChatDetail{Code: domain.LedgerEventTurnCrashed}, arch.Outbox[0].Detail)
	var scoutOut []string
	for _, it := range scout.Outbox {
		scoutOut = append(scoutOut, it.What)
	}
	assert.Equal(t, []string{"call", "held"}, scoutOut)
	assert.Nil(t, v.Next)

	// a participant reads their chat through the outbox, not here
	ana := domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, f.session)
	_, err = views.Chat(context.Background(), ana, usecase.ChatViewQuery{})
	assert.True(t, domain.HasCode(err, "auth"))
}

// The chat pages from now backwards as the ledger does, and the page that
// holds the first step is the last: the session's opening before it (the
// boot, the join) comes with it, so no next leads to a page past the
// steps.
func TestSessionChat_ThePageWithTheFirstStepIsTheLast(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	views := f.views()
	views.Get = func(context.Context, domain.Caller) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: f.session, Agents: f.agents, Head: 15, Roots: map[string]string{"front": "front-1"}}, nil
	}
	q := usecase.ChatViewQuery{Limit: 2}
	var nexts []usecase.ChatNext
	joined := false
	for i := 0; i < 10; i++ {
		v, err := views.Chat(context.Background(), ops, q)
		require.NoError(t, err)
		for _, it := range v.Conversations[0].Items {
			joined = joined || it.What == "joined"
		}
		if v.Next == nil {
			break
		}
		nexts = append(nexts, *v.Next)
		q = usecase.ChatViewQuery{BeforeStep: v.Next.BeforeStep, Limit: 2}
	}
	assert.Equal(t, []usecase.ChatNext{{BeforeStep: 3}}, nexts, "two pages of two steps")
	assert.True(t, joined, "the opening's join is on the last page")
}
