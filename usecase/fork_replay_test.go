package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// forkPointOf is the last fork point of a session's ledger.
func forkPointOf(t *testing.T, e *env, sid string) int64 {
	t.Helper()
	l, err := e.coord.LedgerSince(context.Background(), sid, 0, 0)
	require.NoError(t, err)
	for i := len(l) - 1; i >= 0; i-- {
		if l[i].ForkPoint {
			return l[i].Pos
		}
	}
	t.Fatal("no fork point")
	return 0
}

func (e *env) forker(dev bool) usecase.ForkSession {
	return usecase.ForkSession{Coord: e.coord, Clock: e.clock, IDs: e.ids, Dev: dev, Pins: e.create}
}

func latestRevision(t *testing.T, e *env) int {
	t.Helper()
	l, err := e.cat.GetLabel(context.Background(), "care", catalog.LabelLatest)
	require.NoError(t, err)
	return l.Revision
}

// A fork onto a revision whose manifest still runs every copied actor runs
// that revision's definition: its release, build and settings snapshot,
// with the fork's mark naming the revision.
func TestForkSession_OntoACompatibleRevision(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	first := latestRevision(t, e)
	v2 := e.publishCareAgain(t)
	second := latestRevision(t, e)
	require.NotEqual(t, first, second)
	at := forkPointOf(t, e, created.Session.ID)

	u := e.forker(true)
	res, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Revision: second})
	require.NoError(t, err)
	assert.Equal(t, second, res.Session.Revision)
	assert.Equal(t, v2.Version, res.Session.Release)
	assert.Equal(t, v2.Hash, res.Session.Build)
	mark, ok := domain.ForkOf(res.Session.Params)
	require.True(t, ok)
	assert.Equal(t, second, mark.Revision)
	assert.Equal(t, created.Session.ID, mark.From)
	assert.True(t, strings.Contains(string(res.Session.Params), `"inputs"`), "the revision's params, with the origin's inputs: %s", res.Session.Params)

	// by label, the revision it names now
	_, err = usecase.PutLabel{Coord: e.cat, Clock: e.clock}.Do(as(service), usecase.PutLabelCmd{App: "care", Label: "stable", Revision: first})
	require.NoError(t, err)
	res, err = call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Label: "stable"})
	require.NoError(t, err)
	assert.Equal(t, first, res.Session.Revision)
	mark, _ = domain.ForkOf(res.Session.Params)
	assert.Equal(t, "stable", mark.Label)
	assert.Equal(t, first, mark.Revision)

	_, err = call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Revision: first, Label: "stable"})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a revision or a label: %v", err)
	_, err = call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Revision: 99})
	assert.True(t, domain.HasCode(err, "not_found.revision"), "%v", err)
}

// A revision that dropped a root the fork copies is refused, the diff in
// the detail; nothing is written.
func TestForkSession_OntoAnIncompatibleRevisionIsRefused(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	e.publishManifest(t, strings.Replace(strings.Replace(manifestJSON, `"roots": ["one", "two"]`, `"roots": ["one"]`, 1),
		`"two": {
      "modules": {"wiretap": {"source": "one"}, "lifetime": {"max": "10m"}}
    },`, "", 1))
	gone := latestRevision(t, e)
	at := forkPointOf(t, e, created.Session.ID)
	before, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{Kind: domain.SessionKindAny})
	require.NoError(t, err)

	u := e.forker(true)
	_, err = call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Revision: gone})
	require.True(t, domain.HasCode(err, usecase.CodeForkIncompatible), "%v", err)
	var named []string
	for _, d := range domain.As(err).Details {
		if d.Field == "roots" || d.Field == "definitions" {
			named = append(named, d.Value)
		}
	}
	assert.Equal(t, []string{"two"}, named)
	assert.Contains(t, domain.As(err).Details, domain.Detail{Field: "diff.roots.removed", Code: "removed", Message: domain.As(err).Details[1].Message, Value: "two"})
	after, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{Kind: domain.SessionKindAny})
	require.NoError(t, err)
	assert.Len(t, after, len(before), "no fork was written")
}

