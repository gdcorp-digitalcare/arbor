package arbor_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/usecase"
)

// Deleting a session on the real node (docs/2026-10-04-design-catalog.md 5e).

// A purged session's modules are told through the lifecycle host; a
// module's failure does not fail the purge, is not recorded on the ledger
// (there is none), and is made again on the sweep.
func TestPurgingASessionTellsItsModules(t *testing.T) {
	counter := moduletest.NewCounter()
	n := arbortest.Counting(t, counter, true)
	app := arbortest.PublishCounting(t, n)
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	tally := n.Say(sid, "tally", "count", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) > 0 })
	_, ok := counter.Value(sid)
	require.True(t, ok)

	_, err := arbortest.PurgeAs(n.Ctx, n.App, sid)
	require.True(t, domain.HasCode(err, domain.CodeSessionOpen), "a running session is refused: %v", err)

	arbortest.CloseAndWait(t, n, sid, ops)
	counter.FailDeleted(1000)
	res, err := arbortest.PurgeAs(n.Ctx, n.App, sid)
	require.NoError(t, err, "a module's failure does not fail the purge")
	assert.True(t, res.Purged)
	_, err = n.App.Stores.Coord.GetSession(n.Ctx, sid)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	_, still := counter.Value(sid)
	assert.True(t, still, "the counter refused")
	assert.NotContains(t, counter.Calls(sid), "deleted")

	counter.FailDeleted(0)
	n.App.Node.Sweep()
	assert.Contains(t, counter.Calls(sid), "deleted", "the sweep made the call again")
	_, still = counter.Value(sid)
	assert.False(t, still)
}

// Deleting a session removes its session-scoped notes and artifacts (and
// their content) through the memory and artifacts modules' SessionDeleted,
// and its blobs from the blob store; the partition's and the app's stay.
func TestPurgingASessionRemovesItsNotesAndArtifacts(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(arbortest.KeeperApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	open := func() string {
		t.Helper()
		res, err := n.App.CreateSession.Do(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx),
			usecase.CreateSessionCmd{App: app, Params: json.RawMessage(`{"campaign":"ashfall"}`)})
		require.NoError(t, err)
		return res.Session.ID
	}
	sid, other := open(), open()

	put := func(path, body, contentType string) {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, http.MethodPut, n.URL()+"/v1/apps/"+app+"/m/"+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+ops.Token)
		req.Header.Set("Content-Type", contentType)
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		require.Less(t, res.StatusCode, 300, "PUT %s: %s", path, b)
	}
	for _, s := range []string{sid, other} {
		put("memory/notes/scene?session="+s, `{"text":"the mill at dusk","scope":"session/all"}`, "application/json")
		put("artifacts/items/scene/now?session="+s, "the mill at dusk", "text/markdown")
	}
	put("memory/notes/world?partition=ashfall", `{"text":"ash falls","scope":"partition/all"}`, "application/json")
	put("memory/notes/rules?session="+sid, `{"text":"roll high","scope":"app/all"}`, "application/json")
	put("artifacts/items/lore/mill?session="+sid, "the mill is old", "text/markdown")
	put("artifacts/items/rules/dice?session="+sid, "2d6", "text/markdown")
	_, err := n.App.Stores.Artifacts.Put(n.Ctx, sid, "text/plain", []byte("an upload"), "ops", n.Clock.Now())
	require.NoError(t, err)

	mem := n.App.Memory
	viewer := func(s string) memory.Viewer {
		return memory.Viewer{App: app, Partition: "ashfall", Session: s, Operator: true, By: "operator:ops"}
	}
	keys := func(s string) []string {
		t.Helper()
		ns, err := mem.List(n.Ctx, viewer(s), memory.Decl{}, "", "")
		require.NoError(t, err)
		var out []string
		for _, x := range ns {
			out = append(out, x.Key+"@"+x.Session)
		}
		return out
	}
	instances := func(f artifacts.Filter) []string {
		t.Helper()
		f.App = app
		vs, err := n.App.Artifacts.Store().List(n.Ctx, f)
		require.NoError(t, err)
		var out []string
		for _, v := range vs {
			out = append(out, v.Kind+"/"+v.Name)
		}
		return out
	}
	require.ElementsMatch(t, []string{"scene@" + sid, "world@", "rules@"}, keys(sid))
	require.Equal(t, []string{"scene/now"}, instances(artifacts.Filter{SessionTree: sid}))
	blobs, err := n.App.Stores.Artifacts.List(n.Ctx, sid)
	require.NoError(t, err)
	require.Len(t, blobs, 2, "the upload and the scene's content")

	arbortest.CloseAndWait(t, n, sid, arbortest.Caller{Identity: arbortest.Service})
	res, err := arbortest.PurgeAs(n.Ctx, n.App, sid)
	require.NoError(t, err)
	assert.True(t, res.Purged)

	assert.ElementsMatch(t, []string{"world@", "rules@"}, keys(sid), "the session's note went; the partition's and the app's stay")
	assert.ElementsMatch(t, []string{"scene@" + other, "world@", "rules@"}, keys(other), "another session of the partition keeps its own")
	assert.Empty(t, instances(artifacts.Filter{SessionTree: sid}), "the session's artifact went")
	assert.Equal(t, []string{"scene/now"}, instances(artifacts.Filter{SessionTree: other}))
	assert.Equal(t, []string{"lore/mill"}, instances(artifacts.Filter{Scopes: []string{artifacts.PartitionScope("ashfall")}}), "the partition's stays")
	assert.Equal(t, []string{"rules/dice"}, instances(artifacts.Filter{Scopes: []string{artifacts.ScopeApp}}), "the app's stays")
	blobs, err = n.App.Stores.Artifacts.List(n.Ctx, sid)
	require.NoError(t, err)
	assert.Empty(t, blobs, "the session's blobs went")
	blobs, err = n.App.Stores.Artifacts.List(n.Ctx, other)
	require.NoError(t, err)
	assert.Len(t, blobs, 1, "another session's stay")
}

