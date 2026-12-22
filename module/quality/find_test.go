package quality_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
)

// listedSessions are the sessions finding matches lists: each live
// session's row, as the root's listing answers it.
type listedSessions struct {
	*liveSessions
	rows []domain.Session
	got  []quality.SessionQuery
}

func (l *listedSessions) List(_ context.Context, app string, q quality.SessionQuery) ([]domain.Session, error) {
	l.got = append(l.got, q)
	var out []domain.Session
	for _, s := range l.rows {
		if s.App == app && (q.Ingress == "" || s.Labels[domain.LabelIngress] == q.Ingress) {
			out = append(out, s)
		}
	}
	return out, nil
}

// findFixture is the live fixture with two closed sessions of shop
// listed, s2 the newer.
func newFindFixture(t *testing.T) (*liveFixture, *listedSessions) {
	t.Helper()
	lf := newLiveFixture(t, "n1", nil)
	ls := &listedSessions{liveSessions: lf.sessions}
	m, err := quality.New(quality.Deps{Store: lf.store, Blobs: lf.blobs, Archiver: lf.arch, Host: lf.host, Node: "n1", Clock: lf.clock, IDs: &ids{}, Sessions: ls})
	require.NoError(t, err)
	lf.m = m
	for _, id := range []string{"s2", "s1"} {
		lf.sessions.write(id, 0)
		lf.sessions.close(id)
		rd := lf.host.ledgers[id]
		ls.rows = append(ls.rows, rd.Snapshot.Session)
	}
	lf.clock.set(T0.Add(time.Hour))
	require.NoError(t, lf.store.PutBenchmark(context.Background(), quality.Benchmark{App: "shop", Name: "smoke", Bands: quality.DefaultBands(), UpdatedAt: T0}))
	return lf, ls
}

