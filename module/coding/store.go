package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/host"
	"github.com/loaapp/workspace/engine"
)

// The module's own rows (coding_workspace, coding_approval, coding_wait): the
// engine is one workspace's and keeps no record of any (its state is files
// under the workspace's state directory), so what a workspace is to the node
// is kept here. A workspace actor's row says where its tree is on the node,
// what it is a tree of, the branch and the commits, where its engine's state
// lives, which node holds it and the policy it opened under.

// The workspace's states (Workspace.State).
const (
	// StateOpen is a workspace with its tree on the node.
	StateOpen = "open"
	// StateForked is a fork's copy of a workspace (SessionForkedAs): the
	// row names its origin, and its tree is made at its first operation, at
	// the commit the forked actor's state records.
	StateForked = "forked"
	// StateClosed is a workspace whose actor ended: its tree is kept for
	// coding.keep, then pruned.
	StateClosed = "closed"
	// StatePruned is a closed workspace whose work tree the module removed.
	StatePruned = "pruned"
)

// HostState is where a remote workspace's host is in its life
// (Workspace.Host.State), kept beside the workspace's own State: the
// workspace is open or closed for the actor, the host is being made, up,
// stopped, gone or finished with. A local workspace has no host and the
// empty state.
type HostState string

// The host's states.
const (
	// HostProvisioning is a host being made: its handle or its setup is not
	// done, and Deadline bounds the wait.
	HostProvisioning HostState = "provisioning"
	// HostOpen is a host that answered ready.
	HostOpen HostState = "open"
	// HostStopped is a host stopped with its disk kept.
	HostStopped HostState = "stopped"
	// HostLost is a host that is gone or never became ready; the next
	// operation makes another.
	HostLost HostState = "lost"
	// HostClosed is a host that was destroyed or is finished with.
	HostClosed HostState = "closed"
)

// Valid says s is one of the host's states.
func (s HostState) Valid() bool {
	switch s {
	case HostProvisioning, HostOpen, HostStopped, HostLost, HostClosed:
		return true
	}
	return false
}

// HostPlacement says where a remote workspace's host is: the backend that
// made it, its handle and endpoint, its state and the generation of the
// host (a replacement after a loss is the next generation), and what the
// node that drives its provisioning holds. The zero value is a local
// workspace: no host, and every read treats the row as local.
type HostPlacement struct {
	// Backend is the provisioner that made the host, ID its handle there and
	// Endpoint where the daemon answers; each "" until known.
	Backend  string
	ID       string
	Endpoint string
	// State is the host's state; "" for a local workspace.
	State HostState
	// Generation counts the hosts the workspace has had (a rebuild after a
	// loss is the next generation); it never goes down.
	Generation int
	// Version counts the changes of the host (Store.SetHost adds one to it
	// on every change): the compare-and-set is on it, so of two nodes that
	// read the same host and each change it, one swaps, whether or not
	// the change moves the state. The store keeps it; a to's own is ignored.
	Version int
	// Reason is why the host is lost or closed, in words an agent can read.
	Reason string
	// Deadline bounds the state: a provisioning host not ready by then is
	// lost. The zero value is none.
	Deadline time.Time
	// NextAt is when the sweep next needs to look at the row (Store.Hosts
	// reads the rows due by it); the zero value is now.
	NextAt time.Time
	// CreatedAt is when this host was made, ActiveAt when it was last in use
	// (set when it opens and by an operation, written at most once a minute
	// per workspace per node; the idle stop reads it; zeroed when the host
	// ends) and StateAt the last change of State (the keep expiry of a stopped
	// or lost host reads it); each zero when not yet known.
	CreatedAt time.Time
	ActiveAt  time.Time
	StateAt   time.Time
	// TokenSHA256 is the hex SHA-256 of the host's bearer token, the hash
	// alone: the row never holds the token, which only the module derives
	// or holds in memory and the secret plane keeps.
	TokenSHA256 string
	// ReadyShown says the actor was told the host is ready; false while a
	// notice is owed.
	ReadyShown bool
	// AttendNode and AttendUntil are the lease of the node driving the host
	// (Store.Attend): one node at a time advances a provisioning host.
	AttendNode  string
	AttendUntil time.Time
	// SavedAt is when the workspace was last saved to its remote.
	SavedAt time.Time
	// SaveFailures counts the saves of this open host that were not whole since the last whole one, SaveCause
	// says why the last was not (the daemon's own words, cut to MaxSaveCause, kept as text and never read
	// back) and EndsBy when the host ends at the latest, where that is known: a host that holds work no save
	// carried says so on its row (remote_ephemeral.go).
	SaveFailures int
	SaveCause    string
	EndsBy       time.Time
}

