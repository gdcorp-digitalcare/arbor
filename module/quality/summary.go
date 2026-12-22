package quality

import (
	"encoding/json"
	"math"
	"slices"

	"github.com/loaapp/arbor/domain"
)

// Summary is a run's summary (Run.Summary), written as its cells come in
// (docs/2026-11-08-design-eval-v2.md §3 "Run"): the cells and how many are done; per
// arm its cells, what they cost, and per eval the mean and the count of
// its grades (wave 1's Aggregate, by arm) with "fired on N of M" for an
// eval that fired on the cases' originals; the arms ranked by the run's
// objective when it has one; per cell its grades; and what the run was
// measured with (the eval versions, the resolutions).
type Summary struct {
	Cells   int             `json:"cells"`
	Done    int             `json:"done"`
	Arms    []ArmSummary    `json:"arms"`
	Replays []ReplaySummary `json:"replays"`
	// Ranked is the arms' names by rank, best first (ties in the run's
	// order), when the run has an objective.
	Ranked []string `json:"ranked,omitempty"`
	// Evals is the version of every eval the run was graded by.
	Evals map[string]int `json:"evals,omitempty"`
	// Resolutions is the run's resolution at its start (Run.Resolutions).
	Resolutions map[string]json.RawMessage `json:"resolutions,omitempty"`
}

// ArmSummary is one arm's totals over its cells: its revision and
// candidate, its cells, done and failed, what its replays, its simulated
// users and its judges cost (UserMicros, JudgeMicros their parts), the
// least and the most one replay cost, its steps, its score (the mean of
// every grade with a value over its cells, every case and every eval that
// fired: a benchmark's one scalar per revision; nil when none has one) of
// Graded grades, and per eval its grades' aggregate. Under an objective,
// Objective is its value, Rank its place (1 the best; a tie shares one)
// and BelowFloor says it is under an eval's floor (ranked after every arm
// that is not).
type ArmSummary struct {
	Arm         string        `json:"arm"`
	Candidate   string        `json:"candidate,omitempty"`
	Revision    int           `json:"revision"`
	Baseline    bool          `json:"baseline,omitempty"`
	Cells       int           `json:"cells"`
	Done        int           `json:"done"`
	Failed      int           `json:"failed"`
	CostMicros  int64         `json:"cost_micros"`
	CostSpread  *CostSpread   `json:"cost_spread,omitempty"`
	JudgeMicros int64         `json:"judge_micros,omitempty"`
	UserMicros  int64         `json:"user_micros,omitempty"`
	Steps       int64         `json:"steps"`
	Score       *float64      `json:"score,omitempty"`
	Graded      int           `json:"graded,omitempty"`
	Evals       []EvalSummary `json:"evals"`
	Objective   *float64      `json:"objective,omitempty"`
	Rank        int           `json:"rank,omitempty"`
	BelowFloor  bool          `json:"below_floor,omitempty"`
}

// EvalSummary is one eval's grades under one arm: its version, the mean
// and count of the grades with a value, the ones taken with none
// (Ungraded), what judging them cost, each measure's mean and count, and
// Fired: of the cases whose original the eval graded (Of), on how many it
// fired under the arm (N); nil when it graded no original. Unfired is
// "didn't fire": the cases whose original (the case's slice) the eval
// matched and whose replay under the arm it did not (Of less N).
type EvalSummary struct {
	Eval       string             `json:"eval"`
	Version    int                `json:"version,omitempty"`
	Count      int                `json:"count"`
	Mean       float64            `json:"mean"`
	Ungraded   int                `json:"ungraded,omitempty"`
	CostMicros int64              `json:"cost_micros"`
	Measures   map[string]Measure `json:"measures,omitempty"`
	Fired      *Fired             `json:"fired,omitempty"`
	Unfired    int                `json:"unfired"`
}

// MeanN is a mean with its count (docs/2026-11-08-design-console-views.md §1: a view never
// gives a mean alone).
type MeanN struct {
	Mean float64 `json:"mean"`
	N    int     `json:"n"`
}

// Fired is "fired on N of M": an eval that fired on M cases' originals
// fired on N of their replays under an arm.
type Fired struct {
	N  int `json:"n"`
	Of int `json:"of"`
}

