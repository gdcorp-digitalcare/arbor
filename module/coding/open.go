package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding/host"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/fault"
	"github.com/loaapp/workspace/engine/gitws"
	"github.com/loaapp/workspace/engine/sandbox"
)

// The workspace's open, ready and close as the module performs them: what
// is the node's (the environment's settings, the session's actors, the
// fleet, the naming of trees and branches, the row) decided here; placing
// the tree is gitws's, the work in it the engine's.

// Codes the open answers.
const (
	// CodeFleet refuses a workspace on a node that shares its fleet: a
	// workspace is bound to the node its tree is on.
	CodeFleet        = "conflict.coding_fleet"
	CodeRepoRequired = "req.invalid.coding_repo"
	CodeRepoUnknown  = "not_found.coding_repo"
	CodeLocalRefused = "auth.forbidden.coding_root"
	// CodeClosed is an operation on a workspace that ended (the engine's
	// own code for one after its Close).
	CodeClosed = engine.CodeClosed
	// CodeCredential is a repository's credential that does not resolve.
	CodeCredential = engine.CodeCredential
	// CodeUnconfined refuses a repository's credential to a workspace whose
	// commands run under no sandbox: git's hold on where a push and a fetch
	// go, and on the token they carry, is that a command cannot write the
	// repository's git directory or its mirror's configuration.
	CodeUnconfined = "auth.forbidden.coding_unconfined"
	// CodeNodeUnconfined refuses a repository's credential on a node whose
	// --coding-sandbox allows none.
	CodeNodeUnconfined = "conflict.coding_node_unconfined"
)

// UnconfinedReason is why coding.sandbox none and a repository's auth are
// refused together, and what the operator changes; the settings' check and
// the workspace's refusals say it in the same words.
const UnconfinedReason = "coding.sandbox is none and the repository carries a credential (auth): a command with no sandbox can write " +
	"the repository's git configuration, so it could redirect the push or the mirror's fetch and obtain the token. " +
	"Give the environment a sandbox (coding.sandbox auto, seatbelt or bubblewrap), or take auth off the repository"

// unconfined refuses a policy that would hand a repository's credential to
// git beside commands under no sandbox. A repository with no auth under
// none works: there is no token to take.
func unconfined(p Policy) error {
	if p.Sandbox != SandboxNone || strings.TrimSpace(p.Repo.Auth) == "" {
		return nil
	}
	return domain.New(CodeUnconfined, UnconfinedReason).WithRetryable(false).
		WithDetails(domain.FieldDetail("coding.sandbox", "conflict", "none, with a repository's auth"),
			domain.FieldDetail("coding.repo.auth", "conflict", "a credential, with coding.sandbox none"))
}

// nodeUnconfined refuses a workspace that carries a credential on a node
// whose --coding-sandbox allows none, or whose sandboxes are unknown (a nil
// node fails closed), whatever the workspace's own strategy: commands there
// may run with no isolation and write any path the node's user can, the git
// configuration of a credentialed workspace's shared mirror among them, and
// read the environment of any process of that user. A credential is the
// repository's auth or any coding.env value that is a secret reference
// (resolved into a command's environment at each command); the browser's
// environment is the same coding.env, and no other credential reaches a
// workspace (coding.network.connections was removed). The code is conflict.*
// (the node's configuration against the workspace's, not the caller's
// right) beside the settings' own pairing, which stays auth.forbidden.
func nodeUnconfined(node *sandbox.Node, p Policy) error {
	var held []domain.Detail
	if strings.TrimSpace(p.Repo.Auth) != "" {
		held = append(held, domain.FieldDetail("coding.repo.auth", "conflict", "a credential, on a node whose --coding-sandbox allows none or is unknown"))
	}
	for _, name := range slices.Sorted(maps.Keys(p.Env)) {
		if domain.IsSecretRef(p.Env[name]) {
			held = append(held, domain.FieldDetail("coding.env."+name, "conflict", "a secret reference, on a node whose --coding-sandbox allows none or is unknown"))
		}
	}
	if len(held) == 0 {
		return nil
	}
	why := "this node's --coding-sandbox allows none"
	switch {
	case node == nil:
		why = "this node's sandboxes are unknown, so none is assumed allowed"
	case !slices.Contains(node.Allowed(), sandbox.None):
		return nil
	}
	return domain.New(CodeNodeUnconfined, why+", and such a node holds no credential for a workspace (a repository's auth, or a coding.env secret reference): "+
		"a command with no sandbox can rewrite any workspace's git configuration, so it could redirect a push and take its credential, "+
		"and can read the environment of any process of the node's user, the resolved coding.env secrets among them. "+
		"Remove none from --coding-sandbox on this node, or open the workspace without repository auth or coding.env secret references").WithRetryable(false).
		WithDetails(append([]domain.Detail{domain.FieldDetail("--coding-sandbox", "conflict", "allows none, or is unknown, with a credential held")}, held...)...)
}

