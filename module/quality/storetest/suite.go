// Package storetest is the quality module's Store contract: one suite, run
// against the in-memory store and the SQLite and Postgres ones. A behavior
// difference between them is a bug in the contract.
package storetest

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/match"
)

// T0 is the scenarios' clock, at a whole microsecond: the one time contract
// of every store is the microsecond, the finest Postgres keeps (the
// scenarios assert exact round-trips, so T0 is one the stores keep as it is;
// InstantsReadBackToTheMicrosecond writes finer ones). It was 123456789
// nanoseconds, which asserted that a store kept them: the other contract.
var T0 = time.Date(2026, 10, 21, 9, 0, 0, 123456000, time.UTC)

// Run runs every scenario on a fresh store from open.
func Run(t *testing.T, open func(t *testing.T) quality.Store) {
	for name, fn := range map[string]func(*testing.T, quality.Store){
		"CaseRoundTrip":        testCaseRoundTrip,
		"CaseImmutable":        testCaseImmutable,
		"CasesByApp":           testCasesByApp,
		"CaseDelete":           testCaseDelete,
		"CasePrefix":           testCasePrefix,
		"CaseOwners":           testCaseOwners,
		"CaseHoldout":          testCaseHoldout,
		"BenchmarkRoundTrip":   testBenchmarkRoundTrip,
		"BenchmarkDelete":      testBenchmarkDelete,
		"ExperimentRoundTrip":  testExperimentRoundTrip,
		"ExperimentList":       testExperimentList,
		"ExperimentUpdate":     testExperimentUpdate,
		"ExperimentConcurrent": testExperimentConcurrent,
		"ExperimentDelete":     testExperimentDelete,
		"RunRoundTrip":         testRunRoundTrip,
		"RunList":              testRunList,
		"RunUpdate":            testRunUpdate,
		"RunDelete":            testRunDelete,
		"ReplayUpsert":         testReplayUpsert,
		"ReplayList":           testReplayList,
		"Cancelled":            testCancelled,
		"Concurrent":           testConcurrent,
		"RunMoves":             testRunMoves,
		"EvalVersions":         testEvalVersions,
		"EvalDelete":           testEvalDelete,
		"GradeUpsert":          testGradeUpsert,
		"GradeList":            testGradeList,
		"PartitionCases":       testPartitionCases,
		"ProbeRuns":            testProbeRuns,
		"DeleteReplays":        testDeleteReplays,
		"PartitionRows":        testPartitionRows,
		"SessionRows":          testSessionRows,
		"MonitorRoundTrip":     testMonitorRoundTrip,
		"FollowLease":          testFollowLease,
		"FollowSessions":       testFollowSessions,
		"HasLiveGrade":         testHasLiveGrade,
		"MatchRecords":         testMatchRecords,
		"ClaimDue":             testClaimDue,
		"Counts":               testCounts,

		"InstantsReadBackToTheMicrosecond": testInstantsReadBackToTheMicrosecond,
		"BoundsAreCutLikeStoredTimes":      testBoundsAreCutLikeStoredTimes,
	} {
		t.Run(name, func(t *testing.T) { fn(t, open(t)) })
	}
}

func seed(n int64) *int64 { return &n }

// SampleCase is a case with every field set.
func SampleCase(app, id string, at time.Time) quality.Case {
	v := 0.5
	return quality.Case{
		ID: id, App: app, Name: "refund at the point " + id, Experiment: "x1", Holdout: true,
		Origin: quality.Origin{Prefix: "d1", Session: "s1", At: 12},
		Slice:  &match.Slice{From: 13, To: 20, Fork: 12, Actors: []string{"a1"}},
		Grades: []quality.Grade{{App: app, Eval: "refunds", Version: 2, Session: "s1", Slice: match.Slice{From: 13, To: 20, Fork: 12},
			Value: &v, Measures: map[string]float64{"tone": 0.8}, CostMicros: 7, Revision: 3, Source: quality.GradeSource{Kind: quality.SourceProbe, Probe: "p1"}, MatchedAt: at, At: at}},
		Intercepts: []domain.Intercept{
			{Cutpoint: "tool:lookup", Mode: domain.InterceptStub, Values: []json.RawMessage{json.RawMessage(`{"ok":true}`)}},
			{Cutpoint: "model", Mode: domain.InterceptRecorded, Tolerate: []string{"instructions"}, Through: 9},
		},
		Scenario: "the customer asks twice", Seed: seed(42),
		Feed:      quality.Feed{Kind: quality.FeedGiven, Items: []json.RawMessage{json.RawMessage(`{"text":"again"}`)}},
		Until:     quality.Until{Kind: quality.UntilSteps, Steps: 4},
		Source:    &quality.Source{Probe: "p1"},
		CreatedAt: at, CreatedBy: "ops",
		Transcript: "The session's ledger up to the end of the part to judge (positions 13 to 20), one step a line.\n" +
			match.WindowBegins + ": positions 13 to 20, of front (a1) ===\n  front (a1) step 1: said \"refunded — ok\"\n" + match.WindowEnds + " ===\n",
	}
}

// SampleExperiment is an experiment with every field set.
func SampleExperiment(app, id string, at time.Time) quality.Experiment {
	floor, open := 0.6, true
	dropped := at.Add(time.Minute)
	return quality.Experiment{ID: id, App: app, Question: "does a brief prompt refund better?", Base: 4,
		Candidates: []quality.Candidate{
			{Name: "c1", Overlay: domain.Overlay{"prompt.system": json.RawMessage(`{"text":"be brief"}`)}, Note: "brief", Status: quality.CandidateDropped,
				CreatedAt: at, CreatedBy: "ops", Runs: []string{"r1"}, DroppedAt: &dropped},
			{Name: "c2", Overlay: domain.Overlay{"tool.lookup.description": json.RawMessage(`"find it"`)}, Status: quality.CandidatePromoted, CreatedAt: at,
				Runs: []string{"r1", "r2"}, Promoted: &quality.Promotion{At: at.Add(time.Hour), By: "ops", From: quality.PromoteFromTested}},
		},
		Gather: &quality.Gather{Eval: "refunds", Window: domain.Duration(24 * time.Hour), Revision: 4, Ingress: "web", Labels: map[string]string{"tier": "gold"},
			Open: &open, Limit: 20, LastRun: &dropped},
		Holdout: quality.HoldoutPolicy{Share: 0.25, Seed: 7}, Skipped: []quality.MatchRef{{Session: "s9", From: 30}}, Evals: []string{"refunds", "tone"},
		Objective:  &quality.Objective{Evals: []quality.ObjectiveTerm{{Eval: "refunds", Weight: 0.7, Floor: &floor}, {Eval: "tone", Weight: 0.3}}, CostWeight: 0.1},
		Status:     quality.ExperimentConcluded,
		Conclusion: &quality.Conclusion{Outcome: quality.OutcomePromoted, Candidate: "c2", Note: "ship it", At: at.Add(time.Hour), By: "ops"},
		Rev:        3, CreatedAt: at, CreatedBy: "ops", UpdatedAt: at.Add(time.Hour)}
}

