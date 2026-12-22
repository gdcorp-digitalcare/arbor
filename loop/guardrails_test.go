package loop_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/tools"
)

// guarded is a harness whose session pinned g for the agent's definition
// name (front) and the given tool signatures; echoes counts echo's runs.
func guarded(t *testing.T, g domain.GuardrailsConfig, pins map[string]string, mod ...func(*loop.Config)) (*harness, *int) {
	t.Helper()
	echoes := 0
	var mu sync.Mutex
	counter := tools.Static{{Name: "x.count", Description: "counts", Parameters: json.RawMessage(`{"type":"object"}`),
		Annotations: domain.ToolAnnotations{ReadOnly: true},
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			mu.Lock()
			echoes++
			mu.Unlock()
			return json.RawMessage(`{"n":1}`), nil
		}}}
	h := newHarness(t, append([]func(*loop.Config){func(c *loop.Config) { c.Sources = []loop.ToolSource{counter} }}, mod...)...)
	raw, err := json.Marshal(domain.SessionParams{Guardrails: map[string]domain.GuardrailsConfig{"front": g}, Tools: pins})
	require.NoError(t, err)
	h.ses.Params = raw
	return h, &echoes
}

func (h *harness) guardedRun(plan ...reply) domain.LoopResult {
	h.gw.plan = plan
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)}))
	req.ToolSelectors = []string{"x.*"}
	return h.run(req)
}

// audits are the result's audit entries of event, decoded.
func audits(t *testing.T, res domain.LoopResult, event string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, raw := range res.Audit {
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		if m["event"] == event {
			out = append(out, m)
		}
	}
	return out
}

func TestGuardrailActions(t *testing.T) {
	rule := func(action string) domain.GuardrailsConfig {
		return domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "x.*", Action: action, Reason: "not today"}}}
	}

	t.Run("allow runs it and records nothing", func(t *testing.T) {
		h, n := guarded(t, rule(domain.GuardAllow), nil)
		res := h.guardedRun(reply{calls: []domain.Item{call("c1", "x.count", `{}`)}}, reply{text: "ok"})
		assert.Equal(t, 1, *n)
		assert.Empty(t, audits(t, res, "guardrail.warn"))
		assert.Empty(t, audits(t, res, "guardrail.block"))
	})

	t.Run("warn runs it and puts it on the record", func(t *testing.T) {
		h, n := guarded(t, rule(domain.GuardWarn), nil)
		res := h.guardedRun(reply{calls: []domain.Item{call("c1", "x.count", `{}`)}}, reply{text: "ok"})
		assert.Equal(t, 1, *n)
		assert.JSONEq(t, `{"n":1}`, h.resultOf("c1"))
		w := audits(t, res, "guardrail.warn")
		require.Len(t, w, 1)
		assert.Equal(t, map[string]any{"event": "guardrail.warn", "tool": "x.count", "call_id": "c1", "rule": "x.*", "reason": "not today"}, w[0])
	})

	t.Run("block does not run it; the model hears why", func(t *testing.T) {
		h, n := guarded(t, rule(domain.GuardBlock), nil)
		res := h.guardedRun(reply{calls: []domain.Item{call("c1", "x.count", `{}`)}}, reply{text: "ok"})
		assert.Equal(t, 0, *n)
		assert.JSONEq(t, `{"error":"blocked by policy: not today"}`, h.resultOf("c1"))
		b := audits(t, res, "guardrail.block")
		require.Len(t, b, 1)
		assert.Equal(t, "x.*", b[0]["rule"])
		assert.Equal(t, "block", b[0]["action"])
		assert.Equal(t, "ok", res.Reply, "the turn goes on")
	})

	t.Run("halt blocks it and ends the turn", func(t *testing.T) {
		h, n := guarded(t, rule(domain.GuardHalt), nil)
		res := h.guardedRun(reply{calls: []domain.Item{call("c1", "echo", `{"text":"a"}`), call("c2", "x.count", `{}`), call("c3", "echo", `{"text":"b"}`)}}, reply{text: "never"})
		assert.Equal(t, 0, *n)
		assert.Equal(t, domain.ExitGuardrailHalt, res.Exit)
		assert.Empty(t, res.Reply)
		assert.Len(t, h.gw.requests(), 1, "the model is not asked again")
		assert.JSONEq(t, `{"text":"a"}`, h.resultOf("c1"), "a call before the halt ran")
		assert.JSONEq(t, `{"error":"blocked by policy: not today"}`, h.resultOf("c2"))
		assert.Contains(t, h.resultOf("c3"), "the turn was halted", "every call after it is refused")
		var errs []string
		for _, o := range domain.SentOutbox(res.Send) {
			if o.Kind == "error" {
				errs = append(errs, string(o.Payload))
			}
		}
		require.Len(t, errs, 1)
		assert.JSONEq(t, `{"reason":"halted by policy: not today","code":"guardrail_halt"}`, errs[0])
		assert.Equal(t, "halt", audits(t, res, "guardrail.block")[0]["action"])
	})

	t.Run("the first matching rule decides", func(t *testing.T) {
		h, n := guarded(t, domain.GuardrailsConfig{Rules: []domain.GuardrailRule{
			{Match: "x.count", Action: domain.GuardAllow}, {Match: "x.*", Action: domain.GuardBlock},
		}}, nil)
		h.guardedRun(reply{calls: []domain.Item{call("c1", "x.count", `{}`)}}, reply{text: "ok"})
		assert.Equal(t, 1, *n)
	})

	t.Run("a rule without a reason still gives one", func(t *testing.T) {
		h, _ := guarded(t, domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "echo", Action: domain.GuardBlock}}}, nil)
		h.guardedRun(reply{calls: []domain.Item{call("c1", "echo", `{"text":"a"}`)}}, reply{text: "ok"})
		assert.JSONEq(t, `{"error":"blocked by policy: echo is not allowed here"}`, h.resultOf("c1"))
	})
}

