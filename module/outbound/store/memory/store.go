// Package memory is the outbound module's in-memory Store: the cursors and
// the attempt log in maps under one lock. It models the failure modes a
// real store has (a done context, the store down, one call failing), so
// the module's tests can provoke them.
package memory

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/outbound"
)

// Operations FailNext names.
const (
	OpOpen          = "open"
	OpCursors       = "cursors"
	OpClaim         = "claim"
	OpAdvance       = "advance"
	OpFail          = "fail"
	OpClose         = "close"
	OpFinish        = "finish"
	OpAttempts      = "attempts"
	OpSessionsAfter = "sessions_after"
	OpDeleteSession = "delete_session"
	OpRemove        = "remove"
	OpDeadLetters   = "dead_letters"
)

type key struct{ session, ingress string }

// Store is the in-memory store. Safe for concurrent use.
type Store struct {
	mu          sync.Mutex
	cursors     map[key]outbound.Cursor
	attempts    []outbound.Attempt
	unavailable bool
	failNext    map[string]int
}

var _ outbound.Store = (*Store)(nil)

// New is an empty store.
func New() *Store {
	return &Store{cursors: map[key]outbound.Cursor{}, failNext: map[string]int{}}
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
		return domain.Unavailable("outbound store: "+op, err)
	}
	if s.unavailable {
		return domain.Unavailable("outbound store: "+op+": down", nil)
	}
	if s.failNext[op] > 0 {
		s.failNext[op]--
		return domain.Unavailable("outbound store: "+op+": injected failure", nil)
	}
	return nil
}

func clone(c outbound.Cursor) outbound.Cursor {
	c.Target = c.Target.Clone()
	// the stores keep a time to the microsecond, the finest Postgres keeps
	for _, t := range []*time.Time{&c.LastAttemptAt, &c.NextAt, &c.LeaseUntil, &c.CreatedAt, &c.UpdatedAt} {
		*t = t.Truncate(time.Microsecond)
	}
	return c
}

func (s *Store) Open(ctx context.Context, c outbound.Cursor) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpOpen); err != nil {
		return err
	}
	k := key{c.Session, c.Ingress}
	if _, ok := s.cursors[k]; !ok {
		s.cursors[k] = clone(c)
	}
	return nil
}

func (s *Store) Cursors(ctx context.Context, q outbound.CursorQuery) ([]outbound.Cursor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpCursors); err != nil {
		return nil, err
	}
	var out []outbound.Cursor
	for k, c := range s.cursors {
		if (q.Session != "" && k.session != q.Session) || (q.Session == "" && c.Done) {
			continue
		}
		out = append(out, clone(c))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Session != out[j].Session {
			return out[i].Session < out[j].Session
		}
		return out[i].Ingress < out[j].Ingress
	})
	return out, nil
}

// update applies fn to the cursor (session, ingress) under the lock.
func (s *Store) update(ctx context.Context, op, session, ingress string, fn func(c *outbound.Cursor)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, op); err != nil {
		return err
	}
	k := key{session, ingress}
	c, ok := s.cursors[k]
	if !ok {
		return outbound.CursorNotFound(session, ingress)
	}
	fn(&c)
	s.cursors[k] = clone(c)
	return nil
}

func (s *Store) Claim(ctx context.Context, session, ingress, node string, until, now time.Time) (bool, error) {
	var ok bool
	now = now.Truncate(time.Microsecond)
	err := s.update(ctx, OpClaim, session, ingress, func(c *outbound.Cursor) {
		if c.Owner == "" || c.Owner == node || !c.LeaseUntil.After(now) {
			c.Owner, c.LeaseUntil, ok = node, until, true
		}
	})
	return ok, err
}

func (s *Store) Advance(ctx context.Context, session, ingress string, pos, delivered int64, at time.Time) error {
	return s.update(ctx, OpAdvance, session, ingress, func(c *outbound.Cursor) {
		if pos <= c.Position {
			return
		}
		c.Position, c.Delivered = pos, c.Delivered+delivered
		c.Attempts, c.LastError, c.NextAt, c.UpdatedAt = 0, "", time.Time{}, at
	})
}

