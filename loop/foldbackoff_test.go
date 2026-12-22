package loop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/loaapp/arbor/domain/coordtest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/store/memory"
)

// A fold the model answers with no summary (K-74): the window stands, the
// fold is not asked again every turn, and what is sent stays within the
// window and its slack.

func isFold(req model.Request) bool {
	return strings.Contains(req.Instructions, "condensing the earlier part")
}

// failingFolds runs turns turns on a window of 4 with a slack of 4, the
// maintenance model answering every fold with answer; it returns the fold
// requests, the main requests' item counts and the notes of failed folds.
func failingFolds(t *testing.T, turns int, answer reply) (folds int, sent []int, failed []domain.LedgerEventInput, foldPolicies []domain.ModelPolicy) {
	t.Helper()
	h := newHarness(t, func(c *loop.Config) { c.Window = 4 })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	h.gw.respond = func(req model.Request) (reply, bool) {
		if isFold(req) {
			return answer, true
		}
		return reply{text: "a"}, true
	}
	for i := 1; i <= turns; i++ {
		req := h.request(h.turn([]domain.Message{h.msg(int64(100+i), domain.KindUserMsg, `{"text":"q"}`)}))
		// the agent's own settings: a large output limit and a high reasoning effort
		req.Policy = domain.ModelConfig{Model: "base-model", API: "chat", BaseURL: "http://base/v1", MaxTokens: 32000, Reasoning: "high"}.Policy()
		h.run(req)
		for _, c := range h.checkpoints {
			failed = append(failed, noted(c.notes, domain.LedgerEventFoldFailed)...)
		}
		h.commitSteps()
	}
	for i, req := range h.gw.requests() {
		if isFold(req) {
			folds++
			foldPolicies = append(foldPolicies, h.gw.policies()[i])
		} else {
			sent = append(sent, len(req.Items))
		}
	}
	return folds, sent, failed, foldPolicies
}

func TestAFoldWithNoSummaryIsNotAskedEveryTurn(t *testing.T) {
	for _, tc := range []struct {
		name, cause string
		answer      reply
	}{
		{"empty", "empty", reply{}},
		{"tool call", "tool_call", reply{calls: []domain.Item{call("c1", "digest", `{}`)}}},
		{"length", "length", reply{finish: model.FinishLength, detail: "max_tokens"}},
		{"refusal", "content_filter", reply{finish: model.FinishContentFilter, detail: "refusal"}},
		{"reasoning only", "reasoning_only", reply{reasoning: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const turns = 60
			folds, sent, failed, policies := failingFolds(t, turns, tc.answer)
			assert.LessOrEqual(t, folds, turns/2, "asked once per slack of growth (4 items, two a turn), not every turn")
			assert.Positive(t, folds)
			require.Len(t, failed, folds, "one note per failed fold")
			for i, n := range sent {
				assert.LessOrEqual(t, n, 4+4+2, "turn %d: the window, its slack and the turn's own items", i+1)
			}
			require.NotEmpty(t, sent)
			t.Logf("folds %d of %d turns; sent max %d", folds, turns, slices.Max(sent))

			var p domain.FoldFailedPayload
			require.NoError(t, json.Unmarshal(failed[0].Payload, &p))
			assert.Equal(t, tc.cause, p.Cause)
			wantFinish := tc.answer.finish
			if wantFinish == "" {
				wantFinish = model.FinishStop
			}
			assert.Equal(t, string(wantFinish), p.Finish)
			assert.Equal(t, tc.answer.detail, p.FinishDetail)
			assert.Equal(t, "base-model", p.Model)

			for _, pol := range policies {
				require.Len(t, pol.Candidates, 1)
				assert.Equal(t, 4096, pol.Candidates[0].MaxTokens, "the fold has its own output budget, not the agent's 32000")
				assert.Equal(t, "low", pol.Candidates[0].Reasoning, "and the lowest effort, not the agent's high")
			}
		})
	}
}