// OpenInput is a workspace's spawn input: a repository alias, or local for
// the dev node's own clone; the ref to open at (default the alias's ref,
// else the remote's default branch) and the branch to work on (default
// arbor/<session>/<name>).
type OpenInput struct {
	Repo   string `json:"repo,omitempty"`
	Local  bool   `json:"local,omitempty"`
	Ref    string `json:"ref,omitempty"`
	Branch string `json:"branch,omitempty"`
	// Name is the workspace actor's name (the SDK passes ctx.actor.name).
	Name string `json:"name,omitempty"`
}

// config is the app's coding section now, resolved for the actor named
// (its definition's name; "": none).
func (m *Module) config(ctx context.Context, app, actor string) (Config, error) {
	if m.d.Config == nil {
		return Config{}, nil
	}
	cfg, err := m.d.Config.Configuration(ctx, app)
	if err != nil {
		return Config{}, err
	}
	return ConfigOf(&cfg, actor)
}

// ownerOf is the definition name of the agent that spawned the workspace
// actor (its parent): the actor whose overrides of the coding section
// (actor.<name>.coding.check) the workspace reads; "" when the node cannot
// say.
func (m *Module) ownerOf(ctx context.Context, session, actor string) (string, error) {
	if m.d.Actors == nil {
		return "", nil
	}
	all, err := m.d.Actors.ListAgents(ctx, session)
	if err != nil {
		return "", err
	}
	parent := ""
	for _, a := range all {
		if a.ID == actor {
			parent = a.ParentID
		}
	}
	for _, a := range all {
		if parent != "" && a.ID == parent {
			return domain.DefinitionName(a), nil
		}
	}
	return "", nil
}

// actorName is the actor's name among its siblings (its spawn's name), the
// definition's when the node cannot say.
func (m *Module) actorName(ctx context.Context, session, actor string) (string, error) {
	if m.d.Actors == nil {
		return Definition, nil
	}
	all, err := m.d.Actors.ListAgents(ctx, session)
	if err != nil {
		return "", err
	}
	for _, a := range all {
		if a.ID == actor && a.Name != "" {
			return a.Name, nil
		}
	}
	return Definition, nil
}

