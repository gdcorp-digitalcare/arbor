package coding

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/provision"
)

// The life of a workspace's host, from its provisioning to its being told to
// the actor (docs/2026-12-15-design-remote-workspaces.md §2, §3).
//
// advance is the one idempotent step any node may run for a row it holds the
// lease on (Reconcile takes it): it asks the provisioner for the host (a
// repeated Provision is the same host), tells the daemon its setup (a
// repeated setup of the same spec is answered with its status), reads the
// daemon's status, and moves the row. Every move is a SetHost on the version
// the node read: of two nodes that read the same row one swaps, and the
// loser does nothing more with the row it read (the winner's next pass, or
// the next sweep, takes it from there). A node that dies anywhere leaves the
// row for another node's sweep to finish, which asks and tells again and
// finds each step done.
//
// A row's host is: provisioning until its daemon says ready (then open) or
// the host cannot become ready (lost: the deadline passed, the host is gone
// or stopped, the daemon's placement failed). An open or lost host owes the
// actor a notice once; the row says when it was told (ReadyShown).

// Reconcile is one pass over the hosts that are due: each is taken under the
// node's lease, read again, moved as far as it goes under a bound of its own
// (hostStepTimeout) and let go. A host that cannot be moved now is logged and
// backed off; every host a pass handles leaves the due set (its next look is
// in the row), so the pass takes the due rows a page at a time and ends when
// a page is not full. It is a no-op on a node with no provisioner.
func (m *Module) Reconcile(ctx context.Context) error {
	if len(m.d.Provisioners) == 0 {
		return nil
	}
	m.retryOwedDestroys(ctx)
	for page := 0; page < reconcilePages; page++ {
		rows, err := m.d.Store.Hosts(ctx, []HostState{HostProvisioning, HostOpen, HostLost, HostStopped}, m.d.Node, m.d.Clock.Now(), reconcileBatch)
		if err != nil {
			return err
		}
		for _, w := range rows {
			if ctx.Err() != nil {
				return nil
			}
			if err := m.attended(ctx, w.Actor); err != nil {
				m.d.Logger.WarnContext(ctx, "coding: a workspace's host could not be moved on", slog.String("workspace", w.Actor), slog.Any("error", err))
			}
		}
		if len(rows) < reconcileBatch {
			break
		}
	}
	return nil
}

// sweepAsync starts a pass of Reconcile of its own unless one is running: a
// host that hangs holds its pass (each step is bounded) and never the other
// ticks of Run.
func (m *Module) sweepAsync(ctx context.Context) {
	if !m.sweeping.CompareAndSwap(false, true) {
		return
	}
	m.sweeps.Add(1)
	go func() {
		defer m.sweeps.Done()
		defer m.sweeping.Store(false)
		if err := m.Reconcile(ctx); err != nil && ctx.Err() == nil {
			m.d.Logger.WarnContext(ctx, "coding: the hosts' pass failed", slog.Any("error", err))
		}
	}()
}

// attended runs one pass on actor's host under this node's lease, and then
// says when the host is next looked at.
func (m *Module) attended(ctx context.Context, actor string) error {
	now := m.d.Clock.Now()
	held, err := m.d.Store.Attend(ctx, actor, m.d.Node, now, now.Add(hostLease))
	if err != nil || !held {
		return err
	}
	defer func() { _ = m.d.Store.Release(context.WithoutCancel(ctx), actor, m.d.Node) }()
	step, cancel := context.WithTimeout(ctx, hostStepTimeout)
	defer cancel()
	w, err := m.d.Store.Get(step, actor)
	if err != nil {
		return err
	}
	err = m.advance(step, w)
	m.schedule(context.WithoutCancel(ctx), actor, err != nil)
	return err
}

// schedule keeps a host that a pass left due from being looked at again at
// once: after a pass that made no move it is looked at in ReconcileEvery,
// after one that failed later by a backoff that grows with the time the host
// has been in its state (half of it, between a floor of ReconcileEvery and
// hostBackoffMax), by the injected clock. A row the pass already moved on
// (a claim, a settled look) is left as it is.
func (m *Module) schedule(ctx context.Context, actor string, failed bool) {
	w, err := m.d.Store.Get(ctx, actor)
	if err != nil || !w.Host.Remote() {
		return
	}
	now := m.d.Clock.Now()
	delay := m.d.ReconcileEvery
	if failed {
		if d := now.Sub(w.Host.StateAt) / 2; d > delay {
			delay = min(d, hostBackoffMax)
		}
	}
	at := now.Add(delay)
	if (failed && w.Host.NextAt.Before(at)) || !w.Host.NextAt.After(now) {
		_, _, _ = m.setHost(ctx, w, func(h *HostPlacement) { h.NextAt = at })
	}
}

