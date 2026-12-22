package quality

import (
	"context"
	"slices"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/check"
)

// The run's views (docs/2026-11-08-design-console-views.md §4.1): a run's grid
// (view/runs/{run}), one cell (view/runs/{run}/{case}/{arm}) and the probes
// (view/probes), each composed of the module's queries (view.go).

// RunView is a run's page: its head, its grid of the owner's cases × arms
// (the baseline arm first), a cell per case × arm, and the footer by owner.
type RunView struct {
	Head   RunViewHead `json:"head"`
	Cases  []string    `json:"cases"`
	Arms   []Arm       `json:"arms"`
	Cells  []RunCell   `json:"cells"`
	Footer RunFooter   `json:"footer"`
}

// RunViewHead is a run's head: its owner, label, arms, status, who made and
// started it and when, its progress, the eval versions it was graded by,
// what it cost, its error.
type RunViewHead struct {
	ID         string         `json:"id"`
	Owner      RunOwner       `json:"owner"`
	Label      string         `json:"label,omitempty"`
	Holdout    bool           `json:"holdout,omitempty"`
	Status     RunStatus      `json:"status"`
	CreatedAt  time.Time      `json:"created_at"`
	CreatedBy  string         `json:"created_by,omitempty"`
	StartedAt  *time.Time     `json:"started_at,omitempty"`
	StartedBy  string         `json:"started_by,omitempty"`
	DoneAt     *time.Time     `json:"done_at,omitempty"`
	Progress   RunProgress    `json:"progress"`
	Evals      map[string]int `json:"evals,omitempty"`
	CostMicros int64          `json:"cost_micros"`
	Error      string         `json:"error,omitempty"`
}

// RunProgress counts a run's cells: all, done, failed (could not run).
type RunProgress struct {
	Cells  int `json:"cells"`
	Done   int `json:"done"`
	Failed int `json:"failed"`
}

// RunCell is one case × arm: its replay's state, its grades (one per eval
// that fired past the point), the evals that matched the case's original
// and did not fire on it (Unfired: "didn't fire"), how its until ended,
// what it cost.
type RunCell struct {
	Case       string       `json:"case"`
	Arm        string       `json:"arm"`
	State      string       `json:"state"`
	Failed     bool         `json:"failed,omitempty"`
	Grades     []GradeBrief `json:"grades"`
	Unfired    []string     `json:"unfired"`
	Until      string       `json:"until,omitempty"`
	EndReason  string       `json:"end_reason,omitempty"`
	CostMicros int64        `json:"cost_micros"`
}

// RunFooter is the run's word by owner: per arm its score ({mean, n}), its
// band against a benchmark's bands, its cost, and under an experiment's
// objective its rank and objective; Ranked the arms best first (an
// experiment's).
type RunFooter struct {
	Owner  string      `json:"owner"`
	Arms   []FooterArm `json:"arms"`
	Ranked []string    `json:"ranked,omitempty"`
	Bands  *Bands      `json:"bands,omitempty"`
}

// FooterArm is one arm in the footer.
type FooterArm struct {
	Arm        string   `json:"arm"`
	Candidate  string   `json:"candidate,omitempty"`
	Revision   int      `json:"revision"`
	Baseline   bool     `json:"baseline,omitempty"`
	Score      *MeanN   `json:"score,omitempty"`
	Band       string   `json:"band,omitempty"`
	CostMicros int64    `json:"cost_micros"`
	Objective  *float64 `json:"objective,omitempty"`
	Rank       int      `json:"rank,omitempty"`
	BelowFloor bool     `json:"below_floor,omitempty"`
}

// RunView is app's run's page (view/runs/{run}).
func (m *Module) RunView(ctx context.Context, app, id string) (RunView, error) {
	return runView(m.queryRun, m.queryReplays, m.runCases, m.queryBenchmark)(ctx, app, id)
}

// CellView is one cell of app's run (view/runs/{run}/{case}/{arm}).
func (m *Module) CellView(ctx context.Context, app, run, caseID, arm string) (CellPage, error) {
	return cellView(m.queryRun, m.queryReplays, m.runCases, m.queryEvals, m.queryReading)(ctx, app, run, caseID, arm)
}

// ProbesView is app's probes, newest first, paged (view/probes).
func (m *Module) ProbesView(ctx context.Context, app string, p Paging) (Page[ProbeRow], error) {
	return probesView(m.queryRuns, m.queryCases)(ctx, app, p)
}