// ReplaySummary is one cell that came in: its grades in brief, how its
// until ended and why, whether it failed, its compare.
type ReplaySummary struct {
	Case      string       `json:"case"`
	Arm       string       `json:"arm"`
	Grades    []GradeBrief `json:"grades"`
	Compare   *Comparison  `json:"compare,omitempty"`
	Until     string       `json:"until,omitempty"`
	EndReason string       `json:"end_reason,omitempty"`
	Failed    bool         `json:"failed,omitempty"`
}

// GradeBrief is a grade as a cell's summary lists it: its eval, its value
// (nil: none taken), its slice's start and why it has no value.
type GradeBrief struct {
	Eval  string   `json:"eval"`
	Value *float64 `json:"value"`
	From  int64    `json:"from"`
	Error string   `json:"error,omitempty"`
}

// OK says no cell failed to run.
func (s Summary) OK() bool {
	for _, a := range s.Arms {
		if a.Failed > 0 {
			return false
		}
	}
	return true
}

func (m *Module) summaryOf(st *runState) json.RawMessage {
	st.mu.Lock()
	replays := make([]Replay, 0, len(st.replays))
	for _, res := range st.replays {
		replays = append(replays, res)
	}
	st.mu.Unlock()
	return mustJSON(Summarize(st.run, st.cases, replays))
}

// Summarize is a run's summary from its replays (cases names the run's
// cases, for what their originals were graded by).
func Summarize(r Run, cases map[string]*Case, replays []Replay) Summary {
	s := Summary{Cells: len(r.Cases) * len(r.Arms), Arms: []ArmSummary{}, Replays: []ReplaySummary{}, Evals: r.Evals, Resolutions: r.Resolutions}
	at := map[string]int{}
	for i, a := range r.Arms {
		s.Arms = append(s.Arms, ArmSummary{Arm: a.Name, Candidate: a.Candidate, Revision: a.Revision, Baseline: i == 0, Cells: len(r.Cases), Evals: []EvalSummary{}})
		at[a.Name] = i
	}
	slices.SortFunc(replays, func(a, b Replay) int {
		if a.Case != b.Case {
			return slices.Index(r.Cases, a.Case) - slices.Index(r.Cases, b.Case)
		}
		return at[a.Arm] - at[b.Arm]
	})
	grades := make([]map[string][]Grade, len(s.Arms)) // per arm, by eval
	fired := make([]map[string]map[string]bool, len(s.Arms))
	scores := make([]float64, len(s.Arms))
	for i := range grades {
		grades[i], fired[i] = map[string][]Grade{}, map[string]map[string]bool{}
	}
	for _, res := range replays {
		i, ok := at[res.Arm]
		if !ok || res.State != ReplayDone {
			continue
		}
		s.Done++
		as := &s.Arms[i]
		as.Done++
		cell := ReplaySummary{Case: res.Case, Arm: res.Arm, Grades: []GradeBrief{}, Until: res.Until, EndReason: res.EndReason, Failed: res.Failed}
		if res.Failed {
			as.Failed++
		}
		if len(res.Compare) > 0 {
			var c Comparison
			if json.Unmarshal(res.Compare, &c) == nil {
				cell.Compare = &c
			}
		}
		as.CostMicros += res.Meter.Get(domain.CounterCostMicros)
		as.Steps += res.Meter.Get(domain.CounterSteps)
		runs := []Repeat{{Grades: res.Grades, Simulated: res.Simulated, Meter: res.Meter, Failed: res.Failed}}
		if len(res.Repeats) > 0 {
			runs = res.Repeats
		}
		for _, t := range runs {
			if t.Simulated != nil {
				as.CostMicros += t.Simulated.CostMicros
				as.UserMicros += t.Simulated.CostMicros
			}
			if !t.Failed || len(t.Meter) > 0 {
				as.CostSpread = spread(as.CostSpread, t.Meter.Get(domain.CounterCostMicros))
			}
		}
		for _, g := range res.Grades {
			if g.Value != nil {
				scores[i] += *g.Value
				as.Graded++
			}
			grades[i][g.Eval] = append(grades[i][g.Eval], g)
			as.CostMicros += g.CostMicros
			as.JudgeMicros += g.CostMicros
			if fired[i][g.Eval] == nil {
				fired[i][g.Eval] = map[string]bool{}
			}
			fired[i][g.Eval][res.Case] = true
			cell.Grades = append(cell.Grades, GradeBrief{Eval: g.Eval, Value: g.Value, From: g.Slice.From, Error: g.Error})
		}
		s.Replays = append(s.Replays, cell)
	}
	// the evals that fired on the originals, by case
	originals := map[string][]string{}
	for _, id := range r.Cases {
		if c := cases[id]; c != nil {
			for _, g := range c.Grades {
				if !slices.Contains(originals[g.Eval], id) {
					originals[g.Eval] = append(originals[g.Eval], id)
				}
			}
		}
	}
	for i := range s.Arms {
		if n := s.Arms[i].Graded; n > 0 {
			v := round4(scores[i] / float64(n))
			s.Arms[i].Score = &v
		}
		names := sortedKeys(grades[i])
		for _, e := range sortedKeys(originals) {
			if !slices.Contains(names, e) {
				names = append(names, e)
			}
		}
		slices.Sort(names)
		for _, name := range names {
			es := EvalSummary{Eval: name, Version: r.Evals[name]}
			if agg := Aggregate(grades[i][name], ByArm, 0); len(agg) > 0 {
				a := agg[0]
				es.Count, es.Mean, es.Ungraded, es.CostMicros, es.Measures = a.Count, a.Mean, a.Ungraded, a.CostMicros, a.Measures
			}
			if of := originals[name]; len(of) > 0 {
				f := &Fired{Of: len(of)}
				for _, id := range of {
					if fired[i][name][id] {
						f.N++
					}
				}
				es.Fired, es.Unfired = f, f.Of-f.N
			}
			s.Arms[i].Evals = append(s.Arms[i].Evals, es)
		}
	}
	if r.Objective != nil {
		s.Ranked = rank(*r.Objective, s.Arms)
	}
	return s
}

