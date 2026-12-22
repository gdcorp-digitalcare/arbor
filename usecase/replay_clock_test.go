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

// A replay's clock (docs/model.md §2.12): between two inputs the origin's
// clock moved by a gap, and the replay spends that gap on the fork's
// clock, advancing it to each of the fork's timers that falls within it,
// so a timer fires as it would have in the origin's time and nothing
// waits in real time. No fork timer corresponds to an origin's.

// stepAt commits one final step of agent at now consuming what is due
// then, sending sends; the seqs it consumed.
func stepAt(t *testing.T, coord *memory.CoordinationStore, agent string, now time.Time, sends ...domain.Send) []int64 {
	t.Helper()
	ctx := context.Background()
	c, ok, err := coord.ClaimAgent(ctx, agent, "n", time.Minute, now)
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	require.NoError(t, coordtest.CommitStamped(ctx, coord, c.Due, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: seqs, Done: true, Send: sends}}, now))
	require.NoError(t, coord.ReleaseLease(ctx, agent, c.Agent.Epoch))
	return seqs
}

// wakeAt is a send of a wake to agent itself, due at.
func wakeAt(agent, kind string, at time.Time) domain.Send {
	return domain.Send{To: domain.Address(agent), Type: string(domain.KindWake), Body: json.RawMessage(`{"kind":"` + kind + `"}`), At: at}
}

// postAt posts payload from outside to agent, arriving at at.
func postAt(t *testing.T, coord *memory.CoordinationStore, session, agent, payload string, at time.Time) {
	t.Helper()
	_, _, err := coord.InsertMessage(context.Background(), domain.Message{ID: session + "-" + payload, SessionID: session, ToAgent: agent, Kind: domain.KindUserMsg,
		Payload: json.RawMessage(payload), DeliverAt: at, CreatedAt: at}, at)
	require.NoError(t, err)
}

// pendingWakes is the fork's unprocessed wakes by kind, with their dues.
func pendingWakes(t *testing.T, coord *memory.CoordinationStore, agent string) map[string]time.Time {
	t.Helper()
	all, err := coord.PeekDue(context.Background(), agent, T0.Add(1000*time.Hour))
	require.NoError(t, err)
	out := map[string]time.Time{}
	for _, m := range all {
		if m.Kind == domain.KindWake {
			var p struct {
				Kind string `json:"kind"`
			}
			require.NoError(t, json.Unmarshal(m.Payload, &p))
			out[p.Kind] = m.DeliverAt
		}
	}
	return out
}

// offsetOf is the fork's clock offset.
func offsetOf(t *testing.T, coord *memory.CoordinationStore, session string) time.Duration {
	t.Helper()
	ses, err := coord.GetSession(context.Background(), session)
	require.NoError(t, err)
	return ses.ClockOffset
}

// remindedOrigin is an origin whose front, told "remind me" at T0, set
// itself a wake an hour out, took it an hour later, and was told "thanks"
// then: the origin's clock moved an hour between its two inputs. It is
// forked at its start.
func remindedOrigin(t *testing.T) (*memory.CoordinationStore, usecase.FeedReplay) {
	t.Helper()
	coord, at, feed := replayFixture(t)
	hour := T0.Add(time.Hour)
	postAt(t, coord, "a", "a-front", `{"text":"remind me"}`, T0)
	stepAt(t, coord, "a-front", T0, wakeAt("a-front", "remind", hour))
	stepAt(t, coord, "a-front", hour) // the origin takes its timer
	postAt(t, coord, "a", "a-front", `{"text":"thanks"}`, hour)
	stepAt(t, coord, "a-front", hour)
	forkAt(t, coord, at)
	return coord, feed
}

// fedRemind feeds the fork its first input, "remind me", and has its
// front answer it setting wakes, each due at its delay after T0.
func fedRemind(t *testing.T, coord *memory.CoordinationStore, feed usecase.FeedReplay, wakes map[string]time.Duration) {
	t.Helper()
	res, err := call0(as(employee), coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "remind me")
	assert.JSONEq(t, `{"text":"remind me"}`, string(res.Fed.Payload))
	assert.Zero(t, res.Advanced, "the origin's clock did not move before it")
	var sends []domain.Send
	for kind, d := range wakes {
		sends = append(sends, wakeAt("f-front", kind, T0.Add(d)))
	}
	stepAt(t, coord, "f-front", T0, sends...)
}

