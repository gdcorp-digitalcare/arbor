package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/workspace/engine"
)

// Hosts whose disk is not kept (provision.Capabilities.KeepsDisk false: a
// managed runtime that ends a session by itself, or a machine that is never
// stopped to be started again). Nothing on such a host outlives it but what the
// workspace's save pushed to its branch, so the life cycle of remote_life.go
// changes in four places and is the same everywhere else:
//
//   - An idle stop is "save, then destroy": the host is saved whole (a clean
//     save: the branch is on the remote and nothing was left out), the row goes
//     to stopped with nothing kept, the host is destroyed (owed by the row, as a
//     stop is), and the next operation is a rebuild from the saved branch, as a
//     lost host's is. A save that fails, was not asked or leaves paths out keeps
//     the host up: work that is not on the remote is never destroyed by the
//     node; it is tried again later, until the backend's own end takes the host.
//   - A host the backend ends at a maximum lifetime is saved and recycled, the
//     same way, before that lifetime (recycleMargin). A call in flight, a
//     held wait or a running process defers it, but never past the last safe
//     moment (recycleLastSafe): the save needs time, and the processes are ended
//     for it as a close ends them. A backend that ends the host first is a loss,
//     told as losses are, and the words say what the backend did.
//   - The node's idle stop must be able to fire before the backend's idle end:
//     a configuration where it cannot is refused at the boot (checkBackends).
//   - Opening a workspace on such a backend refuses a policy that never saves
//     (push is not branch): nothing could ever be preserved.

const (
	// recycleMargin is how long before the backend's maximum lifetime the node
	// begins to save and recycle a host. It covers the save (saveTimeout, with
	// the quiet of its processes first), the sweep's look (a host is looked at
	// at least this often while it nears its end) and the node's lease, with
	// room for a save that fails once and is tried again.
	recycleMargin = 15 * time.Minute
	// recycleLastSafe is how long before the maximum lifetime a recycle that was
	// deferred (a call in flight, a held wait, a running process) is done
	// whatever is in flight: the read of what is in use, the quiet of the
	// processes, one save, and nothing later.
	recycleLastSafe = saveTimeout + 3*hostStepTimeout
	// clockSkew is the safety margin added to both of the above for the
	// difference between clocks (this node's, another node's that took the
	// host's creation, the backend's). A host's lifetime is measured on the
	// clock of the node that made its row, taken before the provisioner was
	// asked and so before the backend's own count began: that errs early, which is
	// the safe way, and the skew beyond it is what this covers. It is a constant
	// of the module until a node flag names it.
	clockSkew = time.Minute
	// unkeptRetry is how long a host whose save failed or left paths out is
	// left alone before the node tries again to save and end it (a recycle's
	// retry never lands later than its last safe moment).
	unkeptRetry = 5 * time.Minute
)

// The reasons of a host whose disk is not kept: on the row of the host that was
// saved and destroyed, while a new one is built from the branch, and on the
// first open of that new host.
const (
	hostIdleUnkeptReason = "the host was saved and ended because nobody was using it; this backend does not keep a host's disk"
	hostRecycledReason   = "the host was saved and ended before the backend's maximum lifetime would have ended it; this backend does not keep a host's disk"
	// hostRecycledForcedReason is a recycle done at the last safe moment with a call, a wait or a
	// process in use: what that was doing may not be in the save.
	hostRecycledForcedReason = "the host was saved and ended at the last safe moment before the backend's maximum lifetime, with a call or a process in use; this backend does not keep a host's disk"
	hostUnkeptRebuildReason  = "the host is being built again from the saved branch"
	// the same two, for a host that was ended with something in use
	hostUnkeptRebuildForcedReason = "the host is being built again from the saved branch, after it was ended with something in use"
	hostUnkeptRebuiltForcedReason = "the host was built again from the saved branch, after it was ended with something in use"
	hostUnkeptRebuiltReason       = "the host was built again from the saved branch"
)

// CodeUnkeptNoSave refuses to open a workspace on a backend that keeps no
// host disk when its policy never saves: the node's backend against the
// environment's repository push.
const CodeUnkeptNoSave = "conflict.coding_host_unsaved"

