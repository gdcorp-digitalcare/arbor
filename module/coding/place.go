package coding

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine"
)

// place is where one workspace's tree and processes are, in the terms of
// the workspace actor's methods: every operation the methods and the ws_
// tools perform on a workspace goes through it. It is the thin part: it runs
// what it is asked and keeps no row. What is the node's stays above it, in
// the module: the approval of a command and its holds, the agents' held
// waits on processes (host.Waits, which works through placeRunner), the
// guide's wording, the row's left-out fact and head. A place hands back what
// it did and the module writes the row.
//
// The node's own engines are the one implementation (localPlace); the module
// reaches an engine by no other way (TestOnlyThePlaceReachesTheEngine).
// What only an in-process engine has (its event wake, its output callback)
// stays behind Watch and Events: a place is polled, so another
// implementation serves the same reads from its host.
//
// A repository's credential is resolved by the engine through its
// configuration, as the engine builds it (live.go); a place that has no
// engine of the node's takes it as an argument of the call that needs it
// (Operate's cred), resolved by the module on the node: a place never
// resolves a secret.
type place interface {
	// Admit refuses, before an open reads its input, what this place cannot
	// take on this node (no git, a shared fleet, no provisioner).
	Admit(ctx context.Context) error
	// Open places the workspace of o in this place and records its row: the
	// row as stored. The module has read the settings, built the policy and
	// resolved the repository; the place does the rest of what is its own.
	Open(ctx context.Context, o opening) (Workspace, error)
	// Reach is nil when the place can run operations on w now: for the local
	// place, its engine is built (or already live), for a remote one its host
	// is open; an error says why not, as the refusal the operation answers (a
	// host that is not open yet: retryable, its state in the details).
	Reach(ctx context.Context, w Workspace) error
	// Operate performs op of w (the file, git, shell and process operations)
	// as the engine does: a refusal is the error. cred is the repository's
	// credential, resolved by the module for a push on a place that has
	// no engine of the node's (nil for every other call, and always for the
	// local place, whose engine resolves its own).
	Operate(ctx context.Context, w Workspace, call engine.Call, op string, args json.RawMessage, cred *GitCredential) (engine.Reply, error)
	// Standing is where w stands: its head, its tree, its sandbox.
	Standing(ctx context.Context, w Workspace) (engine.Standing, error)
	// Events are what w's engine recorded after from, at most limit: the
	// read a wake is made from, served by polling where there is no wake.
	Events(ctx context.Context, w Workspace, from engine.Cursor, limit int) (engine.EventRead, error)
	// Checkpoint commits w's tree as a checkpoint for reason and answers the
	// encoded reply.
	Checkpoint(ctx context.Context, w Workspace, reason string) (json.RawMessage, error)
	// FinalCheckpoint commits w's dirty tree at its end; nil says it did
	// nothing (no git, no tree). The module writes the row from the answer.
	FinalCheckpoint(ctx context.Context, w Workspace, reason string) (*checkpointed, error)
	// ProcessTable is w's process table as the engine holds it now: the
	// strict read the waits answer from. A place that is closed or cannot be
	// read is an error, never an empty table.
	ProcessTable(ctx context.Context, w Workspace) ([]engine.ProcessView, error)
	// Processes are w's background processes as the workspace listing shows
	// them. An error is a place that could not be read, never none.
	Processes(ctx context.Context, w Workspace) ([]engine.ProcessView, error)
	// Kept are w's processes as its state keeps them after its end.
	Kept(ctx context.Context, w Workspace) ([]engine.ProcessView, error)
	// PushPlan is the plan of w's push.
	PushPlan(ctx context.Context, w Workspace) (engine.PushPlan, error)
	// End lets go of what the place holds of w for good (its processes
	// killed and their ends recorded). An error says it could not.
	End(ctx context.Context, w Workspace, reason string) error
	// Remove removes w's tree and state.
	Remove(ctx context.Context, w Workspace) error
	// Watch is one pass over what the place holds: its ports, its quota, the
	// wake it owes.
	Watch(ctx context.Context) error
	// Recover brings back at a node's start what the place holds for a
	// running process or a held wait.
	Recover(ctx context.Context)
	// Stop lets go of everything the place holds, the rows left as they are.
	Stop(ctx context.Context, reason string)
}

// placeOf is the place of w: its host's when the row has one, else this
// node's own engines.
func (m *Module) placeOf(w Workspace) place {
	m.useMu.RLock()
	use := m.use
	m.useMu.RUnlock()
	switch {
	case use != nil:
		return use
	case w.Host.Remote():
		return remotePlace{m: m}
	}
	return localPlace{m}
}

// places are every place the node holds.
func (m *Module) places() []place {
	local := m.placeOf(Workspace{})
	if remote := m.placeOf(Workspace{Host: HostPlacement{State: HostProvisioning}}); remote != local {
		return []place{local, remote}
	}
	return []place{local}
}

// opening is what an open hands the place it chose: the row as far as the
// module made it, the policy it opened under (also in w.Policy), and where
// the repository is.
type opening struct {
	W      Workspace
	Policy Policy
	// Request is what the module resolved of the input: the repository's
	// URL (an alias's) or the local clone, and the ref.
	URL, Local, Ref string
}

// GitCredential is a repository's credential as one call carries it: the
// value the module resolved on the node, which prints, formats and logs
// without it.
type GitCredential struct{ token string }

func (c GitCredential) String() string   { return "GitCredential{[redacted]}" }
func (c GitCredential) GoString() string { return c.String() }

// openPlace is the place an open is made in: the host's of the backend the
// environment names (coding.workspace.provisioner), this node's engines when
// it names none. A test may make the module open every workspace on one
// backend (OpenOn).
func (m *Module) openPlace(backend string) place {
	if m.remoteOn != "" {
		backend = m.remoteOn
	}
	if backend != "" {
		return remotePlace{m: m, backend: backend}
	}
	return m.placeOf(Workspace{})
}

// backendOf is the backend the settings place a workspace on: "" for this
// node's own engines (coding.workspace.provisioner unset or local).
func backendOf(set Config) string {
	if set.Workspace == nil || set.Workspace.Provisioner == BackendLocal {
		return ""
	}
	return set.Workspace.Provisioner
}

// backendsHave says which backends the node has, for a refusal that names one it lacks.
func (m *Module) backendsHave() string {
	names := m.Backends()
	if len(names) == 0 {
		return " (this node has none: --coding-docker-image names the Docker backend's image, and --coding-agentcore-region with --coding-agentcore-runtime name the AgentCore backend's runtimes)"
	}
	return " (this node has: " + strings.Join(names, ", ") + ")"
}

// recoverPlaces is Recover of every place.
func (m *Module) recoverPlaces(ctx context.Context) {
	for _, p := range m.places() {
		p.Recover(ctx)
	}
}

// listedProcesses are w's processes as the workspace listing shows them. A
// read that fails is logged and lists none: it never fails the listing.
func (m *Module) listedProcesses(ctx context.Context, w Workspace) []engine.ProcessView {
	vs, err := m.placeOf(w).Processes(ctx, w)
	if err != nil {
		level := slog.LevelWarn
		if domain.IsRetryable(err) {
			level = slog.LevelDebug // a host that is not open yet, or does not answer now
		}
		m.d.Logger.Log(ctx, level, "coding: a workspace's processes could not be read", slog.String("workspace", w.Actor), slog.Any("error", err))
		return nil
	}
	return vs
}
