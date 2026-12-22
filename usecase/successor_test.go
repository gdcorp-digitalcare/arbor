package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The successor (docs/model.md §2.1 "The successor"): a root ends its
// session naming the next; the kernel owes its open at the close, and the
// node opens it from that row (usecase.OpenSuccessor) in the same app and
// partition, pinned on the revision the routing gives.

// endWith runs a session of one root to its close the way a root that
// ends it does: it boots, commits its outcome (naming the successor in
// outcome, as ctx.endSession({ successor }) does) and its closing, then
// its final turn.
func endWith(t *testing.T, e *env, sessionID, outcome string) {
	t.Helper()
	ctx := context.Background()
	ses, err := e.coord.GetSession(ctx, sessionID)
	require.NoError(t, err)
	root := ses.EntryAgent
	now := e.clock.Now()
	commit := func(status domain.AgentStatus, sends ...domain.Send) {
		c, ok, err := e.coord.ClaimAgent(ctx, root, "node-a", time.Minute, now)
		require.NoError(t, err)
		require.True(t, ok)
		var consumed []int64
		for _, m := range c.Due {
			consumed = append(consumed, m.Seq)
		}
		require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1,
			Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: consumed, Status: status, Done: true, Send: sends}}, now))
		require.NoError(t, e.coord.ReleaseLease(ctx, root, c.Agent.Epoch))
	}
	if a, err := e.coord.GetAgent(ctx, root); err == nil && a.Status == domain.AgentInitializing {
		commit(domain.AgentRunning)
	}
	commit(domain.AgentClosing,
		domain.OutboxSend(domain.OutboxEvent{AgentID: root, Kind: domain.KindOutcome, Payload: json.RawMessage(outcome)}),
		domain.MessageSend(domain.Message{ID: e.ids.NewID(), SessionID: sessionID, ToAgent: root, FromAgent: root, Kind: domain.KindTerminate,
			Payload: json.RawMessage(`{"reason":"resolved"}`), DeliverAt: now, CreatedAt: now}))
	commit(domain.AgentClosed)
	got, err := e.coord.GetSession(ctx, sessionID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, got.Status)
}

func (e *env) successors() usecase.OpenSuccessor {
	return usecase.OpenSuccessor{Coord: e.coord, Create: e.create.CreateSession}
}

// owedSuccessor is the successor's open a closed session owes.
func owedSuccessor(t *testing.T, e *env, sessionID string) domain.LifecycleCall {
	t.Helper()
	calls, err := e.coord.OwedLifecycleCalls(context.Background(), sessionID, 0)
	require.NoError(t, err)
	for _, c := range calls {
		if c.Call == domain.KernelSessionSuccessor {
			return c
		}
	}
	t.Fatalf("session %s owes no successor: %v", sessionID, calls)
	return domain.LifecycleCall{}
}

func TestOpenSuccessor_OpensInThePartitionAndLinks(t *testing.T) {
	e := newModeEnv(t, "one", "")
	first, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "ashfall", "mood": "grim"}`)})
	require.NoError(t, err)
	e.clock.Advance(time.Minute)
	endWith(t, e, first.Session.ID, `{"status":"succeeded","end_reason":"resolved","successor":{"params":{"mood":"bright","campaign":"elsewhere"}}}`)

	owed := owedSuccessor(t, e, first.Session.ID)
	next, err := e.successors().Do(context.Background(), owed)
	require.NoError(t, err)
	assert.Equal(t, "ashfall", next.Partition, "the successor is in its predecessor's partition, whatever its params say")
	assert.Equal(t, domain.PartitionOne, next.PartitionMode)
	assert.Equal(t, first.Session.ID, next.Predecessor)
	assert.Equal(t, "rpg", next.App)
	var inputs struct {
		Inputs map[string]string `json:"inputs"`
	}
	require.NoError(t, json.Unmarshal(next.Params, &inputs))
	assert.Equal(t, map[string]string{"campaign": "ashfall", "mood": "bright"}, inputs.Inputs, "the successor's inputs, with the partition's")
	require.NotEmpty(t, next.Participants)
	assert.Equal(t, employee.Subject, next.Participants[0].Subject, "the predecessor's creator opens it")
	assert.Equal(t, first.Session.Labels[domain.LabelIngress], next.Labels[domain.LabelIngress], "through the same ingress")
	assert.Equal(t, rootNamed(t, e, first.Session.EntryAgent), rootNamed(t, e, next.EntryAgent), "at the same root")

	prev, err := e.coord.GetSession(context.Background(), first.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, next.ID, prev.Successor)
	calls, err := e.coord.OwedLifecycleCalls(context.Background(), first.Session.ID, 0)
	require.NoError(t, err)
	assert.Empty(t, calls, "settled")

	again, err := e.successors().Do(context.Background(), owed)
	require.NoError(t, err, "made again (a sweep after a lost ack): the same successor")
	assert.Equal(t, next.ID, again.ID)

	_, err = openIn(e, employee, "ashfall")
	assert.True(t, domain.HasCode(err, domain.CodePartitionRunning), "the successor holds the partition: %v", err)
	assert.Equal(t, next.ID, domain.PartitionSessionOf(err))
}

// The successor takes the predecessor's present participants, in their
// roles, so the next post by any of them lands in it.
func TestOpenSuccessor_CarriesThePresentParticipants(t *testing.T) {
	e := newModeEnv(t, "one", "")
	first, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "ashfall"}`)})
	require.NoError(t, err)
	ctx := context.Background()
	joined, err := e.coord.JoinParticipant(ctx, first.Session.ID, domain.Participant{Role: first.Session.Participants[0].Role, Subject: "sam", Audience: "player", JoinedAt: e.clock.Now()}, 0)
	require.NoError(t, err)
	gone, err := e.coord.JoinParticipant(ctx, first.Session.ID, domain.Participant{Role: first.Session.Participants[0].Role, Subject: "lee", Audience: "player", JoinedAt: e.clock.Now()}, 0)
	require.NoError(t, err)
	_, err = e.coord.LeaveParticipant(ctx, first.Session.ID, gone.ID, e.clock.Now())
	require.NoError(t, err)
	endWith(t, e, first.Session.ID, `{"status":"succeeded","successor":{}}`)

	next, err := e.successors().Do(ctx, owedSuccessor(t, e, first.Session.ID))
	require.NoError(t, err)
	var subjects []string
	for _, p := range next.Participants {
		if p.Present() {
			subjects = append(subjects, p.Subject)
		}
	}
	assert.Equal(t, []string{employee.Subject, "sam"}, subjects, "the present ones, the creator first")
	for _, p := range next.Participants {
		if p.Subject == "sam" {
			assert.Equal(t, joined.ID, p.ID, "under the id they had")
		}
	}
}

