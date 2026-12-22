package loop_test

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
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// The context strategy (model.md §9 "Context strategy").

// commitStep commits one turn of items at the claimed epoch with a digest,
// as a model step would have.
func (h *harness) commitStep(items []domain.Item, digest *domain.StepDigest) {
	h.t.Helper()
	if digest != nil {
		// the digest rides on the response's item, as the loop records it
		items = append([]domain.Item(nil), items...)
		for i := range items {
			if items[i].Arbor != nil {
				meta := *items[i].Arbor
				meta.Digest = digest
				items[i].Arbor = &meta
				break
			}
		}
	}
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0)
	require.NoError(h.t, err)
	require.True(h.t, ok)
	require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: domain.Step{Recorded: mustJSONT(h.t, items), Done: true}}, t0))
	require.NoError(h.t, h.coord.ReleaseLease(ctx, "a1", c.Agent.Epoch))
	h.agent.Epoch = c.Agent.Epoch + 1
}

func usedAnswer(text string, prompt int64) domain.Item {
	it := domain.AssistantText(text)
	it.Arbor = &domain.ItemMeta{Usage: &domain.Usage{Input: prompt / 4, CacheRead: prompt - prompt/4}}
	return it
}

// usageHistory is three turns: a short one, one whose call reported prompt
// tokens over a digest of chars (the observed ratio), and one with a long
// question after it that no call has measured yet.
func usageHistory(h *harness, prompt int64, chars, later int) {
	h.commit(turnRow(1), true)
	h.commitStep([]domain.Item{domain.UserText("q2"), usedAnswer("a2", prompt)}, &domain.StepDigest{Chars: chars, Tools: []string{"echo"}})
	h.commitStep([]domain.Item{domain.UserText(strings.Repeat("x", later)), domain.AssistantText("a3")}, nil)
}

func compacted(t *testing.T, res domain.LoopResult) map[string]any {
	t.Helper()
	for _, raw := range res.Audit {
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		if m["event"] == "context.compacted" {
			return m
		}
	}
	return nil
}

// The trigger is a token budget: the provider's last reported prompt tokens
// anchor the estimate, and what came after is added at the observed ratio.
// Six items are far inside the window, yet the estimate is past the budget,
// so the window folds; without a budget it does not.
func TestATokenBudgetFoldsTheWindow(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"max_input_tokens":2000}`)
	usageHistory(h, 1500, 6000, 4000) // 1500 + ~4000/4 > 2000
	h.gw.plan = []reply{{text: "Earlier: three questions."}, {text: "answer"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"now"}`)})))
	require.Len(t, h.gw.requests(), 2, "a summary call, then the turn")
	audit := compacted(t, res)
	require.NotNil(t, audit)
	assert.Equal(t, "tokens", audit["trigger"])
	assert.InDelta(t, 2500, audit["est_tokens"], 20, "1500 anchored + (2 + 4000 + 2 + 3) chars at 0.25")
	main := h.gw.requests()[1]
	assert.Equal(t, "[earlier conversation, summarized] Earlier: three questions.", main.Items[0].Text())
	assert.Less(t, len(main.Items), 8, "the fold left fewer items than the six of history plus the batch")

	plain := newHarness(t)
	usageHistory(plain, 1500, 6000, 4000)
	plain.run(plain.request(plain.turn([]domain.Message{plain.msg(9, domain.KindUserMsg, `{"text":"now"}`)})))
	assert.Len(t, plain.gw.requests(), 1, "no budget: item counts only, and six items fit")
}

// The ratio is the anchor step's prompt tokens over its digest's chars: the
// same history folds when a token was a character, and does not when it was
// four.
func TestTheEstimateRunsAtTheObservedRatio(t *testing.T) {
	dense := newHarness(t)
	dense.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"max_input_tokens":2000}`)
	usageHistory(dense, 1000, 1000, 1200) // 1000 + 1200 × 1.0
	dense.gw.plan = []reply{{text: "summary"}, {text: "answer"}}
	res := dense.run(dense.request(dense.turn([]domain.Message{dense.msg(9, domain.KindUserMsg, `{"text":"now"}`)})))
	require.Len(t, dense.gw.requests(), 2)
	assert.InDelta(t, 2210, compacted(t, res)["est_tokens"], 20)

	sparse := newHarness(t)
	sparse.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"max_input_tokens":2000}`)
	usageHistory(sparse, 1000, 4000, 1200) // 1000 + 1200 × 0.25
	sparse.run(sparse.request(sparse.turn([]domain.Message{sparse.msg(9, domain.KindUserMsg, `{"text":"now"}`)})))
	assert.Len(t, sparse.gw.requests(), 1)
}