// advance moves w's host along on this pass.
func (m *Module) advance(ctx context.Context, w Workspace) error {
	if (w.Host.State == HostProvisioning || w.Host.State == HostOpen) && w.Host.Endpoint != "" {
		if _, err := transportOf(w); err != nil {
			return m.loseNow(ctx, w, hostAddressUnreadable, false)
		}
	}
	switch w.Host.State {
	case HostProvisioning:
		err := m.advanceProvisioning(ctx, w)
		m.noteWhy(w.Actor, err)
		return err
	case HostOpen:
		return m.advanceOpen(ctx, w)
	case HostLost:
		return m.advanceLost(ctx, w)
	case HostStopped:
		return m.advanceStopped(ctx, w)
	}
	return nil
}

// setHost changes w's host by what change does to a copy of it, on the
// version w was read at. swapped false says another node moved first: the
// row returned is the winner's, and the caller does nothing more with w.
func (m *Module) setHost(ctx context.Context, w Workspace, change func(*HostPlacement)) (Workspace, bool, error) {
	to := w.Host
	change(&to)
	return m.d.Store.SetHost(ctx, w.Actor, w.Host.Version, to)
}

func (m *Module) advanceProvisioning(ctx context.Context, w Workspace) error {
	prov := m.d.Provisioners[w.Host.Backend]
	if prov == nil {
		return domain.Internal("coding: no provisioner named "+w.Host.Backend+" on this node", nil)
	}
	now := m.d.Clock.Now()
	if !w.Host.Deadline.IsZero() && now.After(w.Host.Deadline) {
		return m.lose(ctx, w, "the host was not ready by its deadline"+m.whyNot(w.Actor), !restarting(w))
	}
	token, hash, err := m.hostToken(ctx, w.Actor, w.Host.Generation)
	if err != nil {
		return err
	}
	if hash != w.Host.TokenSHA256 {
		return m.lose(ctx, w, hostKeyChanged, !restarting(w))
	}
	if w.Host.ID == "" {
		// a Provision repeated after a lost reply, or by another node,
		// answers the host that exists
		env, err := m.Environment(ctx)
		if err != nil {
			return err
		}
		spec := provision.Spec{WorkspaceID: w.Actor, TokenSHA256: hash, Size: hostSpecSize(w), Labels: map[string]string{
			LabelSession: w.Session, LabelGeneration: strconv.Itoa(w.Host.Generation), LabelEnvironment: env}}
		h, err := prov.Provision(ctx, spec)
		if err != nil && w.Host.Generation > 1 && domain.HasCode(err, provision.CodeConflict) {
			// a host built again begins beside the disk or the host of the one
			// it replaces, which the provisioner never leaves beside a new one:
			// it is destroyed, by a swap on the row first (a node whose lease
			// lapsed, and whose row has moved on, destroys nothing), and the
			// provision is asked again
			var swapped bool
			if h, w, swapped, err = m.replaceEarlierHost(ctx, w, prov, spec); err == nil && !swapped {
				return nil // another node has the row: its pass goes on
			}
		}
		if err != nil {
			return m.refusedBy(ctx, w, err, false)
		}
		// the workspace may have ended, or its host been replaced, while the
		// host was being made: a host nobody's row names is destroyed here
		// and never left behind
		cur, err := m.d.Store.Get(ctx, w.Actor)
		if err != nil && !domain.HasCode(err, CodeWorkspaceNotFound) {
			return err
		}
		if domain.HasCode(err, CodeWorkspaceNotFound) || (cur.Host.State != HostProvisioning && cur.Host.ID != h.Ref.ID) || cur.Host.Generation != w.Host.Generation {
			return prov.Destroy(ctx, h.Ref)
		}
		field, ferr := hostFieldOf(h.Transport())
		if ferr != nil {
			return m.lose(ctx, w, domain.As(ferr).Reason, true)
		}
		next, swapped, err := m.setHost(ctx, w, func(h2 *HostPlacement) { h2.ID, h2.Endpoint = h.Ref.ID, field })
		if err != nil || !swapped {
			return err
		}
		w = next
	}
	ref := provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID}
	st, err := prov.Status(ctx, ref)
	if err != nil {
		return err
	}
	switch st.State {
	case provision.StateRunning:
	case provision.StateGone:
		return m.loseNow(ctx, w, "the host is gone", !restarting(w))
	case provision.StateStopped, provision.StateDiskOnly:
		if !restarting(w) || st.State != provision.StateStopped {
			return m.loseNow(ctx, w, hostEnded(st), !restarting(w))
		}
		// a host stopped when idle, asked for by an operation: started again,
		// at an endpoint that may not be the one it had
		h, err := prov.Start(ctx, ref)
		if err != nil {
			if domain.HasCode(err, provision.CodeNotFound) {
				return m.loseNow(ctx, w, "the host is gone", false)
			}
			return err
		}
		st = provision.HostStatus{State: provision.StateRunning, Endpoint: h.Endpoint, Access: h.Access}
	default:
		return nil // starting, or a host the backend cannot say anything of yet: the next pass looks again
	}
	if st.Endpoint == "" {
		return nil
	}
	field, ferr := hostFieldOf(st.Transport())
	if ferr != nil {
		return m.lose(ctx, w, domain.As(ferr).Reason, !restarting(w))
	}
	if field != w.Host.Endpoint {
		next, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) { h.Endpoint = field })
		if err != nil || !swapped {
			return err
		}
		w = next
	}
	ctl, err := m.controlOf(ctx, w, token)
	if err != nil {
		return err
	}
	// the daemon's status first: a placement that failed is a lost host
	// (told the spec again it would only try again), one that is ready is
	// open, and only a daemon that has no placement (never told, or restarted
	// and needing its credential again) is sent the setup, which is the same
	// spec every time: the daemon leaves the credential out of a spec's
	// identity, so a credential made now is the same spec
	status, err := ctl.Status(ctx, 0)
	if err != nil {
		// a fresh daemon of a runtime that has one environment for all its sessions refuses the host's own token until
		// the first setup, made under the runtime's bootstrap secret, gives it (remote_bootstrap.go)
		if handled, herr := m.firstContact(ctx, w, err); handled || herr != nil {
			return herr
		}
		return m.refusedBy(ctx, w, err, true)
	}
	switch {
	case status.State == control.StateReady:
		// the daemon's build before anything is read of it: a host of another version is not asked
		if unfit := m.versionUnfit(status.EngineVersion); unfit != "" {
			m.d.Logger.WarnContext(ctx, "coding: a workspace's host runs another Workspace version than this node", slog.String("workspace", w.Actor), slog.String("why", unfit))
			return m.lose(ctx, w, unfit, !restarting(w))
		}
		// the policy the owner set (what is hidden, what is protected) is in force on the host before it is opened
		pol, err := m.setupPolicy(ctx, w)
		if domain.HasCode(err, CodePolicy) {
			return m.lose(ctx, w, domain.As(err).Reason, !restarting(w))
		}
		if err != nil {
			return err
		}
		if unfit := policyUnfit(control.SetupSpec{DenyRead: pol.DenyRead, Protect: protectedList()}, status.Policy); unfit != "" {
			m.d.Logger.WarnContext(ctx, "coding: a workspace's host does not hold the policy sent", slog.String("workspace", w.Actor), slog.String("why", unfit))
			return m.lose(ctx, w, unfit, !restarting(w))
		}
		unfit, err := m.verifyHost(ctx, w)
		if err != nil {
			return err
		}
		if unfit != "" {
			m.d.Logger.WarnContext(ctx, "coding: a workspace's host is not fit to open", slog.String("workspace", w.Actor), slog.String("why", unfit))
			return m.lose(ctx, w, unfit, !restarting(w))
		}
		next, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) {
			// the row remembers that this open is the first of a host built again, so
			// that the notice of it says so, and no other open of the generation does
			reason := rebuiltReasonOf(w.Host.Reason)
			h.State, h.StateAt, h.Reason, h.ReadyShown, h.NextAt, h.ActiveAt = HostOpen, now, reason, false, now, now
			h.SaveFailures, h.SaveCause, h.EndsBy = 0, "", time.Time{}
			h.Deadline = time.Time{} // no call is on a host that was never open
		})
		if err != nil || !swapped {
			return err
		}
		return m.owedNotice(ctx, next)
	case status.State == control.StateFailed:
		reason := "the host's daemon could not place the workspace"
		if e := status.Err(); e != nil {
			reason += ": " + domain.As(e).Reason
			if domain.HasCode(e, "conflict.branch_exists") {
				reason = branchTaken(w, e)
			}
		}
		return m.lose(ctx, w, reason, !restarting(w))
	case status.State == control.StateUnplaced || status.Need != "":
		spec, err := m.setupSpec(ctx, w)
		if domain.HasCode(err, CodePolicy) {
			return m.lose(ctx, w, domain.As(err).Reason, !restarting(w))
		}
		if err != nil {
			return err
		}
		if _, err := ctl.Setup(ctx, spec); err != nil {
			return m.refusedBy(ctx, w, err, true)
		}
	}
	return nil
}

