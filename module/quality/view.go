package quality

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/match"
)

// The views (the console's projections, docs/2026-11-08-design-console-views.md §4.1): the
// module's routes under view/, read by the console at the app level
// (GET /v1/admin/apps/{app}/view/quality/…, the edge's rule). Each is a
// higher-order function composing the module's own queries, each query
// gathering one aggregate (an experiment, the experiments, a benchmark,
// the benchmarks, an owner's runs with their summaries, whose per-arm
// grades are the Aggregate by arm each run's summary holds, a run's
// replays, cases, a session's reading, the revisions), and the projection
// merging them into the view's shape. Every view follows §1 of the
// document: one call a page, lists paged (limit, after, next), cost on
// everything that cost money, a mean with its count ({mean, n}), the
// natural order, structure and never sentences. The handlers call the
// composed view and write it; nothing here is stored, and no store gathers
// or merges.

// The queries the views compose.
type (
	experimentQuery  func(ctx context.Context, app, id string) (Experiment, error)
	experimentsQuery func(ctx context.Context, app string, status ExperimentStatus) ([]Experiment, error)
	benchmarkQuery   func(ctx context.Context, app, name string) (Benchmark, error)
	benchmarksQuery  func(ctx context.Context, app string) ([]Benchmark, error)
	runsQuery        func(ctx context.Context, app string, owner RunOwner) ([]summarized, error)
	runQuery         func(ctx context.Context, app, id string) (summarized, error)
	replaysQuery     func(ctx context.Context, run string) ([]Replay, error)
	casesQuery       func(ctx context.Context, app string, f CaseFilter) ([]Case, error)
	evalsQuery       func(ctx context.Context, app string) ([]Eval, error)
	caseQuery        func(ctx context.Context, app, id string) (Case, error)
	readingQuery     func(ctx context.Context, session string) (Reading, error)
	revisionsQuery   func(ctx context.Context, app string) (newest, serving int, err error)
	gatherQuery      func(ctx context.Context, app string, e Experiment) ([]Hit, error)
)

// queryGather is an experiment's gather's hits now, not kept or skipped
// (none on a node that finds no matches).
func (m *Module) queryGather(ctx context.Context, app string, e Experiment) ([]Hit, error) {
	if m.d.Sessions == nil || m.d.Host == nil || e.Gather == nil {
		return nil, nil
	}
	p, err := m.gatherHits(ctx, app, e)
	return p.Items, err
}

// summarized is a run with its summary read.
type summarized struct {
	run Run
	sum Summary
}

func summarize(r Run) summarized {
	var s Summary
	if len(r.Summary) > 0 {
		_ = json.Unmarshal(r.Summary, &s)
	}
	return summarized{run: r, sum: s}
}

// queryRuns is an owner's runs with their summaries, oldest first.
func (m *Module) queryRuns(ctx context.Context, app string, owner RunOwner) ([]summarized, error) {
	runs, err := m.d.Store.ListRuns(ctx, app, RunFilter{Owner: owner})
	if err != nil {
		return nil, err
	}
	slices.Reverse(runs)
	out := make([]summarized, 0, len(runs))
	for _, r := range runs {
		out = append(out, summarize(r))
	}
	return out, nil
}

func (m *Module) queryRun(ctx context.Context, app, id string) (summarized, error) {
	r, err := m.d.Store.GetRun(ctx, app, id)
	if err != nil {
		return summarized{}, err
	}
	return summarize(r), nil
}

func (m *Module) queryReplays(ctx context.Context, run string) ([]Replay, error) {
	return m.d.Store.ListReplays(ctx, run)
}

func (m *Module) queryExperiment(ctx context.Context, app, id string) (Experiment, error) {
	return m.d.Store.GetExperiment(ctx, app, id)
}

func (m *Module) queryExperiments(ctx context.Context, app string, status ExperimentStatus) ([]Experiment, error) {
	return m.d.Store.ListExperiments(ctx, app, ExperimentFilter{Status: status})
}

func (m *Module) queryCases(ctx context.Context, app string, f CaseFilter) ([]Case, error) {
	return m.d.Store.ListCases(ctx, app, f)
}

func (m *Module) queryEvals(ctx context.Context, app string) ([]Eval, error) {
	return m.d.Store.ListEvals(ctx, app)
}

func (m *Module) queryCase(ctx context.Context, app, id string) (Case, error) {
	return m.d.Store.GetCase(ctx, app, id)
}