// MaxSaveCause is the longest cause of a failed save the row keeps.
const MaxSaveCause = 240

// Remote says the row's workspace has a host (it is not local).
func (h HostPlacement) Remote() bool { return h.State != "" }

// Codes the module's store and lifecycle answer.
const (
	CodeWorkspaceNotFound = "not_found.workspace"
	CodeWorkspaceState    = "conflict.workspace_state"
)

// Workspace is one workspace actor's row (coding_workspace): where its tree
// lives on the node and what it is a tree of. The actor's own state holds
// what the agent was shown (the hashes, the head, dirty); the row holds what
// the actor's state should not (the node's paths, the policy the workspace
// opened under).
type Workspace struct {
	// Actor is the workspace actor's id, the row's key.
	Actor   string
	Session string
	App     string
	// Partition is the session's partition ("" for none): every secret the
	// workspace resolves (coding.env, the browser's redaction, the
	// repository's credential) is looked up in its app and partition
	// (docs/configuration-model.md §7).
	Partition string
	// Name is the actor's name among its siblings: the agent's tools name a
	// workspace by it.
	Name string
	// Alias is the repository alias it opened (coding.repo.<alias>), "" for
	// a local workspace; Local the existing clone a local workspace works
	// beside (coding.workspace.local), made canonical.
	Alias string
	Local string
	// Remote is the URL it clones from (the alias's, or the local clone's
	// origin, "" when it has none).
	Remote string
	// Mirror is the repository the work tree is a worktree of: the bare
	// mirror of the remote under --coding-home, or the local clone. Clone is
	// the work tree.
	Mirror string
	Clone  string
	// StateDir is the engine's state (engine/state/files): its processes,
	// their output, what an operation kept. Node is the node that holds the
	// tree and the state.
	StateDir string
	Node     string
	// Branch is the session's branch (arbor/<session>/<name>, or the
	// spawn's); Base the commit it opened at; Head the newest commit the
	// module made or saw on it.
	Branch string
	Base   string
	Head   string
	State  string
	// Origin is the actor a fork's workspace was copied from (StateForked);
	// "" for one opened afresh.
	Origin string
	// Policy is the environment's coding settings as the workspace opened
	// under them (Policy, as JSON): a workspace keeps one policy for its
	// life.
	Policy json.RawMessage
	// LeftOut is what the last checkpoint left out of the tree's commit: the
	// protected paths a command put there, which the engine never commits or
	// pushes (docs/2026-11-09-design-coding-tools.md §4). The zero value says none.
	LeftOut  LeftOut
	OpenedAt time.Time
	ClosedAt time.Time
	// Host is where a remote workspace's host is; the zero value is a local
	// workspace, whose tree is on Node.
	Host HostPlacement
}

// LeftOutListed is how many names of the paths a checkpoint left out the
// row keeps; the total is kept whole.
const LeftOutListed = 20

// LeftOut is a checkpoint's left-out fact kept on the workspace's row: the
// names (path and change, at most LeftOutListed), how many paths in all, and
// whether the tree is dirty by them alone (the engine's Checkpointed).
type LeftOut struct {
	Names []string `json:"names,omitempty"`
	Total int      `json:"total,omitempty"`
	// Hidden is how many of Total are paths the owner hides from reading
	// (coding.paths.deny_read): counted, never named, since a hidden path's
	// existence is the owner's (Names are protected paths alone).
	Hidden int  `json:"hidden,omitempty"`
	Only   bool `json:"only,omitempty"`
	// Inherited says the set is the origin's, copied when a fork's row was
	// made (SessionForkedAs): those paths are not in the fork's tree. A
	// checkpoint of the fork's own replaces the set with its own, never
	// inherited. It lives in the row's JSON text; no column.
	Inherited bool `json:"inherited,omitempty"`
}

