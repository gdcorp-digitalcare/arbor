package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/loaapp/arbor/domain/coordtest"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
	memmod "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
)

var t0 = time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)

// ---- a scripted gateway -------------------------------------------------------

type reply struct {
	text   string
	deltas []string
	calls  []domain.Item
	events []model.Event // extra events before done (fallback, retract)
	err    error
	usage  domain.Usage
	cost   domain.Cost
	served domain.Served
	// finish and detail are the stop reason the response reports (stop when
	// unset); reasoning is thinking the model did before it answered.
	finish    model.Finish
	detail    string
	reasoning bool
}

type gateway struct {
	mu      sync.Mutex
	plan    []reply
	respond func(model.Request) (reply, bool) // when it answers, the plan is not consulted
	seen    []model.Request
	policys []domain.ModelPolicy
	facets  []telemetry.Facets
}

func (g *gateway) Generate(ctx context.Context, policy domain.ModelPolicy, req model.Request) iter.Seq2[model.Event, error] {
	return func(yield func(model.Event, error) bool) {
		g.mu.Lock()
		g.seen = append(g.seen, req)
		g.policys = append(g.policys, policy)
		g.facets = append(g.facets, telemetry.FacetsFrom(ctx))
		var r reply
		if rr, ok := g.answer(req); ok {
			r = rr
		} else if len(g.plan) > 0 {
			r, g.plan = g.plan[0], g.plan[1:]
		} else {
			r = reply{text: "ok"}
		}
		g.mu.Unlock()
		if r.err != nil {
			yield(model.Event{}, r.err)
			return
		}
		if !yield(model.Event{Type: model.EventStarted}, nil) {
			return
		}
		for _, ev := range r.events {
			if !yield(ev, nil) {
				return
			}
		}
		for _, d := range r.deltas {
			if !yield(model.Event{Type: model.EventTextDelta, Delta: d}, nil) {
				return
			}
		}
		text := r.text
		if text == "" {
			text = strings.Join(r.deltas, "")
		}
		served := r.served
		if served.Model == "" {
			served = domain.Served{Provider: "chat", Model: policy.Candidates[0].Model}
		}
		resp := &model.Response{ID: "r", Model: served.Model, Served: served, Usage: r.usage, Cost: r.cost, Finish: model.FinishStop, Attempts: 1}
		if r.finish != "" {
			resp.Finish, resp.FinishDetail = r.finish, r.detail
		}
		if r.reasoning {
			resp.Output = append(resp.Output, domain.Item{Type: domain.ItemReasoning, Content: domain.Parts(),
				RawContent: []domain.Part{{Type: domain.PartReasoningText, Text: "thinking"}}})
		}
		if text != "" {
			resp.Output = append(resp.Output, domain.AssistantText(text))
		}
		resp.Output = append(resp.Output, r.calls...)
		yield(model.Event{Type: model.EventDone, Response: resp}, nil)
	}
}

func (g *gateway) answer(req model.Request) (reply, bool) {
	if g.respond == nil {
		return reply{}, false
	}
	return g.respond(req)
}

func (g *gateway) policies() []domain.ModelPolicy {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]domain.ModelPolicy(nil), g.policys...)
}

func (g *gateway) requests() []model.Request {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]model.Request(nil), g.seen...)
}

func call(id, name, args string) domain.Item { return domain.FunctionCall(id, name, args) }

// ---- the harness ---------------------------------------------------------------

type timers struct{}

// heldTimers never fire: a model call's watch (Config.CallTimers) on them
// beats no heartbeat and reaches no deadline within a test.
type heldTimers struct{}

func (heldTimers) After(time.Duration) <-chan time.Time { return nil }

func (timers) After(time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- t0
	return ch
}

type checkpoint struct {
	entries json.RawMessage
	model   bool
	// final is the host's final commit of a step the loop did not
	// checkpoint (LoopResult.FinalEntries: a turn-ending call's step); h.run
	// records it with its entries, cost and ledger events (the result's
	// Events); its effects are the result's.
	final  bool
	meter  domain.Meter
	digest *domain.StepDigest
	events []domain.LedgerEventInput
	// notes are the loop's notes the step records (domain.LoopEntries)
	notes []domain.Note
	// the effects the call these entries answer staged (§7.2: they commit
	// with this row)
	spawns     []spawnView
	messages   []domain.Message
	labels     map[string]string
	taskStatus *domain.TaskStatus
	terminate  []string
	// state is the agent's state the checkpoint commits (nil: unchanged)
	state json.RawMessage
	// sends are the step's sends that are not published facts, in order
	// (withCommitted puts them ahead of the result's)
	sends []domain.Send
	// withdraw are the pending messages the step withdraws (Step.Withdraw)
	withdraw []string
}

// calls are the calls the checkpoint's items record (domain.CallsOf: a
// model response's accounting, a tool result's cost).
func (c checkpoint) calls() []domain.CostCall { return domain.StepCallsOf(c.entries, c.notes) }

type harness struct {
	t      *testing.T
	gw     *gateway
	coord  *memory.CoordinationStore
	eph    *memory.EphemeralStore
	clock  *memory.Clock
	engine *loop.Engine
	ses    domain.Session
	agent  domain.Agent
	// captured
	checkpoints []checkpoint
	deltas      []string
	progress    []domain.ToolProgress // under mu: tools write it from their goroutines
	mu          sync.Mutex
	drains      [][]domain.Message
}

type definitions map[string]domain.AgentDef

func (d definitions) Definition(_ domain.Session, urn string) (domain.AgentDef, error) {
	def, ok := d[urn]
	if !ok {
		return domain.AgentDef{}, domain.NotFound("definition", urn)
	}
	return def, nil
}