// capsOf is what the backend named says its hosts are like: Docker's truth for
// a backend the node has none of (that refusal is another's to make).
func (m *Module) capsOf(backend string) provision.Capabilities {
	if p := m.d.Provisioners[backend]; p != nil {
		return p.Capabilities()
	}
	return provision.DockerCapabilities()
}

// idleCushion is the worst case from the moment a host is idle to the moment it is saved and ended:
// the read of what is in use, the quiet of its processes (two reads and the kills), the save, the sweep's
// interval and the lease a pass waits for. The node's idle stop must be this far ahead of a backend's own
// idle end.
func idleCushion(d Deps) time.Duration {
	return saveTimeout + 3*hostStepTimeout + d.ReconcileEvery + hostLease
}

// checkBackends refuses, at the boot, a node whose backends' capabilities do
// not fit its own configuration: capabilities that are incoherent, a backend
// that ends an idle host before the node's idle stop would, and a maximum
// lifetime too short to save and recycle a host in. The error names the figures
// and the arithmetic.
func checkBackends(d Deps) error {
	for name, p := range d.Provisioners {
		c := p.Capabilities()
		if err := c.Validate(); err != nil {
			return domain.Invalid("the host backend "+name+" says its hosts are not coherent: "+domain.As(err).Reason, domain.FieldDetail("coding.workspace.provisioner", "invalid", name))
		}
		if c.IdleEndsBy > 0 {
			cushion := idleCushion(d)
			sum := fmt.Sprintf("a save takes up to %s (its timeout), the quiet of the processes up to %s, a sweep up to %s and a lease %s: %s in all",
				saveTimeout, 3*hostStepTimeout, d.ReconcileEvery, hostLease, cushion)
			switch {
			case d.IdleStop < 0:
				return domain.New(CodeIdleStop, fmt.Sprintf("the host backend %s ends an idle host by itself after %s, and this node never stops an idle one (the idle stop is off): without it a host is ended by the backend with nothing saved; set --coding-host-idle-stop below %s (%s)",
					name, c.IdleEndsBy, c.IdleEndsBy-cushion, sum)).WithRetryable(false).
					WithDetails(domain.FieldDetail("coding_host_idle_stop", "conflict", "off, and the backend ends an idle host after "+c.IdleEndsBy.String()))
			case d.IdleStop+cushion >= c.IdleEndsBy:
				return domain.New(CodeIdleStop, fmt.Sprintf("the host backend %s ends an idle host by itself after %s, and this node stops an idle host after %s (--coding-host-idle-stop); %s, so %s + %s = %s is not before %s: its idle stop cannot fire before the backend's; set --coding-host-idle-stop below %s, or raise the backend's idle timeout",
					name, c.IdleEndsBy, d.IdleStop, sum, d.IdleStop, cushion, d.IdleStop+cushion, c.IdleEndsBy, c.IdleEndsBy-cushion)).WithRetryable(false).
					WithDetails(domain.FieldDetail("coding_host_idle_stop", "conflict", fmt.Sprintf("%s, and the backend ends an idle host after %s", d.IdleStop, c.IdleEndsBy)))
			}
		}
		if c.MaxLifetime > 0 && c.MaxLifetime <= recycleMargin+clockSkew {
			return domain.New(CodeIdleStop, fmt.Sprintf("the host backend %s ends a host after %s whatever it is doing, and the node needs %s before that to save and recycle it (%s margin + %s for the clocks): its hosts would live for no time",
				name, c.MaxLifetime, recycleMargin+clockSkew, recycleMargin, clockSkew)).WithRetryable(false).
				WithDetails(domain.FieldDetail("max_lifetime", "conflict", c.MaxLifetime.String()))
		}
	}
	return nil
}

// CodeIdleStop refuses a node whose idle stop and a backend's own ends of a host
// do not fit (the boot's check, checkBackends).
const CodeIdleStop = "conflict.coding_host_idle_stop"

