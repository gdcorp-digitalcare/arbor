package quality

import (
	"maps"
	"slices"
	"time"
)

// The experiment's views' shapes (the console's asks of 2026-11-08, items
// 6, 8 and 11): the summary of one experiment (GET view/experiments/{id})
// and the row of the listing (GET view/experiments), each one call, each
// projected from the experiment, its cases and its runs' summaries
// (view.go); nothing here is stored.

// ExperimentReport is one experiment read whole: the experiment; the
// latest done tuning run's grid (Latest); the holdout runs' grids, apart
// (Holdout, empty until a holdout ran); every run with the eval versions
// it was graded by, flagged when they differ from the latest run's; the
// lineage (per deciding eval, per tuning run, the best candidate's mean);
// per candidate the runs that included it and its best delta; and the
// gather's new matches since its last run (wave 3's: 0 until then).
type ExperimentReport struct {
	Experiment   Experiment      `json:"experiment"`
	Latest       *ReportRun      `json:"latest,omitempty"`
	Holdout      []ReportRun     `json:"holdout"`
	Runs         []RunRulers     `json:"runs"`
	RulersDiffer bool            `json:"rulers_differ,omitempty"`
	Lineage      []LineagePoint  `json:"lineage"`
	Candidates   []CandidateView `json:"candidates"`
	NewMatches   int             `json:"new_matches"`
}

// ReportRun is one run's grid: per deciding eval × arm the mean, the count,
// the delta against the base (none for the base itself, or where either
// has no grade) and the measures; per arm what it cost and where it
// ranked.
type ReportRun struct {
	Run   string         `json:"run"`
	At    *time.Time     `json:"at,omitempty"`
	Evals map[string]int `json:"evals,omitempty"`
	Grid  []GridCell     `json:"grid"`
	Arms  []ArmCost      `json:"arms"`
}

// GridCell is one eval under one arm: its grade ({mean, n}), its delta
// against the baseline arm, its measures, and "didn't fire" (Unfired, the
// cases whose original it matched and whose replay under the arm it did
// not; Fired the same as N of M).
type GridCell struct {
	Eval     string             `json:"eval"`
	Arm      string             `json:"arm"`
	Grade    MeanN              `json:"grade"`
	Delta    *float64           `json:"delta,omitempty"`
	Measures map[string]Measure `json:"measures,omitempty"`
	Fired    *Fired             `json:"fired,omitempty"`
	Unfired  int                `json:"unfired"`
}

// ArmCost is one arm's cost and rank in a run.
type ArmCost struct {
	Arm        string   `json:"arm"`
	Candidate  string   `json:"candidate,omitempty"`
	CostMicros int64    `json:"cost_micros"`
	Objective  *float64 `json:"objective,omitempty"`
	Rank       int      `json:"rank,omitempty"`
}

// RunRulers is a run of the experiment (the run history): its status,
// when, what it cost, and the eval versions it was graded by; Differs says
// they are not the latest run's.
type RunRulers struct {
	Run        string         `json:"run"`
	Holdout    bool           `json:"holdout,omitempty"`
	Status     RunStatus      `json:"status"`
	CreatedAt  time.Time      `json:"created_at"`
	CreatedBy  string         `json:"created_by,omitempty"`
	CostMicros int64          `json:"cost_micros"`
	Evals      map[string]int `json:"evals,omitempty"`
	Differs    bool           `json:"differs,omitempty"`
}

// LineagePoint is, for one deciding eval and one tuning run, the best
// candidate's grade (and the base's beside it).
type LineagePoint struct {
	Eval      string `json:"eval"`
	Run       string `json:"run"`
	Candidate string `json:"candidate"`
	Best      MeanN  `json:"best"`
	Base      *MeanN `json:"base,omitempty"`
}

// CandidateView is a candidate with the keys it changes, the runs that
// included it (Candidate.Runs) and its best delta: over the tuning runs that
// included it, the best mean, over the deciding evals, of its mean less the
// base's.
type CandidateView struct {
	Candidate
	Keys      []string `json:"keys"`
	BestDelta *float64 `json:"best_delta,omitempty"`
}