// A candidate that names no reasoning is sent none: a level sent to a model
// without reasoning is refused by some providers.
func TestAFoldSendsNoReasoningLevelToACandidateWithNone(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Window = 4 })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	for i := 1; i <= 6; i++ {
		h.commit(turnRow(i), true)
	}
	h.gw.plan = []reply{{text: "summary"}, {text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"q"}`)})))
	require.Len(t, h.gw.requests(), 2)
	c := h.gw.policies()[0].Candidates[0]
	assert.Equal(t, 4096, c.MaxTokens)
	assert.Empty(t, c.Reasoning)
}

// Without the context cache the walk finds the note as well.
func TestTheBackOffSurvivesAColdWalk(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Window = 4; c.ContextCache = nil })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	h.gw.respond = func(req model.Request) (reply, bool) {
		if isFold(req) {
			return reply{}, true
		}
		return reply{text: "a"}, true
	}
	for i := 1; i <= 40; i++ {
		h.run(h.request(h.turn([]domain.Message{h.msg(int64(100+i), domain.KindUserMsg, `{"text":"q"}`)})))
		h.commitSteps()
	}
	folds := 0
	for _, req := range h.gw.requests() {
		if isFold(req) {
			folds++
		}
	}
	assert.Positive(t, folds)
	assert.LessOrEqual(t, folds, 20)
}

// A fold that answers after the back-off folds as it always did: the
// summary heads the history and the note of the failure is not read again.
func TestAFoldThatSucceedsAfterABackOffFolds(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Window = 4 })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	failing := true
	var folds int
	h.gw.respond = func(req model.Request) (reply, bool) {
		if !isFold(req) {
			return reply{text: "a"}, true
		}
		folds++
		if failing {
			return reply{}, true
		}
		return reply{text: "the summary"}, true
	}
	run := func(i int) {
		h.run(h.request(h.turn([]domain.Message{h.msg(int64(100+i), domain.KindUserMsg, `{"text":"q"}`)})))
		h.commitSteps()
	}
	for i := 1; i <= 8; i++ {
		run(i)
	}
	require.Positive(t, folds)
	asked := folds
	failing = false
	i := 9
	for ; folds == asked && i <= 60; i++ {
		run(i) // the wait doubled with each failure, so it takes more than a slack
	}
	require.Greater(t, folds, asked, "the fold is asked again once the history has grown by the wait")
	for end := i + 20; i < end; i++ {
		run(i)
	}
	last := h.gw.requests()[len(h.gw.requests())-1]
	assert.Equal(t, "[earlier conversation, summarized] the summary", last.Items[0].Text())
	assert.Less(t, folds, asked+8, "folds chain as before, a slack of items apart")
}

// A fold within the turn that returns no summary is not asked again by the
// turn's next call.
func TestAFailedFoldWithinTheTurnIsNotAskedAgainByTheNextCall(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"max_input_tokens":2000}`)
	plan := echoes(3, 2400)[:3]
	plan = append(plan, reply{}, // the fold, no summary
		reply{calls: []domain.Item{call("c4", "echo", `{"text":"`+strings.Repeat("x", 2400)+`"}`)}},
		reply{text: "answer"})
	h.gw.plan = plan
	res := h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"echo a lot"}`)})))
	assert.Equal(t, "answer", res.Reply)
	folds := 0
	for _, req := range h.gw.requests() {
		if isFold(req) {
			folds++
		}
	}
	assert.Equal(t, 1, folds)
	assert.Len(t, h.allNoted(res, domain.LedgerEventFoldFailed), 1, "once, in the step of the call that answered")
}

// commitSteps commits what the last activation journaled as the runtime
// would, one step per checkpoint with its notes, and clears the capture.
func (h *harness) commitSteps() {
	h.t.Helper()
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0)
	require.NoError(h.t, err)
	require.True(h.t, ok)
	for i, cp := range h.checkpoints {
		entries := cp.entries
		if len(entries) == 0 {
			entries = json.RawMessage(`[]`)
		}
		require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: i + 1, Node: "n",
			Out: domain.Step{Recorded: entries, Notes: cp.notes, Done: i == len(h.checkpoints)-1}}, t0))
	}
	require.NoError(h.t, h.coord.ReleaseLease(ctx, "a1", c.Agent.Epoch))
	h.agent.Epoch = c.Agent.Epoch + 1
	h.checkpoints = nil
}

// drive runs turns turns on a window of 4 with a slack of 1, each fold answered by
// answer(n) for the n-th fold request (from 1); it returns the failed folds'
// notes and the compacted notes, in order.
func drive(t *testing.T, turns int, answer func(n int) reply) (failed []domain.FoldFailedPayload, compacted []map[string]any) {
	t.Helper()
	h := newHarness(t, func(c *loop.Config) { c.Window = 4 })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":1}`)
	n := 0
	h.gw.respond = func(req model.Request) (reply, bool) {
		if isFold(req) {
			n++
			return answer(n), true
		}
		return reply{text: "a"}, true
	}
	for i := 1; i <= turns; i++ {
		h.run(h.request(h.turn([]domain.Message{h.msg(int64(100+i), domain.KindUserMsg, `{"text":"q"}`)})))
		for _, c := range h.checkpoints {
			for _, e := range noted(c.notes, domain.LedgerEventFoldFailed) {
				var p domain.FoldFailedPayload
				require.NoError(t, json.Unmarshal(e.Payload, &p))
				failed = append(failed, p)
			}
			for _, e := range noted(c.notes, domain.LedgerEventCompacted) {
				var m map[string]any
				require.NoError(t, json.Unmarshal(e.Payload, &m))
				compacted = append(compacted, m)
			}
		}
		h.commitSteps()
	}
	return failed, compacted
}