// unkeptRefusal is the refusal to open a workspace whose work could never be
// preserved on a backend that keeps no disk.
func unkeptRefusal(backend string, push string) error {
	return domain.New(CodeUnkeptNoSave, "the host backend "+backend+" does not keep a host's disk: when the host ends (idle, or at the backend's own lifetime), only what was saved (to the workspace's save ref) or pushed to its branch survives, "+
		"and this workspace's repository push is "+push+" (coding.repo.<alias>.push), so nothing it did could ever be preserved; set it to branch, or open the workspace on a backend that keeps a disk").
		WithRetryable(false).WithDetails(domain.FieldDetail("coding.repo.push", "conflict", "branch is required on a backend that keeps no host disk (it is "+push+")"))
}

// recycleTimes are when a host that the backend ends by lifetime is first
// recycled and the last moment it is done whatever is in flight; ok false
// where the backend has no lifetime.
func (m *Module) recycleTimes(h HostPlacement) (soft, hard time.Time, ok bool) {
	c := m.capsOf(h.Backend)
	if c.MaxLifetime <= 0 || h.CreatedAt.IsZero() {
		return time.Time{}, time.Time{}, false
	}
	end := h.CreatedAt.Add(c.MaxLifetime)
	return end.Add(-recycleMargin - clockSkew), end.Add(-recycleLastSafe - clockSkew), true
}