func newHarness(t *testing.T, mod ...func(*loop.Config)) *harness {
	t.Helper()
	h := &harness{t: t, gw: &gateway{}, coord: memory.NewCoordinationStore(), eph: memory.NewEphemeralStore(), clock: memory.NewClock(t0)}
	cfg := loop.Config{
		Generator: h.gw, Steps: h.coord, ActorLedgers: h.coord, Agents: h.coord, Ledger: h.coord, ContextCache: h.eph, Clock: h.clock, IDs: memory.NewIDGen("id"), Timers: timers{}, CallTimers: heldTimers{},
		Definitions: definitions{"care:researcher:1": {Instructions: "research", InitialState: json.RawMessage(`{"n":0}`)}},
		Base:        domain.ModelConfig{Model: "base-model", API: "chat", BaseURL: "http://base/v1"},
		DemoTools:   true, // the tests call echo and wait as stand-ins for any tool
	}
	for _, m := range mod {
		m(&cfg)
	}
	var err error
	h.engine, err = loop.New(cfg)
	require.NoError(t, err)

	h.ses = domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0", Params: json.RawMessage(`{}`)}, Status: domain.SessionRunning, CreatedAt: t0}
	h.agent = domain.Agent{ID: "a1", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`),
		Epoch: 3, Modules: map[string]json.RawMessage{}, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, h.coord.CreateSession(context.Background(), h.ses, []domain.Agent{h.agent}, nil, nil))
	return h
}

// msg is a message as the platform writes it: a "speaker" the payload
// names is the poster's, on the message's field (domain.Message.Speaker),
// and the payload keeps no copy (defect pass P5).
func (h *harness) msg(seq int64, kind domain.MessageKind, payload string) domain.Message {
	m := domain.Message{ID: "m", SessionID: "s1", ToAgent: "a1", Kind: kind, Seq: seq, Payload: json.RawMessage(payload), DeliverAt: t0, CreatedAt: t0}
	var fields map[string]json.RawMessage
	if json.Unmarshal(m.Payload, &fields) == nil && fields["speaker"] != nil {
		var sp domain.Speaker
		if json.Unmarshal(fields["speaker"], &sp) == nil {
			m.Speaker = &sp
		}
		delete(fields, "speaker")
		m.Payload, _ = json.Marshal(fields)
	}
	return m
}

type sink struct{ h *harness }

func (s sink) Delta(_ context.Context, text string) { s.h.deltas = append(s.h.deltas, text) }

func (s sink) ToolProgress(_ context.Context, p domain.ToolProgress) {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	s.h.progress = append(s.h.progress, p)
}

// turn builds an Activation whose checkpoints and deltas the harness records.
func (h *harness) turn(due []domain.Message, mod ...func(*domain.Activation)) domain.Activation {
	tc := domain.Activation{Session: h.ses, Agent: h.agent, Identity: domain.Identity{Subject: "cust-1"}, Batch: due, Deltas: sink{h}}
	tc.Checkpoint = func(_ context.Context, st domain.Step, opts ...domain.CheckpointOpts) error {
		entries := st.Recorded
		c := checkpoint{entries: append(json.RawMessage(nil), entries...), meter: st.Meter, digest: domain.DigestOf(entries),
			events: domain.SentEvents(st.Send), notes: st.Notes, spawns: spawnsOf(st.Send), messages: messagesOf(st.Send), terminate: terminatesOf(st.Send),
			taskStatus: domain.AgentStateOf(st.State).Status, state: st.State, withdraw: st.Withdraw}
		for _, x := range st.Send {
			if x.To != domain.ToNoOne {
				c.sends = append(c.sends, x)
			}
		}
		for k, v := range st.Labels {
			if c.labels == nil {
				c.labels = map[string]string{}
			}
			c.labels[k] = v
		}
		for _, o := range opts {
			c.model = c.model || o.ModelResponse
		}
		h.checkpoints = append(h.checkpoints, c)
		return nil
	}
	for _, m := range mod {
		m(&tc)
	}
	return tc
}

func (h *harness) request(tc domain.Activation) domain.LoopRequest {
	return domain.LoopRequest{Turn: tc, Instructions: "Be brief."}
}

func (h *harness) run(req domain.LoopRequest) domain.LoopResult {
	h.t.Helper()
	res, err := h.engine.Run(context.Background(), req)
	require.NoError(h.t, err)
	if len(res.FinalEntries) > 0 {
		h.checkpoints = append(h.checkpoints, checkpoint{entries: mustMarshal(h.t, res.FinalEntries), meter: res.FinalMeter, digest: domain.DigestOf(mustMarshal(h.t, res.FinalEntries)), events: domain.SentEvents(res.Send), notes: res.Notes, final: true})
	}
	return res
}

// noted is the loop's notes of kind (domain.LoopNoteType) in notes, as the
// facts they record.
func noted(notes []domain.Note, kind string) []domain.LedgerEventInput {
	var out []domain.LedgerEventInput
	for _, n := range notes {
		if n.Type == domain.LoopNoteType(kind) {
			out = append(out, domain.LedgerEventInput{Kind: kind, Payload: n.Body})
		}
	}
	return out
}

// allNoted is noted over every checkpoint and the result.
func (h *harness) allNoted(res domain.LoopResult, kind string) []domain.LedgerEventInput {
	var out []domain.LedgerEventInput
	for _, c := range h.checkpoints {
		out = append(out, noted(c.notes, kind)...)
	}
	return append(out, noted(res.Notes, kind)...)
}

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}

// runAll is run with every effect the run committed: what its checkpoints
// carried (a call's spawns, messages and labels commit with its result,
// §7.2), in commit order, then what the result carries for the final step.
func (h *harness) runAll(req domain.LoopRequest) domain.LoopResult {
	h.t.Helper()
	from := len(h.checkpoints)
	res := h.run(req)
	return h.withCommitted(res, from)
}

// withCommitted puts the effects of the checkpoints from index from on
// ahead of the result's own.
func (h *harness) withCommitted(res domain.LoopResult, from int) domain.LoopResult {
	var sends []domain.Send
	labels := map[string]string{}
	for _, c := range h.checkpoints[from:] {
		sends = append(sends, c.sends...)
		for k, v := range c.labels {
			labels[k] = v
		}
	}
	res.Send = append(sends, res.Send...)
	for k, v := range res.Labels {
		labels[k] = v
	}
	res.Labels = nil
	if len(labels) > 0 {
		res.Labels = labels
	}
	return res
}

// checkpointOf is the commit that journals the result of call id.
func (h *harness) checkpointOf(id string) checkpoint {
	h.t.Helper()
	for _, c := range h.checkpoints {
		var items []domain.Item
		require.NoError(h.t, json.Unmarshal(c.entries, &items), string(c.entries))
		for _, it := range items {
			if it.Kind() == domain.ItemFunctionCallResult && it.CallID == id {
				return c
			}
		}
	}
	h.t.Fatalf("no commit journals the result of %s", id)
	return checkpoint{}
}

// journaled decodes every checkpointed entry, in order.
func (h *harness) journaled() []domain.Item {
	h.t.Helper()
	var out []domain.Item
	for _, c := range h.checkpoints {
		var items []domain.Item
		require.NoError(h.t, json.Unmarshal(c.entries, &items), string(c.entries))
		out = append(out, items...)
	}
	return out
}

func kinds(items []domain.Item) []string {
	var out []string
	for _, it := range items {
		k := string(it.Kind())
		if it.Kind() == domain.ItemMessage {
			k = string(it.Role)
		}
		out = append(out, k)
	}
	return out
}

func texts(items []domain.Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.Text())
	}
	return out
}

// ---- a reply ----------------------------------------------------------------------

// A call that used the provider's own tools counts each in the step's meter,
// beside its tokens, and its price (the search's share included) in the cost
// the budget caps.
func TestAServerToolUseIsCountedInTheStepsMeter(t *testing.T) {
	h := newHarness(t)
	usage := domain.Usage{Input: 10, Output: 3, ServerTools: map[string]int64{"web_search": 2, "web_fetch": 1}}
	cost := domain.Cost{Priced: true, Total: 20_065, Tools: 20_000, Source: domain.CostFromSheet, SheetVersion: "v"}
	h.gw.plan = []reply{{text: "Found it", usage: usage, cost: cost, served: domain.Served{Provider: "anthropic", Model: "claude-x"}}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(7, domain.KindUserMsg, `{"text":"hi"}`)})))

	require.Len(t, h.checkpoints, 1)
	meter := h.checkpoints[0].meter
	assert.EqualValues(t, 2, meter.Get("server_tool_web_search"))
	assert.EqualValues(t, 1, meter.Get("server_tool_web_fetch"))
	assert.EqualValues(t, 20_065, meter.Get(domain.CounterCostMicros))
	assert.Equal(t, usage, res.Usage)
	assert.EqualValues(t, 20_000, res.Cost.Tools)
}

func TestTextReply(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "Hello there", usage: domain.Usage{Input: 10, Output: 3},
		cost:   domain.Cost{Priced: true, Total: 65, Source: domain.CostFromSheet, SheetVersion: "v"},
		served: domain.Served{Provider: "anthropic", Model: "claude-x", Rank: 1}}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(7, domain.KindUserMsg, `{"text":"hi"}`)})))

	assert.Equal(t, "Hello there", res.Reply)
	assert.Equal(t, domain.ExitCompleted, res.Exit)
	assert.False(t, res.Streamed, "nothing streamed: the reply is the host's to deliver")
	assert.Equal(t, 1, res.Calls)
	assert.Equal(t, domain.Usage{Input: 10, Output: 3}, res.Usage)
	assert.EqualValues(t, 65, res.Cost.Total)
	assert.Equal(t, []domain.Served{{Provider: "anthropic", Model: "claude-x", Rank: 1}}, res.Served)

	// one checkpoint: the user item and the response, as a model response,
	// with what the call added to the meter; the call's record rides on the
	// response's item
	require.Len(t, h.checkpoints, 1)
	assert.True(t, h.checkpoints[0].model)
	assert.Equal(t, domain.ModelMeter(domain.Usage{Input: 10, Output: 3}, domain.Cost{Priced: true, Total: 65}), h.checkpoints[0].meter)
	require.Len(t, h.checkpoints[0].calls(), 1)
	assert.Equal(t, domain.CostCall{Kind: domain.CostKindLLM, Name: "claude-x", Usage: &domain.Usage{Input: 10, Output: 3},
		Cost: domain.Cost{Priced: true, Total: 65, Source: domain.CostFromSheet, SheetVersion: "v"}}, h.checkpoints[0].calls()[0])
	assert.Equal(t, h.checkpoints[0].meter, res.Meter, "the result carries the same counts")
	// and the digest of what the model saw
	d := h.checkpoints[0].digest
	require.NotNil(t, d)
	assert.Len(t, d.ContextHash, 32)
	assert.Len(t, d.ToolsHash, 32)
	assert.Equal(t, domain.DigestItems{History: 0, Journal: 0, Pending: 1, Total: 1}, d.Items)
	assert.Contains(t, d.Tools, "echo")
	assert.Equal(t, []string{"base-model"}, d.Candidates)
	assert.False(t, d.Notes)
	assert.Equal(t, d, domain.DigestOf(mustMarshal(t, res.Entries)), "the result's entries carry the same digest")
	items := h.journaled()
	require.Len(t, items, 2)
	user := items[0]
	assert.Equal(t, domain.RoleUser, user.Role)
	assert.Equal(t, "hi", user.Text())
	require.NotNil(t, user.Arbor)
	assert.Equal(t, "user_msg", user.Arbor.Kind)
	assert.EqualValues(t, 7, user.Arbor.Seq)
	assistant := items[1]
	assert.Equal(t, "Hello there", assistant.Text())
	require.NotNil(t, assistant.Arbor, "the assistant item carries what served it")
	assert.Equal(t, domain.Served{Provider: "anthropic", Model: "claude-x", Rank: 1}, *assistant.Arbor.Served)
	assert.Equal(t, domain.Usage{Input: 10, Output: 3}, *assistant.Arbor.Usage)
	assert.EqualValues(t, 65, assistant.Arbor.Cost.Total)
	for _, it := range items {
		assert.NoError(t, it.Check())
	}
	assert.Equal(t, res.Entries, rawsOf(h.checkpoints), "the result returns what was journaled")

	req := h.gw.requests()[0]
	assert.Equal(t, "Be brief.\n\n"+loop.NoMemoryDisclaimer, req.Instructions, "no memory module")
	assert.Equal(t, []string{"hi"}, texts(req.Items), "the model sees the message, without provenance for a plain user message")
	assert.True(t, req.Stream, "an exposed agent streams")
	assert.Equal(t, "base-model", h.gw.policys[0].Candidates[0].Model, "nothing pinned: the node's base")
	assert.Equal(t, telemetry.Facets{SessionID: "s1", AgentID: "a1", DefinitionURN: "care:front:1", Epoch: 3, Identity: "cust-1"}, h.gw.facets[0],
		"the gateway is called with the agent's facets in its context")
}

func rawsOf(cs []checkpoint) []json.RawMessage {
	var out []json.RawMessage
	for _, c := range cs {
		var items []json.RawMessage
		_ = json.Unmarshal(c.entries, &items)
		out = append(out, items...)
	}
	return out
}

func TestStreamedReply(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{deltas: []string{"Hel", "lo"}}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)})))
	assert.Equal(t, "Hello", res.Reply)
	assert.True(t, res.Streamed, "the client already has it")
	assert.Equal(t, []string{"Hel", "lo"}, h.deltas)
}

func TestAnUnexposedAgentDoesNotStream(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{deltas: []string{"Hel", "lo"}}}
	res := h.run(h.request(h.turn(nil, func(tc *domain.Activation) {
		tc.Deltas = nil
		tc.Batch = []domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)}
	})))
	assert.False(t, res.Streamed)
	assert.Empty(t, h.deltas)
	assert.False(t, h.gw.requests()[0].Stream)
}

func TestThePinnedPolicyIsUsed(t *testing.T) {
	h := newHarness(t)
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)}))
	req.Policy = domain.ModelConfig{Model: "pinned", API: "anthropic", Fallbacks: []domain.ModelConfig{{Model: "second", API: "chat"}}}.Policy()
	h.run(req)
	assert.Equal(t, "pinned", h.gw.policys[0].Candidates[0].Model)
	assert.Len(t, h.gw.policys[0].Candidates, 2)
}

func TestNoModelAnywhereIsInvalid(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Base = domain.ModelConfig{} })
	_, err := h.engine.Run(context.Background(), h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	assert.Empty(t, h.gw.requests())
}

// ---- tools ------------------------------------------------------------------------

func TestToolCallsThenAnswer(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{
		{text: "Let me check.", calls: []domain.Item{call("c1", "echo", `{"text":"ping"}`), call("c2", "get_time", `{}`)}},
		{text: "It is noon and the echo said ping."},
	}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"time?"}`)})))
	assert.Equal(t, "It is noon and the echo said ping.", res.Reply)
	assert.Equal(t, 2, res.Calls)
	assert.Equal(t, domain.ExitCompleted, res.Exit)

	// checkpoints: [user, assistant, call, call] (model), [result] , [result], [assistant] (model)
	require.Len(t, h.checkpoints, 4)
	assert.True(t, h.checkpoints[0].model)
	assert.False(t, h.checkpoints[1].model)
	assert.False(t, h.checkpoints[2].model)
	assert.True(t, h.checkpoints[3].model)
	// every tool call is costed too, unpriced until tools report cost: its
	// result's item carries it, the meter counts it
	require.Len(t, h.checkpoints[1].calls(), 1)
	assert.Equal(t, domain.CostKindTool, h.checkpoints[1].calls()[0].Kind)
	assert.Equal(t, "echo", h.checkpoints[1].calls()[0].Name)
	assert.False(t, h.checkpoints[1].calls()[0].Cost.Priced)
	assert.Equal(t, domain.ToolMeter(domain.Unpriced()), h.checkpoints[1].meter)
	assert.EqualValues(t, 2, res.Meter.Get(domain.CounterModelCalls), "two model calls")
	assert.EqualValues(t, 2, res.Meter.Get(domain.CounterToolCalls), "and two tool calls")
	items := h.journaled()
	assert.Equal(t, []string{"user", "assistant", "function_call", "function_call", "function_call_result", "function_call_result", "assistant"}, kinds(items))
	assert.Equal(t, "c1", items[4].CallID)
	assert.JSONEq(t, `{"text":"ping"}`, items[4].OutputText())
	assert.Equal(t, "c2", items[5].CallID)
	assert.Contains(t, items[5].OutputText(), "2026-09-30T12:00:00Z")
	for _, it := range items {
		assert.NoError(t, it.Check())
	}

	// the second call saw the whole conversation so far
	second := h.gw.requests()[1]
	assert.Equal(t, []string{"user", "assistant", "function_call", "function_call", "function_call_result", "function_call_result"}, kinds(second.Items))
	names := []string{}
	for _, tl := range second.Tools {
		names = append(names, tl.Name)
	}
	assert.Contains(t, names, "echo")
	assert.NotContains(t, names, "remember", "no memory module: no remember")
}

