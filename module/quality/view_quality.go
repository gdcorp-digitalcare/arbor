package quality

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/check"
	"github.com/loaapp/arbor/module/quality/match"
)

// The quality views of the live side (docs/2026-11-08-design-console-views.md §4.1, §5): the
// hub with its events and its spend by component, the evals' matrix, an
// eval's page, the monitors' list and a monitor's page, a session's
// quality, and the grades by revision of an ingress's sessions. Each is a
// composition of the module's queries (below), merged into the view's
// shape; §1's conventions hold: one call, lists paged, cost on everything,
// {mean, n} and never a mean alone, the natural order, structure and no
// sentence but an event's.

// LiveRevision is a revision an active ingress targets now, with the
// ingresses targeting it.
type LiveRevision struct {
	Revision  int      `json:"revision"`
	Ingresses []string `json:"ingresses"`
}

// The windows a view reads (§1: the Spend page's five), and the default.
func windowSpan(name string) (time.Duration, bool) {
	switch name {
	case "24h":
		return 24 * time.Hour, true
	case "72h":
		return 72 * time.Hour, true
	case "7d":
		return 7 * 24 * time.Hour, true
	case "14d":
		return 14 * 24 * time.Hour, true
	case "1m":
		return 30 * 24 * time.Hour, true
	}
	return 0, false
}

// DefaultWindow is a view's window when it names none.
const DefaultWindow = "7d"

// Window is a view's span of time and the equal span before it.
type Window struct {
	Name       string    `json:"name"`
	Since      time.Time `json:"since"`
	Until      time.Time `json:"until"`
	PriorSince time.Time `json:"prior_since"`
}

// WindowOf is the window named (""; DefaultWindow) ending at now.
func WindowOf(name string, now time.Time) (Window, error) {
	if name == "" {
		name = DefaultWindow
	}
	d, ok := windowSpan(name)
	if !ok {
		return Window{}, domain.Invalid("the window is one of 24h, 72h, 7d, 14d, 1m", domain.FieldDetail("window", "enum", "24h | 72h | 7d | 14d | 1m"))
	}
	now = now.UTC()
	return Window{Name: name, Since: now.Add(-d), Until: now, PriorSince: now.Add(-2 * d)}, nil
}

// bucket is the trend's bucket for the window: an hour for a day, a day
// for longer.
func (w Window) bucket() time.Duration {
	if w.Until.Sub(w.Since) <= 24*time.Hour {
		return time.Hour
	}
	if w.Until.Sub(w.Since) <= 72*time.Hour {
		return 6 * time.Hour
	}
	return 24 * time.Hour
}

// meanN is a grades' mean and count (the grades with a value).
func meanN(gs []Grade) (MeanN, int64) {
	var out MeanN
	var sum float64
	var cost int64
	for _, g := range gs {
		cost += g.CostMicros
		if g.Value != nil {
			out.N++
			sum += *g.Value
		}
	}
	if out.N > 0 {
		out.Mean = sum / float64(out.N)
	}
	return out, cost
}

// ---- the queries ----

// monitorGrades is app's eval's grades taken by monitors, ended in [since,
// until] (a window ends at now, and a moment of now is in it).
func (m *Module) monitorGrades(ctx context.Context, app, eval string, since, until time.Time) ([]Grade, error) {
	gs, err := m.d.Store.ListGrades(ctx, app, eval, GradeFilter{Live: true, Since: since, Until: until.Add(time.Nanosecond)})
	if err != nil {
		return nil, err
	}
	out := gs[:0]
	for _, g := range gs {
		if g.Source.Kind == SourceMonitor {
			out = append(out, g)
		}
	}
	return out, nil
}

// allGrades is every grade of app's evals ended in [since, until].
func (m *Module) allGrades(ctx context.Context, app string, evals []Eval, since, until time.Time) ([]Grade, error) {
	var out []Grade
	for _, e := range evals {
		gs, err := m.d.Store.ListGrades(ctx, app, e.Name, GradeFilter{Since: since, Until: until.Add(time.Nanosecond)})
		if err != nil {
			return nil, err
		}
		out = append(out, gs...)
	}
	return out, nil
}

// live is app's live revisions (none on a node without a host).
func (m *Module) liveRevisions(ctx context.Context, app string) ([]LiveRevision, error) {
	if m.d.Host == nil {
		return []LiveRevision{}, nil
	}
	ls, err := m.d.Host.Live(ctx, app)
	if err != nil {
		return nil, err
	}
	if ls == nil {
		ls = []LiveRevision{}
	}
	return ls, nil
}

// runEvals is the evals some monitor that is on runs.
func runEvals(ms []Monitor) map[string][]string {
	out := map[string][]string{}
	for _, mo := range ms {
		if !mo.On {
			continue
		}
		for _, e := range mo.Evals {
			out[e] = append(out[e], mo.ID)
		}
	}
	return out
}

// unmonitored is the evals no monitor that is on runs, by name.
func unmonitored(evals []Eval, ms []Monitor) []string {
	run := runEvals(ms)
	out := []string{}
	for _, e := range evals {
		if len(run[e.Name]) == 0 {
			out = append(out, e.Name)
		}
	}
	return out
}

// countsOf sums a monitor's hour counts in [since, until).
func countsOf(cs []HourCounts, monitor string, since, until time.Time) Counts {
	var out Counts
	for _, c := range cs {
		if c.Monitor == monitor && !c.Hour.Before(since) && c.Hour.Before(until) {
			out = out.Add(c.Counts)
		}
	}
	return out
}

// ---- the hub ----

// QualityEvent is one item of the hub's events: its component (eval,
// monitor, experiment, benchmark, probe), the id to link, its kind, a
// sentence, and when.
type QualityEvent struct {
	Component string    `json:"component"`
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Text      string    `json:"text"`
	At        time.Time `json:"at"`
}

// The events' kinds.
const (
	EventBelowThreshold = "below_threshold"
	EventClipped        = "clipped"
	EventDueGrowing     = "due_growing"
	EventOffDependents  = "off_with_dependents"
	EventRunDone        = "run_done"
	EventHoldoutDone    = "holdout_done"
	EventRunFailed      = "run_failed"
	EventBenchmarkRed   = "benchmark_red"
	EventProbeDone      = "probe_done"
)

// LongProbe is how long a probe runs before its end is an event.
const LongProbe = time.Minute

// overdue is how long past its time a due grade is before the pile is
// said to grow.
const overdue = 5 * time.Minute

// ComponentSpend is what one component's grades cost in the window and
// in the span before it.
type ComponentSpend struct {
	Component   string `json:"component"`
	Micros      int64  `json:"micros"`
	PriorMicros int64  `json:"prior_micros"`
}