// lifeLook is the soonest the sweep must look at an open host for its
// recycle: when it becomes due, then at least each minute until it is done.
func (m *Module) lifeLook(now time.Time, h HostPlacement) (time.Time, bool) {
	soft, hard, ok := m.recycleTimes(h)
	if !ok {
		return time.Time{}, false
	}
	switch {
	case now.Before(soft):
		return soft, true
	case now.Before(hard):
		return minTime(now.Add(hostActiveEvery), hard), true
	}
	return now.Add(hostActiveEvery), true
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// gated says a failed attempt to save and end w's host is still being waited out on this node
// (unkeptRetry): the attempt is not made again before. In memory: a node that restarts, or another
// node, may try sooner, and a try is one save.
func (m *Module) gated(actor string) bool {
	m.amu.Lock()
	defer m.amu.Unlock()
	at, ok := m.retryAt[actor]
	return ok && m.d.Clock.Now().Before(at)
}

func (m *Module) gateUntil(actor string, at time.Time) {
	m.amu.Lock()
	m.retryAt[actor] = at
	m.amu.Unlock()
}

func (m *Module) ungate(actor string) {
	m.amu.Lock()
	delete(m.retryAt, actor)
	m.amu.Unlock()
}

// inUseNow says something is in use on the actor's host right now: the row read now, and what it says.
func (m *Module) inUseNow(ctx context.Context, actor string) (bool, error) {
	cur, err := m.d.Store.Get(ctx, actor)
	if err != nil {
		return false, err
	}
	return m.inUseRow(ctx, cur)
}

// inUseRow says something is in use on the host of the row given, read at this moment and not from a
// throttled stamp: a call running on this node (exact), a call in flight by the row's bound (other nodes'),
// a held wait or a running process. The end that follows swaps the version of the same row.
func (m *Module) inUseRow(ctx context.Context, cur Workspace) (bool, error) {
	if m.inFlight(cur.Actor) {
		return true, nil
	}
	if cur.Host.Deadline.After(m.d.Clock.Now()) {
		return true, nil
	}
	return m.inUse(ctx, cur)
}

// recycleDue says it is time to save and end w's host for the backend's
// lifetime: past the soft time when nothing is in use, past the last safe
// moment whatever is. A failed attempt is waited out (gated), the one at the last
// safe moment included: there is no later one, since the backend ends the host.
func (m *Module) recycleDue(ctx context.Context, w Workspace) (due, atLastSafe, busy bool, err error) {
	soft, hard, ok := m.recycleTimes(w.Host)
	if !ok {
		return false, false, false, nil
	}
	now := m.d.Clock.Now()
	if now.Before(soft) || m.gated(w.Actor) {
		return false, false, false, nil
	}
	busy, err = m.inUseNow(ctx, w.Actor)
	if !now.Before(hard) {
		return true, true, busy, err
	}
	return !busy, false, busy, err
}

// endUnkept saves w's open host whole and ends it when the backend keeps no
// disk: the row is swapped to stopped for reason, owing the host's destruction
// (advanceStopped does it and repeats it), and the daemon's caller is let go.
// True when the host was ended. A save that failed, was not asked or was not whole
// ends nothing: the work that is not on the remote is never destroyed by the node,
// and the attempt is made again at retryAt (a recycle's never later than its last
// safe moment). forced says the end is at the last safe moment, whatever is in use;
// anything else ends the host only if nothing is in use when the save is done, read
// again then, and nothing touched it after the save.
func (m *Module) endUnkept(ctx context.Context, w Workspace, reason, forcedReason, why string, forced, wasBusy bool, retryAt time.Time, stillDue func(Workspace) bool) (bool, error) {
	s, err := m.saveHost(ctx, w, why)
	if err == nil && s != nil && s.Emptied {
		// the host's machine ended and came back empty: it was taken through the path of a lost host, and no failed
		// save is counted against it
		return true, nil
	}
	if err != nil || !savedWhole(s) {
		cause := "its save was not asked"
		switch {
		case err != nil:
			cause = err.Error()
		case s != nil && s.Why != "":
			cause = s.Why
		case s != nil && s.Asked:
			cause = fmt.Sprintf("its save was not whole (%d paths left out, %d changed while it was made)", s.Left.Total, s.Result.ChangedDuring)
		}
		m.d.Logger.WarnContext(ctx, "coding: a workspace on a host whose disk is not kept could not be saved whole, so its host is kept and tried again; the backend's own end may take it first",
			slog.String("workspace", w.Actor), slog.String("why", cause))
		m.gateUntil(w.Actor, retryAt)
		m.noteUnsaved(ctx, w, cause, time.Time{})
		return false, nil
	}
	m.clearUnsaved(ctx, w)
	// the row as it is now: an operation that came while the save was made wrote its time
	cur, err := m.d.Store.Get(ctx, w.Actor)
	if err != nil {
		return false, err
	}
	if cur.Host.State != HostOpen || cur.State != StateOpen || !stillDue(cur) {
		return false, nil
	}
	busy := wasBusy
	if !forced {
		// what is in use is read at this moment, and the save must be the last thing that happened to the
		// host: a call that finished after it wrote its time (the row's ActiveAt) and is not in the save
		if cur.Host.SavedAt.Before(cur.Host.ActiveAt) {
			return false, nil
		}
		if now, err := m.inUseRow(ctx, cur); err != nil || now {
			return false, err
		}
	}
	if busy || cur.Host.SavedAt.Before(cur.Host.ActiveAt) {
		// ended with something in use or used after the save: said so to the agent
		reason = forcedReason
	}
	now := m.d.Clock.Now()
	next, swapped, err := m.setHost(ctx, cur, func(h *HostPlacement) {
		h.State, h.StateAt, h.Reason, h.ReadyShown, h.NextAt, h.Endpoint = HostStopped, now, reason, true, now, ""
		h.Deadline = time.Time{}
	})
	if err != nil || !swapped {
		return false, err
	}
	m.ungate(w.Actor)
	m.rmu.Lock()
	if c := m.daemons[w.Actor]; c != nil {
		_ = c.d.Close()
		delete(m.daemons, w.Actor)
	}
	m.rmu.Unlock()
	m.amu.Lock()
	delete(m.active, w.Actor)
	m.amu.Unlock()
	// owed by the row from the swap on: advanceStopped repeats what fails here
	return true, m.advanceStopped(ctx, next)
}

// savedWhole says the save carried the whole of the workspace, by the daemon's own facts and not by
// one boolean: the branch is on the remote, nothing was left out, nothing changed while it was made.
func savedWhole(s *hostSave) bool {
	return s.Clean() && s.Result.BranchSaved && s.Result.LeftOutTotal == 0 && len(s.Result.LeftOut) == 0 && s.Result.ChangedDuring == 0
}

// recycle saves and ends w's host before the backend's lifetime does. A host
// in use (a call, a wait, a process) is left until the last safe moment.
func (m *Module) recycle(ctx context.Context, w Workspace) (bool, error) {
	due, forced, busy, err := m.recycleDue(ctx, w)
	if err != nil || !due {
		return false, err
	}
	soft, hard, _ := m.recycleTimes(w.Host)
	now := m.d.Clock.Now()
	retryAt := minTime(now.Add(unkeptRetry), hard)
	if !now.Before(hard) {
		retryAt = w.Host.CreatedAt.Add(m.capsOf(w.Host.Backend).MaxLifetime) // no later attempt: the backend ends the host
	}
	return m.endUnkept(ctx, w, hostRecycledReason, hostRecycledForcedReason, "the host is being recycled before the backend ends it", forced, busy, retryAt, func(cur Workspace) bool {
		return !m.d.Clock.Now().Before(soft)
	})
}

// hostGoneWords is why a host that the provisioner says is gone is lost, when
// the backend ends hosts itself: at its lifetime or by its idle timer. The
// agent's notice then says what was saved (restoredText), so the reason says
// only what happened.
func (m *Module) hostGoneWords(w Workspace) string {
	c := m.capsOf(w.Host.Backend)
	now := m.d.Clock.Now()
	if c.MaxLifetime > 0 && !w.Host.CreatedAt.IsZero() && !now.Before(w.Host.CreatedAt.Add(c.MaxLifetime)) {
		return "the backend ended the host at its maximum lifetime of " + c.MaxLifetime.String() + " before it could be recycled"
	}
	if c.IdleEndsBy > 0 {
		return "the host is gone: the backend may have ended it (it ends an idle host after " + c.IdleEndsBy.String() + ")"
	}
	return "the host is gone"
}

// rebuildReasons: whether a provisioning host's reason says it is a rebuild,
// and the reason its first open carries so the notice can say what happened.
func rebuilding(reason string) bool {
	return reason == hostRebuildReason || reason == hostUnkeptRebuildReason || reason == hostUnkeptRebuildForcedReason
}

func rebuiltReasonOf(reason string) string {
	switch reason {
	case hostRebuildReason:
		return hostRebuiltReason
	case hostUnkeptRebuildReason:
		return hostUnkeptRebuiltReason
	case hostUnkeptRebuildForcedReason:
		return hostUnkeptRebuiltForcedReason
	}
	return ""
}

// endedUnkept says reason is the one of a host the node saved and ended.
func endedUnkept(reason string) bool {
	return reason == hostIdleUnkeptReason || reason == hostRecycledReason || reason == hostRecycledForcedReason
}

// endClosedUnkept tries again to save the host of a workspace that ended with its work not saved, on
// a backend that keeps no disk: where the save is whole the host is destroyed (the end of a close), and
// where it is not it is tried again in unkeptRetry, until the backend ends the host or the keep is out.
func (m *Module) endClosedUnkept(ctx context.Context, w Workspace) error {
	now := m.d.Clock.Now()
	if !m.gated(w.Actor) {
		s, err := m.saveHost(ctx, w, "the workspace ended")
		if err == nil && s != nil && s.Emptied {
			return nil // the host's machine came back empty: it was ended, and there is nothing to save or to retry
		}
		if err == nil && savedWhole(s) {
			return m.endHost(ctx, w)
		}
		m.gateUntil(w.Actor, now.Add(unkeptRetry))
		cause := "its save was not asked"
		switch {
		case err != nil:
			cause = domain.As(err).Reason
		case s != nil && s.Why != "":
			cause = s.Why
		case s != nil && s.Asked:
			cause = fmt.Sprintf("%d paths left out, %d changed while it was made", s.Left.Total, s.Result.ChangedDuring)
		}
		m.noteUnsaved(ctx, w, cause, w.ClosedAt)
	}
	cur, err := m.d.Store.Get(ctx, w.Actor)
	if err != nil || cur.Host.State != HostOpen {
		return err
	}
	at := now.Add(unkeptRetry)
	_, _, err = m.setHost(ctx, cur, func(h *HostPlacement) { h.NextAt = at })
	return err
}

// ---- a destroy that keeps failing -------------------------------------------------------------------

// destroyGiveUp is how long the node keeps trying to remove the host it saved and ended, before an
// operation that needs a new host is let build one beside it. The old host is then left to the orphan
// sweep (its generation label is an earlier one than the row's, so it is nobody's), and its handle is
// never used again: a host's handle is its own on a backend that keeps no disk.
const destroyGiveUp = 30 * time.Minute

// destroyFailed notes a destroy of the host a row owes that failed: the first failure begins the bound
// (the row's Deadline, which a stopped host has no other use for) and is logged once.
func (m *Module) destroyFailed(ctx context.Context, w Workspace, err error) error {
	m.oweDestroy(ctx, w, err)
	if w.Host.Deadline.IsZero() {
		giveUp := m.d.Clock.Now().Add(destroyGiveUp)
		if _, swapped, serr := m.setHost(ctx, w, func(h *HostPlacement) { h.Deadline = giveUp }); serr == nil && swapped {
			m.d.Logger.WarnContext(ctx, "coding: the host of a workspace that was saved and ended could not be destroyed; it is tried again, and after the bound a new host is built beside it and the old one left to the orphan sweep",
				slog.String("workspace", w.Actor), slog.String("host", w.Host.ID), slog.Time("until", giveUp), slog.Any("error", err))
		}
	}
	return err
}

// destroyPending is the refusal of an operation that needs a new host while the previous one could not be
// removed yet: retryable, naming what it waits for and until when at the latest.
func destroyPending(w Workspace, cause error) error {
	why := ""
	if de := domain.As(cause); de != nil && de.Reason != "" {
		why = " (" + de.Reason + ")"
	}
	by := "when it is removed"
	if !w.Host.Deadline.IsZero() {
		by = "when it is removed, or at " + w.Host.Deadline.UTC().Format(time.RFC3339) + " at the latest"
	}
	return provision.Unavailable("the workspace's previous host could not be removed yet"+why+": a new host is built from the saved branch "+by+"; send the operation again in a moment", nil).
		WithDetails(domain.FieldDetail("host_state", string(HostStopped), "the previous host is being removed"))
}

// finishOwedDestroy does the destroy a stopped, saved-and-ended row still owes, before a new host is
// built: the row as it is after (ID forgotten), or a refusal. A destroy that fails backs off on the row
// (NextAt, growing with the time it has failed, between destroyFloor and destroyCeiling), and an
// operation that comes inside the backoff is refused without asking the backend again. Past the bound
// (destroyGiveUp) the build goes ahead and the old host is left to the orphan sweep.
func (m *Module) finishOwedDestroy(ctx context.Context, w Workspace) (Workspace, error) {
	now := m.d.Clock.Now()
	failing := !w.Host.Deadline.IsZero()
	if failing && !now.Before(w.Host.Deadline) {
		m.d.Logger.WarnContext(ctx, "coding: a new host is built beside the previous one, which could not be destroyed in its bound; the orphan sweep ends it",
			slog.String("workspace", w.Actor), slog.String("previous_host", w.Host.ID))
		return w, nil
	}
	if failing && w.Host.NextAt.After(now) {
		return w, destroyPending(w, nil)
	}
	err := m.advanceStopped(ctx, w)
	cur, gerr := m.d.Store.Get(ctx, w.Actor)
	if gerr != nil {
		return w, gerr
	}
	if cur.Host.State != HostStopped || cur.Host.ID == "" {
		return cur, nil
	}
	if err == nil {
		return cur, destroyPending(cur, nil)
	}
	// still owed: back off on the row, and say so
	first := cur.Host.Deadline.Add(-destroyGiveUp)
	if cur.Host.Deadline.IsZero() {
		first = now
	}
	delay := min(max(now.Sub(first)/2, destroyFloor), destroyCeiling)
	at := now.Add(delay)
	_, _, _ = m.setHost(ctx, cur, func(h *HostPlacement) { h.NextAt = at })
	return cur, destroyPending(cur, err)
}

const (
	destroyFloor   = 10 * time.Second
	destroyCeiling = 5 * time.Minute
)

// ---- a host whose save never succeeds ----------------------------------------------------------------

// What a host whose saves keep failing says on its row, as fields of the placement (SaveFailures, SaveCause,
// EndsBy; the columns host_save_failures, host_save_cause, host_ends_by): the count of the saves that were
// not whole since the last whole one, the last cause (the daemon's own words, cut to MaxSaveCause, kept as
// text and never read back by the node) and when the host ends at the latest. They are written by the
// row's version swap, so a node that loses a swap reads the winner's and tries again, and they are said by
// the status of the workspace and the close's reply; a Warn is logged when the failure begins or its cause
// changes, never at each try.

// cutCause is the daemon's words, bounded.
func cutCause(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) > MaxSaveCause {
		s = strings.ToValidUTF8(s[:MaxSaveCause], "")
	}
	return s
}