// SampleRun is a planned run of cases × arms.
func SampleRun(app, id string, at time.Time) quality.Run {
	return quality.Run{ID: id, App: app, Label: "nightly", Owner: quality.OfExperiment("x1"), Holdout: true,
		Cases: []string{"c2", "c1"}, Arms: []quality.Arm{{Name: quality.BaseArm, Revision: 4},
			{Name: "c1", Candidate: "c1", Revision: 4, Overlay: domain.Overlay{"prompt.system": json.RawMessage(`{"text":"be brief"}`)}}},
		Policy:    quality.Policy{Parallel: 4, Keep: true, FailFast: true, Repeat: 3},
		Objective: &quality.Objective{Evals: []quality.ObjectiveTerm{{Eval: "refunds", Weight: 1}}, CostWeight: 0.1},
		Space:     []string{"actor.front.model", "prompt.style", "tool.lookup.description"},
		Status:    quality.RunPlanned, CreatedAt: at, CreatedBy: "ops"}
}

func createCase(t *testing.T, s quality.Store, c quality.Case) {
	t.Helper()
	require.NoError(t, s.CreateCase(context.Background(), c))
}

func testCaseRoundTrip(t *testing.T, s quality.Store) {
	ctx := context.Background()
	c := SampleCase("shop", "c1", T0)
	createCase(t, s, c)
	got, err := s.GetCase(ctx, "shop", "c1")
	require.NoError(t, err)
	assert.Equal(t, c, got, "every field round-trips")

	fresh := quality.Case{ID: "c2", App: "shop", Name: "fresh", Origin: quality.Origin{Partition: "p1"},
		Feed: quality.Feed{Kind: quality.FeedGiven, Items: []json.RawMessage{json.RawMessage(`"hi"`)}}, Until: quality.Until{Kind: quality.UntilClose}, CreatedAt: T0.In(time.FixedZone("x", 3600))}
	createCase(t, s, fresh)
	got, err = s.GetCase(ctx, "shop", "c2")
	require.NoError(t, err)
	fresh.CreatedAt = T0
	assert.Equal(t, fresh, got, "a sparse case, its time in UTC")
	assert.Nil(t, got.Seed)

	simulated := quality.Case{ID: "c3", App: "shop", Name: "simulated",
		Feed: quality.Feed{Kind: quality.FeedSimulated, Items: []json.RawMessage{json.RawMessage(`"hi"`)}, Persona: "a busy nurse", Goal: "learn when it ships",
			Turns: 4, Participant: "pat"},
		Until: quality.Until{Kind: quality.UntilRest}, CreatedAt: T0}
	createCase(t, s, simulated)
	got, err = s.GetCase(ctx, "shop", "c3")
	require.NoError(t, err)
	assert.Equal(t, simulated, got, "a simulated feed's persona, goal, turns and seat round-trip")

	_, err = s.GetCase(ctx, "other", "c1")
	assert.True(t, domain.HasCode(err, quality.CodeCaseNotFound), "another app's id: %v", err)
	_, err = s.GetCase(ctx, "shop", "nope")
	assert.True(t, domain.HasCode(err, quality.CodeCaseNotFound), "%v", err)
}

func testCaseImmutable(t *testing.T, s quality.Store) {
	ctx := context.Background()
	c := SampleCase("shop", "c1", T0)
	createCase(t, s, c)
	changed := c
	changed.Name = "edited"
	err := s.CreateCase(ctx, changed)
	assert.True(t, domain.HasCode(err, quality.CodeDuplicate), "a case is written once: %v", err)
	got, err := s.GetCase(ctx, "shop", "c1")
	require.NoError(t, err)
	assert.Equal(t, c.Name, got.Name, "and the first stands")
}

func testCasesByApp(t *testing.T, s quality.Store) {
	ctx := context.Background()
	createCase(t, s, SampleCase("shop", "b", T0.Add(time.Second)))
	createCase(t, s, SampleCase("shop", "a", T0.Add(time.Second)))
	createCase(t, s, SampleCase("shop", "z", T0))
	createCase(t, s, SampleCase("bank", "y", T0))
	cs, err := s.ListCases(ctx, "shop", quality.CaseFilter{})
	require.NoError(t, err)
	var ids []string
	for _, c := range cs {
		ids = append(ids, c.ID)
		assert.Equal(t, "shop", c.App)
	}
	assert.Equal(t, []string{"z", "a", "b"}, ids, "oldest first, then by id")
	none, err := s.ListCases(ctx, "nobody", quality.CaseFilter{})
	require.NoError(t, err)
	assert.Empty(t, none)
}

func testCaseDelete(t *testing.T, s quality.Store) {
	ctx := context.Background()
	createCase(t, s, SampleCase("shop", "c1", T0))
	err := s.DeleteCase(ctx, "bank", "c1")
	assert.True(t, domain.HasCode(err, quality.CodeCaseNotFound), "another app's: %v", err)
	require.NoError(t, s.DeleteCase(ctx, "shop", "c1"))
	_, err = s.GetCase(ctx, "shop", "c1")
	assert.True(t, domain.HasCode(err, quality.CodeCaseNotFound))
	err = s.DeleteCase(ctx, "shop", "c1")
	assert.True(t, domain.HasCode(err, quality.CodeCaseNotFound), "a second delete: %v", err)
	// the id is free again
	createCase(t, s, SampleCase("shop", "c1", T0))
}

func testCasePrefix(t *testing.T, s quality.Store) {
	ctx := context.Background()
	a := SampleCase("shop", "a", T0)
	b := SampleCase("shop", "b", T0.Add(time.Second))
	other := SampleCase("shop", "o", T0)
	other.Origin = quality.Origin{Prefix: "d2", Session: "s1", At: 20}
	elsewhere := SampleCase("bank", "e", T0)
	for _, c := range []quality.Case{b, a, other, elsewhere} {
		createCase(t, s, c)
	}
	ids, err := s.CasesWithPrefix(ctx, "shop", "d1")
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, ids)
	ids, err = s.CasesWithPrefix(ctx, "shop", "d9")
	require.NoError(t, err)
	assert.Empty(t, ids)

	got, ok, err := s.CaseAt(ctx, "shop", "s1", 12)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "a", got.ID, "the oldest captured there")
	got, ok, err = s.CaseAt(ctx, "shop", "s1", 20)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "d2", got.Origin.Prefix)
	_, ok, err = s.CaseAt(ctx, "shop", "s1", 13)
	require.NoError(t, err)
	assert.False(t, ok)
	_, ok, err = s.CaseAt(ctx, "other", "s1", 12)
	require.NoError(t, err)
	assert.False(t, ok, "another app's")

	require.NoError(t, s.DeleteCase(ctx, "shop", "a"))
	ids, err = s.CasesWithPrefix(ctx, "shop", "d1")
	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, ids, "the count follows the cases")
}

