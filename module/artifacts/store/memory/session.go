package memory

import (
	"context"
	"sort"
	"strings"

	"github.com/loaapp/arbor/module/artifacts"
)

// The operations FailNext names for the checker's reads.
const (
	OpSessionScopesAfter = "session_scopes_after"
	OpSessionRows        = "session_rows"
)

// SessionScopesAfter implements artifacts.Store.
func (s *Store) SessionScopesAfter(ctx context.Context, after artifacts.ScopeKey, limit int) ([]artifacts.ScopeKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSessionScopesAfter); err != nil {
		return nil, err
	}
	seen := map[artifacts.ScopeKey]int{}
	for id, vs := range s.versions {
		k := artifacts.ScopeKey{App: id.App, Scope: id.Scope}
		if len(vs) > 0 && strings.HasPrefix(id.Scope, "session:") && (k.App > after.App || (k.App == after.App && k.Scope > after.Scope)) {
			seen[k] += len(vs)
		}
	}
	out := make([]artifacts.ScopeKey, 0, len(seen))
	for k, n := range seen {
		k.Rows = n
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].App != out[j].App {
			return out[i].App < out[j].App
		}
		return out[i].Scope < out[j].Scope
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// SessionRows implements artifacts.Store.
func (s *Store) SessionRows(ctx context.Context, app, session string) (artifacts.SessionRows, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSessionRows); err != nil {
		return artifacts.SessionRows{}, err
	}
	var out artifacts.SessionRows
	for id, vs := range s.versions {
		if id.App != app || !artifacts.InSessionTree(id.Scope, session) {
			continue
		}
		for _, v := range vs {
			out.Versions++
			if v.CreatedAt.After(out.Newest) {
				out.Newest = v.CreatedAt.UTC()
			}
		}
	}
	return out, nil
}
