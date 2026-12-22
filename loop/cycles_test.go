package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
)

// Found by the first live artifact run on an open-weights model
// (2026-10-04): one turn made 25 model calls, applied the same damage
// patch over and over, and ended at max_steps with no reply to the user.
// The guards: identical-result stubs, cycle detection (a note, then tools
// off), and a wrap-up reply when the step budget runs out.

// counted are registry tools that count their runs: x.get (read-only and
// idempotent), x.set (mutating; its result is its arguments' v), x.now
// (read-only, not idempotent: a clock).
type counted struct {
	mu   sync.Mutex
	runs map[string]int
	args map[string][]string
}

func (c *counted) run(name string, args json.RawMessage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runs[name]++
	c.args[name] = append(c.args[name], string(args))
}

func (c *counted) n(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.runs[name]
}

func (c *counted) Tools(context.Context, domain.Agent, []string) ([]domain.LoopTool, error) {
	obj := json.RawMessage(`{"type":"object","properties":{"v":{"type":"integer"},"key":{"type":"string"},"patch":{"type":"object"}}}`)
	return []domain.LoopTool{
		{Name: "x.get", Parameters: obj, Annotations: domain.ToolAnnotations{ReadOnly: true, Idempotent: true},
			Call: func(_ context.Context, _ domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				c.run("x.get", args)
				return json.RawMessage(`{"hp":2}`), nil
			}},
		{Name: "x.set", Parameters: obj,
			Call: func(_ context.Context, _ domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				c.run("x.set", args)
				var in struct {
					V int `json:"v"`
				}
				_ = json.Unmarshal(args, &in)
				return json.RawMessage(fmt.Sprintf(`{"v":%d}`, in.V)), nil
			}},
		{Name: "x.now", Parameters: obj, Annotations: domain.ToolAnnotations{ReadOnly: true},
			Call: func(_ context.Context, _ domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				c.run("x.now", args)
				return json.RawMessage(`{"now":"noon"}`), nil
			}},
	}, nil
}

func countedHarness(t *testing.T, mod ...func(*loop.Config)) (*harness, *counted) {
	t.Helper()
	c := &counted{runs: map[string]int{}, args: map[string][]string{}}
	h := newHarness(t, append([]func(*loop.Config){func(cfg *loop.Config) { cfg.Sources = []loop.ToolSource{c} }}, mod...)...)
	return h, c
}