// A case has one owner, an experiment or a benchmark: the listing
// narrows to one's.
func testCaseOwners(t *testing.T, s quality.Store) {
	ctx := context.Background()
	a := SampleCase("shop", "a", T0)
	b := SampleCase("shop", "b", T0.Add(time.Second))
	b.Experiment, b.Holdout, b.Benchmark = "", false, "nightly"
	c := SampleCase("shop", "c", T0.Add(2*time.Second))
	c.Experiment = "x2"
	for _, x := range []quality.Case{a, b, c, SampleCase("bank", "d", T0)} {
		createCase(t, s, x)
	}
	ids := func(f quality.CaseFilter) []string {
		cs, err := s.ListCases(ctx, "shop", f)
		require.NoError(t, err)
		out := []string{}
		for _, c := range cs {
			out = append(out, c.ID)
		}
		return out
	}
	assert.Equal(t, []string{"a", "b", "c"}, ids(quality.CaseFilter{}))
	assert.Equal(t, []string{"a"}, ids(quality.CaseFilter{Experiment: "x1"}), "an experiment's")
	assert.Equal(t, []string{"b"}, ids(quality.CaseFilter{Benchmark: "nightly"}), "a benchmark's")
	assert.Equal(t, []string{}, ids(quality.CaseFilter{Benchmark: "other"}))
}

// A case's marks (its holdout, its regression) are the fields it changes,
// each as given and the other kept.
func testCaseHoldout(t *testing.T, s quality.Store) {
	ctx := context.Background()
	c := SampleCase("shop", "c1", T0)
	createCase(t, s, c)
	no, yes := false, true
	got, err := s.SetCaseMarks(ctx, "shop", "c1", quality.CaseMarks{Holdout: &no})
	require.NoError(t, err)
	assert.False(t, got.Holdout)
	read, err := s.GetCase(ctx, "shop", "c1")
	require.NoError(t, err)
	c.Holdout = false
	assert.Equal(t, c, read, "the holdout changed, nothing else")
	got, err = s.SetCaseMarks(ctx, "shop", "c1", quality.CaseMarks{Regression: &yes})
	require.NoError(t, err)
	assert.True(t, got.Regression)
	assert.False(t, got.Holdout, "the holdout kept")
	read, err = s.GetCase(ctx, "shop", "c1")
	require.NoError(t, err)
	c.Regression = true
	assert.Equal(t, c, read, "the regression changed, nothing else")
	_, err = s.SetCaseMarks(ctx, "bank", "c1", quality.CaseMarks{Holdout: &yes})
	assert.True(t, domain.HasCode(err, quality.CodeCaseNotFound), "another app's: %v", err)
}

func testBenchmarkRoundTrip(t *testing.T, s quality.Store) {
	ctx := context.Background()
	b := quality.Benchmark{App: "shop", Name: "nightly", Note: "the refunds that went wrong", EveryRevision: true, Bands: quality.Bands{Good: 0.9, Acceptable: 0.6}, UpdatedAt: T0, UpdatedBy: "ops"}
	require.NoError(t, s.PutBenchmark(ctx, b))
	got, err := s.GetBenchmark(ctx, "shop", "nightly")
	require.NoError(t, err)
	assert.Equal(t, b, got)
	next := quality.Benchmark{App: "shop", Name: "nightly", UpdatedAt: T0.Add(time.Minute).In(time.FixedZone("x", 3600)), UpdatedBy: "ana"}
	require.NoError(t, s.PutBenchmark(ctx, next))
	got, err = s.GetBenchmark(ctx, "shop", "nightly")
	require.NoError(t, err)
	next.UpdatedAt = next.UpdatedAt.UTC()
	assert.Equal(t, next, got, "replaced whole, its time in UTC")
	_, err = s.GetBenchmark(ctx, "bank", "nightly")
	assert.True(t, domain.HasCode(err, quality.CodeBenchmarkNotFound), "%v", err)
	require.NoError(t, s.PutBenchmark(ctx, quality.Benchmark{App: "shop", Name: "alpha", UpdatedAt: T0}))
	require.NoError(t, s.PutBenchmark(ctx, quality.Benchmark{App: "bank", Name: "beta", UpdatedAt: T0}))
	bs, err := s.ListBenchmarks(ctx, "shop")
	require.NoError(t, err)
	require.Len(t, bs, 2)
	assert.Equal(t, []string{"alpha", "nightly"}, []string{bs[0].Name, bs[1].Name}, "by name")
}

func testBenchmarkDelete(t *testing.T, s quality.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutBenchmark(ctx, quality.Benchmark{App: "shop", Name: "nightly", UpdatedAt: T0}))
	assert.True(t, domain.HasCode(s.DeleteBenchmark(ctx, "bank", "nightly"), quality.CodeBenchmarkNotFound))
	require.NoError(t, s.DeleteBenchmark(ctx, "shop", "nightly"))
	assert.True(t, domain.HasCode(s.DeleteBenchmark(ctx, "shop", "nightly"), quality.CodeBenchmarkNotFound))
}

func testExperimentRoundTrip(t *testing.T, s quality.Store) {
	ctx := context.Background()
	e := SampleExperiment("shop", "x1", T0)
	require.NoError(t, s.CreateExperiment(ctx, e))
	got, err := s.GetExperiment(ctx, "shop", "x1")
	require.NoError(t, err)
	assert.Equal(t, e, got, "every field round-trips")
	bare := quality.Experiment{ID: "x0", App: "shop", Question: "q", Base: 1, Candidates: []quality.Candidate{}, Status: quality.ExperimentProposed,
		Rev: 1, CreatedAt: T0.In(time.FixedZone("x", 3600)), UpdatedAt: T0}
	require.NoError(t, s.CreateExperiment(ctx, bare))
	got, err = s.GetExperiment(ctx, "shop", "x0")
	require.NoError(t, err)
	bare.CreatedAt = T0
	assert.Equal(t, bare, got, "a bare one, its times in UTC")
	_, err = s.GetExperiment(ctx, "bank", "x1")
	assert.True(t, domain.HasCode(err, quality.CodeExperimentNotFound), "another app's: %v", err)
	assert.True(t, domain.HasCode(s.CreateExperiment(ctx, e), quality.CodeDuplicate), "an id twice")
}

func testExperimentList(t *testing.T, s quality.Store) {
	ctx := context.Background()
	for i, id := range []string{"x1", "x2", "x3"} {
		e := SampleExperiment("shop", id, T0.Add(time.Duration(i)*time.Minute))
		if id == "x2" {
			e.Status, e.Conclusion = quality.ExperimentTesting, nil
		}
		require.NoError(t, s.CreateExperiment(ctx, e))
	}
	require.NoError(t, s.CreateExperiment(ctx, SampleExperiment("bank", "xb", T0)))
	es, err := s.ListExperiments(ctx, "shop", quality.ExperimentFilter{})
	require.NoError(t, err)
	var ids []string
	for _, e := range es {
		ids = append(ids, e.ID)
	}
	assert.Equal(t, []string{"x3", "x2", "x1"}, ids, "newest first")
	es, err = s.ListExperiments(ctx, "shop", quality.ExperimentFilter{Status: quality.ExperimentTesting})
	require.NoError(t, err)
	require.Len(t, es, 1)
	assert.Equal(t, "x2", es[0].ID)
}

