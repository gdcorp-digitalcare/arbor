// Package memory is the memory module's in-memory Store: the notes, the
// session notes' history and the applied calls in maps under one lock. It models the failure modes a
// real store has (a done context, the store down, one call failing), so the
// module's tests can provoke them.
package memory

import (
	"context"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	mem "github.com/loaapp/arbor/module/memory"
)

// Operations FailNext names.
const (
	OpPut             = "put"
	OpDelete          = "delete"
	OpGet             = "get"
	OpList            = "list"
	OpDeleteSession   = "delete_session"
	OpCopySession     = "copy_session"
	OpDeletePartition = "delete_partition"
)

// Store is the in-memory store. Safe for concurrent use.
type Store struct {
	mu          sync.Mutex
	notes       map[mem.Ref]mem.Note
	history     map[mem.Ref][]mem.Revision // a session note's, in order (its seq is its index + 1)
	calls       map[callKey]mem.Result
	unavailable bool
	failNext    map[string]int
}

type callKey struct{ app, session, by, id string }

var _ mem.Store = (*Store)(nil)

// New is an empty store.
func New() *Store {
	return &Store{notes: map[mem.Ref]mem.Note{}, history: map[mem.Ref][]mem.Revision{}, calls: map[callKey]mem.Result{}, failNext: map[string]int{}}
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
// set to fail. Called with s.mu held.
func (s *Store) check(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("memory store: "+op, err)
	}
	if s.unavailable {
		return domain.Unavailable("memory store is down", nil)
	}
	if s.failNext[op] > 0 {
		s.failNext[op]--
		return domain.Unavailable("memory store: "+op+" failed", nil)
	}
	return nil
}

func keyOf(c mem.Call) callKey { return callKey{c.App, c.Session, c.By, c.ID} }

// Put implements mem.Store.
func (s *Store) Put(ctx context.Context, w mem.Write) (mem.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPut); err != nil {
		return mem.Result{}, err
	}
	if w.Call.ID != "" {
		if r, ok := s.calls[keyOf(w.Call)]; ok {
			return r, nil
		}
	}
	if cur, ok := s.notes[w.Ref]; ok && cur.Text == w.Text && cur.Description == w.Description {
		r := mem.Unchanged(w.Ref, cur.Version)
		r.Digest = w.Call.Digest
		if w.Call.ID != "" {
			s.calls[keyOf(w.Call)] = r
		}
		return r, nil
	}
	v := s.notes[w.Ref].Version + 1
	n := mem.Note{App: w.Ref.App, Partition: w.Ref.Partition, Session: w.Ref.Session, Among: w.Ref.Among, Owner: w.Ref.Owner, Key: w.Ref.Key,
		Description: w.Description, Text: w.Text, By: w.Call.By, CallID: w.Call.ID, Version: v, UpdatedAt: w.Call.At.UTC().Truncate(time.Microsecond)}
	s.notes[w.Ref] = n
	if w.Ref.Session != "" {
		s.history[w.Ref] = append(s.history[w.Ref], mem.Revision{Note: n})
	}
	r := mem.Written(w.Ref, v)
	r.Digest = w.Call.Digest
	if w.Call.ID != "" {
		s.calls[keyOf(w.Call)] = r
	}
	return r, nil
}

// Delete implements mem.Store.
func (s *Store) Delete(ctx context.Context, ref mem.Ref, call mem.Call) (mem.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDelete); err != nil {
		return mem.Result{}, err
	}
	if call.ID != "" {
		if r, ok := s.calls[keyOf(call)]; ok {
			return r, nil
		}
	}
	_, had := s.notes[ref]
	delete(s.notes, ref)
	if had && ref.Session != "" {
		s.history[ref] = append(s.history[ref], mem.Tombstone(ref, call))
	}
	r := mem.Deleted(ref, had)
	r.Digest = call.Digest
	if call.ID != "" {
		s.calls[keyOf(call)] = r
	}
	return r, nil
}

// Get implements mem.Store.
func (s *Store) Get(ctx context.Context, ref mem.Ref) (mem.Note, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpGet); err != nil {
		return mem.Note{}, false, err
	}
	n, ok := s.notes[ref]
	return n, ok, nil
}

// List implements mem.Store.
func (s *Store) List(ctx context.Context, f mem.Filter) ([]mem.Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpList); err != nil {
		return nil, err
	}
	out := []mem.Note{}
	for _, n := range s.notes {
		if f.Admits(n) {
			out = append(out, n)
		}
	}
	mem.Sort(out)
	return out, nil
}

// DeleteSession implements mem.Store.
func (s *Store) DeleteSession(ctx context.Context, app, session string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteSession); err != nil {
		return err
	}
	for ref := range s.notes {
		if ref.App == app && ref.Session == session && session != "" {
			delete(s.notes, ref)
		}
	}
	for ref := range s.history {
		if ref.App == app && ref.Session == session && session != "" {
			delete(s.history, ref)
		}
	}
	for k := range s.calls {
		if k.app == app && k.session == session && session != "" {
			delete(s.calls, k)
		}
	}
	return nil
}

// DeletePartition implements mem.Store.
func (s *Store) DeletePartition(ctx context.Context, app, partition string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeletePartition); err != nil {
		return err
	}
	if partition == "" {
		return nil
	}
	for ref := range s.notes {
		if ref.App == app && ref.Partition == partition && ref.Session == "" {
			delete(s.notes, ref)
		}
	}
	return nil
}

// CopySession implements mem.Store.
func (s *Store) CopySession(ctx context.Context, app, from, to string, owners map[string]string, asOf time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpCopySession); err != nil {
		return err
	}
	if from == "" || to == "" || from == to {
		return nil
	}
	for ref, revs := range s.history {
		if ref.App != app || ref.Session != from {
			continue
		}
		upTo := mem.UpTo(revs, asOf)
		if len(upTo) == 0 {
			continue // written after the time
		}
		dst := ref
		dst.Session = to
		if o, ok := owners[ref.Owner]; ok {
			dst.Owner = o
		}
		if _, ok := s.history[dst]; ok {
			continue // copied already, or written since
		}
		copied := make([]mem.Revision, len(upTo))
		for i, r := range upTo {
			r.Note.Session, r.Note.Owner = to, dst.Owner
			copied[i] = r
		}
		s.history[dst] = copied
		last := upTo[len(upTo)-1]
		if _, ok := s.notes[dst]; ok || last.Deleted {
			continue
		}
		n := last.Note
		n.Session, n.Owner = to, dst.Owner
		s.notes[dst] = n
	}
	return nil
}
