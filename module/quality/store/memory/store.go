// Package memory is the quality module's in-memory Store: each entity kept
// as the JSON a database row holds, in maps under one lock, so a read is a
// copy and the memory store round-trips exactly as the SQL ones do. It
// models the failure modes a real store has (a done context, the store
// down, one call failing), so the module's tests can provoke them.
package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
)

// Operations FailNext names.
const (
	OpCreateCase       = "create_case"
	OpGetCase          = "get_case"
	OpListCases        = "list_cases"
	OpDeleteCase       = "delete_case"
	OpCasesWithPrefix  = "cases_with_prefix"
	OpCaseAt           = "case_at"
	OpSetCaseMarks     = "set_case_marks"
	OpPutBenchmark     = "put_benchmark"
	OpGetBenchmark     = "get_benchmark"
	OpListBenchmarks   = "list_benchmarks"
	OpDeleteBenchmark  = "delete_benchmark"
	OpCreateExperiment = "create_experiment"
	OpGetExperiment    = "get_experiment"
	OpListExperiments  = "list_experiments"
	OpUpdateExperiment = "update_experiment"
	OpDeleteExperiment = "delete_experiment"
	OpCreateRun        = "create_run"
	OpGetRun           = "get_run"
	OpListRuns         = "list_runs"
	OpUpdateRun        = "update_run"
	OpDeleteRun        = "delete_run"
	OpPutReplay        = "put_replay"
	OpGetReplay        = "get_replay"
	OpListReplays      = "list_replays"
	OpPutEval          = "put_eval"
	OpGetEval          = "get_eval"
	OpListEvals        = "list_evals"
	OpDeleteEval       = "delete_eval"
	OpPutGrade         = "put_grade"
	OpListGrades       = "list_grades"
	OpPutMonitor       = "put_monitor"
	OpGetMonitor       = "get_monitor"
	OpListMonitors     = "list_monitors"
	OpDeleteMonitor    = "delete_monitor"
	OpOpenFollow       = "open_follow"
	OpGetFollow        = "get_follow"
	OpClaimFollows     = "claim_follows"
	OpSaveFollow       = "save_follow"
	OpCloseFollow      = "close_follow"
	OpDeleteFollow     = "delete_follow"
	OpFollowSessions   = "follow_sessions"
	OpHasLiveGrade     = "has_live_grade"
	OpAddMatch         = "add_match"
	OpUpdateMatch      = "update_match"
	OpListMatches      = "list_matches"
	OpClaimDue         = "claim_due"
	OpAddCounts        = "add_counts"
	OpListCounts       = "list_counts"
)

type key struct{ app, id string }

type cell struct{ run, c, v string }

type evalKey struct {
	app, name string
	version   int
}

type gradeKey struct{ app, eval, key string }

// Store is the in-memory store. Safe for concurrent use.
type Store struct {
	mu          sync.Mutex
	cases       map[key][]byte
	benchmarks  map[key][]byte
	experiments map[key][]byte
	runs        map[key][]byte
	runApp      map[string]string // run id → app
	replays     map[cell][]byte
	evals       map[evalKey][]byte // a version of an eval
	grades      map[gradeKey][]byte
	monitors    map[key][]byte
	follows     map[string][]byte // by session
	matches     map[key][]byte    // by app and Match.Key
	counts      map[countKey]quality.Counts
	unavailable bool
	failNext    map[string]int
}

var _ quality.Store = (*Store)(nil)

// New is an empty store.
func New() *Store {
	return &Store{cases: map[key][]byte{}, benchmarks: map[key][]byte{}, experiments: map[key][]byte{}, runs: map[key][]byte{},
		runApp: map[string]string{}, replays: map[cell][]byte{}, evals: map[evalKey][]byte{}, grades: map[gradeKey][]byte{},
		monitors: map[key][]byte{}, follows: map[string][]byte{}, matches: map[key][]byte{}, counts: map[countKey]quality.Counts{}, failNext: map[string]int{}}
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
		return domain.Unavailable("quality store: "+op, err)
	}
	if s.unavailable {
		return domain.Unavailable("quality store: "+op+": down", nil)
	}
	if s.failNext[op] > 0 {
		s.failNext[op]--
		return domain.Unavailable("quality store: "+op+": injected failure", nil)
	}
	return nil
}

func enc(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, domain.Internal("quality store: encode", err)
	}
	return b, nil
}

func dec[T any](b []byte) T {
	var v T
	_ = json.Unmarshal(b, &v) // written by enc
	return v
}

// ---- cases ----------------------------------------------------------------------------------

