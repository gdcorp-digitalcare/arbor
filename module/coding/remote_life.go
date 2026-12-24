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
	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/workspace/engine"
)

// A host's life after it is open (docs/2026-12-15-design-remote-workspaces.md
// §7): an idle host is saved and stopped keeping its disk, the next operation
// starts it again, and a host that was lost is built again from the branch its
// workspace's last save left on the remote.
//
// Idle stop. A workspace whose host has had no operation, no held wait and no
// running process for Deps.IdleStop is saved where the policy allows a save
// (remote_save.go) and its host stopped through the provisioner, its disk
// kept; the row goes to stopped. The look that finds a host idle is the
// sweep's (advanceOpen), under the node's lease on the row; the move is a swap
// on the row's version read after the save, so an operation that arrived while
// the save was made (it writes the row's last-active time) makes the swap
// lose and the host stays. The stop is done after the swap: a node that lost
// the swap stops nothing, and a stop that did not happen (the node died, the
// provisioner refused) is owed by the row (advanceStopped repeats it).
//
// What the row's last-active time is. An operation reaches the node's module,
// which writes the time to the row at most once a minute per workspace per
// node (hostActiveEvery); an operation another node served within the last
// minute may not be in the row yet, so a host is never stopped for being idle
// for less than a few minutes' worth of that, and a stop checks the row again
// after its save. A running process or a held wait is activity whatever the
// time says.
//
// Restart. The first operation after a stop finds the host stopped: it swaps
// the row to provisioning (the same generation, the host's handle kept) and
// answers CodeHostStarting, which the workspace actor takes as "queue this
// until the host's notice" (sdk/src/workspace.ts), so to the agent the first
// call after an idle stop is slow and nothing else. The sweep then starts the
// host through the provisioner (its endpoint may have changed), tells its
// daemon the setup again if it asks, and posts the notice, as for any host
// that is being made. A token is the host's for its generation and is derived
// again on the node, so none is rotated.
//
// Loss and rebuild. A host that was lost keeps its row and its disk; the next
// operation swaps the row to provisioning at the next generation, and the sweep
// provisions a host (destroying the earlier one's disk, which the provisioner
// refuses to leave beside a new host) and tells its daemon the same setup with
// existing_branch open: the tree opens at the head of the ref the last save
// pushed (the workspace's save ref on a backend that keeps no disk, else its branch). What the daemon says it restored, and what a save never carries, is
// said to the agent once, in the notice's reply (restoredText); a workspace
// that was never saved says it was not, plainly.

const (
	// DefaultIdleStop is how long a host is left running with nobody using it
	// (a node flag at turn-on).
	DefaultIdleStop = 30 * time.Minute
	// hostActiveEvery bounds how often a node writes a workspace's last-active
	// time to its row: one store write a minute per workspace, however many
	// operations it serves.
	hostActiveEvery = time.Minute
)

// The reasons a row carries while its host is started or built again, and
// that it was stopped when idle.
const (
	hostRestartReason = "the host is being started again after it was stopped"
	hostRebuildReason = "the host is being built again after it was lost"
	hostIdleReason    = "the host was stopped because nobody was using it"
	// hostRebuiltReason is on a host's row from its first open after it was built again to its next
	// change of state: the notice of that open says what the tree is, and no later open of the
	// generation (an idle stop and a start) says anything of a loss.
	hostRebuiltReason = "the host was built again after it was lost"
)

// rebuildRetryAfter is the least time between two builds of a host that did not come up: a
// workspace whose host cannot be built is not given a new generation by every operation.
const rebuildRetryAfter = 5 * time.Minute

// callBound is how long an operation that has begun on a host is taken to be in flight: the
// idle stop waits that long (the row's Deadline, for an open host) past the operation's start
// (a host's own bound on a call is shorter; a shell's configured ceiling, where longer, is used).
const callBound = 3 * time.Minute

