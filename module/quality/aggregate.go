package quality

import (
	"sort"
	"time"
)

// The groupings of an aggregate (docs/2026-11-08-design-eval-v2.md §4): eval ×
// revision (× a window of time: the matrix cell, the trend line), or eval ×
// arm (a run's summary), or eval × source (the component that graded:
// GradeSource.Group).
const (
	ByRevision = "revision"
	ByArm      = "arm"
	BySource   = "source"
)

// GradeAggregate is one group's mean and count: its revision or its arm,
// the window of time it is in (Bucket, its start; nil when not bucketed),
// the grades with a value (Count) and their mean, the grades taken with no
// value (Ungraded: the judge could not answer), what judging them cost,
// and each measure's mean and count over the grades that carry it.
type GradeAggregate struct {
	Revision   int                `json:"revision,omitempty"`
	Arm        string             `json:"arm,omitempty"`
	Source     string             `json:"source,omitempty"`
	Bucket     *time.Time         `json:"bucket,omitempty"`
	Count      int                `json:"count"`
	Mean       float64            `json:"mean"`
	Ungraded   int                `json:"ungraded,omitempty"`
	CostMicros int64              `json:"cost_micros"`
	Measures   map[string]Measure `json:"measures,omitempty"`
}

// Measure is a measure's mean and count.
type Measure struct {
	Count int     `json:"count"`
	Mean  float64 `json:"mean"`
}

// Aggregate is the grades' means and counts grouped by revision or arm
// or source (by), and, with a bucket, by the window of that length their moment
// ended in (as time.Truncate cuts it in UTC: a day's starts at midnight):
// the groups by revision, arm or source, then by window.
func Aggregate(gs []Grade, by string, bucket time.Duration) []GradeAggregate {
	type gkey struct {
		rev    int
		arm    string
		source string
		bucket int64
	}
	type acc struct {
		agg  GradeAggregate
		sum  float64
		msum map[string]float64
	}
	groups := map[gkey]*acc{}
	var keys []gkey
	for _, g := range gs {
		k := gkey{}
		switch by {
		case ByArm:
			k.arm = g.Arm
		case BySource:
			k.source = g.Source.Group()
		default:
			k.rev = g.Revision
		}
		if bucket > 0 {
			k.bucket = g.MatchedAt.UTC().Truncate(bucket).UnixNano()
		}
		a := groups[k]
		if a == nil {
			a = &acc{agg: GradeAggregate{Revision: k.rev, Arm: k.arm, Source: k.source}, msum: map[string]float64{}}
			if bucket > 0 {
				t := time.Unix(0, k.bucket).UTC()
				a.agg.Bucket = &t
			}
			groups[k] = a
			keys = append(keys, k)
		}
		a.agg.CostMicros += g.CostMicros
		if g.Value == nil {
			a.agg.Ungraded++
		} else {
			a.agg.Count++
			a.sum += *g.Value
		}
		for name, v := range g.Measures {
			if a.agg.Measures == nil {
				a.agg.Measures = map[string]Measure{}
			}
			m := a.agg.Measures[name]
			m.Count++
			a.agg.Measures[name] = m
			a.msum[name] += v
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		switch {
		case a.rev != b.rev:
			return a.rev < b.rev
		case a.arm != b.arm:
			return a.arm < b.arm
		case a.source != b.source:
			return a.source < b.source
		}
		return a.bucket < b.bucket
	})
	out := make([]GradeAggregate, 0, len(keys))
	for _, k := range keys {
		a := groups[k]
		if a.agg.Count > 0 {
			a.agg.Mean = a.sum / float64(a.agg.Count)
		}
		for name, m := range a.agg.Measures {
			m.Mean = a.msum[name] / float64(m.Count)
			a.agg.Measures[name] = m
		}
		out = append(out, a.agg)
	}
	return out
}