func (m *Module) queryBenchmark(ctx context.Context, app, name string) (Benchmark, error) {
	return m.d.Store.GetBenchmark(ctx, app, name)
}

func (m *Module) queryBenchmarks(ctx context.Context, app string) ([]Benchmark, error) {
	return m.d.Store.ListBenchmarks(ctx, app)
}

func (m *Module) queryRevisions(ctx context.Context, app string) (int, int, error) {
	if m.d.Host == nil {
		return 0, 0, noHost()
	}
	newest, err := m.d.Host.Newest(ctx, app)
	if err != nil {
		return 0, 0, err
	}
	serving, err := m.revision(ctx, app, 0, "revisions")
	if err != nil {
		return 0, 0, err
	}
	return newest, serving, nil
}

func (m *Module) queryReading(ctx context.Context, session string) (Reading, error) {
	if m.d.Host == nil {
		return Reading{}, noHost()
	}
	return m.d.Host.Snapshot(ctx, session)
}

// Paging is a page's bounds: at most Limit (0 all) after the item Next
// named.
type Paging struct {
	Limit int
	After string
}

// ExperimentView is app's experiment read whole (view/experiments/{id}).
func (m *Module) ExperimentView(ctx context.Context, app, id string) (ExperimentReport, error) {
	return experimentView(m.queryExperiment, m.queryRuns)(ctx, app, id)
}

// ExperimentRows is app's experiments as the listing shows them, newest
// first (one status, "" any): view/experiments.
func (m *Module) ExperimentRows(ctx context.Context, app string, status ExperimentStatus) ([]ExperimentRow, error) {
	return experimentRowsView(m.queryExperiments, m.queryCases, m.queryRuns)(ctx, app, status)
}

// CandidatesView is app's experiment's candidates with their keys, runs
// and best deltas (view/experiments/{id}/candidates).
func (m *Module) CandidatesView(ctx context.Context, app, id string, p Paging) (Page[CandidateView], error) {
	return candidatesView(m.queryExperiment, m.queryRuns)(ctx, app, id, p)
}

// CasesView is app's experiment's cases and its gather's new matches
// (view/experiments/{id}/cases).
func (m *Module) CasesView(ctx context.Context, app, id string, p Paging) (ExperimentCases, error) {
	return casesView(m.queryExperiment, m.queryCases, m.queryEvals, m.queryGather)(ctx, app, id, p)
}

// BenchmarkHeatmap is app's benchmarks × its last n revisions (0: the
// default), the newest first (view/benchmarks).
func (m *Module) BenchmarkHeatmap(ctx context.Context, app string, n int) (Heatmap, error) {
	return heatmapView(m.queryBenchmarks, m.queryRuns, m.queryRevisions)(ctx, app, n)
}

// History is app's benchmark by revision, newest first.
func (m *Module) History(ctx context.Context, app, name string) ([]BenchmarkPoint, error) {
	b, err := m.queryBenchmark(ctx, app, name)
	if err != nil {
		return nil, err
	}
	rs, err := m.queryRuns(ctx, app, OfBenchmark(name))
	if err != nil {
		return nil, err
	}
	return history(b, rs), nil
}

// BenchmarkView is app's benchmark's page (view/benchmarks/{name}).
func (m *Module) BenchmarkView(ctx context.Context, app, name string) (BenchmarkPage, error) {
	return benchmarkView(m.queryBenchmark, m.queryCases, m.queryEvals, m.queryRuns)(ctx, app, name)
}

// ---- experiments ----

// experimentView projects an experiment and its runs into its summary:
// the latest done tuning run's grid, the holdout runs' grids apart, every
// run's rulers, the lineage, and per candidate its best delta.
func experimentView(experiment experimentQuery, runs runsQuery) func(ctx context.Context, app, id string) (ExperimentReport, error) {
	return func(ctx context.Context, app, id string) (ExperimentReport, error) {
		e, err := experiment(ctx, app, id)
		if err != nil {
			return ExperimentReport{}, err
		}
		rs, err := runs(ctx, app, OfExperiment(id))
		if err != nil {
			return ExperimentReport{}, err
		}
		return projectExperiment(e, rs), nil
	}
}

func sumsOf(rs []summarized) []Summary {
	out := make([]Summary, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.sum)
	}
	return out
}

func costOf(s Summary) int64 {
	var n int64
	for _, a := range s.Arms {
		n += a.CostMicros
	}
	return n
}