func (h *harness) countedRun(plan ...reply) domain.LoopResult {
	h.gw.plan = plan
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"Ana takes 5 damage"}`)}))
	req.ToolSelectors = []string{"x.*"}
	return h.run(req)
}

// allEvents are the run's ledger events: those its checkpoints committed
// and those the result carries for the final step.
func (h *harness) allEvents(res domain.LoopResult, kind string) []map[string]any {
	h.t.Helper()
	var out []map[string]any
	for _, e := range append(append(h.events(""), domain.SentEvents(res.Send)...), notedFacts(res.Notes)...) {
		if e.Kind != kind {
			continue
		}
		var m map[string]any
		require.NoError(h.t, json.Unmarshal(e.Payload, &m))
		out = append(out, m)
	}
	return out
}

func calls(cs ...domain.Item) reply { return reply{calls: cs} }

// A read-only, idempotent call identical to an earlier one of the turn,
// with nothing changed in between, does not run again: the model reads a
// stub naming the earlier call, with its result.
func TestIdenticalIdempotentCallIsStubbed(t *testing.T) {
	h, c := countedHarness(t)
	res := h.countedRun(
		calls(call("c1", "x.get", `{"key":"ana"}`)),
		calls(call("c2", "x.get", `{ "key" : "ana" }`)), // the same arguments, spaced otherwise
		reply{text: "Ana has 2 hp."},
	)
	assert.Equal(t, "Ana has 2 hp.", res.Reply)
	assert.Equal(t, 1, c.n("x.get"), "the second call did not run")
	assert.JSONEq(t, `{"note":"identical to call c1 earlier in this turn; its result has not changed","result":{"hp":2}}`, h.resultOf("c2"))
	require.Len(t, audits(t, res, "guardrail.stub"), 1)
}

// A mutation in between: the read runs again (its result may have
// changed). A mutating call with different arguments always runs.
func TestReadAfterAChangeRunsAgain(t *testing.T) {
	h, c := countedHarness(t)
	h.countedRun(
		calls(call("c1", "x.get", `{}`)),
		calls(call("c2", "x.set", `{"v":1}`)),
		calls(call("c3", "x.get", `{}`)),
		calls(call("c4", "x.set", `{"v":2}`)),
		calls(call("c5", "x.set", `{"v":1}`)),
		reply{text: "done"},
	)
	assert.Equal(t, 2, c.n("x.get"))
	assert.Equal(t, 3, c.n("x.set"), "different arguments are never stubbed; nor is the first repeat of a mutating call")
}

// A mutating call repeated with the same arguments runs until it has given
// the same result twice in a row; the third is stubbed. A read-only tool
// that is not idempotent (a clock) likewise.
func TestRepeatedCallWithTheSameResultIsStubbed(t *testing.T) {
	h, c := countedHarness(t)
	h.countedRun(
		calls(call("c1", "x.set", `{"v":2}`)),
		calls(call("c2", "x.set", `{"v":2}`)),
		calls(call("c3", "x.set", `{"v":2}`)),
		calls(call("n1", "x.now", `{}`)),
		calls(call("n2", "x.now", `{}`)),
		calls(call("n3", "x.now", `{}`)),
		reply{text: "done"},
	)
	assert.Equal(t, 2, c.n("x.set"))
	assert.Contains(t, h.resultOf("c3"), "identical to call c2 earlier in this turn")
	assert.Equal(t, 2, c.n("x.now"))
}

// looper is a model that never stops calling tools while it may: every
// request offering tools gets next(); a request with tool_choice none gets
// a text reply.
type looper struct {
	mu   sync.Mutex
	n    int
	next func(n int) []domain.Item
	text string
	err  error // the tools-off call fails with it
	seen []model.Request
}

func (l *looper) Generate(_ context.Context, policy domain.ModelPolicy, req model.Request) iter.Seq2[model.Event, error] {
	return func(yield func(model.Event, error) bool) {
		l.mu.Lock()
		l.seen = append(l.seen, req)
		l.n++
		n := l.n
		l.mu.Unlock()
		resp := &model.Response{ID: "r", Model: policy.Candidates[0].Model, Served: domain.Served{Provider: "chat", Model: policy.Candidates[0].Model}, Finish: model.FinishStop, Attempts: 1}
		if req.ToolChoice == model.ToolChoiceNone {
			if l.err != nil {
				yield(model.Event{}, l.err)
				return
			}
			if l.text != "" {
				resp.Output = append(resp.Output, domain.AssistantText(l.text))
			}
			if l.next != nil && l.text == "" {
				resp.Output = append(resp.Output, l.next(n)...) // ignores tool_choice
			}
		} else {
			resp.Output = append(resp.Output, l.next(n)...)
		}
		yield(model.Event{Type: model.EventDone, Response: resp}, nil)
	}
}

func (l *looper) requests() []model.Request {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]model.Request(nil), l.seen...)
}

func hasSystem(req model.Request, text string) bool {
	for _, s := range systemTexts(req.Items) {
		if strings.Contains(s, text) {
			return true
		}
	}
	return false
}

// The live run's shape: a model that reads and re-applies the same patch
// forever. The repeats are stubbed; three repetitions of the cycle (period
// 2 here) bring a note into the next request; one more and the next call
// is made with tools off, so the user gets a reply.
func TestARepeatingModelIsStubbedThenNotedThenStopped(t *testing.T) {
	l := &looper{text: "Ana took 5 damage; she has 7 hp left.", next: func(n int) []domain.Item {
		if n%2 == 1 {
			return []domain.Item{call(fmt.Sprintf("c%d", n), "x.get", `{}`)}
		}
		return []domain.Item{call(fmt.Sprintf("c%d", n), "x.set", `{"v":7}`)}
	}}
	h, c := countedHarness(t, func(cfg *loop.Config) { cfg.Generator = l })
	res := h.countedRun()
	reqs := l.requests()
	// get set | get set | get set: noted after the 6th call; get set: stopped
	require.Len(t, reqs, 9, "8 calls with tools, then the closing one")
	assert.False(t, hasSystem(reqs[5], loop.CycleNote))
	assert.True(t, hasSystem(reqs[6], loop.CycleNote), "the note rides the request after the third repetition")
	assert.True(t, hasSystem(reqs[7], loop.CycleNote), "and the rest of the turn")
	assert.NotEqual(t, model.ToolChoiceNone, reqs[7].ToolChoice)
	assert.Equal(t, model.ToolChoiceNone, reqs[8].ToolChoice, "one more repetition: tools are off")
	assert.True(t, hasSystem(reqs[8], loop.CycleStopDirective))
	assert.NotEmpty(t, reqs[8].Tools, "tools stay declared: a provider rejects tool history without them")
	assert.Equal(t, l.text, res.Reply, "the user gets a reply")
	assert.Equal(t, domain.ExitCompleted, res.Exit)
	assert.Equal(t, 9, res.Calls)
	assert.Equal(t, 2, c.n("x.get"), "the read after the first set ran again; every later one was stubbed: nothing changed since")
	assert.Equal(t, 2, c.n("x.set"), "a set that gave the same result twice is stubbed after")

	cyc := h.allEvents(res, domain.LedgerEventGuardrailCycle)
	require.Len(t, cyc, 2)
	assert.Equal(t, map[string]any{"agent_id": "a1", "period": float64(2), "tools": []any{"x.get", "x.set"}, "repeats": float64(3), "action": "note"}, cyc[0])
	assert.Equal(t, map[string]any{"agent_id": "a1", "period": float64(2), "tools": []any{"x.get", "x.set"}, "repeats": float64(4), "action": "stop"}, cyc[1])
	assert.Empty(t, h.allEvents(res, domain.LedgerEventMaxSteps))
}

// The thresholds are the guardrails config's: a longer period, more
// repeats, or off.
func TestCycleThresholdsAreConfigured(t *testing.T) {
	same := func(n int) []domain.Item {
		return []domain.Item{call(fmt.Sprintf("c%d", n), "x.set", fmt.Sprintf(`{"v":%d}`, n%3))}
	}
	run := func(g domain.GuardrailsConfig, maxCalls int) (*looper, domain.LoopResult, *harness) {
		l := &looper{text: "done", next: same}
		h, _ := countedHarness(t, func(cfg *loop.Config) { cfg.Generator = l; cfg.MaxCalls = maxCalls })
		raw, err := json.Marshal(domain.SessionParams{Guardrails: map[string]domain.GuardrailsConfig{"front": g}})
		require.NoError(t, err)
		h.ses.Params = raw
		return l, h.countedRun(), h
	}
	// period 3 (v 1,2,0,…): the default (max period 4, 3 repeats) notes after 9 calls and stops after 12
	l, res, h := run(domain.GuardrailsConfig{}, 25)
	assert.Len(t, l.requests(), 13)
	assert.Len(t, h.allEvents(res, domain.LedgerEventGuardrailCycle), 2)
	// max period 2: a period-3 cycle is not one; the step budget ends it
	l, res, h = run(domain.GuardrailsConfig{Cycles: &domain.CycleGuard{MaxPeriod: 2}}, 12)
	assert.Len(t, l.requests(), 13, "12 calls and the wrap-up")
	assert.Empty(t, h.allEvents(res, domain.LedgerEventGuardrailCycle))
	assert.Equal(t, domain.ExitMaxSteps, res.Exit)
	// four repeats: noted after 12, stopped after 15
	l, _, _ = run(domain.GuardrailsConfig{Cycles: &domain.CycleGuard{Repeats: 4}}, 25)
	assert.Len(t, l.requests(), 16)
	// off
	l, res, h = run(domain.GuardrailsConfig{Cycles: &domain.CycleGuard{Off: true}}, 10)
	assert.Len(t, l.requests(), 11)
	assert.Empty(t, h.allEvents(res, domain.LedgerEventGuardrailCycle))
}

// max_steps never ends in silence: when the step budget is spent, one more
// call is made with tools off and a directive to say what was done and
// what remains; the reply is the user's, and a max_steps event records it.
func TestMaxStepsEndsWithAWrapUpReply(t *testing.T) {
	l := &looper{text: "I set up the sheet; I could not finish the inventory.", next: func(n int) []domain.Item {
		return []domain.Item{call(fmt.Sprintf("c%d", n), "x.set", fmt.Sprintf(`{"v":%d}`, n))} // never repeating
	}}
	h, _ := countedHarness(t, func(cfg *loop.Config) { cfg.Generator = l; cfg.MaxCalls = 3 })
	res := h.countedRun()
	reqs := l.requests()
	require.Len(t, reqs, 4)
	assert.Equal(t, model.ToolChoiceNone, reqs[3].ToolChoice)
	assert.True(t, hasSystem(reqs[3], loop.MaxStepsDirective))
	assert.False(t, hasSystem(reqs[2], loop.MaxStepsDirective))
	assert.Equal(t, domain.ExitMaxSteps, res.Exit)
	assert.Equal(t, l.text, res.Reply)
	assert.Equal(t, 4, res.Calls, "the wrap-up call counts")
	ms := h.allEvents(res, domain.LedgerEventMaxSteps)
	require.Len(t, ms, 1)
	assert.Equal(t, map[string]any{"agent_id": "a1", "calls": float64(4), "max_calls": float64(3), "replied": true}, ms[0])
	assert.Empty(t, domain.SentOutbox(res.Send))
}

// The wrap-up call fails: the turn ends at max_steps with the platform's
// error outbox event, not silence. A model that calls tools anyway has
// them answered unrun.
func TestMaxStepsWrapUpFailureIsAnError(t *testing.T) {
	next := func(n int) []domain.Item {
		return []domain.Item{call(fmt.Sprintf("c%d", n), "x.set", fmt.Sprintf(`{"v":%d}`, n))}
	}
	l := &looper{next: next, err: &model.Error{Provider: "chat", Class: model.ClassTransient, Message: "the provider is down"}}
	h, _ := countedHarness(t, func(cfg *loop.Config) { cfg.Generator = l; cfg.MaxCalls = 2 })
	res := h.countedRun()
	assert.Equal(t, domain.ExitMaxSteps, res.Exit)
	assert.Empty(t, res.Reply)
	require.Len(t, domain.SentOutbox(res.Send), 1)
	assert.Equal(t, "error", domain.SentOutbox(res.Send)[0].Kind)
	assert.Contains(t, string(domain.SentOutbox(res.Send)[0].Payload), `"code":"max_steps"`)
	ms := h.allEvents(res, domain.LedgerEventMaxSteps)
	require.Len(t, ms, 1)
	assert.Equal(t, false, ms[0]["replied"])

	// tools called despite tool_choice none: answered, not run
	l = &looper{next: next}
	h, c := countedHarness(t, func(cfg *loop.Config) { cfg.Generator = l; cfg.MaxCalls = 2 })
	res = h.countedRun()
	assert.Equal(t, 2, c.n("x.set"), "the third call's tool did not run")
	assert.Contains(t, h.resultOf("c3"), "not run")
	assert.Equal(t, domain.ExitMaxSteps, res.Exit)
	require.Len(t, domain.SentOutbox(res.Send), 1, "no reply: an error, not silence")
	assert.Equal(t, "error", domain.SentOutbox(res.Send)[0].Kind)
}

// A store failure while the wrap-up response is journaled is the turn's
// failure, as any commit failure is (the runtime retries or parks).
func TestMaxStepsWrapUpCommitFailureFailsTheTurn(t *testing.T) {
	l := &looper{text: "done", next: func(n int) []domain.Item {
		return []domain.Item{call(fmt.Sprintf("c%d", n), "x.set", fmt.Sprintf(`{"v":%d}`, n))}
	}}
	h, _ := countedHarness(t, func(cfg *loop.Config) { cfg.Generator = l; cfg.MaxCalls = 1 })
	boom := errors.New("store down")
	tc := h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})
	commits := 0
	inner := tc.Checkpoint
	tc.Checkpoint = func(ctx context.Context, st domain.Step, opts ...domain.CheckpointOpts) error {
		commits++
		if commits == 3 { // the call, its result, then the wrap-up response
			return boom
		}
		return inner(ctx, st, opts...)
	}
	req := h.request(tc)
	req.ToolSelectors = []string{"x.*"}
	_, err := h.engine.Run(context.Background(), req)
	require.ErrorIs(t, err, boom)
}

// Arguments are coerced to the schema's primitive types before the tool
// runs; the journal keeps what the model wrote.
func TestToolArgumentsAreCoercedBySchema(t *testing.T) {
	h, c := countedHarness(t)
	h.countedRun(calls(call("c1", "x.set", `{"v":"7","key":"k"}`)), reply{text: "ok"})
	require.Equal(t, 1, c.n("x.set"))
	assert.JSONEq(t, `{"v":7,"key":"k"}`, c.args["x.set"][0], "the tool receives an integer")
	assert.JSONEq(t, `{"v":7}`, h.resultOf("c1"))
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemFunctionCall && it.CallID == "c1" {
			assert.Equal(t, `{"v":"7","key":"k"}`, it.Arguments, "the journal keeps the model's arguments")
		}
	}
}

// A whole object argument double-encoded as a JSON string (found by the
// same run: artifact_patch's patch parameter sent as "{\"hp\": 7}") is
// unwrapped before the tool runs, not just its string-typed leaves; the
// journal still keeps what the model wrote.
func TestToolObjectArgumentsAreUnwrappedBySchema(t *testing.T) {
	h, c := countedHarness(t)
	h.countedRun(calls(call("c1", "x.set", `{"v":1,"patch":"{\"v\":2}"}`)), reply{text: "ok"})
	require.Equal(t, 1, c.n("x.set"))
	assert.JSONEq(t, `{"v":1,"patch":{"v":2}}`, c.args["x.set"][0], "the tool receives an object, not a string")
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemFunctionCall && it.CallID == "c1" {
			assert.Equal(t, `{"v":1,"patch":"{\"v\":2}"}`, it.Arguments, "the journal keeps the model's arguments")
		}
	}
}
