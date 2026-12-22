package quality_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	evalmem "github.com/loaapp/arbor/module/quality/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

// spyHost is the fake host with what the run asked of it written down: the
// replays it started (how, and with what spec), the given items posted in
// order, and a hook before each import, each archive and each purge.
type spyHost struct {
	*fakeHost

	mu        sync.Mutex
	how       []string // "import", "fork" or "open", in start order
	specs     []quality.SessionSpec
	posted    []string
	refuse    map[string]error // a given item's text the host refuses to post
	imports   int
	onImport  func(n int)
	importErr map[int]error // the n-th import refused
	onArchive func(session string)
	onPurge   func(session string)
}

func newSpyHost() *spyHost { return &spyHost{fakeHost: newFakeHost()} }

func (s *spyHost) record(how string, spec quality.SessionSpec) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.how = append(s.how, how)
	s.specs = append(s.specs, spec)
}

func (s *spyHost) Import(ctx context.Context, spec quality.SessionSpec, file []byte) (quality.Started, error) {
	s.mu.Lock()
	s.imports++
	n, hook, refused := s.imports, s.onImport, s.importErr[s.imports]
	s.mu.Unlock()
	if hook != nil {
		hook(n)
	}
	s.record("import", spec)
	if refused != nil {
		return quality.Started{}, refused
	}
	return s.fakeHost.Import(ctx, spec, file)
}

func (s *spyHost) Fork(ctx context.Context, spec quality.SessionSpec) (quality.Started, error) {
	s.record("fork", spec)
	return s.fakeHost.Fork(ctx, spec)
}

func (s *spyHost) Open(ctx context.Context, spec quality.SessionSpec) (quality.Started, error) {
	s.record("open", spec)
	return s.fakeHost.Open(ctx, spec)
}

func (s *spyHost) Post(ctx context.Context, session string, item quality.Given) error {
	var p struct{ Text string }
	_ = json.Unmarshal(item.Payload, &p)
	s.mu.Lock()
	s.posted = append(s.posted, p.Text)
	refused := s.refuse[p.Text]
	s.mu.Unlock()
	if refused != nil {
		return refused
	}
	return s.fakeHost.Post(ctx, session, item)
}

func (s *spyHost) Archive(ctx context.Context, session string) error {
	s.mu.Lock()
	hook := s.onArchive
	s.mu.Unlock()
	if hook != nil {
		hook(session)
	}
	return s.fakeHost.Archive(ctx, session)
}

func (s *spyHost) Purge(ctx context.Context, session string) error {
	s.mu.Lock()
	hook := s.onPurge
	s.mu.Unlock()
	if hook != nil {
		hook(session)
	}
	return s.fakeHost.Purge(ctx, session)
}

// newSpyFixture is the module over a spy host, its loop running.
func newSpyFixture(t *testing.T, s *spyHost, store *evalmem.Store) *runFixture {
	t.Helper()
	return newSpyFixtureOn(t, s, store, nil)
}

// newSpyFixtureOn is newSpyFixture over a blob store of its own (a node
// that boots again over the same prefixes), nil a fresh one.
func newSpyFixtureOn(t *testing.T, s *spyHost, store *evalmem.Store, blobs *memory.ArtifactStore) *runFixture {
	t.Helper()
	f := newFixture(t)
	if store != nil {
		f.store = store
		_ = store.PutBenchmark(context.Background(), quality.Benchmark{App: "shop", Name: "smoke", Bands: quality.DefaultBands(), UpdatedAt: T0})
	}
	if blobs != nil {
		f.blobs = blobs
	}
	rf := &runFixture{fixture: f, host: s.fakeHost, after: func(_ time.Duration) <-chan time.Time { return nil }}
	m, err := quality.New(quality.Deps{Store: f.store, Blobs: f.blobs, Archiver: f.arch, Host: s, Node: "n1",
		Clock: &clock{t: T0}, IDs: &ids{}, After: func(d time.Duration) <-chan time.Time { return rf.after(d) }})
	require.NoError(t, err)
	f.m = m
	rf.start(t)
	return rf
}