func projectExperiment(e Experiment, rs []summarized) ExperimentReport {
	evals := deciding(e, sumsOf(rs))
	rep := ExperimentReport{Experiment: e, Holdout: []ReportRun{}, Runs: []RunRulers{}, Lineage: []LineagePoint{}, Candidates: candidateViews(e, rs, evals)}
	var latest map[string]int
	for _, x := range rs {
		r, s := x.run, x.sum
		if r.Status != RunDone {
			continue
		}
		if r.Holdout {
			rep.Holdout = append(rep.Holdout, grid(r, s, evals))
			continue
		}
		g := grid(r, s, evals)
		rep.Latest = &g
		latest = r.Evals
		rep.Lineage = append(rep.Lineage, lineage(r, s, evals)...)
	}
	if latest == nil && len(rs) > 0 {
		latest = rs[len(rs)-1].run.Evals
	}
	for _, x := range rs {
		r := x.run
		rr := RunRulers{Run: r.ID, Holdout: r.Holdout, Status: r.Status, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, CostMicros: costOf(x.sum), Evals: r.Evals}
		if r.Evals != nil && latest != nil && !maps.Equal(r.Evals, latest) {
			rr.Differs, rep.RulersDiffer = true, true
		}
		rep.Runs = append(rep.Runs, rr)
	}
	return rep
}

// candidateViews is the experiment's candidates, each with its keys and its
// best delta over the done tuning runs that included it.
func candidateViews(e Experiment, rs []summarized, evals []string) []CandidateView {
	out := []CandidateView{}
	for _, c := range e.Candidates {
		v := CandidateView{Candidate: c, Keys: sortedKeys(c.Overlay)}
		for _, x := range rs {
			if x.run.Holdout || x.run.Status != RunDone || !slices.Contains(c.Runs, x.run.ID) {
				continue
			}
			if d, _, _, ok := delta(x.sum, c.Name, evals); ok && (v.BestDelta == nil || d > *v.BestDelta) {
				v.BestDelta = &d
			}
		}
		out = append(out, v)
	}
	return out
}

// lineage is a tuning run's points: per deciding eval the best
// candidate's grade, the base's beside it.
func lineage(r Run, s Summary, evals []string) []LineagePoint {
	var out []LineagePoint
	for _, name := range evals {
		var best *LineagePoint
		var base *MeanN
		for _, a := range s.Arms {
			ev, ok := evalOf(a, name)
			if !ok {
				continue
			}
			if a.Baseline {
				base = &MeanN{Mean: ev.Mean, N: ev.Count}
				continue
			}
			if best == nil || ev.Mean > best.Best.Mean {
				best = &LineagePoint{Eval: name, Run: r.ID, Candidate: a.Arm, Best: MeanN{Mean: ev.Mean, N: ev.Count}}
			}
		}
		if best != nil {
			best.Base = base
			out = append(out, *best)
		}
	}
	return out
}

// experimentRowsView projects the experiments, each one's cases and its
// runs into the listing's rows.
func experimentRowsView(experiments experimentsQuery, cases casesQuery, runs runsQuery) func(ctx context.Context, app string, status ExperimentStatus) ([]ExperimentRow, error) {
	return func(ctx context.Context, app string, status ExperimentStatus) ([]ExperimentRow, error) {
		es, err := experiments(ctx, app, status)
		if err != nil {
			return nil, err
		}
		out := make([]ExperimentRow, 0, len(es))
		for _, e := range es {
			cs, err := cases(ctx, app, CaseFilter{Experiment: e.ID})
			if err != nil {
				return nil, err
			}
			rs, err := runs(ctx, app, OfExperiment(e.ID))
			if err != nil {
				return nil, err
			}
			out = append(out, projectRow(e, len(cs), rs))
		}
		return out, nil
	}
}

