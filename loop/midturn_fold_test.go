package loop_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Folding within a turn (model.md §3.1 "Compaction"): a long tool-heavy
// exchange grows past the token budget between the turn's model calls,
// where the fold before the turn cannot help. Before a model call whose
// estimate crosses the budget the loop folds what the turn has so far, as
// the fold between turns does (a summary call; the summary heads the
// history; the compaction item and its note are recorded), and the call
// proceeds.

// echoes is a plan of n echo calls of size chars each, then the summary
// and the answer.
func echoes(n, chars int) []reply {
	var plan []reply
	for i := 0; i < n; i++ {
		plan = append(plan, reply{calls: []domain.Item{call("c"+string(rune('1'+i)), "echo", `{"text":"`+strings.Repeat("x", chars)+`"}`)}})
	}
	return append(plan, reply{text: "Earlier: three long echoes."}, reply{text: "answer"})
}

// compactionCheckpoints is the checkpoints that hold a compaction item.
func compactionCheckpoints(h *harness) []checkpoint {
	var out []checkpoint
	for _, c := range h.checkpoints {
		var items []domain.Item
		if json.Unmarshal(c.entries, &items) != nil {
			continue
		}
		for _, it := range items {
			if domain.IsCompaction(it) {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

func TestAFoldWithinTheTurnWhenItsEstimateCrossesTheBudget(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"max_input_tokens":2000}`)
	h.gw.plan = echoes(3, 2400)
	res := h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"echo a lot"}`)})))
	assert.Equal(t, "answer", res.Reply, "the call proceeds after the fold")
	reqs := h.gw.requests()
	require.Len(t, reqs, 5, "three echo rounds, the summary, the answer")
	assert.Contains(t, reqs[3].Instructions, "condensing", "the fourth call is the summary")
	main := reqs[4]
	assert.Equal(t, "[earlier conversation, summarized] Earlier: three long echoes.", main.Items[0].Text(), "the summary heads the history")
	var echoed int
	for _, it := range main.Items {
		if it.Kind() == domain.ItemFunctionCallResult {
			echoed++
		}
	}
	assert.Less(t, echoed, 3, "what the fold covered left the request")
	audit := compacted(t, res)
	require.NotNil(t, audit, "the fold is audited")
	assert.Equal(t, "tokens", audit["trigger"])

	// in the ledger as the fold between turns is: the compaction item
	// journaled in the turn, with its note
	cps := compactionCheckpoints(h)
	require.Len(t, cps, 1, "the compaction item, in the turn's own steps")
	var noted bool
	for _, n := range cps[0].notes {
		noted = noted || n.Type == domain.LoopNoteType(domain.LedgerEventCompacted)
	}
	for _, e := range cps[0].events {
		noted = noted || e.Kind == domain.LedgerEventCompacted
	}
	assert.True(t, noted, "with the compacted note")
}

// Without a budget nothing folds within the turn.
func TestNoBudgetNoFoldWithinTheTurn(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = echoes(3, 2400)
	h.gw.plan = append(h.gw.plan[:3], reply{text: "answer"})
	res := h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"echo a lot"}`)})))
	assert.Equal(t, "answer", res.Reply)
	assert.Len(t, h.gw.requests(), 4)
	assert.Nil(t, compacted(t, res))
}

// A model config's context window sets the budget when the context module
// states none (domain.DefaultInputBudget: the window less the reply's room).
func TestAModelsContextWindowSetsTheDefaultBudget(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = echoes(3, 2400)
	req := h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"echo a lot"}`)}))
	req.Policy = domain.ModelConfig{Model: "m", API: "chat", ContextWindow: 2500, MaxTokens: 500}.Policy()
	res := h.run(req)
	assert.Equal(t, "answer", res.Reply)
	require.Len(t, h.gw.requests(), 5, "the window's budget, 2000, folds as the stated one does")
	require.NotNil(t, compacted(t, res))
	assert.Equal(t, int64(2000), domain.DefaultInputBudget(2500, 500))
	assert.Equal(t, int64(80000), domain.DefaultInputBudget(100000, 0), "no output bound: the default share")

	stated := newHarness(t)
	stated.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"max_input_tokens":100000}`)
	stated.gw.plan = echoes(3, 2400)
	stated.gw.plan = append(stated.gw.plan[:3], reply{text: "answer"})
	sreq := stated.request(stated.turn([]domain.Message{stated.msg(9, domain.KindUserMsg, `{"text":"echo a lot"}`)}))
	sreq.Policy = domain.ModelConfig{Model: "m", API: "chat", ContextWindow: 2500, MaxTokens: 500}.Policy()
	stated.run(sreq)
	assert.Len(t, stated.gw.requests(), 4, "the setting's budget wins over the window's")
}

// The next activation reads the turn back as the fold left it (the cover
// rule, domain.RebuildHistory): the summary heads the history, the items it
// kept and what the turn journaled after it follow, and nothing it covered
// comes back.
func TestTheNextTurnReadsAFoldWithinTheTurnBack(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"max_input_tokens":2000}`)
	h.gw.plan = echoes(3, 2400)
	h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"echo a lot"}`)})))
	folded := h.gw.requests()[4]
	var journaled []domain.Item
	for _, c := range h.checkpoints {
		var items []domain.Item
		require.NoError(t, json.Unmarshal(c.entries, &items))
		journaled = append(journaled, items...)
	}
	h.commitStep(journaled, nil)

	h.gw.plan = []reply{{text: "next"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(10, domain.KindUserMsg, `{"text":"and now?"}`)})))
	next := h.gw.requests()[5]
	require.NotEmpty(t, next.Items)
	assert.Equal(t, folded.Items[0].Text(), next.Items[0].Text(), "the summary heads the history")
	var results int
	for _, it := range next.Items {
		if it.Kind() == domain.ItemFunctionCallResult {
			results++
		}
	}
	var keptResults int
	for _, it := range folded.Items {
		if it.Kind() == domain.ItemFunctionCallResult {
			keptResults++
		}
	}
	assert.Equal(t, keptResults, results, "what the fold kept, and nothing it covered")
	assert.Equal(t, "and now?", next.Items[len(next.Items)-1].Text())
}
