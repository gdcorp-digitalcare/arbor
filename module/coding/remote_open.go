package coding

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/workspace/engine"
	"golang.org/x/text/unicode/norm"
)

// What a workspace on a host waits on and for, as constants for now (they
// become the node's flags with the turn-on): how long a host may take to
// become ready, how often Run looks at the hosts that need a move, how long
// a node's lease on a host lasts, when a host that is settled is next
// looked at, and how long a notice that was claimed waits before another
// node posts it again.
const (
	DefaultProvisionDeadline = 3 * time.Minute
	DefaultReconcileEvery    = 5 * time.Second
	hostLease                = 30 * time.Second
	hostLook                 = time.Hour
	noticeRetry              = 30 * time.Second
	reconcileBatch           = 100
	reconcilePages           = 10
	// hostStepTimeout bounds one host's step of the sweep (the provisioner's
	// and the daemon's calls of it), so a host that hangs holds its own
	// pass and no other work.
	hostStepTimeout = 20 * time.Second
	// hostBackoffMax is the longest a host that keeps failing waits between
	// two looks; hostParked is the next look of a row nothing is owed on
	// (a lost host told and destroyed): effectively never, until something
	// rebuilds it.
	hostBackoffMax = 5 * time.Minute
	hostParked     = 10 * 365 * 24 * time.Hour
)

// LabelSession is the label a host is made with: the session its workspace
// belongs to, so a purge finds a host no row names any more.
const LabelSession = "session"

// LabelGeneration is the label that says which host of the workspace this is
// (a rebuild after a loss is the next generation): the orphan sweep destroys
// a host whose workspace has moved on to a later one.
const LabelGeneration = provision.LabelGeneration

// LabelEnvironment is the label that names the environment (the node's
// database) that made a host: the orphan sweep considers only hosts that carry
// its own, so a node pointed at another database, or an empty one, on the same
// provisioner and scope destroys nothing of the first's (remote_sweep.go).
const LabelEnvironment = "environment"

// hostEndedReason is the reason of a host whose workspace ended: it is lost
// to the sweep until it is destroyed, and closed then.
const hostEndedReason = "the workspace ended"

// hostToken is the bearer token of w's host at a generation and its SHA-256,
// from the node's hook. The token is held for the call alone: never in a row,
// a log, an error or a step.
func (m *Module) hostToken(ctx context.Context, workspaceID string, generation int) (token, hash string, err error) {
	if m.d.HostToken == nil {
		return "", "", domain.New(CodeRemote, "this node is not configured to place a workspace on a host (no host token)").WithRetryable(false)
	}
	token, hash, err = m.d.HostToken(ctx, workspaceID, generation)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(token))
	if !strings.EqualFold(hex.EncodeToString(sum[:]), hash) {
		return "", "", domain.Internal("coding: the host token hook answered a hash that is not its token's", nil)
	}
	return token, strings.ToLower(hash), nil
}

// Open of a workspace on a host: the policy a daemon cannot honour refused,
// the row made with its host provisioning and due now; everything else (the
// host, the daemon's setup, the telling of the actor) is the sweep's.
func (p remotePlace) Open(ctx context.Context, o opening) (Workspace, error) {
	m, w, pol := p.m, o.W, o.Policy
	if o.Local != "" {
		return Workspace{}, domain.Invalid("a workspace on a host opens a repository alias, not a local clone",
			domain.FieldDetail("local", "conflict", "give repo"))
	}
	if err := remotePolicy(pol); err != nil {
		return Workspace{}, err
	}
	if err := m.hostSizeWithinCeilings(pol.Host); err != nil {
		return Workspace{}, err
	}
	// a host that is ended with its disk is saved or its work is gone: a workspace that never
	// saves is not opened there
	if !m.capsOf(p.backend).KeepsDisk && pol.Repo.PushOf() != PushBranch {
		return Workspace{}, unkeptRefusal(p.backend, string(pol.Repo.PushOf()))
	}
	// the local open's check of a credential beside commands under no
	// sandbox applies here as it does there (remotePolicy refuses that
	// sandbox already; the check is the one rule)
	if err := unconfined(pol); err != nil {
		return Workspace{}, err
	}
	_, hash, err := m.hostToken(ctx, w.Actor, 1)
	if err != nil {
		return Workspace{}, err
	}
	// the ref this workspace opened at is part of what it is placed with
	pol.Repo.Ref = o.Ref
	raw, err := json.Marshal(pol)
	if err != nil {
		return Workspace{}, domain.Internal("coding: encode the policy", err)
	}
	now := m.d.Clock.Now()
	w.Policy, w.Remote, w.Node, w.OpenedAt = raw, o.URL, "", now
	w.Host = HostPlacement{Backend: p.backend, State: HostProvisioning, Generation: 1, Deadline: now.Add(m.d.ProvisionDeadline),
		NextAt: now, CreatedAt: now, StateAt: now, TokenSHA256: hash}
	// the boot writes the row and returns: asking the provisioner and the
	// daemon is the sweep's (its first look is now)
	stored, _, err := m.d.Store.Create(ctx, w)
	return stored, err
}

