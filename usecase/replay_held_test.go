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
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// step commits one final step of agent consuming what is due, sending
// sends.
func step(t *testing.T, coord *memory.CoordinationStore, agent string, sends ...domain.Send) {
	t.Helper()
	stepNoted(t, coord, agent, nil, sends...)
}

// stepNoted is step with the step's notes.
func stepNoted(t *testing.T, coord *memory.CoordinationStore, agent string, notes []domain.Note, sends ...domain.Send) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := coord.ClaimAgent(ctx, agent, "n", time.Minute, T0)
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	require.NoError(t, coordtest.CommitStamped(ctx, coord, c.Due, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: seqs, Done: true, Send: sends, Notes: notes}}, T0))
	require.NoError(t, coord.ReleaseLease(ctx, agent, c.Agent.Epoch))
}

func waiting(callID, agent string) domain.Send {
	return domain.Send{To: domain.ToOutside, Type: domain.OutboxCallWaiting,
		Body: json.RawMessage(`{"call_id":"` + callID + `","agent_id":"` + agent + `","tool":"refund","reason":"approval"}`)}
}

func post(t *testing.T, coord *memory.CoordinationStore, session, agent string, kind domain.MessageKind, payload string) {
	t.Helper()
	_, _, err := coord.InsertMessage(context.Background(), domain.Message{ID: session + "-" + payload, SessionID: session, ToAgent: agent, Kind: kind,
		Payload: json.RawMessage(payload), DeliverAt: T0, CreatedAt: T0}, T0)
	require.NoError(t, err)
}

// replayFixture is an origin a, forked at its start as f.
func replayFixture(t *testing.T) (*memory.CoordinationStore, int64, usecase.FeedReplay) {
	t.Helper()
	coord := memory.NewCoordinationStore()
	a := newCompareSession(t, coord, "a")
	a.turn("front", "hello", "hi", "hi", "")
	return coord, a.end(), usecase.FeedReplay{Coord: coord, Clock: memory.NewClock(T0), IDs: memory.NewIDGen("feed")}
}

func forkAt(t *testing.T, coord *memory.CoordinationStore, at int64) {
	t.Helper()
	_, err := coord.ForkSession(context.Background(), domain.ForkCmd{From: "a", At: at, NewID: "f", AgentIDs: map[string]string{"a-front": "f-front", "a-back": "f-back"},
		By: "emp-1", Params: json.RawMessage(`{"fork":{"from":"a","at":` + itoaUC(at) + `,"model":"recorded","replay":true}}`)}, T0)
	require.NoError(t, err)
}

func lastMessage(t *testing.T, coord *memory.CoordinationStore, session string) domain.LedgerEntry {
	t.Helper()
	led, err := coord.LedgerSince(context.Background(), session, 0, 0)
	require.NoError(t, err)
	for i := len(led) - 1; i >= 0; i-- {
		if led[i].Entry == "message" {
			return led[i]
		}
	}
	t.Fatal("no message")
	return domain.LedgerEntry{}
}