// Outside development mode only a replay forks: a plain fork is refused, a
// replay admitted, its kind replay; it is left out of the everyday listing, its tools recorded and its model live unless asked.
func TestForkSession_AReplayOutsideDevelopmentMode(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid := created.Session.ID
	at := forkPointOf(t, e, sid)
	u := e.forker(false)

	_, err := call(as(employee), u.Coord, sid, "", u.Do, usecase.ForkSessionCmd{At: at})
	require.True(t, domain.HasCode(err, domain.CodeForbidden), "a plain fork outside dev: %v", err)

	res, err := call(as(employee), u.Coord, sid, "", u.Do, usecase.ForkSessionCmd{At: at, Replay: true})
	require.NoError(t, err)
	assert.Equal(t, domain.SessionReplay, res.Session.Kind)
	assert.Equal(t, &domain.ForkOrigin{Session: sid, At: at, AsOf: res.Session.ForkedFrom.AsOf}, res.Session.ForkedFrom, "the origin and the position are its fork origin")
	assert.Equal(t, created.Session.Labels, res.Session.Labels, "the kind is no label: the origin's labels, nothing added")
	mark, ok := domain.ForkOf(res.Session.Params)
	require.True(t, ok)
	assert.True(t, mark.Replay)
	assert.Empty(t, domain.InterceptsOf(res.Session.Params), "no table: the tools recorded, the model live")

	listed, err := usecase.FindSessions{Coord: e.coord}.Do(as(employee), domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, []string{sid}, sessionIDsOf(listed), "the replay is not in the everyday list")
	listed, err = usecase.FindSessions{Coord: e.coord}.Do(as(employee), domain.SessionFilter{App: "care", Kind: domain.SessionKindAny})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{sid, res.Session.ID}, sessionIDsOf(listed))
	listed, err = usecase.FindSessions{Coord: e.coord}.Do(as(employee), domain.SessionFilter{App: "care", Kind: domain.SessionReplay})
	require.NoError(t, err)
	assert.Equal(t, []string{res.Session.ID}, sessionIDsOf(listed), "kind=replay lists the replays")

	// the store-backed stats count the origin, never the replay
	stats := usecase.AppStats{Coord: e.coord, Clock: e.clock}
	got, err := stats.Do(as(employee), usecase.StatsQuery{App: "care", By: usecase.StatsByRevision, Window: "all"})
	require.NoError(t, err)
	opened := 0
	for _, r := range got.Rows {
		opened += r.Sessions.Opened
	}
	assert.Equal(t, 1, opened, "a replay is not the app's traffic: %+v", got.Rows)

	// a replay is a replay's too, and strict is a replay's
	replay := []domain.Intercept{{Cutpoint: "model", Mode: "recorded", Strict: true}, {Cutpoint: "tool", Mode: "live"}}
	res, err = call(as(employee), u.Coord, sid, "", u.Do, usecase.ForkSessionCmd{Replay: true, Intercepts: replay})
	require.NoError(t, err, "at 0 replays from the session's first write")
	mark, _ = domain.ForkOf(res.Session.Params)
	assert.Equal(t, domain.Intercepts(replay), domain.InterceptsOf(res.Session.Params))
	assert.Positive(t, mark.At)
	for _, cmd := range []usecase.ForkSessionCmd{
		{At: at, Replay: true, Intercepts: []domain.Intercept{{Cutpoint: "model", Mode: "live", Strict: true}}},
		{At: at, Replay: true, Intercepts: []domain.Intercept{{Cutpoint: "model", Mode: "replayed"}}},
	} {
		_, err = call(as(employee), u.Coord, sid, "", u.Do, cmd)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidIntercepts), "%+v: %v", cmd, err)
	}
	_, err = call(as(employee), u.Coord, sid, "", u.Do, usecase.ForkSessionCmd{Replay: true})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "at 0 is a replay's: %v", err)
	_, err = call(as(employee), u.Coord, sid, "", u.Do, usecase.ForkSessionCmd{At: at, Replay: true, Intercepts: []domain.Intercept{{Cutpoint: "kernel:commit", Mode: "fault"}}})
	assert.True(t, domain.HasCode(err, domain.CodeInterceptUnavailable), "the kernel's cutpoints are the chaos wave's: %v", err)
}

func sessionIDsOf(ss []domain.Session) []string {
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		out = append(out, s.ID)
	}
	return out
}

// A replay is archived when it ends, by the retention sweep, whatever the
// app keeps of its own sessions.
func TestApplyRetention_ArchivesAnEndedReplay(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	created := e.createCare(t, customer)
	at := forkPointOf(t, e.env, created.Session.ID)
	u := e.forker(false)
	replay, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Replay: true})
	require.NoError(t, err)
	retention := usecase.ApplyRetention{Catalog: e.cat, Coord: e.coord, Archive: e.archive, Purge: e.purge, Clock: e.clock}

	res, err := retention.Do(ctx)
	require.NoError(t, err)
	assert.Empty(t, res.Archived, "a running replay is kept")
	for _, id := range replay.Agents {
		_, err := e.coord.KillSubtree(ctx, id, e.clock.Now())
		require.NoError(t, err)
	}
	ended, err := e.coord.GetSession(ctx, replay.Session.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, ended.Status)

	res, err = retention.Do(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"care": 1}, res.Archived, "no retention set, and the replay is archived at once")
	got, err := e.coord.GetSession(ctx, replay.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionArchived, got.Status)
	origin, err := e.coord.GetSession(ctx, created.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionRunning, origin.Status)
	assert.Equal(t, domain.SessionReplay, got.Kind, "an archived replay is still a replay")
}