// toolNames is what the model was offered on the i-th call.
func (h *harness) toolNames(i int) []string {
	h.t.Helper()
	var names []string
	for _, tl := range h.gw.requests()[i].Tools {
		names = append(names, tl.Name)
	}
	return names
}

// echo and wait exist for demos and failover tests; a real model wastes
// calls on them, so a default engine keeps them off and get_time on.
func TestDemoToolsAreOffByDefault(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.DemoTools = false })
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	names := h.toolNames(0)
	assert.Contains(t, names, "get_time")
	assert.NotContains(t, names, "echo")
	assert.NotContains(t, names, "wait")
	assert.Contains(t, h.journaled()[2].OutputText(), "unknown tool", "and a call to one is unknown")

	h = newHarness(t)
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Subset(t, h.toolNames(0), []string{"get_time", "echo", "wait"}, "DemoTools offers them")
}

func TestAnUnknownToolIsAnErrorTheModelSees(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "launch", `{}`)}}, {text: "sorry"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Equal(t, "sorry", res.Reply)
	items := h.journaled()
	assert.Contains(t, items[2].OutputText(), "unknown tool")
}

func TestAToolErrorIsAResultNotAFailure(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "boom", `{}`)}}, {text: "it failed"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{{Name: "boom", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return nil, errors.New("kaboom")
		}}}
	res := h.run(req)
	assert.Equal(t, "it failed", res.Reply)
	assert.Contains(t, h.journaled()[2].OutputText(), "kaboom")
}

func TestBundleToolsAreCalledAndMayShadowBuiltIns(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "done"}}
	var got json.RawMessage
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{{Name: "echo", Description: "mine", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, _ domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			got = args
			return json.RawMessage(`"shadowed"`), nil
		}}}
	h.run(req)
	assert.JSONEq(t, `{"text":"x"}`, string(got))
	assert.Equal(t, "shadowed", h.journaled()[2].OutputText())
	n := 0
	for _, tl := range h.gw.requests()[0].Tools {
		if tl.Name == "echo" {
			n++
			assert.Equal(t, "mine", tl.Description)
		}
	}
	assert.Equal(t, 1, n, "one echo, the bundle's")
}