// The fork's timer an hour out, in a gap of an hour: the replay advances
// the fork's clock by the hour (the replay's own clock, T0, never moves),
// the timer is due at once, and once the fork has taken it the next input
// is fed. The answer says what was advanced and how many timers fired.
func TestFeedReplay_AForksTimerFiresInTheOriginsTime(t *testing.T) {
	ctx := as(employee)
	coord, feed := remindedOrigin(t)
	fedRemind(t, coord, feed, map[string]time.Duration{"remind": time.Hour})

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.Nil(t, res.Fed, "the gap is spent first")
	assert.False(t, res.Done)
	assert.Empty(t, res.Stopped)
	assert.Equal(t, time.Hour, res.Advanced)
	assert.Equal(t, 1, res.Timers)
	assert.Equal(t, time.Hour, offsetOf(t, coord, "f"))
	due, err := coord.PeekDue(context.Background(), "f-front", T0)
	require.NoError(t, err)
	require.Len(t, due, 1, "due at the replay's now")
	assert.Equal(t, domain.KindWake, due[0].Kind)

	again, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.False(t, again.AtRest, "a timer due is owed")
	assert.Nil(t, again.Fed)
	assert.Equal(t, time.Hour, again.Advanced, "not advanced twice")

	stepAt(t, coord, "f-front", T0) // the fork takes it
	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "%+v", res)
	assert.JSONEq(t, `{"text":"thanks"}`, string(res.Fed.Payload))
	assert.Equal(t, time.Hour, res.Advanced)
	assert.Equal(t, 1, res.Timers)

	stepAt(t, coord, "f-front", T0)
	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.True(t, res.Done, "the origin's clock did not move after its last input")
	assert.Equal(t, time.Hour, offsetOf(t, coord, "f"))
}

// A candidate that sets its timer at half the origin's delay: it fires,
// earlier in the fork's time, and the rest of the gap passes with nothing
// to fire.
func TestFeedReplay_ATimerAtHalfTheDelayFiresEarlier(t *testing.T) {
	ctx := as(employee)
	coord, feed := remindedOrigin(t)
	fedRemind(t, coord, feed, map[string]time.Duration{"remind": 30 * time.Minute})

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.Nil(t, res.Fed)
	assert.Equal(t, 30*time.Minute, res.Advanced)
	assert.Equal(t, 1, res.Timers)
	assert.Len(t, stepAt(t, coord, "f-front", T0), 1, "the fork takes it")

	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "%+v", res)
	assert.JSONEq(t, `{"text":"thanks"}`, string(res.Fed.Payload))
	assert.Equal(t, 30*time.Minute, res.Advanced, "the gap's rest moves nothing")
}

// A candidate that sets its timer at double the origin's delay: it does
// not fire before the next input, which is fed with the fork's clock
// unmoved, and the timer stays as it was.
func TestFeedReplay_ATimerAtDoubleTheDelayDoesNotFireBeforeTheNextInput(t *testing.T) {
	ctx := as(employee)
	coord, feed := remindedOrigin(t)
	fedRemind(t, coord, feed, map[string]time.Duration{"remind": 2 * time.Hour})

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "%+v", res)
	assert.JSONEq(t, `{"text":"thanks"}`, string(res.Fed.Payload))
	assert.Zero(t, res.Advanced)
	assert.Zero(t, res.Timers)
	assert.True(t, pendingWakes(t, coord, "f-front")["remind"].Equal(T0.Add(2*time.Hour)), "left as it was")

	stepAt(t, coord, "f-front", T0)
	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.True(t, res.Done)
	assert.Zero(t, offsetOf(t, coord, "f"))
}

// Two timers in one gap fire in due order, one advance each: the earlier
// first, the fork at rest between, then the later.
func TestFeedReplay_TwoTimersInOneGapFireInDueOrder(t *testing.T) {
	ctx := as(employee)
	coord, feed := remindedOrigin(t)
	fedRemind(t, coord, feed, map[string]time.Duration{"second": 40 * time.Minute, "first": 20 * time.Minute})
	wakes := pendingWakes(t, coord, "f-front")
	require.Len(t, wakes, 2)

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.Equal(t, 20*time.Minute, res.Advanced)
	assert.Equal(t, 1, res.Timers)
	took := stepAt(t, coord, "f-front", T0)
	require.Len(t, took, 1)
	left := pendingWakes(t, coord, "f-front")
	assert.NotContains(t, left, "first", "the earlier is taken first")
	require.Contains(t, left, "second")
	assert.True(t, left["second"].Equal(T0.Add(20*time.Minute)), "the later moved with the clock: %v", left["second"])

	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.Nil(t, res.Fed)
	assert.Equal(t, 40*time.Minute, res.Advanced)
	assert.Equal(t, 2, res.Timers)
	require.Len(t, stepAt(t, coord, "f-front", T0), 1)
	assert.Empty(t, pendingWakes(t, coord, "f-front"))

	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "%+v", res)
	assert.JSONEq(t, `{"text":"thanks"}`, string(res.Fed.Payload))
}