// The components a grade's source is spent by.
func spendComponents() []string {
	return []string{"monitors", "experiment_runs", "holdout_runs", "benchmark_runs", "probes", "on_demand"}
}

func componentOf(s GradeSource) string {
	switch s.Kind {
	case SourceMonitor:
		return "monitors"
	case SourceProbe:
		return "probes"
	case SourceRun:
		switch s.RunKind {
		case RunHoldout:
			return "holdout_runs"
		case RunOfBenchmark:
			return "benchmark_runs"
		}
		return "experiment_runs"
	}
	return "on_demand"
}

// HubCounts are the hub's component counts.
type HubCounts struct {
	Evals struct {
		Count   int `json:"count"`
		Failing int `json:"failing"`
	} `json:"evals"`
	Monitors struct {
		On          int   `json:"on"`
		GradedWeek  int64 `json:"graded_week"`
		ClippedWeek int64 `json:"clipped_week"`
	} `json:"monitors"`
	Experiments struct {
		Open     int `json:"open"`
		Awaiting int `json:"awaiting_run"`
		Ready    int `json:"ready"`
	} `json:"experiments"`
	Benchmarks HeatProfile `json:"benchmarks"`
	Probes     struct {
		Recent int `json:"recent"`
	} `json:"probes"`
}

// Hub is the quality hub (view/quality): the events, the component counts,
// and the spend by component in the window with the span before it.
type Hub struct {
	Window Window           `json:"window"`
	Events []QualityEvent   `json:"events"`
	Counts HubCounts        `json:"counts"`
	Spend  []ComponentSpend `json:"spend"`
}

// HubView is app's quality hub over the window named.
func (m *Module) HubView(ctx context.Context, app, window string) (Hub, error) {
	now := m.d.Clock.Now().UTC()
	w, err := WindowOf(window, now)
	if err != nil {
		return Hub{}, err
	}
	week := now.Add(-7 * 24 * time.Hour)
	day := now.Truncate(24 * time.Hour)
	h := Hub{Window: w, Events: []QualityEvent{}, Spend: []ComponentSpend{}}
	evals, err := m.d.Store.ListEvals(ctx, app)
	if err != nil {
		return Hub{}, err
	}
	ms, err := m.d.Store.ListMonitors(ctx, app)
	if err != nil {
		return Hub{}, err
	}
	live, err := m.liveRevisions(ctx, app)
	if err != nil {
		return Hub{}, err
	}
	// evals below their threshold on a live revision, with a readable n
	h.Counts.Evals.Count = len(evals)
	for _, e := range evals {
		gs, err := m.monitorGrades(ctx, app, e.Name, w.Since, w.Until)
		if err != nil {
			return Hub{}, err
		}
		failing := false
		for _, lr := range live {
			var mine []Grade
			for _, g := range gs {
				if g.Revision == lr.Revision {
					mine = append(mine, g)
				}
			}
			mn, _ := meanN(mine)
			if mn.N >= e.ReadableN && mn.Mean < e.Threshold {
				failing = true
				h.Events = append(h.Events, QualityEvent{Component: "eval", ID: e.Name, Kind: EventBelowThreshold, At: mine[0].MatchedAt,
					Text: fmt.Sprintf("Eval %s is below its threshold on r%d: %.2f over %d grades, under %.2f.", e.Name, lr.Revision, mn.Mean, mn.N, e.Threshold)})
			}
		}
		if failing {
			h.Counts.Evals.Failing++
		}
	}
	// monitors: clipped today, the due pile growing, off with dependents
	cs, err := m.d.Store.ListCounts(ctx, app, "", week.Truncate(time.Hour), time.Time{})
	if err != nil {
		return Hub{}, err
	}
	run := runEvals(ms)
	weekGrades, err := m.monitorsGrades(ctx, app, week, now)
	if err != nil {
		return Hub{}, err
	}
	for _, mo := range ms {
		wk := countsOf(cs, mo.ID, week, now.Add(time.Hour))
		if mo.On {
			h.Counts.Monitors.On++
		}
		h.Counts.Monitors.GradedWeek += int64(len(weekGrades[mo.ID]))
		h.Counts.Monitors.ClippedWeek += wk.Clipped
		if today := countsOf(cs, mo.ID, day, now.Add(time.Hour)); today.Clipped > 0 {
			h.Events = append(h.Events, QualityEvent{Component: "monitor", ID: mo.ID, Kind: EventClipped, At: now,
				Text: fmt.Sprintf("Monitor %s hit its ceiling today: %d matches not graded.", mo.ID, today.Clipped)})
		}
		due, err := m.d.Store.ListMatches(ctx, app, MatchFilter{Monitor: mo.ID, Status: MatchDue})
		if err != nil {
			return Hub{}, err
		}
		late := 0
		for _, x := range due {
			if x.DueAt != nil && x.DueAt.Before(now.Add(-overdue)) {
				late++
			}
		}
		if late > 0 {
			h.Events = append(h.Events, QualityEvent{Component: "monitor", ID: mo.ID, Kind: EventDueGrowing, At: now,
				Text: fmt.Sprintf("Monitor %s has %d grades past due.", mo.ID, late)})
		}
		if !mo.On {
			var orphans []string
			for _, e := range mo.Evals {
				if len(run[e]) == 0 {
					orphans = append(orphans, e)
				}
			}
			if len(orphans) > 0 {
				h.Events = append(h.Events, QualityEvent{Component: "monitor", ID: mo.ID, Kind: EventOffDependents, At: mo.UpdatedAt,
					Text: fmt.Sprintf("Monitor %s is off, and no monitor runs %d of its evals.", mo.ID, len(orphans))})
			}
		}
	}
	// experiments: a run finished, a holdout run, a failure in the window
	xs, err := m.d.Store.ListExperiments(ctx, app, ExperimentFilter{})
	if err != nil {
		return Hub{}, err
	}
	for _, x := range xs {
		if x.Status == ExperimentConcluded {
			continue
		}
		h.Counts.Experiments.Open++
		if slices.ContainsFunc(x.Candidates, func(c Candidate) bool { return c.Status == CandidateProposed }) {
			h.Counts.Experiments.Awaiting++
		}
	}
	runs, err := m.d.Store.ListRuns(ctx, app, RunFilter{})
	if err != nil {
		return Hub{}, err
	}
	ready := map[string]bool{}
	for _, r := range runs {
		if r.Owner.Kind == OwnerExperiment && r.Holdout && r.Status == RunDone {
			ready[r.Owner.ID] = true
		}
		if r.DoneAt == nil || r.DoneAt.Before(w.Since) {
			continue
		}
		switch {
		case r.Owner.Kind == OwnerExperiment && r.Status == RunFailed:
			h.Events = append(h.Events, QualityEvent{Component: "experiment", ID: r.Owner.ID, Kind: EventRunFailed, At: *r.DoneAt,
				Text: fmt.Sprintf("Run %s of experiment %s failed.", r.ID, r.Owner.ID)})
		case r.Owner.Kind == OwnerExperiment && r.Status == RunDone && r.Holdout:
			h.Events = append(h.Events, QualityEvent{Component: "experiment", ID: r.Owner.ID, Kind: EventHoldoutDone, At: *r.DoneAt,
				Text: fmt.Sprintf("The holdout of experiment %s is graded.", r.Owner.ID)})
		case r.Owner.Kind == OwnerExperiment && r.Status == RunDone:
			h.Events = append(h.Events, QualityEvent{Component: "experiment", ID: r.Owner.ID, Kind: EventRunDone, At: *r.DoneAt,
				Text: fmt.Sprintf("Run %s of experiment %s finished.", r.ID, r.Owner.ID)})
		case r.Owner.Kind == OwnerProbe && r.Status == RunDone && r.StartedAt != nil && r.DoneAt.Sub(*r.StartedAt) >= LongProbe:
			h.Events = append(h.Events, QualityEvent{Component: "probe", ID: r.ID, Kind: EventProbeDone, At: *r.DoneAt,
				Text: fmt.Sprintf("Probe %s finished after %s.", r.ID, shortDuration(r.DoneAt.Sub(*r.StartedAt).Round(time.Second)))})
		}
		if r.Owner.Kind == OwnerProbe {
			h.Counts.Probes.Recent++
		}
	}
	for _, x := range xs {
		if x.Status != ExperimentConcluded && ready[x.ID] {
			h.Counts.Experiments.Ready++
		}
	}
	// benchmarks red on the newest revision
	if m.d.Host != nil {
		hm, err := m.BenchmarkHeatmap(ctx, app, 1)
		if err != nil && !isNotFound(err) {
			return Hub{}, err
		}
		h.Counts.Benchmarks = hm.Newest
		for _, row := range hm.Rows {
			if len(row.Cells) > 0 && row.Cells[0].Band == BandPoor {
				h.Events = append(h.Events, QualityEvent{Component: "benchmark", ID: row.Benchmark, Kind: EventBenchmarkRed, At: now,
					Text: fmt.Sprintf("Benchmark %s is red on the newest revision, r%d.", row.Benchmark, row.Cells[0].Revision)})
			}
		}
	}
	sort.SliceStable(h.Events, func(i, j int) bool { return h.Events[i].At.After(h.Events[j].At) })
	// spend by component, the window and the span before it
	gs, err := m.allGrades(ctx, app, evals, w.PriorSince, w.Until)
	if err != nil {
		return Hub{}, err
	}
	by := map[string]*ComponentSpend{}
	for _, c := range spendComponents() {
		by[c] = &ComponentSpend{Component: c}
	}
	for _, g := range gs {
		s := by[componentOf(g.Source)]
		if g.MatchedAt.Before(w.Since) {
			s.PriorMicros += g.CostMicros
		} else {
			s.Micros += g.CostMicros
		}
	}
	for _, c := range spendComponents() {
		h.Spend = append(h.Spend, *by[c])
	}
	return h, nil
}