// The origin's answer to a held call is fed as the answer of the fork's
// call at the same place: the fork's call ids are its own.
func TestFeedReplay_AnAnswerGoesToTheForksCorrespondingCall(t *testing.T) {
	ctx := as(employee)
	coord, at, feed := replayFixture(t)
	post(t, coord, "a", "a-front", domain.KindUserMsg, `{"text":"refund it"}`)
	step(t, coord, "a-front", waiting("call-a-1", "a-front"))
	post(t, coord, "a", "a-front", domain.KindClientEvent, `{"subtype":"call_answer","call_id":"call-a-1","kind":"approve","by":"ops"}`)
	step(t, coord, "a-front")
	forkAt(t, coord, at)

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed)
	step(t, coord, "f-front", waiting("call-f-9", "f-front")) // the fork's own run holds its own call

	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "%+v", res)
	m := lastMessage(t, coord, "f")
	assert.Equal(t, "f-front", m.ToAgent)
	assert.Equal(t, string(domain.KindClientEvent), m.Kind)
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"call-f-9","kind":"approve","by":"ops"}`, string(m.Payload), "the fork's call, the origin's answer")
}

// A fork that holds no call where the origin's waited stops the replay
// with the reason, never silently.
func TestFeedReplay_AnAnswerWithNoCallStopsTheReplay(t *testing.T) {
	ctx := as(employee)
	coord, at, feed := replayFixture(t)
	post(t, coord, "a", "a-front", domain.KindUserMsg, `{"text":"refund it"}`)
	step(t, coord, "a-front", waiting("call-a-1", "a-front"))
	post(t, coord, "a", "a-front", domain.KindClientEvent, `{"subtype":"call_answer","call_id":"call-a-1","kind":"approve","by":"ops"}`)
	step(t, coord, "a-front")
	forkAt(t, coord, at)

	_, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	step(t, coord, "f-front") // the fork answered without holding a call

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.Nil(t, res.Fed)
	assert.True(t, res.Done)
	assert.Contains(t, res.Stopped, "holds no call")
	assert.Contains(t, res.Stopped, "call-a-1")
}

// replayedFrom is the fork_replayed note of a fork's call answered from
// the origin's record of its call origin.
func replayedFrom(agent, call, origin string) domain.Note {
	return domain.Note{Type: domain.LoopNoteType(domain.LedgerEventForkReplayed),
		Body: json.RawMessage(`{"agent_id":"` + agent + `","tool":"pick_slot","call_id":"` + call + `","origin_call_id":"` + origin + `"}`)}
}

// heldTwoKinds is an origin whose front held two calls in one step (a
// client tool's, call-a-1, and an approval, call-a-2), answered in the
// order answers names them, each in its own step, forked at its start.
func heldTwoKinds(t *testing.T, answers ...string) (*memory.CoordinationStore, usecase.FeedReplay) {
	t.Helper()
	coord, at, feed := replayFixture(t)
	post(t, coord, "a", "a-front", domain.KindUserMsg, `{"text":"book a slot and refund it"}`)
	step(t, coord, "a-front", waiting("call-a-1", "a-front"), waiting("call-a-2", "a-front"))
	for _, call := range answers {
		post(t, coord, "a", "a-front", domain.KindClientEvent, `{"subtype":"call_answer","call_id":"`+call+`","by":"ops"}`)
		step(t, coord, "a-front")
	}
	forkAt(t, coord, at)
	return coord, feed
}

// The origin's answer to a call the fork answered from the origin's record
// (its fork_replayed note names the origin's call: a client tool's call in
// a fork, intercept recorded, is never held) was spent by the record: it
// is fed to no other call, and the next answer goes to the fork's call at
// its place among the calls the record did not answer. Held calls of two
// kinds in one origin (a client tool's, then an approval) replay.
func TestFeedReplay_AnAnswerTheRecordSpentIsNotFed(t *testing.T) {
	for _, order := range [][]string{{"call-a-1", "call-a-2"}, {"call-a-2", "call-a-1"}} {
		t.Run(order[0]+" first", func(t *testing.T) {
			ctx := as(employee)
			coord, feed := heldTwoKinds(t, order...)

			res, err := call0(ctx, coord, "f", feed.Do)
			require.NoError(t, err)
			require.NotNil(t, res.Fed)
			assert.Equal(t, 2, res.Left)
			// the fork's run: the client tool's call answered from the
			// record, the approval held
			stepNoted(t, coord, "f-front", []domain.Note{replayedFrom("f-front", "call-f-1", "call-a-1")}, waiting("call-f-2", "f-front"))

			res, err = call0(ctx, coord, "f", feed.Do)
			require.NoError(t, err)
			require.NotNil(t, res.Fed, "%+v", res)
			assert.Empty(t, res.Stopped)
			assert.Contains(t, string(res.Fed.Payload), "call-a-2", "the approval's answer is fed, the spent one passed")
			assert.Zero(t, res.Left)
			m := lastMessage(t, coord, "f")
			assert.JSONEq(t, `{"subtype":"call_answer","call_id":"call-f-2","by":"ops"}`, string(m.Payload), "the fork's approval, the origin's answer")
			step(t, coord, "f-front")

			res, err = call0(ctx, coord, "f", feed.Do)
			require.NoError(t, err)
			assert.Nil(t, res.Fed)
			assert.True(t, res.Done)
			assert.Empty(t, res.Stopped)
			assert.Zero(t, res.Left)
		})
	}
}

// Three holds, the record answering the middle one: the first and the
// last go to the fork's first and second held calls.
func TestFeedReplay_ThreeHoldsTheRecordAnsweringOne(t *testing.T) {
	ctx := as(employee)
	coord, at, feed := replayFixture(t)
	post(t, coord, "a", "a-front", domain.KindUserMsg, `{"text":"go"}`)
	step(t, coord, "a-front", waiting("call-a-1", "a-front"), waiting("call-a-2", "a-front"), waiting("call-a-3", "a-front"))
	for _, call := range []string{"call-a-1", "call-a-2", "call-a-3"} {
		post(t, coord, "a", "a-front", domain.KindClientEvent, `{"subtype":"call_answer","call_id":"`+call+`","approved":true}`)
		step(t, coord, "a-front")
	}
	forkAt(t, coord, at)

	_, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	stepNoted(t, coord, "f-front", []domain.Note{replayedFrom("f-front", "call-f-2", "call-a-2")}, waiting("call-f-1", "f-front"), waiting("call-f-3", "f-front"))
	var fed []string
	for range 4 {
		res, err := call0(ctx, coord, "f", feed.Do)
		require.NoError(t, err)
		require.Empty(t, res.Stopped)
		if res.Done {
			break
		}
		require.NotNil(t, res.Fed, "%+v", res)
		var p struct {
			CallID string `json:"call_id"`
		}
		require.NoError(t, json.Unmarshal(lastMessage(t, coord, "f").Payload, &p))
		fed = append(fed, p.CallID)
		step(t, coord, "f-front")
	}
	assert.Equal(t, []string{"call-f-1", "call-f-3"}, fed)
}

// An answer the fork's record spent only after the fork was fed it (the
// fork diverged: its call at that place held, the record answering a later
// call) stays fed: what was fed is never counted again, so the next input
// is still fed.
func TestFeedReplay_AnAnswerFedStaysFedWhenTheRecordSpendsItLater(t *testing.T) {
	ctx := as(employee)
	coord, feed := heldTwoKinds(t, "call-a-1", "call-a-2")
	_, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	step(t, coord, "f-front", waiting("call-f-1", "f-front"), waiting("call-f-2", "f-front"))

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed)
	assert.Contains(t, string(res.Fed.Payload), "call-a-1")
	stepNoted(t, coord, "f-front", []domain.Note{replayedFrom("f-front", "call-f-9", "call-a-1")})

	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "%+v", res)
	assert.Contains(t, string(res.Fed.Payload), "call-a-2")
	assert.Zero(t, res.Left)
}

// waitingOn is a call held for an actor of the session to answer (a
// workspace call: reason external, correlated to the workspace actor).
func waitingOn(callID, agent, actor string) domain.Send {
	return domain.Send{To: domain.ToOutside, Type: domain.OutboxCallWaiting,
		Body: json.RawMessage(`{"call_id":"` + callID + `","agent_id":"` + agent + `","tool":"ws_read","reason":"external","correlation":"` + actor + `"}`)}
}

// A call held for an actor of the session (a workspace's call, correlated
// to the workspace actor) is answered by that actor, through its module's
// service, in the origin and in the fork alike: its answer is neither an
// input the replay feeds nor one the fork was fed, and the call has no
// place among the calls the replay answers. A fork whose workspace answers
// one call more than the origin's did is still fed the approval, to its
// approval.
func TestFeedReplay_AWorkspacesAnswersAreTheSessionsOwn(t *testing.T) {
	ctx := as(employee)
	coord, at, feed := replayFixture(t)
	post(t, coord, "a", "a-front", domain.KindUserMsg, `{"text":"fix it and push"}`)
	step(t, coord, "a-front", waitingOn("call-a-1", "a-front", "a-back"))
	post(t, coord, "a", "a-front", domain.KindClientEvent, `{"subtype":"call_answer","call_id":"call-a-1","kind":"complete","result":{"text":"read"}}`)
	step(t, coord, "a-front", waiting("call-a-2", "a-front"))
	post(t, coord, "a", "a-front", domain.KindClientEvent, `{"subtype":"call_answer","call_id":"call-a-2","kind":"approve","by":"cust"}`)
	step(t, coord, "a-front")
	forkAt(t, coord, at)

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed)
	assert.Equal(t, 1, res.Left, "the approval's answer; the workspace's is the session's own")
	for _, call := range []string{"call-f-1", "call-f-3"} { // one call more than the origin's
		step(t, coord, "f-front", waitingOn(call, "f-front", "f-back"))
		post(t, coord, "f", "f-front", domain.KindClientEvent, `{"subtype":"call_answer","call_id":"`+call+`","kind":"complete","result":{"text":"read"}}`)
	}
	step(t, coord, "f-front", waiting("call-f-2", "f-front"))

	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "%+v", res)
	assert.Empty(t, res.Stopped)
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"call-f-2","kind":"approve","by":"cust"}`, string(lastMessage(t, coord, "f").Payload))
	assert.Zero(t, res.Left)
}