func testExperimentUpdate(t *testing.T, s quality.Store) {
	ctx := context.Background()
	e := SampleExperiment("shop", "x1", T0)
	e.Rev = 1
	require.NoError(t, s.CreateExperiment(ctx, e))
	next := e
	next.Rev, next.Question = 2, "a sharper question"
	require.NoError(t, s.UpdateExperiment(ctx, next))
	got, err := s.GetExperiment(ctx, "shop", "x1")
	require.NoError(t, err)
	assert.Equal(t, next, got, "written whole")
	stale := e
	stale.Rev, stale.Question = 2, "a lost write"
	err = s.UpdateExperiment(ctx, stale)
	assert.True(t, domain.HasCode(err, quality.CodeExperimentChanged), "a write of rev 2 over rev 2: %v", err)
	got, err = s.GetExperiment(ctx, "shop", "x1")
	require.NoError(t, err)
	assert.Equal(t, "a sharper question", got.Question, "the first write stands")
	missing := e
	missing.ID = "x9"
	assert.True(t, domain.HasCode(s.UpdateExperiment(ctx, missing), quality.CodeExperimentNotFound))
	other := next
	other.App, other.Rev = "bank", 3
	assert.True(t, domain.HasCode(s.UpdateExperiment(ctx, other), quality.CodeExperimentNotFound), "another app's")
}

// Eight writers each writing rev 2 over rev 1: exactly one wins.
func testExperimentConcurrent(t *testing.T, s quality.Store) {
	ctx := context.Background()
	e := SampleExperiment("shop", "x1", T0)
	e.Rev = 1
	require.NoError(t, s.CreateExperiment(ctx, e))
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		wins int
	)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := e
			w.Rev, w.Question = 2, fmt.Sprintf("writer %d", i)
			err := s.UpdateExperiment(ctx, w)
			if err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
				return
			}
			assert.True(t, domain.HasCode(err, quality.CodeExperimentChanged), "writer %d: %v", i, err)
		}()
	}
	wg.Wait()
	assert.Equal(t, 1, wins)
}

func testExperimentDelete(t *testing.T, s quality.Store) {
	ctx := context.Background()
	require.NoError(t, s.CreateExperiment(ctx, SampleExperiment("shop", "x1", T0)))
	assert.True(t, domain.HasCode(s.DeleteExperiment(ctx, "bank", "x1"), quality.CodeExperimentNotFound))
	require.NoError(t, s.DeleteExperiment(ctx, "shop", "x1"))
	assert.True(t, domain.HasCode(s.DeleteExperiment(ctx, "shop", "x1"), quality.CodeExperimentNotFound))
	_, err := s.GetExperiment(ctx, "shop", "x1")
	assert.True(t, domain.HasCode(err, quality.CodeExperimentNotFound))
}

func testRunRoundTrip(t *testing.T, s quality.Store) {
	ctx := context.Background()
	r := SampleRun("shop", "r1", T0)
	require.NoError(t, s.CreateRun(ctx, r))
	got, err := s.GetRun(ctx, "shop", "r1")
	require.NoError(t, err)
	assert.Equal(t, r, got, "the cases in the order run, the space as given")
	_, err = s.GetRun(ctx, "bank", "r1")
	assert.True(t, domain.HasCode(err, quality.CodeRunNotFound))
	assert.True(t, domain.HasCode(s.CreateRun(ctx, r), quality.CodeDuplicate))
}

func testRunList(t *testing.T, s quality.Store) {
	ctx := context.Background()
	for i, id := range []string{"r1", "r2", "r3", "r4"} {
		require.NoError(t, s.CreateRun(ctx, SampleRun("shop", id, T0.Add(time.Duration(i)*time.Minute))))
	}
	require.NoError(t, s.CreateRun(ctx, SampleRun("bank", "rx", T0)))
	start := T0.Add(time.Hour)
	_, err := s.UpdateRun(ctx, "shop", "r2", quality.RunUpdate{Status: quality.RunRunning, StartedAt: &start})
	require.NoError(t, err)
	rs, err := s.ListRuns(ctx, "shop", quality.RunFilter{})
	require.NoError(t, err)
	var ids []string
	for _, r := range rs {
		ids = append(ids, r.ID)
	}
	assert.Equal(t, []string{"r4", "r3", "r2", "r1"}, ids, "newest first")
	rs, err = s.ListRuns(ctx, "shop", quality.RunFilter{Limit: 2})
	require.NoError(t, err)
	require.Len(t, rs, 2)
	assert.Equal(t, "r4", rs[0].ID)
	rs, err = s.ListRuns(ctx, "shop", quality.RunFilter{Status: quality.RunRunning})
	require.NoError(t, err)
	require.Len(t, rs, 1)
	assert.Equal(t, "r2", rs[0].ID)
	assert.Equal(t, quality.RunRunning, rs[0].Status, "the status column follows the update")

	standing := SampleRun("shop", "rs", T0.Add(time.Hour))
	standing.Owner, standing.Holdout = quality.OfBenchmark("nightly"), false
	require.NoError(t, s.CreateRun(ctx, standing))
	probe := SampleRun("shop", "rp", T0.Add(2*time.Hour))
	probe.Owner, probe.Holdout, probe.Probe = quality.RunOwner{Kind: quality.OwnerProbe, ID: "rp"}, false, &quality.Probe{Case: SampleCase("shop", "pc", T0)}
	require.NoError(t, s.CreateRun(ctx, probe))
	ids = nil
	rs, err = s.ListRuns(ctx, "shop", quality.RunFilter{Owner: quality.OfBenchmark("nightly")})
	require.NoError(t, err)
	for _, r := range rs {
		ids = append(ids, r.ID)
	}
	assert.Equal(t, []string{"rs"}, ids, "a benchmark's")
	rs, err = s.ListRuns(ctx, "shop", quality.RunFilter{Owner: quality.OfExperiment("x1")})
	require.NoError(t, err)
	assert.Len(t, rs, 4, "an experiment's")
	rs, err = s.ListRuns(ctx, "shop", quality.RunFilter{Owner: quality.RunOwner{Kind: quality.OwnerProbe}})
	require.NoError(t, err)
	require.Len(t, rs, 1)
	assert.Equal(t, "rp", rs[0].ID, "the probes")
	assert.Equal(t, probe, rs[0], "a probe's inline case round-trips")
	rs, err = s.ListRuns(ctx, "shop", quality.RunFilter{Owner: quality.RunOwner{ID: "rp"}})
	require.NoError(t, err)
	assert.Len(t, rs, 1, "one owner's, by its id")
	rs, err = s.ListRuns(ctx, "shop", quality.RunFilter{Owner: quality.RunOwner{Kind: quality.OwnerBenchmark, ID: "x1"}})
	require.NoError(t, err)
	assert.Empty(t, rs, "the kind and the id both")
}

