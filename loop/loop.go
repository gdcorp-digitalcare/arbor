// Package loop is the loop engine (model.md §6 "Where the loop lives"): the
// Go component behind domain.LoopRunner that owns everything between "here
// is the batch" and "here is the reply". It assembles the context window
// from the journal, calls the model through the gateway, dispatches the
// tools the model asks for, checkpoints after every model response and
// every tool result so a crash resumes exactly, drains messages that arrive
// mid-turn, and records what served each call and what it cost.
//
// The engine is stateless per turn. Every run rebuilds its request from
// committed rows: the journal is the truth, and a node holds nothing an
// agent needs between turns.
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/telemetry"
)

// Generator serves model calls under a policy: the model gateway.
type Generator interface {
	Generate(ctx context.Context, policy domain.ModelPolicy, req model.Request) iter.Seq2[model.Event, error]
}

// Steps loads committed journal rows: the coordination store.
type Steps interface {
	LoadSteps(ctx context.Context, agentID string, epoch int64) ([]domain.TurnStep, error)
}

// Agents reads a child's row for a checkup (§7.3a) and the session's rows
// for a broadcast (§7.3b); the coordination store satisfies it. Nil renders
// checkups without the child's state and makes broadcast an error.
type Agents interface {
	GetAgent(ctx context.Context, id string) (domain.Agent, error)
	ListAgents(ctx context.Context, sessionID string) ([]domain.Agent, error)
}

// Modules is the node's resource modules (docs/2026-10-04-design-resource.md) as an
// agent reaches them: the tools and the window text of the modules its app
// declares, and their methods, which the loop's own features call (the
// supervisor's notes go through the memory module's write). A module's tools
// are platform tools: they may take a reserved name (remember, recall,
// forget), which no bundle or registry tool may.
type Modules interface {
	ToolSource
	ContextSource
	// CallMethod runs a module's method as the agent, idempotent on callID.
	CallMethod(ctx context.Context, agent domain.Agent, module, method, callID string, args json.RawMessage) (json.RawMessage, error)
}

// ContextCache holds the assembled history of an agent through its last
// complete epoch (model.md §9) under domain.ContextKey, so an activation
// reads one epoch instead of walking the journal. Never authoritative: a
// miss costs a walk. Any domain.EphemeralStore satisfies it as it stands.
type ContextCache interface {
	Set(ctx context.Context, key domain.Key, value []byte, ttl time.Duration, now time.Time) error
	Get(ctx context.Context, key domain.Key, now time.Time) ([]byte, bool, error)
}

