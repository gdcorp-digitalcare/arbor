package coding

import (
	"context"
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/workspace/engine"
)

// RuntimeKey is runtimeKey, for the external tests.
func RuntimeKey(actor string) string { return runtimeKey(actor) }

// RemoveKey is removeKey at now, for the external tests.
func (m *Module) RemoveKey(key string, now time.Time) (removed bool, kept string, err error) {
	return m.removeKey(key, now)
}

// RuntimeOf is runtimeOf, for the external tests.
func (m *Module) RuntimeOf(actor string) (string, error) { return m.runtimeOf(actor) }

// PushPrompt is pushPrompt, for the external tests.
func (m *Module) PushPrompt(ctx context.Context, ws domain.Agent) (string, string, error) {
	return m.pushPrompt(ctx, ws)
}

// FinalCheckpoint is finalCheckpoint of actor's row without the close
// around it, for the external tests.
func (m *Module) FinalCheckpoint(ctx context.Context, actor, reason string) (string, error) {
	w, err := m.rowOf(ctx, actor)
	if err != nil {
		return "", err
	}
	return m.finalCheckpoint(ctx, w, reason)
}

// Live says whether actor's engine is live in m.
func (m *Module) Live(actor string) bool {
	m.mu.Lock()
	s := m.live[actor]
	m.mu.Unlock()
	return s != nil && s.engine() != nil
}

// Stop closes every engine of m as the node's stop does (the rows left
// open), for the external tests.
func (m *Module) Stop(ctx context.Context) { m.stop(ctx, "the node stopped") }

// DieHolding is the holder's process dying: the lock's descriptor closed
// without an unlock (the kernel drops the lock with its last descriptor).
func (m *Module) DieHolding() {
	m.lock.mu.Lock()
	defer m.lock.mu.Unlock()
	if m.lock.f != nil {
		_ = m.lock.f.Close()
		m.lock.f = nil
	}
}

// RegisteredWorktree is registeredWorktree, for the external tests.
func RegisteredWorktree(home, tree string) bool { return registeredWorktree(home, tree) }

// HideLeftOut is hideLeftOut, for the external tests.
func HideLeftOut(raw json.RawMessage) json.RawMessage { return hideLeftOut(raw) }

// Checkpointed is checkpointed, for the fakes of the external tests.
type Checkpointed = checkpointed

// Place is place, for the external tests that stand a fake in its place.
type Place = place

// UsePlace makes p the place of every workspace of m.
func (m *Module) UsePlace(p Place) {
	m.useMu.Lock()
	m.use = p
	m.useMu.Unlock()
}

// ListedProcesses is listedProcesses, for the external tests.
func (m *Module) ListedProcesses(ctx context.Context, actor string) ([]engine.ProcessView, error) {
	w, err := m.rowOf(ctx, actor)
	if err != nil {
		return nil, err
	}
	return m.listedProcesses(ctx, w), nil
}

// Recover is the node's start recovery, for the external tests.
func (m *Module) Recover(ctx context.Context) { m.recoverPlaces(ctx) }

// Opening is opening, for the fakes of the external tests.
type Opening = opening

// OpenOn makes the module open its workspaces on the host backend named, as
// no configuration does yet.
func (m *Module) OpenOn(backend string) { m.remoteOn = backend }

// Advance is advance of w without the sweep's lease around it, on the row as
// the caller read it: the test of two nodes that read the same row.
func (m *Module) Advance(ctx context.Context, w Workspace) error { return m.advance(ctx, w) }

// ProcessTableOf is the place's process table of the workspace, for the external tests.
func (m *Module) ProcessTableOf(ctx context.Context, actor string) ([]engine.ProcessView, error) {
	w, err := m.rowOf(ctx, actor)
	if err != nil {
		return nil, err
	}
	return m.placeOf(w).ProcessTable(ctx, w)
}

// ForgetProcessMemory is what a restart of the node costs the processes of the
// workspaces on hosts: everything it kept in memory, which the store and the
// host's output give back.
func (m *Module) ForgetProcessMemory() {
	fresh := newProcessKeep()
	m.procs.mu.Lock()
	m.procs.polls, m.procs.watching, m.procs.inflight, m.procs.locals = fresh.polls, fresh.watching, fresh.inflight, fresh.locals
	m.procs.cursors, m.procs.watches, m.procs.tables, m.procs.ended, m.procs.scanAt = fresh.cursors, fresh.watches, fresh.tables, fresh.ended, fresh.scanAt
	m.procs.mu.Unlock()
	m.closeDaemons()
}

// MakeDue makes the actor's host due for the sweep now, as its next look
// passing would, without the clock moving.
func (m *Module) MakeDue(ctx context.Context, actor string) error {
	w, err := m.rowOf(ctx, actor)
	if err != nil {
		return err
	}
	_, _, err = m.setHost(ctx, w, func(h *HostPlacement) { h.NextAt = m.d.Clock.Now() })
	return err
}

// PollTick is one tick of Run's poll: the hosts that are due and not being read
// are started and the call returns; wait blocks until those reads are done.
func (m *Module) PollTick(ctx context.Context) (wait func(), err error) { return m.startPolls(ctx) }

// BusyFor is busyFor, for the external tests.
func (m *Module) BusyFor(ctx context.Context, w Workspace, d time.Duration) {
	m.busyFor(ctx, w, d)
}

// ToolParamDescription is the description of parameter param of the tool of
// op, for the external tests ("" when there is none).
func ToolParamDescription(op, param string) string {
	for _, s := range toolSpecs() {
		if s.op != op {
			continue
		}
		if p, ok := s.params[param].(map[string]any); ok {
			d, _ := p["description"].(string)
			return d
		}
	}
	return ""
}

// PollDueNow makes every workspace this node reads due for its next read now,
// without the clock moving: a test that must not carry the injected clock past a
// deadline (a wait's, a held call's) asks for the read this way.
func (m *Module) PollDueNow() {
	m.procs.mu.Lock()
	defer m.procs.mu.Unlock()
	for _, st := range m.procs.polls {
		st.next = time.Time{}
	}
	m.procs.scanAt = time.Time{}
}

// OperateOf performs op of the actor's workspace through its place, as the
// module's methods do, for the external tests that read what the host holds.
func (m *Module) OperateOf(ctx context.Context, actor, op string, args json.RawMessage) (engine.Reply, error) {
	w, err := m.rowOf(ctx, actor)
	if err != nil {
		return engine.Reply{}, err
	}
	return m.placeOf(w).Operate(ctx, w, engine.Call{}, op, args, nil)
}

// LeftOutOfSave is leftOutOfSave, for the external tests.
func LeftOutOfSave(version string, r control.SaveResult) LeftOut { return leftOutOfSave(version, r) }

// CallBeganForTest begins a call on w's host as an operation does, for the tests that order it against the
// end of the host.
func (m *Module) CallBeganForTest(ctx context.Context, w Workspace) (func(), error) {
	return m.callBegan(ctx, w)
}

// ProtectedNames is protectedNames, for the external tests.
func ProtectedNames() map[string]string { return protectedNames() }

// SaveHostForTest is saveHost, for the tests of the quiet before a save.
func (m *Module) SaveHostForTest(ctx context.Context, w Workspace) error {
	_, err := m.saveHost(ctx, w, "a test")
	return err
}
