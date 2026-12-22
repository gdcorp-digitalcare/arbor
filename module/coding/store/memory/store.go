// Package memory is the coding module's Store in memory (coding.Store: the
// workspaces' rows, the session's approvals, the agents' held waits), for a
// node on the memory stores and for tests. It models the store's failures:
// a done context, a store made unavailable (Unavailable) and one call made
// to fail (FailNext) all answer unavailable.
package memory

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/host"
)

// The operations FailNext names.
const (
	OpCreate           = "create"
	OpGet              = "get"
	OpList             = "list"
	OpMaterialize      = "materialize"
	OpSetHead          = "set_head"
	OpSetLeftOut       = "set_left_out"
	OpClose            = "close"
	OpPrune            = "prune"
	OpClosed           = "closed"
	OpHeld             = "held"
	OpDelete           = "delete"
	OpDeleteSession    = "delete_session"
	OpRememberApproval = "remember_approval"
	OpApproval         = "approval"
	OpAddWait          = "add_wait"
	OpListWaits        = "list_waits"
	OpRemoveWaits      = "remove_waits"
	OpDueWaits         = "due_waits"
	OpDeleteActor      = "delete_actor"
)

// Store is the in-memory store. Safe for concurrent use.
type Store struct {
	mu        sync.Mutex
	rows      map[string]coding.Workspace
	approvals map[[2]string]string // session, key → by
	// approvedAt is when each approval was given
	approvedAt map[[2]string]time.Time
	waits      []host.Wait // in the order they were added
	down       bool
	failNext   map[string]int
}

var _ coding.Store = (*Store)(nil)

// New is an empty store.
func New() *Store {
	return &Store{rows: map[string]coding.Workspace{}, approvals: map[[2]string]string{}, approvedAt: map[[2]string]time.Time{}, failNext: map[string]int{}}
}

// Unavailable makes every call answer unavailable (true) or work again
// (false): the store's outage.
func (s *Store) Unavailable(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
}

// FailNext makes the next n calls of op answer unavailable.
func (s *Store) FailNext(op string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext[op] += n
}

// enter takes the store's lock, or says why the call cannot be carried
// (the lock not held then).
func (s *Store) enter(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("coding store: "+op, err)
	}
	s.mu.Lock()
	if s.down {
		s.mu.Unlock()
		return domain.Unavailable("coding store: "+op+": down", nil)
	}
	if s.failNext[op] > 0 {
		s.failNext[op]--
		s.mu.Unlock()
		return domain.Unavailable("coding store: "+op+": injected failure", nil)
	}
	return nil
}

func utc(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}

// clone is w with its own copy of the policy, its times in UTC.
func clone(w coding.Workspace) coding.Workspace {
	if w.Policy != nil {
		w.Policy = append(json.RawMessage(nil), w.Policy...)
	}
	w.OpenedAt, w.ClosedAt = utc(w.OpenedAt), utc(w.ClosedAt)
	return w
}

func sorted(ws []coding.Workspace) []coding.Workspace {
	sort.Slice(ws, func(i, j int) bool {
		if !ws[i].OpenedAt.Equal(ws[j].OpenedAt) {
			return ws[i].OpenedAt.Before(ws[j].OpenedAt)
		}
		return ws[i].Actor < ws[j].Actor
	})
	return ws
}

// Create implements coding.Store.
func (s *Store) Create(ctx context.Context, w coding.Workspace) (coding.Workspace, bool, error) {
	if err := s.enter(ctx, OpCreate); err != nil {
		return coding.Workspace{}, false, err
	}
	defer s.mu.Unlock()
	if have, ok := s.rows[w.Actor]; ok {
		return clone(have), false, nil
	}
	s.rows[w.Actor] = clone(w)
	return clone(w), true, nil
}

// Get implements coding.Store.
func (s *Store) Get(ctx context.Context, actor string) (coding.Workspace, error) {
	if err := s.enter(ctx, OpGet); err != nil {
		return coding.Workspace{}, err
	}
	defer s.mu.Unlock()
	w, ok := s.rows[actor]
	if !ok {
		return coding.Workspace{}, coding.WorkspaceNotFound(actor)
	}
	return clone(w), nil
}

