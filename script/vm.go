package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/grafana/sobek"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// Protocol between the loader and the bundle (sdk/src/runtime.ts):
//
//	__arbor_app.default : Bundle
//	  .manifest()                      -> object (manifest v2)
//	  .activate(name, host)            -> Activation
//	Activation
//	  .instructions : string           literal, "prompt:<source>:<id>[@ref]", or "var:<NAME>"
//	  .defaults     : object
//	  .hooks        : string[]         hook names with at least one hook
//	  .receive(messagesJSON)           -> Promise<'{}' | '{"failed":true}'>
//	                                      once per step, an actor's receive
//	                                      too (actor.go): the agent's own
//	                                      handles boot and terminate
//	  .tools()                         -> JSON [{name, description, params,
//	                                      output?, hooks?, mock?}]
//	  .callTool(name, argsJSON)        -> Promise<JSON> (the handler alone)
//	  .beforeTool(name, argsJSON)      -> Promise<JSON> (the arguments the
//	                                      handler, or its answer, gets)
//	  .afterTool(name, resultJSON, argsJSON) -> Promise<JSON> (the result
//	                                      the model reads); the loop runs
//	                                      them around the handler or around
//	                                      an answer in its place
//	                                      (docs/2026-10-21-design-eval.md §5.6)
//	host (built here)
//	  .session, .agent : JSON strings
//	  .effect(kind, payloadJSON)       -> JSON (sync; stages an effect.
//	                                      "event" {kind, payload} is ctx.event:
//	                                      a hook's rides the step's Events, a
//	                                      tool handler's its call's handle,
//	                                      domain.ToolCall; "progress" is a
//	                                      tool handler's ctx.progress)
//	  .call(op, argsJSON)              -> Promise<JSON> (async host ops:
//	                                      scratch.*, module.call (a resource
//	                                      module's method), llm.text, and
//	                                      "loop": the model loop)
//	  .log(level, msg, attrsJSON)
//	  .journal(entryJSON)              appends a transcript entry
//	require("arbor:<name>")            host modules (modules.go), resolved
//	                                   while the bundle evaluates and gone
//	                                   afterwards; one that needs a grant
//	                                   throws unless the session pinned it
//	                                   (SessionParams.Imports)
//
// Everything crossing the boundary is a JSON string. An agent's receive runs
// report, beforeTurn, turn(ctx, next), and afterTurn in the sandbox; next()
// reaches back through the "loop" host op, which runs the LoopRunner on the
// node, so a middleware in the bundle can wrap the loop.
//
// Concurrency: one goroutine owns the VM for a drive (callAsync); every host
// operation runs on its own goroutine and posts its settlement to the
// activation's event loop (evloop.go, bridge.go), which the owner drains.
// Operations a hook starts together run together; the loop runner's tool
// calls reach the sandbox through the same loop (callOnLoop).

// GlobalName is the global the bundle must define (esbuild --global-name).
const GlobalName = "__arbor_app"

// ErrActivationClosed is returned by a turn stepped after its final step or
// after a failure: the activation and its VM are gone.
var ErrActivationClosed = errors.New("script: activation closed")

// activation is one agent bound to one VM for one turn.
type activation struct {
	app     *App
	tc      domain.Activation
	ctx     context.Context // the current step's ctx, for delta streaming from effects
	step    int             // the current step's number (turn.step on ctx.log lines)
	log     *slog.Logger
	vm      *sobek.Runtime
	act     *sobek.Object
	fx      *effects
	loop    *eventLoop
	gate    sync.RWMutex // see gatedCheckpoint
	cancels *cancels
	handles *Handles
	// mu serializes VM entries (the owner's and, for the step's effects,
	// the loop runner's bookkeeping in runLoop).
	mu sync.Mutex
	// stateMu guards drive and closed, which host functions read while mu
	// is held by the entry they run in.
	stateMu sync.Mutex
	drive   context.Context // the ctx of the drive in progress; host operations start under it
	closed  bool
	// scope is the async context of the JS now running: the tool call whose
	// handler it is, or nil in hook code. The VM's async context tracker
	// carries it across awaits (see callScope).
	scope *callScope

	// received are the ids of the messages this turn took beyond its
	// batch: an unfinished turn's (actor.go) and what the loop drained
	// (turn.go); with the batch, what the step's timers output drops
	// (withdraw.go).
	received []string

	// actor is set for an actor() definition: the host runs its receive
	// (actor.go), with no loop machinery in the way.
	actor bool
	// recorded is what an unfinished turn's recorded calls returned
	// (ctx.call), in order, for a resumed turn to replay (actor.go).
	recorded []recordedCall
	// hostRecords is the unfinished turn's host entries (hostcall.go), by
	// module and key, for a resumed turn's host calls to return; hostN
	// counts each key's calls in this turn.
	hostRecords map[string][]*hostRecord
	hostN       map[string]int
	// resumes says the turn resumes an unfinished one (actor.go): whether
	// it passes is the loop's to read (loop.passes answers no)
	resumes bool
	// icpt is the session's table for the sandbox's cutpoints
	// (intercept.go), read at the first module or http call.
	icpt *sandboxIntercepts
	// batch is the batch the step's receive runs over (journalFirst).
	batch []domain.Message

	name          string // definition name
	instructions  string // resolved: var: and prompt: references replaced by the pinned text
	defaults      json.RawMessage
	toolSelectors []string
	hooks         map[string]bool
	// reply is the definition's typed final reply (domain.ReplyDecl):
	// the loop is handed it, and every final reply emitted is held to it
	// (effects.emit). Nil: the reply is text.
	reply *domain.ReplyDecl
}

// newRuntime builds an empty sandbox: nothing ambient, the injected clock
// behind Date.now() and the injected Random behind Math.random() so both
// are deterministic in tests.
func (l *Loader) newRuntime() *sobek.Runtime {
	vm := sobek.New()
	vm.SetTimeSource(l.opts.Clock.Now)
	if r := l.opts.Random; r != nil {
		vm.SetRandSource(func() float64 { return domain.Float64(r) })
	}
	return vm
}