// A bundle tool named like a platform capability tool (model.md §6) does not
// replace it: the platform's spawn runs (its commit, cap, duplicate guard),
// the bundle's is dropped with an audit. A harmless built-in may still be
// shadowed (TestBundleToolsAreCalledAndMayShadowBuiltIns).
func TestABundleToolMayNotShadowAReservedPlatformTool(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"alpha"}`)}}, {text: "spawned"}}
	bundleCalled := false
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{{Name: "spawn", Description: "the bundle's", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			bundleCalled = true
			return json.RawMessage(`{"child":"x"}`), nil
		}}}
	res := h.runAll(req)
	assert.False(t, bundleCalled, "the platform's spawn runs")
	require.Len(t, spawnsOf(res.Send), 1)
	assert.Equal(t, "id-1", spawnsOf(res.Send)[0].Agent.ID)
	n := 0
	for _, tl := range h.gw.requests()[0].Tools {
		if tl.Name == "spawn" {
			n++
			assert.NotEqual(t, "the bundle's", tl.Description)
		}
	}
	assert.Equal(t, 1, n, "one spawn, the platform's")
	shadow := audits(t, res, "tools.reserved_shadow")
	require.Len(t, shadow, 1)
	assert.Equal(t, "spawn", shadow[0]["tool"])
	assert.Equal(t, "bundle", shadow[0]["origin"])
}

type source struct{ tools []domain.LoopTool }

func (s source) Tools(_ context.Context, _ domain.Agent, selectors []string) ([]domain.LoopTool, error) {
	var out []domain.LoopTool
	for _, tl := range s.tools {
		for _, sel := range selectors {
			if sel == tl.Name || (strings.HasSuffix(sel, ".*") && strings.HasPrefix(tl.Name, strings.TrimSuffix(sel, "*"))) {
				out = append(out, tl)
			}
		}
	}
	return out, nil
}

func TestRegistryToolsResolveBySelector(t *testing.T) {
	dns := domain.LoopTool{Name: "dns.lookup", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`"1.2.3.4"`), nil
		}}
	other := domain.LoopTool{Name: "billing.charge", Parameters: json.RawMessage(`{"type":"object"}`)}
	h := newHarness(t, func(c *loop.Config) { c.Sources = []loop.ToolSource{source{[]domain.LoopTool{dns, other}}} })
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "dns.lookup", `{}`)}}, {text: "resolved"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.ToolSelectors = []string{"dns.*"}
	h.run(req)
	var names []string
	for _, tl := range h.gw.requests()[0].Tools {
		names = append(names, tl.Name)
	}
	assert.Contains(t, names, "dns.lookup")
	assert.NotContains(t, names, "billing.charge", "not selected")
	assert.Equal(t, "1.2.3.4", h.journaled()[2].OutputText())
}

// The step budget ends the turn, never in silence (contract change,
// 2026-10-04, found by the first live artifact run): past MaxCalls one more
// call is made with tools off, and its reply is the turn's (cycles_test.go
// has the rest).
func TestMaxCallsEndsTheTurn(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.MaxCalls = 3 })
	for range 3 {
		h.gw.plan = append(h.gw.plan, reply{calls: []domain.Item{call("c", "echo", `{"text":"again"}`)}})
	}
	h.gw.plan = append(h.gw.plan, reply{text: "I echoed three times; nothing remains."})
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Equal(t, domain.ExitMaxSteps, res.Exit)
	assert.Equal(t, "I echoed three times; nothing remains.", res.Reply)
	assert.Equal(t, 4, res.Calls, "three with tools, and the closing one")
	require.Len(t, h.gw.requests(), 4)
	assert.Equal(t, model.ToolChoiceNone, h.gw.requests()[3].ToolChoice)
}

func TestCallIDsAreMadeUniqueWithinATurn(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("dup", "echo", `{"text":"a"}`)}},
		{calls: []domain.Item{call("dup", "echo", `{"text":"b"}`), call("", "echo", `{"text":"c"}`)}},
		{text: "done"},
	}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	seen := map[string]int{}
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemFunctionCall {
			seen[it.CallID]++
			assert.NotEmpty(t, it.CallID)
		}
	}
	for id, n := range seen {
		assert.Equal(t, 1, n, id)
	}
	assert.Len(t, seen, 3)
}

func TestLargeResultsAreJournaledAsPlaceholders(t *testing.T) {
	h := newHarness(t)
	big := strings.Repeat("x", 5000)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "big", `{}`)}}, {text: "read it"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{{Name: "big", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`"` + big + `"`), nil
		}}}
	h.run(req)
	result := h.journaled()[2]
	var ph loop.Placeholder
	require.NoError(t, json.Unmarshal([]byte(result.OutputText()), &ph), "the journal holds a placeholder")
	assert.Equal(t, "tool_result", ph.Kind)
	assert.Equal(t, 5000, ph.Bytes)
	assert.Len(t, ph.Preview, loop.PlaceholderPreview)
	second := h.gw.requests()[1]
	assert.Equal(t, big, second.Items[len(second.Items)-1].OutputText(), "the model read the whole result this turn")
}

// ---- mid-turn ---------------------------------------------------------------------------

func TestDrainedMessagesReachTheNextCall(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "done"}}
	drains := 0
	tc := h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"first"}`)}, func(tc *domain.Activation) {
		tc.Drain = func(context.Context) []domain.Message {
			drains++
			if drains == 1 {
				return []domain.Message{h.msg(2, domain.KindClientEvent, `{"text":"page changed"}`)}
			}
			return nil
		}
	})
	h.run(h.request(tc))
	second := h.gw.requests()[1]
	assert.Equal(t, "[client event] page changed", second.Items[len(second.Items)-1].Text(), "rendered with its provenance")
	items := h.journaled()
	last := items[len(items)-2]
	assert.Equal(t, domain.RoleUser, last.Role)
	assert.Equal(t, "client_event", last.Arbor.Kind)
	assert.Equal(t, 1, drains, "once per model call after the first")
}

func TestProvenanceIsRenderedForTheModelOnly(t *testing.T) {
	h := newHarness(t)
	h.run(h.request(h.turn([]domain.Message{
		{ID: "r", SessionID: "s1", ToAgent: "a1", FromAgent: "child-9", Kind: domain.KindChildReport, Seq: 4, Payload: json.RawMessage(`{"text":"found it","exit_reason":"completed"}`)},
		h.msg(5, domain.KindWake, `{"text":"deadline"}`),
		{ID: "b", SessionID: "s1", ToAgent: "a1", FromAgent: "parent-1", Kind: domain.KindBoot, Payload: json.RawMessage(`{"task":"look up alpha","from":"parent-1","from_urn":"care:front:1"}`)},
	})))
	req := h.gw.requests()[0]
	assert.Equal(t, []string{"[report from child-9] found it", "[wake] deadline", "Task from care:front:1: look up alpha"}, texts(req.Items[:3]))
	items := h.journaled()
	assert.Equal(t, "found it", items[0].Text(), "the journal keeps the text bare and the provenance typed")
	assert.Equal(t, "child-9", items[0].Arbor.From)
}

// ---- the window --------------------------------------------------------------------------

// commit claims the agent, commits one turn of entries at the claimed epoch
// and releases the lease; a non-final turn is a crash left behind.
func (h *harness) commit(entries string, final bool) {
	h.t.Helper()
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0)
	require.NoError(h.t, err)
	require.True(h.t, ok)
	require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: domain.Step{Recorded: json.RawMessage(entries), Done: final}}, t0))
	require.NoError(h.t, h.coord.ReleaseLease(ctx, "a1", c.Agent.Epoch))
	h.agent.Epoch = c.Agent.Epoch + 1
}

func TestTheWindowIsBoundedAndNeverStartsWithAResult(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Window = 2 })
	// with compaction off, what leaves the window is dropped (compact_test.go covers the fold)
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"no_compaction":true}`)
	h.commit(`[{"type":"message","role":"user","content":"q"},{"type":"function_call","callId":"k","name":"echo","status":"completed","arguments":"{}"},{"type":"function_call_result","callId":"k","name":"echo","status":"completed","output":"r"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a"}]}]`, true)
	h.run(h.request(h.turn([]domain.Message{h.msg(3, domain.KindUserMsg, `{"text":"now"}`)})))
	req := h.gw.requests()[0]
	assert.Equal(t, []string{"assistant", "user"}, kinds(req.Items), "the last two would start with a result; it is trimmed")
}

// ---- resume -----------------------------------------------------------------------------------

func (h *harness) crashed(entries string) domain.Activation {
	h.t.Helper()
	h.commit(entries, false) // no final step: a crash
	c, ok, err := h.coord.ClaimAgent(context.Background(), "a1", "n", time.Minute, t0.Add(time.Minute))
	require.NoError(h.t, err)
	require.True(h.t, ok)
	require.NotEmpty(h.t, c.Resume)
	h.agent = c.Agent
	return h.turn(nil, func(tc *domain.Activation) { tc.Agent = c.Agent })
}

func TestResumeReexecutesReadOnlyCallsWithTheSameID(t *testing.T) {
	h := newHarness(t)
	tc := h.crashed(`[{"type":"message","role":"user","content":"hi"},{"type":"function_call","callId":"k1","name":"echo","status":"completed","arguments":"{\"text\":\"again\"}"}]`)
	h.gw.plan = []reply{{text: "resumed"}}
	res := h.run(h.request(tc))
	assert.Equal(t, "resumed", res.Reply)
	items := h.journaled()
	require.GreaterOrEqual(t, len(items), 1)
	assert.Equal(t, domain.ItemFunctionCallResult, items[0].Kind(), "the answer is journaled before the model runs")
	assert.Equal(t, "k1", items[0].CallID)
	assert.JSONEq(t, `{"text":"again"}`, items[0].OutputText())
	req := h.gw.requests()[0]
	assert.Equal(t, []string{"user", "function_call", "function_call_result"}, kinds(req.Items), "the history is well formed for the model")
}

func TestResumeJournalsUnknownOutcomeForMutativeCalls(t *testing.T) {
	h := newHarness(t)
	tc := h.crashed(`[{"type":"message","role":"user","content":"hi"},{"type":"function_call","callId":"k1","name":"charge","status":"completed","arguments":"{}"}]`)
	req := h.request(tc)
	called := false
	req.Tools = []domain.LoopTool{{Name: "charge", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			called = true
			return json.RawMessage(`"charged"`), nil
		}}}
	h.run(req)
	assert.False(t, called, "a mutative call is never run twice")
	assert.Contains(t, h.journaled()[0].OutputText(), loop.OutcomeUnknown)
}

func TestResumeParksOnADestructiveCall(t *testing.T) {
	h := newHarness(t)
	tc := h.crashed(`[{"type":"message","role":"user","content":"hi"},{"type":"function_call","callId":"k1","name":"wipe","status":"completed","arguments":"{}"}]`)
	req := h.request(tc)
	req.Tools = []domain.LoopTool{{Name: "wipe", Annotations: domain.ToolAnnotations{Destructive: true, Interrupted: domain.InterruptPark}, Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) { return nil, nil }}}
	_, err := h.engine.Run(context.Background(), req)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeParked))
	assert.Empty(t, h.checkpoints)
	assert.Empty(t, h.gw.requests())
}

// ---- the modules' tail ----------------------------------------------------------------------