// The older form of an approval's answer (subtype approval) is a held
// call's answer too, fed to the fork's call at its place.
func TestFeedReplay_AnOlderApprovalGoesToTheForksCall(t *testing.T) {
	ctx := as(employee)
	coord, at, feed := replayFixture(t)
	post(t, coord, "a", "a-front", domain.KindUserMsg, `{"text":"refund it"}`)
	step(t, coord, "a-front", waiting("call-a-1", "a-front"))
	post(t, coord, "a", "a-front", domain.KindClientEvent, `{"subtype":"approval","call_id":"call-a-1","approved":true}`)
	step(t, coord, "a-front")
	forkAt(t, coord, at)

	_, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	step(t, coord, "f-front", waiting("call-f-9", "f-front"))
	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "%+v", res)
	assert.JSONEq(t, `{"subtype":"approval","call_id":"call-f-9","approved":true}`, string(lastMessage(t, coord, "f").Payload))
}

// A participant's join after the fork point is a join of the same subject
// in the same role.
func TestFeedReplay_AJoinIsReplayed(t *testing.T) {
	ctx := as(employee)
	coord, at, feed := replayFixture(t)
	_, err := coord.JoinParticipant(context.Background(), "a", domain.Participant{Role: "friend", Subject: "bo", Audience: domain.AudienceCustomer, JoinedAt: T0}, 0)
	require.NoError(t, err)
	post(t, coord, "a", "a-front", domain.KindUserMsg, `{"text":"bo is here"}`)
	step(t, coord, "a-front")
	forkAt(t, coord, at)

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed)
	assert.Equal(t, domain.OutsideFact, res.Fed.Entry, "the join first, in the origin's order")
	ses, err := coord.GetSession(context.Background(), "f")
	require.NoError(t, err)
	var friends []string
	for _, p := range ses.Participants {
		if p.Role == "friend" {
			friends = append(friends, p.Subject)
		}
	}
	assert.Equal(t, []string{"bo"}, friends)
	assert.Equal(t, 1, res.Left, "the post is next")

	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed)
	assert.Equal(t, domain.OutsidePosted, res.Fed.Entry)
}