// loadBundle evaluates the program in vm, with the host modules linked for
// the duration, and returns the app object it defines. pinned decides the
// modules a session may resolve (nil: all, for the build).
func (a *App) loadBundle(ctx context.Context, vm *sobek.Runtime, host *ModuleHost, pinned func(string) bool) (*sobek.Object, error) {
	err := a.loader.opts.Modules.link(vm, host, pinned, func() error {
		return guard(ctx, vm, func() error {
			_, err := vm.RunProgram(a.program)
			return err
		})
	})
	if err != nil {
		return nil, fmt.Errorf("script: evaluate bundle: %w", a.mapStack(jsErr(err)))
	}
	ns := vm.Get(GlobalName)
	if ns == nil || sobek.IsUndefined(ns) || sobek.IsNull(ns) {
		return nil, domain.Invalid("bundle defines no app", domain.FieldDetail("artifact", "no_global", "the bundle must define the global "+GlobalName))
	}
	appObj := ns.ToObject(vm)
	if d := appObj.Get("default"); d != nil && !sobek.IsUndefined(d) && !sobek.IsNull(d) {
		appObj = d.ToObject(vm)
	}
	if err := checkAllowList(ctx, vm, a.loader.allowCheck, appObj); err != nil {
		return nil, err
	}
	return appObj, nil
}

// loadHost is the module host of a VM with no activation behind it (the
// build extracting a manifest): modules build, but nothing drives a promise.
func (l *Loader) loadHost(vm *sobek.Runtime) *ModuleHost {
	return &ModuleHost{
		VM: vm, Log: l.opts.Log, Clock: l.opts.Clock, IDs: l.opts.IDs, Handles: NewHandles(),
		Async: func(func(context.Context) (any, error)) *sobek.Promise {
			p, _, reject := vm.NewPromise()
			_ = reject(vm.NewGoError(errors.New("host operations are unavailable while the bundle loads")))
			return p
		},
		Cost: func(context.Context, string, int64) {}, // no activation to commit it to
	}
}