// endsBy is when w's host ends at the latest: the backend's lifetime, the keep of a closed workspace,
// whichever is first; zero where the backend decides.
func (m *Module) endsBy(w Workspace, closedAt time.Time) time.Time {
	var by time.Time
	if c := m.capsOf(w.Host.Backend); c.MaxLifetime > 0 && !w.Host.CreatedAt.IsZero() {
		by = w.Host.CreatedAt.Add(c.MaxLifetime)
	}
	if !closedAt.IsZero() {
		if k := closedAt.Add(PolicyOf(w).keepFor()); by.IsZero() || k.Before(by) {
			by = k
		}
	}
	return by
}

func endsWords(by time.Time) string {
	if by.IsZero() {
		return "when the backend ends it"
	}
	return "at " + by.UTC().Format(time.RFC3339) + " at the latest"
}

// noteUnsaved records on the row that a save of w's host was not whole, and in the log. A swap that is lost is
// read again (up to three times: the row changes at most with a call's stamp); one that stays lost is
// logged, never silent.
func (m *Module) noteUnsaved(ctx context.Context, w Workspace, cause string, closedAt time.Time) {
	cause = cutCause(cause)
	for try := 0; try < 3; try++ {
		cur, err := m.d.Store.Get(ctx, w.Actor)
		if err != nil || cur.Host.State != HostOpen || !cur.Host.ReadyShown || cur.Host.Generation != w.Host.Generation {
			return
		}
		by := m.endsBy(cur, closedAt)
		n := cur.Host.SaveFailures + 1
		changed := n == 1 || cur.Host.SaveCause != cause
		_, swapped, err := m.setHost(ctx, cur, func(h *HostPlacement) { h.SaveFailures, h.SaveCause, h.EndsBy = n, cause, by })
		if err != nil {
			return
		}
		if swapped {
			if changed {
				m.d.Logger.WarnContext(ctx, "coding: a workspace's host holds work that could not be saved; it is tried again until it is whole or the host ends",
					slog.String("workspace", w.Actor), slog.Int("failed_saves", n), slog.String("why", cause), slog.String("host_ends", endsWords(by)))
			}
			return
		}
	}
	m.d.Logger.WarnContext(ctx, "coding: the row of a workspace whose save was not whole kept changing, so the failure was not written to it",
		slog.String("workspace", w.Actor), slog.String("why", cause))
}