// idleDue is when an open host with this row is idle: the idle time after its last use, and not
// before the end of the calls that were in flight (Deadline).
func (m *Module) idleDue(h HostPlacement) time.Time {
	last := h.ActiveAt
	if last.IsZero() {
		last = h.StateAt
	}
	due := last.Add(m.d.IdleStop)
	if h.Deadline.After(due) {
		due = h.Deadline
	}
	return due
}

// inFlightFor is how long an operation on w's host is taken to be running.
func inFlightFor(w Workspace) time.Duration {
	d := callBound
	if s := PolicyOf(w).Shell; s != nil && s.MaxTimeout > 0 && time.Duration(s.MaxTimeout) > d {
		d = time.Duration(s.MaxTimeout)
	}
	return d
}

// CodeHostStarting is what an operation is answered when its workspace's host
// is stopped or lost and the operation has started it again or built it
// anew: not retryable (the call is not to be sent again), and the workspace
// actor keeps the operation until the host's notice and then runs it.
const CodeHostStarting = "unavailable.workspace_host.starting"

func hostStarting(w Workspace, why string) error {
	return domain.New(CodeHostStarting, "the workspace's host is "+why+": the operation waits for it").WithRetryable(false).
		WithDetails(domain.FieldDetail("host_state", string(HostProvisioning), why))
}

// openLook is when an open host is next looked at: at the latest in hostLook,
// sooner when it would be idle by then.
func (m *Module) openLook(now time.Time, h HostPlacement) time.Time {
	next := now.Add(hostLook)
	if at, ok := m.lifeLook(now, h); ok && at.Before(next) {
		next = at
	}
	if m.d.IdleStop <= 0 {
		return next
	}
	if due := m.idleDue(h); due.Before(next) {
		next = due
	}
	if next.Before(now) {
		next = now
	}
	return next
}

// touch records that an operation reached w's open host: the last use is now and the call is
// taken to be in flight for its bound (the row's Deadline, which no open host otherwise uses),
// in memory at once and in the row at most once in hostActiveEvery. A write that loses its swap
// is another change of the row (a stop, a notice): the time is written by the next operation.
func (m *Module) touch(ctx context.Context, w Workspace) {
	if w.Host.State != HostOpen {
		return
	}
	now := m.d.Clock.Now()
	m.amu.Lock()
	if last, ok := m.active[w.Actor]; ok && now.Sub(last) < hostActiveEvery {
		m.amu.Unlock()
		return
	}
	m.active[w.Actor] = now
	m.amu.Unlock()
	until := now.Add(inFlightFor(w))
	_, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) { h.ActiveAt, h.Deadline = now, until })
	if err != nil || !swapped {
		m.amu.Lock()
		delete(m.active, w.Actor)
		m.amu.Unlock()
	}
}

// busyFor makes w's open host busy for d from now (a call held for a person's approval is
// in flight until it times out): the idle stop waits.
func (m *Module) busyFor(ctx context.Context, ws Workspace, d time.Duration) {
	if !ws.Host.Remote() {
		return // a local workspace has no host to keep: nothing is read or written
	}
	now := m.d.Clock.Now()
	key := "held:" + ws.Actor
	m.amu.Lock()
	if last, ok := m.active[key]; ok && now.Sub(last) < hostActiveEvery {
		m.amu.Unlock()
		return
	}
	m.active[key] = now
	m.amu.Unlock()
	until := now.Add(d)
	for try := 0; try < 2; try++ {
		w, err := m.d.Store.Get(ctx, ws.Actor)
		if err != nil || w.Host.State != HostOpen || !until.After(w.Host.Deadline) {
			return
		}
		if _, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) { h.Deadline = until }); err == nil && swapped {
			return
		}
	}
	// not written: the next hold writes it
	m.amu.Lock()
	delete(m.active, key)
	m.amu.Unlock()
}

