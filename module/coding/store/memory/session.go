package memory

import (
	"context"
	"sort"

	"github.com/loaapp/arbor/module/coding"
)

// The operations FailNext names for the checker's reads.
const (
	OpSessionsAfter = "sessions_after"
	OpSessionRows   = "session_rows"
)

// SessionsAfter implements coding.Store.
func (s *Store) SessionsAfter(ctx context.Context, source, after string, limit int) ([]coding.SessionCount, error) {
	if err := s.enter(ctx, OpSessionsAfter); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	seen := map[string]int{}
	add := func(id string) {
		if id > after {
			seen[id]++
		}
	}
	switch source {
	case coding.ApprovalSessions:
		for k := range s.approvals {
			add(k[0])
		}
	case coding.WaitSessions:
		for _, w := range s.waits {
			add(w.Session)
		}
	default:
		for _, w := range s.rows {
			add(w.Session)
		}
	}
	out := make([]coding.SessionCount, 0, len(seen))
	for id, n := range seen {
		out = append(out, coding.SessionCount{Session: id, Rows: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Session < out[j].Session })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// SessionRows implements coding.Store.
func (s *Store) SessionRows(ctx context.Context, session string) ([]coding.SessionRow, error) {
	if err := s.enter(ctx, OpSessionRows); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	var out []coding.SessionRow
	for _, w := range s.rows {
		if w.Session == session {
			out = append(out, coding.SessionRow{Kind: coding.WorkspaceSessions, App: w.App, At: w.OpenedAt.UTC()})
		}
	}
	for k := range s.approvals {
		if k[0] == session {
			out = append(out, coding.SessionRow{Kind: coding.ApprovalSessions, At: s.approvedAt[k].UTC()})
		}
	}
	for _, w := range s.waits {
		if w.Session == session {
			out = append(out, coding.SessionRow{Kind: coding.WaitSessions})
		}
	}
	return out, nil
}
