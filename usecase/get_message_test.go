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

// getMessageEnv is the rpg session with its two players, each having posted
// to the whisper root of their own.
type getMessageEnv struct {
	*rpgEnv
	get          usecase.GetMessage
	mine, theirs domain.Agent
	msg          usecase.PostMessageResult // the customer's post
}

func newGetMessageEnv(t *testing.T) *getMessageEnv {
	t.Helper()
	r := newRPG(t)
	g := &getMessageEnv{rpgEnv: r, get: usecase.GetMessage{Coord: r.coord}}
	g.mine = *r.open(t, customer, "whisper").Agent
	g.theirs = *r.open(t, stranger, "whisper").Agent
	var err error
	g.msg, err = call(as(customer), r.post.Coord, r.sid, "", r.post.Do, usecase.PostMessageCmd{AgentID: g.mine.ID, Payload: json.RawMessage(`{"text":"hi"}`)})
	require.NoError(t, err)
	return g
}

func (g *getMessageEnv) read(who context.Context, sid string, q usecase.GetMessageQuery) (usecase.MessageView, error) {
	return call(who, g.coord, sid, "", g.get.Do, q)
}

// The gate: another participant may not ask for a message that is not theirs.
func TestGetMessageRefusesAnotherParticipant(t *testing.T) {
	g := newGetMessageEnv(t)
	_, err := g.read(as(stranger), g.sid, usecase.GetMessageQuery{ID: g.msg.MessageID})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "a participant who did not send it is refused")
	_, err = g.read(as(stranger), g.sid, usecase.GetMessageQuery{ID: g.msg.MessageID, AgentID: g.mine.ID})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "naming its actor does not open it")
}

// A message addressed elsewhere is refused: the actor the query names is not
// the one it went to, and another session's message id is not found.
func TestGetMessageRefusesAMessageAddressedElsewhere(t *testing.T) {
	g := newGetMessageEnv(t)
	_, err := g.read(as(customer), g.sid, usecase.GetMessageQuery{ID: g.msg.MessageID, AgentID: g.theirs.ID})
	assert.True(t, domain.HasCode(err, "not_found.message"), "asked through an actor it was not sent to: %v", err)

	other, err := g.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg"})
	require.NoError(t, err)
	_, err = g.read(as(employee), other.Session.ID, usecase.GetMessageQuery{ID: g.msg.MessageID})
	assert.True(t, domain.HasCode(err, "not_found.message"), "another session's message id, even for an operator: %v", err)
	_, err = g.read(as(customer), g.sid, usecase.GetMessageQuery{ID: "no-such"})
	assert.True(t, domain.HasCode(err, "not_found.message"), "no such message: %v", err)
}

// An operator may ask for any message of the session.
func TestGetMessageAdmitsAnOperator(t *testing.T) {
	g := newGetMessageEnv(t)
	v, err := g.read(as(employee), g.sid, usecase.GetMessageQuery{ID: g.msg.MessageID, AgentID: g.mine.ID})
	require.NoError(t, err)
	assert.Equal(t, g.msg.MessageID, v.ID)
	assert.Equal(t, g.mine.ID, v.AgentID)
}

// The sender reads its own message, with no consumed position until a turn
// consumes it.
func TestGetMessageAdmitsTheSender(t *testing.T) {
	g := newGetMessageEnv(t)
	v, err := g.read(as(customer), g.sid, usecase.GetMessageQuery{ID: g.msg.MessageID, AgentID: g.mine.ID})
	require.NoError(t, err)
	assert.Equal(t, g.msg.Seq, v.Seq)
	assert.Equal(t, domain.KindUserMsg, v.Kind)
	assert.Zero(t, v.ConsumedPos, "no turn has consumed it")
}

// Once a turn's step consumes the message, its position is the step's: the
// mark a reply must lie past to answer the post.
func TestGetMessageShowsTheStepThatConsumedIt(t *testing.T) {
	g := newGetMessageEnv(t)
	g.bootAgent(t, g.mine.ID) // a step consuming what is due: the post
	v, err := g.read(as(customer), g.sid, usecase.GetMessageQuery{ID: g.msg.MessageID})
	require.NoError(t, err)
	assert.Greater(t, v.ConsumedPos, g.msg.Seq, "consumed at a position past the post's")
	assert.False(t, v.Withdrawn)
}

// A post that lands while a turn is running is consumed by a later step: the
// running turn's last step commits (and its reply with it) at positions
// before the post's consumed position, which is why a reply past the
// consumed position, and not a turn that ended after the post, answers it.
func TestGetMessageIsConsumedPastTheTurnRunningWhenItLanded(t *testing.T) {
	g := newGetMessageEnv(t)
	ctx := context.Background()
	// a turn takes what is due (the first post) and runs on
	first := g.mine.ID
	c, ok, err := g.coord.ClaimAgent(ctx, first, "node-a", 30*time.Second, g.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	var due []int64
	for _, m := range c.Due {
		due = append(due, m.Seq)
	}
	// a second post lands now, mid-turn
	second, err := call(as(customer), g.post.Coord, g.sid, "", g.post.Do, usecase.PostMessageCmd{AgentID: first, Payload: json.RawMessage(`{"text":"again"}`)})
	require.NoError(t, err)
	// the running turn ends without it
	require.NoError(t, coordtest.CommitStamped(ctx, g.coord, c.Due, domain.StepCommit{AgentID: first, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: due, Status: domain.AgentRunning, Done: true}}, g.clock.Now()))
	ended, err := g.read(as(customer), g.sid, usecase.GetMessageQuery{ID: g.msg.MessageID})
	require.NoError(t, err)
	pending, err := g.read(as(customer), g.sid, usecase.GetMessageQuery{ID: second.MessageID})
	require.NoError(t, err)
	assert.Zero(t, pending.ConsumedPos, "the turn that was running did not consume the later post")
	// the next turn consumes it
	require.NoError(t, g.coord.ReleaseLease(ctx, first, c.Agent.Epoch))
	g.bootAgent(t, first)
	after, err := g.read(as(customer), g.sid, usecase.GetMessageQuery{ID: second.MessageID})
	require.NoError(t, err)
	assert.Greater(t, after.ConsumedPos, ended.ConsumedPos, "consumed by a later step than the running turn's")
}