// Open opens the workspace of actor (its boot): a work tree of the alias's
// mirror on the branch, or a work tree of the local clone, placed and then
// recorded. A repeated open answers the row as it stands; a forked row is
// made real at its recorded head.
func (m *Module) Open(ctx context.Context, s module.SessionRef, actor string, in OpenInput) (Workspace, error) {
	sl := m.slotOf(actor)
	sl.open.Lock()
	defer sl.open.Unlock()
	if w, err := m.rowOf(ctx, actor); err == nil {
		return m.ready(ctx, w, "")
	} else if !domain.HasCode(err, CodeWorkspaceNotFound) {
		return Workspace{}, err
	}
	owner, err := m.ownerOf(ctx, s.ID, actor)
	if err != nil {
		return Workspace{}, err
	}
	set, err := m.config(ctx, s.App, owner)
	if err != nil {
		return Workspace{}, err
	}
	name := in.Name
	if name == "" {
		if name, err = m.actorName(ctx, s.ID, actor); err != nil {
			return Workspace{}, err
		}
	}
	p := policyOf(set)
	// what this place cannot take on this node is refused first, as a node
	// without git and a shared fleet always were; then the input's
	pl := m.openPlace(backendOf(set))
	if err := pl.Admit(ctx); err != nil {
		return Workspace{}, err
	}
	w := Workspace{Actor: actor, Session: s.ID, App: s.App, Partition: s.Partition, Name: name, Node: m.d.Node, State: StateOpen}
	o := opening{Ref: in.Ref}
	switch {
	case in.Local && in.Repo != "":
		return Workspace{}, domain.Invalid("a workspace opens a repository alias or the local clone, not both",
			domain.FieldDetail("local", "conflict", "give repo or local, not both"))
	case in.Local:
		if o.Local = set.LocalPath(); o.Local == "" {
			return Workspace{}, domain.New(CodeRepoRequired, "a local workspace needs coding.workspace.local in the environment's settings")
		}
		// a person's clone is theirs to push
		p.Repo = Repo{Push: PushNone}
	default:
		if in.Repo == "" {
			return Workspace{}, domain.New(CodeRepoRequired, "a workspace names a repository: spawn it with { repo: '<alias>' } (an alias of coding.repo), or { local: true }")
		}
		repo, ok := set.Repos[in.Repo]
		if !ok || repo.URL == "" {
			var names []string
			for n := range set.Repos {
				names = append(names, n)
			}
			sort.Strings(names)
			return Workspace{}, domain.New(CodeRepoUnknown, fmt.Sprintf("no repository alias %q in coding.repo (the environment has: %s)", in.Repo, strings.Join(names, ", ")))
		}
		w.Alias, p.Repo = in.Repo, repo
		o.URL = repo.URL
		if o.Ref == "" {
			o.Ref = repo.Ref
		}
	}
	// the policy is refused before anything is placed
	if err := p.Engine().Validate(); err != nil {
		return Workspace{}, err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return Workspace{}, domain.Internal("coding: encode the policy", err)
	}
	w.Policy = raw
	w.Branch = in.Branch
	if w.Branch == "" {
		w.Branch = BranchOf(s.ID, name)
	}
	o.W, o.Policy = w, p
	return pl.Open(ctx, o)
}

// policyOf is the policy a workspace is opened with, from the environment's coding settings (its repository apart).
func policyOf(set Config) Policy {
	p := Policy{DenyRead: set.DenyRead(), Check: set.Check, Checkpoint: set.Checkpoint, Keep: engine.Duration(set.Keep), Sandbox: set.Sandbox, Env: set.Env, Shell: set.Shell.policy(), Approve: set.Approve, Browser: set.Browser}
	if set.Network != nil {
		p.Allow = append([]string(nil), set.Network.Allow...)
	}
	if backendOf(set) != "" && set.Workspace != nil {
		p.Host = set.Workspace.Host
	}
	return p
}

// place places the tree req names. A tree there with no row (the open's
// first call is the only one that places it: a crash between a placement
// and its row left it) is never adopted: it is removed and placed again,
// once. gitws's refusals are answered in the words of coding.*.
func (m *Module) place(ctx context.Context, g *gitws.Git, req gitws.PlaceRequest) (gitws.Placement, error) {
	placed, err := g.Place(ctx, req)
	if fault.HasCode(err, gitws.CodeTreeExists) || (fault.HasCode(err, gitws.CodeBranchExists) && occupied(req.Tree)) {
		mirror := g.MirrorPath(req.URL)
		if req.Local != "" {
			mirror, _ = gitws.UnderRoots(req.Local, req.Roots)
		}
		if mirror != "" {
			if _, rerr := g.Remove(ctx, mirror, req.Tree); rerr != nil {
				return gitws.Placement{}, rerr
			}
			m.d.Logger.InfoContext(ctx, "coding: removed a work tree no workspace recorded, to place it again", slog.String("tree", req.Tree))
			placed, err = g.Place(ctx, req)
		}
	}
	if err != nil {
		return gitws.Placement{}, placeRefusal(err, req)
	}
	return placed, nil
}

// occupied says something is at path: a tree, or what is left of one.
func occupied(path string) bool {
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) > 0
}