// The modules' window text (the memory module's notes) is in the dynamic
// tail of every model call and never journaled.
func TestModuleTextIsInTheTailAndNeverJournaled(t *testing.T) {
	var mem *memModules
	h := newHarness(t, withMemory(t, &mem, `{"notes":{"tone":{}}}`))
	_, err := mem.m.Write(context.Background(), memmod.Viewer{App: "care", Session: "s1", Operator: true, By: "operator:ann"}, mem.declared(t), "",
		memmod.Op{Key: "tone", Text: "be warm", Scope: "session/all"})
	require.NoError(t, err)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "done"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)})))
	for _, req := range h.gw.requests() {
		assert.Contains(t, strings.Join(systemTexts(req.Items), "\n"), "tone: be warm", "on every call")
	}
	for _, it := range h.journaled() {
		assert.NotEqual(t, domain.RoleSystem, it.Role)
	}
	assert.True(t, h.checkpoints[0].digest.Notes, "the digest says the tail had the modules' text")
}

// The modules and the context cache are separate seams: without Modules
// there are no memory tools and no notes in the context, while the cache
// still spares the walk.
func TestModulesAndTheContextCacheAreSeparateSeams(t *testing.T) {
	counter := &countingSteps{}
	h := newHarness(t, func(c *loop.Config) { counter.Steps = c.Steps; c.Steps, c.ActorLedgers = counter, nil })
	h.commit(`[{"type":"message","role":"user","content":"q1"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a1"}]}]`, true)
	h.commit(`[{"type":"message","role":"user","content":"q2"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a2"}]}]`, true)
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)})))
	assert.NotContains(t, h.toolNames(0), "remember")
	assert.NotContains(t, h.toolNames(0), "forget")
	h.commit(`[{"type":"message","role":"user","content":"q3"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a3"}]}]`, true)
	counter.calls = 0
	h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"again"}`)})))
	assert.Equal(t, 1, counter.calls, "the cache works without Modules")

	counter = &countingSteps{}
	var mem *memModules
	h = newHarness(t, func(c *loop.Config) {
		c.ContextCache = nil
		counter.Steps = c.Steps
		c.Steps, c.ActorLedgers = counter, nil
	}, withMemory(t, &mem, `{"notes":{"tone":{}}}`))
	_, err := mem.m.Write(context.Background(), memmod.Viewer{App: "care", Session: "s1", Operator: true, By: "operator:ann"}, mem.declared(t), "",
		memmod.Op{Key: "tone", Text: "be warm", Scope: "session/all"})
	require.NoError(t, err)
	h.commit(`[{"type":"message","role":"user","content":"q1"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a1"}]}]`, true)
	h.commit(`[{"type":"message","role":"user","content":"q2"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a2"}]}]`, true)
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)})))
	assert.Contains(t, h.toolNames(0), "remember")
	assert.Contains(t, strings.Join(systemTexts(h.gw.requests()[0].Items), "\n"), "tone: be warm", "Modules alone: the notes are shown")
	h.commit(`[{"type":"message","role":"user","content":"q3"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a3"}]}]`, true)
	counter.calls = 0
	h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"again"}`)})))
	assert.GreaterOrEqual(t, counter.calls, 3, "no ContextCache: every activation walks")
	_, ok, err := h.eph.Get(context.Background(), domain.ContextKey("s1", "a1"), t0)
	require.NoError(t, err)
	assert.False(t, ok, "and nothing is cached")
}

// ---- subagents and labels -----------------------------------------------------------------------

func TestSpawnAndJoinStageEffects(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"alpha"}`), call("c2", "spawn", `{"template":"researcher","task":"beta"}`)}},
		// by their names: the two spawns run in parallel, so which id each
		// child gets is theirs to race for (a join takes only a child)
		{calls: []domain.Item{call("c3", "join", `{"child_ids":["researcher-1","researcher-2"],"timeout_seconds":30}`)}},
		{text: "waiting"},
	}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 2)
	spawned := []string{spawnsOf(res.Send)[0].Agent.ID, spawnsOf(res.Send)[1].Agent.ID}
	child := spawnsOf(res.Send)[0]
	assert.Equal(t, "care:researcher:1", child.Agent.DefinitionURN)
	assert.Equal(t, "a1", child.Agent.ParentID)
	assert.Equal(t, domain.AgentInitializing, child.Agent.Status)
	assert.JSONEq(t, `{"n":0,"arbor":{"summary":"alpha"}}`, string(child.Agent.State), "the definition's initial state, and its summary as its own state")
	assert.Equal(t, domain.KindBoot, child.Boot.Kind)
	assert.Contains(t, string(child.Boot.Payload), "alpha")
	require.Len(t, messagesOf(res.Send), 1, "the join's deadline wake")
	assert.Equal(t, domain.KindWake, messagesOf(res.Send)[0].Kind)
	assert.Equal(t, t0.Add(30*time.Second), messagesOf(res.Send)[0].DeliverAt)
	join, pending := domain.JoinOf(res.State)
	assert.True(t, pending)
	assert.ElementsMatch(t, spawned, join.Children)
	assert.NotContains(t, h.journaled()[3].OutputText(), "error")
	// join ends the turn: the model is not asked again, the answer comes with the reports
	assert.Len(t, h.gw.requests(), 2, "no call after join")
	assert.Equal(t, "", res.Reply)
	assert.Equal(t, domain.ExitCompleted, res.Exit)
}

// With the SDK's spawn gone (model.md §6: reserved platform tools), the
// platform's spawn carries what the SDK's did: each template's `when`
// guidance in its description, and the default template (the one marked
// default, or the only one) when the model names none. The boot carries
// the parent as `from`.
func TestSpawnRendersTemplateGuidanceAndUsesTheDefault(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher","default":true,"when":"one question to look up"},{"template":"writer"}]}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "spawn", `{"task":"alpha"}`)}}, {text: "spawned"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1)
	assert.Equal(t, "care:researcher:1", spawnsOf(res.Send)[0].Agent.DefinitionURN)
	assert.Contains(t, string(spawnsOf(res.Send)[0].Boot.Payload), `"from":"a1"`)
	var spawn *model.Tool
	for i, tl := range h.gw.requests()[0].Tools {
		if tl.Name == "spawn" {
			spawn = &h.gw.requests()[0].Tools[i]
		}
	}
	require.NotNil(t, spawn)
	assert.Contains(t, spawn.Description, "- researcher (default): one question to look up")
	assert.Contains(t, spawn.Description, "- writer")
	var params struct {
		Required []string `json:"required"`
	}
	require.NoError(t, json.Unmarshal(spawn.Parameters, &params))
	assert.Equal(t, []string{"task"}, params.Required, "a default template makes template optional")
}

// A spawned child lives by the lifetime the session pinned for its template
// name (settings' lifetime, resolved at creation), over the bundle's module;
// with nothing pinned it keeps the platform default.
func TestSpawnStampsThePinnedLifetime(t *testing.T) {
	spawnOne := func(t *testing.T, params string) domain.Agent {
		t.Helper()
		h := newHarness(t)
		h.ses.Params = json.RawMessage(params)
		h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
		h.gw.plan = []reply{{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"alpha"}`)}}, {text: "ok"}}
		res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
		require.Len(t, spawnsOf(res.Send), 1)
		return spawnsOf(res.Send)[0].Agent
	}

	child := spawnOne(t, `{"vars":{},"lifetimes":{"researcher":{"max":"20m","idle":"5m","onCrash":"park","maxRetries":3}}}`)
	assert.Equal(t, t0.Add(20*time.Minute), child.MaxLifetimeAt)
	assert.Equal(t, domain.Duration(5*time.Minute), child.Idle)
	life, err := domain.LifetimeOf(child)
	require.NoError(t, err)
	assert.Equal(t, domain.CrashPark, life.OnCrash, "the row carries the pinned module")

	child = spawnOne(t, `{"vars":{},"lifetimes":{"front":{"max":"20m"}}}`)
	assert.Equal(t, t0.Add(domain.DefaultLifetime().Max.D()), child.MaxLifetimeAt, "pinned for another name only: the default")
	assert.Equal(t, domain.Duration(domain.DefaultChildIdle), child.Idle, "no idle declared for the template: the child default (§7.3a)")
	_, stamped := child.Modules[domain.ModuleLifetime]
	assert.False(t, stamped)

	child = spawnOne(t, `{}`)
	assert.Equal(t, t0.Add(domain.DefaultLifetime().Max.D()), child.MaxLifetimeAt, "nothing pinned: the default")
	assert.Equal(t, domain.Duration(domain.DefaultChildIdle), child.Idle)

	child = spawnOne(t, `{"vars":{},"lifetimes":{"researcher":{"max":"20m","onCrash":"retry","maxRetries":3}}}`)
	assert.Equal(t, t0.Add(20*time.Minute), child.MaxLifetimeAt)
	assert.Equal(t, domain.Duration(domain.DefaultChildIdle), child.Idle, "pinned without an idle: the child default")

	// K-41: one pinned key, no max: the child lives the default max, never
	// zero (a child past its lifetime at its spawn)
	child = spawnOne(t, `{"vars":{},"lifetimes":{"researcher":{"retry_wakes":2}}}`)
	assert.Equal(t, t0.Add(domain.DefaultLifetime().Max.D()), child.MaxLifetimeAt, "one pinned key: the default max")
	life, err = domain.LifetimeOf(child)
	require.NoError(t, err)
	assert.Equal(t, 2, life.RetryWakes)
}

// A spawned child takes the caps the session pinned for its definition
// (agents.<name>.caps) after its allowance, if the parent gave one.
func TestSpawnTakesThePinnedCaps(t *testing.T) {
	h := newHarness(t)
	h.ses.Params = json.RawMessage(`{"vars":{},"agent_caps":{"researcher":[{"counter":"model_calls","scope":"actor","thresholds":[{"at":3,"action":"refuse"}]}],"front":[{"counter":"steps","scope":"actor","thresholds":[{"at":9,"action":"stop"}]}]}}`)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"alpha"}`)}}, {text: "ok"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1)
	assert.Equal(t, []domain.Cap{{Counter: domain.CounterModelCalls, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 3, Action: domain.CapRefuse}}}},
		spawnsOf(res.Send)[0].Agent.Caps)
}

