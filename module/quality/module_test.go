package quality_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/match"
	evalmem "github.com/loaapp/arbor/module/quality/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(time.Second)
	return c.t
}

type ids struct {
	mu sync.Mutex
	n  int
}

func (g *ids) NewID() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	return fmt.Sprintf("id%03d", g.n)
}

// archiver is a node of sessions by id, each of an app with a head: the
// file of a session up to a position is a fixed text naming the app and the
// position (the same bytes for one app at one position, from any session),
// and every call is counted.
type archiver struct {
	mu       sync.Mutex
	sessions map[string]struct {
		app  string
		head int64
	}
	calls int
	err   error
}

func (a *archiver) Archive(_ context.Context, session string, at int64) (quality.Captured, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	if a.err != nil {
		return quality.Captured{}, a.err
	}
	s, ok := a.sessions[session]
	if !ok {
		return quality.Captured{}, domain.NotFound("session", session)
	}
	if at == 0 {
		at = s.head
	}
	if at > s.head {
		return quality.Captured{}, domain.Invalid("head is past the session's")
	}
	return quality.Captured{App: s.app, Head: at, Data: []byte(fmt.Sprintf("archive of %s to %d", s.app, at))}, nil
}

func (a *archiver) Calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

type fixture struct {
	m     *quality.Module
	store *evalmem.Store
	blobs *memory.ArtifactStore
	arch  *archiver
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{store: evalmem.New(), blobs: memory.NewArtifactStore(), arch: &archiver{sessions: map[string]struct {
		app  string
		head int64
	}{"s1": {"shop", 20}, "s2": {"shop", 20}, "b1": {"bank", 9}}}}
	m, err := quality.New(quality.Deps{Store: f.store, Blobs: f.blobs, Archiver: f.arch, Clock: &clock{t: time.Date(2026, 10, 21, 9, 0, 0, 0, time.UTC)}, IDs: &ids{}})
	require.NoError(t, err)
	f.m = m
	for _, app := range []string{"shop", "bank"} {
		require.NoError(t, f.store.PutBenchmark(context.Background(), quality.Benchmark{App: app, Name: "smoke", Bands: quality.DefaultBands(), UpdatedAt: T0}))
	}
	return f
}

// smoke is the benchmark every fixture's app has: the owner its cases are
// cut into.
var smoke = quality.Owner{Benchmark: "smoke"}

func reply(text string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"text": text})
	return b
}

// a case cut from a session at a position
func cut(name, session string, at int64) quality.Case {
	return quality.Case{Name: name, Origin: quality.Origin{Session: session, At: at}}
}

// a fresh start fed one message
func fresh(name string) quality.Case {
	return quality.Case{Name: name, Feed: quality.Feed{Items: []json.RawMessage{reply("hello")}}}
}

func TestTheModule(t *testing.T) {
	f := newFixture(t)
	moduletest.Run(t, f.m, moduletest.Spec{})
}

// Quality is the operator's: no bundle declares it (null passes, as
// for schedules, and pins nothing).
func TestNoBundleDeclaresIt(t *testing.T) {
	f := newFixture(t)
	d, err := f.m.Declare(nil)
	require.NoError(t, err)
	assert.JSONEq(t, `null`, string(d))
	_, err = f.m.Declare(json.RawMessage(`{"cases": []}`))
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	for _, rt := range f.m.Routes() {
		assert.Equal(t, domain.ModuleNeedsOperator, rt.Needs, "%s %s is an operator route", rt.Method, rt.Path)
	}
}

