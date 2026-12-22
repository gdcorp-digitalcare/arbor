package tokens

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// The operations of Keys, as FailNext and Race name them.
const (
	OpGet       = "get"
	OpPut       = "put"
	OpList      = "list"
	OpActive    = "active"
	OpSetActive = "set_active"
	OpDelete    = "delete"
)

// MemoryKeys is the in-memory Keys, with the failures a store has: down
// (Unavailable), one call of an operation failing (FailNext), and a way to
// make concurrent calls race deterministically (Race). Safe for concurrent
// use.
type MemoryKeys struct {
	mu       sync.Mutex
	keys     map[string]Key
	active   string
	down     bool
	failNext map[string]int
	races    map[string]*race
	calls    map[string]int
}

// race holds the next n calls of one operation until all n have arrived.
type race struct {
	n, arrived int
	release    chan struct{}
}

// NewMemoryKeys is an empty MemoryKeys.
func NewMemoryKeys() *MemoryKeys {
	return &MemoryKeys{keys: map[string]Key{}, failNext: map[string]int{}, races: map[string]*race{}, calls: map[string]int{}}
}

var _ Keys = (*MemoryKeys)(nil)

// Unavailable makes every call fail unavailable (true), or answer again.
func (m *MemoryKeys) Unavailable(down bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.down = down
}

// FailNext makes the next call of op fail unavailable.
func (m *MemoryKeys) FailNext(op string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failNext[op]++
}

// Race makes the next n calls of op wait, each once it has arrived, until
// all n have, and then apply one at a time (each atomically, as a store's
// version check is): two sources that both read no key before either
// writes, deterministically.
func (m *MemoryKeys) Race(op string, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.races[op] = &race{n: n, release: make(chan struct{})}
}

// Calls is how often op was called (a failed call counted).
func (m *MemoryKeys) Calls(op string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[op]
}

// enter is a call of op: the done context, the race and the faults, then
// the mutex held for the operation (the caller unlocks).
func (m *MemoryKeys) enter(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("fleet keys: the caller's context is done", err)
	}
	m.mu.Lock()
	m.calls[op]++
	if r := m.races[op]; r != nil {
		r.arrived++
		if r.arrived >= r.n {
			close(r.release)
			delete(m.races, op)
		}
		m.mu.Unlock()
		select {
		case <-r.release:
		case <-ctx.Done():
			return domain.Unavailable("fleet keys: the caller's context is done", ctx.Err())
		}
		m.mu.Lock()
	}
	if m.down {
		m.mu.Unlock()
		return domain.Unavailable("fleet keys: the store is down", nil)
	}
	if m.failNext[op] > 0 {
		m.failNext[op]--
		m.mu.Unlock()
		return domain.Unavailable("fleet keys: "+op+" failed", nil)
	}
	return nil
}

func (m *MemoryKeys) view(k Key) Key {
	k.Active = k.Kid == m.active
	return k
}

// Get implements Keys.
func (m *MemoryKeys) Get(ctx context.Context, kid string) (Key, error) {
	if err := m.enter(ctx, OpGet); err != nil {
		return Key{}, err
	}
	defer m.mu.Unlock()
	k, ok := m.keys[kid]
	if !ok {
		return Key{}, KeyNotFound(kid)
	}
	return m.view(k), nil
}

// Put implements Keys.
func (m *MemoryKeys) Put(ctx context.Context, k Key) error {
	if err := CheckKey(k); err != nil {
		return err
	}
	if err := m.enter(ctx, OpPut); err != nil {
		return err
	}
	defer m.mu.Unlock()
	if _, ok := m.keys[k.Kid]; ok {
		return KeyExists(k.Kid)
	}
	k.Active = false
	m.keys[k.Kid] = k
	return nil
}

// List implements Keys.
func (m *MemoryKeys) List(ctx context.Context) ([]Key, error) {
	if err := m.enter(ctx, OpList); err != nil {
		return nil, err
	}
	defer m.mu.Unlock()
	out := make([]Key, 0, len(m.keys))
	for _, k := range m.keys {
		out = append(out, m.view(k))
	}
	slices.SortFunc(out, func(a, b Key) int { return strings.Compare(a.Kid, b.Kid) })
	return out, nil
}

// Active implements Keys.
func (m *MemoryKeys) Active(ctx context.Context) (Key, error) {
	if err := m.enter(ctx, OpActive); err != nil {
		return Key{}, err
	}
	defer m.mu.Unlock()
	k, ok := m.keys[m.active]
	if m.active == "" || !ok {
		return Key{}, KeyNotFound("active")
	}
	return m.view(k), nil
}

// SetActive implements Keys.
func (m *MemoryKeys) SetActive(ctx context.Context, kid, prev string) error {
	if err := m.enter(ctx, OpSetActive); err != nil {
		return err
	}
	defer m.mu.Unlock()
	if _, ok := m.keys[kid]; !ok {
		return KeyNotFound(kid)
	}
	if m.active != prev {
		return ActiveChanged("the active fleet key is not the one expected: another writer was first")
	}
	m.active = kid
	return nil
}

// Delete implements Keys.
func (m *MemoryKeys) Delete(ctx context.Context, kid string) (bool, error) {
	if err := m.enter(ctx, OpDelete); err != nil {
		return false, err
	}
	defer m.mu.Unlock()
	if _, ok := m.keys[kid]; !ok {
		return false, nil
	}
	if kid == m.active {
		return false, ActiveChanged("the active fleet key is not deleted: make another active first")
	}
	delete(m.keys, kid)
	return true, nil
}