// A child's report past the cap is admitted as a placeholder and a report:
// entry, like a large tool result, so a fan-out cannot fill the window; the
// model recalls it whole. A report under the cap is admitted whole.
func TestALongChildReportBecomesAPlaceholder(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
	long := strings.Repeat("finding ", 1000) // 8000 chars
	report := h.msg(5, domain.KindChildReport, string(mustJSONT(t, map[string]string{"text": long})))
	report.FromAgent = "child-9"
	short := h.msg(6, domain.KindChildReport, `{"text":"all clear"}`)
	short.FromAgent = "child-8"
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "recall", `{"key":"report:child-9:5"}`)}}, {text: "done"}}
	h.run(h.request(h.turn([]domain.Message{report, short})))

	first := h.gw.requests()[0]
	var seen []string
	for _, it := range first.Items {
		assert.NotContains(t, it.Text(), long, "the whole report is not in the request")
		seen = append(seen, it.Text())
	}
	all := strings.Join(seen, "\n")
	assert.Contains(t, all, "[report from child-9]")
	assert.Contains(t, all, "report:child-9:5")
	assert.Contains(t, all, "[report from child-8] all clear", "a short report is admitted whole")
	assert.Contains(t, strings.Join(systemTexts(first.Items), "\n"), "report:child-9:5 — report from child-9, 8000 chars")

	assert.Contains(t, outputOf(h.gw.requests()[1].Items, "c1"), long, "recall brings the report back")
	assert.Empty(t, h.events("memory_write"), "the transcript index is derived from the journal: no event records it")
	journal := h.journaled()
	assert.NotContains(t, journal[0].Text(), long, "the journal keeps the placeholder")
	assert.Equal(t, "child-9", journal[0].Arbor.From)
}

// A fold summarizes, but the user's own turns are never paraphrased away:
// the compaction records each by its position in the span, the index names
// the keys, and recall brings one back verbatim. Without an artifact store
// they ride the compaction item and are read verbatim after the summary.
func TestAFoldedUserTurnIsRecallableByPosition(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Window = 4; c.Artifacts = arts })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	for i := 1; i <= 4; i++ {
		h.commit(turnRow(i), true)
	}
	h.commit(turnRow(5), true)
	h.gw.plan = []reply{{text: "Earlier: questions were asked."}, {calls: []domain.Item{call("c1", "recall", `{"key":"span:e4-e6#2"}`)}}, {text: "it was q2"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"what was the second question?"}`)})))

	var comp *domain.Compaction
	for _, it := range h.journaled() {
		if it.Arbor != nil && it.Arbor.Compaction != nil {
			comp = it.Arbor.Compaction
		}
	}
	require.NotNil(t, comp)
	assert.Equal(t, "span:e4-e6", comp.Key)
	require.Len(t, comp.UserTurns, 3)
	assert.Equal(t, domain.FoldedTurn{Pos: 2, Epoch: 5, Key: "span:e4-e6#2"}, comp.UserTurns[1])
	assert.Contains(t, strings.Join(systemTexts(h.gw.requests()[1].Items), "\n"), "span:e4-e6#0, #2, #4")
	assert.Equal(t, "q2", outputOf(h.gw.requests()[2].Items, "c1"), "verbatim")

	bare := newHarness(t, func(c *loop.Config) { c.Window = 4 })
	bare.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	for i := 1; i <= 5; i++ {
		bare.commit(turnRow(i), true)
	}
	bare.gw.plan = []reply{{text: "Earlier: questions."}, {text: "ok"}}
	bare.run(bare.request(bare.turn([]domain.Message{bare.msg(9, domain.KindUserMsg, `{"text":"now"}`)})))
	main := bare.gw.requests()[1]
	require.GreaterOrEqual(t, len(main.Items), 2)
	assert.Equal(t, "[earlier conversation, summarized] Earlier: questions.", main.Items[0].Text())
	assert.Equal(t, "[the user's own words in the summarized part, verbatim]\n- q1\n- q2\n- q3", main.Items[1].Text())
}

// eager folds every activation, all but the newest item.
type eager struct{}

func (eager) ShouldFold(domain.ContextLimits, domain.ContextEstimate) bool { return true }
func (eager) Fold(_ domain.ContextLimits, _ domain.ContextEstimate, items []domain.Item) int {
	return len(items) - 1
}
func (eager) AdmitReport(_ domain.ContextLimits, it domain.Item) (domain.Item, bool) {
	return it, false
}

// The context module names the strategy; it is registered with the
// engine. A name the engine does not know runs the default, audited.
func TestTheContextModuleNamesTheStrategy(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Strategies = map[string]domain.ContextStrategy{"eager": eager{}} })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"strategy":"eager"}`)
	h.commit(turnRow(1), true)
	h.gw.plan = []reply{{text: "q1 was asked"}, {text: "ok"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"now"}`)})))
	require.Len(t, h.gw.requests(), 2, "two items fold under eager")
	assert.Equal(t, "strategy", compacted(t, res)["trigger"])

	unknown := newHarness(t)
	unknown.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"strategy":"nope"}`)
	unknown.commit(turnRow(1), true)
	res = unknown.run(unknown.request(unknown.turn([]domain.Message{unknown.msg(9, domain.KindUserMsg, `{"text":"now"}`)})))
	require.Len(t, unknown.gw.requests(), 1, "the default: nothing to fold")
	assert.NotEmpty(t, audits(t, res, "context.strategy_unknown"))
}
