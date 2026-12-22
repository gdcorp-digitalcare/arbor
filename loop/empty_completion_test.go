package loop_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
)

// An empty completion (no text, no tool call, a plain stop) after tool calls,
// seen live on the play node's default open-weights model (docs/bugs.md, the
// coding toolset's live run): the loop asks again within the turn, twice at
// most, before the turn fails.

func emptyCompletionRun(t *testing.T, sink *exchanges, plan ...reply) (*harness, domain.LoopResult) {
	t.Helper()
	h, _ := countedHarness(t, func(c *loop.Config) { c.Exchanges = sink })
	return h, h.countedRun(plan...)
}

// Two empty completions after a tool call, then a reply: the turn completes
// with the reply, every call is journaled and recorded as an exchange, and
// each re-ask carries the context of the empty one (nothing was added).
func TestAnEmptyCompletionIsAskedAgainWithinTheTurn(t *testing.T) {
	sink := &exchanges{}
	h, res := emptyCompletionRun(t, sink,
		calls(call("c1", "x.get", `{"key":"ana"}`)),
		reply{}, reply{},
		reply{text: "Ana has 2 hp."},
	)
	assert.Equal(t, domain.ExitCompleted, res.Exit)
	assert.Equal(t, "Ana has 2 hp.", res.Reply)
	assert.Len(t, sink.got, 4, "the tool call, the two empty completions and the reply are each an exchange")
	reqs := h.gw.requests()
	require.Len(t, reqs, 4)
	assert.Equal(t, len(reqs[1].Items), len(reqs[2].Items), "a re-ask adds no message")
	assert.Equal(t, len(reqs[1].Items), len(reqs[3].Items))
	assert.Empty(t, h.allEvents(res, domain.LedgerEventGuardrailCycle))
	assert.Len(t, audits(t, res, "loop.empty_completion"), 2)
}

// Past the bound the turn fails, unavailable.model_empty and retryable, so
// the runtime tries it again with its messages still pending: three calls
// after the tool call's, never a completed turn with no reply.
func TestAnEmptyCompletionPastTheBoundFailsTheTurnUnavailableModelEmpty(t *testing.T) {
	sink := &exchanges{}
	h, _ := countedHarness(t, func(c *loop.Config) { c.Exchanges = sink })
	h.gw.plan = []reply{
		calls(call("c1", "x.get", `{"key":"ana"}`)),
		{}, {}, {},
		{text: "never reached"},
	}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"Ana takes 5 damage"}`)}))
	req.ToolSelectors = []string{"x.*"}
	_, err := h.engine.Run(context.Background(), req)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeModelEmpty), "got %v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.Len(t, sink.got, 4)
	assert.Len(t, h.gw.requests(), 4, "the tool call's and three empty completions")
}

// A completion the output limit cut before any text or call (a reasoning
// model's thinking spent the whole budget: the soak of 2026-11-23, a lookup's
// maxTokens of 120 at reasoning low, `finish: length` and a thinking block
// only) is an empty completion too: asked again, and the next answer is the
// reply. Before, it was taken for the turn's reply, empty: a child completed
// with no report and its parent waited until its idle sweep.
func TestALengthCutWithOnlyThinkingIsAskedAgain(t *testing.T) {
	sink := &exchanges{}
	h, res := emptyCompletionRun(t, sink,
		reply{finish: model.FinishLength, reasoning: true},
		reply{text: "Refunds over $100 need staff approval."},
	)
	assert.Equal(t, domain.ExitCompleted, res.Exit)
	assert.Equal(t, "Refunds over $100 need staff approval.", res.Reply)
	reqs := h.gw.requests()
	require.Len(t, reqs, 2, "the cut completion, then the re-ask")
	require.Len(t, reqs[1].Items, len(reqs[0].Items)+1, "a re-ask adds no message, only the cut response's thinking, as journaled")
	assert.Equal(t, domain.ItemReasoning, reqs[1].Items[len(reqs[1].Items)-1].Kind(), "which a provider that refuses it leaves out (anthropic)")
	got := audits(t, res, "loop.empty_completion")
	require.Len(t, got, 1)
	assert.Equal(t, "length", got[0]["cause"], "the audit names why it was empty")
}

// Past the bound a run of length cuts fails the turn as a run of plain
// empties does, unavailable.model_empty and retryable, its error naming the
// cut: never a completed turn with no reply.
func TestLengthCutsPastTheBoundFailTheTurnNamingTheCut(t *testing.T) {
	sink := &exchanges{}
	h, _ := countedHarness(t, func(c *loop.Config) { c.Exchanges = sink })
	cut := reply{finish: model.FinishLength, reasoning: true}
	h.gw.plan = []reply{cut, cut, cut, {text: "never reached"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"a refund of $140, please"}`)}))
	_, err := h.engine.Run(context.Background(), req)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeModelEmpty), "got %v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.Contains(t, err.Error(), "output limit", "the error says why: the person reads it on the crash")
	assert.Len(t, h.gw.requests(), 3)
}

// A length cut with no thinking either (an empty completion the limit cut,
// the case b6b5ed5c left standing) is asked again the same way.
func TestALengthCutWithNothingIsAskedAgain(t *testing.T) {
	sink := &exchanges{}
	h, res := emptyCompletionRun(t, sink,
		calls(call("c1", "x.get", `{"key":"ana"}`)),
		reply{finish: model.FinishLength},
		reply{text: "Ana has 2 hp."},
	)
	assert.Equal(t, "Ana has 2 hp.", res.Reply)
	assert.Len(t, h.gw.requests(), 3)
}

// A length cut that wrote some text is delivered as the reply, as before
// (a truncated answer is still an answer), and says it was cut: an audit
// with the finish, so the cut is visible on the step.
func TestALengthCutWithTextIsTheReplyAndSaysItWasCut(t *testing.T) {
	sink := &exchanges{}
	h, res := emptyCompletionRun(t, sink,
		reply{text: "Refunds over $100 need staff", finish: model.FinishLength},
		reply{text: "never reached"},
	)
	assert.Equal(t, domain.ExitCompleted, res.Exit)
	assert.Equal(t, "Refunds over $100 need staff", res.Reply)
	assert.Len(t, h.gw.requests(), 1, "not asked again")
	got := audits(t, res, "reply.cut")
	require.Len(t, got, 1)
	assert.Equal(t, "length", got[0]["finish"])
}
