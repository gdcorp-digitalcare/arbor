package usecase_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// stampOf decodes the stamp of a posted message.
// stampOf is a post's speaker (the message's field, the one place it is
// kept: defect pass P5) and who posted it (the payload's posted_by); the
// payload carries no speaker.
func stampOf(t *testing.T, m domain.Message) (speaker *domain.Speaker, postedBy string) {
	t.Helper()
	var p map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(m.Payload, &p))
	assert.NotContains(t, p, "speaker", "no copy of the speaker in the payload")
	var by string
	if raw, ok := p["posted_by"]; ok {
		require.NoError(t, json.Unmarshal(raw, &by))
	}
	return m.Speaker, by
}

// Every kind a client posts is stamped alike (model.md §4): a client event
// from a participant carries its speaker, and a client naming speaker or
// posted_by on one is refused.
func TestPostMessage_StampsAClientEvent(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, customer)
	sid, front := res.Session.ID, res.Roots["front"]
	e.bootAgent(t, front)

	_, err := call(as(customer), e.post.Coord, sid, "", e.post.Do, usecase.PostMessageCmd{AgentID: front, Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"subtype":"rpg.roll","total":9,"source":"app"}`)})
	require.NoError(t, err)
	_, err = call(as(customer), e.post.Coord, sid, "", e.post.Do, usecase.PostMessageCmd{AgentID: front, Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"subtype":"rpg.roll","posted_by":"the app"}`)})
	assert.Equal(t, []string{"payload.posted_by:not_allowed"}, codesOf(err), "a client never names who posted")

	due := e.dueFor(t, front)
	require.Len(t, due, 1)
	assert.JSONEq(t, `{"subtype":"rpg.roll","total":9,"source":"app"}`, string(due[0].Payload), "the payload as posted: the speaker is the field")
	assert.Equal(t, &domain.Speaker{Participant: "p1", Role: "customer"}, due[0].Speaker)
}

// as= on a post: a service identity acts as a present participant, and the
// message is the participant's (speaker) posted by the service (posted_by),
// for a user message and a client event alike. A participant or a
// non-dev operator passing as is forbidden; an absent participant is not
// found.
func TestPostMessage_AServiceActsAsAParticipant(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, customer)
	sid, front := res.Session.ID, res.Roots["front"]
	e.bootAgent(t, front)
	_, err := call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "staff-1"})
	require.NoError(t, err)

	_, err = call(as(service), e.post.Coord, sid, "p1", e.post.Do, usecase.PostMessageCmd{AgentID: front, Payload: json.RawMessage(`{"text":"for the customer"}`)})
	require.NoError(t, err)
	_, err = call(as(service), e.post.Coord, sid, "p2", e.post.Do, usecase.PostMessageCmd{AgentID: front, Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"subtype":"rpg.roll"}`)})
	require.NoError(t, err)

	_, err = call(as(customer), e.post.Coord, sid, "p2", e.post.Do, usecase.PostMessageCmd{AgentID: front, Payload: json.RawMessage(`{"text":"x"}`)})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "a participant never posts as another: %v", err)
	_, err = call(as(employee), e.post.Coord, sid, "p1", e.post.Do, usecase.PostMessageCmd{AgentID: front, Payload: json.RawMessage(`{"text":"x"}`)})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "an operator only in --dev: %v", err)
	_, err = call(as(service), e.post.Coord, sid, "p7", e.post.Do, usecase.PostMessageCmd{AgentID: front, Payload: json.RawMessage(`{"text":"x"}`)})
	assert.True(t, domain.HasCode(err, "not_found.participant"), "got %v", err)

	var due []domain.Message
	for _, m := range e.dueFor(t, front) {
		if m.Kind == domain.KindUserMsg || (m.Kind == domain.KindClientEvent && !isParticipantEvent(m)) {
			due = append(due, m)
		}
	}
	require.Len(t, due, 2)
	sp, by := stampOf(t, due[0])
	assert.Equal(t, &domain.Speaker{Participant: "p1", Role: "customer"}, sp)
	assert.Equal(t, "svc-1", by)
	sp, by = stampOf(t, due[1])
	assert.Equal(t, &domain.Speaker{Participant: "p2", Role: "staff"}, sp)
	assert.Equal(t, "svc-1", by)
}

// An answer to a client call addressed to a participant: a service acting
// as the addressee answers for them (by the participant, posted_by the
// service); the service acting as one who is not the addressee is refused
// by the core (another participant answering: TestCheckCallAnswerForAClientCall,
// and httpapi's TestAnswerCallPerCallAddressee).
func TestPostMessage_AnswersAsTheAddressee(t *testing.T) {
	e := newParticipantsEnv(t)
	res := e.createSupport(t, customer)
	sid, front := res.Session.ID, res.Roots["front"]
	e.bootAgent(t, front)
	_, err := call(as(service), e.join.Coord, sid, "", e.join.Do, usecase.JoinParticipantCmd{Role: "staff", Subject: "staff-1"})
	require.NoError(t, err)
	e.holdCalls(t, front, domain.HeldCall{CallID: "c1", Tool: "pick_slot", Reason: domain.HoldClient, To: &domain.CallAddressee{Participant: "p1"}})

	answer := func(id domain.Identity, asP string) error {
		_, err := call(as(id), e.post.Coord, sid, asP, e.post.Do, usecase.PostMessageCmd{AgentID: front, Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"c1","result":{"slot":"fri"}}`)})
		return err
	}
	assert.True(t, domain.HasCode(answer(service, "p2"), "auth.forbidden"), "acting as one who is not the addressee")
	require.NoError(t, answer(service, "p1"))

	var due []domain.Message
	for _, m := range e.dueFor(t, front) {
		if _, ok := domain.IsCallAnswer(m); ok {
			due = append(due, m)
		}
	}
	require.Len(t, due, 1)
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"fri"},"by":"cust-1","posted_by":"svc-1"}`, string(due[0].Payload))
}

func isParticipantEvent(m domain.Message) bool {
	var p struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(m.Payload, &p) == nil && p.Type != ""
}
