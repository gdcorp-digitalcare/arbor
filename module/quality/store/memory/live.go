package memory

import (
	"context"
	"sort"
	"time"

	"github.com/loaapp/arbor/module/quality"
)

type countKey struct {
	app, monitor string
	hour         int64
}

// ---- monitors -------------------------------------------------------------------------------

// PutMonitor implements quality.Store.
func (s *Store) PutMonitor(ctx context.Context, m quality.Monitor) error {
	m = quality.Micro(m)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPutMonitor); err != nil {
		return err
	}
	b, err := enc(m.UTC())
	if err != nil {
		return err
	}
	s.monitors[key{m.App, m.ID}] = b
	return nil
}

// GetMonitor implements quality.Store.
func (s *Store) GetMonitor(ctx context.Context, app, id string) (quality.Monitor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpGetMonitor); err != nil {
		return quality.Monitor{}, err
	}
	b, ok := s.monitors[key{app, id}]
	if !ok {
		return quality.Monitor{}, quality.MonitorNotFound(id)
	}
	return dec[quality.Monitor](b), nil
}

// ListMonitors implements quality.Store.
func (s *Store) ListMonitors(ctx context.Context, app string) ([]quality.Monitor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListMonitors); err != nil {
		return nil, err
	}
	out := []quality.Monitor{}
	for k, b := range s.monitors {
		if k.app == app {
			out = append(out, dec[quality.Monitor](b))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// DeleteMonitor implements quality.Store.
func (s *Store) DeleteMonitor(ctx context.Context, app, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteMonitor); err != nil {
		return err
	}
	if _, ok := s.monitors[key{app, id}]; !ok {
		return quality.MonitorNotFound(id)
	}
	delete(s.monitors, key{app, id})
	return nil
}

// ---- follows --------------------------------------------------------------------------------

// OpenFollow implements quality.Store.
func (s *Store) OpenFollow(ctx context.Context, f quality.Follow) error {
	f = quality.Micro(f)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpOpenFollow); err != nil {
		return err
	}
	if _, ok := s.follows[f.Session]; ok {
		return nil
	}
	b, err := enc(f.UTC())
	if err != nil {
		return err
	}
	s.follows[f.Session] = b
	return nil
}

// GetFollow implements quality.Store.
func (s *Store) GetFollow(ctx context.Context, session string) (quality.Follow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpGetFollow); err != nil {
		return quality.Follow{}, err
	}
	b, ok := s.follows[session]
	if !ok {
		return quality.Follow{}, quality.FollowNotFound(session)
	}
	return dec[quality.Follow](b), nil
}

// ClaimFollows implements quality.Store.
func (s *Store) ClaimFollows(ctx context.Context, node string, now, until time.Time, limit int) ([]quality.Follow, error) {
	now, until = now.Truncate(time.Microsecond), until.Truncate(time.Microsecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpClaimFollows); err != nil {
		return nil, err
	}
	var free []quality.Follow
	for _, b := range s.follows {
		f := dec[quality.Follow](b)
		if f.Done || f.Owner != node && f.Owner != "" && f.LeaseUntil.After(now) {
			continue
		}
		free = append(free, f)
	}
	sort.Slice(free, func(i, j int) bool {
		if !free[i].CreatedAt.Equal(free[j].CreatedAt) {
			return free[i].CreatedAt.Before(free[j].CreatedAt)
		}
		return free[i].Session < free[j].Session
	})
	if limit > 0 && len(free) > limit {
		free = free[:limit]
	}
	out := []quality.Follow{}
	for _, f := range free {
		f.Owner, f.LeaseUntil = node, until.UTC()
		f = f.UTC()
		b, err := enc(f)
		if err != nil {
			return nil, err
		}
		s.follows[f.Session] = b
		out = append(out, f)
	}
	return out, nil
}

// SaveFollow implements quality.Store.
func (s *Store) SaveFollow(ctx context.Context, node string, f quality.Follow) error {
	f = quality.Micro(f)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSaveFollow); err != nil {
		return err
	}
	b, ok := s.follows[f.Session]
	if !ok {
		return quality.FollowNotFound(f.Session)
	}
	cur := dec[quality.Follow](b)
	if cur.Owner != node {
		return quality.LeaseLost("the follow of " + f.Session)
	}
	cur.Position, cur.LastAt, cur.Labels, cur.Done, cur.UpdatedAt = f.Position, f.LastAt, f.Labels, f.Done, f.UpdatedAt
	nb, err := enc(cur.UTC())
	if err != nil {
		return err
	}
	s.follows[f.Session] = nb
	return nil
}

// CloseFollow implements quality.Store.
func (s *Store) CloseFollow(ctx context.Context, session string, now time.Time) (bool, error) {
	now = now.Truncate(time.Microsecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpCloseFollow); err != nil {
		return false, err
	}
	b, ok := s.follows[session]
	if !ok {
		return false, nil
	}
	f := dec[quality.Follow](b)
	f.Closed, f.UpdatedAt = true, now
	nb, err := enc(f.UTC())
	if err != nil {
		return false, err
	}
	s.follows[session] = nb
	return true, nil
}

