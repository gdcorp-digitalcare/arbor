package loop_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// The window across folds (model.md §9): the cover rule, the pin rule, and
// trim in steps. The soak (2026-10-02) found each broken; soak_findings_test.go
// holds its reproductions, this file the rules.

// commitCheckpoints commits what the last activation journaled, as the
// runtime would, and clears the capture.
func (h *harness) commitCheckpoints() {
	h.t.Helper()
	var all []json.RawMessage
	for _, c := range h.checkpoints {
		var raws []json.RawMessage
		require.NoError(h.t, json.Unmarshal(c.entries, &raws))
		all = append(all, raws...)
	}
	h.commit(string(mustJSONT(h.t, all)), true)
	h.checkpoints = nil
}

// lastCompaction is the newest compaction the harness journaled.
func (h *harness) lastCompaction() *domain.Compaction {
	h.t.Helper()
	var comp *domain.Compaction
	for _, it := range h.journaled() {
		if it.Arbor != nil && it.Arbor.Compaction != nil {
			comp = it.Arbor.Compaction
		}
	}
	return comp
}

// The cover rule: the compaction item is journaled after the items its fold
// kept, and records how many (Kept). The next activation rebuilds the
// summary, the kept items and what followed, whether it walks the journal
// cold or starts from the context cache, and when the cut fell inside an
// epoch (here between a tool result and the answer after it).
func TestTheFoldsKeptItemsSurviveTheWalk(t *testing.T) {
	for name, cache := range map[string]bool{"cold walk": false, "context cache": true} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, func(c *loop.Config) {
				c.Window = 4
				c.Artifacts = memory.NewArtifactStore()
				if !cache {
					c.ContextCache = nil
				}
			})
			h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
			h.commit(turnRow(1), true)
			h.commit(turnRow(2), true)
			h.commit(`[{"type":"message","role":"user","content":"q3"},{"type":"function_call","callId":"k","name":"echo","status":"completed","arguments":"{}"},{"type":"function_call_result","callId":"k","name":"echo","status":"completed","output":"r"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a3"}]}]`, true)
			h.commit(turnRow(4), true)
			// 10 items > 4 + 4: the cut at 6 would orphan the result, so it moves to 7
			h.gw.plan = []reply{{text: "Earlier: q1..q3."}, {text: "a5"}}
			h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"q5"}`)})))
			comp := h.lastCompaction()
			require.NotNil(t, comp)
			assert.Equal(t, 7, comp.Items)
			assert.Equal(t, 3, comp.Kept, "a3, q4, a4: journaled before the summary, not covered by it")
			h.commitCheckpoints()

			h.gw.plan = []reply{{text: "a6"}}
			h.run(h.request(h.turn([]domain.Message{h.msg(10, domain.KindUserMsg, `{"text":"q6"}`)})))
			reqs := h.gw.requests()
			next := reqs[len(reqs)-1]
			var got []string
			for _, it := range next.Items {
				if it.Role != domain.RoleSystem { // the index tail aside
					got = append(got, it.Text())
				}
			}
			assert.Equal(t, []string{"[earlier conversation, summarized] Earlier: q1..q3.", "a3", "q4", "a4", "q5", "a5", "q6"}, got)
		})
	}
}

// The soak's recall probe, as a test: after the fold, on the next
// activation, a question that needs a folded user turn. The index names the
// span and the positions of the user's own words; recall of a position
// returns the user's text exactly (§14: verbatim or recallable).
func TestAFoldedUserTurnIsRecallableOnTheNextActivation(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Window = 4; c.Artifacts = arts })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	for i := 1; i <= 5; i++ {
		h.commit(turnRow(i), true)
	}
	h.gw.plan = []reply{{text: "Earlier: three questions were asked."}, {text: "a6"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"q6"}`)})))
	comp := h.lastCompaction()
	require.NotNil(t, comp)
	require.NotEmpty(t, comp.Key)
	require.Len(t, comp.UserTurns, 3)
	second := comp.UserTurns[1].Key // q2
	h.commitCheckpoints()

	h.gw.plan = []reply{{calls: []domain.Item{call("r1", "recall", `{"key":"`+second+`"}`)}}, {text: "it was q2"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(10, domain.KindUserMsg, `{"text":"what was my second question, word for word?"}`)})))
	reqs := h.gw.requests()
	ask := reqs[len(reqs)-2]
	index := strings.Join(systemTexts(ask.Items), "\n")
	assert.Contains(t, index, comp.Key, "the span is listed")
	assert.Contains(t, index, comp.Key+"#0, #2, #4", "with the positions of the user's own words")
	assert.Contains(t, texts(ask.Items), "q5", "and the kept window is there too (#2)")
	assert.Equal(t, "q2", outputOf(reqs[len(reqs)-1].Items, "r1"), "verbatim")
}