// placeRefusal is a refusal of gitws's placing as an open answers it.
func placeRefusal(err error, req gitws.PlaceRequest) error {
	fe := fault.As(err)
	if fe == nil {
		return err
	}
	switch fe.Code {
	case gitws.CodeLocalOutside:
		return domain.New(CodeLocalRefused, fmt.Sprintf("coding.workspace.local %s is not under the node's --coding-roots", req.Local)).WithRetryable(false)
	case gitws.CodeLocalNotClone:
		return domain.Invalid(fmt.Sprintf("coding.workspace.local %s is not the top of a git clone", req.Local))
	case gitws.CodeBranchIsRef:
		ref := req.Ref
		for _, d := range fe.Details {
			if d.Field == "branch" && d.Value != "" {
				ref = d.Value
			}
		}
		return domain.Invalid(fmt.Sprintf("a workspace works on a branch of its own, not on %s", ref), domain.FieldDetail("branch", "conflict", "name another branch"))
	case gitws.CodePlaceSource:
		return domain.New(CodeRepoRequired, "a workspace opens a repository or works beside a local clone: the request names neither")
	case gitws.CodeBranchExists:
		return domain.Conflict(gitws.CodeBranchExists, fmt.Sprintf(
			"the branch %s cannot be the workspace's: %s; it holds work no workspace of this node records, so it is not taken: "+
				"open the workspace on a branch of its own (spawn it with { branch }), or delete that branch", req.Branch, fe.Reason)).WithRetryable(false)
	}
	return err
}

func gitMissing(reason string) error {
	if reason == "" {
		reason = "this node runs no git for workspaces"
	}
	return domain.New(engine.CodeGitUnavailable, reason).WithRetryable(false)
}

// credential resolves the repository's auth for its clone, in the
// workspace's app and partition: a value, handed to the placing.
func (m *Module) credential(ctx context.Context, w Workspace, p Policy) (gitws.Credential, error) {
	ref := strings.TrimSpace(p.Repo.Auth)
	if ref == "" {
		return gitws.Credential{}, nil
	}
	if m.d.Secrets == nil {
		return gitws.Credential{}, domain.New(CodeCredential, "the repository's credential cannot be resolved on this node").WithRetryable(false)
	}
	v, err := m.d.Secrets(ctx, domain.SecretContext{App: w.App, Partition: w.Partition}, ref)
	if err != nil {
		return gitws.Credential{}, domain.New(CodeCredential, "the repository's credential "+ref+" does not resolve: "+err.Error()).WithRetryable(false)
	}
	return gitws.Credential{Secret: v}, nil
}

// callOf is the call as the engine takes it.
func callOf(call module.CallInfo) engine.Call {
	return engine.Call{ID: call.CallID}
}

// Ready is the actor's workspace ready for an operation: a forked one made
// real at at (the head the actor's state records), a closed one refused.
func (m *Module) Ready(ctx context.Context, actor, at string) (Workspace, error) {
	w, err := m.rowOf(ctx, actor)
	if domain.HasCode(err, CodeWorkspaceNotFound) {
		return Workspace{}, neverOpened()
	}
	if err != nil {
		return Workspace{}, err
	}
	return m.ready(ctx, w, at)
}

// finalCheckpoint commits w's dirty tree through its place and records the
// head and what the checkpoint left out as the row's: the place keeps no
// row. A place that did nothing (no git, no tree) changes nothing.
func (m *Module) finalCheckpoint(ctx context.Context, w Workspace, reason string) (string, error) {
	cp, err := m.finalCheckpointOf(ctx, w, reason)
	if err != nil || cp == nil {
		return "", err
	}
	return cp.Head, nil
}

// finalCheckpointOf is finalCheckpoint with what the place answered: of a
// workspace on a host, what its save did.
func (m *Module) finalCheckpointOf(ctx context.Context, w Workspace, reason string) (*checkpointed, error) {
	cp, err := m.placeOf(w).FinalCheckpoint(ctx, w, reason)
	if err != nil || cp == nil {
		return nil, err
	}
	if cp.Head != "" {
		if err := m.d.Store.SetHead(ctx, w.Actor, cp.Head); err != nil {
			return nil, err
		}
	}
	if err := m.recordLeftOut(ctx, w, cp.LeftOut); err != nil {
		return nil, err
	}
	return cp, nil
}