// List implements coding.Store.
func (s *Store) List(ctx context.Context, session string) ([]coding.Workspace, error) {
	if err := s.enter(ctx, OpList); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []coding.Workspace{}
	for _, w := range s.rows {
		if w.Session == session {
			out = append(out, clone(w))
		}
	}
	return sorted(out), nil
}

// update applies fn to actor's row and keeps what it changed.
func (s *Store) update(ctx context.Context, op, actor string, fn func(w *coding.Workspace) error) (coding.Workspace, error) {
	if err := s.enter(ctx, op); err != nil {
		return coding.Workspace{}, err
	}
	defer s.mu.Unlock()
	w, ok := s.rows[actor]
	if !ok {
		return coding.Workspace{}, coding.WorkspaceNotFound(actor)
	}
	if err := fn(&w); err != nil {
		return coding.Workspace{}, err
	}
	s.rows[actor] = w
	return clone(w), nil
}

// Materialize implements coding.Store.
func (s *Store) Materialize(ctx context.Context, actor string, p coding.Placed) (coding.Workspace, error) {
	return s.update(ctx, OpMaterialize, actor, func(w *coding.Workspace) error {
		switch {
		case w.State == coding.StateOpen && w.Clone == p.Clone:
			return nil
		case w.State != coding.StateForked:
			return coding.WrongState(actor, w.State, coding.StateForked)
		}
		w.State, w.Node, w.Clone, w.StateDir, w.Branch, w.Base, w.Head = coding.StateOpen, p.Node, p.Clone, p.StateDir, p.Branch, p.Base, p.Head
		return nil
	})
}

// SetLeftOut implements coding.Store.
func (s *Store) SetLeftOut(ctx context.Context, actor string, l coding.LeftOut) error {
	_, err := s.update(ctx, OpSetLeftOut, actor, func(w *coding.Workspace) error {
		if w.State != coding.StateOpen {
			return coding.WrongState(actor, w.State, coding.StateOpen)
		}
		w.LeftOut = coding.LeftOut{Names: append([]string(nil), l.Names...), Total: l.Total, Hidden: l.Hidden, Only: l.Only}
		return nil
	})
	return err
}

// SetHead implements coding.Store.
func (s *Store) SetHead(ctx context.Context, actor, head string) error {
	_, err := s.update(ctx, OpSetHead, actor, func(w *coding.Workspace) error {
		if w.State != coding.StateOpen {
			return coding.WrongState(actor, w.State, coding.StateOpen)
		}
		w.Head = head
		return nil
	})
	return err
}

// Close implements coding.Store.
func (s *Store) Close(ctx context.Context, actor string, at time.Time) error {
	_, err := s.update(ctx, OpClose, actor, func(w *coding.Workspace) error {
		if w.State == coding.StateClosed || w.State == coding.StatePruned {
			return nil
		}
		w.State, w.ClosedAt = coding.StateClosed, utc(at)
		return nil
	})
	return err
}

// Prune implements coding.Store.
func (s *Store) Prune(ctx context.Context, actor string) error {
	_, err := s.update(ctx, OpPrune, actor, func(w *coding.Workspace) error {
		switch w.State {
		case coding.StatePruned:
			return nil
		case coding.StateClosed:
			w.State = coding.StatePruned
			return nil
		}
		return coding.WrongState(actor, w.State, coding.StateClosed)
	})
	return err
}