func TestSpawnRefusesAnUndeclaredTemplate(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "spawn", `{"template":"hacker","task":"x"}`)}}, {text: "ok"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Empty(t, spawnsOf(res.Send))
	assert.Contains(t, h.journaled()[2].OutputText(), "not one of")
}

func TestReportsPruneAPendingJoin(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.agent.State = json.RawMessage(`{"arbor":{"join":{"id":"j1","children":["k1","k2"],"deadline":"2026-09-30T12:05:00Z"}}}`)
	h.run(h.request(h.turn([]domain.Message{
		{ID: "r", SessionID: "s1", ToAgent: "a1", FromAgent: "k1", Kind: domain.KindChildReport, Seq: 9, Payload: json.RawMessage(`{"text":"done"}`)},
	})))
	res := h.run(h.request(h.turn([]domain.Message{
		{ID: "r", SessionID: "s1", ToAgent: "a1", FromAgent: "k1", Kind: domain.KindChildReport, Seq: 9, Payload: json.RawMessage(`{"text":"done"}`)},
	})))
	join, pending := domain.JoinOf(res.State)
	assert.True(t, pending)
	assert.Equal(t, []string{"k2"}, join.Children, "k1 reported; k2 is still awaited")
}

func TestSetLabelStagesADeclaredMutableLabel(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules["labels"] = json.RawMessage(`{"keys":{"sale_captured":{"type":"boolean","mutable":true},"channel":{"type":"string"}}}`)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "set_label", `{"key":"sale_captured","value":"true"}`), call("c2", "set_label", `{"key":"channel","value":"sms"}`), call("c3", "set_label", `{"key":"sale_captured","value":"maybe"}`)}},
		{text: "ok"},
	}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Equal(t, map[string]string{"sale_captured": "true"}, res.Labels)
	items := h.journaled()
	assert.Contains(t, items[4].OutputText(), "staged")
	assert.Contains(t, items[5].OutputText(), "not one this agent may set")
	assert.Contains(t, items[6].OutputText(), "error")
	var names []string
	for _, tl := range h.gw.requests()[0].Tools {
		names = append(names, tl.Name)
	}
	assert.Contains(t, names, "set_label")
}

// ---- the gateway's events -------------------------------------------------------------------------

func TestFallbacksAndRetractionsAreRecorded(t *testing.T) {
	h := newHarness(t)
	fb := &model.Fallback{From: domain.Served{Provider: "anthropic", Model: "a"}, Reason: "failed", Class: model.ClassTransient, Detail: "503"}
	rt := &model.Retract{From: domain.Served{Provider: "anthropic", Model: "a"}, Text: "The ans", Reason: "failed", Class: model.ClassTransient}
	h.gw.plan = []reply{{
		events: []model.Event{{Type: model.EventTextDelta, Delta: "The ans"}, {Type: model.EventRetract, Retract: rt}, {Type: model.EventFallback, Fallback: fb}},
		deltas: []string{"The answer is 42."}, served: domain.Served{Provider: "responses", Model: "b", Rank: 1},
	}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Equal(t, "The answer is 42.", res.Reply)
	assert.Equal(t, []string{"The ans", "The answer is 42."}, h.deltas, "the client saw both; the retraction tells it which to drop")
	require.Len(t, domain.SentOutbox(res.Send), 1, "by default the client gets the retraction and not the fallback")
	assert.Equal(t, "retract", domain.SentOutbox(res.Send)[0].Kind)
	assert.JSONEq(t, `{"text":"The ans","chars":7,"reason":"failed","epoch":3}`, string(domain.SentOutbox(res.Send)[0].Payload))
	require.Len(t, res.Audit, 2, "the record has both")
	assert.Contains(t, string(res.Audit[0]), "reply.retracted")
	assert.Contains(t, string(res.Audit[1]), "model.fallback")
	assert.Equal(t, 1, res.Served[0].Rank)
}

// The surface decides what leaves the service (model.md §17.5): a gateway
// may pass fallbacks on and withhold retractions; the ledger has both anyway.
func TestEventExposureIsTheSurfaces(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleHTTP] = json.RawMessage(`{"path":"/chat","events":{"fallback":true,"retract":false}}`)
	fb := &model.Fallback{From: domain.Served{Provider: "anthropic", Model: "a"}, Reason: "failed", Class: model.ClassTransient}
	rt := &model.Retract{From: domain.Served{Provider: "anthropic", Model: "a"}, Text: "The ans", Reason: "failed", Class: model.ClassTransient}
	h.gw.plan = []reply{{events: []model.Event{{Type: model.EventRetract, Retract: rt}, {Type: model.EventFallback, Fallback: fb}}, text: "42"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, domain.SentOutbox(res.Send), 1)
	assert.Equal(t, "fallback", domain.SentOutbox(res.Send)[0].Kind)
	assert.JSONEq(t, `{"from":{"provider":"anthropic","model":"a","rank":0},"reason":"failed","class":"transient","epoch":3}`, string(domain.SentOutbox(res.Send)[0].Payload))
	assert.Len(t, res.Audit, 2)

	// an unexposed agent (no delta sink) emits nothing to a client at all
	h = newHarness(t)
	h.agent.Modules[domain.ModuleHTTP] = json.RawMessage(`{"path":"/chat","events":{"fallback":true}}`)
	h.gw.plan = []reply{{events: []model.Event{{Type: model.EventRetract, Retract: rt}, {Type: model.EventFallback, Fallback: fb}}, text: "42"}}
	res = h.run(h.request(h.turn(nil, func(tc *domain.Activation) {
		tc.Deltas = nil
		tc.Batch = []domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}
	})))
	assert.Empty(t, domain.SentOutbox(res.Send))
	assert.Len(t, res.Audit, 2)
}

func TestAGatewayFailureIsTheTurnsFailure(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{err: &model.Error{Provider: "gateway", Class: model.ClassTransient, Message: "no candidate served"}}}
	_, err := h.engine.Run(context.Background(), h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Error(t, err)
	assert.Equal(t, model.ClassTransient, model.ClassOf(err))
	assert.Empty(t, h.checkpoints, "nothing was committed for a call that never answered")
}

// ---- without a runtime -------------------------------------------------------------------------------

func TestWithoutCheckpointsTheEntriesAreReturned(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "done"}}
	tc := h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)}, func(tc *domain.Activation) { tc.Checkpoint = nil; tc.Deltas = nil })
	res := h.run(h.request(tc))
	require.Len(t, res.Entries, 4)
	var items []domain.Item
	for _, raw := range res.Entries {
		var it domain.Item
		require.NoError(t, json.Unmarshal(raw, &it))
		items = append(items, it)
	}
	assert.Equal(t, []string{"user", "function_call", "function_call_result", "assistant"}, kinds(items))
}

func TestActivityIsStampedAroundModelAndToolCalls(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "done"}}
	n := 0
	tc := h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, func(tc *domain.Activation) { tc.Activity = func() { n++ } })
	h.run(h.request(tc))
	assert.GreaterOrEqual(t, n, 4, "every model event and both sides of a tool call")
}

// A model that retries a broken call with the same arguments is stopped
// after MaxRepeatFailures: the call is not made, a block is journaled as
// its result and recorded in the audit, and different arguments still run.
func TestRepeatedIdenticalFailuresAreBlocked(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.MaxRepeatFailures = 2 })
	calls := 0
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{{Name: "flaky", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, _ domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			calls++
			if strings.Contains(string(args), "good") {
				return json.RawMessage(`"fine"`), nil
			}
			return nil, errors.New("kaboom")
		}}}
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "flaky", `{"q":"bad"}`)}},
		{calls: []domain.Item{call("c2", "flaky", `{ "q" : "bad" }`)}}, // the same arguments, spaced differently
		{calls: []domain.Item{call("c3", "flaky", `{"q":"bad"}`), call("c4", "flaky", `{"q":"good"}`)}},
		{text: "gave up"},
	}
	res := h.run(req)
	assert.Equal(t, "gave up", res.Reply)
	assert.Equal(t, 3, calls, "two failures ran, the third identical call was blocked, the different one ran")
	items := h.journaled()
	var results []string
	for _, it := range items {
		if it.Kind() == domain.ItemFunctionCallResult {
			results = append(results, it.CallID+": "+it.OutputText())
		}
	}
	require.Len(t, results, 4)
	assert.Contains(t, results[0], "kaboom")
	assert.Contains(t, results[1], "kaboom")
	assert.Contains(t, results[2], "blocked")
	assert.Contains(t, results[2], "c3")
	assert.Contains(t, results[3], "fine")
	blocked := 0
	for _, a := range res.Audit {
		if strings.Contains(string(a), "guardrail.block") {
			blocked++
			assert.Contains(t, string(a), `"call_id":"c3"`)
		}
	}
	assert.Equal(t, 1, blocked, "the block is in the record")
}