// A case from a session captures its prefix: the session archived to the
// position, the file in the module's home for the app, named by the
// SHA-256 of its bytes; a second case cut at the same point reuses the file
// without archiving again, a case whose file is the same bytes shares it,
// and the file goes with the last case that holds it.
func TestACaseCapturesItsPrefix(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, cut("refund", "s1", 12))
	require.NoError(t, err)
	data := []byte("archive of shop to 12")
	assert.Equal(t, quality.Digest(data), a.Origin.Prefix)
	assert.Equal(t, quality.Origin{Prefix: quality.Digest(data), Session: "s1", At: 12}, a.Origin)
	assert.Equal(t, quality.FeedRecorded, a.Feed.Kind, "a prefix replays its origin's inputs by default")
	assert.Equal(t, quality.UntilReply, a.Until.Kind)
	assert.Equal(t, "shop", a.App)
	assert.Equal(t, "ops", a.CreatedBy)
	art, held, err := f.blobs.Get(ctx, quality.Home("shop"), "art_"+a.Origin.Prefix)
	require.NoError(t, err)
	assert.Equal(t, data, held)
	assert.Equal(t, domain.ArchiveMime, art.Mime)
	got, err := f.m.Prefix(ctx, "shop", a.Origin.Prefix)
	require.NoError(t, err)
	assert.Equal(t, data, got)
	assert.Equal(t, 1, f.arch.Calls())

	b, err := f.m.CreateCase(ctx, "shop", "ops", smoke, cut("refund, stubbed", "s1", 12))
	require.NoError(t, err)
	assert.Equal(t, a.Origin.Prefix, b.Origin.Prefix)
	assert.Equal(t, 1, f.arch.Calls(), "the same point: the file it has")
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, cut("the twin", "s2", 12))
	require.NoError(t, err)
	assert.Equal(t, a.Origin.Prefix, c.Origin.Prefix, "the same bytes: one file")
	head, err := f.m.CreateCase(ctx, "shop", "ops", smoke, cut("at the head", "s1", 0))
	require.NoError(t, err)
	assert.Equal(t, int64(20), head.Origin.At, "no position: the head, recorded")
	byPrefix, err := f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "the same point, by its prefix", Origin: quality.Origin{Prefix: a.Origin.Prefix}})
	require.NoError(t, err)
	list, err := f.blobs.List(ctx, quality.Home("shop"))
	require.NoError(t, err)
	assert.Len(t, list, 2, "two points, two files")

	for _, id := range []string{a.ID, b.ID, c.ID} {
		require.NoError(t, f.m.DeleteCase(ctx, "shop", id))
		_, err := f.blobs.Stat(ctx, quality.Home("shop"), "art_"+a.Origin.Prefix)
		require.NoError(t, err, "a case still holds the file")
	}
	require.NoError(t, f.m.DeleteCase(ctx, "shop", byPrefix.ID))
	_, err = f.blobs.Stat(ctx, quality.Home("shop"), "art_"+a.Origin.Prefix)
	assert.True(t, domain.HasCode(err, "not_found"), "the last case took its file: %v", err)
	_, err = f.m.Prefix(ctx, "shop", a.Origin.Prefix)
	assert.True(t, domain.HasCode(err, quality.CodePrefixNotFound), "%v", err)
	_, err = f.blobs.Stat(ctx, quality.Home("shop"), "art_"+head.Origin.Prefix)
	require.NoError(t, err, "another point's file stays")

	// cut again where a deleted case was: archived anew
	again, err := f.m.CreateCase(ctx, "shop", "ops", smoke, cut("refund, again", "s1", 12))
	require.NoError(t, err)
	assert.Equal(t, a.Origin.Prefix, again.Origin.Prefix)
	_, err = f.blobs.Stat(ctx, quality.Home("shop"), "art_"+again.Origin.Prefix)
	require.NoError(t, err)
}