// Finding matches: the prefilter is the sessions' listing on their
// columns, then each session read is matched in Go; each hit a session, a
// slice and a preview, newest session first; paged by a hit's key.
func TestFindingMatches(t *testing.T) {
	lf, ls := newFindFixture(t)
	ctx := context.Background()
	p, err := lf.m.FindMatches(ctx, "shop", "refunds", quality.Bounds{Ingress: "web", Limit: 3}, nil)
	require.NoError(t, err)
	require.Len(t, p.Items, 3)
	assert.Equal(t, "s2", p.Items[0].Session, "newest session first")
	assert.Equal(t, int64(5), p.Items[0].Slice.From)
	assert.Equal(t, int64(14), p.Items[1].Slice.From, "its moments in order")
	assert.Equal(t, "s1", p.Items[2].Session)
	assert.Equal(t, "refunded", p.Items[0].Preview, "the texts of its window")
	assert.Equal(t, 3, p.Items[0].Revision)
	assert.Equal(t, "s1/5", p.Next)
	assert.Equal(t, "web", ls.got[0].Ingress, "the prefilter on the columns")
	assert.True(t, ls.got[0].Since.Equal(T0.Add(time.Hour-quality.DefaultGatherWindow)), "7 days back by default")

	rest, err := lf.m.FindMatches(ctx, "shop", "refunds", quality.Bounds{Limit: 3, After: p.Next}, nil)
	require.NoError(t, err)
	require.Len(t, rest.Items, 1)
	assert.Equal(t, "s1/14", rest.Items[0].Key())
	assert.Empty(t, rest.Next)

	_, err = lf.m.FindMatches(ctx, "shop", "refunds", quality.Bounds{After: "nope/1"}, nil)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = lf.m.FindMatches(ctx, "shop", "nope", quality.Bounds{}, nil)
	assert.True(t, domain.HasCode(err, quality.CodeEvalNotFound), "%v", err)

	code, out, err := serve(t, lf.m, http.MethodPost, "/evals/calm/matches", `{"window":{"since":"2026-10-01T00:00:00Z"},"limit":1}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Len(t, out["items"], 1)
	assert.NotEmpty(t, out["next"])
}

// An experiment's gather runs as finding matches with its saved bounds,
// leaving out the hits it keeps and the hits skipped, and records its
// run; a hit kept is a case of the slice, cut at its fork point, its tool
// calls recorded as stubs, its source the hit.
func TestTheGatherRunsKeepsAndSkips(t *testing.T) {
	lf, _ := newFindFixture(t)
	ctx := context.Background()
	x, err := lf.m.NewExperiment(ctx, "shop", "ops", quality.ExperimentBody{Question: "does it refund right?"})
	require.NoError(t, err)
	_, err = lf.m.SetGather(ctx, "shop", x.ID, quality.Gather{Eval: "refunds"})
	require.NoError(t, err)

	g, err := lf.m.RunGather(ctx, "shop", x.ID)
	require.NoError(t, err)
	require.Len(t, g.Items, 4)
	assert.True(t, g.LastRun.Equal(T0.Add(time.Hour)))
	got, err := lf.m.GetExperiment(ctx, "shop", x.ID)
	require.NoError(t, err)
	require.NotNil(t, got.Gather.LastRun, "its last run recorded")

	c, err := lf.m.KeepHit(ctx, "shop", "ops", quality.Owner{Experiment: x.ID}, quality.Case{}, quality.HitRef{Eval: "refunds", Session: "s2", From: 5})
	require.NoError(t, err)
	require.NotNil(t, c.Slice)
	assert.Equal(t, int64(5), c.Slice.From)
	assert.Equal(t, int64(4), c.Origin.At, "cut at the fork point: the write before the slice")
	assert.Equal(t, &quality.HitRef{Eval: "refunds", Session: "s2", From: 5, To: c.Slice.To}, c.Source.Hit)
	require.Len(t, c.Intercepts, 1, "the slice's one tool call")
	assert.Equal(t, "tool:refund", c.Intercepts[0].Cutpoint)
	assert.Equal(t, domain.InterceptStub, c.Intercepts[0].Mode)
	assert.JSONEq(t, `"ok"`, string(c.Intercepts[0].Values[0]))
	assert.Equal(t, "refunds: s2 5..9", c.Name)

	_, err = lf.m.SkipHit(ctx, "shop", x.ID, quality.MatchRef{Session: "s1", From: 14})
	require.NoError(t, err)
	_, err = lf.m.SkipHit(ctx, "shop", x.ID, quality.MatchRef{Session: "s1", From: 14})
	require.NoError(t, err, "skipped twice is once")
	g, err = lf.m.RunGather(ctx, "shop", x.ID)
	require.NoError(t, err)
	var keys []string
	for _, h := range g.Items {
		keys = append(keys, h.Key())
	}
	assert.Equal(t, []string{"s2/14", "s1/5"}, keys, "neither the kept nor the skipped")

	_, out, err := serve(t, lf.m, http.MethodPost, "/experiments/"+x.ID+"/gather/skip", `{"session":"s1","from":5}`)
	require.NoError(t, err)
	assert.Len(t, out["skipped"], 2)
	_, out, err = serve(t, lf.m, http.MethodPost, "/experiments/"+x.ID+"/gather/run", "")
	require.NoError(t, err)
	assert.Len(t, out["items"], 1)
	code, kept, err := serve(t, lf.m, http.MethodPost, "/cases", `{"benchmark":"smoke","hit":{"session":"s1","from":14,"to":16}}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusCreated, code)
	assert.Equal(t, float64(13), kept["origin"].(map[string]any)["at"], "a slice with no eval: cut at the write before it")
}

// The experiment's cases page offers its gather's new matches, read now:
// neither the kept nor the skipped, and nothing recorded.
func TestTheCasesPageOffersTheNewMatches(t *testing.T) {
	lf, _ := newFindFixture(t)
	ctx := context.Background()
	x, err := lf.m.NewExperiment(ctx, "shop", "ops", quality.ExperimentBody{Question: "q"})
	require.NoError(t, err)
	_, err = lf.m.SetGather(ctx, "shop", x.ID, quality.Gather{Eval: "refunds"})
	require.NoError(t, err)
	_, err = lf.m.SkipHit(ctx, "shop", x.ID, quality.MatchRef{Session: "s2", From: 5})
	require.NoError(t, err)
	v, err := lf.m.CasesView(ctx, "shop", x.ID, quality.Paging{})
	require.NoError(t, err)
	assert.Equal(t, []quality.MatchRef{{Session: "s2", From: 14}, {Session: "s1", From: 5}, {Session: "s1", From: 14}}, v.Matches)
	assert.Nil(t, v.GatherLastRun, "a read records no run")
}
