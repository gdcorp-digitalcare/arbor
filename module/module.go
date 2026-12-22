// Package module is the interface of a resource module
// (docs/2026-10-04-design-resource.md §1): a resource compiled into the node, with
// six faces. A bundle declares which modules its app uses; it cannot ship
// one. A node registers its modules with arbor.WithModule; one a bundle
// declares that the node lacks refuses the publish.
//
//   - To the catalog: Declare checks a bundle's declaration at publish.
//   - To the kernel: SessionClosed, SessionDeleted, SessionForked and
//     SessionExport, the generic lifecycle. A module that keeps nothing per
//     session returns nil; each call must be idempotent: the kernel owes it
//     until the module returns no error (domain.LifecycleCall), so it may
//     come again, later (a failed one; one a node made and died before
//     acknowledging).
//   - To behaviors: For gives what one actor may call (a Capability): its
//     Methods from a bundle's code (ctx.use('<module>').call(...)), its Tools
//     to an agent's model, its Context to an agent's window.
//   - To the edge and to access: Routes, mounted under
//     /v1/apps/{app}/m/{module}/…, each checked against its Action
//     (or the module's own Admit) before the handler runs; Actions, which
//     a bundle grants to roles.
//   - To the console: Views.
//   - To the configuration: Settings, the module's section of an app's
//     configuration (docs/configuration-model.md §6): a tagged struct under
//     a name, which the catalog composes beside the kernel's sections into
//     the one schema, and the module reads resolved for an actor
//     (SettingsOf).
//
// Every write a method or a tool makes takes the call's id (CallInfo.CallID)
// and is idempotent on it, so a retried step is safe.
//
// The package imports only domain; the root package wires a module to the
// loop, the script host, the edge and the lifecycle.
package module

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Module is one resource compiled into the node.
type Module interface {
	// Name is the module's name ("memory", "artifacts"): the key a bundle
	// declares it under and the first segment of its actions
	// (domain.ValidModuleName).
	Name() string

	// Declare checks a bundle's declaration (uses.<name>; null when the
	// bundle declares it with no configuration) when the bundle is
	// published and when a session pins it, and returns it as the session
	// pins it. An error is the bundle's mistake: its message (and a
	// domain.Error's field details, placed under uses.<name>) reaches the
	// publisher.
	Declare(decl json.RawMessage) (Declared, error)

	// SessionClosed is called once a session of an app using the module has
	// closed; SessionDeleted when it is deleted; SessionForked when a
	// session was forked from another at a ledger position: the module
	// decides what the fork sees (a copy, a reference, nothing), as of
	// asOf, the time of the origin's ledger entry at that position (what
	// was written at or before it, at its state then; zero: as it stands
	// now). Each is
	// made at least once, from the kernel's record of the calls it owes
	// (domain.LifecycleCall), and must be idempotent, also when made again
	// later: a fork made again keeps what the fork wrote since, a close or a
	// delete made again after the delete brings nothing back. An error is
	// logged, recorded on the session and made again on the next sweep, and
	// never fails the session operation.
	SessionClosed(ctx context.Context, s SessionRef) error
	// SessionDeleted is made at an archive and at a purge (the session's rows
	// left the kernel's tables); SessionPurged (SessionPurger) is the
	// purge-only call.
	SessionDeleted(ctx context.Context, s SessionRef) error
	SessionForked(ctx context.Context, from, to SessionRef, at int64, asOf time.Time) error
	// SessionExport is what the module keeps for a session (its own
	// state, not the partition's or the app's), as JSON, for the session's
	// archive (docs/2026-10-04-design-archive.md §2): called before an archive is
	// written, before SessionDeleted removes it. It reads, never writes;
	// the same state exports the same bytes; a session it never saw
	// exports its empty form. An error stops the archive (it is retried
	// whole).
	SessionExport(ctx context.Context, s SessionRef) (json.RawMessage, error)

	// For is the module as one actor sees it, under the declaration its
	// session pinned.
	For(a ActorScope, d Declared) Capability

	// Routes are the module's HTTP routes; Actions what they and its
	// methods check; Views what the console shows.
	Routes() []Route
	Actions() []Action
	Views() []View

	// Settings is the module's section of an app's configuration: nil for a
	// module with no configuration of its own. The registry collects them,
	// the root composes them into the configuration's walk
	// (catalog.ComposeSettings), and the module decodes its own with
	// SettingsOf.
	Settings() *Settings
}

