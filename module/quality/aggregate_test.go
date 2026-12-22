package quality_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/module/quality"
)

func grade(rev int, arm string, at time.Time, v *float64, measures map[string]float64, cost int64) quality.Grade {
	return quality.Grade{Revision: rev, Arm: arm, MatchedAt: at, Value: v, Measures: measures, CostMicros: cost}
}

func val(v float64) *float64 { return &v }

// Every aggregate is a mean and a count (docs/2026-11-08-design-eval-v2.md §4), over
// the grades grouped by revision (and a window of time), or by arm: a
// grade with no value is counted apart, never as a zero; the measures are
// aggregated the same way, each over the grades that carry it; the cost is
// summed.
func TestGradesAddUpToAMeanAndACount(t *testing.T) {
	day := time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)
	gs := []quality.Grade{
		grade(3, "", day.Add(2*time.Hour), val(1), map[string]float64{"tone": 0.5}, 10),
		grade(3, "", day.Add(30*time.Hour), val(0), map[string]float64{"tone": 1}, 10),
		grade(3, "", day.Add(31*time.Hour), nil, nil, 5),
		grade(4, "", day.Add(3*time.Hour), val(0.5), nil, 0),
		grade(4, "v2", day.Add(4*time.Hour), val(0.25), map[string]float64{"tone": 0}, 1),
	}
	byRevision := quality.Aggregate(gs, quality.ByRevision, 0)
	assert.Equal(t, []quality.GradeAggregate{
		{Revision: 3, Count: 2, Mean: 0.5, Ungraded: 1, CostMicros: 25, Measures: map[string]quality.Measure{"tone": {Count: 2, Mean: 0.75}}},
		{Revision: 4, Count: 2, Mean: 0.375, CostMicros: 1, Measures: map[string]quality.Measure{"tone": {Count: 1, Mean: 0}}},
	}, byRevision)

	daily := quality.Aggregate(gs, quality.ByRevision, 24*time.Hour)
	next := day.Add(24 * time.Hour)
	assert.Equal(t, []quality.GradeAggregate{
		{Revision: 3, Bucket: &day, Count: 1, Mean: 1, CostMicros: 10, Measures: map[string]quality.Measure{"tone": {Count: 1, Mean: 0.5}}},
		{Revision: 3, Bucket: &next, Count: 1, Mean: 0, Ungraded: 1, CostMicros: 15, Measures: map[string]quality.Measure{"tone": {Count: 1, Mean: 1}}},
		{Revision: 4, Bucket: &day, Count: 2, Mean: 0.375, CostMicros: 1, Measures: map[string]quality.Measure{"tone": {Count: 1, Mean: 0}}},
	}, daily, "a window of time: the day each moment ended in")

	byArm := quality.Aggregate(gs, quality.ByArm, 0)
	assert.Equal(t, []quality.GradeAggregate{
		{Count: 3, Mean: 0.5, Ungraded: 1, CostMicros: 25, Measures: map[string]quality.Measure{"tone": {Count: 2, Mean: 0.75}}},
		{Arm: "v2", Count: 1, Mean: 0.25, CostMicros: 1, Measures: map[string]quality.Measure{"tone": {Count: 1, Mean: 0}}},
	}, byArm, "no arm (live sessions) is one group")

	assert.Empty(t, quality.Aggregate(nil, quality.ByRevision, 0))
}

// By source, the grades group by the component that took them: the grade
// route, each kind of run, a probe; a run's grades of one kind are one
// group whatever the run.
func TestGradesAddUpBySource(t *testing.T) {
	at := time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)
	with := func(src quality.GradeSource, v float64, cost int64) quality.Grade {
		g := grade(3, "", at, val(v), nil, cost)
		g.Source = src
		return g
	}
	gs := []quality.Grade{
		with(quality.GradeSource{Kind: quality.SourceOnDemand}, 1, 0),
		with(quality.GradeSource{Kind: quality.SourceRun, Run: "r1", RunKind: quality.RunExperiment}, 0.5, 10),
		with(quality.GradeSource{Kind: quality.SourceRun, Run: "r2", RunKind: quality.RunExperiment}, 1, 20),
		with(quality.GradeSource{Kind: quality.SourceRun, Run: "r3", RunKind: quality.RunHoldout}, 0, 5),
		with(quality.GradeSource{Kind: quality.SourceProbe, Probe: "p1"}, 1, 1),
	}
	assert.Equal(t, []quality.GradeAggregate{
		{Source: "on_demand", Count: 1, Mean: 1},
		{Source: "probe", Count: 1, Mean: 1, CostMicros: 1},
		{Source: "run:experiment", Count: 2, Mean: 0.75, CostMicros: 30},
		{Source: "run:holdout", Count: 1, Mean: 0, CostMicros: 5},
	}, quality.Aggregate(gs, quality.BySource, 0))
}
