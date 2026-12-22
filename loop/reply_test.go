package loop_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
)

// A typed final reply (domain.ReplyDecl): every call asks for the schema,
// nothing streams, and the final reply is read as JSON and held to the
// schema; one that breaks it is asked again, as often as the declaration's
// retries allow, with a note naming every problem; past them the turn
// fails with model.invalid_reply.

const deskSchema = `{"type":"object","properties":{"category":{"enum":["billing","bug","other"]},"urgency":{"type":"integer","minimum":1,"maximum":3}},"required":["category","urgency"]}`

func typedReq(h *harness, tc domain.Activation, retries int) domain.LoopRequest {
	req := h.request(tc)
	req.Reply = &domain.ReplyDecl{Schema: json.RawMessage(deskSchema), Retries: &retries}
	return req
}

func (h *harness) typedRun(retries int, plan ...reply) (domain.LoopResult, error) {
	h.t.Helper()
	h.gw.plan = plan
	return h.engine.Run(context.Background(), typedReq(h, h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"my card was charged twice"}`)}), retries))
}

func audited(res domain.LoopResult, event string) []map[string]any {
	var out []map[string]any
	for _, raw := range res.Audit {
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil && m["event"] == event {
			out = append(out, m)
		}
	}
	return out
}

// Every call of a typed agent's turn asks for the schema, and none
// streams: a fragment of JSON is no use to a client, and a reply that
// fails the check would have to be retracted.
func TestTypedReplyAsksForTheSchemaAndDoesNotStream(t *testing.T) {
	h := newHarness(t)
	res, err := h.typedRun(2, reply{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}, deltas: []string{"looking"}},
		reply{deltas: []string{`{"category":`, `"billing","urgency":2}`}})
	require.NoError(t, err)
	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	for _, r := range reqs {
		assert.Equal(t, model.FormatSchema, r.Format)
		require.NotNil(t, r.Schema)
		assert.JSONEq(t, deskSchema, string(r.Schema.Schema))
		assert.Equal(t, "front", r.Schema.Name, "named for the definition")
		assert.False(t, r.Stream)
	}
	assert.Empty(t, h.deltas, "no delta reaches the client")
	assert.False(t, res.Streamed)
	assert.Equal(t, `{"category":"billing","urgency":2}`, res.Reply)
	assert.JSONEq(t, `{"category":"billing","urgency":2}`, string(res.ReplyValue))
	assert.Equal(t, domain.ExitCompleted, res.Exit)
}

// A reply is the whole text, or failing that the one fenced block, or the
// outermost object in it; Reply is the JSON as extracted, the journal
// keeps what the model wrote.
func TestTypedReplyIsExtracted(t *testing.T) {
	for text, want := range map[string]string{
		`  {"category":"bug","urgency":1}  `:                                          `{"category":"bug","urgency":1}`,
		"Here it is:\n```json\n{\"category\":\"bug\",\"urgency\":1}\n```\n":           `{"category":"bug","urgency":1}`,
		"```\n{\"category\":\"bug\",\"urgency\":1}\n```":                              `{"category":"bug","urgency":1}`,
		`Sure. {"category":"bug","urgency":1} Let me know if you need more.`:          `{"category":"bug","urgency":1}`,
		`{"category":"other","urgency":3,"note":{"nested":"{not the end}"}} trailing`: `{"category":"other","urgency":3,"note":{"nested":"{not the end}"}}`,
	} {
		h := newHarness(t)
		res, err := h.typedRun(0, reply{text: text})
		require.NoError(t, err, text)
		assert.Equal(t, want, res.Reply, text)
		assert.JSONEq(t, want, string(res.ReplyValue))
		var items []domain.Item
		require.NoError(t, json.Unmarshal(h.checkpoints[len(h.checkpoints)-1].entries, &items))
		assert.Equal(t, text, items[len(items)-1].Text(), "the journal keeps what the model wrote")
	}
}

// A reply that breaks the schema costs one retry: it stays journaled, the
// next call's window carries a note naming every problem (and never the
// value), and the model is asked again. Each is audited.
func TestABadReplyIsAskedAgainWithTheProblems(t *testing.T) {
	h := newHarness(t)
	res, err := h.typedRun(2, reply{text: `{"category":"refund","urgency":9,"secret":"s3cr3t-value"}`}, reply{text: `{"category":"billing","urgency":2}`})
	require.NoError(t, err)
	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	assert.False(t, hasSystem(reqs[0], loop.ReplyInvalidNote))
	var note string
	for _, s := range systemTexts(reqs[1].Items) {
		if strings.HasPrefix(s, loop.ReplyInvalidNote) {
			note = s
		}
	}
	require.NotEmpty(t, note, "the second call carries the note")
	assert.Contains(t, note, "category must be one of")
	assert.Contains(t, note, "urgency must be at most 3")
	assert.NotContains(t, note, "refund", "the note never repeats the value")
	assert.NotContains(t, note, "s3cr3t-value")
	assert.JSONEq(t, `{"category":"billing","urgency":2}`, string(res.ReplyValue))
	assert.Equal(t, 2, res.Calls)
	inv := audited(res, "reply.invalid")
	require.Len(t, inv, 1)
	assert.Equal(t, float64(1), inv[0]["attempt"])
	assert.Equal(t, float64(2), inv[0]["problems"])
	var journaled []string
	for _, c := range h.checkpoints {
		var items []domain.Item
		require.NoError(t, json.Unmarshal(c.entries, &items))
		for _, it := range items {
			if it.Kind() == domain.ItemMessage && it.Role == domain.RoleAssistant {
				journaled = append(journaled, it.Text())
			}
		}
	}
	assert.Equal(t, []string{`{"category":"refund","urgency":9,"secret":"s3cr3t-value"}`, `{"category":"billing","urgency":2}`}, journaled, "both stay journaled as they came")
}

// Past its retries the turn fails, not retryable, with every problem named
// and no reply.
func TestOutOfRetriesFailsTheTurn(t *testing.T) {
	h := newHarness(t)
	bad := reply{text: `not json at all`}
	_, err := h.typedRun(2, bad, bad, bad, reply{text: `{"category":"bug","urgency":1}`})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidReply), "%v", err)
	assert.False(t, domain.IsRetryable(err))
	assert.Len(t, h.gw.requests(), 3, "one call and two retries")
	assert.Contains(t, err.Error(), "one JSON object")
}

