package loop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// Compaction (model.md §9): what leaves the window is folded, not dropped.

func turnRow(i int) string {
	return fmt.Sprintf(`[{"type":"message","role":"user","content":"q%d"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a%d"}]}]`, i, i)
}

// Once the journal holds more than the window plus the slack, the loop
// summarizes the oldest items on the maintenance model and journals one
// compaction item: the summary, with its provenance (the epochs covered,
// the covered span stored as an artifact, the recall table as of then). The
// model then sees the summary followed by the kept items; the next activation
// walks back only to the compaction item; the covered span stays one recall
// away.
func TestCompactionFoldsWhatLeavesTheWindow(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Window = 4; c.Artifacts = arts })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4,"maintenance":"cheap-model"}`)
	h.commit(turnRow(1), true)                                                                                                                                                                                                                                                                                                                           // epoch 4 (the row is at 3; a claim opens the next)
	h.commit(`[{"type":"message","role":"user","content":"q2"},{"type":"function_call","callId":"k","name":"lookup","arguments":"{}"},{"type":"function_call_result","callId":"k","name":"lookup","status":"completed","output":"{\"kind\":\"tool_result\",\"bytes\":5000,\"preview\":\"Rex\",\"ref\":\"sha256:rex\",\"key\":\"tr:lookup:k\"}"}]`, true) // epoch 5
	h.commit(turnRow(3), true)                                                                                                                                                                                                                                                                                                                           // epoch 6
	h.commit(turnRow(4), true)                                                                                                                                                                                                                                                                                                                           // epoch 7
	// 9 items > window 4 + slack 4: the oldest 5 are folded
	h.gw.plan = []reply{{text: "Earlier: q1 and q2 were asked; the user's pet is Rex."}, {text: "answer"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"q5"}`)})))
	assert.Equal(t, "answer", res.Reply)
	assert.Equal(t, 2, res.Calls, "the summary call is a model call of this turn")

	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	summary := reqs[0]
	assert.Contains(t, strings.ToLower(summary.Instructions), "summar")
	assert.Contains(t, summary.Instructions, "Keep every identifier, number, code, time, name and quoted value exactly as written; summarize only the prose around them",
		"found by the soak rerun: a summary that paraphrases a code or a time loses it")
	assert.False(t, summary.Stream, "nothing of the summary reaches the client")
	assert.Empty(t, summary.Tools)
	assert.Equal(t, "cheap-model", h.gw.policies()[0].Candidates[0].Model, "on the maintenance model")
	assert.Equal(t, []string{"user", "assistant", "user", "function_call", "function_call_result", "user"}, kinds(summary.Items), "the covered items, then the ask")
	assert.Equal(t, "q1", summary.Items[0].Text())

	main := reqs[1]
	assert.Equal(t, []string{"user", "user", "assistant", "user", "assistant", "user", "system"}, kinds(main.Items), "summary, the kept window, the batch, the index")
	assert.Equal(t, "[earlier conversation, summarized] Earlier: q1 and q2 were asked; the user's pet is Rex.", main.Items[0].Text())
	assert.Equal(t, "q3", main.Items[1].Text())
	index := strings.Join(systemTexts(main.Items), "\n")
	assert.Contains(t, index, "tr:lookup:k — lookup result, 5000 bytes: Rex", "an entry from the covered span survives in the transcript index")
	assert.Contains(t, index, "span:e4-e5 — transcript of turns 4–5 (5 items), summarized above")
	assert.Equal(t, "base-model", h.gw.policies()[1].Candidates[0].Model, "the turn itself runs on the agent's policy")

	// the record: one compaction item, journaled first, as a model response with its cost
	require.GreaterOrEqual(t, len(h.checkpoints), 2)
	first := h.checkpoints[0]
	assert.True(t, first.model)
	require.NotEmpty(t, first.calls(), "the compaction item carries its call's accounting")
	assert.Equal(t, "cheap-model", first.calls()[0].Name)
	assert.EqualValues(t, 1, first.meter.Get(domain.CounterModelCalls))
	require.NotNil(t, first.digest)
	assert.Equal(t, 5, first.digest.Items.History, "the summary call saw the covered items")
	var items []domain.Item
	require.NoError(t, json.Unmarshal(first.entries, &items))
	require.Len(t, items, 1)
	it := items[0]
	assert.Equal(t, domain.RoleUser, it.Role)
	require.NotNil(t, it.Arbor)
	assert.Equal(t, domain.ItemKindCompaction, it.Arbor.Kind)
	assert.Equal(t, "cheap-model", it.Arbor.Served.Model)
	comp := it.Arbor.Compaction
	require.NotNil(t, comp)
	assert.EqualValues(t, 4, comp.FromEpoch)
	assert.EqualValues(t, 5, comp.ThroughEpoch)
	assert.Equal(t, 5, comp.Items)
	assert.Equal(t, "span:e4-e5", comp.Key)
	_, data, err := arts.Get(context.Background(), "s1", comp.Ref)
	require.NoError(t, err, "the covered span is an artifact")
	assert.Contains(t, string(data), "q1")
	keys := []string{}
	for _, e := range comp.Memory {
		keys = append(keys, e.Key)
	}
	assert.ElementsMatch(t, []string{"tr:lookup:k", "span:e4-e5"}, keys, "the transcript index as of the compaction rides with it")
	require.NotEmpty(t, res.Audit)
	assert.Contains(t, string(res.Audit[0]), `"context.compacted"`)
	// the loop's note (defect pass D3: it was the script host's, promoted
	// from the audit after the turn): staged by the loop, it commits with
	// the compaction's own checkpoint
	compacted := noted(first.notes, domain.LedgerEventCompacted)
	require.Len(t, compacted, 1, "the note rides the compaction's checkpoint")
	assert.Len(t, h.allNoted(res, domain.LedgerEventCompacted), 1, "once")
	var note map[string]any
	require.NoError(t, json.Unmarshal(compacted[0].Payload, &note))
	assert.Equal(t, map[string]any{"agent_id": "a1", "from_epoch": 4.0, "through_epoch": 5.0, "items": 5.0, "ref": comp.Ref, "model": "cheap-model"},
		map[string]any{"agent_id": note["agent_id"], "from_epoch": note["from_epoch"], "through_epoch": note["through_epoch"], "items": note["items"], "ref": note["ref"], "model": note["model"]})

	// the next activation walks back to the compaction item and no further;
	// the covered span is a recall away
	var all []json.RawMessage
	for _, c := range h.checkpoints {
		var raws []json.RawMessage
		require.NoError(t, json.Unmarshal(c.entries, &raws))
		all = append(all, raws...)
	}
	h.commit(string(mustJSONT(t, all)), true)
	h.checkpoints = nil
	h.gw.plan = []reply{{calls: []domain.Item{call("c2", "recall", `{"key":"span:e4-e5"}`)}}, {text: "it was q1"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(10, domain.KindUserMsg, `{"text":"what was the first question?"}`)})))
	reqs = h.gw.requests()
	require.Len(t, reqs, 4, "no second compaction: 8 items fit the window plus the slack")
	next := reqs[2]
	assert.Equal(t, "[earlier conversation, summarized] Earlier: q1 and q2 were asked; the user's pet is Rex.", next.Items[0].Text(), "the summary heads the history")
	for _, it := range next.Items {
		assert.NotEqual(t, "q1", it.Text(), "the covered items are not walked")
	}
	assert.Contains(t, outputOf(reqs[3].Items, "c2"), "q1", "but recall brings the transcript back")
}