// CodeHostSize refuses a host size the environment's settings ask for that
// is past the node's ceilings (--coding-host-max-cpus, -memory-mib, -pids):
// the node's configuration against the environment's, as CodeNodeUnconfined is.
const CodeHostSize = "conflict.coding_host_size"

// hostSizeWithinCeilings refuses a size past a ceiling of the node, naming
// the key and the flag; a field left zero is the backend's default, which a
// ceiling below it refuses too (a node must not make a host it forbids).
func (m *Module) hostSizeWithinCeilings(h *HostSize) error {
	max := m.d.HostMax
	size := provision.Size{}
	if h != nil {
		size = provision.Size{CPUs: h.CPUs, MemoryBytes: h.MemoryMiB << 20, PIDs: h.PIDs}
	}
	size = size.WithDefaults()
	var d []domain.Detail
	if max.CPUs > 0 && size.CPUs > max.CPUs {
		d = append(d, domain.FieldDetail("coding.workspace.host.cpus", "ceiling", fmt.Sprintf("%g cores, and this node's --coding-host-max-cpus is %g", size.CPUs, max.CPUs)))
	}
	if max.MemoryBytes > 0 && size.MemoryBytes > max.MemoryBytes {
		d = append(d, domain.FieldDetail("coding.workspace.host.memory_mib", "ceiling", fmt.Sprintf("%d MiB, and this node's --coding-host-max-memory-mib is %d", size.MemoryBytes>>20, max.MemoryBytes>>20)))
	}
	if max.PIDs > 0 && size.PIDs > max.PIDs {
		d = append(d, domain.FieldDetail("coding.workspace.host.pids", "ceiling", fmt.Sprintf("%d processes, and this node's --coding-host-max-pids is %d", size.PIDs, max.PIDs)))
	}
	if len(d) == 0 {
		return nil
	}
	return domain.New(CodeHostSize, "the size of a workspace's host (coding.workspace.host) is past what this node allows: "+detailFields(d)).WithRetryable(false).WithDetails(d...)
}

// hostSpecSize is the size a host of w is made with.
func hostSpecSize(w Workspace) provision.Size {
	h := PolicyOf(w).Host
	if h == nil {
		return provision.Size{}
	}
	return provision.Size{CPUs: h.CPUs, MemoryBytes: h.MemoryMiB << 20, PIDs: h.PIDs}
}

// remotePolicy refuses what a host cannot honour: the daemon's own
// configuration owns the checks it runs, so a workspace opened with one set
// would run with less than the environment asked for (coding.check stays
// refused, with the confinement's and the browser's keys); the paths the
// owner hides (coding.paths.deny_read) and the names it protects are sent in
// the setup spec and held by the host (setupSpec, policyUnfit); coding.env is
// carried to each command, and refused only where the daemon would refuse it.
func remotePolicy(p Policy) error {
	var d []domain.Detail
	if len(p.Check) > 0 {
		d = append(d, domain.FieldDetail("coding.check", "unsupported", "a host's daemon owns the checks it runs"))
	}
	// coding.env is carried to each shell command (remote_env.go); what the host's daemon
	// would refuse at every command is refused now, by the variable's name
	d = append(d, remoteEnvCheck(p.Env)...)
	if p.Sandbox != "" && p.Sandbox != "auto" {
		d = append(d, domain.FieldDetail("coding.sandbox", "unsupported", "a host's confinement is its daemon's: it cannot be asked for "+p.Sandbox))
	}
	if p.Browser == "on" {
		d = append(d, domain.FieldDetail("coding.browser", "unsupported", "a workspace on a host has no browser"))
	}
	if len(d) == 0 {
		return nil
	}
	return domain.New(CodeRemotePolicy, "a workspace on a host cannot open under a policy that sets "+detailFields(d)+": "+
		"a host's daemon is not told what it cannot take, so the workspace would run with less than the environment asks for, or its commands would be refused").
		WithRetryable(false).WithDetails(d...)
}