func testRunUpdate(t *testing.T, s quality.Store) {
	ctx := context.Background()
	require.NoError(t, s.CreateRun(ctx, SampleRun("shop", "r1", T0)))
	_, err := s.UpdateRun(ctx, "shop", "r9", quality.RunUpdate{Status: quality.RunRunning})
	assert.True(t, domain.HasCode(err, quality.CodeRunNotFound))
	_, err = s.UpdateRun(ctx, "bank", "r1", quality.RunUpdate{Status: quality.RunRunning})
	assert.True(t, domain.HasCode(err, quality.CodeRunNotFound), "another app's")

	_, err = s.UpdateRun(ctx, "shop", "r1", quality.RunUpdate{Status: quality.RunDone})
	assert.True(t, domain.HasCode(err, quality.CodeRunStatus), "planned does not move to done: %v", err)
	_, err = s.UpdateRun(ctx, "shop", "r1", quality.RunUpdate{From: []quality.RunStatus{quality.RunRunning}, Status: quality.RunDone})
	assert.True(t, domain.HasCode(err, quality.CodeRunStatus), "not in the status expected: %v", err)

	start := T0.Add(time.Minute)
	by, node := "ops", "node-a"
	resolved := map[string]json.RawMessage{"c1.prompt.style": json.RawMessage(`{"text":"Stable v1.","from":"store:style@stable","version":1}`)}
	pinned := map[string]int{"refunds": 3, "tone": 1}
	got, err := s.UpdateRun(ctx, "shop", "r1", quality.RunUpdate{From: []quality.RunStatus{quality.RunPlanned}, Status: quality.RunRunning, StartedAt: &start, StartedBy: &by, Node: &node,
		Resolutions: resolved, Evals: pinned})
	require.NoError(t, err)
	assert.Equal(t, quality.RunRunning, got.Status)
	assert.Equal(t, resolved, got.Resolutions, "the resolution at the start")
	assert.Equal(t, pinned, got.Evals, "the eval versions pinned at the start")
	started, err := s.GetRun(ctx, "shop", "r1")
	require.NoError(t, err)
	read := started
	assert.Equal(t, pinned, read.Evals, "read back")
	if assert.Contains(t, read.Resolutions, "c1.prompt.style") {
		assert.JSONEq(t, string(resolved["c1.prompt.style"]), string(read.Resolutions["c1.prompt.style"]), "read back")
	}
	assert.Equal(t, SampleRun("shop", "r1", T0).Space, read.Space)
	assert.Equal(t, "ops", got.StartedBy)
	assert.Equal(t, "node-a", got.Node)
	require.NotNil(t, got.StartedAt)
	assert.Equal(t, start, *got.StartedAt)
	assert.Nil(t, got.DoneAt)

	// a summary alone keeps the status
	got, err = s.UpdateRun(ctx, "shop", "r1", quality.RunUpdate{Summary: json.RawMessage(`{"cells":4}`)})
	require.NoError(t, err)
	assert.Equal(t, quality.RunRunning, got.Status)
	assert.JSONEq(t, `{"cells":4}`, string(got.Summary))

	done, msg := T0.Add(time.Hour), "cell c1/c1: the prefix is gone"
	got, err = s.UpdateRun(ctx, "shop", "r1", quality.RunUpdate{Status: quality.RunFailed, Error: &msg, DoneAt: &done})
	require.NoError(t, err)
	read, err = s.GetRun(ctx, "shop", "r1")
	require.NoError(t, err)
	assert.Equal(t, got, read, "as stored")
	assert.Equal(t, quality.RunFailed, read.Status)
	assert.Equal(t, msg, read.Error)
	assert.Equal(t, done, *read.DoneAt)
	assert.Equal(t, start, *read.StartedAt, "what the update left alone stays")
	assert.Equal(t, "node-a", read.Node)
	assert.JSONEq(t, `{"cells":4}`, string(read.Summary))
	_, err = s.UpdateRun(ctx, "shop", "r1", quality.RunUpdate{Status: quality.RunRunning})
	assert.True(t, domain.HasCode(err, quality.CodeRunStatus), "a failed run is over: %v", err)
}

func testRunDelete(t *testing.T, s quality.Store) {
	ctx := context.Background()
	require.NoError(t, s.CreateRun(ctx, SampleRun("shop", "r1", T0)))
	require.NoError(t, s.CreateRun(ctx, SampleRun("shop", "r2", T0)))
	require.NoError(t, s.PutReplay(ctx, SampleReplay("r1", "c1", "base", T0)))
	require.NoError(t, s.PutReplay(ctx, SampleReplay("r2", "c1", "base", T0)))
	assert.True(t, domain.HasCode(s.DeleteRun(ctx, "bank", "r1"), quality.CodeRunNotFound), "another app's")
	require.NoError(t, s.DeleteRun(ctx, "shop", "r1"))
	_, err := s.GetRun(ctx, "shop", "r1")
	assert.True(t, domain.HasCode(err, quality.CodeRunNotFound))
	rs, err := s.ListReplays(ctx, "r1")
	require.NoError(t, err)
	assert.Empty(t, rs, "its replays go with it")
	rs, err = s.ListReplays(ctx, "r2")
	require.NoError(t, err)
	assert.Len(t, rs, 1, "another run's stay")
	assert.True(t, domain.HasCode(s.DeleteRun(ctx, "shop", "r1"), quality.CodeRunNotFound), "a second delete")
	assert.True(t, domain.HasCode(s.PutReplay(ctx, SampleReplay("r1", "c1", "base", T0)), quality.CodeRunNotFound), "a deleted run takes no replay")
}

// SampleReplay is a cell's replay.
func SampleReplay(run, c, arm string, at time.Time) quality.Replay {
	v := 1.0
	return quality.Replay{Run: run, Case: c, Arm: arm, Session: "t-" + c + "-" + arm, Point: 12,
		Grades: []quality.Grade{{App: "shop", Eval: "refunds", Version: 3, Session: "t-" + c + "-" + arm, Slice: match.Slice{From: 14, To: 20, Fork: 13},
			Value: &v, Run: run, Arm: arm, Revision: 4, Source: quality.GradeSource{Kind: quality.SourceRun, Run: run, RunKind: quality.RunExperiment}, MatchedAt: at, At: at}},
		Compare: json.RawMessage(`{"baseline":"base","rows":4,"differ":1,"first_difference":3}`),
		Meter:   domain.Meter{"cost_micros": 1200, "steps": 3}, Until: quality.UntilMet, EndReason: quality.EndUntil, At: at, Fed: 3, State: quality.ReplayDone,
		Simulated: &quality.Simulated{Session: "u-" + c + "-" + arm, Turns: 2, Outcome: quality.OutcomeMet, Reason: "it ships Monday", CostMicros: 40},
		Transcript: "The session's ledger up to the end of the part to judge (positions 14 to 20), one step a line.\n" +
			match.WindowBegins + ": positions 14 to 20, the whole session ===\n  front step 2: called lookup {\"order\":\"A1\"} → shipped\n" + match.WindowEnds + " ===\n"}
}