func projectRow(e Experiment, cases int, rs []summarized) ExperimentRow {
	row := ExperimentRow{ID: e.ID, Question: e.Question, Base: e.Base, Status: e.Status, Conclusion: e.Conclusion, CreatedAt: e.CreatedAt, Cases: cases}
	for i := len(e.Candidates) - 1; i >= 0; i-- {
		c := e.Candidates[i]
		if c.Status == CandidateDropped {
			row.Dropped++
			continue
		}
		if row.Current == nil {
			row.Current = &CurrentView{Name: c.Name, Status: c.Status, Keys: sortedKeys(c.Overlay)}
		}
	}
	evals := deciding(e, sumsOf(rs))
	for _, x := range rs {
		row.CostMicros += costOf(x.sum)
		if x.run.Holdout && x.run.Status == RunDone {
			row.Confirmed = true
		}
		if x.run.Holdout || x.run.Status != RunDone || row.Current == nil {
			continue
		}
		if d, better, of, ok := delta(x.sum, row.Current.Name, evals); ok {
			row.Latest = &RowVerdict{Run: x.run.ID, Candidate: row.Current.Name, Better: better, Of: of, MeanDelta: d}
		}
	}
	return row
}

// candidatesView pages an experiment's candidates with their keys, runs
// and best deltas.
func candidatesView(experiment experimentQuery, runs runsQuery) func(ctx context.Context, app, id string, p Paging) (Page[CandidateView], error) {
	return func(ctx context.Context, app, id string, p Paging) (Page[CandidateView], error) {
		e, err := experiment(ctx, app, id)
		if err != nil {
			return Page[CandidateView]{}, err
		}
		rs, err := runs(ctx, app, OfExperiment(id))
		if err != nil {
			return Page[CandidateView]{}, err
		}
		return page(candidateViews(e, rs, deciding(e, sumsOf(rs))), func(c CandidateView) string { return c.Name }, p.Limit, p.After)
	}
}

// ExperimentCases is an experiment's cases page: its cases (paged), the
// gather's new matches not yet kept or skipped (its saved query read
// now, recording nothing; gather/run records its run) and when the
// gather last ran.
type ExperimentCases struct {
	Items         []CaseRow  `json:"items"`
	Next          string     `json:"next,omitempty"`
	Matches       []MatchRef `json:"matches"`
	GatherLastRun *time.Time `json:"gather_last_run,omitempty"`
}

// CaseRow is a case as a cases page lists it: its number within its
// owner (caseNumbers: what a replay's case_number names), when, the
// session and position it was cut from, its slice, what found it (its
// source), its marks, and the original's grades (an empty list when it
// has none).
type CaseRow struct {
	ID         string       `json:"id"`
	Number     int          `json:"number"`
	Name       string       `json:"name"`
	CreatedAt  time.Time    `json:"created_at"`
	CreatedBy  string       `json:"created_by,omitempty"`
	Session    string       `json:"session,omitempty"`
	At         int64        `json:"at,omitempty"`
	Prefix     string       `json:"prefix,omitempty"`
	Slice      *match.Slice `json:"slice,omitempty"`
	Source     *Source      `json:"source,omitempty"`
	Holdout    bool         `json:"holdout,omitempty"`
	Regression bool         `json:"regression,omitempty"`
	Feed       string       `json:"feed"`
	Grades     []CaseGrade  `json:"grades"`
}

// CaseGrade is one of a case's original grades as its row shows it: the
// eval and the version that graded it, its value (null: it could not
// grade), and whether it passed, its value at or above the eval's
// threshold (the eval's latest version's, as a session's grades read it);
// no verdict when it has no value or the app no longer has the eval.
type CaseGrade struct {
	Eval    string   `json:"eval"`
	Version int      `json:"version"`
	Value   *float64 `json:"value"`
	Passed  *bool    `json:"passed,omitempty"`
}

// thresholds is each eval's threshold by name.
func thresholds(evals []Eval) map[string]float64 {
	out := make(map[string]float64, len(evals))
	for _, e := range evals {
		out[e.Name] = e.Threshold
	}
	return out
}

// caseRow is c as its row: number its place in its owner's cases, its
// grades' verdicts read against the evals' thresholds.
func caseRow(c Case, number int, thresholds map[string]float64) CaseRow {
	row := CaseRow{ID: c.ID, Number: number, Name: c.Name, CreatedAt: c.CreatedAt, CreatedBy: c.CreatedBy, Session: c.Origin.Session, At: c.Origin.At, Prefix: c.Origin.Prefix,
		Slice: c.Slice, Source: c.Source, Holdout: c.Holdout, Regression: c.Regression, Feed: c.Feed.Kind, Grades: make([]CaseGrade, 0, len(c.Grades))}
	for _, g := range c.Grades {
		cg := CaseGrade{Eval: g.Eval, Version: g.Version, Value: g.Value}
		if th, ok := thresholds[g.Eval]; ok && g.Value != nil {
			p := *g.Value >= th
			cg.Passed = &p
		}
		row.Grades = append(row.Grades, cg)
	}
	return row
}