// A successor the app cannot open any more (the inputs no longer validate,
// the creator is no longer admitted) is given up: the owed row is settled
// and the partition is free.
func TestOpenSuccessor_GivesUpOnAPermanentRefusal(t *testing.T) {
	e := newModeEnv(t, "one", "")
	first, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "ashfall"}`)})
	require.NoError(t, err)
	endWith(t, e, first.Session.ID, `{"status":"succeeded","successor":{"params":{"mood":"next"}}}`)
	_, err = openIn(e, service, "ashfall")
	assert.True(t, domain.HasCode(err, domain.CodePartitionContinuing), "held for the successor: %v", err)
	// the environment no longer admits the creator's audience
	closed := campaignSettings()
	closed.Roles = map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService)}}
	_, err = e.putSettings.Do(as(service), envDoc(closed))
	require.NoError(t, err)
	e.revise(t, "rpg")

	_, err = e.successors().Do(context.Background(), owedSuccessor(t, e, first.Session.ID))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	assert.True(t, usecase.SuccessorGivenUp(err))
	calls, err := e.coord.OwedLifecycleCalls(context.Background(), first.Session.ID, 0)
	require.NoError(t, err)
	assert.Empty(t, calls, "given up: settled")
	_, err = openIn(e, service, "ashfall")
	require.NoError(t, err, "the partition is free")
}

// A post to the partition while the successor is owed opens it and lands
// in it; the next post reaches it as the partition's running session.
func TestPostToPartition_LandsInTheSuccessor(t *testing.T) {
	e := newModeEnv(t, "one", "identity.subject")
	pat := domain.Identity{Subject: "pat", Audience: "player", Scopes: customer.Scopes}
	post := e.partitionPost()
	post.Successors = e.successors()
	first, err := post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "hello"}`)})
	require.NoError(t, err)
	e.clock.Advance(time.Minute)
	endWith(t, e, first.Session.ID, `{"status":"succeeded","successor":{"params":{"mood":"next"}}}`)

	second, err := post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "again"}`)})
	require.NoError(t, err)
	assert.NotEqual(t, first.Session.ID, second.Session.ID)
	assert.Equal(t, first.Session.ID, second.Session.Predecessor, "the successor")
	assert.False(t, second.Opened, "the kernel opened it, not the post")
	assert.Equal(t, []string{"again"}, userMessages(t, e, second.Session.ID))

	third, err := post.Do(as(pat), usecase.PostToPartitionCmd{App: "rpg", Root: "table", Partition: "pat", Payload: json.RawMessage(`{"text": "more"}`)})
	require.NoError(t, err)
	assert.Equal(t, second.Session.ID, third.Session.ID)

	// a post to the predecessor by id is refused as any post to a closed
	// session is, naming its successor
	c, err := usecase.Callers{Coord: e.coord}.Session(as(pat), first.Session.ID)
	require.NoError(t, err)
	_, err = e.post.Do(as(pat), c, usecase.PostMessageCmd{AgentID: first.Session.EntryAgent, Payload: json.RawMessage(`{"text": "old"}`)})
	require.True(t, domain.HasCode(err, domain.CodeSessionClosing), "%v", err)
	var named string
	for _, d := range domain.As(err).Details {
		if d.Field == "successor" {
			named = d.Value
		}
	}
	assert.Equal(t, second.Session.ID, named, "the refusal names the successor")
}

// The steps cap (docs/model.md §2.7): the settings' cap, the open's over
// it, pinned on the session as a tell and a stop on the steps counter.
func TestCreateSession_PinsTheStepsCap(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)
	s := careSettings()
	s.Steps = &domain.StepsConfig{Cap: 100, Grace: 5}
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	e.revise(t, "care")

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, domain.StepsConfig{Cap: 100, Grace: 5}, domain.StepsOf(res.Session))

	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Steps: domain.StepsConfig{Cap: 40}})
	require.NoError(t, err)
	assert.Equal(t, domain.StepsConfig{Cap: 40, Grace: 5}, domain.StepsOf(res.Session), "the open's cap over the settings'")

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Steps: domain.StepsConfig{Cap: -1}})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	s.Steps = &domain.StepsConfig{Grace: -3}
	_, err = e.putSettings.Do(as(service), envDoc(s))
	require.Error(t, err)
	var fields []string
	for _, d := range domain.As(err).Details {
		fields = append(fields, d.Field)
	}
	assert.Contains(t, strings.Join(fields, " "), "steps.grace", "%v", err)
}