func testReplayUpsert(t *testing.T, s quality.Store) {
	ctx := context.Background()
	err := s.PutReplay(ctx, SampleReplay("r9", "c1", "base", T0))
	assert.True(t, domain.HasCode(err, quality.CodeRunNotFound), "a replay is a run's: %v", err)
	require.NoError(t, s.CreateRun(ctx, SampleRun("shop", "r1", T0)))
	first := SampleReplay("r1", "c1", "base", T0)
	require.NoError(t, s.PutReplay(ctx, first))
	got, err := s.GetReplay(ctx, "r1", "c1", "base")
	require.NoError(t, err)
	assert.Equal(t, first, got)

	purged := first
	purged.Session, purged.Grades, purged.At = "", nil, T0.Add(time.Minute)
	require.NoError(t, s.PutReplay(ctx, purged))
	got, err = s.GetReplay(ctx, "r1", "c1", "base")
	require.NoError(t, err)
	assert.Equal(t, purged, got, "the cell's replay replaced whole")
	assert.Equal(t, first.Transcript, got.Transcript, "the transcript a purged replay's row keeps")
	rs, err := s.ListReplays(ctx, "r1")
	require.NoError(t, err)
	assert.Len(t, rs, 1, "one per cell")
	_, err = s.GetReplay(ctx, "r1", "c1", "c1")
	assert.True(t, domain.HasCode(err, quality.CodeReplayNotFound), "%v", err)

	repeated := SampleReplay("r1", "c2", "base", T0)
	repeated.Repeat = 1
	repeated.Repeats = []quality.Repeat{
		{Index: 0, Seed: 42, Session: "t-0", Point: 12, Grades: first.Grades,
			Simulated: &quality.Simulated{Turns: 1, Outcome: quality.OutcomeMet, CostMicros: 3},
			Meter:     domain.Meter{"cost_micros": 100}, Until: quality.UntilMet, EndReason: quality.EndUntil},
		{Index: 1, Seed: 43, Meter: domain.Meter{"cost_micros": 0}, EndReason: "conflict.fork_incompatible: no", Failed: true},
	}
	repeated.CostSpread = &quality.CostSpread{Min: 0, Max: 100}
	require.NoError(t, s.PutReplay(ctx, repeated))
	got, err = s.GetReplay(ctx, "r1", "c2", "base")
	require.NoError(t, err)
	assert.Equal(t, repeated, got, "a cell's repeats, the one in flight and the cost spread round-trip")

	// a transcript at its bound, cut by KeepTranscript, round-trips whole
	long := SampleReplay("r1", "c3", "base", T0)
	long.Transcript = quality.KeepTranscript(strings.Repeat("  front step: said \"ça va — ok\" \\ \t<b>&amp;</b>\n", quality.MaxKeptTranscript/16))
	require.Greater(t, len(long.Transcript), quality.MaxKeptTranscript-200)
	require.NoError(t, s.PutReplay(ctx, long))
	got, err = s.GetReplay(ctx, "r1", "c3", "base")
	require.NoError(t, err)
	assert.Equal(t, long.Transcript, got.Transcript, "a transcript at the bound round-trips byte for byte")
}

func testReplayList(t *testing.T, s quality.Store) {
	ctx := context.Background()
	require.NoError(t, s.CreateRun(ctx, SampleRun("shop", "r1", T0)))
	require.NoError(t, s.CreateRun(ctx, SampleRun("shop", "r2", T0)))
	for _, cell := range [][2]string{{"c2", "base"}, {"c1", "c1"}, {"c1", "base"}, {"c2", "c1"}} {
		require.NoError(t, s.PutReplay(ctx, SampleReplay("r1", cell[0], cell[1], T0)))
	}
	require.NoError(t, s.PutReplay(ctx, SampleReplay("r2", "c1", "base", T0)))
	rs, err := s.ListReplays(ctx, "r1")
	require.NoError(t, err)
	var cells []string
	for _, r := range rs {
		cells = append(cells, r.Case+"/"+r.Arm)
	}
	assert.Equal(t, []string{"c1/base", "c1/c1", "c2/base", "c2/c1"}, cells, "by case, then arm")
	none, err := s.ListReplays(ctx, "r9")
	require.NoError(t, err)
	assert.Empty(t, none)
}

func testCancelled(t *testing.T, s quality.Store) {
	createCase(t, s, SampleCase("shop", "c1", T0))
	require.NoError(t, s.CreateRun(context.Background(), SampleRun("shop", "r1", T0)))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	un := func(what string, err error) {
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", what, err)
	}
	un("create case", s.CreateCase(ctx, SampleCase("shop", "c2", T0)))
	_, err := s.GetCase(ctx, "shop", "c1")
	un("get case", err)
	_, err = s.ListCases(ctx, "shop", quality.CaseFilter{})
	un("list cases", err)
	un("delete case", s.DeleteCase(ctx, "shop", "c1"))
	_, err = s.CasesWithPrefix(ctx, "shop", "d1")
	un("cases with prefix", err)
	_, _, err = s.CaseAt(ctx, "shop", "s1", 12)
	un("case at", err)
	_, err = s.SetCaseMarks(ctx, "shop", "c1", quality.CaseMarks{})
	un("set case marks", err)
	un("put benchmark", s.PutBenchmark(ctx, quality.Benchmark{App: "shop", Name: "x", UpdatedAt: T0}))
	_, err = s.GetBenchmark(ctx, "shop", "x")
	un("get benchmark", err)
	_, err = s.ListBenchmarks(ctx, "shop")
	un("list benchmarks", err)
	un("delete benchmark", s.DeleteBenchmark(ctx, "shop", "x"))
	un("create experiment", s.CreateExperiment(ctx, SampleExperiment("shop", "x1", T0)))
	_, err = s.GetExperiment(ctx, "shop", "x1")
	un("get experiment", err)
	_, err = s.ListExperiments(ctx, "shop", quality.ExperimentFilter{})
	un("list experiments", err)
	un("update experiment", s.UpdateExperiment(ctx, SampleExperiment("shop", "x1", T0)))
	un("delete experiment", s.DeleteExperiment(ctx, "shop", "x1"))
	un("create run", s.CreateRun(ctx, SampleRun("shop", "r2", T0)))
	_, err = s.GetRun(ctx, "shop", "r1")
	un("get run", err)
	_, err = s.ListRuns(ctx, "shop", quality.RunFilter{})
	un("list runs", err)
	_, err = s.UpdateRun(ctx, "shop", "r1", quality.RunUpdate{Status: quality.RunRunning})
	un("update run", err)
	un("delete run", s.DeleteRun(ctx, "shop", "r1"))
	un("put replay", s.PutReplay(ctx, SampleReplay("r1", "c1", "base", T0)))
	_, err = s.GetReplay(ctx, "r1", "c1", "base")
	un("get replay", err)
	_, err = s.ListReplays(ctx, "r1")
	un("list replays", err)
	un("put eval", s.PutEval(ctx, SampleEval("shop", "e", 1, T0)))
	_, err = s.GetEval(ctx, "shop", "e", 0)
	un("get eval", err)
	_, err = s.ListEvals(ctx, "shop")
	un("list evals", err)
	un("delete eval", s.DeleteEval(ctx, "shop", "e"))
	un("put grade", s.PutGrade(ctx, SampleGrade("shop", "e", 1, "s1", 5, T0)))
	_, err = s.ListGrades(ctx, "shop", "e", quality.GradeFilter{})
	un("list grades", err)

	// nothing was written
	got, err := s.GetRun(context.Background(), "shop", "r1")
	require.NoError(t, err)
	assert.Equal(t, quality.RunPlanned, got.Status)
}

// Eight writers moving one run at once from planned: exactly one moves it.
func testConcurrent(t *testing.T, s quality.Store) {
	ctx := context.Background()
	require.NoError(t, s.CreateRun(ctx, SampleRun("shop", "r1", T0)))
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		moved int
	)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			at := T0.Add(time.Duration(i) * time.Second)
			_, err := s.UpdateRun(ctx, "shop", "r1", quality.RunUpdate{From: []quality.RunStatus{quality.RunPlanned}, Status: quality.RunRunning, StartedAt: &at})
			if err == nil {
				mu.Lock()
				moved++
				mu.Unlock()
				return
			}
			assert.True(t, domain.HasCode(err, quality.CodeRunStatus), "writer %d: %v", i, err)
		}()
	}
	wg.Wait()
	assert.Equal(t, 1, moved)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.NoError(t, s.PutReplay(ctx, SampleReplay("r1", fmt.Sprintf("c%d", i%2), "base", T0)))
		}()
	}
	wg.Wait()
	rs, err := s.ListReplays(ctx, "r1")
	require.NoError(t, err)
	assert.Len(t, rs, 2, "concurrent upserts of two cells")
}