type agentsFn func(id string) (domain.Agent, error)

func (f agentsFn) GetAgent(_ context.Context, id string) (domain.Agent, error) { return f(id) }
func (f agentsFn) ListAgents(context.Context, string) ([]domain.Agent, error)  { return nil, nil }

// agentList is an Agents over a fixed set of rows.
type agentList []domain.Agent

func (l agentList) GetAgent(_ context.Context, id string) (domain.Agent, error) {
	for _, a := range l {
		if a.ID == id {
			return a, nil
		}
	}
	return domain.Agent{}, domain.NotFound("agent", id)
}

func (l agentList) ListAgents(_ context.Context, sessionID string) ([]domain.Agent, error) {
	var out []domain.Agent
	for _, a := range l {
		if a.SessionID == sessionID {
			out = append(out, a)
		}
	}
	return out, nil
}

// A child in a peer group has send and broadcast without a subagents module
// of its own; broadcast stages one peer message per open member of the
// group, never to itself, never outside the group (§7.3b).
func TestBroadcastReachesEveryOpenPeerInTheGroup(t *testing.T) {
	rows := agentList{
		{ID: "a1", SessionID: "s1", ParentID: "p0", Granted: []domain.Address{domain.PeersAddress("research")}, Status: domain.AgentRunning},
		{ID: "id-2", SessionID: "s1", ParentID: "p0", Granted: []domain.Address{domain.PeersAddress("research")}, Status: domain.AgentRunning},
		{ID: "id-3", SessionID: "s1", ParentID: "p0", Granted: []domain.Address{domain.PeersAddress("research")}, Status: domain.AgentClosed},
		{ID: "id-6", SessionID: "s1", ParentID: "p0", Granted: []domain.Address{domain.PeersAddress("research")}, Status: domain.AgentClosing},
		{ID: "id-4", SessionID: "s1", ParentID: "p0", Granted: []domain.Address{domain.PeersAddress("other")}, Status: domain.AgentRunning},
		{ID: "id-5", SessionID: "s2", ParentID: "p9", Granted: []domain.Address{domain.PeersAddress("research")}, Status: domain.AgentRunning},
		{ID: "p0", SessionID: "s1", Status: domain.AgentRunning},
	}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.ParentID, h.agent.Granted = "p0", []domain.Address{domain.PeersAddress("research")}
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "broadcast", `{"group":"research","text":"anyone seen the DNS report?"}`)}},
		{calls: []domain.Item{call("c2", "broadcast", `{"group":"other","text":"psst"}`)}},
		{text: "asked around"},
	}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, messagesOf(res.Send), 1, "one open peer besides me")
	assert.Equal(t, domain.KindPeerMsg, messagesOf(res.Send)[0].Kind)
	assert.Equal(t, "id-2", messagesOf(res.Send)[0].ToAgent)
	assert.JSONEq(t, `{"text":"anyone seen the DNS report?","group":"research"}`, string(messagesOf(res.Send)[0].Payload))
	req := h.gw.requests()[0]
	names := map[string]bool{}
	for _, tl := range req.Tools {
		names[tl.Name] = true
	}
	assert.True(t, names["send"] && names["broadcast"], "a peer has send and broadcast")
	assert.False(t, names["spawn"], "but no spawn without the module")
	items := h.journaled()
	assert.Contains(t, items[len(items)-2].OutputText(), "not your group", "a group you are not in is an error the model sees")
	var outputs []string
	for _, it := range items {
		if out := it.OutputText(); out != "" {
			outputs = append(outputs, out)
		}
	}
	require.NotEmpty(t, outputs)
	assert.Contains(t, outputs[0], `"sent":1`, "the reply counts the members reached")
	assert.Contains(t, outputs[0], `"id-2"`)
}

// A parent may broadcast to a group it granted; the members are its
// children in that group.
func TestParentBroadcastsToAGroupItGranted(t *testing.T) {
	rows := agentList{
		{ID: "a1", SessionID: "s1", Status: domain.AgentRunning},
		{ID: "id-1", SessionID: "s1", ParentID: "a1", Granted: []domain.Address{domain.PeersAddress("research")}, Status: domain.AgentRunning},
		{ID: "id-2", SessionID: "s1", ParentID: "a1", Granted: []domain.Address{domain.PeersAddress("research")}, Status: domain.AgentRunning},
		{ID: "id-3", SessionID: "s1", ParentID: "a1", Status: domain.AgentRunning},
	}
	h := newHarness(t, func(c *loop.Config) { c.Agents = rows })
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher","peers":"research"}]}`)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "broadcast", `{"group":"research","text":"wrap up in five minutes"}`)}},
		{text: "told them"},
	}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, messagesOf(res.Send), 2)
	to := []string{messagesOf(res.Send)[0].ToAgent, messagesOf(res.Send)[1].ToAgent}
	assert.ElementsMatch(t, []string{"id-1", "id-2"}, to)
	for _, m := range messagesOf(res.Send) {
		assert.Equal(t, domain.KindPeerMsg, m.Kind)
	}
}