// caseRows are one owner's cases (oldest first, as ListCases gives them)
// as their rows, each numbered within the owner.
func caseRows(cs []Case, thresholds map[string]float64) []CaseRow {
	n := caseNumbers(cs)
	out := make([]CaseRow, 0, len(cs))
	for _, c := range cs {
		out = append(out, caseRow(c, n[c.ID], thresholds))
	}
	return out
}

// casesView projects an experiment and its cases into its cases page.
func casesView(experiment experimentQuery, cases casesQuery, evals evalsQuery, news gatherQuery) func(ctx context.Context, app, id string, p Paging) (ExperimentCases, error) {
	return func(ctx context.Context, app, id string, p Paging) (ExperimentCases, error) {
		e, err := experiment(ctx, app, id)
		if err != nil {
			return ExperimentCases{}, err
		}
		cs, err := cases(ctx, app, CaseFilter{Experiment: id})
		if err != nil {
			return ExperimentCases{}, err
		}
		es, err := evals(ctx, app)
		if err != nil {
			return ExperimentCases{}, err
		}
		pg, err := page(caseRows(cs, thresholds(es)), func(c CaseRow) string { return c.ID }, p.Limit, p.After)
		if err != nil {
			return ExperimentCases{}, err
		}
		out := ExperimentCases{Items: pg.Items, Next: pg.Next, Matches: []MatchRef{}}
		if e.Gather != nil {
			out.GatherLastRun = e.Gather.LastRun
			hits, err := news(ctx, app, e)
			if err != nil {
				return ExperimentCases{}, err
			}
			for _, h := range hits {
				out.Matches = append(out.Matches, h.Ref())
			}
		}
		return out, nil
	}
}

// ---- benchmarks ----

// byRevision is a benchmark's runs by each revision one of their arms
// measures, newest run first.
func byRevision(rs []summarized) map[int][]Run {
	out := map[int][]Run{}
	for i := len(rs) - 1; i >= 0; i-- {
		for _, a := range rs[i].run.Arms {
			out[a.Revision] = append(out[a.Revision], rs[i].run)
		}
	}
	return out
}

// history is a benchmark's point per revision a run of it measured,
// newest first.
func history(b Benchmark, rs []summarized) []BenchmarkPoint {
	by := byRevision(rs)
	revs := slices.Sorted(maps.Keys(by))
	slices.Reverse(revs)
	out := []BenchmarkPoint{}
	for _, rev := range revs {
		out = append(out, pointOf(b, scored(by[rev]), rev))
	}
	return out
}

// BenchmarkPage is one benchmark's page: the benchmark (its note and
// bands), its cases with where each came from, its history by revision,
// and its runs (newest first, each its head and cost).
type BenchmarkPage struct {
	Benchmark Benchmark        `json:"benchmark"`
	Cases     []CaseRow        `json:"cases"`
	Tally     CaseTally        `json:"tally"`
	History   []BenchmarkPoint `json:"history"`
	Runs      []RunHead        `json:"runs"`
}

// CaseTally counts a benchmark's cases by their marks.
type CaseTally struct {
	Tuning     int `json:"tuning"`
	Holdout    int `json:"holdout"`
	Regression int `json:"regression"`
}

// RunHead is a run as a list shows it: its id, owner, label, arms, status,
// who made it and when, its progress and what it cost.
type RunHead struct {
	ID         string    `json:"id"`
	Owner      RunOwner  `json:"owner"`
	Label      string    `json:"label,omitempty"`
	Holdout    bool      `json:"holdout,omitempty"`
	Arms       []string  `json:"arms"`
	Status     RunStatus `json:"status"`
	CreatedAt  time.Time `json:"created_at"`
	CreatedBy  string    `json:"created_by,omitempty"`
	Cells      int       `json:"cells"`
	Done       int       `json:"done"`
	CostMicros int64     `json:"cost_micros"`
}

func runHead(x summarized) RunHead {
	h := RunHead{ID: x.run.ID, Owner: x.run.Owner, Label: x.run.Label, Holdout: x.run.Holdout, Arms: []string{}, Status: x.run.Status,
		CreatedAt: x.run.CreatedAt, CreatedBy: x.run.CreatedBy, Cells: len(x.run.Cases) * len(x.run.Arms), Done: x.sum.Done, CostMicros: costOf(x.sum)}
	for _, a := range x.run.Arms {
		h.Arms = append(h.Arms, a.Name)
	}
	return h
}