func (l LeftOut) equal(o LeftOut) bool {
	if l.Total != o.Total || l.Hidden != o.Hidden || l.Only != o.Only || l.Inherited != o.Inherited || len(l.Names) != len(o.Names) {
		return false
	}
	for i := range l.Names {
		if l.Names[i] != o.Names[i] {
			return false
		}
	}
	return true
}

// inheritedLeftOut is the origin's set as a fork's row keeps it: a names
// list of its own, marked inherited; none stays none.
func inheritedLeftOut(l LeftOut) LeftOut {
	if !l.Any() {
		return LeftOut{}
	}
	l.Names = append([]string(nil), l.Names...)
	l.Inherited = true
	return l
}

// Any says a checkpoint left something out.
func (l LeftOut) Any() bool { return l.Total > 0 }

// Placed is what a fork's first operation made of its row (Materialize):
// the tree on this node, its state directory and its branch at the commit.
type Placed struct {
	Node     string
	Clone    string
	StateDir string
	Branch   string
	Base     string
	Head     string
}

// ApprovalStore keeps a person's approval of an agent's command (its
// engine.ApprovalKey) or of a workspace's push, for the session: who
// approved it and when. The session's approvals go with its rows
// (Store.DeleteSession).
type ApprovalStore interface {
	// RememberApproval keeps the approval of key in the session; a repeat
	// keeps the first.
	RememberApproval(ctx context.Context, session, key, by string, at time.Time) error
	// Approval is who approved key in the session, ok false when nobody
	// did.
	Approval(ctx context.Context, session, key string) (by string, ok bool, err error)
}

// CallRecord is what the node keeps of a changing call it sends to a host: the generation of the
// host it was first sent to, and who holds it now (a lease, so that two nodes handed the same call do
// not both send it). It says nothing of what the call did.
type CallRecord struct {
	Actor, Session, CallID string
	Generation             int
	// Holder is the node sending the call, until Until: a node that finds the call held by another
	// node, within its lease, does not send it.
	Holder string
	Until  time.Time
	At     time.Time
	// Attempts counts the times a node took the call to send it (1 at the first), so that a repeat is told from
	// the first send; Outcome is what the last send came to when it ended (the Outcome constants), "" while it is
	// not known (a send is on record with no answer).
	Attempts int
	Outcome  string
}

// What a send of a changing call came to, as EndCall records it.
const (
	// CallAnswered: the host answered (its reply is the call's, and may be lost on the way to the actor).
	CallAnswered = "answered"
	// CallRefused: the host refused the call, so nothing was done and a repeat is a new decision.
	CallRefused = "refused"
)

// CallStore keeps which host generation each changing call was first sent to, and who is sending it:
// the node writes it before it sends, and reads it back when the same call comes again, so that a call
// that may have run on a host that was since replaced is never run a second time on the new one (the
// new host has no memory of the old one's call ids), and a call that two nodes are handed at once is
// sent by the one that wrote the record first.
type CallStore interface {
	// RecordCall keeps the call if no record of it exists, and returns the record as kept. mine says the
	// caller may send the call: no record existed, or the record is of the same generation and is held by
	// the caller already or its lease is out (the caller then holds it). A record of another generation
	// is returned with mine false, and so is one of the same generation held by another node within its
	// lease. The decision is one statement, not a read and a write.
	RecordCall(ctx context.Context, r CallRecord) (kept CallRecord, mine bool, err error)
	// EndCall lets go of the caller's hold on a call and records what the send came to (CallAnswered,
	// CallRefused, or "" for a send with no answer: a host cut off, unreachable): a repeat is then the next
	// holder's. A hold that is another node's is left.
	EndCall(ctx context.Context, actor, callID, holder, outcome string) error
	// ForgetCalls removes the records made before the time, and says how many.
	ForgetCalls(ctx context.Context, before time.Time) (int, error)
}

