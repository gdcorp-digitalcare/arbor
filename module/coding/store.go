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
	// Delete removes the actor's row and its held waits; none is not an
	// error.
	Delete(ctx context.Context, actor string) error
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

	ApprovalStore
	host.Store
}

// WorkspaceNotFound is the error for an actor with no row.
func WorkspaceNotFound(actor string) error {
	return domain.New(CodeWorkspaceNotFound, "no workspace for actor "+actor)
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
