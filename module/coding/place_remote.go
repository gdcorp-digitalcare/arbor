package coding

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/gitws"
)

// Codes of a workspace on a host that this file and the open answer.
const (
	// CodeRemote is a node that cannot place a workspace on a host: no
	// provisioner, no token source, no way to reach a daemon.
	CodeRemote = "unavailable.workspace_remote"
	// CodeRemotePolicy refuses a workspace whose policy has a key a host
	// cannot honour: the daemon's own configuration owns it.
	CodeRemotePolicy = "unavailable.workspace_remote.policy"
	// CodeRemoteUnsupported is something a workspace on a host cannot do yet.
	CodeRemoteUnsupported = "unavailable.workspace_remote.unsupported"
)

// credentialLife is how long a git credential handed to a host is declared
// good for: within the daemon's own ceiling (two hours), with room for the
// clock's skew.
const credentialLife = 55 * time.Minute

// remotePlace is a workspace whose tree and processes are on a host: each
// operation is a call of the host's daemon through the translation
// (module/coding/remote). It keeps no row and no secret: the module resolves
// a credential and hands it to the call, and the daemon's token is derived
// on demand (Deps.HostToken).
type remotePlace struct {
	m *Module
	// backend is the provisioner an open of this place makes its host with
	// (coding.workspace.provisioner); a place that serves an operation on a
	// workspace has none, the row's Host.Backend says it.
	backend string
	// agent marks a place made for an agent's call (Module.operate): only its changing calls go through the call
	// record (remote_calls.go). The module's own calls to a host (the standing read, the process table, the
	// kill that quiets processes before a save) are its own idempotent steps with ids of its own that nothing
	// retries as a call, and are never recorded.
	agent bool
}

// forAgent is the place of an agent's call.
func (p remotePlace) forAgent() remotePlace { p.agent = true; return p }

// hostLostHint is what an agent reads after why its workspace's host was lost: that no operation will build another for this
// workspace, and what to do. (A host that was open and held work is built again by the next operation and never reaches this
// refusal: it is answered host-starting.)
const hostLostHint = ". This workspace's host is not built again by an operation: if the cause above is something to put right (the node's AWS credentials, " +
	"the repository, the environment's settings), put it right and open a new workspace; the coding.host notice tells an agent when a host is made"

// notReady is the refusal of an operation on a host that is not open: a
// retryable unavailable.workspace_host while the host is being made, with
// its state in the details; a host that is lost, stopped or closed will not
// be open by itself, so that refusal is not retryable.
func notReady(w Workspace) error {
	st := w.Host.State
	reason := "the workspace's host is being made: send the operation again when it is ready"
	retry := true
	switch st {
	case HostLost:
		reason, retry = "the workspace's host was lost"+hostWhy(w)+hostLostHint, false
	case HostStopped:
		reason, retry = "the workspace's host is stopped", false
	case HostClosed:
		reason, retry = "the workspace's host is gone", false
	}
	return provision.Unavailable(reason, nil).WithRetryable(retry).WithDetails(domain.FieldDetail("host_state", string(st), reason))
}

func hostWhy(w Workspace) string {
	if w.Host.Reason == "" {
		return ""
	}
	return ": " + w.Host.Reason
}

// notBuilt is what a place of a host does not do yet.
func notBuilt(what string) error {
	return domain.New(CodeRemoteUnsupported, what+" is not available for a workspace on a host yet").WithRetryable(false)
}

func (p remotePlace) Admit(context.Context) error {
	m := p.m
	switch {
	case m.d.Provisioners[p.backend] == nil:
		return domain.New(CodeRemote, "this node has no provisioner named "+p.backend+" (coding.workspace.provisioner): it cannot place a workspace on a host"+m.backendsHave()).WithRetryable(false).
			WithDetails(domain.FieldDetail("coding.workspace.provisioner", "unavailable", "a backend the node was not given"))
	case m.d.HostToken == nil || m.d.Dial == nil:
		return domain.New(CodeRemote, "this node is not configured to place a workspace on a host (no host token, no way to reach a daemon)").WithRetryable(false)
	case m.d.Post == nil:
		return domain.New(CodeRemote, "this node cannot post to a workspace, which a host's readiness is told by").WithRetryable(false)
	case m.d.Node == "":
		return domain.Internal("coding: a node that places workspaces on hosts has an id (Deps.Node)", nil)
	}
	return nil
}

func (p remotePlace) Reach(_ context.Context, w Workspace) error {
	if w.Host.State == HostOpen {
		return nil
	}
	return notReady(w)
}

