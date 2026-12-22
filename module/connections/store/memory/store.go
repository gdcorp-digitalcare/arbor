// Package memory is the connections module's in-memory Store: the states
// and the statuses in maps under one lock. It models the failure modes a
// real store has (a done context, the store down, one call failing), so
// the module's tests can provoke them.
package memory

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections"
)

// Operations FailNext names.
const (
	OpPutState      = "put_state"
	OpTakeState     = "take_state"
	OpSweepStates   = "sweep_states"
	OpPutStatus     = "put_status"
	OpGetStatus     = "get_status"
	OpListStatus    = "list_status"
	OpDeleteStatus  = "delete_status"
	OpDeleteHolder  = "delete_holder"
	OpClaimRefresh  = "claim_refresh"
	OpFinishRefresh = "finish_refresh"
	OpPutWait       = "put_wait"
	OpTakeWaits     = "take_waits"
	OpSweepWaits    = "sweep_waits"
)

type key struct {
	h    connections.Holder
	name string
}

// waitKey is a wait's identity: the call held.
type waitKey struct{ session, agent, call string }

// Store is the in-memory store. Safe for concurrent use.
type Store struct {
	mu          sync.Mutex
	states      map[string]connections.State
	statuses    map[key]connections.Status
	waits       map[waitKey]connections.Wait
	unavailable bool
	failNext    map[string]int
}

var _ connections.Store = (*Store)(nil)

// New is an empty store.
func New() *Store {
	return &Store{states: map[string]connections.State{}, statuses: map[key]connections.Status{}, waits: map[waitKey]connections.Wait{}, failNext: map[string]int{}}
}

// Unavailable makes every call fail (true) or work again (false).
func (s *Store) Unavailable(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unavailable = down
}

// FailNext makes the next n calls of op fail as unavailable.
func (s *Store) FailNext(op string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext[op] += n
}

// check refuses a done context, a store that is down, and a call FailNext
// armed; the caller holds the lock.
func (s *Store) check(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("connections store: "+op, err)
	}
	if s.unavailable {
		return domain.Unavailable("connections store: "+op+": down", nil)
	}
	if s.failNext[op] > 0 {
		s.failNext[op]--
		return domain.Unavailable("connections store: "+op+": injected failure", nil)
	}
	return nil
}

func utc(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}

func copyState(st connections.State) connections.State {
	st.Scopes = slices.Clone(st.Scopes)
	st.Verifier.Data = slices.Clone(st.Verifier.Data)
	st.CreatedAt, st.ExpiresAt = utc(st.CreatedAt), utc(st.ExpiresAt)
	return st
}

func copyStatus(st connections.Status) connections.Status {
	st.Scopes = slices.Clone(st.Scopes)
	st.ObtainedAt, st.ExpiresAt, st.LeaseUntil, st.UpdatedAt = utc(st.ObtainedAt), utc(st.ExpiresAt), utc(st.LeaseUntil), utc(st.UpdatedAt)
	return st
}

// PutState implements connections.Store.
func (s *Store) PutState(ctx context.Context, st connections.State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPutState); err != nil {
		return err
	}
	if _, ok := s.states[st.ID]; ok {
		return domain.Conflict(connections.CodeStateTaken, "a state of that id is in progress")
	}
	s.states[st.ID] = copyState(st)
	return nil
}

// TakeState implements connections.Store.
func (s *Store) TakeState(ctx context.Context, id string, now time.Time) (connections.State, error) {
	now = now.Truncate(time.Microsecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpTakeState); err != nil {
		return connections.State{}, err
	}
	st, ok := s.states[id]
	if !ok {
		return connections.State{}, connections.StateNotFound()
	}
	delete(s.states, id)
	if !now.Before(st.ExpiresAt) {
		return connections.State{}, connections.StateNotFound()
	}
	return copyState(st), nil
}

// SweepStates implements connections.Store.
func (s *Store) SweepStates(ctx context.Context, now time.Time) (int, error) {
	now = now.Truncate(time.Microsecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSweepStates); err != nil {
		return 0, err
	}
	n := 0
	for id, st := range s.states {
		if !now.Before(st.ExpiresAt) {
			delete(s.states, id)
			n++
		}
	}
	return n, nil
}