// ---- the evals' matrix ----

// The matrix's tiers.
const (
	TierFailing = "failing"
	TierNotRun  = "not_run"
	TierPassing = "passing"
)

// EvalCell is one eval on one live revision: its monitors' grades' mean and
// count over the window, their cost, and the tier.
type EvalCell struct {
	Revision   int    `json:"revision"`
	Grade      MeanN  `json:"grade"`
	CostMicros int64  `json:"cost_micros"`
	Tier       string `json:"tier"`
}

// EvalRow is one eval's row of the matrix: its threshold and readable n,
// the monitors that run it, whether an open experiment decides by it or
// gathers by it, and a cell per live revision.
type EvalRow struct {
	Eval       string     `json:"eval"`
	Version    int        `json:"version"`
	Threshold  float64    `json:"threshold"`
	ReadableN  int        `json:"readable_n"`
	Monitors   []string   `json:"monitors"`
	Experiment bool       `json:"experiment_open"`
	Cells      []EvalCell `json:"cells"`
}

// EvalsMatrix is the evals × live revisions (view/quality/evals), and the
// evals no monitor runs.
type EvalsMatrix struct {
	Window      Window         `json:"window"`
	Revisions   []LiveRevision `json:"revisions"`
	Rows        []EvalRow      `json:"rows"`
	Unmonitored []string       `json:"unmonitored"`
}

func tier(e Eval, monitored bool, g MeanN) string {
	switch {
	case !monitored:
		return TierNotRun
	case g.N >= e.ReadableN && g.Mean < e.Threshold:
		return TierFailing
	}
	return TierPassing
}