func (p remotePlace) Operate(ctx context.Context, w Workspace, call engine.Call, op string, args json.RawMessage, cred *GitCredential) (engine.Reply, error) {
	c, err := p.m.clientOf(ctx, w)
	if err != nil {
		// a connection to a replaced machine fails at its dial as well as in its calls
		return engine.Reply{}, p.m.emptiedHost(ctx, w, err, call.ID != "")
	}
	req := remote.Request{Call: call, Op: op, Args: args}
	var secrets map[string]string
	if op == engine.OpShell {
		// the node judges, the host runs what it is sent: a held command is never sent
		if err := judgeShell(w, call, args); err != nil {
			return engine.Reply{}, err
		}
		// the environment of the command, resolved now on this node and sent with this command alone
		if req.Env, secrets, err = p.m.callEnv(ctx, w); err != nil {
			return engine.Reply{}, err
		}
	}
	if cred != nil {
		req.Credential = remote.NewCredential(w.Remote, cred.token, p.m.d.Clock.Now().Add(credentialLife))
	}
	// the one place a byte leaves for a host: a changing call is on record as sent here, and only here
	end := func(error) {}
	if p.agent {
		var gerr error
		if end, gerr = p.m.guardSend(ctx, w, call, op, args, p); gerr != nil {
			return engine.Reply{}, gerr
		}
	}
	r, err := c.Do(ctx, req)
	// the host is read before the call's outcome is recorded (see callRanNowhere): a host found empty may prove the call never
	// ran, so its record is refused and the retry on the host built next runs once; or it may not, and the record stays
	raw := err
	err = p.m.emptiedHost(ctx, w, raw, call.ID != "")
	if raw != nil && err != raw && p.m.wasEmptied(w) && callRanNowhere(raw, op, args) {
		end(errCallNeverRan)
	} else {
		end(raw)
	}
	if len(secrets) > 0 {
		// beside the host's own redaction of what the command printed: Arbor's label, on the
		// reply and on a refusal, which never carry a value
		r, err = redactReply(r, secrets), redactError(err, secrets)
	}
	return r, hideHostedNames(err)
}

// hideHostedNames takes the names of the paths the owner hides out of a
// refusal the host gave: the translation keeps the host's own details as a
// text, and a host that names such a path in them (its code hidden_path or
// hidden_commit) has it said by number alone, as a local engine's refusal is
// (hideHiddenNames, which also covers the reply that carries it).
func hideHostedNames(err error) error {
	de := domain.As(err)
	if de == nil {
		return err
	}
	changed := false
	details := make([]domain.Detail, len(de.Details))
	for i, d := range de.Details {
		if d.Code == detailHiddenPath || d.Code == gitws.DetailHiddenCommit ||
			(d.Field == "details" && (strings.Contains(d.Message, detailHiddenPath) || strings.Contains(d.Message, gitws.DetailHiddenCommit))) ||
			(d.Field == "details" && strings.Contains(d.Value, "hidden")) {
			d.Value, d.Message, changed = "", "paths the owner hides are not named", true
		}
		details[i] = d
	}
	if !changed {
		return err
	}
	out := *de
	out.Details = details
	return &out
}

// Standing reads the host's status: the head and whether the tree is dirty.
func (p remotePlace) Standing(ctx context.Context, w Workspace) (engine.Standing, error) {
	r, err := p.Operate(ctx, w, engine.Call{}, engine.OpStatus, json.RawMessage(`{}`), nil)
	if err != nil {
		return engine.Standing{}, err
	}
	return engine.Standing{Branch: w.Branch, Head: r.State.Head, Dirty: r.State.Dirty != nil && *r.State.Dirty}, nil
}

// Events: a host's processes are polled, not woken; that is built with the
// processes.
func (p remotePlace) Events(context.Context, Workspace, engine.Cursor, int) (engine.EventRead, error) {
	return engine.EventRead{}, nil
}

// Checkpoint makes none: a host's work is saved by the host's daemon, at the
// workspace's close (remote_save.go; there is no save on a cadence), so the
// turn's checkpoint answers that it did nothing, and the work stays on the
// host's disk.
func (p remotePlace) Checkpoint(context.Context, Workspace, string) (json.RawMessage, error) {
	return engine.Encode(engine.Reply{Result: mustJSON(map[string]any{
		"checkpointed": false, "unsaved": true, "text": "no checkpoint is made for a workspace on a host yet: its work is on the host's disk and is not saved"})}, nil)
}

// FinalCheckpoint is the host's save (remote_save.go): the daemon commits the
// tree and pushes the workspace's branch, where the policy allows. A save
// that was not asked is answered, with its reason, for the close to say; one
// that failed is the error, with its result.
func (p remotePlace) FinalCheckpoint(ctx context.Context, w Workspace, reason string) (*checkpointed, error) {
	s, err := p.m.saveHost(ctx, w, reason)
	if err != nil {
		return nil, err
	}
	cp := &checkpointed{Save: s, LeftOut: s.Left}
	if s.Asked && s.Result.BranchSaved {
		cp.Head = s.Result.Head
	}
	return cp, nil
}