// runCasesQuery is a run's cases: its owner's, oldest first as ListCases
// gives them (a probe's inline case alone).
type runCasesQuery func(ctx context.Context, app string, r Run) ([]Case, error)

func (m *Module) runCases(ctx context.Context, app string, r Run) ([]Case, error) {
	if r.Probe != nil {
		return []Case{r.Probe.Case}, nil
	}
	return m.queryCases(ctx, app, CaseFilter{Experiment: r.Experiment(), Benchmark: r.Benchmark()})
}

// casesByID is cs by id.
func casesByID(cs []Case) map[string]*Case {
	out := make(map[string]*Case, len(cs))
	for i := range cs {
		out[cs[i].ID] = &cs[i]
	}
	return out
}

func headOf(x summarized) RunViewHead {
	r := x.run
	h := RunViewHead{ID: r.ID, Owner: r.Owner, Label: r.Label, Holdout: r.Holdout, Status: r.Status, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy,
		StartedAt: r.StartedAt, StartedBy: r.StartedBy, DoneAt: r.DoneAt, Evals: r.Evals, CostMicros: costOf(x.sum), Error: r.Error,
		Progress: RunProgress{Cells: len(r.Cases) * len(r.Arms), Done: x.sum.Done}}
	for _, a := range x.sum.Arms {
		h.Progress.Failed += a.Failed
	}
	return h
}

// unfired is the evals that graded c's original and gave res no grade.
func unfired(c *Case, res Replay) []string {
	out := []string{}
	if c == nil {
		return out
	}
	for _, g := range c.Grades {
		if slices.Contains(out, g.Eval) || slices.ContainsFunc(res.Grades, func(x Grade) bool { return x.Eval == g.Eval }) {
			continue
		}
		out = append(out, g.Eval)
	}
	slices.Sort(out)
	return out
}

// runView projects a run, its replays and its cases (and a benchmark's
// bands) into its page.
func runView(run runQuery, replays replaysQuery, cases runCasesQuery, benchmark benchmarkQuery) func(ctx context.Context, app, id string) (RunView, error) {
	return func(ctx context.Context, app, id string) (RunView, error) {
		x, err := run(ctx, app, id)
		if err != nil {
			return RunView{}, err
		}
		rs, err := replays(ctx, id)
		if err != nil {
			return RunView{}, err
		}
		cs, err := cases(ctx, app, x.run)
		if err != nil {
			return RunView{}, err
		}
		var bands *Bands
		if name := x.run.Benchmark(); name != "" {
			b, err := benchmark(ctx, app, name)
			switch {
			case err == nil:
				bands = &b.Bands
			case !domain.HasCode(err, CodeBenchmarkNotFound):
				return RunView{}, err
			}
		}
		return projectRun(x, rs, casesByID(cs), bands), nil
	}
}

func projectRun(x summarized, rs []Replay, cs map[string]*Case, bands *Bands) RunView {
	r := x.run
	v := RunView{Head: headOf(x), Cases: r.Cases, Arms: r.Arms, Cells: []RunCell{}, Footer: RunFooter{Owner: r.Owner.Kind, Arms: []FooterArm{}, Ranked: x.sum.Ranked, Bands: bands}}
	at := map[string]Replay{}
	for _, res := range rs {
		at[res.Case+"/"+res.Arm] = res
	}
	for _, c := range r.Cases {
		for _, a := range r.Arms {
			res, ok := at[c+"/"+a.Name]
			cell := RunCell{Case: c, Arm: a.Name, State: "planned", Grades: []GradeBrief{}, Unfired: []string{}}
			if ok {
				cell.State, cell.Failed, cell.Until, cell.EndReason = res.State, res.Failed, res.Until, res.EndReason
				cell.CostMicros = res.Meter.Get(domain.CounterCostMicros)
				for _, g := range res.Grades {
					cell.Grades = append(cell.Grades, GradeBrief{Eval: g.Eval, Value: g.Value, From: g.Slice.From, Error: g.Error})
					cell.CostMicros += g.CostMicros
				}
				if res.State == ReplayDone {
					cell.Unfired = unfired(cs[c], res)
				}
			}
			v.Cells = append(v.Cells, cell)
		}
	}
	for _, a := range x.sum.Arms {
		f := FooterArm{Arm: a.Arm, Candidate: a.Candidate, Revision: a.Revision, Baseline: a.Baseline, CostMicros: a.CostMicros, Objective: a.Objective, Rank: a.Rank, BelowFloor: a.BelowFloor}
		if a.Score != nil {
			f.Score = &MeanN{Mean: *a.Score, N: a.Graded}
			if bands != nil {
				f.Band = bands.Of(*a.Score)
			}
		}
		v.Footer.Arms = append(v.Footer.Arms, f)
	}
	return v
}

