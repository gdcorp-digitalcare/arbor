package memory

import (
	"context"
	"sort"

	"github.com/loaapp/arbor/module/connections"
)

// OpDeleteSession is the operation FailNext names.
const OpDeleteSession = "delete_session"

// DeleteSession implements connections.Store.
func (s *Store) DeleteSession(ctx context.Context, session string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteSession); err != nil {
		return 0, err
	}
	if session == "" {
		return 0, nil
	}
	n := 0
	for id, st := range s.states {
		if st.Session == session {
			delete(s.states, id)
			n++
		}
	}
	for k, wt := range s.waits {
		if wt.Session == session {
			delete(s.waits, k)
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

// SessionsAfter implements connections.Store.
func (s *Store) SessionsAfter(ctx context.Context, source, after string, limit int) ([]connections.SessionCount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSessionsAfter); err != nil {
		return nil, err
	}
	seen := map[string]int{}
	add := func(id string) {
		if id != "" && id > after {
			seen[id]++
		}
	}
	if source == connections.WaitSessions {
		for _, w := range s.waits {
			add(w.Session)
		}
	} else {
		for _, st := range s.states {
			add(st.Session)
		}
	}
	out := make([]connections.SessionCount, 0, len(seen))
	for id, n := range seen {
		out = append(out, connections.SessionCount{Session: id, Rows: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Session < out[j].Session })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// SessionRows implements connections.Store.
func (s *Store) SessionRows(ctx context.Context, session string) ([]connections.SessionRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSessionRows); err != nil {
		return nil, err
	}
	if session == "" {
		return nil, nil
	}
	var out []connections.SessionRow
	for _, st := range s.states {
		if st.Session == session {
			out = append(out, connections.SessionRow{Kind: connections.StateSessions, App: st.Holder.App, CreatedAt: utc(st.CreatedAt)})
		}
	}
	for _, w := range s.waits {
		if w.Session == session {
			out = append(out, connections.SessionRow{Kind: connections.WaitSessions, App: w.Holder.App, CreatedAt: utc(w.CreatedAt)})
		}
	}
	return out, nil
}
