// Package memory is the schedules module's in-memory Store: the runs and
// the firing log in maps under one lock. It models the failure modes a
// real store has (a done context, the store down, one call failing), so
// the module's tests can provoke them.
package memory

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/schedules"
)

// Operations FailNext names.
const (
	OpArm     = "arm"
	OpRuns    = "runs"
	OpClaim   = "claim"
	OpRecord  = "record"
	OpAdvance = "advance"
	OpFirings = "firings"
)

type key struct{ app, name string }

// Store is the in-memory store. Safe for concurrent use.
type Store struct {
	mu          sync.Mutex
	runs        map[key]schedules.Run
	firings     map[key][]schedules.Firing // oldest first
	unavailable bool
	failNext    map[string]int
}

var _ schedules.Store = (*Store)(nil)

// New is an empty store.
func New() *Store {
	return &Store{runs: map[key]schedules.Run{}, firings: map[key][]schedules.Firing{}, failNext: map[string]int{}}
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
		return domain.Unavailable("schedules store: "+op, err)
	}
	if s.unavailable {
		return domain.Unavailable("schedules store: "+op+": down", nil)
	}
	if s.failNext[op] > 0 {
		s.failNext[op]--
		return domain.Unavailable("schedules store: "+op+": injected failure", nil)
	}
	return nil
}

func utc(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}

// Arm implements schedules.Store.
func (s *Store) Arm(ctx context.Context, app, name, spec string, next, now time.Time) (schedules.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpArm); err != nil {
		return schedules.Run{}, err
	}
	k := key{app, name}
	r, ok := s.runs[k]
	switch {
	case !ok && spec == "":
		return schedules.Run{}, nil
	case !ok:
		r = schedules.Run{App: app, Name: name, Spec: spec, NextAt: utc(next), CreatedAt: utc(now), UpdatedAt: utc(now)}
	case r.Spec == spec:
		return r, nil
	default:
		r.Spec, r.Attempts, r.RetryAt, r.UpdatedAt = spec, 0, time.Time{}, utc(now)
		r.NextAt = utc(next)
		if spec == "" {
			r.NextAt = time.Time{}
		}
	}
	s.runs[k] = r
	return r, nil
}

// Runs implements schedules.Store.
func (s *Store) Runs(ctx context.Context, app string) ([]schedules.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpRuns); err != nil {
		return nil, err
	}
	out := []schedules.Run{}
	for k, r := range s.runs {
		if app == "" || k.app == app {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].App != out[j].App {
			return out[i].App < out[j].App
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Claim implements schedules.Store.
func (s *Store) Claim(ctx context.Context, app, name string, tick time.Time, node string, until, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpClaim); err != nil {
		return false, err
	}
	k := key{app, name}
	r, ok := s.runs[k]
	if !ok {
		return false, schedules.RunNotFound(app, name)
	}
	// a tick is compared at the microsecond the store keeps it at, as written or as read
	tick, now = utc(tick), utc(now)
	if r.PausedReason != "" || !r.NextAt.Equal(tick) || (r.Owner != "" && r.Owner != node && r.LeaseUntil.After(now)) {
		return false, nil
	}
	r.Owner, r.LeaseUntil = node, utc(until)
	s.runs[k] = r
	return true, nil
}

// Record implements schedules.Store.
func (s *Store) Record(ctx context.Context, node string, f schedules.Firing, next, retry time.Time, keep int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpRecord); err != nil {
		return err
	}
	k := key{f.App, f.Name}
	f.Tick, f.At = utc(f.Tick), utc(f.At)
	log := append(s.firings[k], f)
	if keep > 0 && len(log) > keep {
		log = append([]schedules.Firing(nil), log[len(log)-keep:]...)
	}
	s.firings[k] = log
	r, ok := s.runs[k]
	if !ok || r.Owner != node || !r.NextAt.Equal(f.Tick) {
		return nil
	}
	if next.IsZero() {
		r.Attempts++
		r.RetryAt = utc(retry)
	} else {
		r.NextAt, r.Attempts, r.RetryAt = utc(next), 0, time.Time{}
	}
	r.Owner, r.LeaseUntil = "", time.Time{}
	r.LastTick, r.LastAt, r.LastOutcome, r.LastSession, r.LastError = f.Tick, f.At, f.Outcome, f.Session, f.Error
	r.UpdatedAt = f.At
	s.runs[k] = r
	return nil
}

// Advance implements schedules.Store.
func (s *Store) Advance(ctx context.Context, app, name string, tick, next, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpAdvance); err != nil {
		return err
	}
	k := key{app, name}
	r, ok := s.runs[k]
	if !ok {
		return schedules.RunNotFound(app, name)
	}
	if !r.NextAt.Equal(utc(tick)) {
		return nil
	}
	r.NextAt, r.Attempts, r.RetryAt, r.UpdatedAt = utc(next), 0, time.Time{}, utc(now)
	s.runs[k] = r
	return nil
}

// Firings implements schedules.Store.
func (s *Store) Firings(ctx context.Context, app, name string, limit int) ([]schedules.Firing, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpFirings); err != nil {
		return nil, err
	}
	log := s.firings[key{app, name}]
	out := make([]schedules.Firing, 0, len(log))
	for i := len(log) - 1; i >= 0; i-- {
		out = append(out, log[i])
		if limit > 0 && len(out) == limit {
			break
		}
	}
	return out, nil
}