// replaceEarlierHost destroys the host the provisioner still lists for w's
// workspace (the one of an earlier generation, whose disk it refuses to leave
// beside a new host) and provisions again. The row is swapped, unchanged,
// before the destroy: a node that has lost the row to another destroys nothing.
func (m *Module) replaceEarlierHost(ctx context.Context, w Workspace, prov provision.Provisioner, spec provision.Spec) (h provision.Host, row Workspace, swapped bool, err error) {
	old, err := prov.Get(ctx, w.Actor)
	if err != nil {
		return provision.Host{}, w, false, err
	}
	row, swapped, err = m.setHost(ctx, w, func(*HostPlacement) {})
	if err != nil || !swapped {
		return provision.Host{}, w, false, err
	}
	if err = prov.Destroy(ctx, old.Ref); err != nil {
		return provision.Host{}, row, false, err
	}
	h, err = prov.Provision(ctx, spec)
	return h, row, true, err
}

// noteWhy keeps what went wrong with a host being made (a provisioner that cannot be reached, a
// daemon that does not answer), for the loss at its deadline to say, and forgets it when a pass
// went well.
func (m *Module) noteWhy(actor string, err error) {
	m.whyMu.Lock()
	defer m.whyMu.Unlock()
	if err == nil {
		delete(m.why, actor)
		return
	}
	if de := domain.As(err); de != nil && de.Reason != "" {
		m.why[actor] = de.Reason
	}
}