func TestACaseIsRefused(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	fields := func(err error) []string {
		var out []string
		for _, d := range domain.As(err).Details {
			out = append(out, d.Field)
		}
		return out
	}
	for name, c := range map[string]struct {
		c      quality.Case
		fields []string
	}{
		"no name":                       {quality.Case{Origin: quality.Origin{Session: "s1", At: 3}}, []string{"name"}},
		"a prefix and a session":        {quality.Case{Name: "x", Origin: quality.Origin{Prefix: "d", Session: "s1"}}, []string{"origin"}},
		"a position with no session":    {quality.Case{Name: "x", Origin: quality.Origin{At: 3}, Feed: quality.Feed{Items: []json.RawMessage{reply("hi")}}}, []string{"origin.at"}},
		"a fresh start fed from record": {quality.Case{Name: "x"}, []string{"feed.kind"}},
		"a given feed with no items":    {quality.Case{Name: "x", Origin: quality.Origin{Session: "s1"}, Feed: quality.Feed{Kind: quality.FeedGiven}}, []string{"feed.items"}},
		"a partition on a prefix":       {quality.Case{Name: "x", Origin: quality.Origin{Session: "s1", Partition: "p1"}}, []string{"origin.partition"}},
		"steps with no count":           {quality.Case{Name: "x", Origin: quality.Origin{Session: "s1"}, Until: quality.Until{Kind: quality.UntilSteps}}, []string{"until.steps"}},
		"an unknown until":              {quality.Case{Name: "x", Origin: quality.Origin{Session: "s1"}, Until: quality.Until{Kind: "forever"}}, []string{"until.kind"}},
		"a bad cutpoint":                {quality.Case{Name: "x", Origin: quality.Origin{Session: "s1"}, Intercepts: []domain.Intercept{{Cutpoint: "disk:x", Mode: "stub"}}}, []string{"intercepts[0].cutpoint"}},
		"a slice of a fresh start":      {quality.Case{Name: "x", Slice: &match.Slice{From: 3, To: 5, Fork: 2}, Feed: quality.Feed{Items: []json.RawMessage{reply("hi")}}}, []string{"slice"}},
		"a slice not at the cut":        {quality.Case{Name: "x", Origin: quality.Origin{Session: "s1", At: 4}, Slice: &match.Slice{From: 6, To: 8, Fork: 5}}, []string{"origin.at"}},
		"a slice backwards":             {quality.Case{Name: "x", Origin: quality.Origin{Session: "s1"}, Slice: &match.Slice{From: 6, To: 5, Fork: 4}}, []string{"slice"}},
		"an unknown prefix":             {quality.Case{Name: "x", Origin: quality.Origin{Prefix: "feed"}}, []string{"origin.prefix"}},
	} {
		_, err := f.m.CreateCase(ctx, "shop", "ops", smoke, c.c)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err)
		assert.Equal(t, c.fields, fields(err), name)
	}
	assert.Zero(t, f.arch.Calls(), "nothing malformed is archived")

	_, err := f.m.CreateCase(ctx, "shop", "ops", smoke, cut("x", "b1", 3))
	assert.True(t, domain.HasCode(err, "not_found.session"), "another app's session: %v", err)
	_, err = f.m.CreateCase(ctx, "shop", "ops", smoke, cut("x", "s9", 3))
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	_, err = f.m.CreateCase(ctx, "shop", "ops", smoke, cut("x", "s1", 99))
	assert.True(t, domain.HasCode(err, "req.invalid"), "a position the session does not reach: %v", err)
	cs, err := f.m.ListCases(ctx, "shop", quality.CaseFilter{})
	require.NoError(t, err)
	assert.Empty(t, cs)
	list, err := f.blobs.List(ctx, quality.Home("shop"))
	require.NoError(t, err)
	assert.Empty(t, list)
}