// CellPage is one cell of a run: the run's head, the case, the arm and the
// baseline arm; the arm's replay record; the transcripts (the arm's
// replay, the baseline's, and the case's original when it came from a
// session: each its steps while its session stands, and the text its row
// kept, which outlives the session, a replay being purged unless kept;
// nil when neither is there);
// the first divergence (the first step at which the arm's replay and the
// baseline's differ); the grades with each check's expected and seen; and
// the step-by-step diff of the committed slots.
type CellPage struct {
	Head            RunViewHead `json:"head"`
	Case            CaseRow     `json:"case"`
	Arm             Arm         `json:"arm"`
	Baseline        string      `json:"baseline"`
	Replay          Replay      `json:"replay"`
	Transcripts     Transcripts `json:"transcripts"`
	FirstDivergence *int        `json:"first_divergence,omitempty"`
	Compare         *Comparison `json:"compare,omitempty"`
	Grades          []CellGrade `json:"grades"`
	Diff            []StepDiff  `json:"diff"`
}

// Transcripts are a cell's three readings.
type Transcripts struct {
	Arm      *Transcript `json:"arm"`
	Baseline *Transcript `json:"baseline"`
	Original *Transcript `json:"original"`
}

// Transcript is a session's steps past a point (Session "" once a purged
// replay's row no longer names it), each a step's committed
// slots as lines, read from the session while it stands; and Text, the
// transcript its row kept (Replay.Transcript, Case.Transcript: the window
// as a judge reads it, at most MaxKeptTranscript bytes). Gone says the
// session is no longer there to read: Steps is empty, Text is all there is.
type Transcript struct {
	Session string     `json:"session"`
	Point   int64      `json:"point"`
	Steps   []StepView `json:"steps"`
	Text    string     `json:"text,omitempty"`
	Gone    bool       `json:"gone,omitempty"`
}

