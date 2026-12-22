package storetest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/check"
	"github.com/loaapp/arbor/module/quality/match"
)

// SampleEval is a version of an eval with every field set.
func SampleEval(app, name string, version int, at time.Time) quality.Eval {
	return quality.Eval{App: app, Name: name, Version: version, Note: "triage asks before it refunds",
		Matcher: match.MustParse(`{"when":{"and":[{"actor_ran":{"definition":"triage"}},{"not":{"tool_called":{"name":"escalate"}}}]},"once":true,"window":{"extend":"subtree"},"context":{"turns":3}}`),
		Checks:  []json.RawMessage{json.RawMessage(`{"slot":"recorded","call":"refund"}`)},
		Judge:   &quality.EvalJudge{Agent: "triage-judge", Rubric: "asks first", Score: "accomplished"},
		Rule:    quality.RuleDefault, CreatedAt: at, CreatedBy: "ops"}
}

func value(v float64) *float64 { return &v }

// SampleGrade is a grade of the eval's version with every field set.
func SampleGrade(app, eval string, version int, session string, from int64, matched time.Time) quality.Grade {
	return quality.Grade{App: app, Eval: eval, Version: version, Session: session,
		Slice:  match.Slice{From: from, To: from + 8, Fork: from - 1, Actors: []string{"c", "g"}, Partial: true},
		Checks: []check.Verdict{{Name: "recorded refund", Slot: check.SlotRecorded, Status: check.Pass, Step: 1, Pos: from + 1, Reason: "step 1 of /c"}},
		Judge:  &quality.JudgeGrade{Agent: quality.Grader, App: quality.QualityApp, Session: "j1", Scores: map[string]float64{"accomplished": 0.75, "tone": 0.5}, Reason: "asked first", CostMicros: 30},
		Value:  value(0.75), Measures: map[string]float64{"tone": 0.5}, CostMicros: 30,
		Ingress: "web", Revision: 3, Arm: "c1", Source: quality.GradeSource{Kind: quality.SourceOnDemand}, MatchedAt: matched, At: matched.Add(time.Minute)}
}

// An eval is versioned: each version written once and kept; a read names
// one, or reads the latest; a listing is the latest of each, by name; a
// name is the app's.
func testEvalVersions(t *testing.T, s quality.Store) {
	ctx := context.Background()
	v1 := SampleEval("shop", "asks-first", 1, T0)
	require.NoError(t, s.PutEval(ctx, v1))
	v2 := v1
	v2.Version, v2.Note, v2.Judge, v2.CreatedAt = 2, "and says why", nil, T0.Add(time.Hour)
	require.NoError(t, s.PutEval(ctx, v2))
	require.NoError(t, s.PutEval(ctx, SampleEval("shop", "calm", 1, T0)))
	require.NoError(t, s.PutEval(ctx, SampleEval("desk", "asks-first", 1, T0)))

	got, err := s.GetEval(ctx, "shop", "asks-first", 0)
	require.NoError(t, err)
	assert.Equal(t, v2.UTC(), got, "the latest")
	got, err = s.GetEval(ctx, "shop", "asks-first", 1)
	require.NoError(t, err)
	assert.Equal(t, v1.UTC(), got, "a version as written")

	err = s.PutEval(ctx, v2)
	assert.True(t, domain.HasCode(err, quality.CodeDuplicate), "a version is written once: %v", err)

	list, err := s.ListEvals(ctx, "shop")
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, []string{"asks-first", "calm"}, []string{list[0].Name, list[1].Name}, "by name")
	assert.Equal(t, 2, list[0].Version, "the latest of each")

	for name, c := range map[string]struct {
		app, name string
		version   int
	}{"another app's": {"desk", "calm", 0}, "no such version": {"shop", "asks-first", 3}, "no such name": {"shop", "x", 0}} {
		_, err := s.GetEval(ctx, c.app, c.name, c.version)
		assert.True(t, domain.HasCode(err, quality.CodeEvalNotFound), "%s: %v", name, err)
	}
	empty, err := s.ListEvals(ctx, "none")
	require.NoError(t, err)
	assert.Empty(t, empty)
}

