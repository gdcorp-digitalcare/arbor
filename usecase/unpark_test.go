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

// parkOne parks the care app's root "one" with a park event of the given
// payload and returns its id.
func parkOne(t *testing.T, e *env, created usecase.CreateSessionResult, payload string) string {
	t.Helper()
	one := created.Roots["one"]
	e.bootAgent(t, one)
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, one, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: one, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), Status: domain.AgentParked, Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: json.RawMessage(payload)})}, Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, one, c.Agent.Epoch))
	return one
}

// An operator returns a parked agent to service (tasks 28c): UnparkAgent
// leaves an unpark message for it (the runtime's unpark turn moves it back
// to running); an agent that is not parked is a conflict, and one in another
// session is not found.
func TestUnparkAgent(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := parkOne(t, e, created, `{"reason":"request_invalid","error":"anthropic: invalid: the first message must be the user's","step":1}`)
	unpark := usecase.UnparkAgent{Coord: e.coord, Clock: e.clock, IDs: e.ids}

	res, err := unpark.Do(as(service), operatorOn(t, e.coord, created.Session.ID), usecase.UnparkAgentCmd{AgentID: one})
	require.NoError(t, err)
	assert.NotZero(t, res.Seq)
	due := e.dueFor(t, one)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindUnpark, due[0].Kind)
	var p domain.UnparkPayload
	require.NoError(t, json.Unmarshal(due[0].Payload, &p))
	assert.Equal(t, domain.UnparkPayload{By: domain.UnparkByOperator, Reason: "request_invalid"}, p)

	two := created.Roots["two"]
	_, err = unpark.Do(as(service), operatorOn(t, e.coord, created.Session.ID), usecase.UnparkAgentCmd{AgentID: two})
	assert.True(t, domain.HasCode(err, usecase.CodeNotParked), "%v", err)
	assert.True(t, domain.HasCode(err, "conflict"))

	other := e.createCare(t, customer)
	_, err = unpark.Do(as(service), operatorOn(t, e.coord, other.Session.ID), usecase.UnparkAgentCmd{AgentID: one})
	assert.Equal(t, "not_found.agent", domain.CodeOf(err))
}

// The model being out of reach is not the agent's bug (tasks 25d, 28c): an
// agent a provider failure parked for good (its retry wakes spent) is
// brought back by the next client message, which lands with an unpark ahead
// of it. Any other park still refuses the post.
func TestPostMessage_UnparksAProviderParkedAgent(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := parkOne(t, e, created, `{"reason":"model_unavailable","error":"chat: quota (HTTP 429)","step":1,"retry_attempt":6,"retry_exhausted":true}`)

	res, err := call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Payload: json.RawMessage(`{"text":"are you back?"}`)})
	require.NoError(t, err)
	due := e.dueFor(t, one)
	require.Len(t, due, 2)
	assert.Equal(t, domain.KindUnpark, due[0].Kind, "the unpark first")
	assert.JSONEq(t, `{"by":"message","reason":"model_unavailable"}`, string(due[0].Payload))
	assert.Equal(t, res.Seq, due[1].Seq)
}

// A spent budget parks with no retry wake, and the next client message
// brings the agent back the same way (domain.Park.Resumable): it tries the
// model once more, and the model gateway's hold keeps that to at most one
// call per hold period.
func TestPostMessage_UnparksABudgetParkedAgent(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := parkOne(t, e, created, `{"reason":"budget_spent","code":"limit.budget","error":"chat: budget (HTTP 402)","step":1}`)

	res, err := call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Payload: json.RawMessage(`{"text":"are you back?"}`)})
	require.NoError(t, err)
	due := e.dueFor(t, one)
	require.Len(t, due, 2)
	assert.Equal(t, domain.KindUnpark, due[0].Kind, "the unpark first")
	assert.JSONEq(t, `{"by":"message","reason":"budget_spent"}`, string(due[0].Payload))
	assert.Equal(t, res.Seq, due[1].Seq)
}