// revive is what an operation does before it runs on w's host: nothing for an
// open host; for a stopped host it swaps the row to provisioning so that the
// sweep starts it, and for a lost one that held work it swaps the row to the
// next generation so that the sweep builds a host anew. Either answers
// CodeHostStarting: the operation is the actor's to keep until the notice.
// Of two nodes that swap the same row one wins and the other reads its row.
func (m *Module) revive(ctx context.Context, w Workspace) (Workspace, error) {
	return m.reviveTries(ctx, w, reviveSwapTries)
}

// reviveSwapTries is how many times an operation that loses the swap asking for its host reads the row again and
// swaps once more, while the row is still stopped or lost: another writer touched it (a pass parking it, a bound
// written), which is no reason to refuse the call as a host that will not come.
const reviveSwapTries = 4

// lostSwap is what a revive does with a swap it lost: the row as it is now. A host another writer has moved to
// provisioning is success (the operation waits for it, as the one that began it does), an open one lets the
// operation go on, and one still stopped or lost is swapped again, a bounded number of times.
func (m *Module) lostSwap(ctx context.Context, next Workspace, tries int) (Workspace, error) {
	if (next.Host.State == HostStopped || next.Host.State == HostLost) && tries > 1 {
		return m.reviveTries(ctx, next, tries-1)
	}
	if next.Host.State == HostStopped || next.Host.State == HostLost {
		// the row kept moving under every try: the call is retryable, never the refusal of a host that will not come
		reason := "the workspace's host could not be asked for: its row kept changing under the attempts, send the operation again"
		return next, provision.Unavailable(reason, nil).WithRetryable(true).WithDetails(domain.FieldDetail("host_state", string(next.Host.State), reason))
	}
	return next, nil
}

func (m *Module) reviveTries(ctx context.Context, w Workspace, tries int) (Workspace, error) {
	switch w.Host.State {
	case HostOpen:
		m.touch(ctx, w)
		return w, nil
	case HostProvisioning:
		// a host being started or built again for an actor that thinks it open: the
		// operation waits for the notice, as the one that began it does
		if restarting(w) || rebuilding(w.Host.Reason) {
			return w, hostStarting(w, "being made again")
		}
		return w, nil
	case HostStopped:
		if m.d.Provisioners[w.Host.Backend] == nil {
			return w, nil // the node cannot start it: the refusal of a host that is stopped
		}
		now := m.d.Clock.Now()
		if !m.capsOf(w.Host.Backend).KeepsDisk && m.d.HostToken != nil && endedUnkept(w.Host.Reason) {
			// a host that was saved and ended keeps nothing to start: the operation builds
			// another from the branch the save pushed, as one after a loss does. The destroy the
			// row still owes is done first, never forgotten by this swap (the old host would be
			// an orphan the row no longer names)
			if w.Host.ID != "" {
				var refusal error
				if w, refusal = m.finishOwedDestroy(ctx, w); refusal != nil {
					return w, refusal
				}
				if w.Host.State != HostStopped {
					return w, nil // another node moved it: the operation goes on from there
				}
			}
			_, hash, err := m.hostToken(ctx, w.Actor, w.Host.Generation+1)
			if err != nil {
				return w, err
			}
			rebuild := hostUnkeptRebuildReason
			if w.Host.Reason == hostRecycledForcedReason {
				rebuild = hostUnkeptRebuildForcedReason
			}
			next, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) {
				h.State, h.StateAt, h.Reason, h.ReadyShown, h.NextAt, h.Endpoint, h.ID = HostProvisioning, now, rebuild, false, now, "", ""
				h.Generation, h.TokenSHA256, h.CreatedAt, h.ActiveAt = w.Host.Generation+1, hash, now, time.Time{}
				h.Deadline = now.Add(m.d.ProvisionDeadline)
			})
			if err != nil {
				return w, err
			}
			if swapped || next.Host.State == HostProvisioning {
				return w, hostStarting(next, "being built again from its saved branch")
			}
			return m.lostSwap(ctx, next, tries)
		}
		next, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) {
			h.State, h.StateAt, h.Reason, h.ReadyShown, h.NextAt, h.Endpoint = HostProvisioning, now, hostRestartReason, false, now, ""
			h.Deadline, h.ActiveAt = now.Add(m.d.ProvisionDeadline), now
		})
		if err != nil {
			return w, err
		}
		if swapped || next.Host.State == HostProvisioning {
			return w, hostStarting(next, "being started again")
		}
		return m.lostSwap(ctx, next, tries) // another node got there and the host is open: the operation goes on
	case HostLost:
		if w.Host.Reason == hostEndedReason || (w.Host.ActiveAt.IsZero() && w.Host.Generation <= 1) {
			return w, nil // a host that ended, or never was open: the refusal of a host that is lost
		}
		if m.d.Provisioners[w.Host.Backend] == nil || m.d.HostToken == nil {
			return w, nil
		}
		now := m.d.Clock.Now()
		if w.Host.ActiveAt.IsZero() && now.Before(w.Host.StateAt.Add(rebuildRetryAfter)) {
			// the host built last time never came up: not another at every operation
			return w, domain.New(CodeRemote, "the workspace's host could not be built"+hostWhy(w)+"; another is tried by an operation no sooner than "+
				w.Host.StateAt.Add(rebuildRetryAfter).UTC().Format(time.RFC3339)).WithRetryable(false)
		}
		if err := m.mayRebuild(ctx, w); err != nil {
			return w, err
		}
		_, hash, err := m.hostToken(ctx, w.Actor, w.Host.Generation+1)
		if err != nil {
			return w, err
		}
		next, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) {
			h.State, h.StateAt, h.Reason, h.ReadyShown, h.NextAt, h.Endpoint, h.ID = HostProvisioning, now, hostRebuildReason, false, now, "", ""
			h.Generation, h.TokenSHA256, h.CreatedAt, h.ActiveAt = w.Host.Generation+1, hash, now, time.Time{}
			h.Deadline = now.Add(m.d.ProvisionDeadline)
		})
		if err != nil {
			return w, err
		}
		if swapped || next.Host.State == HostProvisioning {
			return w, hostStarting(next, "being built again")
		}
		return m.lostSwap(ctx, next, tries)
	}
	return w, nil
}