// A case keeps what it was given, normalized: its intercepts, seed,
// scenario and feed items, compacted.
func TestACaseKeepsWhatItWasGiven(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	seed := int64(7)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "  stubbed  ", Origin: quality.Origin{Session: "s1", At: 4},
		Intercepts: []domain.Intercept{{Cutpoint: " tool:lookup ", Mode: domain.InterceptStub, Values: []json.RawMessage{json.RawMessage(`{ "ok" : true }`)}}},
		Scenario:   "asks twice", Seed: &seed, Until: quality.Until{Kind: quality.UntilSteps, Steps: 3}})
	require.NoError(t, err)
	assert.Equal(t, "stubbed", c.Name)
	assert.Equal(t, "tool:lookup", c.Intercepts[0].Cutpoint)
	assert.Equal(t, `{"ok":true}`, string(c.Intercepts[0].Values[0]))
	got, err := f.m.GetCase(ctx, "shop", c.ID)
	require.NoError(t, err)
	assert.Equal(t, c, got)
	_, err = f.m.GetCase(ctx, "bank", c.ID)
	assert.True(t, domain.HasCode(err, quality.CodeCaseNotFound), "an app's own")

	fr, err := f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "fresh", Origin: quality.Origin{Partition: "p1"}, Feed: quality.Feed{Items: []json.RawMessage{reply("hi")}}})
	require.NoError(t, err)
	assert.Equal(t, quality.FeedGiven, fr.Feed.Kind, "items: a given feed")
	assert.True(t, fr.Origin.Fresh())
}