// The wait doubles with each failure in a row, slack x 2^(n-1), and stops
// doubling at 64 slacks.
func TestTheBackOffDoublesAndIsCapped(t *testing.T) {
	failed, _ := drive(t, 400, func(int) reply { return reply{} })
	require.Greater(t, len(failed), 9)
	for i, p := range failed {
		assert.Equal(t, i+1, p.Failures, "failures in a row")
		if i == 0 {
			continue
		}
		wait := min(1<<(i-1), domain.MaxFoldBackoff) // the slack is 1
		gap := p.Items - failed[i-1].Items
		assert.GreaterOrEqual(t, gap, wait, "failure %d waits %d items", i+1, wait)
		assert.LessOrEqual(t, gap, wait+3, "and asks as soon as the wait is over (a turn adds two or three items)")
	}
	assert.Equal(t, 64, domain.FoldFailure{Failures: 9}.FoldWait(1), "capped at 64 slacks")
	assert.Equal(t, 4, domain.FoldFailure{Failures: 1}.FoldWait(4), "the first failure waits one slack")
}

// A summary resets the count: the next failure waits one slack again.
func TestASummaryResetsTheBackOff(t *testing.T) {
	failed, compacted := drive(t, 120, func(n int) reply {
		if n == 4 {
			return reply{text: "the summary"}
		}
		return reply{}
	})
	require.NotEmpty(t, compacted, "the fold that answered folded")
	var seq []int
	for _, p := range failed {
		seq = append(seq, p.Failures)
	}
	require.Greater(t, len(seq), 4)
	assert.Equal(t, []int{1, 2, 3, 1, 2}, seq[:5])
}

// A fold the output limit cut that still has text is the summary, as it
// was, and its note says it may be truncated.
func TestALengthCutSummaryIsKeptAndSaysSo(t *testing.T) {
	_, compacted := drive(t, 20, func(int) reply { return reply{text: "a summary, cut", finish: model.FinishLength} })
	require.NotEmpty(t, compacted)
	assert.Equal(t, "length", compacted[0]["finish"])
	_, whole := drive(t, 20, func(int) reply { return reply{text: "a summary"} })
	require.NotEmpty(t, whole)
	assert.NotContains(t, whole[0], "finish")
}

// ---- the fold without the model (K-74) ---------------------------------------

type freeRun struct {
	h         *harness
	compacted []map[string]any
	failed    []domain.FoldFailedPayload
	loaded    []int // the history the cache held at each turn's end
	items     []domain.Item
	folds     int
}

// driveFree runs turns turns on a window of 4 with a slack of 1 and an
// artifact store, each fold request answered by answer(n) (n from 1) and each
// turn's user text secret-<i>; after turn i, after(i) may run a turn of its own.
func driveFree(t *testing.T, turns int, answer func(n int) reply) *freeRun {
	t.Helper()
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Window = 4; c.Artifacts = arts })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":1}`)
	f := &freeRun{h: h}
	h.gw.respond = func(req model.Request) (reply, bool) {
		if isFold(req) {
			f.folds++
			return answer(f.folds), true
		}
		return reply{text: "a"}, true
	}
	for i := 1; i <= turns; i++ {
		h.run(h.request(h.turn([]domain.Message{h.msg(int64(100+i), domain.KindUserMsg, fmt.Sprintf(`{"text":"secret-%d"}`, i))})))
		for _, c := range h.checkpoints {
			for _, e := range noted(c.notes, domain.LedgerEventFoldFailed) {
				var p domain.FoldFailedPayload
				require.NoError(t, json.Unmarshal(e.Payload, &p))
				f.failed = append(f.failed, p)
			}
			for _, e := range noted(c.notes, domain.LedgerEventCompacted) {
				var m map[string]any
				require.NoError(t, json.Unmarshal(e.Payload, &m))
				f.compacted = append(f.compacted, m)
			}
		}
		f.items = append(f.items, h.journaled()...)
		h.commitSteps()
		if raw, ok, _ := h.eph.Get(context.Background(), domain.ContextKey("s1", "a1"), t0); ok {
			var snap domain.ContextSnapshot
			require.NoError(t, json.Unmarshal(raw, &snap))
			f.loaded = append(f.loaded, len(snap.Items))
		}
	}
	return f
}