// CreateCase implements quality.Store.
func (s *Store) CreateCase(ctx context.Context, c quality.Case) error {
	c = quality.Micro(c)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpCreateCase); err != nil {
		return err
	}
	k := key{c.App, c.ID}
	if _, ok := s.cases[k]; ok {
		return quality.Duplicate("case", c.ID)
	}
	b, err := enc(c.UTC())
	if err != nil {
		return err
	}
	s.cases[k] = b
	return nil
}

// GetCase implements quality.Store.
func (s *Store) GetCase(ctx context.Context, app, id string) (quality.Case, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpGetCase); err != nil {
		return quality.Case{}, err
	}
	b, ok := s.cases[key{app, id}]
	if !ok {
		return quality.Case{}, quality.CaseNotFound(id)
	}
	return dec[quality.Case](b), nil
}

// appCases is the app's cases, oldest first; the caller holds the lock.
func (s *Store) appCases(app string) []quality.Case {
	out := []quality.Case{}
	for k, b := range s.cases {
		if k.app == app {
			out = append(out, dec[quality.Case](b))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ListCases implements quality.Store.
func (s *Store) ListCases(ctx context.Context, app string, f quality.CaseFilter) ([]quality.Case, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListCases); err != nil {
		return nil, err
	}
	out := []quality.Case{}
	for _, c := range s.appCases(app) {
		if f.Matches(c) {
			out = append(out, c)
		}
	}
	return out, nil
}

// SetCaseMarks implements quality.Store.
func (s *Store) SetCaseMarks(ctx context.Context, app, id string, marks quality.CaseMarks) (quality.Case, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpSetCaseMarks); err != nil {
		return quality.Case{}, err
	}
	k := key{app, id}
	b, ok := s.cases[k]
	if !ok {
		return quality.Case{}, quality.CaseNotFound(id)
	}
	c := dec[quality.Case](b)
	c = marks.Apply(c)
	nb, err := enc(c.UTC())
	if err != nil {
		return quality.Case{}, err
	}
	s.cases[k] = nb
	return dec[quality.Case](nb), nil
}

// DeleteCase implements quality.Store.
func (s *Store) DeleteCase(ctx context.Context, app, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteCase); err != nil {
		return err
	}
	k := key{app, id}
	if _, ok := s.cases[k]; !ok {
		return quality.CaseNotFound(id)
	}
	delete(s.cases, k)
	return nil
}

// CasesWithPrefix implements quality.Store.
func (s *Store) CasesWithPrefix(ctx context.Context, app, digest string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpCasesWithPrefix); err != nil {
		return nil, err
	}
	out := []string{}
	for _, c := range s.appCases(app) {
		if c.Origin.Prefix == digest {
			out = append(out, c.ID)
		}
	}
	return out, nil
}

// CaseAt implements quality.Store.
func (s *Store) CaseAt(ctx context.Context, app, session string, at int64) (quality.Case, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpCaseAt); err != nil {
		return quality.Case{}, false, err
	}
	for _, c := range s.appCases(app) {
		if c.Origin.Session == session && c.Origin.At == at && c.Origin.Prefix != "" {
			return c, true, nil
		}
	}
	return quality.Case{}, false, nil
}

// ---- benchmarks -----------------------------------------------------------------------------

// PutBenchmark implements quality.Store.
func (s *Store) PutBenchmark(ctx context.Context, bm quality.Benchmark) error {
	bm = quality.Micro(bm)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPutBenchmark); err != nil {
		return err
	}
	b, err := enc(bm.UTC())
	if err != nil {
		return err
	}
	s.benchmarks[key{bm.App, bm.Name}] = b
	return nil
}

// GetBenchmark implements quality.Store.
func (s *Store) GetBenchmark(ctx context.Context, app, name string) (quality.Benchmark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpGetBenchmark); err != nil {
		return quality.Benchmark{}, err
	}
	b, ok := s.benchmarks[key{app, name}]
	if !ok {
		return quality.Benchmark{}, quality.BenchmarkNotFound(name)
	}
	return dec[quality.Benchmark](b), nil
}

// ListBenchmarks implements quality.Store.
func (s *Store) ListBenchmarks(ctx context.Context, app string) ([]quality.Benchmark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListBenchmarks); err != nil {
		return nil, err
	}
	out := []quality.Benchmark{}
	for k, b := range s.benchmarks {
		if k.app == app {
			out = append(out, dec[quality.Benchmark](b))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// DeleteBenchmark implements quality.Store.
func (s *Store) DeleteBenchmark(ctx context.Context, app, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteBenchmark); err != nil {
		return err
	}
	k := key{app, name}
	if _, ok := s.benchmarks[k]; !ok {
		return quality.BenchmarkNotFound(name)
	}
	delete(s.benchmarks, k)
	return nil
}

// ---- experiments ----------------------------------------------------------------------------

// CreateExperiment implements quality.Store.
func (s *Store) CreateExperiment(ctx context.Context, e quality.Experiment) error {
	e = quality.Micro(e)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpCreateExperiment); err != nil {
		return err
	}
	k := key{e.App, e.ID}
	if _, ok := s.experiments[k]; ok {
		return quality.Duplicate("experiment", e.ID)
	}
	b, err := enc(e.UTC())
	if err != nil {
		return err
	}
	s.experiments[k] = b
	return nil
}