// whyNot is the cause the node last met for w's host, worded to follow "not ready", or "".
func (m *Module) whyNot(actor string) string {
	m.whyMu.Lock()
	defer m.whyMu.Unlock()
	if r := m.why[actor]; r != "" {
		return ": the last thing that went wrong was: " + r
	}
	return ""
}

// hostKeyChanged is why a host whose token this node no longer derives is lost.
const hostKeyChanged = "the key the host's token is made from (the environment's node record coding-host-key) is not the one the host was made under: it was rotated or erased, so no node can reach this host. " +
	"Its disk is kept; the next operation builds a new host from what the last save pushed (the workspace's save ref on a backend that keeps no disk, else its branch)"

func hostEnded(st provision.HostStatus) string {
	what := "the host stopped"
	if st.State == provision.StateDiskOnly {
		what = "the host's machine is gone and only its disk is left"
	}
	if st.Reason != "" {
		return what + ": " + st.Reason
	}
	return what
}

// refusedBy reads the failure of a call that was to move w on. One that may
// pass is the error, for the next pass to try again after its backoff: a
// host that is down or not ready, a provisioner that cannot be reached, and,
// of the host's door (daemon true), a 401, 403 or 404 or any answer that is
// not the daemon's, which a host answers for a while as it starts. Only an
// answer that says the placement itself is wrong makes the host lost and
// destroys it: a provisioner's own refusal that is final, or the daemon's
// own final refusal of the setup. A host that never answers is lost at its
// deadline all the same.
func (m *Module) refusedBy(ctx context.Context, w Workspace, err error, daemon bool) error {
	// a call that failed because the node is stopping, or the step's bound
	// passed, says nothing of the host: never a final refusal
	if domain.IsRetryable(err) || ctx.Err() != nil {
		return err
	}
	if daemon && !daemonRefusal(err) {
		return err
	}
	reason := "the host refused the workspace"
	if de := domain.As(err); de != nil {
		reason += ": " + de.Reason
	}
	if domain.HasCode(err, "conflict.branch_exists") {
		reason = branchTaken(w, err)
	}
	return m.lose(ctx, w, reason, !restarting(w))
}

