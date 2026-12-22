package quality_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	evalmem "github.com/loaapp/arbor/module/quality/store/memory"
)

// userTurnLocked runs a simulated user's turn on its n-th message: the
// done call and a sentence, or a reply, or a step that says nothing.
func (h *fakeHost) userTurnLocked(j judged) {
	ctx := context.Background()
	agent := j.session + "-" + j.root
	c, ok, err := h.coord.ClaimAgent(ctx, agent, "n", time.Minute, T0)
	if err != nil || !ok {
		return
	}
	defer func() { _ = h.coord.ReleaseLease(ctx, agent, c.Agent.Epoch) }()
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	n := 0
	for _, u := range h.users {
		if u.session == j.session {
			n++
		}
	}
	reply, done := h.user(n, j.text)
	commit := func(step int, st domain.Step) {
		if err := h.coord.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: step, Node: "n", Out: st}, T0); err != nil {
			panic(err)
		}
	}
	say := func(text string) json.RawMessage {
		quoted, _ := json.Marshal(text)
		return json.RawMessage(`[{"type":"message","role":"assistant","content":[{"type":"output_text","text":` + string(quoted) + `}]}]`)
	}
	switch {
	case done != "":
		quoted, _ := json.Marshal(done)
		commit(1, domain.Step{Consumed: seqs, Recorded: json.RawMessage(`[{"type":"function_call","name":"done","arguments":` + string(quoted) + `,"call_id":"d1"}]`),
			Meter: domain.Meter{domain.CounterCostMicros: 7}})
		commit(2, domain.Step{Recorded: say("Thanks, bye."), Done: true, Meter: domain.Meter{domain.CounterCostMicros: 3}})
	case reply != "":
		commit(1, domain.Step{Consumed: seqs, Recorded: say(reply), Done: true, Meter: domain.Meter{domain.CounterCostMicros: 10}})
	default:
		commit(1, domain.Step{Consumed: seqs, Recorded: json.RawMessage(`[]`), Done: true, Meter: domain.Meter{domain.CounterCostMicros: 1}})
	}
}

// releaseUsers runs the users' held turns.
func (h *fakeHost) releaseUsers() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.holdUsers = false
	for id, j := range h.heldUsers {
		delete(h.heldUsers, id)
		h.userTurnLocked(j)
	}
	h.broadcast()
}

// waitFor waits until cond holds of the host (read under its lock).
func (h *fakeHost) waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		h.mu.Lock()
		ok, ch := cond(), h.changed
		h.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-ch:
		case <-deadline:
			t.Fatal("the host never got there")
		}
	}
}

// userMessages is what was posted to the users' replays, in order.
func (h *fakeHost) userMessages() []judged {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]judged(nil), h.users...)
}

// subjectPosts is what was posted to the cells' replays, in order.
func (h *fakeHost) subjectPosts() []posted {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]posted(nil), h.posts...)
}

// texts is the texts of the posts.
func texts(ps []posted) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.text)
	}
	return out
}

// simCase is a fresh case fed by a simulated user, until rest.
func simCase(name string) quality.Case {
	return quality.Case{Name: name, Scenario: "the parcel is a gift", Until: quality.Until{Kind: quality.UntilRest},
		Feed: quality.Feed{Kind: quality.FeedSimulated, Persona: "Ann, a busy nurse who writes short messages", Goal: "learn when order A1 ships"}}
}

// ann asks twice and is done once she knows the day.
func ann(n int, text string) (string, string) {
	switch n {
	case 1:
		return "where is my order A1?", ""
	case 2:
		return "which Monday?", ""
	}
	return "", `{"outcome":"met","reason":"it ships Monday"}`
}

// simulatedOf is a result's simulated user.
func simulatedOf(t *testing.T, res quality.Replay) quality.Simulated {
	t.Helper()
	require.NotNil(t, res.Simulated, "the cell had a simulated user: %+v", res)
	return *res.Simulated
}

// runSim plans and starts a run of one case under the base variant and
// waits for it to settle.
func runSim(t *testing.T, f *runFixture, c quality.Case, policy quality.Policy) (quality.Run, quality.Replay) {
	t.Helper()
	ctx := context.Background()
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, c)
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: []quality.Arm{base}, Policy: policy})
	require.NoError(t, err)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	settle(t, f.m, r.ID)
	run, err := f.m.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	res, err := f.m.Replay(ctx, "shop", r.ID, c.ID, base.Name)
	require.NoError(t, err)
	return run, res
}