// ProcessTable is the host's process table, ended processes too, read now: a
// host that is not open or cannot be reached is the error, never an empty table.
func (p remotePlace) processes(ctx context.Context, w Workspace, strict bool) ([]engine.ProcessView, error) {
	if err := p.Reach(ctx, w); err != nil {
		return nil, err
	}
	r, err := p.Operate(ctx, w, engine.Call{}, engine.OpProcess, json.RawMessage(`{"action":"list"}`), nil)
	if err != nil {
		return nil, err
	}
	vs := r.State.Processes
	if vs == nil {
		vs = []engine.ProcessView{}
	}
	var res struct {
		Truncated bool `json:"truncated"`
	}
	if json.Unmarshal(r.Result, &res) == nil && res.Truncated && strict {
		// a wait judged on a table with processes missing would answer for them
		// as gone: not read at all
		return vs, domain.New(CodeRemoteUnsupported, "the workspace's host lists more processes than one read takes: its processes are not all known to the node").WithRetryable(false)
	}
	p.m.noteTable(w.Actor, vs)
	return vs, nil
}

// ProcessTable is the host's process table, strictly: see processes.
func (p remotePlace) ProcessTable(ctx context.Context, w Workspace) ([]engine.ProcessView, error) {
	return p.processes(ctx, w, true)
}

// Processes are the host's processes as the workspace listing shows them: its
// table (the listing of a very long one is cut, as its reply says), or why it
// could not be read.
func (p remotePlace) Processes(ctx context.Context, w Workspace) ([]engine.ProcessView, error) {
	return p.processes(ctx, w, false)
}

// Kept is what the host's processes were when the workspace ended, the
// running ones killed (finalTable read it before the host was destroyed); a
// host that could not be read leaves what this node read last, or none.
func (p remotePlace) Kept(_ context.Context, w Workspace) ([]engine.ProcessView, error) {
	return p.m.takeEnded(w.Actor), nil
}

// End lets go of the host for good: see endHost. What its processes were is
// kept first, for the waits the end answers.
func (p remotePlace) End(ctx context.Context, w Workspace, _ string) error {
	p.m.finalTable(ctx, p, w)
	return p.m.endHost(ctx, w)
}

// Remove is End again, for the lifecycle calls that remove what a workspace
// held (a prune, a session's delete): the host's destruction is repeated, which
// is harmless, and its failure is the error, so a delete is tried again and
// never drops the row of a host that is still there.
func (p remotePlace) Remove(ctx context.Context, w Workspace) error {
	p.m.procs.forget(w.Actor)
	return p.m.endHost(ctx, w)
}

// Watch has nothing of its own: the hosts' pass is Module.Reconcile.
func (p remotePlace) Watch(context.Context) error { return nil }

// Recover seeds the list of workspaces to read with every open one on a host:
// the first read of each finds the processes that run on it (remote_process.go).
func (p remotePlace) Recover(ctx context.Context) { p.m.seedWatching(ctx) }

// Stop closes the callers of the daemons, the rows left as they are.
func (p remotePlace) Stop(context.Context, string) { p.m.closeDaemons() }

// ---- the daemon's caller ------------------------------------------------------------------

// dialed is a caller of one host's daemon, kept while the host's endpoint and
// generation are the ones it was made for.
type dialed struct {
	d          Daemon
	endpoint   string
	generation int
}

// viaDaemon is a Daemon as the translation takes one: the same call, the
// same answer (the conversion below fails to compile when the two results
// drift apart).
type viaDaemon struct{ Daemon }

func (v viaDaemon) Call(ctx context.Context, tool string, args json.RawMessage, meta map[string]json.RawMessage) (remote.Result, error) {
	r, err := v.Daemon.Call(ctx, tool, args, meta)
	return remote.Result(r), err
}

var (
	_ remote.Daemon = viaDaemon{}
	_               = remote.Result(DaemonResult{})
)

// clientOf is the translation's client over w's host's daemon, dialled when
// the module has none for this endpoint and generation.
func (m *Module) clientOf(ctx context.Context, w Workspace) (*remote.Client, error) {
	if m.d.Dial == nil {
		return nil, domain.New(CodeRemote, "this node cannot reach a workspace's host").WithRetryable(false)
	}
	m.rmu.Lock()
	defer m.rmu.Unlock()
	if c := m.daemons[w.Actor]; c != nil && c.endpoint == w.Host.Endpoint && c.generation == w.Host.Generation {
		return remote.New(viaDaemon{c.d}), nil
	}
	token, _, err := m.hostToken(ctx, w.Actor, w.Host.Generation)
	if err != nil {
		return nil, err
	}
	t, err := transportOf(w)
	if err != nil {
		return nil, err
	}
	d, err := m.d.Dial(ctx, addressOf(t, token, "/mcp"))
	if err != nil {
		return nil, err
	}
	if old := m.daemons[w.Actor]; old != nil {
		_ = old.d.Close()
	}
	m.daemons[w.Actor] = &dialed{d: d, endpoint: w.Host.Endpoint, generation: w.Host.Generation}
	return remote.New(viaDaemon{d}), nil
}