// daemonRefusal says err is the daemon's own refusal, in its words, and not
// the door's or the client's.
func daemonRefusal(err error) bool {
	switch {
	case domain.HasCode(err, control.CodeHostToken), domain.HasCode(err, control.CodeHostResponse), domain.HasCode(err, "req.invalid"),
		domain.HasCode(err, "unavailable"), domain.HasCode(err, "internal"):
		return false
	}
	return true
}

// lose makes w's host lost for reason, and tells the actor. The row is
// swapped to lost first, on the version the node read: only the node that
// wins the swap may then destroy the host, so a node whose lease lapsed
// and which read a host that another has since opened destroys nothing. A
// host that was being made (destroy) holds no work and is destroyed (its
// handle, if the row never learned it, is the provisioner's for the
// workspace); one that was open keeps its disk.
func (m *Module) lose(ctx context.Context, w Workspace, reason string, destroy bool) error {
	if restarting(w) {
		// a host that was stopped and does not come back is not lost: its disk may
		// be the only copy of the work, and only the provisioner's own word that
		// the host or its disk is gone (loseNow) makes it so
		return m.stayStopped(ctx, w, reason)
	}
	return m.loseNow(ctx, w, reason, destroy)
}

// branchTaken is what a workspace is told whose first host the remote refuses
// because it has a branch of the workspace's name already.
func branchTaken(w Workspace, err error) string {
	if de := domain.As(err); de != nil {
		for _, d := range de.Details {
			if d.Field == "save_branch" {
				return "the repository already has a ref " + SaveBranchOf(w.Session, w.Name) + " where this workspace's saves go, so this workspace was not opened over it: open the workspace under a different name"
			}
		}
	}
	return "the repository already has a branch named " + w.Branch + ", so this workspace was not opened over it: open the workspace under a different name"
}

// loseNow is lose where nothing is kept for the sake of a stopped host.
func (m *Module) loseNow(ctx context.Context, w Workspace, reason string, destroy bool) error {
	id := w.Host.ID
	if destroy && id == "" {
		if prov := m.d.Provisioners[w.Host.Backend]; prov != nil {
			h, err := prov.Get(ctx, w.Actor)
			switch {
			case err == nil:
				id = h.Ref.ID
			case domain.IsRetryable(err):
				// the backend cannot be asked (Docker is not answering): the loss does not wait for it,
				// since a workspace stays "being made" for ever otherwise. A host it may have made and
				// we could not see is found by its labels and destroyed by the orphan sweep.
				m.d.Logger.WarnContext(ctx, "coding: a lost host's backend could not be asked whether it made a host; the loss is recorded and the orphan sweep will find one",
					slog.String("workspace", w.Actor), slog.Any("error", err))
			case !domain.HasCode(err, provision.CodeNotFound):
				return err
			}
		}
	}
	now := m.d.Clock.Now()
	next, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) {
		h.State, h.StateAt, h.Reason, h.ReadyShown, h.NextAt, h.Endpoint, h.ID = HostLost, now, reason, false, now, "", id
		if destroy {
			h.ActiveAt = time.Time{}
		}
	})
	if err != nil || !swapped {
		return err
	}
	return m.advanceLost(ctx, next)
}

// destroyOwed says a lost host held no work (it never was open) and is still
// there to destroy.
func destroyOwed(w Workspace) bool {
	return w.Host.State == HostLost && w.Host.ActiveAt.IsZero() && w.Host.ID != ""
}