// A fresh session opened in process as a replay (CreateSessionCmd.Kind, the
// quality module's) is a replay: kept out of the everyday listing; any other
// kind is refused before anything is written.
func TestCreateSession_AReplay(t *testing.T) {
	e := newEnv(t)
	live := e.createCare(t, customer)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"greeting":true}`), Kind: domain.SessionReplay})
	require.NoError(t, err)
	assert.Equal(t, domain.SessionReplay, res.Session.Kind)
	got, err := e.coord.GetSession(context.Background(), res.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionReplay, got.Kind)
	assert.Equal(t, domain.SessionLive, live.Session.Kind, "a session opened with no kind is live")

	listed, err := usecase.FindSessions{Coord: e.coord}.Do(as(employee), domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, []string{live.Session.ID}, sessionIDsOf(listed))

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"greeting":true}`), Kind: "trial"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	all, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{Kind: domain.SessionKindAny})
	require.NoError(t, err)
	assert.Len(t, all, 2, "a refused kind writes nothing")
}

// A fork of a replay is a replay whatever it asks (model.md §2.12 "Replays"):
// on a development node a plain fork of a replay is written a replay, its
// mark recording that it did not ask, and it stays out of the everyday
// listing. Off --dev the plain request is refused before anything is read,
// as every plain fork is.
func TestForkSession_AForkOfAReplayIsAReplay(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid := created.Session.ID
	at := forkPointOf(t, e, sid)
	off := e.forker(false)
	replay, err := call(as(employee), off.Coord, sid, "", off.Do, usecase.ForkSessionCmd{At: at, Replay: true})
	require.NoError(t, err)
	tid := replay.Session.ID
	tat := forkPointOf(t, e, tid)

	u := e.forker(true)
	again, err := call(as(employee), u.Coord, tid, "", u.Do, usecase.ForkSessionCmd{At: tat})
	require.NoError(t, err)
	assert.Equal(t, domain.SessionReplay, again.Session.Kind, "a fork of a replay is a replay, not asked")
	got, err := e.coord.GetSession(context.Background(), again.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionReplay, got.Kind)
	mark, ok := domain.ForkOf(again.Session.Params)
	require.True(t, ok)
	assert.False(t, mark.Replay, "params.fork.replay records the request; the kind is the authority")
	listed, err := usecase.FindSessions{Coord: e.coord}.Do(as(employee), domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, []string{sid}, sessionIDsOf(listed), "neither replay is in the everyday list")

	_, err = call(as(employee), off.Coord, tid, "", off.Do, usecase.ForkSessionCmd{At: tat})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "off --dev a fork that does not ask for a replay is a plain fork's request: %v", err)
}

// A closed replay is archived by the next sweep even when the app keeps its
// own closed sessions for good (retention.archive_after "never"), and the
// app's closed live session stays as it is.
func TestApplyRetention_ArchivesAnEndedReplayWhateverTheAppKeeps(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	live, _ := e.closedCare(t)
	created := e.createCare(t, customer)
	at := forkPointOf(t, e.env, created.Session.ID)
	u := e.forker(false)
	replay, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Replay: true})
	require.NoError(t, err)
	for _, id := range replay.Agents {
		_, err := e.coord.KillSubtree(ctx, id, e.clock.Now())
		require.NoError(t, err)
	}
	settings, err := e.getSettings.Do(as(service), "care")
	require.NoError(t, err)
	settings.Retention = &domain.RetentionSettings{ArchiveAfter: domain.RetainNever}
	_, err = e.putSettings.Do(as(service), envDoc(settings))
	require.NoError(t, err)
	e.clock.Advance(365 * 24 * time.Hour)

	retention := usecase.ApplyRetention{Catalog: e.cat, Coord: e.coord, Archive: e.archive, Purge: e.purge, Clock: e.clock}
	res, err := retention.Do(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"care": 1}, res.Archived, "the replay, and only the replay")
	got, err := e.coord.GetSession(ctx, replay.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionArchived, got.Status)
	kept, err := e.coord.GetSession(ctx, live.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, kept.Status, "the app keeps its own closed sessions for good")
}