// Config is what an engine is built from. Generator, Steps, Clock, IDs and
// Timers are required; the rest is optional. The ephemeral seams are
// separate so a host may give the engine one without the other; the node
// passes its EphemeralStore as both.
type Config struct {
	Generator Generator
	Steps     Steps
	// ActorLedgers reads an agent's own ledger (domain.ActorLedgers) when
	// the host binds no reader to the turn (Activation.Ledger): the history
	// walk, the unfinished turn and the loop's notes read it. Nil: the
	// journal is loaded an epoch at a time (Steps), and a host that binds
	// no reader resumes nothing.
	ActorLedgers domain.ActorLedgers
	Agents       Agents
	Modules      Modules      // the resource modules; nil: none (no remember, no notes)
	ContextCache ContextCache // the history cache; nil walks the journal every activation
	// Ledger reads the session's ledger events (the supervisor's reads of
	// the session); nil: none.
	Ledger     domain.SessionLedger
	Artifacts  domain.ArtifactStore // where large tool results go (§9); nil keeps previews only
	ToolPricer price.ToolPricer     // prices tool calls that did not report their own cost; nil = unpriced
	// Exchanges receives every model call as made (domain.Exchange): the
	// request sent and the response that came back. The sink that sets
	// Exchange.Ref (the artifact sink) makes the ref ride the call's cost
	// record. Nil records nothing.
	Exchanges domain.ExchangeSink
	// ExchangeRecords reads a session's recorded exchanges back: a replay
	// fork answers its model calls from its origin's (replay.go). Nil: a
	// replay branches at its first call.
	ExchangeRecords domain.ExchangeReader
	Definitions     Definitions  // what spawn builds children from
	Sources         []ToolSource // the tool registry
	Clock           domain.Clock
	IDs             domain.IDGen
	// Random is the node's injected source of randomness, handed to every
	// tool call (ToolCall.Random); nil draws from domain.NewRandom.
	Random domain.Random
	Timers Timers
	// CallTimers are the timers a model call in flight is watched on: its
	// heartbeat to the turn's activity and its deadline (model.strategy.call_timeout,
	// callwatch.go). They are not Timers, which a test may fire at once: a
	// call's deadline that fired at once would cut every call. Required (New
	// refuses a nil one).
	CallTimers Timers
	Tracer     trace.Tracer
	Logger     *slog.Logger
	// Metrics records every model call's tokens and latency and every tool
	// call by outcome with its latency (telemetry.Metrics); nil records
	// nothing. The gateway counts the calls and their cost itself.
	Metrics *telemetry.Metrics

	// Base is the model policy of an agent whose session pinned none.
	Base domain.ModelConfig
	// MaxCalls bounds the model calls of one turn; default 25.
	MaxCalls int
	// Window is how many journal items of prior turns the model sees;
	// default 40.
	Window int
	// MaxEpochs bounds the journal walk; default 200.
	MaxEpochs int
	// MaxMemory bounds an agent's working-memory index (§9); default 50.
	// The context module's max_memory overrides it per agent.
	MaxMemory int
	// MaxRepeatFailures is how many times one tool may fail on identical
	// arguments in a turn before the loop stops calling it and journals a
	// block instead (a guardrail against a model that retries a broken call
	// forever); default 3.
	MaxRepeatFailures int
	// MaxParallelTools bounds how many of one model response's tool calls
	// run at once (they run together, Promise.all style, and are journaled
	// in call order once every one has settled); default 8. One runs them
	// one after another.
	MaxParallelTools int
	// DemoTools offers echo and wait to every agent. They exist for demos
	// and failover tests (a slow read-only tool to kill a node under); a
	// real model wastes calls on them, so they are off by default. get_time
	// is always offered.
	DemoTools bool
	// MaxExchangeBytes bounds the request of one recorded exchange: a larger
	// one is recorded with its oldest items dropped ("truncated": true);
	// default 4 MB.
	MaxExchangeBytes int
	// ExchangesOTel is what the call span carries of each model call under
	// the OpenTelemetry GenAI conventions (telemetry.GenAIAttributes):
	// metadata (the default: model, parameters, usage, cost, finish, error),
	// content (metadata plus the prompt and the reply, each cut to a cap) or
	// off. Independent of Exchanges: the span is stamped with no sink.
	ExchangesOTel telemetry.GenAIMode
	// Knob reads a live setting of the node (domain.TunableKeys) by key:
	// loop.max_calls and loop.max_parallel_tools are read at the start of
	// every turn and override MaxCalls and MaxParallelTools when they hold
	// a positive integer. Nil runs the values above.
	Knob func(key string) string
	// ApprovalTimeout is how long a call that needs approval waits for its
	// answer before it is treated as denied (held.go); default
	// domain.DefaultApprovalTimeout (1h).
	ApprovalTimeout time.Duration
	// Searcher ranks tools for tool_search under progressive loading;
	// nil = domain.LexicalToolSearch.
	Searcher domain.ToolSearcher
	// Strategies are the context strategies an agent's context module may
	// name (model.md §9 "Context strategy"), by name; "default" is
	// DefaultStrategy unless this registers another under it.
	Strategies map[string]domain.ContextStrategy
}

// Defaults.
const (
	DefaultMaxCalls          = 25
	DefaultWindow            = 40
	DefaultMaxRepeatFailures = 3
	DefaultMaxEpochs         = 200
	DefaultMaxParallelTools  = 8
)

// Engine implements domain.LoopRunner.
type Engine struct {
	cfg Config
}

var _ domain.LoopRunner = (*Engine)(nil)