// runOne plans and starts a run of cases under arms (the first the
// baseline) and waits for it to settle.
func runOne(t *testing.T, f *runFixture, policy quality.Policy, cases []string, arms ...quality.Arm) quality.Run {
	t.Helper()
	ctx := context.Background()
	r, err := planRun(t, f, quality.Run{Cases: cases, Arms: arms, Policy: policy})
	require.NoError(t, err)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	settle(t, f.m, r.ID)
	got, err := f.m.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	return got
}

// H2: a cell's replay is the case's prefix imported (a case cut from a
// session), a fresh open (a fresh case, in its partition), on the
// arm's revision with its overlay, the case's intercepts, seed and
// scenario, marked with the run, the case and the arm.
func TestVerify_AReplayCarriesItsCaseAndArm(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	f := newSpyFixture(t, h, nil)
	seed := int64(42)
	stub := domain.Intercept{Cutpoint: "tool:lookup", Mode: domain.InterceptStub, Values: []json.RawMessage{json.RawMessage(`{"ok":true}`)}}
	cutCase, err := f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "cut", Origin: quality.Origin{Session: "s1", At: 12},
		Intercepts: []domain.Intercept{stub}, Seed: &seed, Scenario: "asks twice", Until: quality.Until{Kind: quality.UntilReply}})
	require.NoError(t, err)
	freshCase, err := f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "fresh", Origin: quality.Origin{Partition: "p1"},
		Feed: quality.Feed{Items: []json.RawMessage{reply("hi")}}, Until: quality.Until{Kind: quality.UntilReply}})
	require.NoError(t, err)
	overlay := domain.Overlay{"prompt.style": json.RawMessage(`{"text":"brief"}`)}
	v := quality.Arm{Name: "c1", Candidate: "c1", Revision: 3, Overlay: overlay}
	run := runOne(t, f, quality.Policy{Keep: true}, []string{cutCase.ID, freshCase.ID}, v)
	require.Equal(t, quality.RunDone, run.Status, "%+v", run)

	h.mu.Lock()
	defer h.mu.Unlock()
	require.Len(t, h.specs, 2)
	byCase := map[string]int{}
	for i, s := range h.specs {
		byCase[s.Labels["quality.case"]] = i
		assert.Equal(t, map[string]string{"quality.run": run.ID, "quality.case": s.Labels["quality.case"], "quality.arm": v.Name}, s.Labels, "the run's marks")
		assert.Equal(t, "shop", s.App)
		assert.Equal(t, quality.Base{Revision: 3}, s.Base, "the arm's revision")
		assert.Equal(t, overlay, s.Overlay, "the arm's overlay")
	}
	cut, fresh := h.specs[byCase[cutCase.ID]], h.specs[byCase[freshCase.ID]]
	assert.Equal(t, "import", h.how[byCase[cutCase.ID]], "a case cut from a session imports its prefix")
	assert.Equal(t, []domain.Intercept{stub}, cut.Intercepts)
	require.NotNil(t, cut.Seed)
	assert.Equal(t, int64(42), *cut.Seed)
	assert.Equal(t, "asks twice", cut.Scenario)
	assert.Empty(t, cut.Session, "an import names no live session")
	assert.Equal(t, "open", h.how[byCase[freshCase.ID]], "a fresh case opens a fresh replay")
	assert.Equal(t, "p1", fresh.Partition, "in the case's partition")
	assert.Nil(t, fresh.Seed)
}