// mayRebuild says the disk the lost host left may be destroyed for a new host: it holds nothing
// that was not saved (the last save was whole and after the last use), or it is gone, or the
// workspace's keep has passed. Otherwise the rebuild is refused, readably, and the disk is kept
// (there is no command yet to recover or release it).
func (m *Module) mayRebuild(ctx context.Context, w Workspace) error {
	if w.Host.ID == "" || (!w.Host.SavedAt.IsZero() && !w.Host.SavedAt.Before(w.Host.ActiveAt)) {
		return nil
	}
	prov := m.d.Provisioners[w.Host.Backend]
	step, cancel := context.WithTimeout(ctx, hostStepTimeout)
	defer cancel()
	st, err := prov.Status(step, provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID})
	if err != nil {
		return err
	}
	if st.State == provision.StateGone {
		return nil
	}
	if st.State == provision.StateUnknown && !m.capsOf(w.Host.Backend).KeepsDisk {
		// a backend that keeps no disk and cannot say whether the host exists (the node restarted): there is
		// no left disk to hold work that was not saved, and the host's machine, if the service still has it,
		// ends by its own idle time and lifetime. The workspace is built again from its saved branch now.
		return nil
	}
	until := w.Host.StateAt.Add(PolicyOf(w).keepFor())
	if !m.d.Clock.Now().Before(until) {
		return nil
	}
	return domain.New(CodeRemote, "the workspace's host was lost"+hostWhy(w)+". The previous host's disk holds work that was never saved (provisioner "+
		w.Host.Backend+", host "+w.Host.ID+") and is kept until "+until.UTC().Format(time.RFC3339)+"; after that date the workspace can be rebuilt from its last save").WithRetryable(false)
}

