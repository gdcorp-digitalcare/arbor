package memory

import (
	"context"
	"sort"

	"github.com/loaapp/arbor/module/schedules"
)

// OpClearSession is the operation FailNext names.
const OpClearSession = "clear_session"

// ClearSession implements schedules.Store.
func (s *Store) ClearSession(ctx context.Context, session string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpClearSession); err != nil {
		return 0, err
	}
	if session == "" {
		return 0, nil
	}
	n := 0
	for k, log := range s.firings {
		for i := range log {
			if log[i].Session == session {
				log[i].Session, log[i].Error = "", ""
				n++
			}
		}
		s.firings[k] = log
	}
	for k, r := range s.runs {
		if r.LastSession == session {
			r.LastSession, r.LastError = "", ""
			s.runs[k] = r
			n++
		}
	}
	return n, nil
}

// The operations FailNext names for the checker's reads.
const (
	OpSessionsAfter = "sessions_after"
	OpSessionRows   = "session_rows"
)

// SessionsAfter implements schedules.Store.
func (s *Store) SessionsAfter(ctx context.Context, source, after string, limit int) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSessionsAfter); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && id > after {
			seen[id] = true
		}
	}
	if source == schedules.RunSessions {
		for _, r := range s.runs {
			add(r.LastSession)
		}
	} else {
		for _, log := range s.firings {
			for _, f := range log {
				add(f.Session)
			}
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// SessionRows implements schedules.Store.
func (s *Store) SessionRows(ctx context.Context, session string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSessionRows); err != nil {
		return 0, err
	}
	if session == "" {
		return 0, nil
	}
	n := 0
	for _, log := range s.firings {
		for _, f := range log {
			if f.Session == session {
				n++
			}
		}
	}
	for _, r := range s.runs {
		if r.LastSession == session {
			n++
		}
	}
	return n, nil
}