// retries 0: the first reply that breaks the schema fails the turn.
func TestNoRetries(t *testing.T) {
	h := newHarness(t)
	_, err := h.typedRun(0, reply{text: `{"category":"bug"}`}, reply{text: `{"category":"bug","urgency":1}`})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidReply))
	assert.Len(t, h.gw.requests(), 1)
	assert.Contains(t, err.Error(), "urgency is required")
}

// A reply that passes is never screened as a leaked tool call: an object
// that looks like one is the agent's answer when the schema says so. A
// reply that is not JSON is screened first, so a leaked call gets the
// guard's own retry, not one of the declaration's.
func TestAPassingReplyIsNotScreenedAndALeakedCallIsTheGuards(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: `{"name":"echo","arguments":{"text":"x"}}`}}
	retries := 0
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Reply = &domain.ReplyDecl{Schema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"arguments":{"type":"object"}},"required":["name"]}`), Retries: &retries}
	res, err := h.engine.Run(context.Background(), req)
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"echo","arguments":{"text":"x"}}`, string(res.ReplyValue))

	h = newHarness(t)
	res, err = h.typedRun(0, reply{text: `<tool_call>{"name":"echo","arguments":{"text":"x"}}</tool_call>`}, reply{text: `{"category":"bug","urgency":1}`})
	require.NoError(t, err, "the leak's retry is not the reply's")
	require.Len(t, h.gw.requests(), 2)
	assert.True(t, hasSystem(h.gw.requests()[1], loop.LeakedCallNote))
	assert.JSONEq(t, `{"category":"bug","urgency":1}`, string(res.ReplyValue))
}

// The closing call (the step budget spent) is held to the schema too, and
// its retries come from the same budget; past them the turn fails.
func TestTheClosingCallIsHeldToTheSchema(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.MaxCalls = 1 })
	echo := reply{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}
	res, err := h.typedRun(1, echo, reply{text: "I did some of it."}, reply{text: `{"category":"other","urgency":3}`})
	require.NoError(t, err)
	reqs := h.gw.requests()
	require.Len(t, reqs, 3)
	assert.True(t, hasSystem(reqs[2], loop.MaxStepsDirective), "the retry is a closing call still")
	assert.Equal(t, model.ToolChoiceNone, reqs[2].ToolChoice)
	assert.True(t, hasSystem(reqs[2], loop.ReplyInvalidNote))
	assert.Equal(t, domain.ExitMaxSteps, res.Exit)
	assert.JSONEq(t, `{"category":"other","urgency":3}`, string(res.ReplyValue))

	h = newHarness(t, func(c *loop.Config) { c.MaxCalls = 1 })
	_, err = h.typedRun(1, echo, reply{text: "no"}, reply{text: "still no"}, reply{text: `{"category":"other","urgency":3}`})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidReply))
	assert.Len(t, h.gw.requests(), 3)
}

// The exhausted budget's one call is held to the schema, and a reply that
// breaks it may still be asked again within the retries.
func TestTheExhaustedCallIsHeldToTheSchema(t *testing.T) {
	h := exhaustedHarness(t, 1000, 1000, "")
	res, err := h.typedRun(1, reply{text: `{"category":"bug"}`}, reply{text: `{"category":"bug","urgency":2}`})
	require.NoError(t, err)
	reqs := h.gw.requests()
	require.Len(t, reqs, 2, "the retry is allowed past the one call")
	assert.True(t, hasSystem(reqs[1], loop.ExhaustedDirective))
	assert.JSONEq(t, `{"category":"bug","urgency":2}`, string(res.ReplyValue))

	h = exhaustedHarness(t, 1000, 1000, "")
	_, err = h.typedRun(1, reply{text: `{}`}, reply{text: `{}`}, reply{text: `{"category":"bug","urgency":2}`})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidReply))
	assert.Len(t, h.gw.requests(), 2)
}

