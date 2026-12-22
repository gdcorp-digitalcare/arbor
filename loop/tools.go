package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// ToolSource offers tools to an agent: the node's registry (built-ins, MCP
// servers, a company registry) resolved against the bundle's selectors.
// The engine adds the bundle's own sandbox tools and the platform tools its
// host modules call for.
type ToolSource interface {
	Tools(ctx context.Context, agent domain.Agent, selectors []string) ([]domain.LoopTool, error)
}

// ContextSource is a tool source that also adds text to an agent's dynamic
// tail (a resource module's index, docs/2026-10-04-design-resource.md §1): asked on
// every model call, never journaled; "" adds nothing. An error is logged
// and that call runs without the text.
type ContextSource interface {
	Context(ctx context.Context, agent domain.Agent) (string, error)
}

// Timers is where the engine's own waits come from (the wait tool).
type Timers interface {
	After(d time.Duration) <-chan time.Time
}

// Definitions resolves an agent definition by URN in the session's pinned
// definition (domain.Definition): what spawn needs to build a child from a
// template. PinnedDefinitions is the one the node uses.
type Definitions interface {
	Definition(s domain.Session, urn string) (domain.AgentDef, error)
}

// PinnedDefinitions reads a definition from the tree the session pinned
// (domain.ManifestOf), never from the catalog; the parsed tree is kept per
// build (a build is immutable, and an overlay never writes the manifest: it
// goes over the revision's document, whose pins are the params). The zero
// value is ready.
type PinnedDefinitions struct {
	mu    sync.Mutex
	cache map[string]domain.Manifest // app + "/" + build digest
}

// Definition is the definition urn names ("app:name:release") in s's tree.
func (p *PinnedDefinitions) Definition(s domain.Session, urn string) (domain.AgentDef, error) {
	app, name, _, err := domain.ParseDefinitionURN(urn)
	if err != nil {
		return domain.AgentDef{}, err
	}
	if app != s.App {
		return domain.AgentDef{}, domain.NotFound("agent_definition", urn)
	}
	key := s.App + "/" + s.Build
	p.mu.Lock()
	m, ok := p.cache[key]
	p.mu.Unlock()
	if !ok || s.Build == "" {
		if m, err = domain.ManifestOf(s); err != nil {
			return domain.AgentDef{}, err
		}
		p.mu.Lock()
		if p.cache == nil || len(p.cache) >= 256 {
			p.cache = map[string]domain.Manifest{}
		}
		if s.Build != "" {
			p.cache[key] = m
		}
		p.mu.Unlock()
	}
	def, ok := m.Agents[name]
	if !ok {
		return domain.AgentDef{}, domain.NotFound("agent_definition", urn)
	}
	return def, nil
}

// callHandle is the loop's domain.ToolCall: the recorder every tool gets,
// and the call's own effects bucket, on which the engine's platform tools (spawn,
// join, close, send, set_label, notes, memory, skills, supervisor.*) stage
// their effects. A platform tool reaches it through the handle it is
// called with (stepBuilder.stageWith), never through its context.
type callHandle struct {
	*domain.ToolCallRecorder
	stage *effects
	run   *run

	// undo is what the handle changed in the run itself (the agent's
	// state, the journal's placeholders), and onDropped what the code it
	// was handed to asked to hear; both run when the loop drops the
	// attempt (drop)
	mu        sync.Mutex
	undo      []func()
	onDropped []func()
}

var _ domain.DroppableCall = (*callHandle)(nil)

// OnDropped implements domain.DroppableCall.
func (h *callHandle) OnDropped(f func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.onDropped = append(h.onDropped, f)
}

// remember keeps an undo of a change the handle made to the run; called
// with the run's lock held, as the undo runs.
func (h *callHandle) remember(f func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.undo = append(h.undo, f)
}

// drop undoes what the attempt changed in the run, newest first, then
// tells whoever asked: the loop drops a failed attempt it tries again.
func (h *callHandle) drop() {
	h.mu.Lock()
	undo, told := h.undo, h.onDropped
	h.undo, h.onDropped = nil, nil
	h.mu.Unlock()
	h.run.b.mu.Lock()
	for i := len(undo) - 1; i >= 0; i-- {
		undo[i]()
	}
	h.run.b.mu.Unlock()
	for _, f := range told {
		f()
	}
}

// table is the tools a turn may call, by name: every tool the activation
// resolved, of which the toolset decides what the model is offered on each
// call (progressive loading) and the guards what may run (guardrails).
type table struct {
	order  []string
	tools  map[string]domain.LoopTool
	set    *toolset  // nil: every tool is offered
	skills *skillset // nil: the agent has no skills
	rails  *guards   // nil: no policy
	// external are the tools a session's intercepts apply to (the
	// registry's and the bundle's, a skill's own: intercept.go); fork is a
	// fork's record (fork.go), nil unless the session is a fork.
	external map[string]bool
	// modules are the declared modules' tools (memory, artifacts, search):
	// platform tools a program may still call (program.go).
	modules map[string]bool
	fork    *forkState
	// prev is the tool set the agent's last committed model call was
	// offered, which the first call of this activation diffs against
	// (tools_changed); prevKnown says it is known.
	prev      []domain.ToolRef
	prevKnown bool
	// failures are this turn's failed calls by tool + sha256(args): the
	// repeated-failure guard (MaxRepeatFailures).
	failures map[string]int
}

func newTable() *table {
	return &table{tools: map[string]domain.LoopTool{}, failures: map[string]int{}}
}

