package coding

import (
	"context"
	"log/slog"
	"sort"
	"strconv"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
)

// The orphan sweep: a host a provisioner lists that no workspace claims is
// destroyed, after a grace period.
//
// A host is an orphan when its workspace's row is gone, when the row's host
// is closed (destroyed: the one case in which a host that is listed is a
// leak), when the row names another host, or when the host's generation label
// is an earlier one than the row's (the workspace was rebuilt and this is the
// disk the earlier host left). The case the sweep exists for is the window in
// which a Provision completes after its row moved on: the post-Provision
// re-read cannot close it, since the row can move again after the re-read.
// `disk_only` hosts (a machine gone, its disk left) are listed hosts like the
// rest and follow the same rules.
//
// What the sweep never touches: a host whose row says it is the host's own
// (an open one, a provisioning one that has not learned its handle yet, a
// lost one that is owed its destruction by the pass that owns the row, a
// stopped one kept for its workspace's keep); and any host younger than the
// grace, by the time the backend says it was made (or, for a backend that
// does not say, the time this node first saw it an orphan). Every one of
// those conditions is final for the workspace (a row gone or closed does not
// come back, and the workspace's ids are never reused), and the row is read
// again just before each destroy, so no lease is needed and none can be stale:
// no node destroys what another node's row still names.
//
// Two rules keep the sweep from taking what is another environment's. A host
// carries the label of the environment that made it (LabelEnvironment, the id
// Module.Environment keeps for the node's database), and the sweep considers
// only hosts whose label is its own: another's, or none, is never touched and
// is logged once at Warn. And a host is destroyed only when it has been seen
// an orphan on two passes at least the grace apart, by the injected clock
// (a node's restart begins the count again), besides the row read again just
// before. A pass also destroys at most orphanBatch hosts; that bounds a
// mistake, it does not prevent one.
//
// One backend that cannot be listed or destroyed in never blocks the rest.
const (
	// DefaultOrphanEvery is how often Run looks for orphans.
	DefaultOrphanEvery = 10 * time.Minute
	// DefaultOrphanGrace is how long a host must have been made, or been seen
	// an orphan, before it is destroyed as one.
	DefaultOrphanGrace = 15 * time.Minute
	// orphanBatch is the most hosts one pass destroys.
	orphanBatch = 50
)

// orphansAsync starts a pass of its own unless one is running: a backend that
// hangs holds its pass (each call is bounded), never the other ticks of Run.
func (m *Module) orphansAsync(ctx context.Context) {
	if !m.orphaning.CompareAndSwap(false, true) {
		return
	}
	m.sweeps.Add(1)
	go func() {
		defer m.sweeps.Done()
		defer m.orphaning.Store(false)
		if err := m.SweepOrphans(ctx); err != nil && ctx.Err() == nil {
			m.d.Logger.WarnContext(ctx, "coding: the sweep of hosts nobody claims failed", slog.Any("error", err))
		}
	}()
}

// SweepOrphans is one pass of the orphan sweep over every provisioner of
// the node; the first failure is the error, after every backend was tried.
func (m *Module) SweepOrphans(ctx context.Context) error {
	backends := make([]string, 0, len(m.d.Provisioners))
	for b := range m.d.Provisioners {
		backends = append(backends, b)
	}
	sort.Strings(backends)
	var first error
	left := orphanBatch
	for _, b := range backends {
		if ctx.Err() != nil {
			return first
		}
		if left <= 0 {
			break
		}
		n, err := m.sweepBackend(ctx, b, m.d.Provisioners[b], left)
		left -= n
		if err != nil {
			m.d.Logger.WarnContext(ctx, "coding: a backend's hosts could not be swept for orphans; the others are", slog.String("backend", b), slog.Any("error", err))
			if first == nil {
				first = err
			}
		}
	}
	return first
}

// sweepBackend lists one backend's hosts and destroys its orphans, at most
// limit: how many were destroyed.
func (m *Module) sweepBackend(ctx context.Context, backend string, prov provision.Provisioner, limit int) (int, error) {
	if prov.Capabilities().CannotList {
		return 0, nil // the debts the node keeps (retryOwedDestroys) are this backend's sweep
	}
	step, cancel := context.WithTimeout(ctx, hostStepTimeout)
	infos, err := prov.List(step)
	cancel()
	if err != nil {
		return 0, err
	}
	env, err := m.Environment(ctx)
	if err != nil {
		return 0, err
	}
	now := m.d.Clock.Now()
	seen := map[provision.HostRef]bool{}
	destroyed := 0
	var first error
	for _, info := range infos {
		seen[info.Ref] = true
	}
	for _, info := range infos {
		if ctx.Err() != nil {
			break
		}
		if info.Labels[LabelEnvironment] != env {
			m.warnForeign(ctx, info)
			continue
		}
		orphan, err := m.orphaned(ctx, info)
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		if !orphan {
			m.forgetOrphan(info.Ref)
			continue
		}
		if !m.orphanAged(info, now) {
			continue
		}
		if destroyed >= limit {
			break
		}
		// the row once more: what was read to judge it may be a pass old
		if again, err := m.orphaned(ctx, info); err != nil || !again {
			if err != nil && first == nil {
				first = err
			}
			continue
		}
		step, cancel := context.WithTimeout(ctx, hostStepTimeout)
		err = prov.Destroy(step, info.Ref)
		cancel()
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		destroyed++
		m.forgetOrphan(info.Ref)
		m.d.Logger.InfoContext(ctx, "coding: a host no workspace claims was destroyed",
			slog.String("workspace", info.WorkspaceID), slog.String("backend", backend), slog.String("state", string(info.State)))
	}
	if t, ok := prov.(provision.Tidier); ok && destroyed == len(infos) && first == nil {
		// no host of the backend is left: what its hosts shared goes with them
		step, cancel := context.WithTimeout(ctx, hostStepTimeout)
		if err := t.Tidy(step); err != nil {
			m.d.Logger.WarnContext(ctx, "coding: what a backend's hosts shared could not be tidied", slog.String("backend", backend), slog.Any("error", err))
		}
		cancel()
	}
	m.omu.Lock()
	for ref := range m.orphans {
		if ref.Backend == backend && !seen[ref] {
			delete(m.orphans, ref)
		}
	}
	m.omu.Unlock()
	return destroyed, first
}