// A simulated feed (docs/2026-10-21-design-eval.md §9 E6) is checked when its case is
// written: a persona and a goal, each at most a few KiB; turns from 1 to
// 20, 6 by default; a participant the user's messages are posted as; items
// posted before the conversation; none of these on another feed.
func TestASimulatedFeedIsChecked(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	c := simCase("ok")
	c.Feed.Persona, c.Feed.Participant = "  "+c.Feed.Persona+"  ", " pat "
	c.Feed.Items = []json.RawMessage{json.RawMessage(`"hi"`)}
	got, err := f.m.CreateCase(ctx, "shop", "ops", smoke, c)
	require.NoError(t, err)
	assert.Equal(t, quality.FeedSimulated, got.Feed.Kind)
	assert.Equal(t, "Ann, a busy nurse who writes short messages", got.Feed.Persona, "trimmed")
	assert.Equal(t, "pat", got.Feed.Participant)
	assert.Equal(t, quality.DefaultTurns, got.Feed.Turns, "six turns by default")
	assert.Len(t, got.Feed.Items, 1, "items are posted first")

	code, out, err := serve(t, f.m, http.MethodPost, "/cases", `{"benchmark":"smoke","name":"by route","feed":{"kind":"simulated","persona":"Ann","goal":"a refund","turns":3,"participant":"pat"}}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusCreated, code)
	assert.Equal(t, map[string]any{"kind": "simulated", "persona": "Ann", "goal": "a refund", "turns": float64(3), "participant": "pat"}, out["feed"])

	for name, bad := range map[string]struct {
		feed  quality.Feed
		field string
	}{
		"no persona":            {quality.Feed{Kind: quality.FeedSimulated, Goal: "g"}, "feed.persona"},
		"no goal":               {quality.Feed{Kind: quality.FeedSimulated, Persona: "p"}, "feed.goal"},
		"a persona too big":     {quality.Feed{Kind: quality.FeedSimulated, Persona: strings.Repeat("x", quality.MaxPersonaBytes+1), Goal: "g"}, "feed.persona"},
		"a goal too big":        {quality.Feed{Kind: quality.FeedSimulated, Persona: "p", Goal: strings.Repeat("x", quality.MaxGoalBytes+1)}, "feed.goal"},
		"too many turns":        {quality.Feed{Kind: quality.FeedSimulated, Persona: "p", Goal: "g", Turns: quality.MaxTurns + 1}, "feed.turns"},
		"turns below one":       {quality.Feed{Kind: quality.FeedSimulated, Persona: "p", Goal: "g", Turns: -1}, "feed.turns"},
		"a persona not its own": {quality.Feed{Kind: quality.FeedGiven, Items: []json.RawMessage{json.RawMessage(`"hi"`)}, Persona: "p"}, "feed.persona"},
		"a goal not its own":    {quality.Feed{Kind: quality.FeedGiven, Items: []json.RawMessage{json.RawMessage(`"hi"`)}, Goal: "g"}, "feed.goal"},
		"turns not its own":     {quality.Feed{Kind: quality.FeedGiven, Items: []json.RawMessage{json.RawMessage(`"hi"`)}, Turns: 2}, "feed.turns"},
		"a seat not its own":    {quality.Feed{Kind: quality.FeedGiven, Items: []json.RawMessage{json.RawMessage(`"hi"`)}, Participant: "pat"}, "feed.participant"},
	} {
		c := quality.Case{Name: name, Feed: bad.feed}
		_, err := f.m.CreateCase(ctx, "shop", "ops", smoke, c)
		if assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err) {
			assert.Contains(t, detailFields(err), bad.field, name)
		}
	}
}

// A run of a simulated case starts only on a node that has the quality
// app with its user (Host.Roots): otherwise unavailable.quality_feed,
// saying the app is not published (--no-quality-app); a node with no host
// runs nothing (unavailable.quality_run).
func TestASimulatedRunNeedsTheUser(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, simCase("sim"))
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	start := func() error {
		r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: []quality.Arm{base}})
		require.NoError(t, err)
		_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
		if err == nil {
			settle(t, f.m, r.ID)
		}
		return err
	}
	require.NoError(t, start(), "the node has the user")

	h.mu.Lock()
	h.roots[quality.QualityApp] = []string{quality.Grader}
	h.mu.Unlock()
	err = start()
	if assert.True(t, domain.HasCode(err, quality.CodeFeedUnavailable), "an app without the user: %v", err) {
		assert.Contains(t, domain.As(err).Reason, "--no-quality-app")
	}
	h.mu.Lock()
	delete(h.roots, quality.QualityApp)
	h.mu.Unlock()
	assert.True(t, domain.HasCode(start(), quality.CodeFeedUnavailable), "no quality app")

	plain := newFixture(t)
	c, err = plain.m.CreateCase(ctx, "shop", "ops", smoke, simCase("sim"))
	require.NoError(t, err)
	require.NoError(t, plain.store.CreateRun(ctx, quality.Run{ID: "r1", App: "shop", Owner: quality.OfBenchmark("smoke"), Cases: []string{c.ID}, Arms: []quality.Arm{base}, Status: quality.RunPlanned}))
	_, err = plain.m.StartRun(ctx, "shop", "r1", "ops")
	assert.True(t, domain.HasCode(err, quality.CodeRunUnavailable), "a node with no host: %v", err)
}

// The conversation (§9 E6): the run opens a replay of the quality app's user,
// marked with the run, the case, the arm and quality.role user, and tells
// it its persona, its goal, the scenario and the conversation so far; each
// of its replies is posted to the cell's replay as a given item is (counted
// in Fed), and what the subject said back is posted to the user, until the
// user calls done; then the feed is spent and rest is met. The user's replay
// is terminated, read for its cost, archived and purged; the result keeps
// the simulated user's turns, outcome, reason and cost, and the summary
// counts the users' cost beside the replays'.
func TestTheSimulatedUserConverses(t *testing.T) {
	h := newFakeHost()
	h.user = ann
	f := newRunFixture(t, h, nil)
	run, res := runSim(t, f, simCase("sim"), quality.Policy{})
	require.Equal(t, quality.RunDone, run.Status, "%+v", run)

	assert.Equal(t, []string{"where is my order A1?", "which Monday?"}, texts(h.subjectPosts()), "the user's replies, in order")
	for _, p := range h.subjectPosts() {
		assert.Empty(t, p.participant, "posted as the service: the case names no seat")
	}
	assert.Equal(t, 2, res.Fed, "the user's messages count as fed")
	sim := simulatedOf(t, res)
	assert.Equal(t, quality.Simulated{Turns: 2, Outcome: quality.OutcomeMet, Reason: "it ships Monday", CostMicros: 10 + 10 + 7 + 3}, sim, "purged: no session")
	assert.Equal(t, quality.UntilMet, res.Until, "rest is met once the feed is spent")
	assert.Equal(t, quality.EndUntil, res.EndReason)
	assert.False(t, res.Failed)

	msgs := h.userMessages()
	require.Len(t, msgs, 3, "the opening, then what the subject said after each of the user's two messages")
	opening := msgs[0].text
	assert.Equal(t, quality.UserRoot, msgs[0].root, "fed to the user")
	assert.Contains(t, opening, "Ann, a busy nurse who writes short messages", "the persona")
	assert.Contains(t, opening, "learn when order A1 ships", "the goal")
	assert.Contains(t, opening, "the parcel is a gift", "the scenario")
	assert.Contains(t, msgs[1].text, "Your order A1 ships Monday.", "what the subject said")
	assert.Contains(t, msgs[2].text, "Your order A1 ships Monday.")

	h.mu.Lock()
	tr := h.replays[msgs[0].session]
	assert.Equal(t, quality.QualityApp, tr.spec.App, "a replay of the quality app")
	assert.Equal(t, quality.UserRoot, tr.spec.Root, "opened at the user's root (docs/2026-11-06-design-exposure.md D3)")
	assert.Equal(t, quality.RoleUser, tr.spec.Labels["quality.role"])
	assert.Equal(t, run.ID, tr.spec.Labels["quality.run"])
	assert.Equal(t, res.Case, tr.spec.Labels["quality.case"])
	assert.Equal(t, res.Arm, tr.spec.Labels["quality.arm"])
	assert.True(t, tr.spec.Until.Set(), "a backstop behind it")
	assert.True(t, tr.gone, "purged")
	assert.Contains(t, h.archived, msgs[0].session, "archived first")
	h.mu.Unlock()

	s := summaryOf(t, run)
	require.Len(t, s.Arms, 1)
	assert.Equal(t, int64(30), s.Arms[0].UserMicros)
	assert.Equal(t, int64(2*150+30), s.Arms[0].CostMicros, "the replay's two turns and the user's")
}

// The turn limit ends the feed: the user's message limit reached, the
// subject's answer to the last is not relayed, and the outcome is limit.
func TestTheTurnLimit(t *testing.T) {
	h := newFakeHost()
	h.user = func(int, string) (string, string) { return "and?", "" }
	f := newRunFixture(t, h, nil)
	c := simCase("sim")
	c.Feed.Turns = 2
	_, res := runSim(t, f, c, quality.Policy{})
	sim := simulatedOf(t, res)
	assert.Equal(t, quality.OutcomeLimit, sim.Outcome)
	assert.Equal(t, 2, sim.Turns)
	assert.Equal(t, 2, res.Fed)
	assert.Equal(t, []string{"and?", "and?"}, texts(h.subjectPosts()))
	assert.Len(t, h.userMessages(), 2, "the opening and one answer")
	assert.Equal(t, quality.UntilMet, res.Until)
}

// A user that answers nothing ends the feed with an error on the cell
// (simulated: …), which is still graded.
func TestAUserThatAnswersNothing(t *testing.T) {
	h := newFakeHost()
	h.user = func(int, string) (string, string) { return "", "" }
	f := newRunFixture(t, h, nil)
	c := simCase("sim")
	c.Feed.Items = []json.RawMessage{json.RawMessage(`"hi, it is about A1"`)} // the subject runs once
	_, err := f.m.PutEval(context.Background(), "shop", "ops", "looks", quality.EvalBody{Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"front"}}}`),
		Checks: []json.RawMessage{json.RawMessage(lookupCheck)}})
	require.NoError(t, err)
	_, res := runSim(t, f, c, quality.Policy{})
	sim := simulatedOf(t, res)
	assert.Equal(t, quality.OutcomeError, sim.Outcome)
	assert.Equal(t, 0, sim.Turns)
	assert.NotEmpty(t, sim.Reason)
	assert.True(t, strings.HasPrefix(res.EndReason, "simulated: "), "%q", res.EndReason)
	assert.False(t, res.Failed, "graded")
	assert.Equal(t, quality.ReplayDone, res.State)
	assert.NotEmpty(t, res.Grades, "its evals graded it")
	assert.Equal(t, []string{"hi, it is about A1"}, texts(h.subjectPosts()), "the given item only")
}