// DeleteFollow implements quality.Store.
func (s *Store) DeleteFollow(ctx context.Context, session string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteFollow); err != nil {
		return err
	}
	delete(s.follows, session)
	return nil
}

// ---- matches --------------------------------------------------------------------------------

// AddMatch implements quality.Store.
func (s *Store) AddMatch(ctx context.Context, m quality.Match) (bool, error) {
	m = quality.Micro(m)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpAddMatch); err != nil {
		return false, err
	}
	k := key{m.App, m.Key()}
	if _, ok := s.matches[k]; ok {
		return false, nil
	}
	b, err := enc(m.UTC())
	if err != nil {
		return false, err
	}
	s.matches[k] = b
	return true, nil
}

// UpdateMatch implements quality.Store.
func (s *Store) UpdateMatch(ctx context.Context, m quality.Match) error {
	m = quality.Micro(m)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpUpdateMatch); err != nil {
		return err
	}
	k := key{m.App, m.Key()}
	if _, ok := s.matches[k]; !ok {
		return quality.MatchNotFound(m.Key())
	}
	b, err := enc(m.UTC())
	if err != nil {
		return err
	}
	s.matches[k] = b
	return nil
}

// ListMatches implements quality.Store.
func (s *Store) ListMatches(ctx context.Context, app string, f quality.MatchFilter) ([]quality.Match, error) {
	f = f.AtMicro()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListMatches); err != nil {
		return nil, err
	}
	out := []quality.Match{}
	for k, b := range s.matches {
		if k.app != app {
			continue
		}
		m := dec[quality.Match](b)
		if f.Matches(m) {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.MatchedAt.Equal(b.MatchedAt) {
			return a.MatchedAt.After(b.MatchedAt)
		}
		return a.Key() > b.Key()
	})
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

// ClaimDue implements quality.Store.
func (s *Store) ClaimDue(ctx context.Context, node string, now, until time.Time, limit int) ([]quality.Match, error) {
	now, until = now.Truncate(time.Microsecond), until.Truncate(time.Microsecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpClaimDue); err != nil {
		return nil, err
	}
	var due []quality.Match
	for _, b := range s.matches {
		m := dec[quality.Match](b)
		if m.Status != quality.MatchDue || m.DueAt == nil || m.DueAt.After(now) || m.Owner != node && m.Owner != "" && m.LeaseUntil.After(now) {
			continue
		}
		due = append(due, m)
	}
	sort.Slice(due, func(i, j int) bool {
		a, b := due[i], due[j]
		switch {
		case !a.DueAt.Equal(*b.DueAt):
			return a.DueAt.Before(*b.DueAt)
		case a.App != b.App:
			return a.App < b.App
		}
		return a.Key() < b.Key()
	})
	if limit > 0 && len(due) > limit {
		due = due[:limit]
	}
	out := []quality.Match{}
	for _, m := range due {
		m.Owner, m.LeaseUntil = node, until.UTC()
		m = m.UTC()
		b, err := enc(m)
		if err != nil {
			return nil, err
		}
		s.matches[key{m.App, m.Key()}] = b
		out = append(out, m)
	}
	return out, nil
}

// ---- counters -------------------------------------------------------------------------------

// AddCounts implements quality.Store.
func (s *Store) AddCounts(ctx context.Context, app, monitor string, hour time.Time, c quality.Counts) error {
	hour = hour.Truncate(time.Microsecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpAddCounts); err != nil {
		return err
	}
	k := countKey{app, monitor, hour.UTC().Truncate(time.Hour).UnixNano()}
	s.counts[k] = s.counts[k].Add(c)
	return nil
}

// ListCounts implements quality.Store.
func (s *Store) ListCounts(ctx context.Context, app, monitor string, since, until time.Time) ([]quality.HourCounts, error) {
	since, until = since.Truncate(time.Microsecond), quality.MicroUntil(until)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListCounts); err != nil {
		return nil, err
	}
	out := []quality.HourCounts{}
	for k, c := range s.counts {
		h := time.Unix(0, k.hour).UTC()
		if k.app != app || monitor != "" && k.monitor != monitor || h.Before(since) || !until.IsZero() && !h.Before(until) {
			continue
		}
		out = append(out, quality.HourCounts{App: k.app, Monitor: k.monitor, Hour: h, Counts: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Monitor != out[j].Monitor {
			return out[i].Monitor < out[j].Monitor
		}
		return out[i].Hour.Before(out[j].Hour)
	})
	return out, nil
}

// FollowSessionsAfter implements quality.Store.
func (s *Store) FollowSessionsAfter(ctx context.Context, after string, limit int) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpFollowSessions); err != nil {
		return nil, err
	}
	var out []string
	for id := range s.follows {
		if id > after {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// HasLiveGrade implements quality.Store.
func (s *Store) HasLiveGrade(ctx context.Context, app, session string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpHasLiveGrade); err != nil {
		return false, err
	}
	for k, b := range s.grades {
		if k.app != app {
			continue
		}
		if g := dec[quality.Grade](b); g.Session == session && g.Run == "" {
			return true, nil
		}
	}
	return false, nil
}