// ExtractManifest evaluates a bundle and returns the manifest its app
// declares. The build step uses it; the runtime never does.
func ExtractManifest(ctx context.Context, l *Loader, artifact []byte) (json.RawMessage, error) {
	prg, err := sobek.Compile("bundle.js", string(artifact), true)
	if err != nil {
		return nil, domain.Invalid("bundle does not compile", domain.FieldDetail("artifact", "compile", err.Error()))
	}
	app := &App{loader: l, program: prg}
	vm := l.newRuntime()
	appObj, err := app.loadBundle(ctx, vm, l.loadHost(vm), nil)
	if err != nil {
		return nil, err
	}
	fn, ok := sobek.AssertFunction(appObj.Get("manifest"))
	if !ok {
		return nil, domain.Invalid("bundle app has no manifest()", domain.FieldDetail("artifact", "protocol", "export default bundle({...}) is required"))
	}
	var out json.RawMessage
	err = guard(ctx, vm, func() error {
		v, err := fn(appObj)
		if err != nil {
			return err
		}
		out, err = stringify(vm, v)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("script: manifest(): %w", jsErr(err))
	}
	return out, nil
}

// activate evaluates the bundle in a fresh VM and binds the agent named by
// the turn's definition URN to a host object.
func (a *App) activate(ctx context.Context, tc domain.Activation) (*activation, error) {
	_, name, _, err := domain.ParseDefinitionURN(tc.Agent.DefinitionURN)
	if err != nil {
		return nil, err
	}
	def, ok := a.Manifest.Agents[name]
	if !ok {
		return nil, domain.NotFound("agent_definition", tc.Agent.DefinitionURN)
	}
	loop := newEventLoop()
	loop.guard = func(ctx context.Context) (context.Context, context.CancelFunc) {
		return a.loader.opts.WithTimeout(ctx, a.loader.opts.HookTimeout)
	}
	act := &activation{
		app: a, tc: tc, vm: a.loader.newRuntime(), name: name, reply: def.Reply,
		loop: loop, cancels: newCancels(), handles: NewHandles(),
		log: a.loader.opts.Log.With(
			slog.String(string(telemetry.KeySessionID), tc.Session.ID),
			slog.String(string(telemetry.KeyAgentID), tc.Agent.ID),
			slog.String(string(telemetry.KeyDefinitionURN), tc.Agent.DefinitionURN),
			slog.Int64(string(telemetry.KeyTurnEpoch), tc.Agent.Epoch)),
	}
	loop.hung = func(ctx context.Context, inflight int) {
		act.log.WarnContext(ctx, "host operations outlived their cancel and the hook deadline; the turn ends without them",
			slog.Int("in_flight", inflight))
	}
	act.fx = newEffects(act, name)
	act.vm.SetAsyncContextTracker(scopeTracker{act})
	// A session's seed (params.seed, model.md §2.12 "Intercepts") seeds
	// Math.random for the activation, keyed by the definition, the epoch
	// and the step it starts at, so a replay's draws repeat under one seed
	// on any node; without one the node's source stands (newRuntime).
	if seed, ok := domain.SeedOf(tc.Session.Params); ok {
		r := domain.SeededFor(seed, name, "math.random", strconv.FormatInt(tc.Agent.Epoch, 10), strconv.Itoa(tc.StepNumber()))
		act.vm.SetRandSource(func() float64 { return domain.Float64(r) })
	}
	// The session pinned its bundle's imports at creation, as it pins vars:
	// the declaration is the grant, and a refused one never made a session.
	pinned := sessionParams(tc.Session).Imports
	appObj, err := a.loadBundle(ctx, act.vm, act.moduleHost(), func(name string) bool { return slices.Contains(pinned, name) })
	if err != nil {
		return nil, err
	}
	if sel, ok, err := domain.ModuleConfig[toolsConfig](def.Modules, "tools"); err != nil {
		return nil, err
	} else if ok {
		act.toolSelectors = sel.Select
	}

	host, err := act.hostObject()
	if err != nil {
		return nil, err
	}
	activate, ok := sobek.AssertFunction(appObj.Get("activate"))
	if !ok {
		return nil, domain.Invalid("bundle app has no activate()", domain.FieldDetail("artifact", "protocol", "the bundle must be built with @arbor/sdk"))
	}
	var raw string
	var hasReceive bool
	err = guard(ctx, act.vm, func() error {
		v, err := activate(appObj, act.vm.ToValue(name), host)
		if err != nil {
			return err
		}
		act.act = v.ToObject(act.vm)
		if k := act.act.Get("kind"); k != nil && k.String() == domain.DefinitionActor {
			// An actor (actor()): its own receive, no loop to configure.
			// Read here, under the guard: a forged bundle's getter runs.
			act.actor, act.hooks = true, map[string]bool{}
			_, hasReceive = sobek.AssertFunction(act.act.Get("receive"))
			return nil
		}
		raw = act.act.Get("instructions").String()
		if act.defaults, err = stringify(act.vm, act.act.Get("defaults")); err != nil {
			return err
		}
		var hooks []string
		if err := act.vm.ExportTo(act.act.Get("hooks"), &hooks); err != nil {
			return fmt.Errorf("activation.hooks: %w", err)
		}
		act.hooks = map[string]bool{}
		for _, h := range hooks {
			act.hooks[h] = true
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("script: activate %s: %w", tc.Agent.DefinitionURN, a.mapStack(jsErr(err)))
	}
	if act.actor != def.IsActor() {
		return nil, domain.Invalid("bundle and manifest disagree on a definition's kind",
			domain.FieldDetail("agents."+name+".kind", "mismatch", fmt.Sprintf("the manifest says %s, the bundle's activation an actor: %v", def.DefinitionKind(), act.actor)))
	}
	if act.actor {
		if !hasReceive {
			return nil, domain.NoReceive(name)
		}
		act.fx.actor = true
		return act, nil
	}
	if act.instructions, err = resolveInstructions(raw, tc.Session); err != nil {
		return nil, err
	}
	return act, nil
}

// currentState is the agent's state as of this point in the turn: what a
// hook staged this step (a.fx.state), or the committed row's otherwise. The
// hook's view of ctx.agent and the loop's starting state are both built
// from it, so one does not clobber the other within a turn (script/turn.go
// runLoop feeds it to the loop; script/effects.go absorb layers the loop's
// own result back on top of it).
func (a *activation) currentState() json.RawMessage {
	if len(a.fx.state) > 0 {
		return a.fx.state
	}
	return a.tc.Agent.State
}

// meter is the activation's view of the meter: the runtime's, or one over
// the agent and session rows when the caller gave none.
func (a *activation) meter() *domain.MeterView {
	if a.tc.Meter != nil {
		return a.tc.Meter
	}
	return domain.NewMeterView(a.tc.Agent, nil, a.tc.Session)
}

// moduleHost is what host modules build against in this activation.
func (a *activation) moduleHost() *ModuleHost {
	opts := a.app.loader.opts
	return &ModuleHost{VM: a.vm, Log: a.log, Clock: opts.Clock, IDs: opts.IDs, Handles: a.handles, Async: a.async, Cost: a.moduleCost,
		Session: &a.tc.Session, Manifest: &a.app.Manifest, Calls: &HostCalls{a: a}}
}

// moduleCost is ModuleHost.Cost: an arbor:* module's own cost record on the
// step (§1 "Extension cost"), landing beside a hook's ctx.cost the same way
// (effects.addExtCost). Safe whether the module called it synchronously (the
// VM's own goroutine, already inside enter()'s a.mu) or from within an
// Async op (another goroutine): addExtCost has its own lock, so this must
// not go through withFX, which takes a.mu and would deadlock the first
// case. A negative report is dropped.
func (a *activation) moduleCost(_ context.Context, name string, micros int64) {
	if micros < 0 {
		return
	}
	a.fx.addExtCost(name, domain.Priced(micros, domain.CostReported, ""))
}

// async bridges fn under the drive in progress. With no drive (the bundle
// is loading) nothing would ever settle the promise, so it is rejected.
func (a *activation) async(fn func(context.Context) (any, error)) *sobek.Promise {
	a.stateMu.Lock()
	drive := a.drive
	a.stateMu.Unlock()
	if drive == nil {
		p, _, reject := a.vm.NewPromise()
		_ = reject(a.vm.NewGoError(errors.New("host operations run inside a hook; none is running")))
		return p
	}
	return a.bridge(drive, fn)
}

func (a *activation) setDrive(ctx context.Context) {
	a.stateMu.Lock()
	a.drive = ctx
	a.stateMu.Unlock()
}

// close ends the activation: operations still in flight are cancelled and
// no further drive is accepted. The runtime never steps a turn after its
// final step or a failure; turn.Step closes there.
func (a *activation) close() {
	a.stateMu.Lock()
	a.closed = true
	a.stateMu.Unlock()
	a.cancels.cancelAll()
	a.mu.Lock()
	a.handles.Drop()
	a.mu.Unlock()
}

func (a *activation) isClosed() bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.closed
}

// withFX runs f over the step's effects from a goroutine that is not the
// owner, serialized against VM entries.
func (a *activation) withFX(f func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f()
}

// callScope is the async context of one tool call. Handlers interleave on
// the one VM, so "the tool now running" is not a fact of the activation;
// what a handler reports as ctx.cost lands on the scope its code runs in,
// before and after its awaits alike.
type callScope struct {
	// call is the loop's handle for the call: a handler's ctx.event
	// records on it, its ctx.progress reports through it, and its
	// ctx.cost total is reported on it when the handler returns.
	call domain.ToolCall
	cost *int64
	// hold is what the handler returned instead of a result
	// (ctx.needsApproval, ctx.pending): the call is held, not finished.
	hold *domain.Hold
	// moduleCalls counts the handler's ctx.use(...).call()s: the call's
	// number in the tool call is part of its id.
	moduleCalls int
	// hostN counts the handler's host calls by module and key
	// (HostCalls.Site).
	hostN map[string]int
	// undo is how to take back what the handler staged on the step's
	// effects, one per effect (attempt.go): run when the loop drops the
	// attempt.
	undo []func()
	// sent is what the handler staged that rides the call (take), handed
	// to the call's handle when it returns (hand); fx is the effects it
	// was taken from (their handed list keeps it for the step's reads).
	sent []domain.Send
	fx   *effects
}

// held is the scope's hold, read under the activation's lock (a host call
// sets it off the VM's goroutine, HostCalls.Hold).
func (s *callScope) held(a *activation) *domain.Hold {
	var h *domain.Hold
	a.withFX(func() { h = s.hold })
	return h
}

// apply runs a call-scoped effect: hold, callInfo, callToken.
func (s *callScope) apply(kind string, payload json.RawMessage) (json.RawMessage, error) {
	switch kind {
	case "hold":
		var in struct {
			Reason      domain.HoldReason `json:"reason"`
			Prompt      string            `json:"prompt"`
			Correlation string            `json:"correlation"`
			Timeout     *domain.Duration  `json:"timeout"`
			// To is an approval's addressee (ctx.needsApproval(reason, { to })).
			To *domain.CallAddressee `json:"to"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("hold: %w", err)
		}
		var err error
		switch in.Reason {
		case domain.HoldApproval:
			err = s.call.NeedsApproval(in.Prompt)
			if in.To != nil {
				err = domain.ApprovalFrom(*in.To, in.Prompt)
			}
		case domain.HoldExternal:
			var d time.Duration
			if in.Timeout != nil {
				d = in.Timeout.D()
			}
			if strings.TrimSpace(in.Correlation) == "" {
				return nil, errors.New("pending: correlation is required (what names the job)")
			}
			err = s.call.Pending(in.Correlation, d)
		default:
			return nil, fmt.Errorf("hold: unknown reason %q", in.Reason)
		}
		h, _ := domain.AsHold(err)
		s.hold = h
		return json.RawMessage(`{}`), nil
	case "callInfo":
		// ctx.approved and ctx.idempotencyKey: the call's id is its
		// idempotency key (model.md §3.3)
		info := map[string]any{"approved": nil, "idempotency_key": s.call.ID()}
		if ok, by, note := s.call.Approved(); ok {
			info["approved"] = map[string]string{"by": by, "note": note}
		}
		return json.Marshal(info)
	case "callToken":
		return json.Marshal(map[string]string{"token": s.call.CompletionToken()})
	}
	return nil, fmt.Errorf("unknown call effect %q", kind)
}

func (s *callScope) add(micros int64) {
	total := micros
	if s.cost != nil {
		total += *s.cost
	}
	s.cost = &total
}

// scopeTracker is the VM's sobek.AsyncContextTracker: a reaction scheduled
// while a scope is current resumes in that scope.
type scopeTracker struct{ a *activation }

func (t scopeTracker) Grab() any         { return t.a.scope }
func (t scopeTracker) Resumed(scope any) { t.a.scope, _ = scope.(*callScope) }
func (t scopeTracker) Exited()           { t.a.scope = nil }

// inScope runs f with scope current for its synchronous part; whatever f
// schedules carries the scope on.
func (a *activation) inScope(scope *callScope, f func() (sobek.Value, error)) (sobek.Value, error) {
	a.scope = scope
	defer func() { a.scope = nil }()
	return f()
}

// toolsConfig is the `tools` module: host tool selectors for the loop runner.
type toolsConfig struct {
	Select []string `json:"select"`
}

// resolveInstructions replaces a reference with what the session pinned at
// creation: "var:NAME" the var's value, "prompt:<source>:<id>[@ref]" the
// prompt's text (domain.ResolveInstructions; not_found.prompt naming the
// key when the session did not pin it, which CreateSession refuses to let
// happen). A "prompt:" target that is no prompt reference (the legacy
// "prompt:care/x") passes through, as does a literal.
func resolveInstructions(raw string, s domain.Session) (string, error) {
	params := sessionParams(s)
	if kind, _ := domain.InstructionRef(raw); kind == domain.InstructionPrompt {
		return domain.ResolveInstructions(raw, params)
	}
	name, ok := strings.CutPrefix(raw, "var:")
	if !ok {
		return raw, nil
	}
	v, ok := params.Vars[name]
	if !ok {
		return "", domain.Invalid("session lacks a var the agent reads",
			domain.FieldDetail("vars."+name, "required", fmt.Sprintf("instructions reference var %q, which session %s did not pin", name, s.ID)))
	}
	return v, nil
}

// sessionParams decodes the pinned {vars, inputs}; a session created before
// settings existed (or with free-form params) yields empty vars and inputs.
func sessionParams(s domain.Session) domain.SessionParams {
	var p domain.SessionParams
	_ = json.Unmarshal(s.Params, &p)
	if p.Vars == nil {
		p.Vars = map[string]string{}
	}
	if len(p.Inputs) == 0 || p.Inputs[0] != '{' {
		p.Inputs = json.RawMessage(`{}`)
	}
	return p
}

// hostObject builds the object the bundle talks to.
func (a *activation) hostObject() (*sobek.Object, error) {
	vm := a.vm
	session, err := json.Marshal(sessionInfo(a.tc.Session))
	if err != nil {
		return nil, err
	}
	ag := a.tc.Agent
	ag.State = a.currentState()
	if def, ok := a.app.Manifest.Agents[a.fx.name]; ok && def.IsActor() {
		// an actor's state is its behavior's own: the platform's key (its
		// inbox control) is the host's, read through ctx.actor.inbox
		// (asked of the manifest: the activation is not bound yet)
		ag.State = domain.WithAgentState(ag.State, domain.AgentState{})
	}
	info := agentInfo(ag, a.fx.name)
	// an actor or an agent others listen to emits what it heard
	info.Heard = a.app.Manifest.HeardKinds(a.fx.name)
	agent, err := json.Marshal(info)
	if err != nil {
		return nil, err
	}
	participants, err := json.Marshal(participantInfos(a.tc.Session))
	if err != nil {
		return nil, err
	}
	host := vm.NewObject()
	set := func(name string, fn func(sobek.FunctionCall) sobek.Value) {
		if err := host.Set(name, hostFn(vm, fn)); err != nil {
			panic(err)
		}
	}
	if err := host.Set("session", string(session)); err != nil {
		return nil, err
	}
	if err := host.Set("agent", string(agent)); err != nil {
		return nil, err
	}
	if err := host.Set("participants", string(participants)); err != nil {
		return nil, err
	}
	set("effect", func(call sobek.FunctionCall) sobek.Value {
		kind := call.Argument(0).String()
		payload := json.RawMessage(call.Argument(1).String())
		var out json.RawMessage
		err := a.fx.staged(a.scope, func() error {
			var err error
			out, err = a.fx.apply(kind, payload)
			return err
		})
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(string(out))
	})
	set("call", func(call sobek.FunctionCall) sobek.Value {
		op := call.Argument(0).String()
		args := json.RawMessage(call.Argument(1).String())
		// a module call's id names the tool call it runs in, read here, on
		// the VM, where the scope is current
		scope, n := a.scope, 0
		var answer *Intercepted
		var site HostSite
		if op == "llm.text" {
			// numbered on the VM, where the scope is current (hostcall.go)
			site = (&HostCalls{a: a}).Site(moduleLLM, keyLLMText)
		}
		if op == "module.call" {
			if scope != nil {
				scope.moduleCalls++
				n = scope.moduleCalls
			}
			// the session's table decides here, in the order the code calls
			var in moduleCallArgs
			if json.Unmarshal(args, &in) == nil {
				if i, ok := a.intercept(domain.CutModule, in.Module, in.Method); ok {
					answer = &i
				}
			}
		}
		p := a.async(func(ctx context.Context) (any, error) {
			var out json.RawMessage
			var err error
			switch op {
			case "module.call":
				out, err = a.moduleCall(ctx, args, scope, n, answer)
			case "llm.text":
				out, err = a.llmText(ctx, args, site)
			case "connection.need", "connection.status":
				out, err = a.connectionOp(ctx, op, args, scope)
			default:
				out, err = a.hostOp(ctx, op, args)
			}
			if err != nil {
				// Awaited or not (a missing await must not drop a scratch.set
				// silently), a failure is in the log; the rejection is the
				// hook's to handle.
				a.log.WarnContext(ctx, "host operation failed", slog.String("op", op), slog.Any("error", err))
				return nil, err
			}
			return string(out), nil
		})
		return vm.ToValue(p)
	})
	set("log", func(call sobek.FunctionCall) sobek.Value {
		level := call.Argument(0).String()
		msg := call.Argument(1).String()
		var attrs map[string]any
		_ = json.Unmarshal([]byte(call.Argument(2).String()), &attrs)
		// The session's line: its facets (on a.log), the step, and
		// source=script; logged under the step's ctx so the OTEL bridge
		// stamps the trace and span.
		args := make([]any, 0, len(attrs)+2)
		args = append(args, slog.Int(string(telemetry.KeyTurnStep), a.step), slog.String(string(telemetry.KeyLogSource), telemetry.LogSourceScript))
		keys := make([]string, 0, len(attrs))
		for k := range attrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			args = append(args, slog.Any(k, attrs[k]))
		}
		lvl := slog.LevelInfo
		switch level {
		case "debug":
			lvl = slog.LevelDebug
		case "warn":
			lvl = slog.LevelWarn
		case "error":
			lvl = slog.LevelError
		}
		ctx := a.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		a.log.Log(ctx, lvl, msg, args...)
		return sobek.Undefined()
	})
	set("journal", func(call sobek.FunctionCall) sobek.Value {
		raw := json.RawMessage(call.Argument(0).String())
		if !json.Valid(raw) || len(raw) == 0 || raw[0] != '{' {
			panic(vm.NewGoError(errors.New("journal: entry must be a JSON object")))
		}
		a.fx.entries = append(a.fx.entries, raw)
		return sobek.Undefined()
	})
	return host, nil
}

// hostOp runs one asynchronous host operation. It runs on its own goroutine
// (never inside the VM), so it may block and, for "loop", call tools back
// into the sandbox through the event loop.
func (a *activation) hostOp(ctx context.Context, op string, args json.RawMessage) (json.RawMessage, error) {
	opts := a.app.loader.opts
	key := domain.KVKey(a.tc.Session.ID, a.tc.Agent.ID)
	switch op {
	case "scratch.get":
		var in struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, fmt.Errorf("scratch.get: %w", err)
		}
		v, ok, err := opts.KV.HashGet(ctx, key, in.Key, opts.Clock.Now())
		if err != nil {
			return nil, fmt.Errorf("scratch.get: %w", err)
		}
		if !ok {
			return json.RawMessage(`{"found":false,"value":null}`), nil
		}
		return json.RawMessage(`{"found":true,"value":` + v + `}`), nil
	case "scratch.set":
		var in struct {
			Key   string           `json:"key"`
			Value json.RawMessage  `json:"value"`
			TTL   *domain.Duration `json:"ttl"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, fmt.Errorf("scratch.set: %w", err)
		}
		ttl := opts.KVTTL
		if in.TTL != nil {
			ttl = in.TTL.D()
		}
		if len(in.Value) == 0 {
			in.Value = json.RawMessage(`null`)
		}
		if err := opts.KV.HashSet(ctx, key, in.Key, string(in.Value), ttl, opts.Clock.Now()); err != nil {
			return nil, fmt.Errorf("scratch.set: %w", err)
		}
		return json.RawMessage(`{}`), nil
	case "scratch.del":
		var in struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, fmt.Errorf("scratch.del: %w", err)
		}
		if err := opts.KV.HashDel(ctx, key, in.Key, opts.Clock.Now()); err != nil {
			return nil, fmt.Errorf("scratch.del: %w", err)
		}
		return json.RawMessage(`{}`), nil
	case "record":
		return a.record(ctx, args)
	case "ledger.head", "ledger.read":
		return a.ledgerOp(ctx, op, args)
	case "instances":
		return a.instancesOp(ctx, args)
	case "loop.passes":
		// whether the turn over these messages is a pass (domain.TurnPasses),
		// asked by the SDK's agent before any hook of the turn runs
		var in struct {
			Messages []messageJSON `json:"messages"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, fmt.Errorf("loop.passes: %w", err)
		}
		var st json.RawMessage
		a.withFX(func() { st = a.currentState() })
		msgs := a.messagesFromJSON(in.Messages)
		passes := !a.resumes && domain.TurnPasses(st, msgs)
		// and whether it completes the held calls: a hook that answers it
		// has the loop settle them first (domain.TurnSettles)
		settles := !a.resumes && !passes && domain.TurnSettles(st, msgs)
		return json.Marshal(map[string]bool{"passes": passes, "settles": settles})
	case "loop":
		var in struct {
			Messages []messageJSON `json:"messages"`
			Settle   bool          `json:"settle"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, fmt.Errorf("loop: %w", err)
		}
		return a.runLoop(ctx, a.messagesFromJSON(in.Messages), in.Settle)
	}
	return nil, fmt.Errorf("unknown host op %q", op)
}

// tools lists the activation's tool handlers as loop tools: the base ones,
// and apart the ones that come only with a skill (by name). It is called by
// the loop runner, off the owner's goroutine, so it goes through the loop.
func (a *activation) tools(ctx context.Context) (base []Tool, skillOnly map[string]Tool, err error) {
	v, err := a.callOnLoop(ctx, func() (sobek.Value, error) {
		fn, ok := sobek.AssertFunction(a.act.Get("tools"))
		if !ok {
			return nil, errors.New("activation has no tools()")
		}
		return fn(a.act)
	})
	if err != nil {
		return nil, nil, fmt.Errorf("tools(): %w", err)
	}
	var infos []struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Params      json.RawMessage `json:"params"`
		// Annotations are the SDK's tool flags (ToolDef.needsApproval →
		// needsApproval), in domain.ToolAnnotations' JSON spelling.
		Annotations domain.ToolAnnotations `json:"annotations"`
		// SkillOnly marks a tool that comes only with a skill (.skills()):
		// the loop offers it while the skill is loaded.
		SkillOnly bool `json:"skillOnly"`
		// RunsOn "client" makes it a client tool (clientTool(), model.md
		// §7.3c): never called here; To and Timeout say who answers and
		// how long they have.
		RunsOn  string          `json:"runs_on"`
		To      json.RawMessage `json:"to"`
		Timeout domain.Duration `json:"timeout"`
		// Retry is the tool's retry (ToolDef.retry, domain.ToolRetry),
		// checked at build (the manifest's tool_retry); nil: called once.
		Retry *domain.ToolRetry `json:"retry"`
		// Output is the result's JSON Schema (ToolDef.output, the
		// manifest's tool_output); Hooks names the hooks the tool declares
		// around its handler ("before", "after": beforeTool, afterTool);
		// Mock says it has no handler (an output and no handler: the
		// model answers it, domain.LoopTool.Mock).
		Output json.RawMessage `json:"output"`
		Hooks  []string        `json:"hooks"`
		Mock   bool            `json:"mock"`
	}
	if err := json.Unmarshal([]byte(v.String()), &infos); err != nil {
		return nil, nil, fmt.Errorf("tools(): %w", err)
	}
	skillOnly = map[string]Tool{}
	// the session's document (tool.{name}: the revision's configuration, a
	// replay's overlay over it) redefines a bundle tool's description, its
	// parameters' and the name the model is shown, never its handler
	// (model.md §2.12 "An overlay"); a name the bundle lacks is nothing to
	// put over
	defs := sessionParams(a.tc.Session).ToolDefs
	for _, t := range infos {
		name := t.Name
		modelName := ""
		if d, ok := defs[name]; ok {
			t.Description, t.Params = d.Over(t.Description, t.Params)
			modelName = d.Name
		}
		var tool Tool
		switch {
		case t.RunsOn == "client":
			to, err := clientToolTo(t.To)
			if err != nil {
				return nil, nil, fmt.Errorf("tools(): %s: %w", name, err)
			}
			tool = Tool{Name: name, Description: t.Description, Parameters: t.Params, Annotations: t.Annotations,
				RunsOnClient: true, Client: domain.ClientTool{To: to, Timeout: t.Timeout}}
		case t.Mock:
			// no handler: answered by the model (loop.GenerateResult)
			tool = Tool{Name: name, Description: t.Description, Parameters: t.Params, Annotations: t.Annotations, Mock: true}
		default:
			tool = Tool{Name: name, Description: t.Description, Parameters: t.Params, Annotations: t.Annotations, Retry: t.Retry,
				Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
					return a.callTool(ctx, call, name, "callTool", true, args)
				}}
		}
		tool.Output, tool.ModelName = t.Output, modelName
		for _, hook := range t.Hooks {
			switch hook {
			case "before":
				tool.Before = func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
					return a.callTool(ctx, call, name, "beforeTool", false, args)
				}
			case "after":
				tool.After = func(ctx context.Context, call domain.ToolCall, result, args json.RawMessage) (json.RawMessage, error) {
					return a.callTool(ctx, call, name, "afterTool", false, result, args)
				}
			default:
				return nil, nil, fmt.Errorf("tools(): %s: unknown hook %q", name, hook)
			}
		}
		if t.SkillOnly {
			skillOnly[name] = tool
			continue
		}
		base = append(base, tool)
	}
	return base, skillOnly, nil
}