// A grade is keyed by its eval, version, session and slice's start: a
// regrade replaces it; a grade of a version that does not exist is
// refused.
func testGradeUpsert(t *testing.T, s quality.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutEval(ctx, SampleEval("shop", "asks-first", 1, T0)))
	g := SampleGrade("shop", "asks-first", 1, "s1", 5, T0)
	require.NoError(t, s.PutGrade(ctx, g))
	got, err := s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, g.UTC(), got[0], "every field round-trips")

	again := g
	again.Value, again.Judge, again.Measures, again.Slice.To, again.Slice.Partial = value(0), nil, nil, 20, false
	require.NoError(t, s.PutGrade(ctx, again))
	got, err = s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{})
	require.NoError(t, err)
	require.Len(t, got, 1, "the moment's grade, replaced")
	assert.Equal(t, again.UTC(), got[0])

	// one moment, graded by two sources: two grades, each its source's,
	// a regrade from a source replacing only its own
	alert, later := g, g
	alert.Source = quality.GradeSource{Kind: quality.SourceMonitor, Monitor: "alerts"}
	later.Source, later.Value, later.At = quality.GradeSource{Kind: quality.SourceMonitor, Monitor: "quality"}, value(0.25), T0.Add(24*time.Hour)
	require.NoError(t, s.PutGrade(ctx, alert))
	require.NoError(t, s.PutGrade(ctx, later))
	got, err = s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{})
	require.NoError(t, err)
	require.Len(t, got, 3, "on demand, and each monitor's")
	alert.Value = value(1)
	require.NoError(t, s.PutGrade(ctx, alert))
	got, err = s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{})
	require.NoError(t, err)
	require.Len(t, got, 3, "the alerting monitor's regrade replaced its own")
	byKey := map[string]quality.Grade{}
	for _, x := range got {
		byKey[x.Key()] = x
	}
	assert.Equal(t, 1.0, *byKey[alert.Key()].Value)
	assert.Equal(t, 0.25, *byKey[later.Key()].Value)
	assert.Equal(t, 0.0, *byKey[again.Key()].Value)

	noValue := SampleGrade("shop", "asks-first", 1, "s1", 30, T0)
	noValue.Value, noValue.Error = nil, "the judge answered no score"
	require.NoError(t, s.PutGrade(ctx, noValue))
	got, err = s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{Session: "s1"})
	require.NoError(t, err)
	require.Len(t, got, 4)
	assert.Nil(t, got[0].Value, "a grade with no value keeps none: %+v", got[0])

	for name, bad := range map[string]quality.Grade{
		"a version it does not have": SampleGrade("shop", "asks-first", 2, "s1", 5, T0),
		"an eval it does not have":   SampleGrade("shop", "calm", 1, "s1", 5, T0),
		"another app's":              SampleGrade("desk", "asks-first", 1, "s1", 5, T0),
	} {
		err := s.PutGrade(ctx, bad)
		assert.True(t, domain.HasCode(err, quality.CodeEvalNotFound), "%s: %v", name, err)
	}
}