// GetExperiment implements quality.Store.
func (s *Store) GetExperiment(ctx context.Context, app, id string) (quality.Experiment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpGetExperiment); err != nil {
		return quality.Experiment{}, err
	}
	b, ok := s.experiments[key{app, id}]
	if !ok {
		return quality.Experiment{}, quality.ExperimentNotFound(id)
	}
	return dec[quality.Experiment](b), nil
}

// ListExperiments implements quality.Store.
func (s *Store) ListExperiments(ctx context.Context, app string, f quality.ExperimentFilter) ([]quality.Experiment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListExperiments); err != nil {
		return nil, err
	}
	out := []quality.Experiment{}
	for k, b := range s.experiments {
		if k.app != app {
			continue
		}
		e := dec[quality.Experiment](b)
		if f.Status != "" && e.Status != f.Status {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// UpdateExperiment implements quality.Store.
func (s *Store) UpdateExperiment(ctx context.Context, e quality.Experiment) error {
	e = quality.Micro(e)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpUpdateExperiment); err != nil {
		return err
	}
	k := key{e.App, e.ID}
	b, ok := s.experiments[k]
	if !ok {
		return quality.ExperimentNotFound(e.ID)
	}
	if cur := dec[quality.Experiment](b); cur.Rev != e.Rev-1 {
		return quality.ExperimentChanged(e.ID, cur.Rev)
	}
	nb, err := enc(e.UTC())
	if err != nil {
		return err
	}
	s.experiments[k] = nb
	return nil
}

// DeleteExperiment implements quality.Store.
func (s *Store) DeleteExperiment(ctx context.Context, app, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteExperiment); err != nil {
		return err
	}
	k := key{app, id}
	if _, ok := s.experiments[k]; !ok {
		return quality.ExperimentNotFound(id)
	}
	delete(s.experiments, k)
	return nil
}

// ---- runs -----------------------------------------------------------------------------------

// CreateRun implements quality.Store.
func (s *Store) CreateRun(ctx context.Context, r quality.Run) error {
	r = quality.Micro(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpCreateRun); err != nil {
		return err
	}
	if _, ok := s.runApp[r.ID]; ok {
		return quality.Duplicate("run", r.ID)
	}
	b, err := enc(r.UTC())
	if err != nil {
		return err
	}
	s.runs[key{r.App, r.ID}] = b
	s.runApp[r.ID] = r.App
	return nil
}

// GetRun implements quality.Store.
func (s *Store) GetRun(ctx context.Context, app, id string) (quality.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpGetRun); err != nil {
		return quality.Run{}, err
	}
	b, ok := s.runs[key{app, id}]
	if !ok {
		return quality.Run{}, quality.RunNotFound(id)
	}
	return dec[quality.Run](b), nil
}

// ListRuns implements quality.Store.
func (s *Store) ListRuns(ctx context.Context, app string, f quality.RunFilter) ([]quality.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListRuns); err != nil {
		return nil, err
	}
	out := []quality.Run{}
	for k, b := range s.runs {
		if k.app != app {
			continue
		}
		r := dec[quality.Run](b)
		if !f.Matches(r) {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

// UpdateRun implements quality.Store.
func (s *Store) UpdateRun(ctx context.Context, app, id string, u quality.RunUpdate) (quality.Run, error) {
	u = quality.Micro(u)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpUpdateRun); err != nil {
		return quality.Run{}, err
	}
	k := key{app, id}
	b, ok := s.runs[k]
	if !ok {
		return quality.Run{}, quality.RunNotFound(id)
	}
	r, err := u.Apply(dec[quality.Run](b))
	if err != nil {
		return quality.Run{}, err
	}
	nb, err := enc(r.UTC())
	if err != nil {
		return quality.Run{}, err
	}
	s.runs[k] = nb
	return dec[quality.Run](nb), nil
}

// DeleteRun implements quality.Store.
func (s *Store) DeleteRun(ctx context.Context, app, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteRun); err != nil {
		return err
	}
	k := key{app, id}
	if _, ok := s.runs[k]; !ok {
		return quality.RunNotFound(id)
	}
	delete(s.runs, k)
	delete(s.runApp, id)
	for c := range s.replays {
		if c.run == id {
			delete(s.replays, c)
		}
	}
	return nil
}