// The pin rule: when the items after the summary outgrow the window and its
// slack, that is a fold, never a trim of the summary. The new summary heads
// the history, covers the old one, and carries its user turns.
func TestTheNextFoldCoversTheOldSummary(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Window = 4; c.Artifacts = arts })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	for i := 1; i <= 5; i++ {
		h.commit(turnRow(i), true)
	}
	h.gw.plan = []reply{{text: "first summary"}, {text: "a6"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"q6"}`)})))
	first := h.lastCompaction()
	require.NotNil(t, first)
	h.commitCheckpoints()
	h.commit(turnRow(7), true)
	h.commit(turnRow(8), true) // 4 kept + q6..a8 = 10 items after the summary > 8

	h.gw.plan = []reply{{text: "second summary"}, {text: "a9"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(10, domain.KindUserMsg, `{"text":"q9"}`)})))
	reqs := h.gw.requests()
	fold := reqs[len(reqs)-2]
	assert.Equal(t, "[earlier conversation, summarized] first summary", fold.Items[0].Text(), "the fold reads the old summary first")
	main := reqs[len(reqs)-1]
	assert.Equal(t, "[earlier conversation, summarized] second summary", main.Items[0].Text())
	second := h.lastCompaction()
	require.NotNil(t, second)
	assert.Equal(t, 4, second.Kept)
	assert.Subset(t, second.UserTurns, first.UserTurns, "the new summary carries the old one's user turns")
	assert.Len(t, second.UserTurns, 3+3, "q1..q3 by the old span, q4..q6 by the new")
}

// Trim in steps (#10): between folds nothing slides, so consecutive
// requests share their history and the digest's prefix hash holds; a window
// that is not folded keeps up to window + slack items and then cuts back to
// the window at once, never by one item a turn.
func TestTheWindowTrimsInSteps(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Window = 4; c.Artifacts = arts })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	for i := 1; i <= 5; i++ {
		h.commit(turnRow(i), true)
	}
	h.gw.plan = []reply{{text: "summary"}, {text: "a6"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"q6"}`)})))
	h.commitCheckpoints()
	// 6 items after the summary: past the window
	h.gw.plan = []reply{{text: "a7"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(10, domain.KindUserMsg, `{"text":"q7"}`)})))
	one, oneDigest := h.gw.requests()[2], h.checkpoints[0].digest
	h.commitCheckpoints()
	h.gw.plan = []reply{{text: "a8"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(11, domain.KindUserMsg, `{"text":"q8"}`)})))
	two, twoDigest := h.gw.requests()[3], h.checkpoints[0].digest
	require.NotNil(t, oneDigest)
	require.NotNil(t, twoDigest)
	shared := oneDigest.Items.History + 2 // its history, then its batch and its answer
	require.Greater(t, len(two.Items), shared)
	assert.Equal(t, texts(one.Items[:oneDigest.Items.History+1]), texts(two.Items[:oneDigest.Items.History+1]), "the second request extends the first")
	assert.Equal(t, "a7", two.Items[shared-1].Text())
	assert.NotEmpty(t, oneDigest.PrefixHash)
	assert.Equal(t, oneDigest.PrefixHash, twoDigest.PrefixHash, "the cacheable prefix holds between folds")
	assert.NotEqual(t, oneDigest.ContextHash, twoDigest.ContextHash)

	// a strategy that never folds: the window keeps up to 4 + 4 prior items,
	// then cuts back to 4 in one step and holds that cut
	never := newHarness(t, func(c *loop.Config) {
		c.Window = 4
		c.Strategies = map[string]domain.ContextStrategy{"never": neverFold{}}
	})
	never.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4,"strategy":"never"}`)
	var heads []string
	var history []int
	for i := 1; i <= 7; i++ {
		never.gw.plan = []reply{{text: "a"}}
		never.run(never.request(never.turn([]domain.Message{never.msg(int64(i), domain.KindUserMsg, `{"text":"q"}`)})))
		d := never.checkpoints[0].digest
		require.NotNil(t, d)
		history = append(history, d.Items.History)
		heads = append(heads, d.PrefixHash)
		never.commitCheckpoints()
	}
	assert.Equal(t, []int{0, 2, 4, 6, 8, 5, 7}, history, "8 prior items fit; 10 cut back to 5 (a step of slack+1), then grow again")
	assert.Equal(t, heads[1], heads[4], "no slide while the slack fills")
	assert.NotEqual(t, heads[4], heads[5], "the step moves the head once")
	assert.Equal(t, heads[5], heads[6], "and holds it")
}

// neverFold is a strategy that declines every fold.
type neverFold struct{}

func (neverFold) ShouldFold(domain.ContextLimits, domain.ContextEstimate) bool { return false }
func (neverFold) Fold(domain.ContextLimits, domain.ContextEstimate, []domain.Item) int {
	return 0
}
func (neverFold) AdmitReport(_ domain.ContextLimits, it domain.Item) (domain.Item, bool) {
	return it, false
}