// Every move of a run's status, from each status to each other: the store
// admits exactly the lifecycle's (planned → running | failed | cancelled,
// running → done | failed | cancelled; done, failed and cancelled are
// over), each refusal conflict.quality_run_status with the run unchanged.
func testRunMoves(t *testing.T, s quality.Store) {
	ctx := context.Background()
	all := []quality.RunStatus{quality.RunPlanned, quality.RunRunning, quality.RunDone, quality.RunFailed, quality.RunCancelled}
	allowed := map[quality.RunStatus][]quality.RunStatus{
		quality.RunPlanned: {quality.RunRunning, quality.RunFailed, quality.RunCancelled},
		quality.RunRunning: {quality.RunDone, quality.RunFailed, quality.RunCancelled},
	}
	// the path from planned to each status
	path := map[quality.RunStatus][]quality.RunStatus{
		quality.RunPlanned:   nil,
		quality.RunRunning:   {quality.RunRunning},
		quality.RunDone:      {quality.RunRunning, quality.RunDone},
		quality.RunFailed:    {quality.RunFailed},
		quality.RunCancelled: {quality.RunCancelled},
	}
	n := 0
	for _, from := range all {
		for _, to := range all {
			if from == to {
				continue
			}
			n++
			id := fmt.Sprintf("r%02d", n)
			require.NoError(t, s.CreateRun(ctx, SampleRun("shop", id, T0)))
			for _, step := range path[from] {
				_, err := s.UpdateRun(ctx, "shop", id, quality.RunUpdate{Status: step})
				require.NoError(t, err, "%s: to %s on the way to %s", id, step, from)
			}
			_, err := s.UpdateRun(ctx, "shop", id, quality.RunUpdate{Status: to})
			got, rerr := s.GetRun(ctx, "shop", id)
			require.NoError(t, rerr)
			if slices.Contains(allowed[from], to) {
				assert.NoError(t, err, "%s → %s", from, to)
				assert.Equal(t, to, got.Status, "%s → %s", from, to)
				continue
			}
			assert.True(t, domain.HasCode(err, quality.CodeRunStatus), "%s → %s: %v", from, to, err)
			assert.Equal(t, from, got.Status, "%s → %s refused, the run unchanged", from, to)
		}
	}
}

// RunDown runs the scenario of a store that cannot be reached, on every
// store: open gives a fresh store and what takes it down (the memory
// store's Unavailable, a closed database, a closed pool). A store that is
// down answers every call unavailable and retryable, never internal: the
// caller may try again, and the edge answers 503, not 500.
func RunDown(t *testing.T, open func(t *testing.T) (s quality.Store, down func())) {
	t.Run("DownIsUnavailable", func(t *testing.T) {
		s, down := open(t)
		ctx := context.Background()
		createCase(t, s, SampleCase("shop", "c1", T0))
		require.NoError(t, s.CreateRun(ctx, SampleRun("shop", "r1", T0)))
		down()
		un := func(op string, err error) {
			t.Helper()
			assert.True(t, domain.HasCode(err, "unavailable"), "%s: %v", op, err)
			assert.True(t, domain.IsRetryable(err), "%s is retryable: %v", op, err)
		}
		un("CreateCase", s.CreateCase(ctx, SampleCase("shop", "c2", T0)))
		_, err := s.GetCase(ctx, "shop", "c1")
		un("GetCase", err)
		_, err = s.ListCases(ctx, "shop", quality.CaseFilter{})
		un("ListCases", err)
		_, err = s.SetCaseMarks(ctx, "shop", "c1", quality.CaseMarks{})
		un("SetCaseMarks", err)
		un("DeleteCase", s.DeleteCase(ctx, "shop", "c1"))
		_, err = s.CasesWithPrefix(ctx, "shop", "d1")
		un("CasesWithPrefix", err)
		_, _, err = s.CaseAt(ctx, "shop", "s1", 12)
		un("CaseAt", err)
		un("PutBenchmark", s.PutBenchmark(ctx, quality.Benchmark{App: "shop", Name: "x", UpdatedAt: T0}))
		_, err = s.GetBenchmark(ctx, "shop", "x")
		un("GetBenchmark", err)
		_, err = s.ListBenchmarks(ctx, "shop")
		un("ListBenchmarks", err)
		un("DeleteBenchmark", s.DeleteBenchmark(ctx, "shop", "x"))
		un("CreateExperiment", s.CreateExperiment(ctx, SampleExperiment("shop", "x1", T0)))
		_, err = s.GetExperiment(ctx, "shop", "x1")
		un("GetExperiment", err)
		_, err = s.ListExperiments(ctx, "shop", quality.ExperimentFilter{})
		un("ListExperiments", err)
		un("UpdateExperiment", s.UpdateExperiment(ctx, SampleExperiment("shop", "x1", T0)))
		un("DeleteExperiment", s.DeleteExperiment(ctx, "shop", "x1"))
		un("CreateRun", s.CreateRun(ctx, SampleRun("shop", "r2", T0)))
		_, err = s.GetRun(ctx, "shop", "r1")
		un("GetRun", err)
		_, err = s.ListRuns(ctx, "shop", quality.RunFilter{})
		un("ListRuns", err)
		_, err = s.UpdateRun(ctx, "shop", "r1", quality.RunUpdate{Status: quality.RunRunning})
		un("UpdateRun", err)
		un("DeleteRun", s.DeleteRun(ctx, "shop", "r1"))
		un("PutReplay", s.PutReplay(ctx, SampleReplay("r1", "c1", "base", T0)))
		_, err = s.GetReplay(ctx, "r1", "c1", "base")
		un("GetReplay", err)
		_, err = s.ListReplays(ctx, "r1")
		un("ListReplays", err)
		un("PutEval", s.PutEval(ctx, SampleEval("shop", "e", 1, T0)))
		_, err = s.GetEval(ctx, "shop", "e", 0)
		un("GetEval", err)
		_, err = s.ListEvals(ctx, "shop")
		un("ListEvals", err)
		un("DeleteEval", s.DeleteEval(ctx, "shop", "e"))
		un("PutGrade", s.PutGrade(ctx, SampleGrade("shop", "e", 1, "s1", 5, T0)))
		_, err = s.ListGrades(ctx, "shop", "e", quality.GradeFilter{})
		un("ListGrades", err)
		un("PutMonitor", s.PutMonitor(ctx, SampleMonitor("shop", "m1", T0)))
		_, err = s.GetMonitor(ctx, "shop", "m1")
		un("GetMonitor", err)
		_, err = s.ListMonitors(ctx, "shop")
		un("ListMonitors", err)
		un("DeleteMonitor", s.DeleteMonitor(ctx, "shop", "m1"))
		un("OpenFollow", s.OpenFollow(ctx, SampleFollow("shop", "s1", T0)))
		_, err = s.GetFollow(ctx, "s1")
		un("GetFollow", err)
		_, err = s.ClaimFollows(ctx, "n1", T0, T0.Add(time.Minute), 10)
		un("ClaimFollows", err)
		un("SaveFollow", s.SaveFollow(ctx, "n1", SampleFollow("shop", "s1", T0)))
		_, err = s.CloseFollow(ctx, "s1", T0)
		un("CloseFollow", err)
		un("DeleteFollow", s.DeleteFollow(ctx, "s1"))
		_, err = s.AddMatch(ctx, SampleMatch("shop", "m1", "e", "s1", 5, T0))
		un("AddMatch", err)
		un("UpdateMatch", s.UpdateMatch(ctx, SampleMatch("shop", "m1", "e", "s1", 5, T0)))
		_, err = s.ListMatches(ctx, "shop", quality.MatchFilter{})
		un("ListMatches", err)
		_, err = s.ClaimDue(ctx, "n1", T0, T0.Add(time.Minute), 10)
		un("ClaimDue", err)
		un("AddCounts", s.AddCounts(ctx, "shop", "m1", T0.Truncate(time.Hour), quality.Counts{Matched: 1}))
		_, err = s.ListCounts(ctx, "shop", "m1", T0, T0.Add(time.Hour))
		un("ListCounts", err)
	})
}