// Closed implements coding.Store.
func (s *Store) Closed(ctx context.Context, before time.Time, limit int) ([]coding.Workspace, error) {
	if err := s.enter(ctx, OpClosed); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []coding.Workspace{}
	for _, w := range s.rows {
		if w.State == coding.StateClosed && !w.ClosedAt.After(before.Truncate(time.Microsecond)) {
			out = append(out, clone(w))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].ClosedAt.Equal(out[j].ClosedAt) {
			return out[i].ClosedAt.Before(out[j].ClosedAt)
		}
		return out[i].Actor < out[j].Actor
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Held implements coding.Store.
func (s *Store) Held(ctx context.Context, node string) ([]coding.Workspace, error) {
	if err := s.enter(ctx, OpHeld); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []coding.Workspace{}
	for _, w := range s.rows {
		if w.State == coding.StateOpen && w.Node == node {
			out = append(out, clone(w))
		}
	}
	return sorted(out), nil
}

// Delete implements coding.Store.
func (s *Store) Delete(ctx context.Context, actor string) error {
	if err := s.enter(ctx, OpDelete); err != nil {
		return err
	}
	defer s.mu.Unlock()
	delete(s.rows, actor)
	s.waits = slices.DeleteFunc(s.waits, func(w host.Wait) bool { return w.Actor == actor })
	return nil
}

// DeleteSession implements coding.Store.
func (s *Store) DeleteSession(ctx context.Context, session string) ([]coding.Workspace, error) {
	if err := s.enter(ctx, OpDeleteSession); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []coding.Workspace{}
	for a, w := range s.rows {
		if w.Session == session {
			out = append(out, clone(w))
			delete(s.rows, a)
		}
	}
	for k := range s.approvals {
		if k[0] == session {
			delete(s.approvals, k)
			delete(s.approvedAt, k)
		}
	}
	s.waits = slices.DeleteFunc(s.waits, func(w host.Wait) bool { return w.Session == session })
	sort.Slice(out, func(i, j int) bool { return out[i].Actor < out[j].Actor })
	return out, nil
}

// RememberApproval implements coding.ApprovalStore.
func (s *Store) RememberApproval(ctx context.Context, session, key, by string, at time.Time) error {
	if err := s.enter(ctx, OpRememberApproval); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if _, ok := s.approvals[[2]string{session, key}]; !ok {
		s.approvals[[2]string{session, key}] = by
		s.approvedAt[[2]string{session, key}] = at.UTC().Truncate(time.Microsecond)
	}
	return nil
}

// Approval implements coding.ApprovalStore.
func (s *Store) Approval(ctx context.Context, session, key string) (string, bool, error) {
	if err := s.enter(ctx, OpApproval); err != nil {
		return "", false, err
	}
	defer s.mu.Unlock()
	by, ok := s.approvals[[2]string{session, key}]
	return by, ok, nil
}

func norm(w host.Wait) host.Wait {
	w.Deadline = w.Deadline.UTC().Truncate(time.Microsecond)
	return w
}

// AddWait implements host.Store.
func (s *Store) AddWait(ctx context.Context, w host.Wait) error {
	if err := s.enter(ctx, OpAddWait); err != nil {
		return err
	}
	defer s.mu.Unlock()
	for _, have := range s.waits {
		if have.ID == w.ID {
			return nil
		}
	}
	s.waits = append(s.waits, norm(w))
	return nil
}

// ListWaits implements host.Store.
func (s *Store) ListWaits(ctx context.Context, actor string) ([]host.Wait, error) {
	if err := s.enter(ctx, OpListWaits); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []host.Wait{}
	for _, w := range s.waits {
		if w.Actor == actor {
			out = append(out, w)
		}
	}
	return out, nil
}

// RemoveWaits implements host.Store.
func (s *Store) RemoveWaits(ctx context.Context, actor string, ids []string) error {
	if err := s.enter(ctx, OpRemoveWaits); err != nil {
		return err
	}
	defer s.mu.Unlock()
	s.waits = slices.DeleteFunc(s.waits, func(w host.Wait) bool { return w.Actor == actor && slices.Contains(ids, w.ID) })
	return nil
}

// DueWaits implements host.Store.
func (s *Store) DueWaits(ctx context.Context, now time.Time) ([]host.Wait, error) {
	if err := s.enter(ctx, OpDueWaits); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []host.Wait{}
	for _, w := range s.waits {
		if !w.Deadline.After(now.Truncate(time.Microsecond)) {
			out = append(out, w)
		}
	}
	return out, nil
}

// DeleteActor implements host.Store.
func (s *Store) DeleteActor(ctx context.Context, actor string) (int, error) {
	if err := s.enter(ctx, OpDeleteActor); err != nil {
		return 0, err
	}
	defer s.mu.Unlock()
	n := len(s.waits)
	s.waits = slices.DeleteFunc(s.waits, func(w host.Wait) bool { return w.Actor == actor })
	return n - len(s.waits), nil
}