// Settings is a module's section of an app's configuration
// (domain.SettingsSection): Section its name, the first segment of its keys
// (coding: coding.repo.<alias>.url); Tag the section's own facts as a
// field's arbor tag writes them (scope=env,live), which its fields inherit
// unless they say otherwise; Zero a pointer to the section's struct, an arbor
// tag on every field (scope=env for a key that binds the app to the
// environment's records, live where the module reads it live, secret for a
// credential, which is then a reference only); Docs each path's words
// (description, example, enum, default), keyed by the schema path with the
// section's name first. A struct that is a domain.SettingsChecker checks its
// own values when a document is written.
type Settings = domain.SettingsSection

// Doc is one key's words in the schema.
type Doc = domain.SettingsDoc

// SettingsOf is a module's section of cfg decoded into T (a pointer to which
// is the face's Zero), resolved for the actor named (by its definition's
// name; "": none) in a session given session's settings: each key the
// session level, else the actor's override (actor.<actor>.<section>.<path>,
// for a key tagged actor), else the configuration's value, as domain.Resolve
// resolves one (SettingsWalk.ResolveSection over the face's own walk). The
// zero T when nothing sets the section.
func SettingsOf[T any](cfg *domain.AppSettings, face *Settings, actor string, session domain.SessionSettings) (T, error) {
	var out T
	if face == nil {
		return out, domain.Internal("module: no settings face", nil)
	}
	w, err := domain.ComposeSettings(*face)
	if err != nil {
		return out, domain.Internal("module: compose "+face.Section, err)
	}
	raw, err := w.ResolveSection(cfg, actor, session, face.Section)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, domain.Invalid(fmt.Sprintf("the %s section does not decode", face.Section), domain.FieldDetail(face.Section, "format.json", err.Error()))
	}
	return out, nil
}

// Declared is a declaration a module accepted, as the session pins it: the
// module's own JSON. For decodes it.
type Declared = json.RawMessage

// SessionRef is the session a lifecycle call or a capability is about.
type SessionRef struct {
	ID        string
	App       string
	Partition string
	Revision  int
	// Kind is the session's kind (domain.SessionKind): a module may treat
	// a replay differently (the outbound module never pushes one); "" is
	// live.
	Kind domain.SessionKind
}

// RefOf is the session's reference.
func RefOf(s domain.Session) SessionRef {
	return SessionRef{ID: s.ID, App: s.App, Partition: s.Partition, Revision: s.Revision, Kind: s.Kind.OrLive()}
}

// ActorScope is one actor a capability is made for: its session, its id,
// its definition's name, its parent and its kind (domain.DefinitionActor
// or domain.DefinitionAgent). Modules is the actor's definition's
// configuration by host module (domain.Agent.Modules: what `.artifacts()`,
// `.docs()` declared), which a module reads for the parts that are its
// own. State is the actor's own state under the module's name
// (state.<module>) as the actor has it now: in an agent's turn, what its
// calls set so far; nil outside one.
type ActorScope struct {
	Session    SessionRef
	Actor      string
	Definition string
	Parent     string
	Kind       string
	Modules    map[string]json.RawMessage
	State      json.RawMessage
}

// Capability is a module as one actor sees it.
type Capability interface {
	// Tools are what a model may choose (agents only); the loop runs them
	// with its guardrails, held calls and call handle.
	Tools() []Tool
	// Methods are what a bundle's code may call:
	// ctx.use('<module>').call('<method>', args).
	Methods() map[string]Method
	// Context is optional text for an agent's window (an index), added to
	// its dynamic tail on every model call; "" adds nothing.
	Context(ctx context.Context) (string, error)
}