// EvalsView is app's evals' matrix over the window named.
func (m *Module) EvalsView(ctx context.Context, app, window string) (EvalsMatrix, error) {
	w, err := WindowOf(window, m.d.Clock.Now())
	if err != nil {
		return EvalsMatrix{}, err
	}
	evals, err := m.d.Store.ListEvals(ctx, app)
	if err != nil {
		return EvalsMatrix{}, err
	}
	ms, err := m.d.Store.ListMonitors(ctx, app)
	if err != nil {
		return EvalsMatrix{}, err
	}
	live, err := m.liveRevisions(ctx, app)
	if err != nil {
		return EvalsMatrix{}, err
	}
	open, err := m.openExperimentEvals(ctx, app)
	if err != nil {
		return EvalsMatrix{}, err
	}
	run := runEvals(ms)
	out := EvalsMatrix{Window: w, Revisions: live, Rows: []EvalRow{}, Unmonitored: unmonitored(evals, ms)}
	for _, e := range evals {
		gs, err := m.monitorGrades(ctx, app, e.Name, w.Since, w.Until)
		if err != nil {
			return EvalsMatrix{}, err
		}
		row := EvalRow{Eval: e.Name, Version: e.Version, Threshold: e.Threshold, ReadableN: e.ReadableN, Monitors: orEmpty(run[e.Name]),
			Experiment: open[e.Name], Cells: []EvalCell{}}
		for _, lr := range live {
			var mine []Grade
			for _, g := range gs {
				if g.Revision == lr.Revision {
					mine = append(mine, g)
				}
			}
			mn, cost := meanN(mine)
			row.Cells = append(row.Cells, EvalCell{Revision: lr.Revision, Grade: mn, CostMicros: cost, Tier: tier(e, len(row.Monitors) > 0, mn)})
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// openExperimentEvals is the evals an open experiment of app decides by
// or gathers by.
func (m *Module) openExperimentEvals(ctx context.Context, app string) (map[string]bool, error) {
	xs, err := m.d.Store.ListExperiments(ctx, app, ExperimentFilter{})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, x := range xs {
		if x.Status == ExperimentConcluded {
			continue
		}
		for _, e := range x.Evals {
			out[e] = true
		}
		if x.Gather != nil {
			out[x.Gather.Eval] = true
		}
	}
	return out, nil
}

// ---- an eval's page ----

// TrendPoint is an eval's monitors' grades on one live revision in one
// bucket of the window: their mean and count, their cost, each measure's.
type TrendPoint struct {
	Revision   int              `json:"revision"`
	Bucket     time.Time        `json:"bucket"`
	Grade      MeanN            `json:"grade"`
	CostMicros int64            `json:"cost_micros"`
	Measures   map[string]MeanN `json:"measures,omitempty"`
}

// VersionTick is a version of the eval written in the window (or before
// it: the version in force at its start), for the trend's ticks; its
// changes against the version before it (the fields that differ).
type VersionTick struct {
	Version   int       `json:"version"`
	At        time.Time `json:"at"`
	By        string    `json:"by,omitempty"`
	Changed   []string  `json:"changed"`
	InWindow  bool      `json:"in_window"`
	Matcher   any       `json:"matcher"`
	Threshold float64   `json:"threshold"`
}

// MonitorUse is a monitor running the eval: on, its sample, its trigger.
type MonitorUse struct {
	ID      string  `json:"id"`
	On      bool    `json:"on"`
	Sample  Sample  `json:"sample"`
	Trigger Trigger `json:"trigger"`
}

// ExperimentUse is an experiment deciding by the eval (or gathering by it).
type ExperimentUse struct {
	ID       string           `json:"id"`
	Question string           `json:"question"`
	Status   ExperimentStatus `json:"status"`
	Decides  bool             `json:"decides"`
	Gathers  bool             `json:"gathers"`
}

// GradeRow is a grade as a page lists it.
type GradeRow struct {
	Session    string             `json:"session"`
	Revision   int                `json:"revision,omitempty"`
	Ingress    string             `json:"ingress,omitempty"`
	Version    int                `json:"version"`
	Slice      match.Slice        `json:"slice"`
	Value      *float64           `json:"value"`
	Measures   map[string]float64 `json:"measures,omitempty"`
	CostMicros int64              `json:"cost_micros"`
	Source     GradeSource        `json:"source"`
	MatchedAt  time.Time          `json:"matched_at"`
	Key        string             `json:"key"`
}

func gradeRow(g Grade) GradeRow {
	return GradeRow{Session: g.Session, Revision: g.Revision, Ingress: g.Ingress, Version: g.Version, Slice: g.Slice, Value: g.Value, Measures: g.Measures,
		CostMicros: g.CostMicros, Source: g.Source, MatchedAt: g.MatchedAt, Key: g.Key()}
}

// Spend is a cost in the window and the span before it.
type Spend struct {
	Micros      int64 `json:"micros"`
	PriorMicros int64 `json:"prior_micros"`
}

// EvalPage is an eval's page (view/quality/evals/{eval}): its structure
// (the eval as written: matcher, checks, judge and its score, rule,
// threshold, readable n), the trend per live revision per bucket over the
// window with the versions as ticks, the spend of the week, who uses it,
// its recent grades (paged) and its versions.
type EvalPage struct {
	Eval        Eval            `json:"eval"`
	Window      Window          `json:"window"`
	Bucket      domain.Duration `json:"bucket"`
	Revisions   []LiveRevision  `json:"revisions"`
	Trend       []TrendPoint    `json:"trend"`
	Versions    []VersionTick   `json:"versions"`
	Week        Spend           `json:"week"`
	Monitors    []MonitorUse    `json:"monitors"`
	Experiments []ExperimentUse `json:"experiments"`
	Benchmarks  []string        `json:"benchmarks"`
	Recent      Page[GradeRow]  `json:"recent"`
}

// EvalView is app's eval's page over the window named, its recent grades
// paged as p says.
func (m *Module) EvalView(ctx context.Context, app, name, window string, p Paging) (EvalPage, error) {
	now := m.d.Clock.Now().UTC()
	w, err := WindowOf(window, now)
	if err != nil {
		return EvalPage{}, err
	}
	e, err := m.d.Store.GetEval(ctx, app, name, 0)
	if err != nil {
		return EvalPage{}, err
	}
	live, err := m.liveRevisions(ctx, app)
	if err != nil {
		return EvalPage{}, err
	}
	out := EvalPage{Eval: e, Window: w, Bucket: domain.Duration(w.bucket()), Revisions: live, Trend: []TrendPoint{}, Versions: []VersionTick{},
		Monitors: []MonitorUse{}, Experiments: []ExperimentUse{}, Benchmarks: []string{}}
	gs, err := m.monitorGrades(ctx, app, name, w.Since, w.Until)
	if err != nil {
		return EvalPage{}, err
	}
	isLive := map[int]bool{}
	for _, lr := range live {
		isLive[lr.Revision] = true
	}
	var onLive []Grade
	for _, g := range gs {
		if isLive[g.Revision] {
			onLive = append(onLive, g)
		}
	}
	for _, a := range Aggregate(onLive, ByRevision, w.bucket()) {
		tp := TrendPoint{Revision: a.Revision, Bucket: *a.Bucket, Grade: MeanN{Mean: a.Mean, N: a.Count}, CostMicros: a.CostMicros}
		for k, x := range a.Measures {
			if tp.Measures == nil {
				tp.Measures = map[string]MeanN{}
			}
			tp.Measures[k] = MeanN{Mean: x.Mean, N: x.Count}
		}
		out.Trend = append(out.Trend, tp)
	}
	// versions: each against the one before it
	var prev *Eval
	for v := 1; v <= e.Version; v++ {
		x, err := m.d.Store.GetEval(ctx, app, name, v)
		if isNotFound(err) {
			continue
		}
		if err != nil {
			return EvalPage{}, err
		}
		tick := VersionTick{Version: v, At: x.CreatedAt, By: x.CreatedBy, Changed: evalChanges(prev, x), InWindow: !x.CreatedAt.Before(w.Since),
			Matcher: x.Matcher, Threshold: x.Threshold}
		out.Versions = append(out.Versions, tick)
		prev = &x
	}
	// the week's spend: every grade of the eval
	all, err := m.d.Store.ListGrades(ctx, app, name, GradeFilter{Since: now.Add(-14 * 24 * time.Hour), Until: now.Add(time.Nanosecond)})
	if err != nil {
		return EvalPage{}, err
	}
	benchmarks := map[string]bool{}
	for _, g := range all {
		if g.MatchedAt.Before(now.Add(-7 * 24 * time.Hour)) {
			out.Week.PriorMicros += g.CostMicros
		} else {
			out.Week.Micros += g.CostMicros
		}
	}
	// who uses it
	ms, err := m.d.Store.ListMonitors(ctx, app)
	if err != nil {
		return EvalPage{}, err
	}
	for _, mo := range ms {
		if slices.Contains(mo.Evals, name) {
			out.Monitors = append(out.Monitors, MonitorUse{ID: mo.ID, On: mo.On, Sample: mo.Sample, Trigger: mo.Trigger})
		}
	}
	xs, err := m.d.Store.ListExperiments(ctx, app, ExperimentFilter{})
	if err != nil {
		return EvalPage{}, err
	}
	for _, x := range xs {
		decides, gathers := slices.Contains(x.Evals, name), x.Gather != nil && x.Gather.Eval == name
		if x.Status != ExperimentConcluded && (decides || gathers) {
			out.Experiments = append(out.Experiments, ExperimentUse{ID: x.ID, Question: x.Question, Status: x.Status, Decides: decides, Gathers: gathers})
		}
	}
	runs, err := m.d.Store.ListRuns(ctx, app, RunFilter{Owner: RunOwner{Kind: OwnerBenchmark}})
	if err != nil {
		return EvalPage{}, err
	}
	for _, r := range runs {
		if _, ok := r.Evals[name]; ok {
			benchmarks[r.Owner.ID] = true
		}
	}
	out.Benchmarks = append(out.Benchmarks, sortedKeys(benchmarks)...)
	// recent grades, every source's, newest first
	recent, err := m.d.Store.ListGrades(ctx, app, name, GradeFilter{})
	if err != nil {
		return EvalPage{}, err
	}
	rows := make([]GradeRow, 0, len(recent))
	for _, g := range recent {
		rows = append(rows, gradeRow(g))
	}
	if out.Recent, err = page(rows, func(r GradeRow) string { return r.Key }, p.Limit, p.After); err != nil {
		return EvalPage{}, err
	}
	return out, nil
}

// evalChanges is the fields of x that differ from prev's (every field for
// the first version).
func evalChanges(prev *Eval, x Eval) []string {
	fields := []string{"note", "matcher", "checks", "judge", "rule", "threshold", "readable_n"}
	if prev == nil {
		return fields
	}
	a, b := map[string]any{}, map[string]any{}
	_ = jsonUnmarshal(mustJSON(*prev), &a)
	_ = jsonUnmarshal(mustJSON(x), &b)
	out := []string{}
	for _, f := range fields {
		if string(mustJSON(a[f])) != string(mustJSON(b[f])) {
			out = append(out, f)
		}
	}
	return out
}

// ---- the monitors ----

// monitorsGrades is app's grades taken by monitors (every eval's), ended
// in [since, until], by monitor: what a monitor graded and spent is its
// grades, by their source.
func (m *Module) monitorsGrades(ctx context.Context, app string, since, until time.Time) (map[string][]Grade, error) {
	evals, err := m.d.Store.ListEvals(ctx, app)
	if err != nil {
		return nil, err
	}
	out := map[string][]Grade{}
	for _, e := range evals {
		gs, err := m.monitorGrades(ctx, app, e.Name, since, until)
		if err != nil {
			return nil, err
		}
		for _, g := range gs {
			out[g.Source.Monitor] = append(out[g.Source.Monitor], g)
		}
	}
	return out, nil
}

// Tally is a monitor's counters over a span (what its grades cannot say:
// matched, clipped, sampled out, due) with what its grades say: how many
// it took and what they cost.
type Tally struct {
	Counts
	Graded      int   `json:"graded"`
	SpendMicros int64 `json:"spend_micros"`
}

// tallyOf is the counters and the grades as one tally.
func tallyOf(c Counts, gs []Grade) Tally {
	t := Tally{Counts: c, Graded: len(gs)}
	for _, g := range gs {
		t.SpendMicros += g.CostMicros
	}
	return t
}

// MonitorRow is one monitor as the list shows it: its policy, this week's
// tally and the grades it has due now.
type MonitorRow struct {
	Monitor Monitor `json:"monitor"`
	Week    Tally   `json:"week"`
	Due     int     `json:"due_now"`
}

// MonitorsView is the monitors' list (view/quality/monitors) and the evals
// no monitor runs.
type MonitorsView struct {
	Items       []MonitorRow `json:"items"`
	Next        string       `json:"next,omitempty"`
	Unmonitored []string     `json:"unmonitored"`
}

// MonitorsList is app's monitors with this week's tallies, paged.
func (m *Module) MonitorsList(ctx context.Context, app string, p Paging) (MonitorsView, error) {
	now := m.d.Clock.Now().UTC()
	week := now.Add(-7 * 24 * time.Hour)
	ms, err := m.d.Store.ListMonitors(ctx, app)
	if err != nil {
		return MonitorsView{}, err
	}
	evals, err := m.d.Store.ListEvals(ctx, app)
	if err != nil {
		return MonitorsView{}, err
	}
	cs, err := m.d.Store.ListCounts(ctx, app, "", week.Truncate(time.Hour), time.Time{})
	if err != nil {
		return MonitorsView{}, err
	}
	gs, err := m.monitorsGrades(ctx, app, week, now)
	if err != nil {
		return MonitorsView{}, err
	}
	rows := []MonitorRow{}
	for _, mo := range ms {
		due, err := m.d.Store.ListMatches(ctx, app, MatchFilter{Monitor: mo.ID, Status: MatchDue})
		if err != nil {
			return MonitorsView{}, err
		}
		rows = append(rows, MonitorRow{Monitor: mo, Week: tallyOf(countsOf(cs, mo.ID, week.Truncate(time.Hour), now.Add(time.Hour)), gs[mo.ID]), Due: len(due)})
	}
	pg, err := page(rows, func(r MonitorRow) string { return r.Monitor.ID }, p.Limit, p.After)
	if err != nil {
		return MonitorsView{}, err
	}
	return MonitorsView{Items: pg.Items, Next: pg.Next, Unmonitored: unmonitored(evals, ms)}, nil
}

// DayTally is a monitor's tally of one day (its start, UTC): the counters
// of its hours, the grades whose moment ended in it.
type DayTally struct {
	Day time.Time `json:"day"`
	Tally
}

// EvalMean is an eval's monitor's grades' mean and count, and their cost.
type EvalMean struct {
	Eval       string `json:"eval"`
	Grade      MeanN  `json:"grade"`
	CostMicros int64  `json:"cost_micros"`
}

// MonitorPage is a monitor's page (view/quality/monitors/{id}): its
// policy, its tally per day over 7 or 30 days, per eval its grades' mean
// and count this week, its due list with reasons, and its recent grades
// (paged, newest first).
type MonitorPage struct {
	Monitor Monitor        `json:"monitor"`
	Days    []DayTally     `json:"days"`
	Evals   []EvalMean     `json:"evals"`
	Due     []Match        `json:"due"`
	Recent  Page[GradeRow] `json:"recent"`
}

// MonitorView is app's monitor's page over days (7 or 30), its recent
// grades paged as p says.
func (m *Module) MonitorView(ctx context.Context, app, id string, days int, p Paging) (MonitorPage, error) {
	switch days {
	case 0:
		days = 7
	case 7, 30:
	default:
		return MonitorPage{}, domain.Invalid("days is 7 or 30", domain.FieldDetail("days", "enum", "7 | 30"))
	}
	now := m.d.Clock.Now().UTC()
	mo, err := m.d.Store.GetMonitor(ctx, app, id)
	if err != nil {
		return MonitorPage{}, err
	}
	today := now.Truncate(24 * time.Hour)
	first := today.Add(-time.Duration(days-1) * 24 * time.Hour)
	cs, err := m.d.Store.ListCounts(ctx, app, id, first, time.Time{})
	if err != nil {
		return MonitorPage{}, err
	}
	all, err := m.monitorsGrades(ctx, app, first, now)
	if err != nil {
		return MonitorPage{}, err
	}
	mine := all[id]
	out := MonitorPage{Monitor: mo, Days: []DayTally{}, Evals: []EvalMean{}}
	for d := first; !d.After(today); d = d.Add(24 * time.Hour) {
		var that []Grade
		for _, g := range mine {
			if t := g.MatchedAt.UTC(); !t.Before(d) && t.Before(d.Add(24*time.Hour)) {
				that = append(that, g)
			}
		}
		out.Days = append(out.Days, DayTally{Day: d, Tally: tallyOf(countsOf(cs, id, d, d.Add(24*time.Hour)), that)})
	}
	week := now.Add(-7 * 24 * time.Hour)
	for _, name := range mo.Evals {
		var these []Grade
		for _, g := range mine {
			if g.Eval == name && !g.MatchedAt.Before(week) {
				these = append(these, g)
			}
		}
		mn, cost := meanN(these)
		out.Evals = append(out.Evals, EvalMean{Eval: name, Grade: mn, CostMicros: cost})
	}
	if out.Due, err = m.ListDue(ctx, app, id); err != nil {
		return MonitorPage{}, err
	}
	// recent grades: every one the monitor took, newest first
	var recent []Grade
	evals, err := m.d.Store.ListEvals(ctx, app)
	if err != nil {
		return MonitorPage{}, err
	}
	for _, e := range evals {
		gs, err := m.d.Store.ListGrades(ctx, app, e.Name, GradeFilter{Live: true})
		if err != nil {
			return MonitorPage{}, err
		}
		for _, g := range gs {
			if g.Source.Kind == SourceMonitor && g.Source.Monitor == id {
				recent = append(recent, g)
			}
		}
	}
	sort.SliceStable(recent, func(i, j int) bool {
		if !recent[i].MatchedAt.Equal(recent[j].MatchedAt) {
			return recent[i].MatchedAt.After(recent[j].MatchedAt)
		}
		return recent[i].Eval+"/"+recent[i].Key() > recent[j].Eval+"/"+recent[j].Key()
	})
	rows := make([]GradeRow, 0, len(recent))
	for _, g := range recent {
		r := gradeRow(g)
		r.Key = g.Eval + "/" + r.Key
		rows = append(rows, r)
	}
	if out.Recent, err = page(rows, func(r GradeRow) string { return r.Key }, p.Limit, p.After); err != nil {
		return MonitorPage{}, err
	}
	return out, nil
}

// ---- a session's quality ----

// SessionGrade is a grade on the session as its page lists it: the eval,
// the window, the grade and its measures, the judge's reasoning, the
// monitor that took it (none: another source), its cost, and the eval's
// threshold and readable n (the grade's colour).
type SessionGrade struct {
	// ID is the grade's key (Grade.Key): what view/activity's judged act
	// names it by
	ID         string             `json:"id"`
	Eval       string             `json:"eval"`
	Version    int                `json:"version"`
	Threshold  float64            `json:"threshold"`
	ReadableN  int                `json:"readable_n"`
	Slice      match.Slice        `json:"slice"`
	Value      *float64           `json:"value"`
	Measures   map[string]float64 `json:"measures,omitempty"`
	Reason     string             `json:"reason,omitempty"`
	Error      string             `json:"error,omitempty"`
	Monitor    string             `json:"monitor,omitempty"`
	Source     GradeSource        `json:"source"`
	CostMicros int64              `json:"cost_micros"`
	MatchedAt  time.Time          `json:"matched_at"`
}

// SessionCase is a case kept from the session: its number within its
// owner, its owner and the runs that replayed it, oldest first.
type SessionCase struct {
	Case       string       `json:"case"`
	Number     int          `json:"number"`
	Name       string       `json:"name"`
	Slice      *match.Slice `json:"slice,omitempty"`
	Experiment string       `json:"experiment,omitempty"`
	Benchmark  string       `json:"benchmark,omitempty"`
	Runs       []SessionRun `json:"runs"`
}

// SessionRun is a run with its number within its owner's runs.
type SessionRun struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
}

// SessionReplay is what a replay session is a replay of (its marks: the
// run, the case, the arm, a repeat's index): the run with its number
// within its owner's runs and its owner, the case with its number within
// its owner (0 when the case is gone).
type SessionReplay struct {
	Run        string   `json:"run"`
	RunNumber  int      `json:"run_number"`
	Owner      RunOwner `json:"owner"`
	Case       string   `json:"case"`
	CaseNumber int      `json:"case_number,omitempty"`
	Arm        string   `json:"arm"`
	Repeat     string   `json:"repeat,omitempty"`
}

// A case's and a run's numbers are their places in their owner's, counted
// from 1 in creation order (cases oldest first, as ListCases gives them;
// runs by their creation): what the console calls case 3 or run 2, a
// cases page's row number and a replay's case_number alike. A
// case or a run deleted moves the numbers of those after it.

// caseNumbers is each case's number within its owner.
func caseNumbers(cs []Case) map[string]int {
	out := map[string]int{}
	seen := map[[2]string]int{}
	for _, c := range cs {
		k := [2]string{c.Experiment, c.Benchmark}
		seen[k]++
		out[c.ID] = seen[k]
	}
	return out
}

// runNumbers is each run's number within its owner's runs (runs as
// ListRuns gives them, newest first).
func runNumbers(runs []Run) map[string]int {
	out := map[string]int{}
	seen := map[RunOwner]int{}
	for i := len(runs) - 1; i >= 0; i-- {
		seen[runs[i].Owner]++
		out[runs[i].ID] = seen[runs[i].Owner]
	}
	return out
}

// SessionQuality is a session's quality (view/quality/sessions/{id},
// docs/2026-11-08-design-console-views.md §5): its grades, the matches not graded (sampled
// out, clipped: silence read as policy) and those due, the probes forked
// from it, and the cases kept from it.
type SessionQuality struct {
	Session   string         `json:"session"`
	Evals     []string       `json:"evals"` // the app's evals by name (grade now's choice)
	Grades    []SessionGrade `json:"grades"`
	NotGraded []Match        `json:"not_graded"`
	Due       []Match        `json:"due"`
	Probes    []ProbeRow     `json:"probes"`
	Cases     []SessionCase  `json:"cases"`
	// Replay is what the session replays, when its marks say it is one of
	// a run's replays.
	Replay *SessionReplay `json:"replay,omitempty"`
}

// SessionView is app's session's quality; marks are the session's labels
// when the caller has them (a run's replay is told by its marks: nil
// reads no replay).
func (m *Module) SessionView(ctx context.Context, app, session string, marks map[string]string) (SessionQuality, error) {
	out := SessionQuality{Session: session, Evals: []string{}, Grades: []SessionGrade{}, NotGraded: []Match{}, Due: []Match{}, Probes: []ProbeRow{}, Cases: []SessionCase{}}
	evals, err := m.d.Store.ListEvals(ctx, app)
	if err != nil {
		return SessionQuality{}, err
	}
	for _, e := range evals {
		out.Evals = append(out.Evals, e.Name)
		gs, err := m.d.Store.ListGrades(ctx, app, e.Name, GradeFilter{Session: session})
		if err != nil {
			return SessionQuality{}, err
		}
		for _, g := range gs {
			sg := SessionGrade{ID: g.Key(), Eval: g.Eval, Version: g.Version, Threshold: e.Threshold, ReadableN: e.ReadableN, Slice: g.Slice, Value: g.Value, Measures: g.Measures, Error: g.Error, Monitor: g.Source.Monitor,
				Source: g.Source, CostMicros: g.CostMicros, MatchedAt: g.MatchedAt}
			if g.Judge != nil {
				sg.Reason = g.Judge.Reason
			}
			out.Grades = append(out.Grades, sg)
		}
	}
	sort.SliceStable(out.Grades, func(i, j int) bool { return out.Grades[i].MatchedAt.Before(out.Grades[j].MatchedAt) })
	xs, err := m.d.Store.ListMatches(ctx, app, MatchFilter{Session: session})
	if err != nil {
		return SessionQuality{}, err
	}
	for i := len(xs) - 1; i >= 0; i-- {
		switch x := xs[i]; x.Status {
		case MatchSampledOut, MatchClipped:
			out.NotGraded = append(out.NotGraded, x)
		case MatchDue:
			out.Due = append(out.Due, x)
		}
	}
	probes, err := probesView(m.queryRuns, m.queryCases)(ctx, app, Paging{})
	if err != nil {
		return SessionQuality{}, err
	}
	for _, p := range probes.Items {
		if p.Session == session {
			out.Probes = append(out.Probes, p)
		}
	}
	cs, err := m.d.Store.ListCases(ctx, app, CaseFilter{})
	if err != nil {
		return SessionQuality{}, err
	}
	runs, err := m.d.Store.ListRuns(ctx, app, RunFilter{})
	if err != nil {
		return SessionQuality{}, err
	}
	cn, rn := caseNumbers(cs), runNumbers(runs)
	for _, c := range cs {
		if c.Origin.Session != session {
			continue
		}
		sc := SessionCase{Case: c.ID, Number: cn[c.ID], Name: c.Name, Slice: c.Slice, Experiment: c.Experiment, Benchmark: c.Benchmark, Runs: []SessionRun{}}
		for i := len(runs) - 1; i >= 0; i-- {
			if slices.Contains(runs[i].Cases, c.ID) {
				sc.Runs = append(sc.Runs, SessionRun{ID: runs[i].ID, Number: rn[runs[i].ID]})
			}
		}
		out.Cases = append(out.Cases, sc)
	}
	if marks[LabelRun] == "" {
		// no marks in hand (the module's own route): the cell whose
		// replay, or one of whose repeats, the session is
		if marks, err = m.replayMarks(ctx, runs, session); err != nil {
			return SessionQuality{}, err
		}
	}
	if run := marks[LabelRun]; run != "" {
		for _, r := range runs {
			if r.ID == run {
				out.Replay = &SessionReplay{Run: r.ID, RunNumber: rn[r.ID], Owner: r.Owner, Case: marks[LabelCase], CaseNumber: cn[marks[LabelCase]],
					Arm: marks[LabelArm], Repeat: marks[LabelRepeat]}
			}
		}
	}
	return out, nil
}

// replayMarks are the marks a run's replay carries, read from the module's
// own cells: the run, case and arm of the cell whose replay session is,
// the repeat's index when it is one of the cell's repeats; nil when it is
// none's.
func (m *Module) replayMarks(ctx context.Context, runs []Run, session string) (map[string]string, error) {
	for _, r := range runs {
		cells, err := m.d.Store.ListReplays(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, c := range cells {
			marks := map[string]string{LabelRun: c.Run, LabelCase: c.Case, LabelArm: c.Arm}
			for _, rp := range c.Repeats {
				if rp.Session == session {
					marks[LabelRepeat] = strconv.Itoa(rp.Index)
					return marks, nil
				}
			}
			if c.Session == session {
				if c.Repeat > 0 || len(c.Repeats) > 0 {
					marks[LabelRepeat] = strconv.Itoa(c.Repeat) // the repeat in flight
				}
				return marks, nil
			}
		}
	}
	return nil, nil
}

// ---- grades by revision for an ingress ----

// RevisionGrade is an eval's monitors' grades on one revision over the
// window and the span before it: mean and count, cost.
type RevisionGrade struct {
	Revision   int   `json:"revision"`
	Target     bool  `json:"target"`
	Grade      MeanN `json:"grade"`
	CostMicros int64 `json:"cost_micros"`
	Prior      MeanN `json:"prior"`
	PriorCost  int64 `json:"prior_cost_micros"`
}

// IngressEval is one eval's grades by revision over an ingress's sessions.
type IngressEval struct {
	Eval      string          `json:"eval"`
	Threshold float64         `json:"threshold"`
	ReadableN int             `json:"readable_n"`
	Revisions []RevisionGrade `json:"revisions"`
}

// IngressGrades is the grades by revision of the sessions that arrived
// through an ingress (view/quality/ingresses/{name}): the revisions it
// targets now, and per eval the monitors' grades grouped by the session's
// revision over the window, with the span before it.
type IngressGrades struct {
	Ingress string        `json:"ingress"`
	Window  Window        `json:"window"`
	Targets []int         `json:"targets"`
	Evals   []IngressEval `json:"evals"`
}

// IngressView is app's ingress's grades by revision over the window named.
func (m *Module) IngressView(ctx context.Context, app, ingress, window string) (IngressGrades, error) {
	w, err := WindowOf(window, m.d.Clock.Now())
	if err != nil {
		return IngressGrades{}, err
	}
	live, err := m.liveRevisions(ctx, app)
	if err != nil {
		return IngressGrades{}, err
	}
	out := IngressGrades{Ingress: ingress, Window: w, Targets: []int{}, Evals: []IngressEval{}}
	target := map[int]bool{}
	for _, lr := range live {
		if slices.Contains(lr.Ingresses, ingress) {
			out.Targets = append(out.Targets, lr.Revision)
			target[lr.Revision] = true
		}
	}
	evals, err := m.d.Store.ListEvals(ctx, app)
	if err != nil {
		return IngressGrades{}, err
	}
	for _, e := range evals {
		gs, err := m.monitorGrades(ctx, app, e.Name, w.PriorSince, w.Until)
		if err != nil {
			return IngressGrades{}, err
		}
		now, prior := map[int][]Grade{}, map[int][]Grade{}
		revs := map[int]bool{}
		for _, g := range gs {
			if g.Ingress != ingress {
				continue
			}
			revs[g.Revision] = true
			if g.MatchedAt.Before(w.Since) {
				prior[g.Revision] = append(prior[g.Revision], g)
			} else {
				now[g.Revision] = append(now[g.Revision], g)
			}
		}
		for r := range target {
			revs[r] = true
		}
		if len(revs) == 0 {
			continue
		}
		ie := IngressEval{Eval: e.Name, Threshold: e.Threshold, ReadableN: e.ReadableN, Revisions: []RevisionGrade{}}
		keys := make([]int, 0, len(revs))
		for r := range revs {
			keys = append(keys, r)
		}
		sort.Sort(sort.Reverse(sort.IntSlice(keys)))
		for _, r := range keys {
			g, c := meanN(now[r])
			pg, pc := meanN(prior[r])
			ie.Revisions = append(ie.Revisions, RevisionGrade{Revision: r, Target: target[r], Grade: g, CostMicros: c, Prior: pg, PriorCost: pc})
		}
		out.Evals = append(out.Evals, ie)
	}
	return out, nil
}

// ---- a cell's grades ----

// GradeChecks is a grade's checks: how many passed and the names of those
// that failed.
type GradeChecks struct {
	Passed int      `json:"passed"`
	Failed []string `json:"failed"`
}

// MatrixGrade is a grade of a matrix cell: the grade row, its checks, and whether
// its window could not close under the trigger (partial).
type MatrixGrade struct {
	GradeRow
	Checks  GradeChecks `json:"checks"`
	Partial bool        `json:"partial,omitempty"`
}

// CellGrades is the evals matrix's cell read whole
// (view/quality/evals/{eval}/grades?revision=): one eval's monitors'
// grades on one live revision over the window, newest first and paged,
// with the eval's threshold and readable n and the cell's {mean, n}.
type CellGrades struct {
	AsOf      time.Time     `json:"as_of"`
	Eval      string        `json:"eval"`
	Version   int           `json:"version"`
	Revision  int           `json:"revision"`
	Window    Window        `json:"window"`
	Threshold float64       `json:"threshold"`
	ReadableN int           `json:"readable_n"`
	Cell      MeanN         `json:"cell"`
	Items     []MatrixGrade `json:"items"`
	Next      string        `json:"next,omitempty"`
}

// CellGradesView is app's eval's grades on revision over the window named.
func (m *Module) CellGradesView(ctx context.Context, app, eval string, revision int, window string, p Paging) (CellGrades, error) {
	if revision <= 0 {
		return CellGrades{}, domain.Invalid("a cell names its revision", domain.FieldDetail("revision", "required", "the live revision of the cell"))
	}
	now := m.d.Clock.Now()
	w, err := WindowOf(window, now)
	if err != nil {
		return CellGrades{}, err
	}
	e, err := m.d.Store.GetEval(ctx, app, eval, 0)
	if err != nil {
		return CellGrades{}, err
	}
	gs, err := m.monitorGrades(ctx, app, eval, w.Since, w.Until)
	if err != nil {
		return CellGrades{}, err
	}
	var mine []Grade
	for _, g := range gs {
		if g.Revision == revision {
			mine = append(mine, g)
		}
	}
	cell, _ := meanN(mine)
	sort.SliceStable(mine, func(i, j int) bool { return mine[i].MatchedAt.After(mine[j].MatchedAt) })
	rows := make([]MatrixGrade, 0, len(mine))
	for _, g := range mine {
		c := MatrixGrade{GradeRow: gradeRow(g), Checks: GradeChecks{Failed: []string{}}, Partial: g.Slice.Partial}
		for _, v := range g.Checks {
			switch v.Status {
			case check.Pass:
				c.Checks.Passed++
			case check.Fail:
				c.Checks.Failed = append(c.Checks.Failed, v.Name)
			}
		}
		rows = append(rows, c)
	}
	pg, err := page(rows, func(c MatrixGrade) string { return c.Key }, p.Limit, p.After)
	if err != nil {
		return CellGrades{}, err
	}
	return CellGrades{AsOf: now, Eval: e.Name, Version: e.Version, Revision: revision, Window: w, Threshold: e.Threshold, ReadableN: e.ReadableN, Cell: cell,
		Items: pg.Items, Next: pg.Next}, nil
}