// compactionItems are the compaction items the run journaled, in order.
func (f *freeRun) compactionItems() []domain.Item {
	var out []domain.Item
	for _, it := range f.items {
		if domain.IsCompaction(it) {
			out = append(out, it)
		}
	}
	return out
}

// Three folds in a row that return no summary, then the next is made without
// the model: no fourth request, a compaction item with no usage and no cost,
// and a note that says model none and the last failure's cause.
func TestThreeFailedFoldsThenAFoldWithoutTheModel(t *testing.T) {
	f := driveFree(t, 40, func(int) reply { return reply{finish: model.FinishLength} })
	require.NotEmpty(t, f.compacted)
	first := f.compacted[0]
	assert.Equal(t, "none", first["model"])
	assert.Equal(t, "length", first["cause"])
	require.GreaterOrEqual(t, len(f.failed), 3)
	assert.Equal(t, []int{1, 2, 3}, []int{f.failed[0].Failures, f.failed[1].Failures, f.failed[2].Failures})
	items := f.compactionItems()
	require.NotEmpty(t, items)
	meta := items[0].Arbor
	assert.Nil(t, meta.Usage, "it costs nothing")
	assert.Nil(t, meta.Cost)
	assert.Nil(t, meta.Served, "and no model served it")
	assert.Contains(t, items[0].Text(), "No summary was written")
	assert.NotEmpty(t, meta.Compaction.Key, "the span is stored")
}

// The history the loop loads stays bounded when the model never folds.
func TestTheHistoryIsBoundedWhenTheModelNeverFolds(t *testing.T) {
	f := driveFree(t, 300, func(int) reply { return reply{} })
	require.NotEmpty(t, f.loaded)
	// a window of 4, a slack of 1; three failures wait 1, 2 slacks, and a turn
	// adds two or three items, and a summary heads the history
	assert.LessOrEqual(t, slices.Max(f.loaded), 4+1+1+2+3+1+3)
	assert.Greater(t, len(f.compacted), 20, "folded again and again, without the model")
}

// What the free fold covered is recallable: the user's turns verbatim by key.
func TestAFoldedUserTurnIsRecallableVerbatim(t *testing.T) {
	f := driveFree(t, 30, func(int) reply { return reply{} })
	items := f.compactionItems()
	require.NotEmpty(t, items)
	turns := items[0].Arbor.Compaction.UserTurns
	require.NotEmpty(t, turns)
	key := turns[0].Key
	require.NotEmpty(t, key)
	h := f.h
	h.gw.respond = func(req model.Request) (reply, bool) {
		switch {
		case isFold(req):
			return reply{}, true
		case scriptedCalled(req, "rc"):
			return reply{text: "done"}, true
		}
		return reply{calls: []domain.Item{call("rc", "recall", `{"key":"`+key+`"}`)}}, true
	}
	h.run(h.request(h.turn([]domain.Message{h.msg(900, domain.KindUserMsg, `{"text":"what did I say"}`)})))
	reqs := h.gw.requests()
	out := outputOf(reqs[len(reqs)-1].Items, "rc")
	assert.Regexp(t, `secret-\d+`, out, "the user's own words, verbatim")
	assert.Contains(t, out, "secret-")
}

// A real summary folds over a free one as over any summary: its request
// holds the free summary's text, and its span starts where the free one did.
func TestARealSummaryFoldsOverAFreeOne(t *testing.T) {
	f := driveFree(t, 80, func(n int) reply {
		if n <= 3 {
			return reply{}
		}
		return reply{text: "a real summary"}
	})
	items := f.compactionItems()
	require.GreaterOrEqual(t, len(items), 2)
	free, real := items[0].Arbor.Compaction, items[1].Arbor.Compaction
	assert.Contains(t, items[1].Text(), "real summary")
	assert.Equal(t, free.FromEpoch, real.FromEpoch, "the span starts where the free fold's did")
	assert.Greater(t, real.ThroughEpoch, free.ThroughEpoch)
	assert.GreaterOrEqual(t, len(real.UserTurns), len(free.UserTurns), "the user's turns it covered are carried")
	var asked bool
	for _, req := range f.h.gw.requests() {
		if isFold(req) && strings.Contains(req.Items[0].Text(), "No summary was written") {
			asked = true
		}
	}
	assert.True(t, asked, "the real fold's request opens with the free summary")
}

// scriptedCalled says req already holds the result of call id.
func scriptedCalled(req model.Request, id string) bool { return outputOf(req.Items, id) != "" }