func (s *Store) Fail(ctx context.Context, a outbound.Attempt, next time.Time) error {
	return s.update(ctx, OpFail, a.Session, a.Ingress, func(c *outbound.Cursor) {
		a.At = a.At.Truncate(time.Microsecond)
		s.attempts = append(s.attempts, a)
		if a.Pos <= c.Position {
			return
		}
		c.LastError, c.LastAttemptAt, c.UpdatedAt = a.Error, a.At, a.At
		if a.Dead {
			c.Position, c.Attempts, c.DeadLetters, c.NextAt = a.Pos, 0, c.DeadLetters+1, time.Time{}
			return
		}
		c.Attempts, c.NextAt = c.Attempts+1, next
	})
}

func (s *Store) Close(ctx context.Context, session string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpClose); err != nil {
		return err
	}
	for k, c := range s.cursors {
		if k.session == session && !c.Closing {
			c.Closing, c.UpdatedAt = true, at
			s.cursors[k] = clone(c)
		}
	}
	return nil
}

func (s *Store) Finish(ctx context.Context, session, ingress string, at time.Time) error {
	return s.update(ctx, OpFinish, session, ingress, func(c *outbound.Cursor) {
		if !c.Done {
			c.Done, c.UpdatedAt = true, at
		}
	})
}

func (s *Store) Attempts(ctx context.Context, session string, limit int) ([]outbound.Attempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpAttempts); err != nil {
		return nil, err
	}
	var out []outbound.Attempt
	for _, a := range s.attempts {
		if a.Session == session {
			out = append(out, a)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func (s *Store) Remove(ctx context.Context, session, ingress string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpRemove); err != nil {
		return false, err
	}
	k := key{session, ingress}
	_, ok := s.cursors[k]
	delete(s.cursors, k)
	kept := s.attempts[:0]
	for _, a := range s.attempts {
		if a.Session != session || a.Ingress != ingress {
			kept = append(kept, a)
		}
	}
	s.attempts = kept
	return ok, nil
}

func (s *Store) DeleteSession(ctx context.Context, session string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteSession); err != nil {
		return err
	}
	for k := range s.cursors {
		if k.session == session {
			delete(s.cursors, k)
		}
	}
	kept := s.attempts[:0]
	for _, a := range s.attempts {
		if a.Session != session {
			kept = append(kept, a)
		}
	}
	s.attempts = kept
	return nil
}

// DeadLetters implements outbound.Store.
func (s *Store) DeadLetters(ctx context.Context, since time.Time) ([]outbound.DeadLetterGroup, error) {
	since = since.Truncate(time.Microsecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeadLetters); err != nil {
		return nil, err
	}
	type gk struct{ app, ingress string }
	groups := map[gk]*outbound.DeadLetterGroup{}
	sessions := map[gk]map[string]bool{}
	for _, a := range s.attempts { // oldest first
		c, ok := s.cursors[key{a.Session, a.Ingress}]
		if !ok || !a.Dead || a.At.Before(since) {
			continue
		}
		k := gk{c.App, a.Ingress}
		g := groups[k]
		if g == nil {
			g = &outbound.DeadLetterGroup{App: c.App, Ingress: a.Ingress, FirstAt: a.At, LastAt: a.At}
			groups[k], sessions[k] = g, map[string]bool{}
		}
		g.Count++
		sessions[k][a.Session] = true
		if a.At.Before(g.FirstAt) {
			g.FirstAt = a.At
		}
		if a.At.After(g.LastAt) {
			g.LastAt = a.At
		}
		g.LastError, g.LastStatus = a.Error, a.Status
	}
	out := make([]outbound.DeadLetterGroup, 0, len(groups))
	for k, g := range groups {
		g.Sessions = int64(len(sessions[k]))
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].App != out[j].App {
			return out[i].App < out[j].App
		}
		return out[i].Ingress < out[j].Ingress
	})
	return out, nil
}

// SessionsAfter implements outbound.Store.
func (s *Store) SessionsAfter(ctx context.Context, after string, limit int) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSessionsAfter); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for k := range s.cursors {
		if k.session > after && !seen[k.session] {
			seen[k.session] = true
			out = append(out, k.session)
		}
	}
	sort.Strings(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
