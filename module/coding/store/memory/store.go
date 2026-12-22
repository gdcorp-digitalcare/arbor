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
	OpSetHost          = "set_host"
	OpHosts            = "hosts"
	OpAttend           = "attend"
	OpRelease          = "release"
	OpDelete           = "delete"
	OpDeleteSession    = "delete_session"
	OpRememberApproval = "remember_approval"
	OpApproval         = "approval"
	OpAddWait          = "add_wait"
	OpListWaits        = "list_waits"
	OpRemoveWaits      = "remove_waits"
	OpDueWaits         = "due_waits"
	OpDeleteActor      = "delete_actor"
	OpEnvironment      = "environment"
	OpRecordCall       = "record_call"
	OpForgetCalls      = "forget_calls"
	OpEndCall          = "end_call"
	OpOweDestroy       = "owe_destroy"
	OpDueDestroys      = "due_destroys"
	OpDestroyAttempted = "destroy_attempted"
	OpDestroyDone      = "destroy_done"
	OpOwedDestroys     = "owed_destroys"
)

// Store is the in-memory store. Safe for concurrent use.
type Store struct {
	mu        sync.Mutex
	rows      map[string]coding.Workspace
	approvals map[[2]string]string // session, key → by
	// approvedAt is when each approval was given
	approvedAt map[[2]string]time.Time
	waits      []host.Wait                     // in the order they were added
	callsSent  map[[2]string]coding.CallRecord // actor, call id → the record
	owed       map[[2]string]coding.OwedDestroy
	down       bool
	failNext   map[string]int
	env        string
	calls      int
}

var _ coding.Store = (*Store)(nil)