// A timer the origin's actor took before an input is spent in the
// origin's time, never matched (docs/model.md §2.12 "A replay's clock";
// this replaces Q4's wait for the fork's corresponding wake): the origin
// took a wake due at once and was told "later" at the same instant, so
// its clock did not move between the fork point and the input. A fork that
// set no wake is fed the input, not stopped; a fork whose wake is ten
// minutes out is fed it at once too, its clock not advanced and its wake
// left ten minutes out.
func TestFeedReplay_ATimerTheOriginTookIsSpentInItsTime(t *testing.T) {
	ctx := as(employee)
	coord, at, feed := replayFixture(t)
	wake := func(session, agent string, due time.Time) {
		_, _, err := coord.InsertMessage(context.Background(), domain.Message{ID: session + "-wake", SessionID: session, ToAgent: agent, FromAgent: agent,
			Kind: domain.KindWake, Payload: json.RawMessage(`{"kind":"nudge"}`), DeliverAt: due, CreatedAt: T0}, T0)
		require.NoError(t, err)
	}
	wake("a", "a-front", T0)
	step(t, coord, "a-front")
	post(t, coord, "a", "a-front", domain.KindUserMsg, `{"text":"later"}`)
	step(t, coord, "a-front")
	forkAt(t, coord, at)

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "the fork set no wake: the input is fed")
	assert.JSONEq(t, `{"text":"later"}`, string(res.Fed.Payload))
	assert.Empty(t, res.Stopped)

	coord2, at2, feed2 := replayFixture(t)
	coord, feed = coord2, feed2
	wake("a", "a-front", T0)
	step(t, coord, "a-front")
	post(t, coord, "a", "a-front", domain.KindUserMsg, `{"text":"later"}`)
	step(t, coord, "a-front")
	forkAt(t, coord, at2)
	due := T0.Add(10 * time.Minute)
	wake("f", "f-front", due)
	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "the origin's clock did not move: nothing of the fork's waits")
	assert.False(t, res.Done)
	assert.Zero(t, res.Advanced)
	all, err := coord.PeekDue(context.Background(), "f-front", due)
	require.NoError(t, err)
	var wakes []time.Time
	for _, m := range all {
		if m.Kind == domain.KindWake {
			wakes = append(wakes, m.DeliverAt)
		}
	}
	require.Len(t, wakes, 1)
	assert.True(t, wakes[0].Equal(due), "its wake left as it was: %v", wakes[0])
}