// benchmarkView projects a benchmark, its cases and its runs into its page.
func benchmarkView(benchmark benchmarkQuery, cases casesQuery, evals evalsQuery, runs runsQuery) func(ctx context.Context, app, name string) (BenchmarkPage, error) {
	return func(ctx context.Context, app, name string) (BenchmarkPage, error) {
		b, err := benchmark(ctx, app, name)
		if err != nil {
			return BenchmarkPage{}, err
		}
		cs, err := cases(ctx, app, CaseFilter{Benchmark: name})
		if err != nil {
			return BenchmarkPage{}, err
		}
		rs, err := runs(ctx, app, OfBenchmark(name))
		if err != nil {
			return BenchmarkPage{}, err
		}
		es, err := evals(ctx, app)
		if err != nil {
			return BenchmarkPage{}, err
		}
		out := BenchmarkPage{Benchmark: b, Cases: caseRows(cs, thresholds(es)), History: history(b, rs), Runs: []RunHead{}}
		for _, c := range cs {
			switch {
			case c.Holdout:
				out.Tally.Holdout++
			default:
				out.Tally.Tuning++
			}
			if c.Regression {
				out.Tally.Regression++
			}
		}
		for i := len(rs) - 1; i >= 0; i-- {
			out.Runs = append(out.Runs, runHead(rs[i]))
		}
		return out, nil
	}
}

// heatmapView projects the benchmarks, each one's runs and the revisions
// into the heat map: a column per revision of the last n, newest first,
// the serving one marked; a row per benchmark; the newest's profile.
func heatmapView(benchmarks benchmarksQuery, runs runsQuery, revisions revisionsQuery) func(ctx context.Context, app string, n int) (Heatmap, error) {
	return func(ctx context.Context, app string, n int) (Heatmap, error) {
		switch {
		case n == 0:
			n = DefaultHeatRevisions
		case n < 0 || n > MaxHeatRevisions:
			return Heatmap{}, domain.Invalid("the heat map is malformed", domain.FieldDetail("revisions", "range", fmt.Sprintf("from 1 to %d", MaxHeatRevisions)))
		}
		newest, serving, err := revisions(ctx, app)
		if err != nil {
			return Heatmap{}, err
		}
		h := Heatmap{Revisions: []HeatRevision{}, Serving: serving, Rows: []HeatRow{}, Newest: HeatProfile{Revision: newest}}
		var revs []int
		for rev := newest; rev >= 1 && len(revs) < n; rev-- {
			revs = append(revs, rev)
			h.Revisions = append(h.Revisions, HeatRevision{Revision: rev, Serving: rev == serving})
		}
		bs, err := benchmarks(ctx, app)
		if err != nil {
			return Heatmap{}, err
		}
		for _, b := range bs {
			rs, err := runs(ctx, app, OfBenchmark(b.Name))
			if err != nil {
				return Heatmap{}, err
			}
			row := heatRow(b, byRevision(rs), revs)
			h.Rows = append(h.Rows, row)
			if len(row.Cells) > 0 {
				h.Newest.count(row.Cells[0])
			}
		}
		return h, nil
	}
}

func (p *HeatProfile) count(c HeatCell) {
	switch {
	case c.State == CellRunning:
		p.Running++
	case c.State == CellNotRun || c.Band == "":
		p.NotRun++
	case c.Band == BandGood:
		p.Good++
	case c.Band == BandAcceptable:
		p.Acceptable++
	default:
		p.Poor++
	}
}

func heatRow(b Benchmark, by map[int][]Run, revisions []int) HeatRow {
	row := HeatRow{Benchmark: b.Name, Note: b.Note, EveryRevision: b.EveryRevision, Bands: b.Bands, Cells: []HeatCell{}}
	for _, rev := range revisions {
		c := HeatCell{Revision: rev, State: CellNotRun}
		if runs := by[rev]; len(runs) > 0 {
			if r := scored(runs); r.Status == RunDone {
				p := pointOf(b, r, rev)
				c.State, c.Run, c.Score, c.Band = CellDone, r.ID, p.Score, p.Band
			}
			if slices.ContainsFunc(runs, inFlight) {
				c.State = CellRunning
			}
		}
		row.Cells = append(row.Cells, c)
	}
	return row
}