// ready is w ready for an operation: an open row as it is, a forked row
// made real at at (the head its actor's state records; "" the head the
// fork copied), a closed one refused (its engine let go).
func (m *Module) ready(ctx context.Context, w Workspace, at string) (Workspace, error) {
	switch w.State {
	case StateOpen:
		return w, nil
	case StateForked:
	default:
		if err := m.placeOf(w).End(ctx, w, "the workspace ended"); err != nil {
			m.d.Logger.WarnContext(ctx, "coding: a workspace's place could not be let go", slog.String("workspace", w.Actor), slog.Any("error", err))
		}
		return Workspace{}, closedRefusal(w.State)
	}
	g := m.d.Git
	if g == nil {
		return Workspace{}, gitMissing(m.d.GitMissing)
	}
	if at == "" {
		at = w.Head
	}
	clone, stateDir := treePath(g.Home(), w), statePath(g.Home(), w)
	if err := writeTreeActor(clone, w.Actor); err != nil {
		return Workspace{}, err
	}
	placed, err := g.PlaceAt(ctx, gitws.PlaceAtRequest{Mirror: w.Mirror, Tree: clone, Branch: BranchOf(w.Session, w.Name), At: at})
	if fault.HasCode(err, gitws.CodeCommitNotThere) {
		return Workspace{}, domain.New(gitws.CodeCommitNotThere, fmt.Sprintf(
			"the fork's workspace opens at %s, its origin's commit, and that commit is not in the repository on this node: the fork runs where its origin's tree was", short(at))).WithRetryable(false)
	}
	if err != nil {
		return Workspace{}, placeRefusal(err, gitws.PlaceRequest{Tree: clone, Branch: BranchOf(w.Session, w.Name)})
	}
	return m.d.Store.Materialize(ctx, w.Actor, Placed{Node: m.d.Node, Clone: placed.Tree, StateDir: stateDir, Branch: placed.Branch, Base: placed.Head, Head: placed.Head})
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// neverOpened is the refusal of an operation on a workspace with no row.
func neverOpened() error {
	return domain.New(CodeWorkspaceNotFound, "this workspace was never opened: its boot opens it (spawn it with { repo } or { local: true })")
}

// Close ends actor's workspace: a dirty tree is committed as the final
// checkpoint (nothing is lost), its engine closed, the row closed. A closed
// one is unchanged.
func (m *Module) Close(ctx context.Context, actor, reason string) (string, error) {
	c, err := m.closeAs(ctx, actor, reason)
	return c.Head, err
}

// closed is what a close did: the head its checkpoint made or its save
// pushed, and, of a workspace on a host, what its save did.
type closed struct {
	Head string
	Save *hostSave
}

// closeAs is Close with what it did. A save of a host's workspace that fails
// is the close's refusal when it may pass (nothing was changed: the caller
// asks again) and else keeps the host stopped, with its disk, and the close
// goes on saying so (remote_save.go).
func (m *Module) closeAs(ctx context.Context, actor, reason string) (closed, error) {
	var out closed
	w, err := m.rowOf(ctx, actor)
	if err != nil {
		return out, err
	}
	if w.State == StateOpen {
		cp, err := m.finalCheckpointOf(ctx, w, reason)
		switch {
		case err == nil && cp != nil:
			out.Head, out.Save = cp.Head, cp.Save
		case err != nil && w.Host.Remote() && domain.HasCode(err, CodeRemoteSave) && !domain.IsRetryable(err):
			out.Save = &hostSave{Asked: true, Why: domain.As(err).Reason, Err: err}
		case err != nil:
			return out, err
		}
	}
	answers, err := m.closeWorkspace(ctx, w, out.Save.Kept())
	if err != nil {
		return out, err
	}
	m.answerEnded(ctx, w, answers)
	return out, nil
}

// answerEnded answers the agents' calls held on a closed workspace's
// processes, as the workspace's answer method does: a call no longer
// pending (answered, timed out) is skipped, and a failure is logged (the
// call then times out as any held call does).
func (m *Module) answerEnded(ctx context.Context, w Workspace, answers []host.PendingAnswer) {
	if m.d.Answer == nil {
		return
	}
	s := refOf(w)
	for _, a := range answers {
		err := m.d.Answer.Answer(ctx, s, a.Agent, domain.AnswerInput{CallID: a.CallID, Result: a.Result})
		if err != nil && !domain.HasCode(err, domain.CodeNoPendingCall) {
			m.d.Logger.WarnContext(ctx, "coding: a held wait of a closed workspace was not answered",
				slog.String("workspace", w.Actor), slog.String("call", a.CallID), slog.Any("error", err))
		}
	}
}