func detailFields(d []domain.Detail) string {
	names := make([]string, len(d))
	for i, x := range d {
		names[i] = x.Field
	}
	return strings.Join(names, ", ")
}

// hostPending is the reply of an open (or a re-open) while the host is not
// open: where the workspace will be, and what is the matter; no head yet.
func (m *Module) hostPending(w Workspace) engine.Reply {
	text := "workspace on " + w.Branch + " is being made on a host; operations can be sent when it is ready"
	switch w.Host.State {
	case HostLost:
		text = "the workspace's host was lost" + hostWhy(w)
	case HostStopped:
		text = "the workspace's host is stopped"
	case HostClosed:
		text = "the workspace's host is gone"
	}
	result := map[string]any{"repo": w.Alias, "local": false, "branch": w.Branch, "host": string(w.Host.State), "text": text}
	if w.Host.State != HostProvisioning {
		// what an operation on this host is refused with: the actor answers its queue with it
		e := notReady(w)
		result["refusal"] = map[string]any{"code": domain.CodeOf(e), "reason": domain.As(e).Reason, "retryable": domain.IsRetryable(e)}
	}
	body := map[string]any{"repo": w.Alias, "local": false, "remote": w.Remote, "branch": w.Branch, "host": string(w.Host.State)}
	return engine.Reply{Result: mustJSON(result), Fact: &engine.Fact{Kind: engine.FactOpen, Body: mustJSON(body)},
		State: engine.StateDelta{Repo: w.Alias, Branch: w.Branch}}
}

// setupSpec is what the daemon is told of w: where the repository is, the
// branch, who commits, and the limits and the network the policy sets, with
// the repository's credential for the clone resolved now on this node. The
// same spec is sent on every pass, so the daemon answers a repeat with its
// status.
func (m *Module) setupSpec(ctx context.Context, w Workspace) (control.SetupSpec, error) {
	p, err := m.setupPolicy(ctx, w)
	if err != nil {
		return control.SetupSpec{}, err
	}
	id := IdentityOf(refOf(w))
	spec := control.SetupSpec{Remote: w.Remote, Ref: p.Repo.Ref, Branch: w.Branch, Author: control.Author{Name: id.Name, Email: id.Email},
		Allow: p.Allow, DenyRead: policyList(p.DenyRead, true), Protect: protectedList(), Push: p.Repo.PushOf(),
		ExistingBranch: existingFor(w), SaveBranch: m.saveRefOf(w)}
	if p.Shell != nil && p.Shell.MaxTimeout > 0 {
		spec.Limits = &control.Limits{Shell: &control.ShellLimits{MaxTimeout: time.Duration(p.Shell.MaxTimeout).String()}}
	}
	if strings.TrimSpace(p.Repo.Auth) != "" {
		c, err := m.credential(ctx, w, p)
		if err != nil {
			return control.SetupSpec{}, err
		}
		spec.Credential = &control.Credential{Remote: w.Remote, Token: c.Secret, Operations: []string{control.OpFetch},
			ExpiresAt: m.d.Clock.Now().Add(credentialLife)}
	}
	return spec, nil
}

// protectedList is the names the node protects on its own engines, which the host's
// daemon protects too (a spec only adds to the daemon's own).
func protectedList() []string {
	var out []string
	for name := range protectedNames() {
		out = append(out, name)
	}
	return policyList(out, false)
}