// StepView is one committed step: its actor, its step and position, the
// four slots (consumed, recorded, sent, the state's hash), the line for a
// person, what answered its calls, what it cost.
type StepView struct {
	Actor       string   `json:"actor"`
	Step        int      `json:"step"`
	Pos         int64    `json:"pos"`
	Consumed    []string `json:"consumed"`
	Recorded    []string `json:"recorded"`
	Sent        []string `json:"sent"`
	State       string   `json:"state,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	Intercepted []string `json:"intercepted,omitempty"`
	CostMicros  int64    `json:"cost_micros"`
}

// CellGrade is a grade as the cell shows it: its eval and version, its
// value, its measures, each check's verdict (CheckRow), the judge's
// scores and reasoning, its cost.
type CellGrade struct {
	Eval       string             `json:"eval"`
	Version    int                `json:"version"`
	Value      *float64           `json:"value"`
	From       int64              `json:"from"`
	To         int64              `json:"to"`
	Measures   map[string]float64 `json:"measures,omitempty"`
	Checks     []CheckRow         `json:"checks"`
	Judge      *JudgeGrade        `json:"judge,omitempty"`
	Error      string             `json:"error,omitempty"`
	CostMicros int64              `json:"cost_micros"`
}

// CheckRow is one check's verdict: its name, what it expected, its slot,
// its status, what it saw, why and where. A check that could not be judged
// (na) saw nothing: Seen is then empty and Reason says why.
type CheckRow struct {
	Name     string       `json:"name"`
	Expected string       `json:"expected"`
	Slot     string       `json:"slot"`
	Status   check.Status `json:"status"`
	Seen     string       `json:"seen"`
	Reason   string       `json:"reason"`
	Step     int          `json:"step,omitempty"`
	Pos      int64        `json:"pos,omitempty"`
}

// StepDiff is one row of the step-by-step diff: the index, the arm's step
// and the baseline's (nil past either's end), and the slots that differ.
type StepDiff struct {
	Index    int       `json:"index"`
	Arm      *StepView `json:"arm"`
	Baseline *StepView `json:"baseline"`
	Differ   []string  `json:"differ"`
}

// cellView projects a run, its replays, the case and the sessions' readings
// into one cell.
func cellView(run runQuery, replays replaysQuery, cases runCasesQuery, evals evalsQuery, reading readingQuery) func(ctx context.Context, app, id, caseID, arm string) (CellPage, error) {
	return func(ctx context.Context, app, id, caseID, arm string) (CellPage, error) {
		x, err := run(ctx, app, id)
		if err != nil {
			return CellPage{}, err
		}
		a, ok := x.run.ArmOf(arm)
		if !ok || !slices.Contains(x.run.Cases, caseID) {
			return CellPage{}, ReplayNotFound(id, caseID, arm)
		}
		rs, err := replays(ctx, id)
		if err != nil {
			return CellPage{}, err
		}
		var res, base *Replay
		for i := range rs {
			switch {
			case rs[i].Case == caseID && rs[i].Arm == arm:
				res = &rs[i]
			case rs[i].Case == caseID && rs[i].Arm == x.run.Baseline():
				base = &rs[i]
			}
		}
		if res == nil {
			return CellPage{}, ReplayNotFound(id, caseID, arm)
		}
		cs, err := cases(ctx, app, x.run)
		if err != nil {
			return CellPage{}, err
		}
		es, err := evals(ctx, app)
		if err != nil {
			return CellPage{}, err
		}
		page := CellPage{Head: headOf(x), Arm: a, Baseline: x.run.Baseline(), Replay: *res, Grades: []CellGrade{}, Diff: []StepDiff{}}
		byID := casesByID(cs)
		if c := byID[caseID]; c != nil {
			number := 0 // a probe's inline case is no owner's: unnumbered, as a replay's case_number has it
			if x.run.Probe == nil {
				number = caseNumbers(cs)[caseID]
			}
			page.Case = caseRow(*c, number, thresholds(es))
		} else {
			page.Case = CaseRow{ID: caseID, Grades: []CaseGrade{}}
		}
		read := func(session string, point int64, kept string) (*Transcript, error) {
			gone := func() (*Transcript, error) {
				if kept == "" {
					return nil, nil
				}
				return &Transcript{Session: session, Point: point, Steps: []StepView{}, Text: kept, Gone: true}, nil
			}
			if session == "" { // a purged replay's row names none
				return gone()
			}
			rd, err := reading(ctx, session)
			if domain.HasCode(err, "not_found") {
				return gone()
			}
			if err != nil {
				return nil, err
			}
			t := transcriptOf(session, point, check.SideOf(rd.Snapshot, point))
			t.Text = kept
			return t, nil
		}
		if page.Transcripts.Arm, err = read(res.Session, res.Point, res.Transcript); err != nil {
			return CellPage{}, err
		}
		if base != nil && base != res {
			if page.Transcripts.Baseline, err = read(base.Session, base.Point, base.Transcript); err != nil {
				return CellPage{}, err
			}
		}
		if c := byID[caseID]; c != nil && c.Origin.Session != "" {
			if page.Transcripts.Original, err = read(c.Origin.Session, c.Origin.At, c.Transcript); err != nil {
				return CellPage{}, err
			}
		}
		if len(res.Compare) > 0 {
			var cmp Comparison
			if jsonUnmarshal(res.Compare, &cmp) == nil {
				page.Compare = &cmp
				if cmp.FirstDifference >= 0 {
					f := cmp.FirstDifference
					page.FirstDivergence = &f
				}
			}
		}
		if page.Transcripts.Arm != nil && page.Transcripts.Baseline != nil && !page.Transcripts.Arm.Gone && !page.Transcripts.Baseline.Gone {
			page.Diff = diffSteps(page.Transcripts.Arm.Steps, page.Transcripts.Baseline.Steps)
			if page.FirstDivergence == nil {
				for _, d := range page.Diff {
					if len(d.Differ) > 0 {
						i := d.Index
						page.FirstDivergence = &i
						break
					}
				}
			}
		}
		for _, g := range res.Grades {
			cg := CellGrade{Eval: g.Eval, Version: g.Version, Value: g.Value, From: g.Slice.From, To: g.Slice.To, Measures: g.Measures, Checks: []CheckRow{}, Judge: g.Judge, Error: g.Error, CostMicros: g.CostMicros}
			for _, v := range g.Checks {
				cg.Checks = append(cg.Checks, CheckRow{Name: v.Name, Expected: v.Expected, Slot: v.Slot, Status: v.Status, Seen: v.Seen, Reason: v.Reason, Step: v.Step, Pos: v.Pos})
			}
			page.Grades = append(page.Grades, cg)
		}
		return page, nil
	}
}

func transcriptOf(session string, point int64, side check.Side) *Transcript {
	names := map[string]string{}
	for _, a := range side.Actors {
		names[a.ID] = a.Name
	}
	t := &Transcript{Session: session, Point: point, Steps: []StepView{}}
	for _, s := range side.Steps {
		t.Steps = append(t.Steps, StepView{Actor: names[s.AgentID], Step: s.Step, Pos: s.Pos, Consumed: s.ConsumedLines(), Recorded: s.RecordedLines(),
			Sent: s.SentLines(), State: s.State, Summary: s.Summary, Intercepted: s.Intercepted, CostMicros: s.Meter.Get(domain.CounterCostMicros)})
	}
	return t
}

// diffSteps aligns two transcripts step by step and names the slots each
// row differs in (consumed, recorded, sent, state, missing).
func diffSteps(arm, base []StepView) []StepDiff {
	out := []StepDiff{}
	for i := 0; i < max(len(arm), len(base)); i++ {
		d := StepDiff{Index: i, Differ: []string{}}
		if i < len(arm) {
			d.Arm = &arm[i]
		}
		if i < len(base) {
			d.Baseline = &base[i]
		}
		switch {
		case d.Arm == nil || d.Baseline == nil:
			d.Differ = append(d.Differ, "missing")
		default:
			if !slices.Equal(d.Arm.Consumed, d.Baseline.Consumed) {
				d.Differ = append(d.Differ, "consumed")
			}
			if !slices.Equal(d.Arm.Recorded, d.Baseline.Recorded) {
				d.Differ = append(d.Differ, "recorded")
			}
			if !slices.Equal(d.Arm.Sent, d.Baseline.Sent) {
				d.Differ = append(d.Differ, "sent")
			}
			if d.Arm.State != d.Baseline.State {
				d.Differ = append(d.Differ, "state")
			}
		}
		out = append(out, d)
	}
	return out
}

// ProbeRow is a probe as the probes page lists it: who made it and when,
// the session and step it forked at, the revision and the change's keys
// (minified) and overlay, its status, what it cost, and what was kept of
// it (the cases kept from its point, each with its owner).
type ProbeRow struct {
	ID         string         `json:"id"`
	CreatedAt  time.Time      `json:"created_at"`
	CreatedBy  string         `json:"created_by,omitempty"`
	Session    string         `json:"session"`
	At         int64          `json:"at"`
	Revision   int            `json:"revision"`
	Keys       []string       `json:"keys"`
	Overlay    domain.Overlay `json:"overlay,omitempty"`
	Base       bool           `json:"base,omitempty"`
	Status     RunStatus      `json:"status"`
	CostMicros int64          `json:"cost_micros"`
	Kept       []KeptCase     `json:"kept"`
}

// KeptCase is a case kept from a probe and its owner.
type KeptCase struct {
	Case       string `json:"case"`
	Experiment string `json:"experiment,omitempty"`
	Benchmark  string `json:"benchmark,omitempty"`
}

// probesView projects the probes' runs and the cases kept from them into
// the probes page, newest first.
func probesView(runs runsQuery, cases casesQuery) func(ctx context.Context, app string, p Paging) (Page[ProbeRow], error) {
	return func(ctx context.Context, app string, p Paging) (Page[ProbeRow], error) {
		rs, err := runs(ctx, app, RunOwner{Kind: OwnerProbe})
		if err != nil {
			return Page[ProbeRow]{}, err
		}
		cs, err := cases(ctx, app, CaseFilter{})
		if err != nil {
			return Page[ProbeRow]{}, err
		}
		kept := map[string][]KeptCase{}
		for _, c := range cs {
			if c.Source != nil && c.Source.Probe != "" {
				kept[c.Source.Probe] = append(kept[c.Source.Probe], KeptCase{Case: c.ID, Experiment: c.Experiment, Benchmark: c.Benchmark})
			}
		}
		rows := []ProbeRow{}
		for i := len(rs) - 1; i >= 0; i-- {
			x := rs[i]
			a, _ := x.run.ArmOf(ProbeArm)
			row := ProbeRow{ID: x.run.ID, CreatedAt: x.run.CreatedAt, CreatedBy: x.run.CreatedBy, Revision: a.Revision, Keys: sortedKeys(a.Overlay), Overlay: a.Overlay,
				Base: len(x.run.Arms) > 1, Status: x.run.Status, CostMicros: costOf(x.sum), Kept: kept[x.run.ID]}
			if x.run.Probe != nil {
				row.Session, row.At = x.run.Probe.Case.Origin.Session, x.run.Probe.Case.Origin.At
			}
			if row.Kept == nil {
				row.Kept = []KeptCase{}
			}
			rows = append(rows, row)
		}
		return page(rows, func(r ProbeRow) string { return r.ID }, p.Limit, p.After)
	}
}
