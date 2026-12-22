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

func TestGetSession_HappyPath(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)

	res, err := call0(as(customer), e.get.Coord, created.Session.ID, e.get.Do)
	require.NoError(t, err)
	// a participant reads the session without its pinned definition and grants
	// (docs/2026-10-04-report-live-rpg-kernel.md D7: TestAParticipantReadsNoDefinition)
	want := created.Session
	want.Params, want.Grants = nil, nil
	assert.Equal(t, want, res.Session)
	require.Len(t, res.Agents, 1, "two is internal: not the participant's to see")
	assert.Equal(t, created.Session.ID, res.Agents[0].SessionID)
	assert.Equal(t, created.Roots["one"], res.Agents[0].ID)

	_, err = call0(as(employee), e.get.Coord, created.Session.ID, e.get.Do)
	assert.NoError(t, err, "an operator reads every session")
}

func TestGetSession_Forbidden(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)

	_, err := call0(as(stranger), e.get.Coord, created.Session.ID, e.get.Do)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err))
	_, err = call0(context.Background(), e.get.Coord, created.Session.ID, e.get.Do)
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err))
}

func TestGetSession_NotFound(t *testing.T) {
	e := newEnv(t)
	_, err := call0(as(customer), e.get.Coord, "nope", e.get.Do)
	assert.Equal(t, "not_found.session", domain.CodeOf(err))
}

// The forest read carries what an operator needs to see a stuck agent
// without the state: a parked agent's park (its status is parked; the
// facts are its last park event's) and a retrying agent's pending retry
// wake (its status is running; the wake is in its inbox). A healthy agent
// carries neither.
func TestGetSession_ReadsParksAndRetriesOffTheLedgerAndTheInbox(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one, two := created.Roots["one"], created.Roots["two"]
	e.bootAgent(t, one)
	e.bootAgent(t, two)
	now := e.clock.Now()
	parkAgent(t, e.coord, one, domain.Park{Reason: "crash", Error: "boom", Step: 1}, now)

	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, two, "node-a", time.Minute, now)
	require.NoError(t, err)
	require.True(t, ok)
	due := now.Add(2 * time.Minute)
	wake, _ := json.Marshal(domain.RetryPayload{Kind: domain.WakeRetry, Attempt: 2, Reason: "crash", Backoff: domain.Duration(2 * time.Minute), Error: "503"})
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: two, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: []byte(`[]`), Done: true, Send: []domain.Send{domain.MessageSend(domain.Message{ID: "retry-1", SessionID: created.Session.ID, ToAgent: two, FromAgent: two, Kind: domain.KindWake, Payload: wake, DeliverAt: due, CreatedAt: now}), domain.EventSend(parkEvent(domain.Park{Reason: "crash", Error: "503", Step: 1, RetryAttempt: 2, RetryAt: due}))}}}, now))
	require.NoError(t, e.coord.ReleaseLease(ctx, two, c.Agent.Epoch))

	res, err := call0(as(employee), e.get.Coord, created.Session.ID, e.get.Do)
	require.NoError(t, err)
	assert.Equal(t, map[string]domain.Park{one: {Reason: "crash", Error: "boom", Step: 1, At: now}}, res.Parks)
	assert.Equal(t, map[string]domain.PendingRetry{two: {Attempt: 2, Reason: "crash", Error: "503", DueAt: due}}, res.Retries)
	for _, a := range res.Agents {
		switch a.ID {
		case one:
			assert.Equal(t, domain.AgentParked, a.Status)
		case two:
			assert.Equal(t, domain.AgentRunning, a.Status, "between attempts")
		}
	}
}

// D7 (docs/2026-10-04-report-live-rpg-kernel.md): a participant's session read carries
// no definition: no params (the pinned instructions, prompts, tool and
// module declarations, settings) and no grants; an operator and the
// service read it whole. The ledger read, which carries the session row,
// is not a participant's at all.
func TestAParticipantReadsNoDefinition(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	require.NotEmpty(t, created.Session.Params, "the session pins a definition")

	participant, err := call0(as(customer), e.get.Coord, created.Session.ID, e.get.Do)
	require.NoError(t, err)
	assert.Empty(t, participant.Session.Params, "no pinned definition for a participant")
	assert.Empty(t, participant.Session.Grants)
	assert.Equal(t, created.Session.Participants, participant.Session.Participants, "what renders the conversation stays")

	for _, op := range []domain.Identity{employee, service} {
		got, err := call0(as(op), e.get.Coord, created.Session.ID, e.get.Do)
		require.NoError(t, err)
		assert.Equal(t, created.Session.Params, got.Session.Params, "%s reads it whole", op.Subject)
	}

	read := usecase.ReadLedger{Coord: e.coord}
	_, err = call(as(customer), e.coord, created.Session.ID, "", read.Do, usecase.ReadLedgerQuery{})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "nor through the ledger read, which is not hers: %v", err)
	led, err := call(as(service), e.coord, created.Session.ID, "", read.Do, usecase.ReadLedgerQuery{})
	require.NoError(t, err)
	assert.Equal(t, created.Session.Params, led.Session.Params)
}

// Park and retry text is the operator's (live run 2026-10-04): the session
// read of a parked agent gives a participant that it is parked (status, a
// park with no facts), never its reason or error, which can be a
// provider's error body; the ledger read is not hers.
func TestAParticipantReadsNoParkCause(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, one, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	park := domain.Park{Reason: "max_retries", Error: `provider 429: {"error":"quota exceeded for org-7"}`, Step: 1}
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: one, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), Status: domain.AgentParked, Send: []domain.Send{domain.EventSend(parkEvent(park))}, Done: true}}, e.clock.Now()))

	participant, err := call0(as(customer), e.get.Coord, created.Session.ID, e.get.Do)
	require.NoError(t, err)
	got, ok := participant.Stuck.Parks[one]
	require.True(t, ok, "a participant reads that it is parked")
	assert.Equal(t, domain.Park{}, got, "and nothing more")
	read := usecase.ReadLedger{Coord: e.coord}
	_, err = call(as(customer), e.coord, created.Session.ID, "", read.Do, usecase.ReadLedgerQuery{})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "%v", err)

	op, err := call0(as(employee), e.get.Coord, created.Session.ID, e.get.Do)
	require.NoError(t, err)
	assert.Equal(t, park.Error, op.Stuck.Parks[one].Error, "an operator reads the cause")
}