// dropDaemon lets go of the node's connection to w's host, which went stale: the next call makes another.
func (m *Module) dropDaemon(w Workspace) {
	m.rmu.Lock()
	defer m.rmu.Unlock()
	if c := m.daemons[w.Actor]; c != nil {
		_ = c.d.Close()
		delete(m.daemons, w.Actor)
	}
}

func (m *Module) closeDaemons() {
	m.rmu.Lock()
	defer m.rmu.Unlock()
	for a, c := range m.daemons {
		_ = c.d.Close()
		delete(m.daemons, a)
	}
}

// pushCredential is the repository's credential for a push on a host,
// resolved on this node in the workspace's app and partition: nil when the
// repository carries none (the daemon then asks for one).
func (m *Module) pushCredential(ctx context.Context, w Workspace) (*GitCredential, error) {
	p := PolicyOf(w)
	if strings.TrimSpace(p.Repo.Auth) == "" {
		return nil, nil
	}
	c, err := m.credential(ctx, w, p)
	if err != nil {
		return nil, err
	}
	return &GitCredential{token: c.Secret}, nil
}

// endHost ends w's host. The row's host is swapped first (on a version read
// now, again if another node moved it meanwhile: the end outranks any other
// move) to a lost host that is owed its destruction, so a node that lost a
// race never destroys what another opened; then the host is destroyed through
// its provisioner and only then is the row's host closed. A destroy that
// fails leaves the row due, owing it, and the sweep repeats it with its
// backoff until it is done. What the host held is the save's to carry out
// first (remote_save.go): this destroys the disk whatever it holds, and logs a
// warning, naming the workspace, where work was done on the host since its
// last save. The workspace's dialled daemon is let go.
func (m *Module) endHost(ctx context.Context, w Workspace) error {
	m.rmu.Lock()
	if c := m.daemons[w.Actor]; c != nil {
		_ = c.d.Close()
		delete(m.daemons, w.Actor)
	}
	m.rmu.Unlock()
	prov := m.d.Provisioners[w.Host.Backend]
	if prov == nil {
		return domain.New(CodeRemote, "this node has no provisioner named "+w.Host.Backend+": the workspace's host cannot be destroyed here").WithRetryable(false)
	}
	cur, err := m.d.Store.Get(ctx, w.Actor)
	if domain.HasCode(err, CodeWorkspaceNotFound) {
		cur = w
	} else if err != nil {
		return err
	}
	found := err == nil
	before := cur // the row as it was before the swap below zeroes what the warning reads
	ref := provision.HostRef{Backend: cur.Host.Backend, ID: cur.Host.ID}
	if ref.ID == "" {
		h, err := prov.Get(ctx, w.Actor)
		switch {
		case err == nil:
			ref = h.Ref
		case domain.HasCode(err, provision.CodeNotFound):
		default:
			return err
		}
	}
	for try := 0; found && try < 3 && cur.Host.State != HostClosed; try++ {
		now := m.d.Clock.Now()
		to := HostLost
		if ref.ID == "" {
			to = HostClosed // no host to destroy: it is done
		}
		next, swapped, serr := m.setHost(ctx, cur, func(h *HostPlacement) {
			h.State, h.StateAt, h.ReadyShown, h.NextAt, h.ID = to, now, true, now, ref.ID
			if to == HostLost {
				h.Reason, h.ActiveAt, h.Endpoint = hostEndedReason, time.Time{}, ""
			} else {
				h.NextAt = now.Add(hostParked)
			}
		})
		if serr != nil {
			return serr
		}
		cur = next
		if swapped {
			break
		}
	}
	if ref.ID == "" {
		return nil
	}
	if err := prov.Destroy(ctx, ref); err != nil {
		return err
	}
	if found {
		m.warnUnsaved(ctx, before)
	}
	if found && cur.Host.State == HostLost && cur.Host.Reason == hostEndedReason {
		now := m.d.Clock.Now()
		if _, _, err := m.setHost(ctx, cur, func(h *HostPlacement) {
			h.State, h.StateAt, h.NextAt = HostClosed, now, now.Add(hostParked)
		}); err != nil {
			return err
		}
	}
	return nil
}