// A turn resumed after its reply was journaled re-emits it with its value,
// without a model call; a journaled reply that breaks the schema is asked
// again, with the note.
func TestAResumedTypedReply(t *testing.T) {
	h := newHarness(t)
	tc := h.crashed(`[{"type":"message","role":"user","content":"hi"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"{\"category\":\"bug\",\"urgency\":1}"}]}]`)
	h.gw.plan = []reply{{text: "never asked"}}
	res, err := h.engine.Run(context.Background(), typedReq(h, tc, 1))
	require.NoError(t, err)
	assert.Empty(t, h.gw.requests())
	assert.JSONEq(t, `{"category":"bug","urgency":1}`, string(res.ReplyValue))

	h = newHarness(t)
	tc = h.crashed(`[{"type":"message","role":"user","content":"hi"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"it is a bug"}]}]`)
	h.gw.plan = []reply{{text: `{"category":"bug","urgency":1}`}}
	res, err = h.engine.Run(context.Background(), typedReq(h, tc, 1))
	require.NoError(t, err)
	require.Len(t, h.gw.requests(), 1)
	assert.True(t, hasSystem(h.gw.requests()[0], loop.ReplyInvalidNote))
	assert.JSONEq(t, `{"category":"bug","urgency":1}`, string(res.ReplyValue))
}

// Text beside tool calls is an interim reply: never checked.
func TestInterimTextIsNotChecked(t *testing.T) {
	h := newHarness(t)
	res, err := h.typedRun(0, reply{text: "Let me look.", calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, reply{text: `{"category":"bug","urgency":1}`})
	require.NoError(t, err)
	assert.Empty(t, audited(res, "reply.invalid"))
	assert.JSONEq(t, `{"category":"bug","urgency":1}`, string(res.ReplyValue))
}

// An untyped agent is as it was: text, streamed, no schema asked for.
func TestAnUntypedAgentIsUnchanged(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{deltas: []string{"Hel", "lo"}}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Equal(t, "Hello", res.Reply)
	assert.Nil(t, res.ReplyValue)
	assert.Empty(t, h.gw.requests()[0].Format)
	assert.Nil(t, h.gw.requests()[0].Schema)
	assert.True(t, h.gw.requests()[0].Stream)
}

// A reply the check refuses is on the ledger (defect pass P4): a
// reply_invalid note in the step of the model call it refused (the one
// that journals the reply), carrying the attempt and each problem as the
// note the model was given; a reply that passes has none.
func TestARefusedReplyIsALedgerNoteInItsStep(t *testing.T) {
	h := newHarness(t)
	_, err := h.typedRun(2, reply{text: `{"category":"refund","urgency":9}`}, reply{text: `{"category":"billing","urgency":2}`})
	require.NoError(t, err)
	var withNote []string
	for _, c := range h.checkpoints {
		var items []domain.Item
		require.NoError(t, json.Unmarshal(c.entries, &items))
		for _, n := range noted(c.notes, domain.LedgerEventReplyInvalid) {
			for _, it := range items {
				if it.Kind() == domain.ItemMessage && it.Role == domain.RoleAssistant {
					withNote = append(withNote, it.Text())
				}
			}
			var p struct {
				AgentID  string   `json:"agent_id"`
				Attempt  int      `json:"attempt"`
				Problems []string `json:"problems"`
			}
			require.NoError(t, json.Unmarshal(n.Payload, &p))
			assert.Equal(t, "a1", p.AgentID)
			assert.Equal(t, 1, p.Attempt)
			require.Len(t, p.Problems, 2)
			assert.Contains(t, strings.Join(p.Problems, "\n"), "category must be one of")
			assert.Contains(t, strings.Join(p.Problems, "\n"), "urgency must be at most 3")
		}
	}
	assert.Equal(t, []string{`{"category":"refund","urgency":9}`}, withNote, "one note, on the refused reply's own step")

	// past the retries, each refusal is noted; the park carries invalid_reply
	h = newHarness(t)
	bad := reply{text: `not json at all`}
	_, err = h.typedRun(1, bad, bad)
	require.Error(t, err)
	var attempts []float64
	for _, c := range h.checkpoints {
		for _, n := range noted(c.notes, domain.LedgerEventReplyInvalid) {
			var p map[string]any
			require.NoError(t, json.Unmarshal(n.Payload, &p))
			attempts = append(attempts, p["attempt"].(float64))
		}
	}
	assert.Equal(t, []float64{1, 2}, attempts)
}