// OwedDestroy is a host the node asked a backend to destroy and the backend would not: kept until it is
// done, whatever becomes of the workspace's row, on a backend that cannot list its hosts to find it
// again. EndsBy is when the backend ends the host by itself at the latest (zero: no stated end), after
// which the debt is dropped.
type OwedDestroy struct {
	Backend, Handle, Actor, Session string
	Generation                      int
	FirstFailure, NextAttempt       time.Time
	EndsBy                          time.Time
	Attempts                        int
	Cause                           string
}

// OwedStore keeps the destroys that are owed. There is no lease on a debt: two nodes may ask the backend for the same destroy at the same
// time, which is harmless because a destroy is idempotent by the provisioner's contract (a host that is not there is not an error), and the
// attempt count and the next attempt are last-writer-wins. A debt's rows outlive the workspace's row, a purge and a delete included: they
// are removed when the destroy is done or when EndsBy, the end the backend states for the host, has passed.
type OwedStore interface {
	// OweDestroy keeps the debt; a repeat keeps the first.
	OweDestroy(ctx context.Context, o OwedDestroy) error
	// DueDestroys are the debts whose next attempt is due, oldest first, at most limit.
	DueDestroys(ctx context.Context, now time.Time, limit int) ([]OwedDestroy, error)
	// DestroyAttempted counts a failed attempt, sets the next and the cause (cut to MaxSaveCause).
	DestroyAttempted(ctx context.Context, backend, handle string, next time.Time, cause string) error
	// DestroyDone removes the debt (a destroy made, or given up); a repeat is no error.
	DestroyDone(ctx context.Context, backend, handle string) error
	// OwedDestroys are every debt, for the tests and the consistency checker.
	OwedDestroys(ctx context.Context) ([]OwedDestroy, error)
}