// Given items are posted first, as a given feed's are, and the user is
// told the conversation so far; the user's messages are posted from the
// seat the case names.
func TestGivenItemsBeforeTheConversation(t *testing.T) {
	h := newFakeHost()
	h.user = ann
	f := newRunFixture(t, h, nil)
	c := simCase("sim")
	c.Feed.Items = []json.RawMessage{json.RawMessage(`"hi, it is about A1"`)}
	c.Feed.Participant = "pat"
	_, res := runSim(t, f, c, quality.Policy{})
	posts := h.subjectPosts()
	assert.Equal(t, []string{"hi, it is about A1", "where is my order A1?", "which Monday?"}, texts(posts))
	assert.Empty(t, posts[0].participant, "the given item names none")
	assert.Equal(t, "pat", posts[1].participant, "from the case's seat")
	assert.Equal(t, "pat", posts[2].participant)
	assert.Equal(t, 3, res.Fed, "the item and the user's two")
	assert.Equal(t, 2, simulatedOf(t, res).Turns)
	opening := h.userMessages()[0].text
	assert.Contains(t, opening, "hi, it is about A1", "the conversation so far: what was said to the agent")
	assert.Contains(t, opening, "Your order A1 ships Monday.", "and what it said")
}

// The case's until keeps its meaning: reply ends the cell after the
// subject's first reply, the user's replay stopped with outcome until.
func TestTheUntilEndsTheConversation(t *testing.T) {
	h := newFakeHost()
	h.user = ann
	f := newRunFixture(t, h, nil)
	c := simCase("sim")
	c.Until = quality.Until{Kind: quality.UntilReply}
	_, res := runSim(t, f, c, quality.Policy{})
	sim := simulatedOf(t, res)
	assert.Equal(t, quality.OutcomeUntil, sim.Outcome)
	assert.Equal(t, 1, sim.Turns)
	assert.Equal(t, quality.UntilMet, res.Until)
	assert.Len(t, h.userMessages(), 1, "the subject's reply ends it before it is relayed")
	assert.Positive(t, sim.CostMicros)
}