// advanceLost does what a lost host owes: the host that held no work
// destroyed (the handle forgotten once it is; for a host the workspace's end
// is destroying, the row is closed then, and only then), the actor told, and
// then the row parked: nothing looks at it again until something asks to
// rebuild it.
func (m *Module) advanceLost(ctx context.Context, w Workspace) error {
	var first error
	if destroyOwed(w) {
		prov := m.d.Provisioners[w.Host.Backend]
		if prov == nil {
			return domain.Internal("coding: no provisioner named "+w.Host.Backend+" on this node", nil)
		}
		if err := prov.Destroy(ctx, provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID}); err != nil {
			first = err
		} else {
			ending := w.Host.Reason == hostEndedReason
			next, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) {
				h.ID = ""
				if ending {
					h.State, h.StateAt, h.NextAt = HostClosed, m.d.Clock.Now(), m.d.Clock.Now().Add(hostParked)
				}
			})
			if err != nil || !swapped {
				return err
			}
			if ending {
				return nil // closed: nothing is owed and nothing looks at it again
			}
			w = next
		}
	}
	if !w.Host.ReadyShown {
		if err := m.owedNotice(ctx, w); err != nil && first == nil {
			first = err
		}
		return first
	}
	if first != nil || destroyOwed(w) {
		return first
	}
	now := m.d.Clock.Now()
	if w.Host.NextAt.Before(now.Add(hostParked / 2)) {
		_, _, err := m.setHost(ctx, w, func(h *HostPlacement) { h.NextAt = now.Add(hostParked) })
		return err
	}
	return nil
}

// advanceOpen tells the actor its host is open when that is owed, and else
// looks at the host: one that is gone or ended is lost.
func (m *Module) advanceOpen(ctx context.Context, w Workspace) error {
	if !w.Host.ReadyShown {
		return m.owedNotice(ctx, w)
	}
	prov := m.d.Provisioners[w.Host.Backend]
	if prov == nil {
		return domain.Internal("coding: no provisioner named "+w.Host.Backend+" on this node", nil)
	}
	// the key the host's token is made from is the environment's, and kept: one that was
	// rotated or erased since the host was made makes every token of a host made before it
	// another, so the host cannot be reached by this node, and is lost with the reason
	if _, hash, err := m.hostToken(ctx, w.Actor, w.Host.Generation); err != nil {
		return err
	} else if hash != w.Host.TokenSHA256 {
		return m.lose(ctx, w, hostKeyChanged, false)
	}
	// the look is also when a node that has not seen this workspace's processes
	// (another node's, started before this one) finds them: its read drops it
	// from the list when nothing runs
	m.watch(w.Actor, false)
	st, err := prov.Status(ctx, provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID})
	if err != nil {
		return err
	}
	unknown := false
	switch st.State {
	case provision.StateGone:
		return m.lose(ctx, w, m.hostGoneWords(w), false)
	case provision.StateStopped, provision.StateDiskOnly:
		return m.lose(ctx, w, hostEnded(st), false)
	case provision.StateUnknown:
		// the backend cannot say whether the host exists (a node just restarted, a session left alone
		// past the idle time it can be ended by): it is not lost, and its address is not read from a
		// status that has none. What the host's own daemon answers to the next request decides.
		unknown = true
	}
	if !unknown {
		field, ferr := hostFieldOf(st.Transport())
		if ferr != nil {
			return m.lose(ctx, w, domain.As(ferr).Reason, false)
		}
		if st.Endpoint != "" && field != w.Host.Endpoint {
			// a host started again may answer elsewhere than it did
			next, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) { h.Endpoint = field })
			if err != nil || !swapped {
				return err
			}
			w = next
		}
	}
	if w.State != StateOpen && w.State != StateForked && !m.capsOf(w.Host.Backend).KeepsDisk {
		// a workspace that ended with its work not saved, on a host that keeps no disk: the save is tried
		// again, and the host destroyed once it is whole
		return m.endClosedUnkept(ctx, w)
	}
	now := m.d.Clock.Now()
	if _, _, ok := m.recycleTimes(w.Host); ok {
		// the backend ends this host at a lifetime: saved and ended before it does
		done, err := m.recycle(ctx, w)
		if err != nil || done {
			return err
		}
		cur, err := m.d.Store.Get(ctx, w.Actor)
		if err != nil || cur.Host.State != HostOpen {
			return err
		}
		w = cur
	}
	next := now.Add(hostLook)
	if m.d.IdleStop > 0 {
		if !now.Before(m.idleDue(w.Host)) {
			stopped, err := m.idleStop(ctx, w)
			if err != nil || stopped {
				return err
			}
			// an operation, a process or a wait kept it: look again when it would be idle
			cur, err := m.d.Store.Get(ctx, w.Actor)
			if err != nil || cur.Host.State != HostOpen {
				return err
			}
			w = cur
		}
		if due := m.idleDue(w.Host); due.After(now) && due.Before(next) {
			next = due
		} else if !due.After(now) {
			next = now.Add(hostActiveEvery)
		}
	}
	if at, ok := m.lifeLook(now, w.Host); ok && at.Before(next) {
		next = at
	}
	_, _, err = m.setHost(ctx, w, func(h *HostPlacement) { h.NextAt = next })
	return err
}

