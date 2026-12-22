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
	"github.com/loaapp/arbor/module"
	artmod "github.com/loaapp/arbor/module/artifacts"
	artstore "github.com/loaapp/arbor/module/artifacts/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

// artModules is the artifacts module reached the way the root reaches a
// module (loop.Modules): its tools get the loop's handle as the step
// (domain.StepCall: emit, the module's key of the state, the journal's
// placeholder), its window text the agent as the turn has it.
type artModules struct {
	m    *artmod.Module
	decl module.Declared
}

// build makes the module over the harness's kernel store.
// artKernel is what the artifacts module reads, over the harness's
// kernel: sessions, and no app settings (no catalog here).
type artKernel struct{ domain.Sessions }

func (artKernel) GetAppSettings(_ context.Context, app string) (domain.AppSettings, error) {
	return domain.AppSettings{}, domain.NotFound("app_settings", app)
}

func (x *artModules) build(t *testing.T, kernel artmod.Kernel, clock domain.Clock, decl string) {
	t.Helper()
	x.m = artmod.New(artmod.Deps{Store: artstore.New(), Blobs: memory.NewArtifactStore(), Kernel: kernel, Clock: clock})
	d, err := x.m.Declare(json.RawMessage(decl))
	require.NoError(t, err)
	x.decl = d
}

func (x *artModules) scope(a domain.Agent) module.ActorScope {
	var st map[string]json.RawMessage
	_ = json.Unmarshal(a.State, &st)
	return module.ActorScope{Session: module.SessionRef{ID: a.SessionID, App: domain.AppOf(a)}, Actor: a.ID,
		Definition: domain.DefinitionName(a), Parent: a.ParentID, Kind: domain.DefinitionAgent, Modules: a.Modules, State: st[artmod.Name]}
}

func (x *artModules) Tools(_ context.Context, a domain.Agent, _ []string) ([]domain.LoopTool, error) {
	var out []domain.LoopTool
	for _, t := range x.m.For(x.scope(a), x.decl).Tools() {
		t := t
		out = append(out, domain.LoopTool{Name: t.Name, Description: t.Description, Parameters: t.Parameters, Annotations: t.Annotations,
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				info := module.CallInfo{CallID: call.ID(), Session: x.scope(a).Session, Actor: a.ID, Handle: call}
				sc, ok := call.(domain.StepCall)
				if !ok {
					return nil, domain.Internal("the loop's handle is not a step's", nil)
				}
				info.Emit = func(typ string, body json.RawMessage) error { sc.Emit(typ, body); return nil }
				info.State = sc.State(artmod.Name)
				info.UpdateState = func(fn func(json.RawMessage) (json.RawMessage, error)) error { return sc.UpdateState(artmod.Name, fn) }
				info.Journal = sc.JournalAs
				return t.Call(ctx, info, args)
			}})
	}
	return out, nil
}

func (x *artModules) Context(ctx context.Context, a domain.Agent) (string, error) {
	return x.m.For(x.scope(a), x.decl).Context(ctx)
}

func (x *artModules) CallMethod(context.Context, domain.Agent, string, string, string, json.RawMessage) (json.RawMessage, error) {
	return nil, domain.NotFound("module_method", "none")
}

// An agent's artifact tools through the loop: a write's artifact_written
// commits with the call's result on the agent's outbox, for no member; a
// pin is the agent's state, committed with the pin's result (a resumed
// turn finds it) and seen by the window on the very next call; a read's
// content is the model's for the turn, the journal keeps a placeholder.
func TestModuleToolsReachTheStep(t *testing.T) {
	arts := &artModules{}
	h := newHarness(t, func(cfg *loop.Config) { cfg.Modules = arts })
	arts.build(t, artKernel{h.coord}, h.clock, `{"kinds":{"lore":{"search":"lexical"}}}`)
	h.agent.Modules = map[string]json.RawMessage{"artifacts": json.RawMessage(`{"kinds":["lore"],"write":["lore"],"max_pins":1}`)}
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "artifact_write", `{"kind":"lore","name":"mill","content":"an old mill by the river"}`)}},
		{calls: []domain.Item{call("c2", "artifact_pin", `{"kind":"lore","name":"mill"}`)}},
		{calls: []domain.Item{call("c3", "read", `{"ref":"lore/mill"}`)}},
		{text: "done"},
	}
	var states []json.RawMessage
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, func(tc *domain.Activation) {
		inner := tc.Checkpoint
		tc.Checkpoint = func(ctx context.Context, st domain.Step, opts ...domain.CheckpointOpts) error {
			states = append(states, st.State)
			return inner(ctx, st, opts...)
		}
	})))

	var written []domain.LedgerEventInput
	for _, c := range h.checkpoints {
		for _, ev := range c.events {
			if ev.Kind == artmod.EventWritten {
				written = append(written, ev)
			}
		}
	}
	require.Len(t, written, 1, "the write's entry, once")
	assert.Contains(t, string(written[0].Payload), `"agent_id":"a1"`)

	var pinned json.RawMessage
	for _, st := range states {
		if st != nil {
			pinned = st
		}
	}
	require.NotNil(t, pinned, "the pin committed with its call's result")
	assert.JSONEq(t, `{"pinned":[{"kind":"lore","name":"mill"}]}`, string(stateKey(t, pinned, "artifacts")))
	assert.JSONEq(t, `{"pinned":[{"kind":"lore","name":"mill"}]}`, string(stateKey(t, res.State, "artifacts")), "and rides the final state")

	reqs := h.gw.requests()
	require.Len(t, reqs, 4)
	assert.NotContains(t, strings.Join(systemTexts(reqs[1].Items), "\n"), "[artifact: lore/mill@1]", "before the pin: the index only")
	assert.Contains(t, strings.Join(systemTexts(reqs[2].Items), "\n"), "[artifact: lore/mill@1]\nan old mill by the river", "the next call sees the pinned document")

	assert.Contains(t, h.resultOf("c3"), `"kind":"artifact"`, "the journal keeps a placeholder")
	assert.NotContains(t, h.resultOf("c3"), `"content"`, "not the read itself")
}

func stateKey(t *testing.T, state json.RawMessage, key string) json.RawMessage {
	t.Helper()
	var obj map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(state, &obj))
	return obj[key]
}

// A host module's counters on a tool call (domain.StepCall.Count, arbor:http's
// http_calls) commit with the call's result, beside what the call cost.
func TestAToolsCountersCommitWithItsResult(t *testing.T) {
	counted := domain.LoopTool{Name: "billing.lookup", Parameters: json.RawMessage(`{"type":"object"}`),
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			sc, ok := call.(domain.StepCall)
			if !ok {
				return nil, domain.Internal("the loop's handle is not a step's", nil)
			}
			sc.Count(domain.HTTPMeter("billing", 10, 912))
			return json.RawMessage(`"ok"`), nil
		}}
	h := newHarness(t, func(c *loop.Config) { c.Sources = []loop.ToolSource{source{[]domain.LoopTool{counted}}} })
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "billing.lookup", `{}`)}}, {text: "done"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.ToolSelectors = []string{"billing.*"}
	h.run(req)
	var total domain.Meter
	for _, c := range h.checkpoints {
		total = total.Plus(c.meter)
	}
	assert.Equal(t, int64(1), total.Get("http_calls"))
	assert.Equal(t, int64(912), total.Get("http_bytes_in.billing"))
	assert.Equal(t, int64(1), total.Get(domain.CounterToolCalls), "and the call is still a tool call")
}