// stayStopped returns a host that was being started and did not come up to stopped, its disk
// kept, and tells the actor (as lost, so that what waits is refused and the next operation
// asks again): nothing is destroyed, and the next operation tries the start again.
func (m *Module) stayStopped(ctx context.Context, w Workspace, reason string) error {
	now := m.d.Clock.Now()
	_, _, err := m.setHost(ctx, w, func(h *HostPlacement) {
		h.State, h.StateAt, h.Reason, h.ReadyShown, h.NextAt, h.Endpoint = HostStopped, now, "the host did not come up: "+reason+"; an operation starts it again", false, now, ""
		h.Deadline = time.Time{}
	})
	return err
}

// restarting says w's host is being started again after a stop: its handle is
// its own and it holds a disk with work on it, which is never destroyed for
// not coming up.
func restarting(w Workspace) bool {
	return w.Host.State == HostProvisioning && w.Host.Reason == hostRestartReason
}

// idleStop stops w's open host if nobody is using it, as its sweep looks at it:
// true when it did. A host that is in use has its last-active time set (a
// process that runs, a wait that is held, are activity), so the next look is
// an idle time away.
func (m *Module) idleStop(ctx context.Context, w Workspace) (bool, error) {
	busy, err := m.inUse(ctx, w)
	if err != nil {
		return false, err
	}
	now := m.d.Clock.Now()
	if busy {
		_, _, err := m.setHost(ctx, w, func(h *HostPlacement) { h.ActiveAt = now })
		return false, err
	}
	if !m.capsOf(w.Host.Backend).KeepsDisk {
		// no disk is kept: the host is saved whole and destroyed, or left up
		if m.gated(w.Actor) {
			return false, nil
		}
		return m.endUnkept(ctx, w, hostIdleUnkeptReason, hostIdleUnkeptReason, "the host is stopping", false, false, m.d.Clock.Now().Add(unkeptRetry), func(cur Workspace) bool {
			return m.d.IdleStop > 0 && !m.idleDue(cur.Host).After(m.d.Clock.Now())
		})
	}
	// saved if the policy allows it; whatever it says, the disk is kept by the
	// stop, so a save that failed or left paths out costs nothing but a warning
	if s, err := m.saveHost(ctx, w, "the host is stopping"); err != nil {
		m.d.Logger.WarnContext(ctx, "coding: an idle workspace could not be saved before its host stopped; its disk is kept",
			slog.String("workspace", w.Actor), slog.Any("error", err))
	} else if s.Kept() {
		m.d.Logger.WarnContext(ctx, "coding: an idle workspace's save left work out; its host's disk is kept",
			slog.String("workspace", w.Actor), slog.Int("left_out", s.Left.Total))
	}
	// the row as it is now: an operation that came while the save was made wrote its time
	cur, err := m.d.Store.Get(ctx, w.Actor)
	if err != nil {
		return false, err
	}
	if cur.Host.State != HostOpen || cur.State != StateOpen || m.d.IdleStop <= 0 || m.idleDue(cur.Host).After(m.d.Clock.Now()) {
		return false, nil
	}
	stopAt := m.d.Clock.Now()
	next, swapped, err := m.setHost(ctx, cur, func(h *HostPlacement) {
		h.State, h.StateAt, h.Reason, h.ReadyShown, h.NextAt, h.Endpoint = HostStopped, stopAt, hostIdleReason, true, stopAt, ""
	})
	if err != nil || !swapped {
		return false, err
	}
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

// inUse says w's host holds a held wait or a running process.
func (m *Module) inUse(ctx context.Context, w Workspace) (bool, error) {
	waits, err := m.d.Store.ListWaits(ctx, w.Actor)
	if err != nil {
		return false, err
	}
	if len(waits) > 0 {
		return true, nil
	}
	vs, err := remotePlace{m: m}.Processes(ctx, w)
	if err != nil {
		return false, err
	}
	for _, v := range vs {
		if v.State == engine.ProcessRunning {
			return true, nil
		}
	}
	return false, nil
}

// advanceStopped does what a stopped host is owed: the host stopped through
// the provisioner (a repeat is harmless), and then the row parked: nothing
// looks at it again until an operation starts it.
func (m *Module) advanceStopped(ctx context.Context, w Workspace) error {
	prov := m.d.Provisioners[w.Host.Backend]
	if prov == nil {
		return domain.Internal("coding: no provisioner named "+w.Host.Backend+" on this node", nil)
	}
	if w.Host.ID != "" {
		// the row is swapped, unchanged, before the stop: a node whose lease
		// lapsed, and whose row has since been started again by an operation,
		// stops nothing
		proved, swapped, err := m.setHost(ctx, w, func(*HostPlacement) {})
		if err != nil || !swapped {
			return err
		}
		w = proved
		ref := provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID}
		if !prov.Capabilities().KeepsDisk {
			// nothing is kept: the host is destroyed (a repeat, or a host the backend ended
			// already, is done), and the row forgets its handle so that no operation
			// looks for a host that is not there
			if err := prov.Destroy(ctx, ref); err != nil {
				return m.destroyFailed(ctx, w, err)
			}
			if caps := prov.Capabilities(); caps.CannotList {
				_ = m.d.Store.DestroyDone(ctx, ref.Backend, ref.ID)
			}
			cleared, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) { h.ID, h.Deadline = "", time.Time{} })
			if err != nil || !swapped {
				return err
			}
			w = cleared
		} else if err := prov.Stop(ctx, ref); err != nil {
			if domain.HasCode(err, provision.CodeNotFound) {
				return m.lose(ctx, w, "the host is gone", false)
			}
			return err
		}
	}
	if !w.Host.ReadyShown {
		return m.owedNotice(ctx, w)
	}
	now := m.d.Clock.Now()
	if w.Host.NextAt.Before(now.Add(hostParked / 2)) {
		_, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) { h.NextAt = now.Add(hostParked) })
		if err != nil {
			return err
		}
		if !swapped {
			// the row moved while the stop was made (an operation asked for the
			// host again): the stop may have landed after the start it asked
			// for, and the host is started once more, which a running host takes
			// as no change
			return m.startIfWanted(ctx, w)
		}
	}
	return nil
}