// Grades list newest first by when their moment ended, then by key; a
// filter narrows by version, session and a window of time; a limit and a
// cursor page them.
func testGradeList(t *testing.T, s quality.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutEval(ctx, SampleEval("shop", "asks-first", 1, T0)))
	require.NoError(t, s.PutEval(ctx, SampleEval("shop", "asks-first", 2, T0)))
	require.NoError(t, s.PutEval(ctx, SampleEval("shop", "calm", 1, T0)))
	put := func(version int, session string, from int64, at time.Time) {
		require.NoError(t, s.PutGrade(ctx, SampleGrade("shop", "asks-first", version, session, from, at)))
	}
	put(1, "s1", 5, T0)
	put(1, "s1", 40, T0.Add(time.Hour))
	put(1, "s2", 5, T0.Add(time.Hour))
	put(2, "s2", 9, T0.Add(2*time.Hour))
	put(2, "s3", 5, T0.Add(3*time.Hour))
	require.NoError(t, s.PutGrade(ctx, SampleGrade("shop", "calm", 1, "s1", 5, T0)))

	keys := func(gs []quality.Grade) []string {
		var out []string
		for _, g := range gs {
			out = append(out, g.Key())
		}
		return out
	}
	all, err := s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{})
	require.NoError(t, err)
	assert.Equal(t, []string{
		SampleGrade("", "", 2, "s3", 5, T0).Key(), SampleGrade("", "", 2, "s2", 9, T0).Key(),
		SampleGrade("", "", 1, "s2", 5, T0).Key(), SampleGrade("", "", 1, "s1", 40, T0).Key(),
		SampleGrade("", "", 1, "s1", 5, T0).Key(),
	}, keys(all), "newest first, then by key descending; another eval's are not listed")

	got, err := s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{Version: 1})
	require.NoError(t, err)
	assert.Len(t, got, 3, "a version's")
	got, err = s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{Session: "s2"})
	require.NoError(t, err)
	assert.Equal(t, keys(all[1:3]), keys(got), "a session's")
	got, err = s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{Since: T0.Add(time.Hour), Until: T0.Add(3 * time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, keys(all[1:4]), keys(got), "since inclusive, until exclusive")

	page, err := s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{Limit: 3})
	require.NoError(t, err)
	assert.Equal(t, keys(all[:3]), keys(page))
	last := page[len(page)-1]
	page, err = s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{Limit: 3, After: &quality.GradeCursor{MatchedAt: last.MatchedAt, Key: last.Key()}})
	require.NoError(t, err)
	assert.Equal(t, keys(all[3:5]), keys(page), "the next page, from past the cursor: two grades of one time split across the pages")

	none, err := s.ListGrades(ctx, "desk", "asks-first", quality.GradeFilter{})
	require.NoError(t, err)
	assert.Empty(t, none, "another app's eval of the name has none")

	replayed := SampleGrade("shop", "asks-first", 2, "t1", 5, T0.Add(4*time.Hour))
	replayed.Run, replayed.Arm = "r1", "c1"
	replayed.Source = quality.GradeSource{Kind: quality.SourceRun, Run: "r1", RunKind: quality.RunHoldout}
	require.NoError(t, s.PutGrade(ctx, replayed))
	got, err = s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{Run: "r1"})
	require.NoError(t, err)
	assert.Equal(t, []string{replayed.Key()}, keys(got), "a run's")
	assert.Equal(t, replayed, got[0], "its run and arm round-trip")
	got, err = s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{Live: true})
	require.NoError(t, err)
	assert.Equal(t, keys(all), keys(got), "the live sessions' only: no run's")
}

// Deleting an eval removes its every version and its grades, and nothing
// of another eval's.
func testEvalDelete(t *testing.T, s quality.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutEval(ctx, SampleEval("shop", "asks-first", 1, T0)))
	require.NoError(t, s.PutEval(ctx, SampleEval("shop", "asks-first", 2, T0)))
	require.NoError(t, s.PutEval(ctx, SampleEval("shop", "calm", 1, T0)))
	require.NoError(t, s.PutGrade(ctx, SampleGrade("shop", "asks-first", 1, "s1", 5, T0)))
	require.NoError(t, s.PutGrade(ctx, SampleGrade("shop", "calm", 1, "s1", 5, T0)))

	require.NoError(t, s.DeleteEval(ctx, "shop", "asks-first"))
	_, err := s.GetEval(ctx, "shop", "asks-first", 1)
	assert.True(t, domain.HasCode(err, quality.CodeEvalNotFound), "%v", err)
	assert.True(t, domain.HasCode(s.DeleteEval(ctx, "shop", "asks-first"), quality.CodeEvalNotFound), "gone")
	got, err := s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{})
	require.NoError(t, err)
	assert.Empty(t, got, "its grades with it")

	// a new eval of the name starts its versions and its grades afresh
	require.NoError(t, s.PutEval(ctx, SampleEval("shop", "asks-first", 1, T0)))
	got, err = s.ListGrades(ctx, "shop", "asks-first", quality.GradeFilter{})
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = s.ListGrades(ctx, "shop", "calm", quality.GradeFilter{})
	require.NoError(t, err)
	assert.Len(t, got, 1, "another eval's grades stay")
}