// clearUnsaved takes the facts off the row of a host whose save is whole.
func (m *Module) clearUnsaved(ctx context.Context, w Workspace) {
	for try := 0; try < 3; try++ {
		cur, err := m.d.Store.Get(ctx, w.Actor)
		if err != nil || cur.Host.SaveFailures == 0 {
			return
		}
		if _, swapped, err := m.setHost(ctx, cur, func(h *HostPlacement) { h.SaveFailures, h.SaveCause, h.EndsBy = 0, "", time.Time{} }); err != nil || swapped {
			return
		}
	}
}

// unsavedSentence is the row's facts as one sentence for the agent.
func unsavedSentence(h HostPlacement) string {
	return fmt.Sprintf("Unsaved work sits on this host: its last %d saves were not whole (%s); the host ends %s, and what is not in a save or on the branch is lost with it.",
		h.SaveFailures, h.SaveCause, endsWords(h.EndsBy))
}

// unsavedOnStatus adds to a status reply that unsaved work sits on a host that ends by a stated time.
func (m *Module) unsavedOnStatus(w Workspace, r engine.Reply) engine.Reply {
	if w.Host.SaveFailures == 0 {
		return r
	}
	var res map[string]any
	if json.Unmarshal(r.Result, &res) != nil || res == nil {
		return r
	}
	text, _ := res["text"].(string)
	note := unsavedSentence(w.Host)
	if text != "" {
		note = text + "\n" + note
	}
	res["text"] = note
	res["unsaved_on_host"] = true
	r.Result = mustJSON(res)
	return r
}