// spread is s widened to take cost in.
func spread(s *CostSpread, cost int64) *CostSpread {
	if s == nil {
		return &CostSpread{Min: cost, Max: cost}
	}
	return &CostSpread{Min: min(s.Min, cost), Max: max(s.Max, cost)}
}

func round4(f float64) float64 { return math.Round(f*10000) / 10000 }

// rank writes each arm's objective and floor under o and answers the
// arms' names best first: those under no floor before those under one,
// then by the objective, highest first; a tie shares a rank and keeps the
// run's order. The objective is the weighed sum of the arm's means on the
// objective's evals (an eval it has no grade of counts 0), less the cost
// weight times its cost over the costliest arm's; an objective of no
// evals weighs every eval graded in the run alike.
func rank(o Objective, as []ArmSummary) []string {
	terms := o.Evals
	if len(terms) == 0 {
		seen := map[string]bool{}
		for _, a := range as {
			for _, e := range a.Evals {
				if !seen[e.Eval] && e.Count > 0 {
					seen[e.Eval] = true
					terms = append(terms, ObjectiveTerm{Eval: e.Eval, Weight: 1})
				}
			}
		}
		slices.SortFunc(terms, func(a, b ObjectiveTerm) int {
			switch {
			case a.Eval < b.Eval:
				return -1
			case a.Eval > b.Eval:
				return 1
			}
			return 0
		})
	}
	var costliest int64
	for _, a := range as {
		costliest = max(costliest, a.CostMicros)
	}
	for i := range as {
		a := &as[i]
		means := map[string]EvalSummary{}
		for _, e := range a.Evals {
			means[e.Eval] = e
		}
		v := 0.0
		for _, t := range terms {
			e := means[t.Eval]
			v += t.Weight * e.Mean
			if t.Floor != nil && (e.Count == 0 || e.Mean < *t.Floor) {
				a.BelowFloor = true
			}
		}
		if costliest > 0 {
			v -= o.CostWeight * float64(a.CostMicros) / float64(costliest)
		}
		obj := round4(v)
		a.Objective = &obj
	}
	order := make([]int, len(as))
	for i := range order {
		order[i] = i
	}
	better := func(a, b ArmSummary) int {
		switch {
		case a.BelowFloor != b.BelowFloor:
			if a.BelowFloor {
				return 1
			}
			return -1
		case *a.Objective > *b.Objective:
			return -1
		case *a.Objective < *b.Objective:
			return 1
		}
		return 0
	}
	slices.SortStableFunc(order, func(a, b int) int { return better(as[a], as[b]) })
	names := make([]string, len(order))
	for k, i := range order {
		names[k] = as[i].Arm
		as[i].Rank = k + 1
		if k > 0 && better(as[order[k-1]], as[i]) == 0 {
			as[i].Rank = as[order[k-1]].Rank
		}
	}
	return names
}