// A per-turn cap counts calls per tool, across responses; "*" bounds the
// rest. A new turn starts over.
func TestGuardrailPerTurnCaps(t *testing.T) {
	h, n := guarded(t, domain.GuardrailsConfig{PerTurnCap: map[string]int{"x.count": 2, "*": 1}}, nil)
	res := h.guardedRun(
		reply{calls: []domain.Item{call("c1", "x.count", `{"a":1}`), call("c2", "x.count", `{"a":2}`)}},
		reply{calls: []domain.Item{call("c3", "x.count", `{"a":3}`), call("c4", "echo", `{"text":"1"}`), call("c5", "echo", `{"text":"2"}`)}},
		reply{text: "ok"})
	assert.Equal(t, 2, *n)
	assert.Contains(t, h.resultOf("c3"), "blocked by policy: x.count may be called at most 2 times per turn")
	assert.JSONEq(t, `{"text":"1"}`, h.resultOf("c4"))
	assert.Contains(t, h.resultOf("c5"), "echo may be called at most 1 times per turn")
	rules := []any{}
	for _, b := range audits(t, res, "guardrail.block") {
		rules = append(rules, b["rule"])
	}
	assert.Equal(t, []any{"per_turn_cap", "per_turn_cap"}, rules)

	h.checkpoints = nil
	h.guardedRun(reply{calls: []domain.Item{call("d1", "x.count", `{}`)}}, reply{text: "ok"})
	assert.Equal(t, 3, *n, "the next turn has its own count")
}

// max_repeat_calls blocks identical calls (name and arguments, spacing
// aside) past the bound, successful ones included; other arguments run.
func TestGuardrailRepeatDetection(t *testing.T) {
	h, n := guarded(t, domain.GuardrailsConfig{MaxRepeatCalls: 2}, nil)
	res := h.guardedRun(
		reply{calls: []domain.Item{call("c1", "x.count", `{"q":"a"}`), call("c2", "x.count", `{ "q" : "a" }`)}},
		reply{calls: []domain.Item{call("c3", "x.count", `{"q":"a"}`), call("c4", "x.count", `{"q":"b"}`)}},
		reply{text: "ok"})
	assert.Equal(t, 3, *n)
	assert.Contains(t, h.resultOf("c3"), "x.count was already called 2 times with these arguments this turn")
	assert.JSONEq(t, `{"n":1}`, h.resultOf("c4"))
	require.Len(t, audits(t, res, "guardrail.block"), 1)
	assert.Equal(t, "max_repeat_calls", audits(t, res, "guardrail.block")[0]["rule"])
}