// policyList is a list of the policy in the form the daemon takes it (workspace v0.13.3, daemon/setup.go policyList): each
// entry composed (NFC, as the engine reads a rule), for a glob a trailing slash dropped and a leading slash dropped where
// another slash anchors the pattern; sorted, each once. The node sends this form and expects the daemon to count exactly its
// length, so what the daemon reports is comparable with what was sent.
func policyList(in []string, glob bool) []string {
	var out []string
	for _, x := range in {
		x = norm.NFC.String(x)
		if glob {
			x = strings.TrimSuffix(x, "/")
			if rest, ok := strings.CutPrefix(x, "/"); ok && strings.Contains(rest, "/") {
				x = rest
			}
		}
		out = append(out, x)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// policyUnfit says why a ready host's account of its policy is not what this node sent (counts only: the daemon
// never says a pattern), "" when it is in force. The daemon's count of a list is the entries of the spec it took (it
// does not net out the entries its own configuration holds), so it must be exactly the number sent: a host that
// holds fewer would read or write what the owner hid or protected, and one that holds more is not the setup that was
// sent. A host that does not say is not opened.
func policyUnfit(sent control.SetupSpec, got *control.Policy) string {
	if got == nil {
		return "the host's daemon does not say what policy it holds, and this workspace's owner hides or protects paths"
	}
	for _, l := range []struct {
		name string
		sent int
		got  control.Count
	}{{"deny_read", len(policyList(sent.DenyRead, true)), got.DenyRead}, {"protect", len(policyList(sent.Protect, false)), got.Protect}} {
		if l.got.Spec != l.sent {
			return fmt.Sprintf("the host's daemon holds %d entries of the %s list this node sent, and this node sent %d", l.got.Spec, l.name, l.sent)
		}
	}
	return ""
}

// CodePolicy is the refusal of a rebuild whose current policy cannot be honoured.
const CodePolicy = "conflict.workspace_policy"

// setupPolicy is the policy a host is set up with. A host built again (a generation after the first, on a machine that is new
// and holds no earlier setup to be the same as) is set up with the policy current at the rebuild, as a new open is: an
// environment that has changed what a workspace may reach, push or run since the open gives the new host the change. A
// restart of the same machine (a stopped host started again) keeps the row's, since a setup is the same every time.
//
// What is current, and what stays the row's. The daemon acts on the setup spec, which is built here: allow, push, limits,
// the ref and the credential, all from the current policy. The node acts on the row's policy for what it judges itself
// before a byte is sent or after it returns: the environment's variable names, the approval rules, the shell's rules, the
// paths the owner hides, the checks, the checkpoint, the keep, the sandbox and the browser. Each of those is acted on by one
// side only, so no setting can be read by the node one way and by the daemon another; the one setting both act on, a shell
// command's longest timeout, is the stricter's to refuse, with the refusal naming the limit. The push setting, which
// decides whether a save is asked for, cannot differ: a backend that keeps no disk refuses any push but branch at the open,
// and a rebuild is refused, readably, when the current policy's push is not branch. A current policy that does not hold
// (the repository alias is gone, the policy does not validate, the push is not branch where saves are needed) fails the rebuild,
// readably, as CodePolicy: the host is lost with that reason, never set up with the old policy in silence.
func (m *Module) setupPolicy(ctx context.Context, w Workspace) (Policy, error) {
	row := PolicyOf(w)
	if w.Host.Generation <= 1 || restarting(w) || w.Alias == "" {
		return row, nil
	}
	refuse := func(why string) (Policy, error) {
		return Policy{}, domain.New(CodePolicy, "the workspace's host cannot be built again: "+why).WithRetryable(false)
	}
	owner, err := m.ownerOf(ctx, w.Session, w.Actor)
	if err != nil {
		return Policy{}, err
	}
	set, err := m.config(ctx, w.App, owner)
	if err != nil {
		return Policy{}, err
	}
	repo, ok := set.Repos[w.Alias]
	if !ok || repo.URL == "" {
		return refuse("the repository alias " + w.Alias + " is no longer in the environment's coding.repo")
	}
	p := policyOf(set)
	p.Repo = repo
	if err := p.Engine().Validate(); err != nil {
		return refuse("the environment's policy is not valid now: " + domain.As(err).Reason)
	}
	if err := remotePolicy(p); err != nil {
		return refuse("the environment's policy cannot be honoured by a host now: " + domain.As(err).Reason)
	}
	if !m.capsOf(w.Host.Backend).KeepsDisk && p.Repo.PushOf() != PushBranch {
		return refuse("the host backend " + w.Host.Backend + " keeps no disk and the repository's push is now " + string(p.Repo.PushOf()) + ", so nothing the workspace does could be saved (coding.repo." + w.Alias + ".push must be branch)")
	}
	return p, nil
}

// existingFor is what the daemon is told to do where the remote already has the workspace's
// branch: a first host refuses (a fresh workspace never silently adopts a branch that is
// already there, and the agent is told so, readably, with what to do), and a host that is
// built again, or set up again after it was open or saved, opens it.
func existingFor(w Workspace) string {
	if w.Host.Generation > 1 || !w.Host.SavedAt.IsZero() || !w.Host.ActiveAt.IsZero() || restarting(w) {
		return control.ExistingBranchOpen
	}
	return control.ExistingBranchRefuse
}