// callTool runs one of a tool's functions in the sandbox, in the call's
// async scope (what it records, reports and draws is the call's): the
// handler (callTool), or a hook around it (beforeTool, afterTool), with
// the JSON arguments in order. A thrown ToolError is the call's error (its
// code, reason and retryable, what a retry reads); only the handler may
// hold the call (ctx.needsApproval, ctx.pending).
func (a *activation) callTool(ctx context.Context, call domain.ToolCall, name, method string, handler bool, args ...json.RawMessage) (json.RawMessage, error) {
	scope := &callScope{call: call}
	if dc, ok := call.(domain.DroppableCall); ok {
		// the loop drops this attempt to try the call again: what the
		// handler staged on the step goes with it
		dc.OnDropped(func() { a.withFX(scope.dropped) })
	}
	// what it sent rides the call, whatever it came to (attempt.go):
	// committed with the call's result, a failed one's too, as a platform
	// tool's; a pending hold's with the step that holds it (the loop keeps
	// a pending call's staging); an approval's was dropped above
	defer a.withFX(scope.hand)
	v, err := a.callOnLoop(ctx, func() (sobek.Value, error) {
		fn, ok := sobek.AssertFunction(a.act.Get(method))
		if !ok {
			return nil, fmt.Errorf("activation has no %s()", method)
		}
		in := []sobek.Value{a.vm.ToValue(name)}
		for _, arg := range args {
			if len(arg) == 0 {
				arg = json.RawMessage(`{}`)
			}
			in = append(in, a.vm.ToValue(string(arg)))
		}
		return a.inScope(scope, func() (sobek.Value, error) {
			return fn(a.act, in...)
		})
	})
	if scope.cost != nil && err == nil {
		call.ReportCost(domain.Priced(*scope.cost, domain.CostFromProvider, ""))
	}
	if h := scope.held(a); h != nil && h.Connection != nil && handler {
		// a host call held the call for a connection (HostCalls.Hold):
		// held whatever the handler made of the host call's failure; it
		// runs again once the holder connects
		a.withFX(scope.dropped)
		return nil, h
	}
	var se *scriptError
	if errors.As(err, &se) && se.tool != nil {
		// a ToolError: its code, reason and retryable are the call's error
		return nil, se.tool
	}
	if err != nil {
		return nil, fmt.Errorf("tool %s: %w", name, err)
	}
	if scope.hold != nil {
		if !handler {
			return nil, fmt.Errorf("tool %s: only its handler may hold the call", name)
		}
		// An approval runs the handler again when answered, so what this
		// run staged is undone (the loop drops it too, settle): the
		// approved run stages it once. A pending hold never runs the
		// handler again (the completion is the result), so what it staged
		// stands and commits with the holding step: a send that hands the
		// completion token to another actor is how work is delegated.
		if scope.hold.Reason != domain.HoldExternal {
			a.withFX(scope.dropped)
		}
		return nil, scope.hold // held, not finished (model.md §7.3c)
	}
	return json.RawMessage(v.String()), nil
}

