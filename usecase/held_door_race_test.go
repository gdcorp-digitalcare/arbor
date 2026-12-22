package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// headRacer is the node's store with a commit slipped in between the
// door's read and its insert: before runs ahead of every InsertMessage with
// the attempt's number (from 1), the commit another turn would make there.
type headRacer struct {
	*memory.CoordinationStore
	before   func(attempt int)
	attempts int
	inserted []domain.Message
}

func (r *headRacer) InsertMessage(ctx context.Context, m domain.Message, now time.Time) (int64, bool, error) {
	r.attempts++
	if r.before != nil {
		r.before(r.attempts)
	}
	r.inserted = append(r.inserted, m)
	return r.CoordinationStore.InsertMessage(ctx, m, now)
}

// answerDoor holds three calls of an actor and returns the door over a
// headRacer of the env's.
func (e *env) answerDoor(t *testing.T) (one string, session string, door usecase.PostMessage, store *headRacer) {
	t.Helper()
	created := e.createCare(t, customer)
	one = created.Roots["one"]
	e.bootAgent(t, one)
	e.holdCalls(t, one,
		domain.HeldCall{CallID: "c1", Tool: "pick_delivery_slot", Reason: domain.HoldClient},
		domain.HeldCall{CallID: "c2", Tool: "pick_delivery_slot", Reason: domain.HoldClient},
		domain.HeldCall{CallID: "c3", Tool: "pick_delivery_slot", Reason: domain.HoldClient},
	)
	store = &headRacer{CoordinationStore: e.coord}
	door = e.post
	door.Coord = store
	return one, created.Session.ID, door, store
}

func (e *env) answer(door usecase.PostMessage, session, agent, callID string) error {
	_, err := call(as(customer), door.Coord, session, "", door.Do, usecase.PostMessageCmd{AgentID: agent, Kind: domain.KindClientEvent,
		Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"` + callID + `","result":{"slot":"mon"}}`)})
	return err
}

// H5's last window: the timeout's decision commits between the door's read
// of the steps and its insert. The insert is refused (the head moved), the
// door reads again, finds the call decided and refuses as it does for a
// decision it saw at once: already_answered, and nothing landed (a 202 here
// is an answer accepted and dropped).
func TestPostMessage_ADecisionBetweenTheReadAndTheInsertRefusesTheAnswer(t *testing.T) {
	e := newEnv(t)
	one, session, door, store := e.answerDoor(t)
	store.before = func(attempt int) {
		if attempt == 1 {
			e.commitFinal(t, one, "", decisionNote(domain.LedgerEventCallTimedOut, "c2"))
		}
	}
	err := e.answer(door, session, one, "c2")
	require.Error(t, err, "an answer to a call decided meanwhile is not a 202")
	de := domain.As(err)
	assert.Equal(t, domain.CodeNoPendingCall, de.Code)
	assert.Equal(t, []domain.Detail{{Field: "call_id", Code: "already_answered", Message: "the call is answered; the turn that took the answer is still running"}}, de.Details)
	assert.Empty(t, e.dueFor(t, one), "nothing landed")
	assert.Equal(t, 1, store.attempts, "the second read found the decision: no second insert")
}

// A step that decided nothing moved the head: the door reads again and the
// answer lands on the second try.
func TestPostMessage_AStepOfAnotherCallBetweenTheReadAndTheInsertIsRetried(t *testing.T) {
	e := newEnv(t)
	one, session, door, store := e.answerDoor(t)
	store.before = func(attempt int) {
		if attempt == 1 {
			e.commitFinal(t, one, "")
		}
	}
	require.NoError(t, e.answer(door, session, one, "c2"))
	assert.Equal(t, 2, store.attempts)
	assert.Len(t, e.dueFor(t, one), 1)
	require.Len(t, store.inserted, 2)
	require.NotNil(t, store.inserted[1].IfLedgerHead)
	assert.Greater(t, *store.inserted[1].IfLedgerHead, *store.inserted[0].IfLedgerHead, "the second try is judged on the new head")
}

// The actor commits between every attempt: after the third try the caller
// gets the retryable conflict.actor_moved, never a 202, and nothing landed.
func TestPostMessage_AHeadThatMovesOnEveryAttemptEndsInActorMoved(t *testing.T) {
	e := newEnv(t)
	one, session, door, store := e.answerDoor(t)
	store.before = func(int) { e.commitFinal(t, one, "") }
	err := e.answer(door, session, one, "c2")
	require.Error(t, err)
	de := domain.As(err)
	assert.Equal(t, domain.CodeActorMoved, de.Code)
	assert.True(t, de.Retryable)
	assert.Equal(t, 3, store.attempts, "three tries, then the conflict")
	assert.Empty(t, e.dueFor(t, one), "nothing landed")
}

// Only an actor's own commits move the head, never an insert: two answers to
// different calls of one actor both land.
func TestPostMessage_TwoAnswersToDifferentCallsOfOneActorBothLand(t *testing.T) {
	e := newEnv(t)
	one, session, door, store := e.answerDoor(t)
	require.NoError(t, e.answer(door, session, one, "c2"))
	require.NoError(t, e.answer(door, session, one, "c3"))
	assert.Equal(t, 2, store.attempts, "neither was retried")
	assert.Len(t, e.dueFor(t, one), 2)
}