// startIfWanted starts w's host again when its row, read now, says it is to be
// running (provisioning or open): the repair of a stop that came too late.
func (m *Module) startIfWanted(ctx context.Context, w Workspace) error {
	cur, err := m.d.Store.Get(ctx, w.Actor)
	if err != nil {
		return err
	}
	if cur.Host.State != HostProvisioning && cur.Host.State != HostOpen || cur.Host.Generation != w.Host.Generation || cur.Host.ID != w.Host.ID {
		return nil
	}
	prov := m.d.Provisioners[cur.Host.Backend]
	if prov == nil {
		return nil
	}
	h, err := prov.Start(ctx, provision.HostRef{Backend: cur.Host.Backend, ID: cur.Host.ID})
	if err != nil {
		return err
	}
	field, ferr := hostFieldOf(h.Transport())
	if ferr != nil {
		return ferr
	}
	if h.Endpoint != "" && field != cur.Host.Endpoint {
		_, _, err = m.setHost(ctx, cur, func(x *HostPlacement) { x.Endpoint = field })
	}
	return err
}

// restoredText is what the agent is told once of a host that was built again
// (the notice of a generation after the first): from what branch the tree
// opened and what is not in it, or that the workspace was never saved and
// so what was on the lost host is gone.
func restoredText(w Workspace, info restoredInfo) string {
	var b strings.Builder
	forced := w.Host.Reason == hostUnkeptRebuiltForcedReason
	unkept := w.Host.Reason == hostUnkeptRebuiltReason || forced
	if unkept {
		b.WriteString("the workspace's host was saved and ended (it was idle, or reached the backend's lifetime) and a new one was built: this backend never keeps a host's disk")
	} else {
		b.WriteString("the workspace's host was lost and a new one was built")
	}
	if !info.opened {
		b.WriteString("; the workspace had never been saved to its remote, so all its work on the lost host is gone, and the tree begins at the repository's ")
		if ref := PolicyOf(w).Repo.Ref; ref != "" {
			b.WriteString(ref)
		} else {
			b.WriteString("default branch")
		}
		return b.String()
	}
	if info.save {
		fmt.Fprintf(&b, ": its tree is the save %s as it was saved at %s", info.from, short(info.at))
	} else {
		fmt.Fprintf(&b, ": its tree is the branch %s as it was saved at %s", info.from, short(info.at))
	}
	if !info.savedAt.IsZero() {
		b.WriteString(" (" + info.savedAt.UTC().Format(time.RFC3339) + ")")
	}
	if info.save {
		b.WriteString("; a save is not reviewed work and is not the branch " + w.Branch + ", which only an approved push writes")
	}
	var lost []string
	if w.LeftOut.Total > 0 {
		lost = append(lost, leftOutWords(w.LeftOut)+" by that save, and are not in it")
	}
	lost = append(lost, info.notRestored...)
	if unkept {
		b.WriteString(". The host's disk was not kept: ignored and untracked files, build caches and build output are gone and are made again, and so are its running processes and their output")
		if forced {
			b.WriteString(". The host was ended at the last safe moment before the backend's lifetime ended it, with a call or a process in use: a call that was running may or may not have run, so check the workspace's status before repeating it, and anything changed after that save is lost with the host")
		}
	} else {
		b.WriteString(". Anything changed after that save, committed or not, is not in this tree: it was lost with the host")
	}
	if len(lost) > 0 {
		b.WriteString(". Not restored: " + strings.Join(lost, "; "))
	}
	return b.String()
}