// New is an empty store.
func New() *Store {
	return &Store{rows: map[string]coding.Workspace{}, approvals: map[[2]string]string{}, approvedAt: map[[2]string]time.Time{}, callsSent: map[[2]string]coding.CallRecord{}, owed: map[[2]string]coding.OwedDestroy{}, failNext: map[string]int{}}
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
	s.calls++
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
	h := &w.Host
	h.Deadline, h.AttendUntil, h.SavedAt, h.EndsBy = utc(h.Deadline), utc(h.AttendUntil), utc(h.SavedAt), utc(h.EndsBy)
	h.NextAt, h.CreatedAt, h.ActiveAt, h.StateAt = utc(h.NextAt), utc(h.CreatedAt), utc(h.ActiveAt), utc(h.StateAt)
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

// SetHost implements coding.Store.
func (s *Store) SetHost(ctx context.Context, actor string, version int, to coding.HostPlacement) (coding.Workspace, bool, error) {
	if err := s.enter(ctx, OpSetHost); err != nil {
		return coding.Workspace{}, false, err
	}
	defer s.mu.Unlock()
	if !to.State.Valid() {
		return coding.Workspace{}, false, coding.HostInvalid(actor, to.State)
	}
	w, ok := s.rows[actor]
	if !ok {
		return coding.Workspace{}, false, coding.WorkspaceNotFound(actor)
	}
	if !w.Host.Remote() {
		return coding.Workspace{}, false, coding.WrongState(actor, "local", "remote")
	}
	if w.Host.Version != version {
		return clone(w), false, nil
	}
	if w.Host.State == coding.HostClosed {
		return coding.Workspace{}, false, coding.WrongState(actor, "closed host", "a host not closed")
	}
	if to.Generation < w.Host.Generation {
		return coding.Workspace{}, false, coding.HostGeneration(actor, to.Generation, w.Host.Generation)
	}
	to.Version = version + 1
	to.AttendNode, to.AttendUntil = w.Host.AttendNode, w.Host.AttendUntil
	w.Host = to
	s.rows[actor] = clone(w)
	return clone(w), true, nil
}

// Hosts implements coding.Store.
func (s *Store) Hosts(ctx context.Context, states []coding.HostState, node string, now time.Time, limit int) ([]coding.Workspace, error) {
	if err := s.enter(ctx, OpHosts); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	now = utc(now)
	out := []coding.Workspace{}
	for _, w := range s.rows {
		h := w.Host
		if !h.Remote() || !slices.Contains(states, h.State) || utc(h.NextAt).After(now) {
			continue
		}
		if h.AttendNode != "" && h.AttendNode != node && utc(h.AttendUntil).After(now) {
			continue
		}
		out = append(out, clone(w))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Host.NextAt.Equal(out[j].Host.NextAt) {
			return out[i].Host.NextAt.Before(out[j].Host.NextAt)
		}
		return out[i].Actor < out[j].Actor
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Attend implements coding.Store.
func (s *Store) Attend(ctx context.Context, actor, node string, now, until time.Time) (bool, error) {
	if err := s.enter(ctx, OpAttend); err != nil {
		return false, err
	}
	defer s.mu.Unlock()
	if err := coding.CheckLease(actor, node, now, until); err != nil {
		return false, err
	}
	w, ok := s.rows[actor]
	if !ok {
		return false, coding.WorkspaceNotFound(actor)
	}
	if !w.Host.Remote() {
		return false, coding.WrongState(actor, "local", "remote")
	}
	now = utc(now)
	if w.Host.AttendNode != "" && w.Host.AttendNode != node && w.Host.AttendUntil.After(now) {
		return false, nil
	}
	w.Host.AttendNode, w.Host.AttendUntil = node, utc(until)
	s.rows[actor] = w
	return true, nil
}

// Release implements coding.Store.
func (s *Store) Release(ctx context.Context, actor, node string) error {
	if err := s.enter(ctx, OpRelease); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if w, ok := s.rows[actor]; ok && w.Host.AttendNode == node && node != "" {
		w.Host.AttendNode, w.Host.AttendUntil = "", time.Time{}
		s.rows[actor] = w
	}
	return nil
}

// Delete implements coding.Store.
func (s *Store) Delete(ctx context.Context, actor string) (coding.Workspace, bool, error) {
	if err := s.enter(ctx, OpDelete); err != nil {
		return coding.Workspace{}, false, err
	}
	defer s.mu.Unlock()
	w, found := s.rows[actor]
	delete(s.rows, actor)
	s.waits = slices.DeleteFunc(s.waits, func(w host.Wait) bool { return w.Actor == actor })
	for k := range s.callsSent {
		if k[0] == actor {
			delete(s.callsSent, k)
		}
	}
	if !found {
		return coding.Workspace{}, false, nil
	}
	return clone(w), true, nil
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
	for k, c := range s.callsSent {
		if c.Session == session {
			delete(s.callsSent, k)
		}
	}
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

// Calls is how many calls the store has been asked, failed ones included, for the tests that
// say something asked it nothing.
func (s *Store) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// ApprovalCount is how many approvals the store holds, for the tests that say
// something wrote none.
func (s *Store) ApprovalCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.approvals)
}

// Environment implements coding.Store.
func (s *Store) Environment(ctx context.Context, proposed string, _ time.Time) (string, error) {
	if err := s.enter(ctx, OpEnvironment); err != nil {
		return "", err
	}
	defer s.mu.Unlock()
	if s.env == "" {
		s.env = proposed
	}
	return s.env, nil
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

// RecordCall implements coding.CallStore.
func (s *Store) RecordCall(ctx context.Context, r coding.CallRecord) (coding.CallRecord, bool, error) {
	if err := s.enter(ctx, OpRecordCall); err != nil {
		return coding.CallRecord{}, false, err
	}
	defer s.mu.Unlock()
	k := [2]string{r.Actor, r.CallID}
	r.At, r.Until = r.At.UTC().Truncate(time.Microsecond), r.Until.UTC().Truncate(time.Microsecond)
	have, ok := s.callsSent[k]
	if !ok || (have.Generation == r.Generation && (have.Holder == r.Holder || !have.Until.After(r.At))) || (have.Outcome == coding.CallRefused && !have.Until.After(r.At)) {
		r.Attempts = 1
		if ok {
			r.Session, r.At, r.Attempts, r.Outcome = have.Session, have.At, have.Attempts+1, have.Outcome
		}
		s.callsSent[k] = r
		return r, true, nil
	}
	return have, false, nil
}

// EndCall implements coding.CallStore.
func (s *Store) EndCall(ctx context.Context, actor, callID, holder, outcome string) error {
	if err := s.enter(ctx, OpEndCall); err != nil {
		return err
	}
	defer s.mu.Unlock()
	k := [2]string{actor, callID}
	if have, ok := s.callsSent[k]; ok && have.Holder == holder {
		have.Until, have.Outcome = time.Time{}, outcome
		s.callsSent[k] = have
	}
	return nil
}

// ForgetCalls implements coding.CallStore.
func (s *Store) ForgetCalls(ctx context.Context, before time.Time) (int, error) {
	if err := s.enter(ctx, OpForgetCalls); err != nil {
		return 0, err
	}
	defer s.mu.Unlock()
	n := 0
	for k, c := range s.callsSent {
		if c.At.Before(before.UTC().Truncate(time.Microsecond)) {
			delete(s.callsSent, k)
			n++
		}
	}
	return n, nil
}

// CallsKept is how many call records the store holds, for the tests that say it forgot.
func (s *Store) CallsKept() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.callsSent)
}

func normOwed(o coding.OwedDestroy) coding.OwedDestroy {
	o.FirstFailure, o.NextAttempt, o.EndsBy = o.FirstFailure.UTC().Truncate(time.Microsecond), o.NextAttempt.UTC().Truncate(time.Microsecond), o.EndsBy.UTC().Truncate(time.Microsecond)
	if len(o.Cause) > coding.MaxSaveCause {
		o.Cause = o.Cause[:coding.MaxSaveCause]
	}
	return o
}

// OweDestroy implements coding.OwedStore.
func (s *Store) OweDestroy(ctx context.Context, o coding.OwedDestroy) error {
	if err := s.enter(ctx, OpOweDestroy); err != nil {
		return err
	}
	defer s.mu.Unlock()
	k := [2]string{o.Backend, o.Handle}
	if _, ok := s.owed[k]; !ok {
		s.owed[k] = normOwed(o)
	}
	return nil
}

// DueDestroys implements coding.OwedStore.
func (s *Store) DueDestroys(ctx context.Context, now time.Time, limit int) ([]coding.OwedDestroy, error) {
	if err := s.enter(ctx, OpDueDestroys); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []coding.OwedDestroy{}
	for _, o := range s.owed {
		if !o.NextAttempt.After(now.UTC().Truncate(time.Microsecond)) {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].FirstFailure.Equal(out[j].FirstFailure) {
			return out[i].FirstFailure.Before(out[j].FirstFailure)
		}
		return out[i].Handle < out[j].Handle
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// DestroyAttempted implements coding.OwedStore.
func (s *Store) DestroyAttempted(ctx context.Context, backend, handle string, next time.Time, cause string) error {
	if err := s.enter(ctx, OpDestroyAttempted); err != nil {
		return err
	}
	defer s.mu.Unlock()
	k := [2]string{backend, handle}
	if o, ok := s.owed[k]; ok {
		o.Attempts++
		o.NextAttempt, o.Cause = next, cause
		s.owed[k] = normOwed(o)
	}
	return nil
}

// DestroyDone implements coding.OwedStore.
func (s *Store) DestroyDone(ctx context.Context, backend, handle string) error {
	if err := s.enter(ctx, OpDestroyDone); err != nil {
		return err
	}
	defer s.mu.Unlock()
	delete(s.owed, [2]string{backend, handle})
	return nil
}

// OwedDestroys implements coding.OwedStore.
func (s *Store) OwedDestroys(ctx context.Context) ([]coding.OwedDestroy, error) {
	if err := s.enter(ctx, OpOwedDestroys); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := make([]coding.OwedDestroy, 0, len(s.owed))
	for _, o := range s.owed {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Handle < out[j].Handle })
	return out, nil
}
