package memory

import (
	"context"
	"time"

	"github.com/loaapp/arbor/module/schedules"
)

// Operations FailNext names, beside the others.
const (
	OpPause  = "pause"
	OpResume = "resume"
)

// Pause implements schedules.Store.
func (s *Store) Pause(ctx context.Context, app, name, reason string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPause); err != nil {
		return false, err
	}
	k := key{app, name}
	r, ok := s.runs[k]
	if !ok {
		r = schedules.Run{App: app, Name: name, CreatedAt: utc(now)}
	}
	if r.PausedReason != "" {
		return false, nil
	}
	r.PausedReason, r.UpdatedAt = reason, utc(now)
	s.runs[k] = r
	return true, nil
}

// Resume implements schedules.Store.
func (s *Store) Resume(ctx context.Context, app, name string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpResume); err != nil {
		return false, err
	}
	k := key{app, name}
	r, ok := s.runs[k]
	if !ok || r.PausedReason == "" {
		return false, nil
	}
	r.PausedReason, r.UpdatedAt = "", utc(now)
	s.runs[k] = r
	return true, nil
}