// ---- replays --------------------------------------------------------------------------------

// PutReplay implements quality.Store.
func (s *Store) PutReplay(ctx context.Context, r quality.Replay) error {
	r = quality.Micro(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPutReplay); err != nil {
		return err
	}
	if _, ok := s.runApp[r.Run]; !ok {
		return quality.RunNotFound(r.Run)
	}
	b, err := enc(r.UTC())
	if err != nil {
		return err
	}
	s.replays[cell{r.Run, r.Case, r.Arm}] = b
	return nil
}

// GetReplay implements quality.Store.
func (s *Store) GetReplay(ctx context.Context, run, caseID, arm string) (quality.Replay, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpGetReplay); err != nil {
		return quality.Replay{}, err
	}
	b, ok := s.replays[cell{run, caseID, arm}]
	if !ok {
		return quality.Replay{}, quality.ReplayNotFound(run, caseID, arm)
	}
	return dec[quality.Replay](b), nil
}

// ListReplays implements quality.Store.
func (s *Store) ListReplays(ctx context.Context, run string) ([]quality.Replay, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListReplays); err != nil {
		return nil, err
	}
	out := []quality.Replay{}
	for k, b := range s.replays {
		if k.run == run {
			out = append(out, dec[quality.Replay](b))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Case != out[j].Case {
			return out[i].Case < out[j].Case
		}
		return out[i].Arm < out[j].Arm
	})
	return out, nil
}

// ---- evals ----------------------------------------------------------------------------------

// PutEval implements quality.Store.
func (s *Store) PutEval(ctx context.Context, e quality.Eval) error {
	e = quality.Micro(e)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPutEval); err != nil {
		return err
	}
	k := evalKey{e.App, e.Name, e.Version}
	if _, ok := s.evals[k]; ok {
		return quality.Duplicate("eval", fmt.Sprintf("%s version %d", e.Name, e.Version))
	}
	b, err := enc(e.UTC())
	if err != nil {
		return err
	}
	s.evals[k] = b
	return nil
}

// latest is the latest version of the app's eval (0: none); the caller
// holds the lock.
func (s *Store) latest(app, name string) int {
	v := 0
	for k := range s.evals {
		if k.app == app && k.name == name && k.version > v {
			v = k.version
		}
	}
	return v
}

// GetEval implements quality.Store.
func (s *Store) GetEval(ctx context.Context, app, name string, version int) (quality.Eval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpGetEval); err != nil {
		return quality.Eval{}, err
	}
	v := version
	if v == 0 {
		v = s.latest(app, name)
	}
	b, ok := s.evals[evalKey{app, name, v}]
	if !ok {
		return quality.Eval{}, quality.EvalNotFound(name, version)
	}
	return dec[quality.Eval](b), nil
}

// ListEvals implements quality.Store.
func (s *Store) ListEvals(ctx context.Context, app string) ([]quality.Eval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListEvals); err != nil {
		return nil, err
	}
	out := []quality.Eval{}
	for k, b := range s.evals {
		if k.app == app && k.version == s.latest(app, k.name) {
			out = append(out, dec[quality.Eval](b))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// DeleteEval implements quality.Store.
func (s *Store) DeleteEval(ctx context.Context, app, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpDeleteEval); err != nil {
		return err
	}
	found := false
	for k := range s.evals {
		if k.app == app && k.name == name {
			delete(s.evals, k)
			found = true
		}
	}
	if !found {
		return quality.EvalNotFound(name, 0)
	}
	for k := range s.grades {
		if k.app == app && k.eval == name {
			delete(s.grades, k)
		}
	}
	return nil
}

// PutGrade implements quality.Store.
func (s *Store) PutGrade(ctx context.Context, g quality.Grade) error {
	g = quality.Micro(g)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpPutGrade); err != nil {
		return err
	}
	if _, ok := s.evals[evalKey{g.App, g.Eval, g.Version}]; !ok {
		return quality.EvalNotFound(g.Eval, g.Version)
	}
	b, err := enc(g.UTC())
	if err != nil {
		return err
	}
	s.grades[gradeKey{g.App, g.Eval, g.Key()}] = b
	return nil
}

// ListGrades implements quality.Store.
func (s *Store) ListGrades(ctx context.Context, app, eval string, f quality.GradeFilter) ([]quality.Grade, error) {
	f = f.AtMicro()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check(ctx, OpListGrades); err != nil {
		return nil, err
	}
	out := []quality.Grade{}
	for k, b := range s.grades {
		if k.app != app || k.eval != eval {
			continue
		}
		g := dec[quality.Grade](b)
		if !f.Matches(g) || f.After != nil && !f.After.Before(g) {
			continue
		}
		out = append(out, g)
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