// restoredInfo is what the daemon of a rebuilt host reported of its tree.
type restoredInfo struct {
	opened   bool
	from, at string
	// save is that the tree began from the workspace's save ref (saveRefOf), not from its branch
	save        bool
	savedAt     time.Time
	notRestored []string
}

// rebuilt says in the reply of the open notice of a host that was built again
// (a generation after the first) what its tree is: what the daemon says it
// restored and what a save never carries, or that the workspace was never saved.
// The notice is the agent's one telling of it. A daemon that cannot be read
// is said so, in place of a guess.
func (m *Module) rebuilt(ctx context.Context, w Workspace, r engine.Reply) engine.Reply {
	var info restoredInfo
	text := ""
	step, cancel := context.WithTimeout(ctx, hostStepTimeout)
	defer cancel()
	c, err := m.clientOf(step, w)
	var host remote.HostInfo
	if err == nil {
		host, err = c.Workspace(step)
	}
	if err != nil {
		m.d.Logger.WarnContext(ctx, "coding: what a rebuilt host restored could not be read", slog.String("workspace", w.Actor), slog.Any("error", err))
		text = "the workspace's host was lost and a new one was built; what its tree restored could not be read, so check its status"
	} else {
		if x := host.Restored; x != nil {
			info = restoredInfo{opened: true, from: x.From, at: x.At, savedAt: x.SavedAt, notRestored: x.NotRestored,
				save: x.From != "" && x.From == m.saveRefOf(w)}
		}
		text = restoredText(w, info)
	}
	var res map[string]any
	if json.Unmarshal(r.Result, &res) != nil || res == nil {
		return r
	}
	prior, _ := res["text"].(string)
	res["text"] = prior + "\n" + text
	res["rebuilt"] = true
	if info.opened {
		res["restored"] = map[string]any{"branch": info.from, "head": info.at, "not_restored": info.notRestored}
	}
	r.Result = mustJSON(res)
	if r.Fact != nil {
		fb := map[string]any{}
		_ = json.Unmarshal(r.Fact.Body, &fb)
		fb["rebuilt"], fb["text"] = true, text
		r.Fact = &engine.Fact{Kind: r.Fact.Kind, Body: mustJSON(fb)}
	}
	return r
}