// stepHolding commits a final step of agent that holds call as the loop
// does: the call_waiting row and the held record in the actor's state.
func stepHolding(t *testing.T, coord *memory.CoordinationStore, agent string, call domain.HeldCall) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := coord.ClaimAgent(ctx, agent, "n", time.Minute, T0)
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	require.NoError(t, coordtest.CommitStamped(ctx, coord, c.Due, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: seqs, Done: true, Send: []domain.Send{waiting(call.CallID, agent)},
			State: domain.WithHeld(nil, &domain.HoldState{Calls: []domain.HeldCall{call}})}}, T0))
	require.NoError(t, coord.ReleaseLease(ctx, agent, c.Agent.Epoch))
}

// heldFork is an origin whose front held a call a person approved, forked
// at its start, the fork's front holding its own call at the same place:
// the feed's next input is the origin's answer.
func heldFork(t *testing.T) (*memory.CoordinationStore, usecase.FeedReplay, domain.HeldCall) {
	t.Helper()
	ctx := as(employee)
	coord, at, feed := replayFixture(t)
	post(t, coord, "a", "a-front", domain.KindUserMsg, `{"text":"refund it"}`)
	step(t, coord, "a-front", waiting("call-a-1", "a-front"))
	post(t, coord, "a", "a-front", domain.KindClientEvent, `{"subtype":"call_answer","call_id":"call-a-1","kind":"approve","by":"ops"}`)
	step(t, coord, "a-front")
	forkAt(t, coord, at)
	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed)
	held := domain.HeldCall{CallID: "call-f-9", Tool: "refund", Reason: domain.HoldApproval, RequestedAt: T0, Wake: "wake-f-9"}
	stepHolding(t, coord, "f-front", held)
	return coord, feed, held
}

// A fed answer goes in under the fork's own call's answer id, as the door
// writes one (usecase.CallAnswerID): one answer a hold holds in a fork too,
// so a person's answer to the same call after it is the door's repeat or
// its refusal, never a second message.
func TestFeedReplay_AnAnswerIsFedUnderTheForksCallAnswerID(t *testing.T) {
	coord, feed, held := heldFork(t)
	res, err := call0(as(employee), coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "%+v", res)
	fed := lastMessage(t, coord, "f")
	// the door's insert of a person's answer under that id lands nothing:
	// the store hands back the fed answer's seq
	seq, _, err := coord.InsertMessage(context.Background(), domain.Message{ID: usecase.CallAnswerID("f-front", held), SessionID: "f", ToAgent: "f-front",
		Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"call-f-9","kind":"deny","by":"emp-2"}`), DeliverAt: T0, CreatedAt: T0}, T0)
	require.NoError(t, err)
	assert.Equal(t, fed.Seq, seq, "the fed answer is the one stored under the call's answer id")
	assert.Equal(t, fed.Seq, lastMessage(t, coord, "f").Seq, "no second answer landed")
}

// racingInbox is the store with a person's answer to the fork's call landing
// just before the feed's own insert: the door's message under the same id,
// between the feed's read of the fork and its insert.
type racingInbox struct {
	*memory.CoordinationStore
	first *domain.Message
}

func (r *racingInbox) InsertMessage(ctx context.Context, m domain.Message, now time.Time) (int64, bool, error) {
	if r.first != nil {
		first := *r.first
		r.first = nil
		if _, _, err := r.CoordinationStore.InsertMessage(ctx, first, now); err != nil {
			return 0, false, err
		}
	}
	return r.CoordinationStore.InsertMessage(ctx, m, now)
}

// The fork's call answered by someone else between the feed's read and its
// insert: the feed lands nothing beside that answer and stops, saying so.
func TestFeedReplay_AForksCallAnsweredByAnotherStopsTheFeed(t *testing.T) {
	coord, feed, held := heldFork(t)
	feed.Coord = &racingInbox{CoordinationStore: coord, first: &domain.Message{ID: usecase.CallAnswerID("f-front", held), SessionID: "f", ToAgent: "f-front",
		Kind: domain.KindClientEvent, Payload: json.RawMessage(`{"subtype":"call_answer","call_id":"call-f-9","kind":"deny","by":"emp-2"}`), DeliverAt: T0, CreatedAt: T0}}

	res, err := call0(as(employee), coord, "f", feed.Do)
	require.NoError(t, err)
	assert.True(t, res.Done)
	assert.Contains(t, res.Stopped, "call-f-9")
	assert.Contains(t, res.Stopped, "emp-2")
	last := lastMessage(t, coord, "f")
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"call-f-9","kind":"deny","by":"emp-2"}`, string(last.Payload), "the person's answer stands, alone")
}