// IdentifiedPoster is a Poster that can name the message it posts: a post
// made again under the same id lands nothing new.
type IdentifiedPoster interface {
	PostAs(ctx context.Context, s module.SessionRef, actor, messageID string, payload json.RawMessage) (seq int64, id string, err error)
}

// HostNoticeKind is the kind of the message that tells a workspace actor its
// host is open or lost (its own kind: a process notice says nothing of the
// host). The payload is {kind, host, generation, notice[, reason]}; the
// module's host method (MethodHost) answers it and is idempotent.
const HostNoticeKind = "coding.host"

// owedNotice tells the actor of w's host once. The notice is claimed by a
// SetHost (of two nodes that read the same row one wins, and only the winner
// posts), posted under an id made of the workspace, the host's generation
// and its state (a poster that takes one lands it once), and then the row
// says it was told. A claim that is not followed by that (the node died
// after posting, or the post failed) is taken again after noticeRetry: at
// least once across a crash, which the actor's handler absorbs, and exactly
// once otherwise. The row is never left due: the claim and the mark each
// set the next look.
func (m *Module) owedNotice(ctx context.Context, w Workspace) error {
	if w.Host.ReadyShown {
		return nil
	}
	now := m.d.Clock.Now()
	claimed, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) { h.NextAt = now.Add(noticeRetry) })
	if err != nil || !swapped {
		return err
	}
	if m.d.Post == nil {
		return domain.New(CodeRemote, "this node cannot post to a workspace").WithRetryable(false)
	}
	id := NoticeID(claimed)
	payload := map[string]any{"kind": HostNoticeKind, "host": noticeState(claimed.Host.State), "generation": claimed.Host.Generation, "notice": id}
	if claimed.Host.Reason != "" {
		payload["reason"] = claimed.Host.Reason
	}
	raw, _ := json.Marshal(payload)
	if p, ok := m.d.Post.(IdentifiedPoster); ok {
		_, _, err = p.PostAs(ctx, refOf(claimed), claimed.Actor, id, raw)
	} else {
		_, _, err = m.d.Post.Post(ctx, refOf(claimed), claimed.Actor, raw)
	}
	if err != nil {
		return err
	}
	_, _, err = m.setHost(ctx, claimed, func(h *HostPlacement) {
		h.ReadyShown, h.NextAt = true, now.Add(hostLook)
		if h.State == HostOpen {
			h.NextAt = m.openLook(now, *h)
		}
		if h.State == HostStopped {
			h.NextAt = now.Add(hostParked)
		}
		if h.State == HostLost && !destroyOwed(Workspace{Host: *h}) {
			h.NextAt = now.Add(hostParked)
		} else if h.State == HostLost {
			h.NextAt = now
		}
	})
	return err
}

// noticeState is the state a notice tells the actor of: a host that was stopped and did not
// come back is told as lost (the actor refuses what waits and sends the next operation to
// the module, which starts it again).
func noticeState(s HostState) string {
	if s == HostStopped {
		return string(HostLost)
	}
	return string(s)
}

// NoticeID is the id of the notice of w's host in its state and generation,
// and since when it has been in it: a host started again after a stop is open
// again, and that is another notice.
func NoticeID(w Workspace) string {
	return "host-notice:" + w.Actor + ":" + strconv.Itoa(w.Host.Generation) + ":" + string(w.Host.State) + ":" + strconv.FormatInt(w.Host.StateAt.UnixNano(), 10)
}