// A case cut with the original's slice takes the grades the app's evals
// hold of it (each eval's grade starting there, a live session's) and, with
// no until given, the until of its extent; with no host to read the
// session, the until stays the default.
func TestACaseKeepsItsOriginal(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	e, err := f.m.PutEval(ctx, "shop", "ops", "says", quality.EvalBody{Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"front"}}}`)})
	require.NoError(t, err)
	v := 0.5
	for _, g := range []quality.Grade{
		{App: "shop", Eval: "says", Version: e.Version, Session: "s1", Slice: match.Slice{From: 13, To: 18, Fork: 12}, Value: &v, MatchedAt: T0},
		{App: "shop", Eval: "says", Version: e.Version, Session: "s1", Slice: match.Slice{From: 4, To: 6, Fork: 3}, Value: &v, MatchedAt: T0},
		{App: "shop", Eval: "says", Version: e.Version, Session: "t1", Slice: match.Slice{From: 13, To: 18, Fork: 12}, Value: &v, Run: "r1", MatchedAt: T0},
	} {
		require.NoError(t, f.store.PutGrade(ctx, g))
	}
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "the refund", Origin: quality.Origin{Session: "s1"}, Slice: &match.Slice{From: 13, To: 18, Fork: 12}})
	require.NoError(t, err)
	assert.Equal(t, int64(12), c.Origin.At, "cut at the slice's fork point")
	require.Len(t, c.Grades, 1, "the original's grade of the slice")
	assert.Equal(t, int64(13), c.Grades[0].Slice.From)
	assert.True(t, c.Fired("says"))
	assert.Equal(t, quality.UntilReply, c.Until.Kind, "no host: the default until")
}

// A case has exactly one owner, an experiment or a benchmark: written
// with none, both, or one the app does not have, it is refused; keeping
// it into another owner copies the row (a new id, the prefix shared, the
// original's grades, the source the case); deleting a case goes with its
// prefix file only once no copy holds it; an owner's deletion takes its
// cases.
func TestACaseHasOneOwner(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	for name, o := range map[string]quality.Owner{
		"no owner":           {},
		"two owners":         {Experiment: "x1", Benchmark: "smoke"},
		"an unknown one":     {Benchmark: "nope"},
		"an experiment gone": {Experiment: "x9"},
	} {
		_, err := f.m.CreateCase(ctx, "shop", "ops", o, fresh("a"))
		assert.Error(t, err, name)
	}
	_, err := f.m.PutBenchmark(ctx, "shop", "ana", "nightly", quality.BenchmarkBody{Note: " the refunds ", EveryRevision: true})
	require.NoError(t, err)
	a, err := f.m.CreateCase(ctx, "shop", "ops", smoke, cut("refund", "s1", 12))
	require.NoError(t, err)
	assert.Equal(t, "smoke", a.Benchmark)
	copied, err := f.m.KeepCase(ctx, "shop", "ana", a.ID, quality.Owner{Benchmark: "nightly"})
	require.NoError(t, err)
	assert.NotEqual(t, a.ID, copied.ID)
	assert.Equal(t, "nightly", copied.Benchmark)
	assert.Equal(t, a.Origin, copied.Origin, "the prefix shared by its hash")
	assert.Equal(t, &quality.Source{Case: a.ID}, copied.Source)
	assert.Equal(t, "ana", copied.CreatedBy)
	_, err = f.m.KeepCase(ctx, "shop", "ana", a.ID, quality.Owner{})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	cs, err := f.m.ListCases(ctx, "shop", quality.CaseFilter{Benchmark: "nightly"})
	require.NoError(t, err)
	assert.Equal(t, []string{copied.ID}, []string{cs[0].ID})

	require.NoError(t, f.m.DeleteCase(ctx, "shop", a.ID))
	_, err = f.blobs.Stat(ctx, quality.Home("shop"), "art_"+a.Origin.Prefix)
	require.NoError(t, err, "the copy still holds the file")
	require.NoError(t, f.m.DeleteBenchmark(ctx, "shop", "nightly"))
	_, err = f.m.GetCase(ctx, "shop", copied.ID)
	assert.True(t, domain.HasCode(err, quality.CodeCaseNotFound), "the benchmark took its cases")
	_, err = f.blobs.Stat(ctx, quality.Home("shop"), "art_"+a.Origin.Prefix)
	assert.True(t, domain.HasCode(err, "not_found"), "and the last case holding the file took it: %v", err)
}

// A benchmark is a named owner of cases with its flag; its name is a
// handle; its listing is by name.
func TestBenchmarks(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	b, err := f.m.PutBenchmark(ctx, "shop", "ana", "nightly", quality.BenchmarkBody{Note: " the refunds ", EveryRevision: true})
	require.NoError(t, err)
	assert.Equal(t, quality.Benchmark{App: "shop", Name: "nightly", Note: "the refunds", EveryRevision: true, Bands: quality.DefaultBands(), UpdatedAt: b.UpdatedAt, UpdatedBy: "ana"}, b)
	got, err := f.m.GetBenchmark(ctx, "shop", "nightly")
	require.NoError(t, err)
	assert.Equal(t, b, got)
	_, err = f.m.PutBenchmark(ctx, "shop", "ana", "no spaces", quality.BenchmarkBody{})
	assert.Equal(t, []string{"name"}, detailFields(err))
	bs, err := f.m.ListBenchmarks(ctx, "shop")
	require.NoError(t, err)
	assert.Equal(t, []string{"nightly", "smoke"}, []string{bs[0].Name, bs[1].Name})
	assert.True(t, domain.HasCode(f.m.DeleteBenchmark(ctx, "shop", "nope"), quality.CodeBenchmarkNotFound))
	held := quality.HoldoutPolicy{Share: 0.5, Seed: 3}
	n := 0
	for i := range 20 {
		if held.Held(fmt.Sprintf("id%03d", i)) {
			n++
		}
	}
	assert.True(t, n > 0 && n < 20, "a share of a half holds some of twenty out: %d", n)
}

func ptr[T any](v T) *T { return &v }

// serve runs a route as an operator, through module.Serve as the edge
// does, and decodes the answer.
func serve(t *testing.T, m *quality.Module, method, path, body string) (int, map[string]any, error) {
	t.Helper()
	rest, query, _ := strings.Cut(path, "?")
	rt, vals, ok := module.Match(m, method, rest)
	require.True(t, ok, "%s %s", method, path)
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	} else {
		rd = strings.NewReader("")
	}
	r := httptest.NewRequest(method, "/x"+path, rd)
	if query != "" {
		r.URL.RawQuery = query
	}
	w := httptest.NewRecorder()
	op := domain.Caller{Identity: domain.Identity{Subject: "ops", Audience: "employee", Scopes: []string{domain.ScopeSessionsReadAll, domain.ScopeSettingsWrite}}, Kind: domain.CallerOperator}
	err := module.Serve(w, r, rt, vals, module.Request{Scope: domain.ModuleScope{App: "shop"}, Caller: op})
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, err
}

func TestTheRoutes(t *testing.T) {
	f := newFixture(t)
	_, _, err := serve(t, f.m, http.MethodPost, "/cases", `{"name":"refund","origin":{"session":"s1","at":12}}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "a case has an owner: %v", err)
	code, c, err := serve(t, f.m, http.MethodPost, "/cases", `{"benchmark":"smoke","name":"refund","origin":{"session":"s1","at":12},
		"intercepts":[{"cutpoint":"tool:lookup","mode":"stub","values":[{"ok":true}]}],"seed":7,"until":{"kind":"steps","steps":3}}`)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, code)
	id := c["id"].(string)
	origin := c["origin"].(map[string]any)
	assert.Equal(t, quality.Digest([]byte("archive of shop to 12")), origin["prefix"])
	assert.Equal(t, "ops", c["created_by"])

	_, _, err = serve(t, f.m, http.MethodPut, "/cases/"+id, `{"name":"edited"}`)
	assert.True(t, domain.HasCode(err, quality.CodeCaseImmutable), "%v", err)
	_, _, err = serve(t, f.m, http.MethodPost, "/cases", `{"benchmark":"smoke","name":"x","origin":{"session":"s1"},"id":"mine"}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "an id is the module's: %v", err)
	_, _, err = serve(t, f.m, http.MethodPost, "/cases", `{"benchmark":"smoke","name":"x","origin":{"session":"s1"},"checks":[]}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "checks are an eval's, not a case's: %v", err)
	_, _, err = serve(t, f.m, http.MethodPost, "/cases", ``)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	second, err := f.m.CreateCase(context.Background(), "shop", "ops", smoke, fresh("two"))
	require.NoError(t, err)

	code, list, err := serve(t, f.m, http.MethodGet, "/cases", "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Len(t, list["items"], 2)
	_, page, err := serve(t, f.m, http.MethodGet, "/cases?limit=1", "")
	require.NoError(t, err)
	assert.Len(t, page["items"], 1)
	assert.Equal(t, id, page["next"], "the next page's cursor: the last item's id")
	_, page, err = serve(t, f.m, http.MethodGet, "/cases?limit=1&after="+id, "")
	require.NoError(t, err)
	assert.Equal(t, second.ID, page["items"].([]any)[0].(map[string]any)["id"])
	assert.Nil(t, page["next"], "the last page")
	_, _, err = serve(t, f.m, http.MethodGet, "/cases?after=nope", "")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, _, err = serve(t, f.m, http.MethodGet, "/cases?limit=0", "")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	r := httptest.NewRecorder()
	rt, vals, _ := module.Match(f.m, http.MethodGet, "/prefixes/"+origin["prefix"].(string))
	op := domain.Caller{Identity: domain.Identity{Subject: "ops"}, Kind: domain.CallerOperator}
	require.NoError(t, module.Serve(r, httptest.NewRequest(http.MethodGet, "/x", nil), rt, vals, module.Request{Scope: domain.ModuleScope{App: "shop"}, Caller: op}))
	assert.Equal(t, "archive of shop to 12", r.Body.String())
	assert.Equal(t, domain.ArchiveMime, r.Header().Get("Content-Type"))

	code, b, err := serve(t, f.m, http.MethodPut, "/benchmarks/nightly", `{"note":"the refunds","every_revision":true}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, b["every_revision"])
	code, kept, err := serve(t, f.m, http.MethodPost, "/cases/"+id+"/keep", `{"benchmark":"nightly"}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusCreated, code)
	assert.Equal(t, "nightly", kept["benchmark"])
	assert.Equal(t, map[string]any{"case": id}, kept["source"])
	_, _, err = serve(t, f.m, http.MethodPost, "/cases/"+id+"/keep", `{}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	code, cases, err := serve(t, f.m, http.MethodGet, "/benchmarks/nightly/cases", "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Len(t, cases["items"], 1)
	_, filtered, err := serve(t, f.m, http.MethodGet, "/cases?benchmark=nightly", "")
	require.NoError(t, err)
	assert.Len(t, filtered["items"], 1)
	_, _, err = serve(t, f.m, http.MethodDelete, "/benchmarks/smoke/cases/"+kept["id"].(string), "")
	assert.True(t, domain.HasCode(err, quality.CodeCaseNotFound), "a case of another benchmark's: %v", err)
	code, _, err = serve(t, f.m, http.MethodDelete, "/benchmarks/nightly/cases/"+kept["id"].(string), "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, code)
	code, bs, err := serve(t, f.m, http.MethodGet, "/benchmarks", "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Len(t, bs["items"], 2)
	_, _, err = serve(t, f.m, http.MethodPost, "/benchmarks/nightly/runs", "")
	assert.True(t, domain.HasCode(err, quality.CodeRunUnavailable), "no host: %v", err)
	code, runs, err := serve(t, f.m, http.MethodGet, "/benchmarks/nightly/runs", "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, []any{}, runs["items"])
	_, _, err = serve(t, f.m, http.MethodGet, "/benchmarks/nope/runs", "")
	assert.True(t, domain.HasCode(err, quality.CodeBenchmarkNotFound), "%v", err)
	_, _, err = serve(t, f.m, http.MethodGet, "/benchmarks/nightly/runs/nope", "")
	assert.True(t, domain.HasCode(err, quality.CodeRunNotFound), "%v", err)
	_, _, err = serve(t, f.m, http.MethodPost, "/experiments", `{"question":"q"}`)
	assert.True(t, domain.HasCode(err, quality.CodeRunUnavailable), "an experiment's base is resolved by the host: %v", err)
	code, _, err = serve(t, f.m, http.MethodDelete, "/benchmarks/nightly", "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, code)
	code, _, err = serve(t, f.m, http.MethodDelete, "/cases/"+id, "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, code)
}

// The stores' failures reach the caller as they are, and a failed capture
// writes no case.
func TestFaults(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.store.Unavailable(true)
	_, err := f.m.CreateCase(ctx, "shop", "ops", smoke, fresh("a"))
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	f.store.Unavailable(false)

	f.blobs.Unavailable(true)
	_, err = f.m.CreateCase(ctx, "shop", "ops", smoke, cut("a", "s1", 3))
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "the blob store down: %v", err)
	f.blobs.Unavailable(false)
	f.arch.err = domain.Unavailable("archive", nil)
	_, err = f.m.CreateCase(ctx, "shop", "ops", smoke, cut("a", "s1", 3))
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	f.arch.err = nil
	f.store.FailNext(evalmem.OpCreateCase, 1)
	_, err = f.m.CreateCase(ctx, "shop", "ops", smoke, cut("a", "s1", 3))
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	cs, err := f.m.ListCases(ctx, "shop", quality.CaseFilter{})
	require.NoError(t, err)
	assert.Empty(t, cs, "no case was written")

	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, cut("a", "s1", 3))
	require.NoError(t, err, "the retry")
	f.blobs.FailNext("Delete", domain.Unavailable("blobs", nil))
	err = f.m.DeleteCase(ctx, "shop", c.ID)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "the file stayed, so the delete says so: %v", err)
	_, err = f.m.GetCase(ctx, "shop", c.ID)
	require.NoError(t, err, "the case stays, so the delete made again finds the file")
	require.NoError(t, f.m.DeleteCase(ctx, "shop", c.ID))
	_, err = f.m.GetCase(ctx, "shop", c.ID)
	assert.True(t, domain.HasCode(err, quality.CodeCaseNotFound))
}