// CallInfo is one call of a method or a tool: the call's id, which every
// write is idempotent on (the id of the enclosing recorded call, tool call
// or step); the session and the actor; and the identity the turn runs as.
// Handle is the loop's handle when a model called a tool (record an event,
// report cost, draw randomness, hold the call); nil for a method.
//
// A call made from a step can also act on that step, through what the host
// fills in (each nil when the host cannot, the module then does without):
//
//   - Emit puts an entry on the calling actor's outbox, For none
//     (domain.ToNoOne: recorded and matched by bindings, never shown at a
//     Gateway), committed with the step that makes the call. A route's
//     call has no step: nothing is emitted.
//   - State is the actor's state under the module's name as the call
//     starts; UpdateState changes it atomically (fn gets the current
//     value, what earlier and concurrent calls of the turn set included,
//     and returns the new one or an error that changes nothing), committed
//     with the call's result (domain.StepCall.UpdateState). Only an
//     agent's tool call keeps state.
//   - Journal sets what the agent's journal keeps of this call's result
//     instead of the result (a placeholder): the model has the result for
//     the turn that made the call.
//   - Cost reports what the call cost (a priced domain.CostCall: its Name
//     the module's, e.g. "coding.shell"; the host sets its kind) through
//     the meter, on the record of the call that made it: a tool call's
//     handle (domain.ToolCall.ReportCost), the recorded call (ctx.call)
//     whose function made a method's call, else the step. It is committed
//     once, with that record; a call answered from its record on a resumed
//     turn is never made again, so it is never reported again. A route's
//     call has no step: nothing is metered.
type CallInfo struct {
	CallID   string
	Session  SessionRef
	Actor    string
	Identity domain.Identity
	Handle   domain.ToolCall

	Emit        func(typ string, body json.RawMessage) error
	State       json.RawMessage
	UpdateState func(fn func(cur json.RawMessage) (json.RawMessage, error)) error
	Journal     func(placeholder json.RawMessage)
	Cost        func(c domain.CostCall)
}

// Method is one operation a bundle's code may call. args and the result
// are JSON.
type Method func(ctx context.Context, call CallInfo, args json.RawMessage) (json.RawMessage, error)

// Tool is one tool a module gives an agent's model.
type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage // a JSON Schema object
	Annotations domain.ToolAnnotations
	Call        func(ctx context.Context, call CallInfo, args json.RawMessage) (json.RawMessage, error)
	// Keys are the declared names the tool writes under
	// (domain.LoopTool.Keys): a reply printing one as a tag is a leaked call.
	Keys []string
	// Recorded says the tool's effects are outside the session (a workspace's
	// tree, a remote), so a fork answers its calls from the origin's record
	// as it does the registry's and the bundle's tools (domain.LoopTool.Recorded);
	// false, it acts on the session's own state and always runs.
	Recorded bool
}

// Route is one HTTP route of a module, mounted under
// /v1/apps/{app}/m/{module}. Path is relative to that mount and may
// hold {name} segments and a final {name...}; the handler reads them with
// r.PathValue. Action is what the caller must be granted; Needs is the
// scope the edge resolves first (domain.ModuleNeedsApp, …Partition,
// …Session; "" is app). Scopes are coarse scopes the caller must hold
// beside the action, for a route that runs the node's own use cases on the
// caller's behalf (the quality module's promote needs the draft's
// settings:write); the edge checks them as it checks a route table
// route's scope. Admit, when set, is the module's own rule for a caller
// the action refuses: true lets it reach the handler, whose operation then
// judges it (the artifacts module's owner rule: a signed-in participant
// granted nothing of the module reaches its read routes and is shown only
// what it owns; its write routes admit a participant granted any of its
// actions on some kind); the edge asks it as Serve does, after
// the action. The handler never reads credentials: the request carries
// the resolved scope and caller.
type Route struct {
	Method  string
	Path    string
	Action  string
	Needs   string
	Scopes  []string
	Admit   func(req Request) bool
	Handler func(w http.ResponseWriter, r *http.Request, req Request) error
}

// Admits reports whether the route lets req's caller reach its handler:
// it is granted the route's action, or the module's Admit says so.
func (rt Route) Admits(req Request) bool {
	return req.Caller.May(domain.Action(rt.Action)) || rt.Admit != nil && rt.Admit(req)
}

// Request is a module route's resolved request.
type Request struct {
	Scope    domain.ModuleScope
	Caller   domain.Caller
	Declared Declared
}

// Action is one action a module adds (domain.ValidModuleAction, its own
// name as the first segment).
type Action = domain.ModuleActionInfo

// View is one view the console shows for a module.
type View = domain.ModuleView

// NoContext is Capability.Context for a capability with no window text.
func NoContext(context.Context) (string, error) { return "", nil }

// SessionOpener is a module that keeps something per session from its
// start (the outbound module's cursors): told of a session of an app
// using it, with the declaration the session pins, before the kernel
// writes the session, so nothing the session writes comes before it. An
// error fails the creation; a creation that fails after it leaves what
// the module wrote for a session that never existed, which the module
// must tolerate. Idempotent.
type SessionOpener interface {
	SessionOpening(ctx context.Context, s SessionRef, d Declared) error
}

// SessionPurger is a module that keeps data about a session an archive
// must not drop (a grade of the quality module, a record that outlives the
// rows): told once the session is purged, and only then (SessionDeleted
// fires at an archive too), it drops everything it keeps for the session.
// Every module of the node that implements it is told of every purged
// session, whatever its app's bundle declares (a session graded on demand
// never declared the quality module). Owed and retried like the other
// lifecycle calls, so it must be idempotent, and a session it knows
// nothing of is no error.
type SessionPurger interface {
	SessionPurged(ctx context.Context, s SessionRef) error
}