// clientToolTo reads a client tool's `to`: absent or "speaker" (the
// speaker who woke the turn), {role}, {participant}, or {arg} (the call's
// argument that names the addressee, model.md §7.3c).
func clientToolTo(raw json.RawMessage) (domain.ClientToolTo, error) {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == `"speaker"` {
		return domain.ClientToolTo{}, nil
	}
	var to domain.ClientToolTo
	err := json.Unmarshal(raw, &to)
	n := 0
	for _, v := range []string{to.Role, to.Participant, to.Arg} {
		if v != "" {
			n++
		}
	}
	if err != nil || n != 1 {
		return domain.ClientToolTo{}, fmt.Errorf(`to is "speaker", {role}, {participant} or {arg}, not %s`, raw)
	}
	return to, nil
}

// callAsync calls an activation method that returns a promise and drives
// the event loop until it settles and every host operation the hook started
// has delivered, awaited or not. Each VM entry runs under the hook deadline;
// host operations run under the step's ctx, all at once. A promise that
// nothing can settle fails the drive (errStalled). A ctx that ends first
// cancels what is in flight, drops what the operations have yet to deliver,
// waits for every operation to finish (so none reaches the host, a checkpoint
// among them, after the caller ended the turn), and returns its error; an
// operation that ignores its cancel is waited for no longer than the hook
// deadline, and the log says so.
func (a *activation) callAsync(ctx context.Context, method string, args ...sobek.Value) (sobek.Value, error) {
	if a.isClosed() {
		return nil, ErrActivationClosed
	}
	ctx, cancel := context.WithCancel(ctx)
	// On every way out (the hook's own entry failing after it started an
	// operation, a callback's error, the drive's end) what is still in
	// flight is cancelled and waited for, so none of it reaches the host
	// after this returns; a drive that settled has nothing in flight.
	// The drive closes under the gate's write lock: an operation's call into
	// the runtime holds the read lock, and refuses once its ctx is done, so
	// none enters the runtime after the drive closed, not even when the next
	// step has begun by then (gatedCheckpoint, gatedDrain).
	defer func() {
		a.gate.Lock()
		cancel()
		a.gate.Unlock()
		_ = a.loop.cancelled(ctx)
	}()
	a.loop.startDrive()
	a.setDrive(ctx)
	defer a.setDrive(nil)
	var p *sobek.Promise
	var result sobek.Value
	err := a.enter(ctx, func() error {
		fn, ok := sobek.AssertFunction(a.act.Get(method))
		if !ok {
			return fmt.Errorf("activation has no %s()", method)
		}
		v, err := fn(a.act, args...)
		if err != nil {
			return err
		}
		if pp, ok := promiseOf(v); ok {
			p = pp
		} else {
			result = v
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	settled := func() bool { return p == nil || p.State() != sobek.PromiseStatePending }
	if err := a.loop.run(ctx, settled); err != nil {
		return nil, err
	}
	if p == nil {
		return result, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if p.State() == sobek.PromiseStateRejected {
		return nil, a.app.mapStack(rejection(p.Result()))
	}
	return p.Result(), nil
}

// enter runs f on the VM under the hook deadline, serialized against other
// entries on this activation.
func (a *activation) enter(ctx context.Context, f func() error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx, cancel := a.app.loader.opts.WithTimeout(ctx, a.app.loader.opts.HookTimeout)
	defer cancel()
	return a.app.mapStack(jsErr(guard(ctx, a.vm, f)))
}

// guard runs f while a watchdog interrupts the VM when ctx ends. The
// interrupt flag is cleared afterwards so the VM stays usable; the watchdog
// is joined first so a late interrupt cannot leak into the next entry.
func guard(ctx context.Context, vm *sobek.Runtime, f func() error) error {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-ctx.Done():
			vm.Interrupt(ctx.Err())
		case <-done:
		}
	}()
	err := f()
	close(done)
	wg.Wait()
	vm.ClearInterrupt()
	if ctx.Err() != nil {
		return fmt.Errorf("deadline: %w", ctx.Err())
	}
	return err
}

// jsErr flattens Sobek exceptions into plain errors carrying the thrown
// value and, when present, its stack.
func jsErr(err error) error {
	if err == nil {
		return nil
	}
	var ex *sobek.Exception
	if errors.As(err, &ex) {
		return rejection(ex.Value())
	}
	return err
}

// rejection renders a thrown or rejected JS value as an error.
func rejection(v sobek.Value) error {
	if v == nil {
		return errors.New("undefined")
	}
	if obj, ok := v.(*sobek.Object); ok {
		if goErr, ok := obj.Export().(error); ok {
			return goErr
		}
		// A host operation's failure crosses the sandbox as a GoError whose
		// value is the Go error itself; the typed error (a park, a stale
		// epoch) must reach the runtime intact, not as its message.
		if val := obj.Get("value"); val != nil {
			if goErr, ok := val.Export().(error); ok {
				return goErr
			}
		}
		e := &scriptError{msg: v.String()}
		if stack := obj.Get("stack"); stack != nil && !sobek.IsUndefined(stack) {
			e.stack = stack.String()
		}
		e.tool = toolFailureOf(obj)
		return e
	}
	return &scriptError{msg: v.String()}
}

// toolErrorMark is the property the SDK's ToolError carries.
const toolErrorMark = "__arborToolError"

// toolFailureOf reads a thrown ToolError (the SDK's): nil for any other
// value. Only a tool handler's failure is read as one (activation.tools);
// anywhere else it is a script error like any other.
func toolFailureOf(obj *sobek.Object) *domain.Error {
	if m := obj.Get(toolErrorMark); m == nil || !m.ToBoolean() {
		return nil
	}
	str := func(k string) string {
		if v := obj.Get(k); v != nil && !sobek.IsUndefined(v) && !sobek.IsNull(v) {
			return v.String()
		}
		return ""
	}
	retryable := false
	if v := obj.Get("retryable"); v != nil {
		retryable = v.ToBoolean()
	}
	return domain.ToolFailure(str("code"), str("reason"), retryable)
}

// stringify renders a JS value as JSON through the VM's own JSON.stringify.
func stringify(vm *sobek.Runtime, v sobek.Value) (json.RawMessage, error) {
	if v == nil || sobek.IsUndefined(v) {
		return json.RawMessage(`null`), nil
	}
	jsonObj := vm.Get("JSON").ToObject(vm)
	fn, ok := sobek.AssertFunction(jsonObj.Get("stringify"))
	if !ok {
		return nil, errors.New("JSON.stringify unavailable")
	}
	out, err := fn(jsonObj, v)
	if err != nil {
		return nil, err
	}
	if sobek.IsUndefined(out) {
		return json.RawMessage(`null`), nil
	}
	return json.RawMessage(out.String()), nil
}

// ---- boundary shapes (mirror sdk/src/types.ts) ----------------------------

type sessionInfoJSON struct {
	ID     string            `json:"id"`
	Params json.RawMessage   `json:"params"`
	Vars   map[string]string `json:"vars"`
	Inputs json.RawMessage   `json:"inputs"`
	Labels map[string]string `json:"labels"`
}

func sessionInfo(s domain.Session) sessionInfoJSON {
	params := s.Params
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	labels := s.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	p := sessionParams(s)
	return sessionInfoJSON{ID: s.ID, Params: params, Vars: p.Vars, Inputs: p.Inputs, Labels: labels}
}

// participantInfoJSON is one present participant as ctx.participants
// lists it (sdk/src/participants.ts ParticipantInfo). The subject and the
// audience stay outside the sandbox; the name is payload the codec already
// decoded with the session row.
type participantInfoJSON struct {
	ID      string `json:"id"`
	Role    string `json:"role"`
	Name    string `json:"name,omitempty"`
	Present bool   `json:"present"`
}

// participantInfos is the session's present participants, in id order.
func participantInfos(s domain.Session) []participantInfoJSON {
	out := []participantInfoJSON{}
	for _, p := range domain.ParticipantsOf(s) {
		out = append(out, participantInfoJSON{ID: p.ID, Role: p.Role, Name: p.Name, Present: true})
	}
	return out
}

type agentInfoJSON struct {
	ID       string          `json:"id"`
	URN      string          `json:"urn"`
	Name     string          `json:"name"`
	ParentID string          `json:"parentId"`
	Status   string          `json:"status"`
	Phase    string          `json:"phase"` // the agent's own (its state's AgentState.Phase)
	State    json.RawMessage `json:"state"`
	// Heard is what the actor or agent emits as heard entries (the SDK reads it;
	// domain.Manifest.HeardKinds).
	Heard []string `json:"heard,omitempty"`
	// Principal is who the actor acts for (ctx.principal): {kind} for
	// the app, {kind, participant} for a person; never the subject.
	Principal domain.ActorPrincipal `json:"principal"`
}

func agentInfo(a domain.Agent, name string) agentInfoJSON {
	state := a.State
	if len(state) == 0 {
		state = json.RawMessage(`{}`)
	}
	return agentInfoJSON{ID: a.ID, URN: a.DefinitionURN, Name: name, ParentID: a.ParentID, Status: string(a.Status), Phase: domain.AgentStateOf(a.State).Phase, State: state,
		Principal: a.Principal.Normal()}
}

type messageJSON struct {
	Seq          int64           `json:"seq"`
	ID           string          `json:"id"`
	Kind         string          `json:"kind"`
	From         string          `json:"from"`
	Payload      json.RawMessage `json:"payload"`
	DeliverAt    string          `json:"deliverAt"`
	CreatedAt    string          `json:"createdAt"`
	TraceContext string          `json:"traceContext"`
	// Speaker is who spoke (domain.Message.Speaker): the platform's, the one
	// place it is kept (defect pass P5).
	Speaker *domain.Speaker `json:"speaker,omitempty"`
}

func messageInfos(ms []domain.Message) []messageJSON {
	out := make([]messageJSON, len(ms))
	for i, m := range ms {
		payload := m.Payload
		if len(payload) == 0 {
			payload = json.RawMessage(`null`)
		}
		out[i] = messageJSON{
			Seq: m.Seq, ID: m.ID, Kind: string(m.Kind), From: m.FromAgent, Payload: payload,
			DeliverAt: timeString(m.DeliverAt), CreatedAt: timeString(m.CreatedAt), TraceContext: m.TraceContext,
			Speaker: domain.CloneSpeaker(m.Speaker),
		}
	}
	return out
}

// messagesFromJSON is the inverse of messageInfos, for the batch a
// beforeTurn hook hands to the loop (it may have filtered or rewritten it).
// A message's speaker is the platform's: the one the delivered message of
// the same id and seq carries, never what the hook wrote.
func (a *activation) messagesFromJSON(ms []messageJSON) []domain.Message {
	out := make([]domain.Message, len(ms))
	for i, m := range ms {
		out[i] = domain.Message{
			Seq: m.Seq, ID: m.ID, SessionID: a.tc.Session.ID, ToAgent: a.tc.Agent.ID, FromAgent: m.From,
			Kind: domain.MessageKind(m.Kind), Payload: m.Payload, DeliverAt: parseTime(m.DeliverAt), CreatedAt: parseTime(m.CreatedAt),
			TraceContext: m.TraceContext,
		}
		for _, d := range a.tc.Batch {
			if d.ID == m.ID && d.Seq == m.Seq {
				out[i].Speaker = domain.CloneSpeaker(d.Speaker)
				break
			}
		}
	}
	return out
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// The host entry a hook's ctx.llm.text call is recorded as (hostcall.go).
const (
	moduleLLM  = ModulePrefix + "llm"
	keyLLMText = "text"
)

// llmTextEntry is what a ctx.llm.text call records: the text it answered
// and its accounting as the loop's model responses carry theirs (the
// item's arbor meta), so the step's cost record names the model, its usage,
// its cost and its exchange (domain.CallsOf).
type llmTextEntry struct {
	Text  string          `json:"text"`
	Arbor domain.ItemMeta `json:"arbor"`
}

// llmText answers one ctx.llm.text call (model.md §10.5, §3.2): a model
// call under the meter's admission, recorded as a host entry with its cost
// record and its exchange's ref; a resumed turn's call returns what its
// record answered and calls no model.
func (a *activation) llmText(ctx context.Context, args json.RawMessage, site HostSite) (json.RawMessage, error) {
	var in struct {
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, fmt.Errorf("llm.text: %w", err)
	}
	if site.Recorded != nil {
		var rec llmTextEntry
		if err := json.Unmarshal(site.Recorded, &rec); err == nil {
			return json.Marshal(map[string]string{"text": rec.Text})
		}
	}
	// A model call declares the model counters: a refuse or stop
	// threshold the meter has reached refuses it before it runs, as the
	// loop refuses its own (docs/2026-10-04-design-kernel.md §7).
	if err := a.meter().Allows(domain.ModelCounters()...); err != nil {
		return nil, err
	}
	res, err := a.app.loader.opts.LLM(ctx, LLMTextCall{Prompt: in.Prompt, Agent: a.tc.Agent, Call: site.N, Active: a.tc.MarkActive})
	if err != nil {
		return nil, fmt.Errorf("llm.text: %w", err)
	}
	if res.Model != "" || res.Cost.Source != "" {
		cost := res.Cost
		if cost.Source == "" {
			cost = domain.Unpriced()
		}
		served, usage := domain.Served{Provider: res.Provider, Model: res.Model}, res.Usage
		entry, err := json.Marshal(llmTextEntry{Text: res.Text, Arbor: domain.ItemMeta{Served: &served, Usage: &usage, Cost: &cost, Exchange: res.Exchange}})
		if err != nil {
			return nil, fmt.Errorf("llm.text: %w", err)
		}
		if err := (&HostCalls{a: a}).Record(ctx, site, entry, domain.ModelMeter(res.Usage, cost)); err != nil {
			return nil, fmt.Errorf("llm.text: %w", err)
		}
	}
	return json.Marshal(map[string]string{"text": res.Text})
}