// PutStatus implements connections.Store.
func (s *Store) PutStatus(ctx context.Context, st connections.Status) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPutStatus); err != nil {
		return err
	}
	st.Owner, st.LeaseUntil = "", time.Time{}
	s.statuses[key{st.Holder, st.Name}] = copyStatus(st)
	return nil
}

// GetStatus implements connections.Store.
func (s *Store) GetStatus(ctx context.Context, h connections.Holder, name string) (connections.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpGetStatus); err != nil {
		return connections.Status{}, err
	}
	st, ok := s.statuses[key{h, name}]
	if !ok {
		return connections.Status{}, connections.StatusNotFound(name)
	}
	return copyStatus(st), nil
}

// ListStatus implements connections.Store.
func (s *Store) ListStatus(ctx context.Context, h connections.Holder) ([]connections.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListStatus); err != nil {
		return nil, err
	}
	out := []connections.Status{}
	for k, st := range s.statuses {
		if k.h == h {
			out = append(out, copyStatus(st))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// DeleteStatus implements connections.Store.
func (s *Store) DeleteStatus(ctx context.Context, h connections.Holder, name string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteStatus); err != nil {
		return false, err
	}
	_, ok := s.statuses[key{h, name}]
	delete(s.statuses, key{h, name})
	return ok, nil
}

// DeleteHolder implements connections.Store.
func (s *Store) DeleteHolder(ctx context.Context, h connections.Holder) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteHolder); err != nil {
		return 0, err
	}
	n := 0
	for k := range s.statuses {
		if k.h == h {
			delete(s.statuses, k)
			n++
		}
	}
	for id, st := range s.states {
		if st.Holder == h {
			delete(s.states, id)
			n++
		}
	}
	for k, w := range s.waits {
		if w.Holder == h {
			delete(s.waits, k)
			n++
		}
	}
	return n, nil
}

// ClaimRefresh implements connections.Store.
func (s *Store) ClaimRefresh(ctx context.Context, h connections.Holder, name, node string, until, now time.Time) (bool, error) {
	until, now = until.Truncate(time.Microsecond), now.Truncate(time.Microsecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpClaimRefresh); err != nil {
		return false, err
	}
	st, ok := s.statuses[key{h, name}]
	if !ok {
		return false, connections.StatusNotFound(name)
	}
	if st.Owner != "" && st.Owner != node && st.LeaseUntil.After(now) {
		return false, nil
	}
	st.Owner, st.LeaseUntil, st.UpdatedAt = node, utc(until), utc(now)
	s.statuses[key{h, name}] = st
	return true, nil
}

// FinishRefresh implements connections.Store.
func (s *Store) FinishRefresh(ctx context.Context, st connections.Status, node string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpFinishRefresh); err != nil {
		return false, err
	}
	cur, ok := s.statuses[key{st.Holder, st.Name}]
	if !ok || cur.Owner != node {
		return false, nil
	}
	st.Owner, st.LeaseUntil = "", time.Time{}
	s.statuses[key{st.Holder, st.Name}] = copyStatus(st)
	return true, nil
}

// PutWait implements connections.Store.
func (s *Store) PutWait(ctx context.Context, w connections.Wait) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPutWait); err != nil {
		return err
	}
	w.CreatedAt, w.ExpiresAt = utc(w.CreatedAt), utc(w.ExpiresAt)
	s.waits[waitKey{w.Session, w.Agent, w.CallID}] = w
	return nil
}

// TakeWaits implements connections.Store.
func (s *Store) TakeWaits(ctx context.Context, h connections.Holder, name string, now time.Time) ([]connections.Wait, error) {
	now = now.Truncate(time.Microsecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpTakeWaits); err != nil {
		return nil, err
	}
	out := []connections.Wait{}
	for k, w := range s.waits {
		if w.Holder != h || w.Name != name {
			continue
		}
		delete(s.waits, k)
		if now.Before(w.ExpiresAt) {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].CallID < out[j].CallID
	})
	return out, nil
}

// SweepWaits implements connections.Store.
func (s *Store) SweepWaits(ctx context.Context, now time.Time) (int, error) {
	now = now.Truncate(time.Microsecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSweepWaits); err != nil {
		return 0, err
	}
	n := 0
	for k, w := range s.waits {
		if !now.Before(w.ExpiresAt) {
			delete(s.waits, k)
			n++
		}
	}
	return n, nil
}
