// Package memory is the artifacts module's in-memory Store: every
// instance's versions in a map under one lock. It models the failure modes
// a real store has (a done context, the store down, one call failing), so
// the module's tests can provoke them.
package memory

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/artifacts"
)

// Operations FailNext names.
const (
	OpPut           = "put"
	OpDelete        = "delete"
	OpGet           = "get"
	OpList          = "list"
	OpVersions      = "versions"
	OpDeleteSession = "delete_session"
	OpDeleteScope   = "delete_scope"
	OpCopySession   = "copy_session"
)

// Store is the in-memory store. Safe for concurrent use.
type Store struct {
	mu          sync.Mutex
	versions    map[artifacts.ID][]artifacts.Version
	unavailable bool
	failNext    map[string]int
}

var _ artifacts.Store = (*Store)(nil)

// New is an empty store.
func New() *Store {
	return &Store{versions: map[artifacts.ID][]artifacts.Version{}, failNext: map[string]int{}}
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
		return domain.Unavailable("artifacts store: "+op, err)
	}
	if s.unavailable {
		return domain.Unavailable("artifacts store is down", nil)
	}
	if s.failNext[op] > 0 {
		s.failNext[op]--
		return domain.Unavailable("artifacts store: "+op+" failed", nil)
	}
	return nil
}

func clone(v artifacts.Version) artifacts.Version {
	v.Patch = append(json.RawMessage(nil), v.Patch...)
	if len(v.Patch) == 0 {
		v.Patch = nil
	}
	return v
}

// byCall is the version of id call wrote; called with s.mu held.
func (s *Store) byCall(id artifacts.ID, call string) (artifacts.Version, bool) {
	if call == "" {
		return artifacts.Version{}, false
	}
	for _, v := range s.versions[id] {
		if v.CallID == call {
			return clone(v), true
		}
	}
	return artifacts.Version{}, false
}

// appendVersion stores v as the next version; called with s.mu held.
func (s *Store) appendVersion(v artifacts.Version, ifVersion *int) (artifacts.Version, error) {
	id := v.ID
	versions := s.versions[id]
	if err := artifacts.CheckIfVersion(id, ifVersion, len(versions)); err != nil {
		return artifacts.Version{}, err
	}
	if n := len(versions); n > 0 && !versions[n-1].Deleted {
		v.Owner = versions[n-1].Owner // the live instance's owner; a revival takes v's
	}
	v.Version = len(versions) + 1
	v.CreatedAt = v.CreatedAt.UTC().Truncate(time.Microsecond)
	v = clone(v)
	s.versions[id] = append(versions, v)
	return clone(v), nil
}

// Put implements artifacts.Store.
func (s *Store) Put(ctx context.Context, v artifacts.Version, ifVersion *int) (artifacts.Version, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPut); err != nil {
		return artifacts.Version{}, false, err
	}
	if got, ok := s.byCall(v.ID, v.CallID); ok {
		return got, false, nil
	}
	v.Deleted = false
	versions := s.versions[v.ID]
	if err := artifacts.CheckIfVersion(v.ID, ifVersion, len(versions)); err != nil {
		return artifacts.Version{}, false, err
	}
	if n := len(versions); n > 0 {
		last := versions[n-1]
		if !last.Deleted && last.Ref == v.Ref && last.Mime == v.Mime {
			return clone(last), false, nil // the same content: nothing to store
		}
	}
	out, err := s.appendVersion(v, ifVersion)
	return out, err == nil, err
}

// Delete implements artifacts.Store.
func (s *Store) Delete(ctx context.Context, v artifacts.Version, ifVersion *int) (artifacts.Version, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDelete); err != nil {
		return artifacts.Version{}, false, err
	}
	if got, ok := s.byCall(v.ID, v.CallID); ok {
		return got, false, nil
	}
	versions := s.versions[v.ID]
	if len(versions) == 0 || versions[len(versions)-1].Deleted {
		return artifacts.Version{}, false, artifacts.NotFound(v.ID, 0)
	}
	out, err := s.appendVersion(artifacts.Tombstone(v), ifVersion)
	return out, err == nil, err
}

// Get implements artifacts.Store.
func (s *Store) Get(ctx context.Context, id artifacts.ID, version int) (artifacts.Version, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpGet); err != nil {
		return artifacts.Version{}, err
	}
	versions := s.versions[id]
	switch {
	case version == 0 && len(versions) > 0 && !versions[len(versions)-1].Deleted:
		return clone(versions[len(versions)-1]), nil
	case version > 0 && version <= len(versions):
		return clone(versions[version-1]), nil
	}
	return artifacts.Version{}, artifacts.NotFound(id, version)
}

// List implements artifacts.Store.
func (s *Store) List(ctx context.Context, f artifacts.Filter) ([]artifacts.Version, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpList); err != nil {
		return nil, err
	}
	out := []artifacts.Version{}
	for id, versions := range s.versions {
		if len(versions) == 0 || !f.Admits(id) {
			continue
		}
		if latest := versions[len(versions)-1]; (!latest.Deleted || f.Tombstoned) && f.AdmitsVersion(latest) {
			out = append(out, clone(latest))
		}
	}
	artifacts.SortVersions(out)
	return out, nil
}

// Versions implements artifacts.Store.
func (s *Store) Versions(ctx context.Context, id artifacts.ID) ([]artifacts.Version, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpVersions); err != nil {
		return nil, err
	}
	versions := s.versions[id]
	if len(versions) == 0 {
		return nil, artifacts.NotFound(id, 0)
	}
	out := make([]artifacts.Version, 0, len(versions))
	for _, v := range versions {
		out = append(out, clone(v))
	}
	return out, nil
}

// DeleteSession implements artifacts.Store.
func (s *Store) DeleteSession(ctx context.Context, app, session string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteSession); err != nil {
		return 0, err
	}
	n := 0
	for id := range s.versions {
		if id.App == app && artifacts.InSessionTree(id.Scope, session) {
			delete(s.versions, id)
			n++
		}
	}
	return n, nil
}

// DeleteScope implements artifacts.Store.
func (s *Store) DeleteScope(ctx context.Context, app, scope string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteScope); err != nil {
		return 0, err
	}
	n := 0
	for id := range s.versions {
		if id.App == app && id.Scope == scope {
			delete(s.versions, id)
			n++
		}
	}
	return n, nil
}

// CopySession implements artifacts.Store.
func (s *Store) CopySession(ctx context.Context, app, from, to string, asOf time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpCopySession); err != nil {
		return err
	}
	src, dst := artifacts.SessionScope(from), artifacts.SessionScope(to)
	for id, versions := range s.versions {
		if id.App != app || id.Scope != src {
			continue
		}
		fid := id
		fid.Scope = dst
		have := s.versions[fid]
		for _, v := range versions {
			if !asOf.IsZero() && v.CreatedAt.After(asOf.Truncate(time.Microsecond)) {
				break // written after the fork's position, and so is every later one
			}
			if v.Version <= len(have) {
				continue // the fork has it already
			}
			c := clone(v)
			c.ID = fid
			have = append(have, c)
		}
		if len(have) > 0 {
			s.versions[fid] = have
		}
	}
	return nil
}