// New builds an engine.
func New(cfg Config) (*Engine, error) {
	switch {
	case cfg.Generator == nil:
		return nil, errors.New("loop: Config.Generator is required")
	case cfg.Steps == nil:
		return nil, errors.New("loop: Config.Steps is required")
	case cfg.Clock == nil, cfg.IDs == nil, cfg.Timers == nil:
		return nil, errors.New("loop: Config.Clock, IDs and Timers are required")
	case cfg.CallTimers == nil:
		// without them a model call in flight has no heartbeat and no
		// deadline: the watchdog cancels a silent call and nothing bounds a
		// hung one (callwatch.go)
		return nil, errors.New("loop: Config.CallTimers is required")
	}
	if cfg.MaxCalls <= 0 {
		cfg.MaxCalls = DefaultMaxCalls
	}
	if cfg.Window <= 0 {
		cfg.Window = DefaultWindow
	}
	if cfg.MaxEpochs <= 0 {
		cfg.MaxEpochs = DefaultMaxEpochs
	}
	if cfg.Tracer == nil {
		cfg.Tracer = noop.NewTracerProvider().Tracer("arbor.loop")
	}
	if cfg.Random == nil {
		cfg.Random = domain.NewRandom()
	}
	if cfg.MaxRepeatFailures == 0 {
		cfg.MaxRepeatFailures = DefaultMaxRepeatFailures
	}
	if cfg.MaxMemory <= 0 {
		cfg.MaxMemory = DefaultMaxMemory
	}
	if cfg.MaxParallelTools <= 0 {
		cfg.MaxParallelTools = DefaultMaxParallelTools
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.MaxExchangeBytes <= 0 {
		cfg.MaxExchangeBytes = DefaultMaxExchangeBytes
	}
	if cfg.ExchangesOTel == "" {
		cfg.ExchangesOTel = telemetry.GenAIMetadata
	}
	return &Engine{cfg: cfg}, nil
}

// knobInt is a positive integer knob (Config.Knob), or def.
func (e *Engine) knobInt(key string, def int) int {
	if e.cfg.Knob == nil {
		return def
	}
	if v, err := strconv.Atoi(e.cfg.Knob(key)); err == nil && v > 0 {
		return v
	}
	return def
}

func (r *run) facets() []attribute.KeyValue { return r.facetSet().Attributes() }

// voicesFor is the speaker naming of a root whose definition admits more
// than one participant role (model.md §4 "Participants"): names from the
// session's participants, present or not (history outlives a leave). nil
// for a child, a single-role root (the default: the principal alone), or a
// definition the engine cannot resolve.
func (e *Engine) voicesFor(a domain.Agent, s domain.Session) *voices {
	if a.ParentID != "" || e.cfg.Definitions == nil {
		return nil
	}
	def, err := e.cfg.Definitions.Definition(s, a.DefinitionURN)
	if err != nil || len(def.Participants) < 2 {
		return nil
	}
	v := &voices{names: map[string]string{}}
	for _, p := range s.Participants {
		if p.Name != "" {
			v.names[p.ID] = p.Name
		}
	}
	return v
}

// batch is the turn's messages as the hooks left them (Turn.Batch when the
// host passed none).
func (r *run) batch() []domain.Message {
	if r.req.Messages != nil {
		return r.req.Messages
	}
	return r.req.Turn.Batch
}

// wakingRole is the role of the first user message in the batch that names
// its speaker: the turn's participant.role facet, or "".
func wakingRole(batch []domain.Message) string {
	for _, m := range batch {
		if s := speakerOf(m); s != nil {
			return s.Role
		}
	}
	return ""
}

// metricDims are the agent's metric dimensions: its app and definition,
// and the node, release and revision the runtime put in the context's
// facets.
func (r *run) metricDims(ctx context.Context) telemetry.Dims {
	f := telemetry.FacetsFrom(ctx)
	return telemetry.Dims{Node: f.NodeID, App: domain.AppOf(r.agent), Definition: r.agent.DefinitionURN, Release: f.BundleRelease, Revision: f.BundleRevision, Ingress: f.Ingress, Kind: f.SessionKind}
}

func (r *run) facetSet() telemetry.Facets {
	a := r.agent
	return telemetry.Facets{SessionID: a.SessionID, SessionKind: string(r.req.Turn.Session.Kind), AgentID: a.ID, AgentParentID: a.ParentID, DefinitionURN: a.DefinitionURN,
		Phase: domain.AgentStateOf(a.State).Phase, Epoch: a.Epoch, Identity: r.req.Turn.Identity.Subject, ParticipantRole: wakingRole(r.batch())}
}

// unreserved drops the tools that would take a reserved platform tool's
// name (domain.ReservedToolName): the platform's guarantees (spawn's commit,
// cap and duplicate guard, send's recipient check) live in its own tools,
// so nothing from a registry or a bundle may replace one.
func (r *run) unreserved(ctx context.Context, tools []domain.LoopTool, origin string) []domain.LoopTool {
	out := tools[:0:0]
	for _, t := range tools {
		if domain.ReservedToolName(t.Name) {
			_, platform := r.tools.get(t.Name)
			r.b.audit(map[string]any{"event": "tools.reserved_shadow", "tool": t.Name, "origin": origin, "platform": platform})
			r.log.WarnContext(ctx, "a tool named like a platform tool is dropped", slog.String("tool", t.Name), slog.String("origin", origin))
			continue
		}
		out = append(out, t)
	}
	return out
}

// warnUnresolvedSelectors flags a `.tools()` selector that matched nothing
// in the node's tool registry (the soak rerun, 2026-10-02): a care app's
// `.tools('dns.*', 'billing.lookup')` resolved to no tool on this node and
// nothing said so, so the front told the customer it "cannot look up DNS"
// with nothing in the ledger to explain why. The model is never told why a
// selector is empty (it is node config, not the bundle's business); the
// operator is, every activation, cheaply: a Warn and an audit row.
func (r *run) warnUnresolvedSelectors(ctx context.Context, resolved []domain.LoopTool) {
	var unresolved []string
	for _, sel := range r.req.ToolSelectors {
		matched := false
		for _, t := range resolved {
			if domain.MatchSelector(sel, t.Name) {
				matched = true
				break
			}
		}
		if !matched {
			unresolved = append(unresolved, sel)
		}
	}
	if len(unresolved) == 0 {
		return
	}
	r.b.audit(map[string]any{"event": "tools.unresolved", "selectors": unresolved})
	r.log.WarnContext(ctx, "tool selector matched nothing in the registry", slog.Any("selectors", unresolved))
}

// buildTools assembles the activation's tool table: platform tools first,
// then the registry's, then the bundle's own. A later tool with the same
// name replaces an earlier one, so a bundle may shadow a harmless built-in
// (get_time, echo, wait); the platform's capability tools are reserved
// (domain.ReservedToolName, model.md §6): a registry or bundle tool of such
// a name is dropped with a tools.reserved_shadow audit and the platform's
// stays. The toolset decides what of it each model call is offered
// (request), the guards what of it may run (execute).
func (r *run) buildTools(ctx context.Context) error {
	r.tools.add(r.e.builtins()...)
	sub, err := r.subagentTools()
	if err != nil {
		return err
	}
	r.tools.add(sub...)
	r.tools.add(r.peerTools(ctx)...)
	var mods []domain.LoopTool
	if r.e.cfg.Modules != nil {
		// the modules' tools are platform tools (reserved names are theirs)
		var err error
		if mods, err = r.e.cfg.Modules.Tools(ctx, r.agent, r.req.ToolSelectors); err != nil {
			return fmt.Errorf("loop: modules: %w", err)
		}
	}
	memory := r.memoryTools(mods)
	r.tools.modules = map[string]bool{}
	for _, t := range memory {
		r.tools.modules[t.Name] = true
	}
	r.tools.add(memory...)
	labels, err := r.labelTool()
	if err != nil {
		return err
	}
	r.tools.add(labels...)
	r.tools.add(r.statusTools()...)
	r.tools.add(r.endSessionTools()...)
	r.tools.add(r.supervisorTools()...)
	r.tools.add(r.programTools(ctx)...)
	registry := map[string]domain.LoopTool{} // what the selectors resolved
	r.tools.external = map[string]bool{}
	for _, t := range memory {
		// a module's tool with effects outside the session (the coding
		// module's ws_ tools) is recorded as the registry's are
		if t.Recorded {
			r.tools.external[t.Name] = true
		}
	}
	var fromRegistry []domain.LoopTool // every selector match, even one the bundle's own later shadows
	for _, src := range r.e.cfg.Sources {
		if src == nil {
			continue
		}
		tools, err := src.Tools(ctx, r.agent, r.req.ToolSelectors)
		if err != nil {
			return fmt.Errorf("loop: tool source: %w", err)
		}
		tools = r.unreserved(ctx, tools, "registry")
		r.tools.add(tools...)
		for _, t := range tools {
			registry[t.Name] = t
			r.tools.external[t.Name] = true
			fromRegistry = append(fromRegistry, t)
		}
	}
	r.warnUnresolvedSelectors(ctx, fromRegistry)
	own := r.unreserved(ctx, r.req.Tools, "bundle")
	r.tools.add(own...)
	for _, t := range own {
		delete(registry, t.Name) // the bundle's own are always offered
		r.tools.external[t.Name] = true
	}
	// What the model is offered per call (skills, progressive loading) and
	// what may run (guardrails) decorate the table.
	r.setupSkills(ctx)
	r.withholdTools(ctx)
	if err := r.setupToolset(registry); err != nil {
		return err
	}
	r.setupGuards(registry)
	return nil
}

// consume turns a batch of inbox messages into pending user items and notes
// what they mean for a pending join.
func (r *run) consume(ctx context.Context, msgs []domain.Message) {
	quiet := r.closedAfterReport(msgs) // before noteConsumed marks this batch
	r.noteConsumed(msgs)
	if r.esc != nil {
		r.esc.hear(msgs)
	}
	for i, m := range msgs {
		if m.Kind == domain.KindTerminate {
			continue // the host handles termination; the model is not told
		}
		if quiet[i] {
			// a reported child's close: nothing for the model (§7.3a)
			r.b.audit(map[string]any{"event": "child.closed_after_report", "child": m.FromAgent, "seq": m.Seq})
			continue
		}
		if cp, ok := domain.IsCheckup(m); ok {
			if item, ok := r.checkup(ctx, nil, m, cp); ok {
				r.conv.pending = append(r.conv.pending, item)
			}
			continue
		}
		if p, ok := domain.IsRetryWake(m); ok {
			// the runtime's retry after a provider outage: the batch it
			// re-delivers is the content; the wake itself is not shown
			r.b.audit(map[string]any{"event": "retry.wake", "attempt": p.Attempt, "reason": p.Reason})
			continue
		}
		it := userItem(m)
		if m.Kind == domain.KindUserMsg {
			it = r.withArtifactRefs(ctx, m, it)
		}
		r.conv.pending = append(r.conv.pending, it)
	}
	// A child's report is admitted through the context strategy as it is
	// consumed (strategy.go), so a turn that journals it without a model
	// call journals what the strategy admitted, never the whole report.
	r.admitReports(ctx)
}

// the runtime parks on it at once

// addCost sums costs. Two priced costs add; any unpriced part leaves the
// total unpriced, since an unknown plus a number is unknown.
func addCost(a, b domain.Cost) domain.Cost {
	switch {
	case a.Source == "":
		return b
	case !a.Priced || !b.Priced:
		return domain.Unpriced()
	}
	return domain.Cost{Priced: true, Source: a.Source, SheetVersion: a.SheetVersion,
		Total: a.Total + b.Total, Input: a.Input + b.Input, Output: a.Output + b.Output,
		CacheRead: a.CacheRead + b.CacheRead, CacheWrite: a.CacheWrite + b.CacheWrite, Reasoning: a.Reasoning + b.Reasoning, Tools: a.Tools + b.Tools}
}

// prepareTools builds the activation's tool table (a prepare stage).
func prepareTools(ctx context.Context, r *run, _ *domain.ModelPolicy) error {
	return r.buildTools(ctx)
}

// intakeConsume turns the kept batch into pending user items (an intake
// stage: always, a pass's reports included).
func intakeConsume(ctx context.Context, r *run, in *intake) decision {
	r.consume(ctx, in.kept)
	return decision{}
}