// PurgeKeeper is a SessionPurger that keeps, by design, copies of a purged
// session's content past its purge (the quality module's cases and their
// prefix files): asked after its SessionPurged succeeded, it names them
// (domain.ModuleOutcome.Kept), nil when it keeps none. It reads only.
type PurgeKeeper interface {
	KeptAfterPurge(ctx context.Context, s SessionRef) (*domain.PurgedKept, error)
}

// SessionFollower is a module no bundle declares that keeps something per
// live session all the same (the quality module's monitors, which follow
// the sessions their filters admit): told of every session about to be
// written, with the labels it opens with (its ingress among them), it
// answers the declaration the session pins under uses.<name>, or nil to
// pin nothing. A session that pins one is the module's as a declared
// module's is: it is told SessionOpening, owed the session's lifecycle
// calls and asked SessionDrained, so the follower writes nothing here (the
// opening does). An error fails the creation.
type SessionFollower interface {
	SessionFollows(ctx context.Context, s SessionRef, labels map[string]string) (Declared, error)
}

// SessionDrainer is a module whose work for a session goes on after the
// session closed (the outbound module's deliveries of a root's stream): an
// archive or a purge removes what that work reads (the rows, the streams,
// the module's own records), so it asks first, and a module not done
// refuses, retryably: nothing is removed and the archive or the purge is
// tried again later, so nothing is dropped without a word. A module with
// nothing in flight after a close needs none.
type SessionDrainer interface {
	SessionDrained(ctx context.Context, s SessionRef) error
}

// SessionDropper is a SessionDrainer that can give up what it still owes a
// session when an operator forces an archive or a purge (?force=true,
// --force): it records the drop where its work for the session is logged
// (the outbound module's cursor log, which the archive keeps) and is done
// with the session, so the archive or the purge goes ahead. A drainer that
// is no dropper refuses a forced archive as an unforced one.
type SessionDropper interface {
	SessionDrop(ctx context.Context, s SessionRef) error
}

// PartitionDeleter is a module that keeps state across a partition of an
// app beyond its sessions (the artifacts module's partition instances and
// their content, the memory module's partition notes): a partition's
// erase (usecase.ErasePartition) asks it to remove that state once the
// partition's sessions are purged. Idempotent: an erase made again calls
// it again.
type PartitionDeleter interface {
	DeletePartition(ctx context.Context, app, partition string) error
}

// PartitionQuiescer is a module whose own work holds sessions open in a
// partition of an app (the quality module's runs, whose replays are sessions
// of it or copies of its ledger): a partition's erase (usecase.ErasePartition)
// asks it to end that work first, before it checks the partition for sessions
// that have not ended, so what a module started does not refuse the erase.
// It returns once the work has ended (or fails, naming what has not), and
// made again with nothing running it does nothing.
type PartitionQuiescer interface {
	QuiescePartition(ctx context.Context, app, partition string) error
}

// ParticipantDeleter is a module that keeps state about one person of an
// app across sessions (the connections module's statuses of their
// authorizations): a participant's erase (usecase.EraseParticipant) asks it
// to remove that state, by the person's subject. Idempotent.
type ParticipantDeleter interface {
	DeleteParticipant(ctx context.Context, app, subject string) error
}

// SessionImporter is a module that gives a session imported from an
// archive back what it exported into that archive (Module.SessionExport):
// export is its own export as the archive holds it, from the session the
// archive was written of (from: its id and app, a session this node may
// never have had), and actors how the import renamed the actors (archived
// id → new id). A module that keeps nothing per session needs none (the
// kernel makes no call to a module that is not one). Idempotent, like
// every lifecycle call: made again, it restores nothing twice.
type SessionImporter interface {
	SessionImported(ctx context.Context, s, from SessionRef, export json.RawMessage, actors map[string]string) error
}

// ActorForker is a module whose per-session state names actors by id (the
// memory module's notes among an actor or a spawn group). A fork gives the
// actors it copies new ids, so on a fork the kernel calls SessionForkedAs
// in place of SessionForked, with how it renamed them (origin id → fork
// id). Idempotent, like every lifecycle call.
type ActorForker interface {
	SessionForkedAs(ctx context.Context, from, to SessionRef, at int64, asOf time.Time, actors map[string]string) error
}