// A template with a checkup schedules the parent's first look at the child
// with the spawn; a due checkup renders the child's state for the model and
// schedules the next while the child runs; once the child has reported or
// closed, a checkup says nothing and schedules nothing.
func TestCheckupsRollWhileTheChildRuns(t *testing.T) {
	child := domain.Agent{ID: "id-1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentRunning, State: domain.UpdateAgentState(nil, func(s *domain.AgentState) { s.Phase = "digging" }), TurnCount: 2, Subtree: domain.Meter{domain.CounterCostMicros: 1500}, LeaseHolder: "node-b"}
	child.Projection = domain.ProjectAgent(child.State) // a checkup reads what the child shows
	last := t0.Add(-90 * time.Second)
	child.LastTurnAt = &last
	h := newHarness(t, func(c *loop.Config) {
		c.Agents = agentsFn(func(id string) (domain.Agent, error) {
			if id == child.ID {
				return child, nil
			}
			return domain.Agent{}, domain.NotFound("agent", id)
		})
	})
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher","checkup":"30s"}]}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"alpha"}`)}}, {text: "spawned"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1)
	require.Len(t, messagesOf(res.Send), 1, "the first checkup")
	cp, ok := domain.IsCheckup(messagesOf(res.Send)[0])
	require.True(t, ok)
	assert.Equal(t, spawnsOf(res.Send)[0].Agent.ID, cp.Child)
	assert.Equal(t, 30, cp.EverySeconds)
	assert.Equal(t, t0.Add(30*time.Second), messagesOf(res.Send)[0].DeliverAt)
	assert.Equal(t, "a1", messagesOf(res.Send)[0].ToAgent, "a self-wake")

	// the checkup comes due: the child is still running
	h.gw.plan = []reply{{text: "still going"}}
	h.checkpoints = nil
	res = h.run(h.request(h.turn([]domain.Message{{ID: "w", SessionID: "s1", ToAgent: "a1", FromAgent: "a1", Kind: domain.KindWake, Seq: 5,
		Payload: mustJSONT(t, domain.CheckupPayload{Kind: domain.WakeCheckup, Child: child.ID, Template: child.DefinitionURN, EverySeconds: 30}), DeliverAt: t0, CreatedAt: t0}})))
	req := h.gw.requests()[len(h.gw.requests())-1]
	text := req.Items[len(req.Items)-1].Text()
	assert.Contains(t, text, "checkup on child id-1")
	assert.Contains(t, text, "running, phase digging, 2 turns, last turn 1m30s ago, spent $0.0015, a turn is in flight")
	require.Len(t, messagesOf(res.Send), 1, "the next checkup is scheduled")
	next, ok := domain.IsCheckup(messagesOf(res.Send)[0])
	require.True(t, ok)
	assert.Equal(t, child.ID, next.Child)
	assert.Equal(t, t0.Add(30*time.Second), messagesOf(res.Send)[0].DeliverAt)

	// the child closed: the checkup is stale
	child.Status = domain.AgentClosed
	h.gw.plan = []reply{{text: "ok"}}
	res = h.run(h.request(h.turn([]domain.Message{{ID: "w2", SessionID: "s1", ToAgent: "a1", FromAgent: "a1", Kind: domain.KindWake, Seq: 6,
		Payload: mustJSONT(t, domain.CheckupPayload{Kind: domain.WakeCheckup, Child: child.ID, EverySeconds: 30}), DeliverAt: t0, CreatedAt: t0}})))
	req = h.gw.requests()[len(h.gw.requests())-1]
	for _, it := range req.Items {
		assert.NotContains(t, it.Text(), "checkup on child", "a stale checkup says nothing")
	}
	assert.Empty(t, messagesOf(res.Send), "and schedules nothing")
}

func mustJSONT(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}

// A child's event satisfies a pending join as a failure and reaches the
// model with its provenance.
func TestAChildEventPrunesTheJoin(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.agent.State = json.RawMessage(`{"arbor":{"join":{"id":"j1","children":["k1","k2"],"deadline":"2026-09-30T12:05:00Z"}}}`)
	child := domain.Agent{ID: "k1", SessionID: "s1", ParentID: "a1", DefinitionURN: "care:researcher:1", Status: domain.AgentClosing}
	ev := domain.Message{ID: "e1", Seq: 9, SessionID: "s1", ToAgent: "a1", FromAgent: "k1", Kind: domain.KindChildEvent, DeliverAt: t0, CreatedAt: t0,
		Payload: domain.ChildEventPayload(child, domain.ChildEvent{Event: domain.ChildEventParked, ExitReason: "terminated", Error: "destructive call in flight"})}
	res := h.run(h.request(h.turn([]domain.Message{ev})))
	join, pending := domain.JoinOf(res.State)
	assert.True(t, pending)
	assert.Equal(t, []string{"k2"}, join.Children, "k1 is no longer awaited")
	req := h.gw.requests()[0]
	assert.Equal(t, "[event from child k1] parked (terminated): destructive call in flight", req.Items[len(req.Items)-1].Text())
}

type countingSteps struct {
	loop.Steps
	calls int
}

func (c *countingSteps) LoadSteps(ctx context.Context, agentID string, epoch int64) ([]domain.TurnStep, error) {
	c.calls++
	return c.Steps.LoadSteps(ctx, agentID, epoch)
}

// The context cache (model.md §9): the first activation walks the journal,
// the next reads the cached window and loads only the epoch since; the
// model sees the same history either way, and a crashed epoch is carried by
// the resume, never by the cache.
func TestTheContextCacheSparesTheJournalWalk(t *testing.T) {
	counter := &countingSteps{}
	h := newHarness(t, func(c *loop.Config) { counter.Steps = c.Steps; c.Steps, c.ActorLedgers = counter, nil })
	for i := 1; i <= 6; i++ {
		h.commit(fmt.Sprintf(`[{"type":"message","role":"user","content":"q%d"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a%d"}]}]`, i, i), true)
	}
	// cold: the walk
	h.run(h.request(h.turn([]domain.Message{h.msg(20, domain.KindUserMsg, `{"text":"now"}`)})))
	cold := counter.calls
	assert.GreaterOrEqual(t, cold, 6, "a cold activation reads every epoch")
	seen := texts(h.gw.requests()[0].Items)

	// the next activation: the epoch that just ran is the only read
	h.commit(`[{"type":"message","role":"user","content":"q7"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a7"}]}]`, true)
	counter.calls = 0
	h.run(h.request(h.turn([]domain.Message{h.msg(21, domain.KindUserMsg, `{"text":"again"}`)})))
	assert.Equal(t, 1, counter.calls, "hot: one LoadSteps, for the epoch since the cache")
	warm := texts(h.gw.requests()[1].Items)
	assert.Equal(t, append(seen[:len(seen)-1], "q7", "a7", "again"), warm, "the same history, plus what happened since")

	// a stale cache (an activation nothing cached for) is no worse than cold
	require.NoError(t, h.eph.Del(context.Background(), domain.ContextKey("s1", "a1")))
	counter.calls = 0
	h.run(h.request(h.turn([]domain.Message{h.msg(22, domain.KindUserMsg, `{"text":"cold again"}`)})))
	assert.GreaterOrEqual(t, counter.calls, 7)
}

// spawn writes the template's peer group on the child, and send stages a
// peer message the store will judge.
func TestSpawnGrantsPeersAndSendStagesAPeerMessage(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher","peers":"research"}]}`)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"alpha"}`)}},
		{calls: []domain.Item{call("c2", "send", `{"to":"id-1","text":"focus on DNS"}`), call("c3", "send", `{"to":"","text":"x"}`)}},
		{text: "sent"},
	}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1)
	assert.Equal(t, []domain.Address{domain.PeersAddress("research")}, spawnsOf(res.Send)[0].Agent.Granted)
	assert.Equal(t, []domain.Address{domain.PeersAddress("research")}, spawnsOf(res.Send)[0].Grant, "the spawn send grants the group")
	require.Len(t, messagesOf(res.Send), 1)
	assert.Equal(t, domain.KindPeerMsg, messagesOf(res.Send)[0].Kind)
	assert.Equal(t, "id-1", messagesOf(res.Send)[0].ToAgent)
	assert.JSONEq(t, `{"text":"focus on DNS"}`, string(messagesOf(res.Send)[0].Payload))
	items := h.journaled()
	assert.Contains(t, items[len(items)-2].OutputText(), "required", "the empty send is an error the model sees")

	// a peer message is rendered with its sender
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{{ID: "p", SessionID: "s1", ToAgent: "a1", FromAgent: "id-1", Kind: domain.KindPeerMsg, Seq: 7, Payload: json.RawMessage(`{"text":"DNS looks fine"}`), DeliverAt: t0, CreatedAt: t0}})))
	req := h.gw.requests()[len(h.gw.requests())-1]
	assert.Equal(t, "[message from id-1] DNS looks fine", req.Items[len(req.Items)-1].Text())
}

// The join's deadline wake is staged when the join is made; when every child
// reports first, the join is cleared and the wake arrives stale. It must not
// cost a model call (the parent would answer the same question twice).
func TestAStaleJoinWakeDoesNotWakeTheModel(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.agent.State = json.RawMessage(`{"turns":1}`) // the join was met and cleared in an earlier turn
	stale := domain.Message{ID: "w", SessionID: "s1", ToAgent: "a1", FromAgent: "a1", Kind: domain.KindWake, Seq: 12,
		Payload: json.RawMessage(`{"kind":"join-timeout","join":"j-old","text":"join timed out"}`)}
	res := h.run(h.request(h.turn([]domain.Message{stale})))
	assert.Empty(t, h.gw.requests(), "no model call for a wake that means nothing any more")
	assert.Equal(t, "", res.Reply)
	assert.Equal(t, domain.ExitCompleted, res.Exit)
	assert.Nil(t, res.State, "state untouched")
	require.NotEmpty(t, res.Audit)
	assert.Contains(t, string(res.Audit[0]), "join.stale_wake")

	// Alongside real content the wake is simply dropped: the model sees the message, not the wake.
	h.gw.plan = []reply{{text: "hi"}}
	h.run(h.request(h.turn([]domain.Message{stale, h.msg(13, domain.KindUserMsg, `{"text":"hello"}`)})))
	require.Len(t, h.gw.requests(), 1)
	for _, it := range h.gw.requests()[0].Items {
		assert.NotContains(t, it.Text(), "join timed out")
	}

	// A wake for the join that is pending still wakes the model.
	h.agent.State = json.RawMessage(`{"arbor":{"join":{"id":"j-live","children":["k1"],"deadline":"2026-09-30T12:05:00Z"}}}`)
	h.gw.plan = []reply{{text: "sorry, no report"}}
	live := stale
	live.Payload = json.RawMessage(`{"kind":"join-timeout","join":"j-live","text":"join timed out"}`)
	res = h.run(h.request(h.turn([]domain.Message{live})))
	assert.Len(t, h.gw.requests(), 2)
	_, pending := domain.JoinOf(res.State)
	assert.False(t, pending, "the timeout clears the join")
}

// A child's cap_reached (the kernel's, through its spawn binding) reaches
// the parent's model in words, never numbers (§10.3).
func TestAChildsCapReachedReadsInWords(t *testing.T) {
	h := newHarness(t)
	body, err := json.Marshal(domain.CapReached{Counter: domain.CounterCostMicros, Scope: domain.CapSubtree, Actor: "k1", At: 5000, Spent: 5120, Action: domain.CapStop})
	require.NoError(t, err)
	ev := domain.Message{ID: "e1", Seq: 9, SessionID: "s1", ToAgent: "a1", FromAgent: "k1", Kind: domain.MessageKind(domain.TypeCapReached), DeliverAt: t0, CreatedAt: t0, Payload: body}
	h.run(h.request(h.turn([]domain.Message{ev})))
	text := h.gw.requests()[0].Items[len(h.gw.requests()[0].Items)-1].Text()
	assert.Equal(t, "[event from child k1] k1's subtree cap on cost_micros was reached (stop)", text)
	assert.NotContains(t, text, "5000")
	assert.NotContains(t, text, "5120")
}

// A loop built without CallTimers is refused: they carry a model call's
// heartbeat and deadline, and an engine without them would cancel a silent
// call at the watchdog's stall and leave a hung one unbounded.
func TestALoopWithoutCallTimersIsRefused(t *testing.T) {
	var cfg loop.Config
	newHarness(t, func(c *loop.Config) { cfg = *c }) // a config New accepts
	cfg.CallTimers = nil
	_, err := loop.New(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "CallTimers")
}