// ---- the destroys that are owed -----------------------------------------------------------------------

// owedKeep is how long a debt is kept where the backend states no lifetime for the host.
const owedKeep = 7 * 24 * time.Hour

// oweDestroy keeps the debt of a host the backend would not destroy, on a backend that cannot list its hosts:
// whatever becomes of the row, the node asks again (retryOwedDestroys) until it is done or the host's own end
// has passed.
func (m *Module) oweDestroy(ctx context.Context, w Workspace, cause error) {
	if !m.capsOf(w.Host.Backend).CannotList || w.Host.ID == "" {
		return
	}
	now := m.d.Clock.Now()
	ends := now.Add(owedKeep)
	if c := m.capsOf(w.Host.Backend); c.MaxLifetime > 0 && !w.Host.CreatedAt.IsZero() {
		ends = w.Host.CreatedAt.Add(c.MaxLifetime)
	}
	if !ends.After(now) {
		return // the host's own end has passed: nothing is owed, the backend has ended it
	}
	reason := ""
	if de := domain.As(cause); de != nil {
		reason = de.Reason
	}
	err := m.d.Store.OweDestroy(ctx, OwedDestroy{Backend: w.Host.Backend, Handle: w.Host.ID, Actor: w.Actor, Session: w.Session, Generation: w.Host.Generation,
		FirstFailure: now, NextAttempt: now.Add(destroyFloor), EndsBy: ends, Cause: cutCause(reason)})
	if err != nil {
		m.d.Logger.WarnContext(ctx, "coding: a destroy that failed could not be kept as a debt; the host is left to its backend's end",
			slog.String("workspace", w.Actor), slog.String("host", w.Host.ID), slog.Any("error", err))
	}
}

