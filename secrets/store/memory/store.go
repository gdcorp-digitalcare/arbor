// Package memory is the secret plane's in-memory Store: the records in a
// map under one lock. It models the failure modes a real store has (a done
// context, the store down, one call failing) and tells of every change as
// Postgres's notify does, so the plane's and the cache's tests can provoke
// them.
package memory

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
)

type key struct {
	scope domain.ScopeKey
	kind  secrets.Kind
	name  string
}

// Store is the in-memory secret plane. Safe for concurrent use.
type Store struct {
	mu          sync.Mutex
	recs        map[key]secrets.Record
	unavailable bool
	failNext    map[string]error
	watchers    []chan secrets.Change
}

var (
	_ secrets.Store   = (*Store)(nil)
	_ secrets.Watcher = (*Store)(nil)
)

// New is an empty store.
func New() *Store { return &Store{recs: map[key]secrets.Record{}, failNext: map[string]error{}} }

// Unavailable makes every call fail as unavailable (true) or work again.
func (s *Store) Unavailable(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unavailable = down
}

// FailNext makes the next call of op (a storetest.Op constant) fail once
// with err, applying nothing; a nil err fails it as unavailable.
func (s *Store) FailNext(op string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		err = domain.Unavailable("secret store unavailable: "+op+" (injected)", nil)
	}
	s.failNext[op] = err
}

func (s *Store) check(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("secret store unavailable: the caller's context is done", err)
	}
	if s.unavailable {
		return domain.Unavailable("secret store unavailable", nil)
	}
	if err, ok := s.failNext[op]; ok {
		delete(s.failNext, op)
		return err
	}
	return nil
}

// tell hands a change to every watcher; caller holds the lock. A watcher
// that does not keep up loses a change rather than stalling a write (its
// cache's TTL still bounds what it serves).
func (s *Store) tell(c secrets.Change) {
	for _, w := range s.watchers {
		select {
		case w <- c:
		default:
		}
	}
}

func clone(r secrets.Record) secrets.Record {
	r.Envelope.Data = slices.Clone(r.Envelope.Data)
	r.CreatedAt = r.CreatedAt.UTC().Truncate(time.Microsecond)
	r.RotatedAt = r.RotatedAt.UTC().Truncate(time.Microsecond)
	if r.Previous != nil {
		p := *r.Previous
		p.Envelope.Data = slices.Clone(p.Envelope.Data)
		p.Until = p.Until.UTC().Truncate(time.Microsecond)
		r.Previous = &p
	}
	return r
}

// Get implements secrets.Store.
func (s *Store) Get(ctx context.Context, scope domain.ScopeKey, kind secrets.Kind, name string) (secrets.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, "Get"); err != nil {
		return secrets.Record{}, err
	}
	r, ok := s.recs[key{scope, kind, name}]
	if !ok {
		return secrets.Record{}, secrets.NotFound(scope, kind, name)
	}
	return clone(r), nil
}

// List implements secrets.Store.
func (s *Store) List(ctx context.Context, f secrets.Filter) ([]secrets.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, "List"); err != nil {
		return nil, err
	}
	out := []secrets.Record{}
	for k, r := range s.recs {
		if k.kind != f.Kind {
			continue
		}
		if f.Under && f.Scope.Covers(k.scope) || !f.Under && f.Scope == k.scope {
			out = append(out, clone(r))
		}
	}
	slices.SortFunc(out, secrets.CompareRecords)
	return out, nil
}

// Write implements secrets.Store.
func (s *Store) Write(ctx context.Context, r secrets.Record, prev int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, "Write"); err != nil {
		return err
	}
	if err := secrets.CheckWrite(r, prev); err != nil {
		return err
	}
	k := key{r.Scope, r.Kind, r.Name}
	cur, ok := s.recs[k]
	if (!ok && prev != 0) || (ok && cur.Version != prev) {
		return secrets.StaleVersion(r.Scope, r.Kind, r.Name, prev)
	}
	s.recs[k] = clone(r)
	s.tell(secrets.Change{Scope: r.Scope, Kind: r.Kind, Name: r.Name})
	return nil
}

// Delete implements secrets.Store.
func (s *Store) Delete(ctx context.Context, scope domain.ScopeKey, kind secrets.Kind, name string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, "Delete"); err != nil {
		return false, err
	}
	k := key{scope, kind, name}
	if _, ok := s.recs[k]; !ok {
		return false, nil
	}
	delete(s.recs, k)
	s.tell(secrets.Change{Scope: scope, Kind: kind, Name: name})
	return true, nil
}

// DeleteUnder implements secrets.Store.
func (s *Store) DeleteUnder(ctx context.Context, scope domain.ScopeKey) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, "DeleteUnder"); err != nil {
		return 0, err
	}
	if err := scope.Check("scope"); err != nil {
		return 0, err
	}
	n := 0
	for k := range s.recs {
		if scope.Covers(k.scope) {
			delete(s.recs, k)
			n++
		}
	}
	if n > 0 {
		s.tell(secrets.Change{Scope: scope})
	}
	return n, nil
}

// Watch implements secrets.Watcher: changes until ctx is done.
func (s *Store) Watch(ctx context.Context) (<-chan secrets.Change, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan secrets.Change, 64)
	s.watchers = append(s.watchers, ch)
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.watchers = slices.DeleteFunc(s.watchers, func(w chan secrets.Change) bool { return w == ch })
		close(ch)
	}()
	return ch, nil
}