// H4: the step cap behind reply and turn is the case's own count, else the
// policy's backstop, else DefaultBackstop.
func TestVerify_ThePolicysBackstop(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		until    quality.Until
		backstop int64
		want     int64
	}{
		"reply, the policy's":  {quality.Until{Kind: quality.UntilReply}, 3, 3},
		"turn, the policy's":   {quality.Until{Kind: quality.UntilTurn}, 5, 5},
		"reply, its own first": {quality.Until{Kind: quality.UntilReply, Steps: 2}, 5, 2},
		"reply, the default":   {quality.Until{Kind: quality.UntilReply}, 0, quality.DefaultBackstop},
		"rest has no cap":      {quality.Until{Kind: quality.UntilRest}, 5, 0},
		"steps is its own cap": {quality.Until{Kind: quality.UntilSteps, Steps: 1}, 5, 1},
		"close has no cap":     {quality.Until{Kind: quality.UntilClose}, 5, 0},
	} {
		t.Run(name, func(t *testing.T) {
			h := newSpyHost()
			f := newSpyFixture(t, h, nil)
			c := quality.Case{Name: "c", Origin: quality.Origin{Session: "s1", At: 12}, Until: tc.until}
			if tc.until.Kind == quality.UntilClose {
				c = quality.Case{Name: "c", Feed: quality.Feed{Items: []json.RawMessage{json.RawMessage(`"bye"`)}}, Until: tc.until}
			}
			got, err := f.m.CreateCase(ctx, "shop", "ops", smoke, c)
			require.NoError(t, err)
			base, _ := twoArms(t, f)
			runOne(t, f, quality.Policy{Backstop: tc.backstop}, []string{got.ID}, base)
			h.mu.Lock()
			defer h.mu.Unlock()
			require.Len(t, h.specs, 1)
			assert.Equal(t, tc.want, h.specs[0].Until.Steps)
		})
	}
}

// H6: a case's replays are purged only once every cell of the case is
// graded (archived), and each purged replay keeps its grades and its
// compare.
func TestVerify_ACasesReplaysArePurgedOnceItsCellsAreScored(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	f := newSpyFixture(t, h, nil)
	var early []string
	h.onPurge = func(session string) {
		h.fakeHost.mu.Lock()
		defer h.fakeHost.mu.Unlock()
		caseID := h.replays[session].spec.Labels["quality.case"]
		for id, tr := range h.replays {
			if tr.spec.Labels["quality.case"] == caseID && !slices.Contains(h.archived, id) {
				early = append(early, session+" before "+id+" was scored")
			}
		}
	}
	c1, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	c2, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("two", 14))
	require.NoError(t, err)
	shipsEval(t, f)
	base, brief := twoArms(t, f)
	run := runOne(t, f, quality.Policy{}, []string{c1.ID, c2.ID}, base, brief)
	require.Equal(t, quality.RunDone, run.Status)
	assert.Empty(t, early)
	assert.Equal(t, 4, h.count(&h.purged))
	results, err := f.m.Replays(ctx, "shop", run.ID)
	require.NoError(t, err)
	for _, res := range results {
		assert.Empty(t, res.Session)
		assert.NotEmpty(t, res.Grades, "the grades stay")
		if res.Arm == brief.Name {
			assert.NotEmpty(t, res.Compare, "the compare stays")
		}
	}
}

// H7: a cell whose prefix is gone is a failed replay with the error as
// its end reason; the run goes on to done, its summary counting the failed
// cell.
func TestVerify_ACellThatCannotStartForItsCase(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	f := newSpyFixture(t, h, nil)
	gone, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("gone", 12))
	require.NoError(t, err)
	_, err = f.blobs.Delete(ctx, quality.Home("shop"), "art_"+gone.Origin.Prefix)
	require.NoError(t, err)
	ok, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("ok", 16))
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	run := runOne(t, f, quality.Policy{}, []string{gone.ID, ok.ID}, base)
	require.Equal(t, quality.RunDone, run.Status, "%+v", run)

	res, err := f.m.Replay(ctx, "shop", run.ID, gone.ID, base.Name)
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.True(t, strings.HasPrefix(res.EndReason, quality.CodePrefixNotFound+": "), "%q", res.EndReason)
	res, err = f.m.Replay(ctx, "shop", run.ID, ok.ID, base.Name)
	require.NoError(t, err)
	assert.False(t, res.Failed)
	h.mu.Lock()
	assert.Len(t, h.specs, 1, "only the case that could start had a replay")
	h.mu.Unlock()
	s := summaryOf(t, run)
	assert.Equal(t, 2, s.Done)
	assert.Equal(t, 1, s.Arms[0].Failed)
	assert.False(t, s.OK())
}