// retryOwedDestroys asks again for each destroy that is owed and due, with a backoff that grows with the
// attempts (destroyFloor to destroyCeiling); a debt is dropped, with a Warn naming the host, when it is done
// or when the host's own end has passed.
func (m *Module) retryOwedDestroys(ctx context.Context) {
	now := m.d.Clock.Now()
	due, err := m.d.Store.DueDestroys(ctx, now, owedBatch)
	if err != nil {
		m.d.Logger.WarnContext(ctx, "coding: the destroys that are owed could not be read", slog.Any("error", err))
		return
	}
	for _, o := range due {
		if ctx.Err() != nil {
			return
		}
		prov := m.d.Provisioners[o.Backend]
		if prov == nil {
			continue // another node's backend: it asks
		}
		if !o.EndsBy.IsZero() && now.After(o.EndsBy) {
			m.d.Logger.WarnContext(ctx, "coding: a host that could not be destroyed has passed the end its backend states for it; the debt is dropped",
				slog.String("backend", o.Backend), slog.String("host", o.Handle), slog.String("workspace", o.Actor), slog.Int("attempts", o.Attempts), slog.String("last_cause", o.Cause))
			_ = m.d.Store.DestroyDone(ctx, o.Backend, o.Handle)
			continue
		}
		step, cancel := context.WithTimeout(ctx, hostStepTimeout)
		derr := prov.Destroy(step, provision.HostRef{Backend: o.Backend, ID: o.Handle})
		cancel()
		if derr == nil {
			_ = m.d.Store.DestroyDone(ctx, o.Backend, o.Handle)
			continue
		}
		delay := destroyFloor << min(o.Attempts, 6)
		if delay > destroyCeiling {
			delay = destroyCeiling
		}
		cause := ""
		if de := domain.As(derr); de != nil {
			cause = de.Reason
		}
		_ = m.d.Store.DestroyAttempted(ctx, o.Backend, o.Handle, now.Add(delay), cutCause(cause))
	}
}

// owedBatch is the most debts one pass asks again for.
const owedBatch = 20
