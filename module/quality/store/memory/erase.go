package memory

import (
	"context"
	"slices"
	"sort"

	"github.com/loaapp/arbor/module/quality"
)

// Operations FailNext names, beside the others.
const (
	OpListCasesOfOrigin      = "list_cases_of_origin"
	OpListProbeRunsOfSession = "list_probe_runs_of_session"
	OpListProbeRunsOfOrigin  = "list_probe_runs_of_origin"
	OpDeleteReplays          = "delete_replays"
	OpListGradesOfPartition  = "list_grades_of_partition"
	OpDeletePartitionRows    = "delete_partition_rows"
	OpListCasesOfSession     = "list_cases_of_session"
	OpDeleteSessionRows      = "delete_session_rows"
)

// ListCasesOfOrigin implements quality.Store.
func (s *Store) ListCasesOfOrigin(ctx context.Context, originApp, partition string) ([]quality.Case, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListCasesOfOrigin); err != nil {
		return nil, err
	}
	out := []quality.Case{}
	if originApp == "" || partition == "" {
		return out, nil
	}
	for _, b := range s.cases {
		if c := dec[quality.Case](b); c.Origin.App == originApp && c.Origin.Partition == partition && c.Origin.Prefix != "" {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		switch {
		case !out[i].CreatedAt.Equal(out[j].CreatedAt):
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		case out[i].App != out[j].App:
			return out[i].App < out[j].App
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// probeRuns are the probe runs match admits, newest first; the caller holds
// the lock.
func (s *Store) probeRuns(match func(quality.Run) bool) []quality.Run {
	out := []quality.Run{}
	for _, b := range s.runs {
		if r := dec[quality.Run](b); r.Probe != nil && match(r) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// ListProbeRunsOfSession implements quality.Store.
func (s *Store) ListProbeRunsOfSession(ctx context.Context, app, session string) ([]quality.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListProbeRunsOfSession); err != nil {
		return nil, err
	}
	if session == "" {
		return []quality.Run{}, nil
	}
	return s.probeRuns(func(r quality.Run) bool { return r.App == app && r.Probe.Case.Origin.Session == session }), nil
}

// ListProbeRunsOfOrigin implements quality.Store.
func (s *Store) ListProbeRunsOfOrigin(ctx context.Context, originApp, partition string) ([]quality.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListProbeRunsOfOrigin); err != nil {
		return nil, err
	}
	if originApp == "" || partition == "" {
		return []quality.Run{}, nil
	}
	return s.probeRuns(func(r quality.Run) bool {
		o := r.Probe.Case.Origin
		return o.App == originApp && o.Partition == partition
	}), nil
}

// DeleteReplays implements quality.Store.
func (s *Store) DeleteReplays(ctx context.Context, run, caseID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteReplays); err != nil {
		return err
	}
	for c := range s.replays {
		if c.run == run && c.c == caseID {
			delete(s.replays, c)
		}
	}
	return nil
}

// partitionGrades are the keys of the app's grades of the partition or of
// sessions; the caller holds the lock.
func (s *Store) partitionGrades(app, partition string, sessions []string) []gradeKey {
	var out []gradeKey
	for k, b := range s.grades {
		if k.app != app {
			continue
		}
		g := dec[quality.Grade](b)
		if partition != "" && g.Partition == partition || g.Run != "" && g.Session != "" && slices.Contains(sessions, g.Session) {
			out = append(out, k)
		}
	}
	return out
}

// ListGradesOfPartition implements quality.Store.
func (s *Store) ListGradesOfPartition(ctx context.Context, app, partition string, sessions []string) ([]quality.Grade, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListGradesOfPartition); err != nil {
		return nil, err
	}
	out := []quality.Grade{}
	for _, k := range s.partitionGrades(app, partition, sessions) {
		out = append(out, dec[quality.Grade](s.grades[k]))
	}
	return out, nil
}

// DeletePartitionRows implements quality.Store.
func (s *Store) DeletePartitionRows(ctx context.Context, app, partition string, sessions []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeletePartitionRows); err != nil {
		return err
	}
	for _, k := range s.partitionGrades(app, partition, sessions) {
		delete(s.grades, k)
	}
	if partition == "" {
		return nil
	}
	for k, b := range s.matches {
		if k.app == app && dec[quality.Match](b).Partition == partition {
			delete(s.matches, k)
		}
	}
	for session, b := range s.follows {
		if f := dec[quality.Follow](b); f.App == app && f.Partition == partition {
			delete(s.follows, session)
		}
	}
	return nil
}

// ListCasesOfSession implements quality.Store.
func (s *Store) ListCasesOfSession(ctx context.Context, app, session string) ([]quality.Case, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListCasesOfSession); err != nil {
		return nil, err
	}
	out := []quality.Case{}
	if session == "" {
		return out, nil
	}
	for _, c := range s.appCases(app) {
		if c.Origin.Session == session {
			out = append(out, c)
		}
	}
	return out, nil
}

// DeleteSessionRows implements quality.Store.
func (s *Store) DeleteSessionRows(ctx context.Context, app, session string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteSessionRows); err != nil {
		return err
	}
	if session == "" {
		return nil
	}
	for k, b := range s.grades {
		if g := dec[quality.Grade](b); k.app == app && g.Session == session && g.Run == "" {
			delete(s.grades, k)
		}
	}
	for k, b := range s.matches {
		if k.app == app && dec[quality.Match](b).Session == session {
			delete(s.matches, k)
		}
	}
	if b, ok := s.follows[session]; ok && dec[quality.Follow](b).App == app {
		delete(s.follows, session)
	}
	return nil
}