// A run that keeps its replays keeps the user's, named on the result;
// dropping the run's replays drops it.
func TestAKeptUsersReplay(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	h.user = ann
	f := newRunFixture(t, h, nil)
	run, res := runSim(t, f, simCase("sim"), quality.Policy{Keep: true})
	sim := simulatedOf(t, res)
	require.NotEmpty(t, sim.Session, "kept")
	h.mu.Lock()
	assert.False(t, h.replays[sim.Session].gone)
	assert.True(t, h.replays[sim.Session].closed, "stopped")
	h.mu.Unlock()
	require.NoError(t, f.m.DropRun(ctx, "shop", run.ID))
	h.mu.Lock()
	assert.True(t, h.replays[sim.Session].gone, "dropped with the run's replays")
	h.mu.Unlock()
}

// A node that boots again resumes a cell mid-conversation on the same
// user's replay, from the result's fed count and the user's session: no
// second user, no message posted twice.
func TestAConversationIsResumed(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	h.user = ann
	store := evalmem.New()
	f := newRunFixture(t, h, store)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, simCase("sim"))
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: []quality.Arm{base}})
	require.NoError(t, err)
	// the user answers its opening, then is held on the subject's first answer
	h.mu.Lock()
	h.user = func(n int, text string) (string, string) {
		if n == 1 {
			h.holdUsers = true
		}
		return ann(n, text)
	}
	h.mu.Unlock()
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	h.waitFor(t, func() bool { return len(h.heldUsers) == 1 })
	f.stop()
	<-f.done
	res, err := store.GetReplay(ctx, r.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.Equal(t, quality.ReplayRunning, res.State)
	assert.Equal(t, 1, res.Fed)
	sim := simulatedOf(t, res)
	assert.Equal(t, 1, sim.Turns)
	require.NotEmpty(t, sim.Session)

	h.mu.Lock()
	h.user = ann
	h.mu.Unlock()
	again := newRunFixture(t, h, store)
	<-again.m.Ready()
	h.releaseUsers()
	settle(t, again.m, r.ID)
	res, err = store.GetReplay(ctx, r.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.Equal(t, quality.ReplayDone, res.State, "%+v", res)
	assert.Equal(t, 2, res.Fed)
	assert.Equal(t, quality.OutcomeMet, simulatedOf(t, res).Outcome)
	assert.Equal(t, []string{"where is my order A1?", "which Monday?"}, texts(h.subjectPosts()), "nothing posted twice")
	sessions := map[string]bool{}
	for _, m := range h.userMessages() {
		sessions[m.session] = true
	}
	assert.Len(t, sessions, 1, "the same user's replay")
	assert.Len(t, h.userMessages(), 3)
}

// Cancelling a run mid-conversation lets the user's replay go with the
// cell's.
func TestCancelMidConversation(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	h.holdUsers = true
	f := newRunFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, simCase("sim"))
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: []quality.Arm{base}})
	require.NoError(t, err)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	h.waitFor(t, func() bool { return len(h.heldUsers) == 1 })
	var user string
	h.mu.Lock()
	for id := range h.heldUsers {
		user = id
	}
	h.mu.Unlock()
	_, err = f.m.CancelRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	settle(t, f.m, r.ID)
	h.mu.Lock()
	assert.True(t, h.replays[user].gone, "the user's replay goes")
	h.mu.Unlock()
}
