package arbor

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// Resource modules (docs/2026-10-04-design-resource.md): a module is compiled into the
// node (WithModule) and reached through five faces, each wired here to the
// seam that consumes it, so no consumer imports the module package:
//
//   - the catalog: the registry is the publish's and the session's
//     domain.ModuleCatalog (usecase);
//   - the kernel: moduleHost is the runtime's and the use cases'
//     Lifecycle: it makes the lifecycle calls the kernel's store owes the
//     modules (domain.LifecycleCall: closed, forked, deleted, each written
//     with the change that owes it), right after the change and on every
//     sweep, and acknowledges each once its module returned no error; a
//     failed call is logged, recorded on the session as module_failed when
//     the change's own delivery fails it (unless the session's rows are
//     gone), and stays owed;
//   - behaviors: moduleHost is a loop.ToolSource and loop.ContextSource
//     (a module's tools and window text, for the agents of an app that
//     declares it) and the script host's Resources (ctx.use);
//   - the edge: moduleHost is httpapi.ModuleRoutes, each route's action
//     checked by the edge against the caller it resolved, then served
//     through module.Serve;
//   - the console: the views ride GET /v1/capabilities and the app read.

// WithModule registers a resource module on the node (repeatable). Two
// modules of one name, or a module whose name, actions or routes are
// malformed, fail the build.
func WithModule(m module.Module) Option {
	return func(d *Deps) {
		if m != nil {
			d.Modules = append(d.Modules, m)
		}
	}
}

// moduleKernel is what the module host uses of the kernel's store: the
// session a capability is about and the lifecycle calls owed to the
// modules (Sessions), and the module_failed fact it records when a call
// fails (Steps.AppendEvents).
type moduleKernel interface {
	domain.Sessions
	domain.Steps
}

// moduleHost is the node's registry wired to the loop, the script host,
// the edge and the lifecycle.
type moduleHost struct {
	reg    *module.Registry
	coord  moduleKernel
	clock  domain.Clock
	log    *slog.Logger
	tracer trace.Tracer

	mu       sync.Mutex
	sessions map[string]domain.Session // pinned rows by id (app, partition and params never change)

	// successors opens the successor a closed session owes (the kernel's
	// own owed call, domain.KernelSessionSuccessor, docs/model.md §2.1):
	// usecase.OpenSuccessor, set once the session use cases are built. Nil:
	// the call stays owed.
	successors interface {
		Do(ctx context.Context, c domain.LifecycleCall) (domain.Session, error)
	}
}

// lifecycleBatch bounds how many owed lifecycle calls one delivery makes;
// the next sweep takes the rest. A call not made goes to the back of the
// line (deferCall), so failing calls never starve a newer one.
const lifecycleBatch = 256

// sessionCacheMax bounds moduleHost.sessions; a full cache starts over.
const sessionCacheMax = 4096

var (
	_ httpapi.ModuleRoutes     = (*moduleHost)(nil)
	_ script.Resources         = (*moduleHost)(nil)
	_ loop.Modules             = (*moduleHost)(nil)
	_ runtime.Lifecycle        = (*moduleHost)(nil)
	_ usecase.SessionLifecycle = (*moduleHost)(nil)
	_ usecase.SessionOpening   = (*moduleHost)(nil)
	_ usecase.SessionFollowing = (*moduleHost)(nil)
	_ usecase.SessionDrain     = (*moduleHost)(nil)
)

func newModuleHost(reg *module.Registry, coord moduleKernel, clock domain.Clock, logger *slog.Logger, tracer trace.Tracer) *moduleHost {
	return &moduleHost{reg: reg, coord: coord, clock: clock, log: logger, tracer: tracer,
		sessions: map[string]domain.Session{}}
}

// session is the session row (cached: what a module reads of it is
// pinned at creation).
func (h *moduleHost) session(ctx context.Context, id string) (domain.Session, error) {
	h.mu.Lock()
	s, ok := h.sessions[id]
	h.mu.Unlock()
	if ok {
		return s, nil
	}
	s, err := h.coord.GetSession(ctx, id)
	if err != nil {
		return domain.Session{}, err
	}
	h.mu.Lock()
	if len(h.sessions) >= sessionCacheMax {
		h.sessions = map[string]domain.Session{}
	}
	h.sessions[id] = s
	h.mu.Unlock()
	return s, nil
}

