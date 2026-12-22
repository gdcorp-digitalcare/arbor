package memory

import (
	"context"
	"sort"

	mem "github.com/loaapp/arbor/module/memory"
)

// The operations FailNext names for the checker's reads.
const (
	OpSessionsAfter = "sessions_after"
	OpSessionRows   = "session_rows"
)

// SessionsAfter implements mem.Store.
func (s *Store) SessionsAfter(ctx context.Context, after mem.SessionKey, limit int) ([]mem.SessionKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSessionsAfter); err != nil {
		return nil, err
	}
	seen := map[mem.SessionKey]int{}
	for ref := range s.notes {
		k := mem.SessionKey{App: ref.App, Session: ref.Session}
		if ref.Session != "" && (k.App > after.App || (k.App == after.App && k.Session > after.Session)) {
			seen[k]++
		}
	}
	out := make([]mem.SessionKey, 0, len(seen))
	for k, n := range seen {
		k.Rows = n
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].App != out[j].App {
			return out[i].App < out[j].App
		}
		return out[i].Session < out[j].Session
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// SessionRows implements mem.Store.
func (s *Store) SessionRows(ctx context.Context, app, session string) (mem.SessionRows, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSessionRows); err != nil {
		return mem.SessionRows{}, err
	}
	var out mem.SessionRows
	if session == "" {
		return out, nil
	}
	for ref, n := range s.notes {
		if ref.App == app && ref.Session == session {
			out.Notes++
			if n.UpdatedAt.After(out.Newest) {
				out.Newest = n.UpdatedAt.UTC()
			}
		}
	}
	for ref, revs := range s.history {
		if ref.App == app && ref.Session == session {
			out.Revisions += len(revs)
		}
	}
	for k := range s.calls {
		if k.app == app && k.session == session {
			out.Calls++
		}
	}
	return out, nil
}