// Store is the coding module's storage: the workspaces' rows, the session's
// approvals and the agents' held waits (host.Store). A memory, a SQLite and
// a Postgres implementation, held to one contract (module/coding/storetest).
type Store interface {
	// Create stores w when its actor has no row, and returns the row as
	// stored with created true; when the actor has one it is returned
	// unchanged, created false (a repeated open is harmless).
	Create(ctx context.Context, w Workspace) (Workspace, bool, error)
	// Get is the actor's row; not_found.workspace when it has none.
	Get(ctx context.Context, actor string) (Workspace, error)
	// List is the session's rows, by OpenedAt then actor.
	List(ctx context.Context, session string) ([]Workspace, error)
	// Materialize gives a forked row its tree: forked → open, with p. On an
	// open row with the same clone it changes nothing; on any other it is
	// conflict.workspace_state. not_found.workspace.
	Materialize(ctx context.Context, actor string, p Placed) (Workspace, error)
	// SetHead records the newest commit of an open row.
	// not_found.workspace; conflict.workspace_state when it is not open.
	SetHead(ctx context.Context, actor, head string) error
	// SetLeftOut records what the last checkpoint left out, replacing the
	// row's earlier fact. not_found.workspace; conflict.workspace_state when
	// the row is not open.
	SetLeftOut(ctx context.Context, actor string, l LeftOut) error
	// Close ends a row: open or forked → closed at at. A closed or pruned
	// row is unchanged (its first close stands). not_found.workspace.
	Close(ctx context.Context, actor string, at time.Time) error
	// Prune marks a closed row pruned; a pruned one is unchanged; an open
	// or forked one is conflict.workspace_state. not_found.workspace.
	Prune(ctx context.Context, actor string) error
	// Closed is the closed (not pruned) rows closed at or before before,
	// oldest close first, at most limit (0: all): what the prune pass
	// reads.
	Closed(ctx context.Context, before time.Time, limit int) ([]Workspace, error)
	// Held is the open rows whose tree node holds, by OpenedAt then actor:
	// what a node reads at its start to bring their engines back.
	Held(ctx context.Context, node string) ([]Workspace, error)
	// SetHost changes a remote row's host by compare-and-set on its version:
	// when the row's host version is version and the row has a host, the
	// host becomes to (every field but the lease, which Attend keeps, and
	// the version, which becomes version+1) and the row as it is now is
	// returned with swapped true; otherwise nothing changes and the row as
	// it is now is returned with swapped false, so the caller reads the
	// winner's state. Of any number of nodes that read the same version and
	// each change the host, exactly one swaps, a change that keeps the
	// state included. to.State must be a host state and to.Generation not
	// below the row's (req.invalid.params); a row with no host, a local
	// one, is conflict.workspace_state (a remote row is created with its
	// host: Create), and so is a closed host, which is final. The
	// workspace's own State is not asked: a closed workspace's host may be
	// stopped or destroyed. not_found.workspace.
	SetHost(ctx context.Context, actor string, version int, to HostPlacement) (w Workspace, swapped bool, err error)
	// Hosts is the remote rows whose host state is one of states and which
	// are due by now (NextAt at or before now; none is due) and not under
	// another node's live lease (Attend), by NextAt then actor, at most
	// limit (0: all): what the sweep of node reads, so a limit is never
	// filled by rows the node cannot take.
	Hosts(ctx context.Context, states []HostState, node string, now time.Time, limit int) ([]Workspace, error)
	// Attend takes the lease on a remote row's host for node until until:
	// held true when the row's lease is free (none, or expired at now) or
	// node's own (renewed); false when another node holds it past now.
	// Expiry is judged by the now the caller passes, its injected clock
	// (domain.Clock), never the store's: nodes of a fleet share a clock
	// within a skew shorter than the lease. An empty node, or an until not
	// after now, is req.invalid.params; not_found.workspace;
	// conflict.workspace_state on a local row. A closed workspace's host may
	// still be attended: the lease is the host's.
	Attend(ctx context.Context, actor, node string, now, until time.Time) (held bool, err error)
	// Release gives up node's lease on actor's row; another node's lease,
	// an unleased row and a missing row change nothing and are no error.
	Release(ctx context.Context, actor, node string) error
	// Delete removes the actor's row and its held waits and returns the row
	// it removed (found true), so a placed host's handle is not lost; none
	// is not an error (found false).
	Delete(ctx context.Context, actor string) (w Workspace, found bool, err error)
	// DeleteSession removes the session's rows, its approvals and its held
	// waits, and returns its workspaces, so their trees can be removed; a
	// session with none returns none.
	DeleteSession(ctx context.Context, session string) ([]Workspace, error)
	// SessionsAfter is the distinct sessions the workspaces' rows
	// (WorkspaceSessions), the approvals (ApprovalSessions) or the held waits
	// (WaitSessions) name, in session order, at most limit of those after the
	// session after ("" starts): the consistency checker's sweep, read from
	// an index that leads with the session.
	SessionsAfter(ctx context.Context, source, after string, limit int) ([]SessionCount, error)
	// SessionRows is the rows that name the session, one per workspace,
	// approval and held wait: what DeleteSession removes.
	SessionRows(ctx context.Context, session string) ([]SessionRow, error)

	// Environment is the id of the environment this store belongs to (the
	// database), made once: the first call of any node stores proposed (with
	// at) and every call, of every node, answers the id stored, so two nodes
	// that start together read the same one. It is what hosts are labelled
	// with and the orphan sweep compares (remote_sweep.go).
	Environment(ctx context.Context, proposed string, at time.Time) (string, error)

	ApprovalStore
	CallStore
	OwedStore
	host.Store
}

// WorkspaceNotFound is the error for an actor with no row.
func WorkspaceNotFound(actor string) error {
	return domain.New(CodeWorkspaceNotFound, "no workspace for actor "+actor)
}

// HostInvalid is the error for a host change that names no host state.
func HostInvalid(actor string, state HostState) error {
	return domain.Invalid("workspace " + actor + ": " + string(state) + " is not a host state")
}

// HostGeneration is the error for a change that would take a host's
// generation down.
func HostGeneration(actor string, to, have int) error {
	return domain.Invalid(fmt.Sprintf("workspace %s: host generation %d is below the row's %d", actor, to, have))
}