func (t *table) add(tools ...domain.LoopTool) {
	for _, tool := range tools {
		tool = clientByArg(tool) // a client tool addressed per call holds itself (held.go)
		if _, dup := t.tools[tool.Name]; !dup {
			t.order = append(t.order, tool.Name)
		}
		t.tools[tool.Name] = tool
	}
}

// drop removes the tool of that name.
func (t *table) drop(name string) {
	if _, ok := t.tools[name]; !ok {
		return
	}
	delete(t.tools, name)
	t.order = slices.DeleteFunc(t.order, func(n string) bool { return n == name })
}

func (t *table) get(name string) (domain.LoopTool, bool) {
	tool, ok := t.tools[name]
	return tool, ok
}

func (t *table) list() []domain.LoopTool {
	out := make([]domain.LoopTool, 0, len(t.order))
	for _, n := range t.order {
		out = append(out, t.tools[n])
	}
	return out
}

// offered is what the model is offered on the next call, in table order.
func (t *table) offered() []domain.LoopTool {
	out := make([]domain.LoopTool, 0, len(t.order))
	for _, n := range t.order {
		if t.set.offers(n) && t.skills.offers(n) {
			out = append(out, t.tools[n])
		}
	}
	return out
}

func schema(props map[string]any, required ...string) json.RawMessage {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	raw, _ := json.Marshal(s)
	return raw
}

func mustJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		raw, _ = json.Marshal(map[string]string{"error": err.Error()})
	}
	return raw
}

// maxWait bounds the wait tool so a model cannot park a turn forever.
const maxWait = 120

// builtins are the harmless in-process tools every agent has: get_time, and
// with Config.DemoTools the demo pair, echo and wait (a slow read-only tool
// that exists so failover can be demonstrated mid-tool-call).
func (e *Engine) builtins() []domain.LoopTool {
	tools := []domain.LoopTool{
		{Name: "get_time", Description: "Returns the current time in RFC 3339.", Parameters: schema(map[string]any{}),
			Annotations: domain.ToolAnnotations{ReadOnly: true},
			Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
				return mustJSON(map[string]string{"now": e.cfg.Clock.Now().UTC().Format(time.RFC3339)}), nil
			}},
	}
	if !e.cfg.DemoTools {
		return tools
	}
	return append(tools,
		domain.LoopTool{Name: "echo", Description: "Returns its input text unchanged.",
			Parameters:  schema(map[string]any{"text": map[string]any{"type": "string"}}, "text"),
			Annotations: domain.ToolAnnotations{ReadOnly: true, Idempotent: true},
			Call: func(_ context.Context, _ domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(args, &in)
				return mustJSON(map[string]string{"text": in.Text}), nil
			}},
		domain.LoopTool{Name: "wait", Description: "Waits the given number of seconds (max 120) and returns. Use when asked to wait or pause.",
			Parameters:  schema(map[string]any{"seconds": map[string]any{"type": "integer"}}, "seconds"),
			Annotations: domain.ToolAnnotations{ReadOnly: true, Idempotent: true},
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					Seconds int `json:"seconds"`
				}
				_ = json.Unmarshal(args, &in)
				n := min(max(in.Seconds, 0), maxWait)
				select {
				case <-e.cfg.Timers.After(time.Duration(n) * time.Second):
					return mustJSON(map[string]int{"waited_seconds": n}), nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}},
	)
}

// toolErr is a refusal as the model reads it: a domain error's reason
// without its code.
func toolErr(err error) error {
	if de := domain.As(err); de != nil && domain.HasCode(err, "req.invalid") {
		return errors.New(de.Reason)
	}
	return err
}

// labelsConfig is the `labels` host module on an agent row: the specs the
// definition declared through .labels().
type labelsConfig struct {
	Keys map[string]domain.LabelSpec `json:"keys"`
}

// labelTool is set_label, offered when the agent declares a mutable label.
// The change is staged; the commit applies it (model.md §5).
func (r *run) labelTool() ([]domain.LoopTool, error) {
	cfg, ok, err := domain.ModuleConfig[labelsConfig](r.agent.Modules, "labels")
	if err != nil {
		return nil, fmt.Errorf("labels module: %w", err)
	}
	if !ok {
		return nil, nil
	}
	var mutable []string
	for k, spec := range cfg.Keys {
		if spec.Mutable {
			mutable = append(mutable, k)
		}
	}
	if len(mutable) == 0 {
		return nil, nil
	}
	sort.Strings(mutable)
	return []domain.LoopTool{{
		Name:        "set_label",
		Description: "Sets one of this session's labels (one of: " + strings.Join(mutable, ", ") + ") to a value. Labels are searchable marks on the session; they never change your behavior.",
		Parameters:  schema(map[string]any{"key": map[string]any{"type": "string", "enum": mutable}, "value": map[string]any{"type": "string"}}, "key", "value"),
		Annotations: domain.ToolAnnotations{Idempotent: true},
		Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			var in struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			}
			_ = json.Unmarshal(args, &in)
			spec, declared := cfg.Keys[in.Key]
			if !declared || !spec.Mutable {
				return nil, fmt.Errorf("label %q is not one this agent may set", in.Key)
			}
			if ok, code, msg := spec.Check(in.Value); !ok {
				return nil, fmt.Errorf("label %q: %s (%s)", in.Key, msg, code)
			}
			r.b.stageWith(call, func(s *effects) {
				if s.labels == nil {
					s.labels = map[string]string{}
				}
				s.labels[in.Key] = in.Value
			})
			return mustJSON(map[string]any{"key": in.Key, "value": in.Value, "staged": true}), nil
		},
	}}, nil
}