// H8: a probe's fork is fed its origin's later inputs, one at a time at
// rest, until the record is spent; a given feed's items are posted in the
// order the case lists them.
func TestVerify_TheFeeds(t *testing.T) {
	ctx := context.Background()
	t.Run("recorded on a probe's fork", func(t *testing.T) {
		h := newSpyHost()
		h.inputs["s1"] = 2
		f := newSpyFixture(t, h, nil)
		code, out, err := serve(t, f.m, http.MethodPost, "/probes", `{"session":"s1","at":12,"until":{"kind":"rest"}}`)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, code, "%v", out)
		result := out["replay"].(map[string]any)
		assert.Equal(t, quality.UntilMet, result["until"])
		assert.Equal(t, float64(6), result["meter"].(map[string]any)["steps"], "its own turn and one per input fed: %v", result)
		h.fakeHost.mu.Lock()
		defer h.fakeHost.mu.Unlock()
		for _, tr := range h.replays {
			assert.Equal(t, 2, tr.fed, "both of the origin's later inputs")
		}
	})
	t.Run("given, in order", func(t *testing.T) {
		h := newSpyHost()
		f := newSpyFixture(t, h, nil)
		var items []json.RawMessage
		for _, it := range []string{"one", "two", "three"} {
			items = append(items, json.RawMessage(`"`+it+`"`))
		}
		c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "given", Feed: quality.Feed{Items: items}, Until: quality.Until{Kind: quality.UntilRest}})
		require.NoError(t, err)
		base, _ := twoArms(t, f)
		run := runOne(t, f, quality.Policy{}, []string{c.ID}, base)
		require.Equal(t, quality.RunDone, run.Status)
		h.mu.Lock()
		assert.Equal(t, []string{"one", "two", "three"}, h.posted)
		h.mu.Unlock()
		res, err := f.m.Replay(ctx, "shop", run.ID, c.ID, base.Name)
		require.NoError(t, err)
		assert.Equal(t, 3, res.Fed)
		assert.Equal(t, quality.UntilMet, res.Until)
	})
}

// H9: the summary is written as the cells come in: while the second cell
// runs, the run's summary counts the first; once done it counts both, and
// a run whose every cell ran is OK.
func TestVerify_TheSummaryIsWrittenAsCellsComeIn(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	h.onImport = func(n int) {
		if n == 2 {
			h.setHold(true)
		}
	}
	f := newSpyFixture(t, h, nil)
	c1, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	c2, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("two", 14))
	require.NoError(t, err)
	e := shipsEval(t, f)
	base, _ := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{c1.ID, c2.ID}, Arms: []quality.Arm{base}, Policy: quality.Policy{Parallel: 1}})
	require.NoError(t, err)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	<-h.started
	<-h.started // the second cell's replay stands, its turn held
	mid, err := f.m.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunRunning, mid.Status)
	s := summaryOf(t, mid)
	assert.Equal(t, 2, s.Cells)
	assert.Equal(t, 1, s.Done, "the first cell, graded")
	require.Len(t, s.Replays, 1)
	assert.Equal(t, c1.ID, s.Replays[0].Case)
	require.Len(t, s.Replays[0].Grades, 1)
	assert.Equal(t, "ships", s.Replays[0].Grades[0].Eval)
	assert.Equal(t, 1.0, *s.Replays[0].Grades[0].Value)
	assert.Equal(t, quality.UntilMet, s.Replays[0].Until)
	assert.Equal(t, quality.EndUntil, s.Replays[0].EndReason)
	h.release()
	settle(t, f.m, r.ID)
	done, err := f.m.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	require.Equal(t, quality.RunDone, done.Status)
	s = summaryOf(t, done)
	assert.Equal(t, 2, s.Done)
	assert.Equal(t, quality.ArmSummary{Arm: base.Name, Revision: 7, Baseline: true, Cells: 2, Done: 2, CostMicros: 300, CostSpread: &quality.CostSpread{Min: 150, Max: 150}, Steps: 4, Score: ptr(1.0), Graded: 2,
		Evals: []quality.EvalSummary{{Eval: "ships", Version: e.Version, Count: 2, Mean: 1}}}, s.Arms[0])
	assert.True(t, s.OK(), "every cell ran")
}