// CheckLease is the error for a lease no node can hold: no node, or an
// end not after now. Every store asks it of Attend.
func CheckLease(actor, node string, now, until time.Time) error {
	if node == "" {
		return domain.Invalid("workspace " + actor + ": a lease needs a node")
	}
	if !until.After(now) {
		return domain.Invalid("workspace " + actor + ": a lease must end after now")
	}
	return nil
}

// WrongState is the error for a transition the row's state refuses.
func WrongState(actor, state, want string) error {
	return domain.Conflict(CodeWorkspaceState, "workspace "+actor+" is "+state+", not "+want).WithRetryable(false)
}

// into puts the fact in a reply's body: left_out (the names, bounded),
// left_out_total and only_left_out, only when a checkpoint left something
// out.
func (l LeftOut) into(body map[string]any) {
	if !l.Any() {
		return
	}
	body["left_out"] = l.Names
	body["left_out_total"] = l.Total
	if l.Hidden > 0 {
		body["left_out_hidden"] = l.Hidden
	}
	body["only_left_out"] = l.Only
}

// list says the set to an agent: the names of the protected paths, the
// number of hidden ones, the rest by number.
func (l LeftOut) list() string {
	var parts []string
	if len(l.Names) > 0 {
		parts = append(parts, strings.Join(l.Names, ", "))
	}
	if l.Hidden > 0 {
		parts = append(parts, fmt.Sprintf("%d hidden path(s)", l.Hidden))
	}
	if more := l.Total - l.Hidden - len(l.Names); more > 0 {
		parts = append(parts, fmt.Sprintf("%d more", more))
	}
	return strings.Join(parts, " and ")
}

// onStatus adds the fact to a status reply, in its result and its text: the
// last checkpoint left these protected paths out of its commit, so the
// tree's dirt is theirs.
func (l LeftOut) onStatus(r engine.Reply) engine.Reply {
	if !l.Any() {
		return r
	}
	if l.Inherited {
		return l.onForkStatus(r)
	}
	var res map[string]any
	if json.Unmarshal(r.Result, &res) != nil || res == nil {
		return r
	}
	l.into(res)
	text, _ := res["text"].(string)
	note := fmt.Sprintf("the last checkpoint left out %d protected or hidden path(s), uncommitted and never pushed, in the tree as the workspace's owner's to change: %s", l.Total, l.list())
	if text != "" {
		note = text + "\n" + note
	}
	res["text"] = note
	r.Result = mustJSON(res)
	return r
}

// onForkStatus is onStatus of a set a fork inherited: the paths were left
// out of the checkpoint of the origin this fork was made from, and are not
// in this tree.
func (l LeftOut) onForkStatus(r engine.Reply) engine.Reply {
	var res map[string]any
	if json.Unmarshal(r.Result, &res) != nil || res == nil {
		return r
	}
	l.into(res)
	text, _ := res["text"].(string)
	note := l.forkNote()
	if text != "" {
		note = text + "\n" + note
	}
	res["text"] = note
	r.Result = mustJSON(res)
	return r
}

// forkNote is what an agent reads of a set a fork inherited.
func (l LeftOut) forkNote() string {
	note := fmt.Sprintf("the origin's checkpoint this fork was made from left out %d protected or hidden path(s) (secrets, workflow files, paths the owner hides or files too large), which are not in this tree: %s",
		l.Total, l.list())
	return note + ". If the work needs them, recreate them here or ask a person to supply them; they are never committed or pushed."
}

// The sources of Store.SessionsAfter, and the kinds of a SessionRow.
const (
	WorkspaceSessions = "workspace"
	ApprovalSessions  = "approval"
	WaitSessions      = "wait"
)

// SessionCount is a session a sweep returned and how many rows of the
// source name it: the index entries the sweep read for it.
type SessionCount struct {
	Session string
	Rows    int
}

// SessionRow is a row that names a session: Kind is WorkspaceSessions,
// ApprovalSessions or WaitSessions. App is the workspace's (a wait and an
// approval name none); At is when the workspace opened or the approval was
// given (a wait has none: its deadline is a future).
type SessionRow struct {
	Kind string
	App  string
	At   time.Time
}