// pin_signatures: a registry tool whose schema hash differs from the one
// the session pinned is still offered, but every call is blocked; without
// pin_signatures the pin is not enforced, and an unchanged tool runs.
func TestGuardrailSignatureMismatch(t *testing.T) {
	current := domain.SchemaHash(json.RawMessage(`{"type":"object"}`))

	h, n := guarded(t, domain.GuardrailsConfig{PinSignatures: true}, map[string]string{"x.count": "0123456789abcdef"})
	res := h.guardedRun(reply{calls: []domain.Item{call("c1", "x.count", `{}`)}}, reply{text: "ok"})
	assert.Equal(t, 0, *n)
	assert.Contains(t, h.toolNames(0), "x.count", "still offered")
	assert.JSONEq(t, `{"error":"blocked by policy: `+loop.SignatureChanged+`"}`, h.resultOf("c1"))
	assert.Equal(t, "pin_signatures", audits(t, res, "guardrail.block")[0]["rule"])

	h, n = guarded(t, domain.GuardrailsConfig{PinSignatures: true}, map[string]string{"x.count": current})
	h.guardedRun(reply{calls: []domain.Item{call("c1", "x.count", `{}`)}}, reply{text: "ok"})
	assert.Equal(t, 1, *n, "unchanged")

	h, n = guarded(t, domain.GuardrailsConfig{}, map[string]string{"x.count": "0123456789abcdef"})
	h.guardedRun(reply{calls: []domain.Item{call("c1", "x.count", `{}`)}}, reply{text: "ok"})
	assert.Equal(t, 1, *n, "pin_signatures off")
}

// Another agent's policy is not this one's.
func TestGuardrailsArePerDefinitionName(t *testing.T) {
	h, n := guarded(t, domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "*", Action: domain.GuardBlock}}}, nil)
	h.agent.DefinitionURN = "care:researcher:1"
	h.guardedRun(reply{calls: []domain.Item{call("c1", "x.count", `{}`)}}, reply{text: "ok"})
	assert.Equal(t, 1, *n)
	assert.False(t, strings.Contains(h.resultOf("c1"), "blocked"))
}

// A guardrail rule with action "approve" makes a tool wait for an operator
// exactly as the needs_approval annotation does (§7.3c): the call is not
// run, the approval record names it, and no block is recorded.
func TestAnApproveRulePausesLikeTheAnnotation(t *testing.T) {
	h, echoes := guarded(t, domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "x.count", Action: domain.GuardApprove, Reason: "operators sign off on counts"}}}, nil)
	res := h.guardedRun(reply{calls: []domain.Item{call("c1", "x.count", `{}`)}}, reply{text: "done"})
	assert.Equal(t, 0, *echoes, "the tool did not run")
	ap, ok := domain.ApprovalOf(res.State)
	require.True(t, ok, "an approval is pending")
	assert.Equal(t, "c1", ap.CallID)
	assert.Equal(t, "x.count", ap.Tool)
	assert.Len(t, h.gw.requests(), 1, "the model is not asked again until the answer")
	assert.Empty(t, eventsOf(res, h, domain.LedgerEventGuardrailBlock), "approve is not a block")
	require.Len(t, outboxOf(res, domain.OutboxCallWaiting), 1)
}

// The guardrail's and the budget's notices land in the step where they
// happened (defect pass P3): the script host promoted them from the loop's
// audit, so they committed with the turn's final step. Each is the loop's
// note (and emitted) on the checkpoint that journals the call's result,
// as D3 placed context_compacted.
func TestAGuardrailNoticeLandsInItsCallsStep(t *testing.T) {
	stepOf := func(t *testing.T, h *harness, callID string) checkpoint {
		t.Helper()
		for _, c := range h.checkpoints {
			var items []domain.Item
			require.NoError(t, json.Unmarshal(c.entries, &items))
			for _, it := range items {
				if it.Kind() == domain.ItemFunctionCallResult && it.CallID == callID {
					return c
				}
			}
		}
		t.Fatalf("no checkpoint journals %s's result", callID)
		return checkpoint{}
	}
	for action, kind := range map[string]string{domain.GuardWarn: domain.LedgerEventGuardrailWarn, domain.GuardBlock: domain.LedgerEventGuardrailBlock} {
		t.Run(action, func(t *testing.T) {
			h, _ := guarded(t, domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "x.*", Action: action, Reason: "not today"}}}, nil)
			res := h.guardedRun(reply{calls: []domain.Item{call("c1", "x.count", `{}`)}}, reply{text: "ok"})
			at := stepOf(t, h, "c1")
			got := noted(at.notes, kind)
			require.Len(t, got, 1, "the notice rides the call's own step")
			var p map[string]any
			require.NoError(t, json.Unmarshal(got[0].Payload, &p))
			assert.Equal(t, "c1", p["call_id"])
			assert.Equal(t, "x.count", p["tool"])
			assert.Len(t, h.allNoted(res, kind), 1, "once")
			assert.Empty(t, noted(res.Notes, kind), "not with the final step")
		})
	}
}