// used is the modules a session's app declared that the node has, by name,
// each with its pinned declaration.
func (h *moduleHost) used(s domain.Session) ([]module.Module, []module.Declared) {
	p := domain.ParamsOf(s)
	names := make([]string, 0, len(p.Uses))
	for n := range p.Uses {
		names = append(names, n)
	}
	sort.Strings(names)
	var mods []module.Module
	var decls []module.Declared
	for _, n := range names {
		if m, ok := h.reg.Get(n); ok {
			mods = append(mods, m)
			decls = append(decls, p.Uses[n])
		}
	}
	return mods, decls
}

// scopeOf is the actor a capability of module name is made for: with its
// definition's configuration (the agent row's modules) and its own key of
// its state as the agent has it.
func scopeOf(s domain.Session, a domain.Agent, kind, name string) module.ActorScope {
	_, def, _, _ := domain.ParseDefinitionURN(a.DefinitionURN)
	return module.ActorScope{Session: module.RefOf(s), Actor: a.ID, Definition: def, Parent: a.ParentID, Kind: kind,
		Modules: a.Modules, State: stateKey(a.State, name)}
}

// stateKey is a key of a JSON object state (nil when absent).
func stateKey(state json.RawMessage, key string) json.RawMessage {
	var obj map[string]json.RawMessage
	if len(state) == 0 || json.Unmarshal(state, &obj) != nil {
		return nil
	}
	return obj[key]
}

// stepInfo is a tool call's CallInfo: what the loop's handle offers of the
// step (domain.StepCall) wired to the module's key.
func stepInfo(call domain.ToolCall, ref module.SessionRef, agent domain.Agent, name string, id domain.Identity) module.CallInfo {
	info := module.CallInfo{CallID: call.ID(), Session: ref, Actor: agent.ID, Identity: id, Handle: call,
		Cost: func(c domain.CostCall) { call.ReportCost(c.Cost) }}
	sc, ok := call.(domain.StepCall)
	if !ok {
		return info
	}
	info.Emit = func(typ string, body json.RawMessage) error { sc.Emit(typ, body); return nil }
	info.State = sc.State(name)
	info.UpdateState = func(fn func(json.RawMessage) (json.RawMessage, error)) error { return sc.UpdateState(name, fn) }
	info.Journal = sc.JournalAs
	return info
}

// ---- behaviors ------------------------------------------------------------------------------

// Tools is the tools of every module the agent's app declared
// (loop.ToolSource): the loop runs them like any registry tool, so
// guardrails, held calls and the call handle apply; a call's id is the
// tool call's. Selectors play no part: declaring the module is the choice.
func (h *moduleHost) Tools(ctx context.Context, agent domain.Agent, _ []string) ([]domain.LoopTool, error) {
	if agent.SessionID == "" {
		return nil, nil
	}
	s, err := h.session(ctx, agent.SessionID)
	if domain.HasCode(err, "not_found") {
		return nil, nil // a session being created: nothing pinned yet
	}
	if err != nil {
		return nil, err
	}
	mods, decls := h.used(s)
	var out []domain.LoopTool
	ref := module.RefOf(s)
	for i, m := range mods {
		name := m.Name()
		for _, t := range m.For(scopeOf(s, agent, domain.DefinitionAgent, name), decls[i]).Tools() {
			t := t
			out = append(out, domain.LoopTool{Name: t.Name, Description: t.Description, Parameters: t.Parameters, Annotations: t.Annotations, Keys: t.Keys, Recorded: t.Recorded,
				Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
					return t.Call(ctx, stepInfo(call, ref, agent, name, domain.IdentityFrom(ctx)), args)
				}})
		}
	}
	return out, nil
}