// An instant with a sub-microsecond part is read back to the microsecond,
// the finest time Postgres keeps, by every store: in a record's time, in the
// ones nested in its document, and in a pointer's. The part is below half a
// microsecond, so cutting and rounding agree.
func testInstantsReadBackToTheMicrosecond(t *testing.T, s quality.Store) {
	ctx := context.Background()
	fine := T0.Add(400 * time.Nanosecond)
	c := SampleCase("shop", "c1", fine)
	createCase(t, s, c)
	got, err := s.GetCase(ctx, "shop", "c1")
	require.NoError(t, err)
	assert.Equal(t, T0, got.CreatedAt, "case created_at")
	require.NotEmpty(t, got.Grades)
	assert.Equal(t, T0, got.Grades[0].MatchedAt, "a grade's matched_at, nested in the case")
	assert.Equal(t, T0, got.Grades[0].At, "a grade's at, nested in the case")

	r := SampleRun("shop", "r1", fine)
	require.NoError(t, s.CreateRun(ctx, r))
	done := fine.Add(time.Second)
	up, err := s.UpdateRun(ctx, "shop", "r1", quality.RunUpdate{DoneAt: &done})
	require.NoError(t, err)
	require.NotNil(t, up.DoneAt)
	assert.Equal(t, T0.Add(time.Second), *up.DoneAt, "done_at, through a pointer")
	gr, err := s.GetRun(ctx, "shop", "r1")
	require.NoError(t, err)
	assert.Equal(t, T0, gr.CreatedAt, "run created_at")
	assert.Equal(t, T0.Add(time.Second), *gr.DoneAt, "done_at read")

	e := SampleExperiment("shop", "x1", fine)
	require.NoError(t, s.CreateExperiment(ctx, e))
	ge, err := s.GetExperiment(ctx, "shop", "x1")
	require.NoError(t, err)
	assert.Equal(t, T0, ge.CreatedAt, "experiment created_at")
}

// A time a read is bounded by is cut the way a stored time is. A value
// written at an instant X with a sub-microsecond part is kept at X cut, so a
// read "up to and including X" (the bound X + 1ns, as the views say it) and
// a read "from X" (the bound X itself) hold it on every store; a read
// "before X" holds what came before. The grades' and the matches' Until, the
// counters' until, and the due and lease checks at an uncut now are the
// bounds.
func testBoundsAreCutLikeStoredTimes(t *testing.T, s quality.Store) {
	ctx := context.Background()
	x := T0.Add(time.Hour + 400*time.Nanosecond)
	cut := x.Truncate(time.Microsecond)
	require.NoError(t, s.PutEval(ctx, SampleEval("shop", "asks-first", 1, T0)))
	require.NoError(t, s.PutGrade(ctx, SampleGrade("shop", "asks-first", 1, "s1", 5, x)))
	grades := func(f quality.GradeFilter) int {
		t.Helper()
		gs, err := s.ListGrades(ctx, "shop", "asks-first", f)
		require.NoError(t, err)
		return len(gs)
	}
	assert.Equal(t, 1, grades(quality.GradeFilter{Since: x, Until: x.Add(time.Nanosecond)}), "a grade at X is in [X, X+1ns)")
	assert.Equal(t, 1, grades(quality.GradeFilter{Since: cut, Until: cut.Add(time.Microsecond)}), "and in the cut bounds")
	assert.Equal(t, 0, grades(quality.GradeFilter{Since: x.Add(time.Microsecond)}), "not from a microsecond later")
	assert.Equal(t, 0, grades(quality.GradeFilter{Until: cut}), "not before X cut")

	m := SampleMatch("shop", "m1", "asks-first", "s1", 5, x)
	ok, err := s.AddMatch(ctx, m)
	require.NoError(t, err)
	require.True(t, ok)
	matches := func(f quality.MatchFilter) int {
		t.Helper()
		ms, err := s.ListMatches(ctx, "shop", f)
		require.NoError(t, err)
		return len(ms)
	}
	assert.Equal(t, 1, matches(quality.MatchFilter{Since: x, Until: x.Add(time.Nanosecond)}), "a match at X is in [X, X+1ns)")
	assert.Equal(t, 0, matches(quality.MatchFilter{Until: cut}), "not before X cut")

	// counters: an hour is read by its start, before the hour after it
	h := x.Truncate(time.Hour)
	require.NoError(t, s.AddCounts(ctx, "shop", "m1", h, quality.Counts{Matched: 1}))
	cs, err := s.ListCounts(ctx, "shop", "m1", h.Add(-time.Nanosecond), h.Add(time.Nanosecond))
	require.NoError(t, err)
	assert.Len(t, cs, 1, "the hour starting at H is in [H-1ns, H+1ns)")
	cs, err = s.ListCounts(ctx, "shop", "m1", h.Add(time.Microsecond), time.Time{})
	require.NoError(t, err)
	assert.Len(t, cs, 0, "and not from H+1us")

	// a due match is claimed at a now with the same sub-microsecond part as its due time
	due := x
	d := SampleMatch("shop", "m1", "asks-first", "s2", 5, T0)
	d.DueAt = &due
	_, err = s.AddMatch(ctx, d)
	require.NoError(t, err)
	got, err := s.ClaimDue(ctx, "n1", x, x.Add(time.Minute), 0)
	require.NoError(t, err)
	require.Len(t, got, 1, "due at X is due at X")
	// and its lease holds against another node at the same instant, and ends at its cut time
	again, err := s.ClaimDue(ctx, "n2", x, x.Add(time.Hour), 0)
	require.NoError(t, err)
	assert.Empty(t, again, "n1's lease holds at X")
	taken, err := s.ClaimDue(ctx, "n2", x.Add(time.Minute), x.Add(time.Hour), 0)
	require.NoError(t, err)
	assert.Len(t, taken, 1, "and is over at its end, X + 1m")
}