// A fork whose candidate set no timer where the origin took one: nothing
// is invented and nothing diverges; the next input is fed.
func TestFeedReplay_AForkWithNoTimerGoesOn(t *testing.T) {
	ctx := as(employee)
	coord, feed := remindedOrigin(t)
	fedRemind(t, coord, feed, nil)

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "the next input: %+v", res)
	assert.JSONEq(t, `{"text":"thanks"}`, string(res.Fed.Payload))
	assert.Empty(t, res.Stopped)
	assert.Zero(t, res.Advanced)
	assert.Empty(t, pendingWakes(t, coord, "f-front"))
}

// After its last input the origin's clock moved until its last row: a
// timer the origin took then is the fork's to take before the replay is
// done.
func TestFeedReplay_TheGapAfterTheLastInputIsSpentBeforeTheEnd(t *testing.T) {
	ctx := as(employee)
	coord, at, feed := replayFixture(t)
	hour := T0.Add(time.Hour)
	postAt(t, coord, "a", "a-front", `{"text":"remind me"}`, T0)
	stepAt(t, coord, "a-front", T0, wakeAt("a-front", "remind", hour))
	stepAt(t, coord, "a-front", hour)
	forkAt(t, coord, at)
	fedRemind(t, coord, feed, map[string]time.Duration{"remind": time.Hour})

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.False(t, res.Done, "the origin's last hour is owed")
	assert.Equal(t, time.Hour, res.Advanced)
	stepAt(t, coord, "f-front", T0)
	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.True(t, res.Done)
	assert.Equal(t, 1, res.Timers)
}

// A timer the origin's time never reached is left alone: the replay is
// done with the fork's timer still not due.
func TestFeedReplay_ATimerPastTheOriginsTimeIsLeftAlone(t *testing.T) {
	ctx := as(employee)
	coord, at, feed := replayFixture(t)
	postAt(t, coord, "a", "a-front", `{"text":"remind me"}`, T0)
	stepAt(t, coord, "a-front", T0, wakeAt("a-front", "remind", T0.Add(time.Hour)))
	forkAt(t, coord, at)
	fedRemind(t, coord, feed, map[string]time.Duration{"remind": time.Hour})

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.True(t, res.Done)
	assert.Zero(t, res.Advanced)
	assert.True(t, pendingWakes(t, coord, "f-front")["remind"].Equal(T0.Add(time.Hour)))
}

// The fork's real time counts against the gap: forty minutes after the
// input on the replay's clock, twenty are left of the origin's hour, and
// the fork's timer an hour out is twenty away: it is advanced by those.
func TestFeedReplay_TheForksRealTimeCountsAgainstTheGap(t *testing.T) {
	ctx := as(employee)
	coord, feed := remindedOrigin(t)
	clock := memory.NewClock(T0)
	feed.Clock = clock
	fedRemind(t, coord, feed, map[string]time.Duration{"remind": time.Hour})
	clock.Advance(40 * time.Minute)

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.Nil(t, res.Fed)
	assert.Equal(t, 20*time.Minute, res.Advanced)
	assert.Equal(t, 1, res.Timers)
}

// An advance the store fails surfaces as the store's error, moving
// nothing; the same look made again advances the clock.
func TestFeedReplay_AFailedAdvanceIsTheStoresError(t *testing.T) {
	ctx := as(employee)
	coord, feed := remindedOrigin(t)
	fedRemind(t, coord, feed, map[string]time.Duration{"remind": time.Hour})

	coord.FailNext("AdvanceClock", nil)
	_, err := call0(ctx, coord, "f", feed.Do)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, pendingWakes(t, coord, "f-front")["remind"].Equal(T0.Add(time.Hour)), "nothing moved")
	assert.Zero(t, offsetOf(t, coord, "f"))

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.Equal(t, time.Hour, res.Advanced)
}

// AtRest sets aside a message not yet due at now, whatever its kind (a
// send scheduled for later), and owes one due by then.
func TestAtRestSetsAsideAMessageNotYetDue(t *testing.T) {
	later := T0.Add(time.Hour)
	agents := []domain.Agent{{ID: "x", Status: domain.AgentRunning}}
	entries := []domain.LedgerEntry{{Pos: 1, Entry: "message", Kind: "tick", ToAgent: "x", FromAgent: "x", Seq: 1, At: T0, DeliverAt: &later}}
	assert.True(t, usecase.AtRest(agents, entries, nil, T0))
	assert.False(t, usecase.AtRest(agents, entries, nil, later), "due at now: owed")
	entries[0].DeliverAt = nil
	assert.False(t, usecase.AtRest(agents, entries, nil, T0), "one due at its arrival is owed")
}