// Context is the window text of every module the agent's app declared
// (loop.ContextSource), one block each, in module order.
func (h *moduleHost) Context(ctx context.Context, agent domain.Agent) (string, error) {
	s, err := h.session(ctx, agent.SessionID)
	if err != nil {
		return "", err
	}
	mods, decls := h.used(s)
	var parts []string
	for i, m := range mods {
		text, err := m.For(scopeOf(s, agent, domain.DefinitionAgent, m.Name()), decls[i]).Context(ctx)
		if err != nil {
			return "", fmt.Errorf("module %s: %w", m.Name(), err)
		}
		if strings.TrimSpace(text) != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

// Call runs a module's method for a bundle's code (script.Resources): the
// session's app must have declared the module (req.invalid.module
// otherwise, whatever the node has), and the capability must have the
// method.
func (h *moduleHost) Call(ctx context.Context, c script.ResourceCall) (json.RawMessage, error) {
	decl, ok := domain.ParamsOf(c.Session).Uses[c.Module]
	if !ok {
		return nil, domain.New("req.invalid.module", fmt.Sprintf("this app does not declare module %q; declare it in bundle({ uses: { %s: … } })", c.Module, c.Module)).
			WithDetails(domain.FieldDetail("module", "undeclared", c.Module))
	}
	m, ok := h.reg.Get(c.Module)
	if !ok {
		return nil, domain.NotFound("module", c.Module)
	}
	fn, ok := m.For(scopeOf(c.Session, c.Agent, "", c.Module), decl).Methods()[c.Method]
	if !ok {
		return nil, domain.NotFound("module_method", c.Module+"."+c.Method)
	}
	return fn(ctx, module.CallInfo{CallID: c.CallID, Session: module.RefOf(c.Session), Actor: c.Agent.ID, Identity: c.Identity, Emit: c.Emit, Cost: c.Cost}, c.Args)
}

// CallMethod runs a module's method for the loop's own features
// (loop.Modules: the supervisor's notes), as the agent, under the session's
// pinned declaration.
func (h *moduleHost) CallMethod(ctx context.Context, agent domain.Agent, name, method, callID string, args json.RawMessage) (json.RawMessage, error) {
	s, err := h.session(ctx, agent.SessionID)
	if err != nil {
		return nil, err
	}
	return h.Call(ctx, script.ResourceCall{Session: s, Agent: agent, Module: name, Method: method, CallID: callID, Args: args, Identity: domain.IdentityFrom(ctx)})
}

// ---- the edge ---------------------------------------------------------------------------------

// ModuleRoute finds a module's route (httpapi.ModuleRoutes): the edge
// resolves its caller and checks its action (the route table's module
// declaration) before it serves through module.Serve, which checks it
// again for a caller in process.
func (h *moduleHost) ModuleRoute(name, method, path string) (httpapi.ModuleRoute, []string, bool) {
	m, ok := h.reg.Get(name)
	if !ok {
		return httpapi.ModuleRoute{}, nil, false
	}
	rt, vals, ok := module.Match(m, method, path)
	if !ok {
		return httpapi.ModuleRoute{}, module.MethodsAt(m, path), false
	}
	needs := rt.Needs
	if needs == "" {
		needs = domain.ModuleNeedsApp
	}
	var admit func(domain.ModuleAccess) bool
	if rt.Admit != nil {
		admit = func(acc domain.ModuleAccess) bool {
			return rt.Admit(module.Request{Scope: acc.Scope, Caller: acc.Caller, Declared: acc.Declared})
		}
	}
	return httpapi.ModuleRoute{Needs: needs, Action: rt.Action, Scopes: rt.Scopes, Admit: admit, Serve: func(w http.ResponseWriter, r *http.Request, acc domain.ModuleAccess) error {
		return module.Serve(w, r, rt, vals, module.Request{Scope: acc.Scope, Caller: acc.Caller, Declared: acc.Declared})
	}}, nil, true
}

// ---- the kernel's lifecycle -------------------------------------------------------------------

// The kernel's store owes the modules a session's app uses a call at each
// of the session's ends (domain.LifecycleCall), written in the same
// transaction as the end: the close, a fork, an archive, a purge. The host
// makes them from the store, never from memory: right after the end (the
// use case or the runtime tells it, so the common case is prompt) and on
// every sweep, for whatever is still owed (a node that died between the
// end and the call, or before its acknowledgment; a module that failed).
// A call is acknowledged only once its module returned no error, so a
// module hears a call at least once (every lifecycle call is idempotent).

// Closed makes the calls owed for the session (its close's, once it has
// closed; runtime.Lifecycle, usecase.SessionLifecycle).
func (h *moduleHost) Closed(ctx context.Context, sessionID string) {
	h.deliver(ctx, sessionID, domain.ModuleSessionClosed)
}

// Opening tells every module the session's app uses that keeps something
// from a session's start (module.SessionOpener) of the session about to
// be written, with its pinned declaration (usecase.SessionOpening). The
// first failure fails the creation; no owed call is recorded (the session
// does not exist yet).
func (h *moduleHost) Opening(ctx context.Context, s domain.Session) error {
	mods, decls := h.used(s)
	for i, m := range mods {
		o, ok := m.(module.SessionOpener)
		if !ok {
			continue
		}
		if err := h.call(ctx, s.ID, m.Name(), "session_opening", func(ctx context.Context) error {
			return o.SessionOpening(ctx, module.RefOf(s), decls[i])
		}); err != nil {
			return err
		}
	}
	return nil
}

// Following asks every module of the node that follows sessions no
// bundle declares it for (module.SessionFollower) whether it follows the
// session about to be written (usecase.SessionFollowing): the
// declarations to pin, by module. A module the session's app declared
// pins what the declaration says, never twice.
func (h *moduleHost) Following(ctx context.Context, s domain.Session) (map[string]json.RawMessage, error) {
	declared := domain.ParamsOf(s).Uses
	var out map[string]json.RawMessage
	for _, name := range h.reg.Names() {
		if _, ok := declared[name]; ok {
			continue
		}
		m, _ := h.reg.Get(name)
		f, ok := m.(module.SessionFollower)
		if !ok {
			continue
		}
		var decl module.Declared
		if err := h.call(ctx, s.ID, name, "session_follows", func(ctx context.Context) error {
			var err error
			decl, err = f.SessionFollows(ctx, module.RefOf(s), s.Labels)
			return err
		}); err != nil {
			return nil, err
		}
		if len(decl) == 0 {
			continue
		}
		if out == nil {
			out = map[string]json.RawMessage{}
		}
		out[name] = decl
	}
	return out, nil
}

// Forked makes the calls owed for the fork (usecase.SessionLifecycle): its
// row carries the origin, the position and how the fork renamed the
// actors it copied, so the module decides what the fork sees.
func (h *moduleHost) Forked(ctx context.Context, _, to domain.Session, _ int64, _ map[string]string) {
	h.deliver(ctx, to.ID, domain.ModuleSessionForked)
}

// Imported makes the calls owed for a session written from an archive
// (usecase.SessionLifecycle): each row carries its module's export, the
// archive's origin and head, and how the import renamed the actors.
func (h *moduleHost) Imported(ctx context.Context, s domain.Session) {
	h.deliver(ctx, s.ID, domain.ModuleSessionImported)
}

// Deleted makes the calls owed for a session whose rows the kernel removed
// (an archive or a purge; usecase.SessionLifecycle). Its ledger is gone,
// so a failure is not recorded there: it is logged and on the call's span,
// and the call stays owed, its row carrying what it needs.
func (h *moduleHost) Deleted(ctx context.Context, s domain.Session) {
	h.Purged(ctx, s)
}

// Purged is Deleted for a purge: it makes the same owed calls, which for a
// purge include session_purged (every module that implements
// module.SessionPurger, whatever the session's app declares), and answers
// what each of those modules said (usecase.PurgeSessionResult.Modules).
func (h *moduleHost) Purged(ctx context.Context, s domain.Session) []domain.ModuleOutcome {
	h.mu.Lock()
	delete(h.sessions, s.ID)
	h.mu.Unlock()
	return h.deliverOwed(ctx, s.ID, domain.ModuleSessionDeleted)
}

// Drained asks every module the session's app uses that works on after a
// close (module.SessionDrainer) whether it is done with the session
// (usecase.SessionDrain): the first that is not refuses the archive or the
// purge, retryably.
func (h *moduleHost) Drained(ctx context.Context, s domain.Session, force bool) error {
	mods, _ := h.used(s)
	for _, m := range mods {
		d, ok := m.(module.SessionDrainer)
		if !ok {
			continue
		}
		err := h.call(ctx, s.ID, m.Name(), "session_drained", func(ctx context.Context) error {
			return d.SessionDrained(ctx, module.RefOf(s))
		})
		if err == nil {
			continue
		}
		// forced: a module that can give up what it owes does, on its log
		dr, drops := m.(module.SessionDropper)
		if !force || !drops || !domain.IsRetryable(err) {
			return err
		}
		if err := h.call(ctx, s.ID, m.Name(), "session_drop", func(ctx context.Context) error {
			return dr.SessionDrop(ctx, module.RefOf(s))
		}); err != nil {
			return err
		}
	}
	return nil
}

// Export asks every module the session's app uses for what it keeps for the
// session (Module.SessionExport), by module name, for its archive
// (usecase.SessionLifecycle). It is no owed call: a module's failure is the
// archive's, returned under the call's span (the archive is retried whole).
func (h *moduleHost) Export(ctx context.Context, s domain.Session) ([]domain.ModuleExport, error) {
	mods, _ := h.used(s)
	sort.Slice(mods, func(i, j int) bool { return mods[i].Name() < mods[j].Name() })
	out := []domain.ModuleExport{}
	for _, m := range mods {
		m := m
		var data json.RawMessage
		err := h.call(ctx, s.ID, m.Name(), domain.ModuleSessionExport, func(ctx context.Context) error {
			var err error
			data, err = m.SessionExport(ctx, module.RefOf(s))
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("module %s could not export session %s: %w", m.Name(), s.ID, err)
		}
		out = append(out, domain.ModuleExport{Module: m.Name(), Data: data})
	}
	return out, nil
}

// Retry makes every lifecycle call still owed, oldest first, a batch per
// sweep (runtime.Lifecycle). A failure stays owed; the module_failed fact
// the change's own delivery recorded says it failed once.
func (h *moduleHost) Retry(ctx context.Context) {
	h.deliver(ctx, "", "")
}

// deliver makes the owed calls of one session ("" every session's) and
// acknowledges each its module made without error. A failure of a call
// of kind record (the end being delivered now) is recorded on the
// session's ledger (module_failed) unless the session's rows are gone.
func (h *moduleHost) deliver(ctx context.Context, sessionID, record string) {
	h.deliverOwed(ctx, sessionID, record)
}

// deliverOwed is deliver, answering what the modules said to a
// session_purged call it made.
func (h *moduleHost) deliverOwed(ctx context.Context, sessionID, record string) []domain.ModuleOutcome {
	var outcomes []domain.ModuleOutcome
	owed, err := h.coord.OwedLifecycleCalls(ctx, sessionID, lifecycleBatch)
	if err != nil {
		h.log.WarnContext(ctx, "module lifecycle: the owed calls are unreadable; the next sweep makes them", slog.String(string(telemetry.KeySessionID), sessionID), slog.Any("error", err))
		// the calls are still owed, and nobody was told: say so, never nothing
		return []domain.ModuleOutcome{{Module: domain.LifecycleOutcomeModule, Error: "the purge-only call is owed, not confirmed: the owed calls could not be read (" + err.Error() + "); the node's sweep makes them"}}
	}
	for _, c := range owed {
		if c.Call == domain.KernelSessionSuccessor {
			h.openSuccessor(ctx, c)
			continue
		}
		if c.Call == domain.ModuleSessionPurged {
			outcomes = append(outcomes, h.purgeCall(ctx, c)...)
			continue
		}
		m, ok := h.reg.Get(c.Module)
		if !ok {
			// a session pins only modules a node offered; this node lacks one
			// (another node's build): it stays owed for a node that has it
			h.log.WarnContext(ctx, "module lifecycle: this node has no such module; the call stays owed", slog.String(string(telemetry.KeyModule), c.Module),
				slog.String("call", c.Call), slog.String(string(telemetry.KeySessionID), c.Session))
			h.deferCall(ctx, c)
			continue
		}
		err := h.call(ctx, c.Session, c.Module, c.Call, func(ctx context.Context) error { return lifecycleCall(ctx, m, c) })
		if err != nil { // it stays owed: a later sweep makes it again
			if c.Call == record && c.Call != domain.ModuleSessionDeleted {
				h.recordFailure(ctx, c, err)
			}
			h.deferCall(ctx, c)
			continue
		}
		if err := h.coord.AckLifecycleCall(ctx, c.Session, c.ID); err != nil {
			// made, not acknowledged: the next sweep makes it again (idempotent)
			h.log.WarnContext(ctx, "module lifecycle: the call was made but its acknowledgment failed; it is made again", slog.String(string(telemetry.KeyModule), c.Module),
				slog.String("call", c.Call), slog.String(string(telemetry.KeySessionID), c.Session), slog.Any("error", err))
		}
	}
	return outcomes
}

// purgeCall makes a session_purged call: every module of the node that
// implements module.SessionPurger hears it, in name order, whatever the
// session's app declared. It is acknowledged once every one of them
// succeeded; otherwise it stays owed and all are told again (idempotent).
func (h *moduleHost) purgeCall(ctx context.Context, c domain.LifecycleCall) []domain.ModuleOutcome {
	ref := module.SessionRef{ID: c.Session, App: c.App, Partition: c.Partition, Revision: c.Revision}
	names := h.reg.Names()
	sort.Strings(names)
	var outcomes []domain.ModuleOutcome
	failed := false
	for _, n := range names {
		m, _ := h.reg.Get(n)
		p, ok := m.(module.SessionPurger)
		if !ok {
			continue
		}
		o := domain.ModuleOutcome{Module: n, OK: true}
		if err := h.call(ctx, c.Session, n, c.Call, func(ctx context.Context) error { return p.SessionPurged(ctx, ref) }); err != nil {
			o.OK, o.Error = false, err.Error()
			failed = true
		} else if k, ok := m.(module.PurgeKeeper); ok {
			// what it keeps by design is a reading for the operator: a
			// failure to read it leaves the purge done, and is logged
			kept, err := k.KeptAfterPurge(ctx, ref)
			if err != nil {
				h.log.WarnContext(ctx, "module lifecycle: could not read what a module keeps past a purge", slog.String(string(telemetry.KeyModule), n),
					slog.String(string(telemetry.KeySessionID), c.Session), slog.Any("error", err))
			}
			o.Kept = kept
		}
		outcomes = append(outcomes, o)
	}
	if failed {
		h.deferCall(ctx, c)
		return outcomes
	}
	if err := h.coord.AckLifecycleCall(ctx, c.Session, c.ID); err != nil {
		h.log.WarnContext(ctx, "module lifecycle: the call was made but its acknowledgment failed; it is made again", slog.String("call", c.Call),
			slog.String(string(telemetry.KeySessionID), c.Session), slog.Any("error", err))
	}
	return outcomes
}

// deferCall puts an owed call that was not made behind every call
// attempted before now (domain.Sessions.DeferLifecycleCall). Its failure
// leaves the call where it was: it is still owed, only not moved.
func (h *moduleHost) deferCall(ctx context.Context, c domain.LifecycleCall) {
	if err := h.coord.DeferLifecycleCall(ctx, c.Session, c.ID, h.clock.Now()); err != nil {
		h.log.WarnContext(ctx, "module lifecycle: the failed call could not be moved behind the others; it stays owed where it was", slog.String(string(telemetry.KeyModule), c.Module),
			slog.String("call", c.Call), slog.String(string(telemetry.KeySessionID), c.Session), slog.Any("error", err))
	}
}

// openSuccessor makes the kernel's owed call of a session that ended
// naming its successor: its open (usecase.OpenSuccessor), which settles
// the row when it opens it or gives it up; any other failure leaves it
// owed for the next sweep.
func (h *moduleHost) openSuccessor(ctx context.Context, c domain.LifecycleCall) {
	log := h.log.With(slog.String(string(telemetry.KeySessionID), c.Session), slog.String(string(telemetry.KeyBundleApp), c.App))
	if h.successors == nil {
		log.WarnContext(ctx, "successor: this node opens no successors; the call stays owed")
		h.deferCall(ctx, c)
		return
	}
	ctx, span := h.tracer.Start(ctx, "arbor.session.successor", trace.WithAttributes(
		attribute.String(string(telemetry.KeySessionID), c.Session), attribute.String(string(telemetry.KeyBundleApp), c.App)))
	defer span.End()
	next, err := h.successors.Do(ctx, c)
	switch {
	case err == nil:
		log.InfoContext(ctx, "successor: opened", slog.String("successor", next.ID))
	case usecase.SuccessorGivenUp(err):
		span.RecordError(err)
		log.WarnContext(ctx, "successor: given up; the partition is free", slog.Any("error", err))
	default:
		span.RecordError(err)
		log.WarnContext(ctx, "successor: not opened; a later sweep tries again", slog.Any("error", err))
		h.deferCall(ctx, c)
	}
}

// lifecycleCall makes one owed call on m.
func lifecycleCall(ctx context.Context, m module.Module, c domain.LifecycleCall) error {
	ref := module.SessionRef{ID: c.Session, App: c.App, Partition: c.Partition, Revision: c.Revision}
	switch c.Call {
	case domain.ModuleSessionClosed:
		return m.SessionClosed(ctx, ref)
	case domain.ModuleSessionDeleted:
		return m.SessionDeleted(ctx, ref)
	case domain.ModuleSessionForked:
		from := module.SessionRef{ID: c.From, App: c.App, Partition: c.Partition, Revision: c.Revision}
		if af, ok := m.(module.ActorForker); ok {
			// a module whose state names actors hears how the fork renamed them
			return af.SessionForkedAs(ctx, from, ref, c.At, c.AsOf, c.Actors)
		}
		return m.SessionForked(ctx, from, ref, c.At, c.AsOf)
	case domain.ModuleSessionImported:
		im, ok := m.(module.SessionImporter)
		if !ok {
			return nil // it keeps nothing per session to restore
		}
		from := module.SessionRef{ID: c.From, App: c.App, Partition: c.Partition, Revision: c.Revision}
		return im.SessionImported(ctx, ref, from, c.Export, c.Actors)
	}
	return domain.Internal("unknown lifecycle call "+c.Call, nil)
}

// recordFailure writes the module_failed fact of a failed call on its
// session's ledger.
func (h *moduleHost) recordFailure(ctx context.Context, c domain.LifecycleCall, err error) {
	f := domain.ModuleFailure{Module: c.Module, Call: c.Call, Error: err.Error(), From: c.From, At: c.At}
	raw, _ := json.Marshal(f)
	if aerr := h.coord.AppendEvents(ctx, c.Session, []domain.LedgerEvent{{Kind: domain.LedgerEventModuleFailed, Payload: raw}}, h.clock.Now()); aerr != nil {
		h.log.WarnContext(ctx, "module lifecycle: the failure could not be recorded on the session", slog.String(string(telemetry.KeySessionID), c.Session), slog.Any("error", aerr))
	}
}

// call makes one call under its span (arbor.module.<call>), logging a
// failure.
func (h *moduleHost) call(ctx context.Context, sessionID, name, call string, run func(ctx context.Context) error) error {
	ctx, span := h.tracer.Start(ctx, "arbor.module."+call, trace.WithAttributes(
		append(telemetry.Facets{SessionID: sessionID}.Attributes(), telemetry.KeyModule.String(name))...))
	defer span.End()
	err := run(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		h.log.WarnContext(ctx, "module lifecycle call failed", slog.String(string(telemetry.KeyModule), name), slog.String("call", call),
			slog.String(string(telemetry.KeySessionID), sessionID), slog.Any("error", err))
	}
	return err
}