// orphaned says whether the host's workspace no longer claims it, by the
// row as it is now.
func (m *Module) orphaned(ctx context.Context, info provision.HostInfo) (bool, error) {
	if info.WorkspaceID == "" {
		return false, nil // not a host of a workspace: not this sweep's to judge
	}
	w, err := m.d.Store.Get(ctx, info.WorkspaceID)
	if domain.HasCode(err, CodeWorkspaceNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	switch {
	case !w.Host.Remote():
		return false, nil // a local workspace's: no host of it is a leak this sweep can prove
	case w.Host.Backend != info.Ref.Backend:
		return false, nil
	case w.Host.State == HostClosed:
		return true, nil
	case w.Host.ID != "" && w.Host.ID != info.Ref.ID:
		return true, nil
	}
	if g, ok := info.Labels[LabelGeneration]; ok {
		if n, err := strconv.Atoi(g); err == nil && n < w.Host.Generation {
			return true, nil
		}
	}
	return false, nil
}

// orphanAged says the host is made to be destroyed: it was made at least the
// grace ago (where its backend says when), and it was seen an orphan on an
// earlier pass at least the grace ago, with no pass between that did not see
// it so (the entry is dropped when a pass finds it claimed or gone).
func (m *Module) orphanAged(info provision.HostInfo, now time.Time) bool {
	m.omu.Lock()
	defer m.omu.Unlock()
	if m.orphans == nil {
		m.orphans = map[provision.HostRef]time.Time{}
	}
	at, ok := m.orphans[info.Ref]
	if !ok {
		m.orphans[info.Ref] = now
		return false
	}
	if !info.CreatedAt.IsZero() && info.CreatedAt.Add(m.d.OrphanGrace).After(now) {
		return false
	}
	return !at.Add(m.d.OrphanGrace).After(now)
}

// Environment is the id of the environment this node's coding store belongs
// to: made once (the store keeps the first proposal of any node, so every node
// of a database reads the same id) and held in memory after. Hosts are
// labelled with it.
func (m *Module) Environment(ctx context.Context) (string, error) {
	m.omu.Lock()
	id := m.env
	m.omu.Unlock()
	if id != "" {
		return id, nil
	}
	id, err := m.d.Store.Environment(ctx, m.d.IDs.NewID(), m.d.Clock.Now())
	if err != nil {
		return "", err
	}
	m.omu.Lock()
	m.env = id
	m.omu.Unlock()
	return id, nil
}

// warnForeign says once that a host of the provisioner is of another
// environment, or of none: this node never touches it.
func (m *Module) warnForeign(ctx context.Context, info provision.HostInfo) {
	m.omu.Lock()
	if m.foreign == nil {
		m.foreign = map[provision.HostRef]bool{}
	}
	done := m.foreign[info.Ref]
	m.foreign[info.Ref] = true
	m.omu.Unlock()
	if !done {
		m.d.Logger.WarnContext(ctx, "coding: a host of the provisioner is of another environment, or of none, and is left alone",
			slog.String("backend", info.Ref.Backend), slog.String("workspace", info.WorkspaceID))
	}
}

func (m *Module) forgetOrphan(ref provision.HostRef) {
	m.omu.Lock()
	delete(m.orphans, ref)
	m.omu.Unlock()
}

// destroyLabelled destroys the hosts the session's workspaces were given
// that a backend still lists (one made after the rows went, or whose row was
// removed before its destroy), by the label they were made with. It lists
// only the backends of the rows the session had: a session that never had a
// workspace on a host asks no provisioner anything. Each backend's list and
// each destroy is bounded; the first failure is the error, so the call that
// asked is tried again.
func (m *Module) destroyLabelled(ctx context.Context, session string, backends map[string]bool) error {
	names := make([]string, 0, len(backends))
	for b := range backends {
		names = append(names, b)
	}
	sort.Strings(names)
	for _, b := range names {
		prov := m.d.Provisioners[b]
		if prov == nil {
			continue
		}
		step, cancel := context.WithTimeout(ctx, hostStepTimeout)
		hosts, err := prov.List(step)
		cancel()
		if err != nil {
			return err
		}
		for _, h := range hosts {
			if h.Labels[LabelSession] != session {
				continue
			}
			step, cancel := context.WithTimeout(ctx, hostStepTimeout)
			err := prov.Destroy(step, h.Ref)
			cancel()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// backendsOf is the backends of the remote rows among ws.
func backendsOf(ws []Workspace) map[string]bool {
	out := map[string]bool{}
	for _, w := range ws {
		if w.Host.Remote() && w.Host.Backend != "" {
			out[w.Host.Backend] = true
		}
	}
	return out
}