// Without an artifact store the summary still folds the span (no ref, no
// span entry); with the default slack (half the window) it triggers sooner;
// and the context module can turn compaction off, in which case the walk is
// bounded by the window again, what it drops is withheld (the digest counts
// it), and older epochs are never read.
func TestCompactionDefaultsAndOptOut(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Window = 4 })
	for i := 1; i <= 4; i++ {
		h.commit(turnRow(i), true)
	}
	h.gw.plan = []reply{{text: "earlier stuff"}, {text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"q5"}`)})))
	require.Len(t, h.gw.requests(), 2, "8 items > 4 + 2: compaction on the agent's own model")
	assert.Equal(t, "base-model", h.gw.policies()[0].Candidates[0].Model)
	var items []domain.Item
	require.NoError(t, json.Unmarshal(h.checkpoints[0].entries, &items))
	comp := items[0].Arbor.Compaction
	require.NotNil(t, comp)
	assert.Equal(t, 4, comp.Items)
	assert.Empty(t, comp.Ref)
	assert.Empty(t, comp.Key)
	assert.Empty(t, systemTexts(h.gw.requests()[1].Items), "nothing to recall")

	off := newHarness(t, func(c *loop.Config) { c.Window = 3 })
	off.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"no_compaction":true}`)
	for i := 1; i <= 4; i++ {
		off.commit(turnRow(i), true)
	}
	off.gw.plan = []reply{{text: "ok"}}
	off.run(off.request(off.turn([]domain.Message{off.msg(9, domain.KindUserMsg, `{"text":"q5"}`)})))
	require.Len(t, off.gw.requests(), 1)
	assert.Equal(t, []string{"a3", "q4", "a4", "q5"}, texts(off.gw.requests()[0].Items))
	assert.Equal(t, 1, off.checkpoints[0].digest.Withheld, "the walk read two epochs (four items) and the window dropped one")
}

// Folds chain (model.md §9): each summary covers the one before it, so
// every span starts where the first did and runs forward to the newest
// epoch it covers.
func TestChainedFoldsKeepTheirSpanStartAndRunForward(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Window = 4; c.Artifacts = arts })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	var keys []string
	var prev *domain.Compaction
	turn := 1
	for fold := 1; fold <= 3; fold++ {
		for range 5 {
			h.commit(turnRow(turn), true)
			turn++
		}
		h.gw.plan = []reply{{text: fmt.Sprintf("summary %d", fold)}, {text: "a"}}
		h.run(h.request(h.turn([]domain.Message{h.msg(int64(100+fold), domain.KindUserMsg, `{"text":"q"}`)})))
		comp := h.lastCompaction()
		require.NotNil(t, comp)
		require.NotSame(t, prev, comp, "fold %d folded", fold)
		assert.LessOrEqual(t, comp.FromEpoch, comp.ThroughEpoch)
		if prev != nil {
			assert.Equal(t, prev.FromEpoch, comp.FromEpoch, "fold %d starts where the first did", fold)
			assert.Greater(t, comp.ThroughEpoch, prev.ThroughEpoch, "fold %d runs forward", fold)
		}
		assert.Equal(t, fmt.Sprintf("span:e%d-e%d", comp.FromEpoch, comp.ThroughEpoch), comp.Key)
		keys = append(keys, comp.Key)
		prev = comp
		h.commitCheckpoints()
	}
	// five turns per fold from epoch 4 (the harness's first claim); each
	// fold keeps the window's newest items, so its span ends two turns back
	assert.Equal(t, []string{"span:e4-e6", "span:e4-e12", "span:e4-e18"}, keys)
}
