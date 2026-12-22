package coding

import (
	"context"
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/domain"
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

// ProtectedNames is protectedNames, for the external tests.
func ProtectedNames() map[string]string { return protectedNames() }