// H10: a node that boots resumes only the runs whose node is its own: a
// run another node was running stays as it is.
func TestVerify_AnotherNodesRunIsNotResumed(t *testing.T) {
	ctx := context.Background()
	store := evalmem.New()
	h := newSpyHost()
	setup := newSpyFixture(t, h, store)
	c, err := setup.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	base, _ := twoArms(t, setup)
	r, err := planRun(t, setup, quality.Run{Cases: []string{c.ID}, Arms: []quality.Arm{base}})
	require.NoError(t, err)
	other, start := "n2", T0
	_, err = store.UpdateRun(ctx, "shop", r.ID, quality.RunUpdate{From: []quality.RunStatus{quality.RunPlanned}, Status: quality.RunRunning, Node: &other, StartedAt: &start})
	require.NoError(t, err)

	boot := newSpyFixture(t, h, store)
	<-boot.m.Ready()
	select {
	case <-boot.m.Settled(r.ID):
	default:
		t.Fatal("a run of another node's executes here")
	}
	got, err := store.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunRunning, got.Status)
	assert.Equal(t, "n2", got.Node)
	h.mu.Lock()
	assert.Empty(t, h.specs, "no replay started")
	h.mu.Unlock()
}

// F10: a run's replays through the routes, under its benchmark: the list by
// case, then arm, and the run.
func TestVerify_ReplaysThroughTheRoutes(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	f := newSpyFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	base, brief := twoArms(t, f)
	shipsEval(t, f)
	run := runOne(t, f, quality.Policy{}, []string{c.ID}, brief, base)
	code, list, err := serve(t, f.m, http.MethodGet, "/benchmarks/smoke/runs/"+run.ID+"/replays", "")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)
	items := list["items"].([]any)
	require.Len(t, items, 2)
	var got []string
	for _, it := range items {
		got = append(got, it.(map[string]any)["arm"].(string))
		assert.NotEmpty(t, it.(map[string]any)["grades"])
	}
	want := []string{base.Name, brief.Name}
	slices.Sort(want)
	assert.Equal(t, want, got, "by case, then arm")
	code, one, err := serve(t, f.m, http.MethodGet, "/benchmarks/smoke/runs/"+run.ID, "")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, run.ID, one["id"])
	assert.Equal(t, "done", one["status"])
}

// F4: a case naming a prefix only another app holds is refused (the
// prefix is the app's, in its own home).
func TestVerify_APrefixIsTheAppsOwn(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	theirs, err := f.m.CreateCase(ctx, "bank", "ops", smoke, cut("theirs", "b1", 9))
	require.NoError(t, err)
	_, err = f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "mine", Origin: quality.Origin{Prefix: theirs.Origin.Prefix}})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Equal(t, "origin.prefix", domain.As(err).Details[0].Field)
	_, err = f.m.Prefix(ctx, "shop", theirs.Origin.Prefix)
	assert.True(t, domain.HasCode(err, quality.CodePrefixNotFound), "%v", err)
	got, err := f.m.Prefix(ctx, "bank", theirs.Origin.Prefix)
	require.NoError(t, err)
	assert.Equal(t, []byte("archive of bank to 9"), got)
}

// F8: an experiment's cases and evals are the app's: another app's case or
// eval, named by its id, is refused with a detail per field.
func TestVerify_AnExperimentsCasesAndEvalsAreTheApps(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	mine, err := f.m.CreateCase(ctx, "shop", "ops", smoke, fresh("mine"))
	require.NoError(t, err)
	theirs, err := f.m.CreateCase(ctx, "bank", "ops", smoke, fresh("theirs"))
	require.NoError(t, err)
	_, err = f.m.PutEval(ctx, "bank", "ops", "ships", quality.EvalBody{Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"front"}}}`)})
	require.NoError(t, err)
	_, err = f.m.NewExperiment(ctx, "shop", "ops", quality.ExperimentBody{Question: "q", Cases: []string{mine.ID, theirs.ID}, Evals: []string{"ships"}})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Equal(t, []string{"evals[0]", "cases[1]"}, detailFields(err))
	es, err := f.m.ListExperiments(ctx, "shop", "")
	require.NoError(t, err)
	assert.Empty(t, es, "nothing written")
}