// deciding is the evals an experiment decides by: its own, else every eval
// a run's summary graded.
func deciding(e Experiment, sums []Summary) []string {
	if len(e.Evals) > 0 {
		return e.Evals
	}
	seen := map[string]bool{}
	for _, s := range sums {
		for _, a := range s.Arms {
			for _, ev := range a.Evals {
				if ev.Count > 0 {
					seen[ev.Eval] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// evalOf is arm a's summary of eval name.
func evalOf(a ArmSummary, name string) (EvalSummary, bool) {
	for _, e := range a.Evals {
		if e.Eval == name {
			return e, e.Count > 0
		}
	}
	return EvalSummary{Eval: name}, false
}

// grid is a run's grid over the deciding evals.
func grid(r Run, s Summary, evals []string) ReportRun {
	out := ReportRun{Run: r.ID, At: r.DoneAt, Evals: r.Evals, Grid: []GridCell{}, Arms: []ArmCost{}}
	var base *ArmSummary
	for i := range s.Arms {
		if s.Arms[i].Baseline {
			base = &s.Arms[i]
		}
	}
	for _, a := range s.Arms {
		out.Arms = append(out.Arms, ArmCost{Arm: a.Arm, Candidate: a.Candidate, CostMicros: a.CostMicros, Objective: a.Objective, Rank: a.Rank})
		for _, name := range evals {
			e, ok := evalOf(a, name)
			cell := GridCell{Eval: name, Arm: a.Arm, Grade: MeanN{Mean: e.Mean, N: e.Count}, Measures: e.Measures, Fired: e.Fired, Unfired: e.Unfired}
			if base != nil && !a.Baseline && ok {
				if b, bok := evalOf(*base, name); bok {
					d := round4(e.Mean - b.Mean)
					cell.Delta = &d
				}
			}
			out.Grid = append(out.Grid, cell)
		}
	}
	return out
}

// delta is arm's mean delta against the base over the evals both graded,
// in a run's summary (false: none).
func delta(s Summary, arm string, evals []string) (float64, int, int, bool) {
	var base, a *ArmSummary
	for i := range s.Arms {
		switch {
		case s.Arms[i].Baseline:
			base = &s.Arms[i]
		case s.Arms[i].Arm == arm:
			a = &s.Arms[i]
		}
	}
	if base == nil || a == nil {
		return 0, 0, 0, false
	}
	sum, n, better := 0.0, 0, 0
	for _, name := range evals {
		e, ok := evalOf(*a, name)
		b, bok := evalOf(*base, name)
		if !ok || !bok {
			continue
		}
		sum += e.Mean - b.Mean
		n++
		if e.Mean > b.Mean {
			better++
		}
	}
	if n == 0 {
		return 0, 0, 0, false
	}
	return round4(sum / float64(n)), better, n, true
}

// ExperimentRow is one experiment as the listing shows it: its question,
// base, status and time; its current candidate (the newest not dropped:
// its name and the keys it changes) and how many are dropped; how many
// cases it has; the latest done tuning run's verdict on the
// current candidate (better than the base on k of n deciding evals, the
// mean delta); whether its holdout ran (Confirmed); and what all its runs
// cost.
type ExperimentRow struct {
	ID         string           `json:"id"`
	Question   string           `json:"question"`
	Base       int              `json:"base"`
	Status     ExperimentStatus `json:"status"`
	Conclusion *Conclusion      `json:"conclusion,omitempty"`
	CreatedAt  time.Time        `json:"created_at"`
	Current    *CurrentView     `json:"current,omitempty"`
	Dropped    int              `json:"dropped"`
	Cases      int              `json:"cases"`
	Latest     *RowVerdict      `json:"latest,omitempty"`
	Confirmed  bool             `json:"confirmed,omitempty"`
	CostMicros int64            `json:"cost_micros"`
}

// CurrentView is an experiment's current candidate: its name, its status
// and the keys its overlay changes.
type CurrentView struct {
	Name   string          `json:"name"`
	Status CandidateStatus `json:"status"`
	Keys   []string        `json:"keys"`
}

// RowVerdict is a run's word on a candidate: better than the base on
// Better of Of deciding evals, by MeanDelta on average.
type RowVerdict struct {
	Run       string  `json:"run"`
	Candidate string  `json:"candidate"`
	Better    int     `json:"better"`
	Of        int     `json:"of"`
	MeanDelta float64 `json:"mean_delta"`
}