// The node's sweeper applies an app's retention on the injected clock: a
// session closed longer ago than archive_after is archived (the modules
// are told its rows are gone), one closed more recently is not, until it
// is; an archived one is purged once it has been archived longer than
// purge_after.
func TestTheSweeperAppliesRetention(t *testing.T) {
	counter := moduletest.NewCounter()
	n := arbortest.Counting(t, counter, true)
	app := arbortest.PublishCounting(t, n)
	ops := n.Identity("ops", domain.AudienceEmployee)
	old := n.OpenAs(ops, app, nil).Session.ID
	arbortest.CloseAndWait(t, n, old, ops)
	n.Clock.Advance(2 * time.Hour)
	recent := n.OpenAs(ops, app, nil).Session.ID
	arbortest.CloseAndWait(t, n, recent, ops)
	running := n.OpenAs(ops, app, nil).Session.ID
	status := func(id string) domain.SessionStatus {
		t.Helper()
		s, err := n.App.Stores.Coord.GetSession(n.Ctx, id)
		if domain.HasCode(err, "not_found.session") {
			return "purged"
		}
		require.NoError(t, err)
		return s.Status
	}

	n.App.Node.Sweep()
	for _, s := range []string{old, recent} {
		assert.Equal(t, domain.SessionClosed, status(s), "no retention: kept")
	}

	settings, err := n.App.GetAppSettings.Do(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx), app)
	require.NoError(t, err)
	settings.Retention = &domain.RetentionSettings{ArchiveAfter: domain.Retain(time.Hour), PurgeAfter: domain.Retain(2 * time.Hour)}
	n.PutSettings(settings)

	n.App.Node.Sweep()
	assert.Equal(t, domain.SessionArchived, status(old), "closed two hours ago: archived")
	assert.Contains(t, counter.Calls(old), "deleted", "the modules are told its rows are gone")
	assert.Equal(t, domain.SessionClosed, status(recent), "closed just now: kept")

	n.Clock.Advance(61 * time.Minute)
	n.App.Node.Sweep()
	assert.Equal(t, domain.SessionArchived, status(recent), "past the hour: archived")
	assert.Equal(t, domain.SessionArchived, status(old), "archived an hour ago: kept")

	n.Clock.Advance(60 * time.Minute)
	n.App.Node.Sweep()
	assert.Equal(t, domain.SessionStatus("purged"), status(old), "archived two hours ago: purged")
	assert.Equal(t, domain.SessionArchived, status(recent))
	assert.Equal(t, domain.SessionRunning, status(running), "a running session is never touched")
}

// With no retention setting a closed session is archived after 14 days on
// the injected clock, not at 13; "never" keeps it in the tables for good.
func TestRetentionDefaultsToFourteenDaysAndNeverKeeps(t *testing.T) {
	counter := moduletest.NewCounter()
	n := arbortest.Counting(t, counter, true)
	app := arbortest.PublishCounting(t, n)
	ops := n.Identity("ops", domain.AudienceEmployee)
	status := func(id string) domain.SessionStatus {
		t.Helper()
		s, err := n.App.Stores.Coord.GetSession(n.Ctx, id)
		require.NoError(t, err)
		return s.Status
	}
	byDefault := n.OpenAs(ops, app, nil).Session.ID
	arbortest.CloseAndWait(t, n, byDefault, ops)

	n.Clock.Advance(13 * 24 * time.Hour)
	n.App.Node.Sweep()
	assert.Equal(t, domain.SessionClosed, status(byDefault), "closed 13 days ago: kept")
	n.Clock.Advance(24*time.Hour + time.Minute)

	settings, err := n.App.GetAppSettings.Do(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx), app)
	require.NoError(t, err)
	settings.Retention = &domain.RetentionSettings{ArchiveAfter: domain.RetainNever}
	n.PutSettings(settings)
	n.App.Node.Sweep()
	assert.Equal(t, domain.SessionClosed, status(byDefault), `"never": kept past the default`)

	settings, err = n.App.GetAppSettings.Do(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx), app)
	require.NoError(t, err)
	settings.Retention = nil
	n.PutSettings(settings)
	n.App.Node.Sweep()
	assert.Equal(t, domain.SessionArchived, status(byDefault), "closed 14 days ago, no setting: archived")
}
