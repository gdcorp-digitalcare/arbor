package scenarios_test

import (
	"encoding/json"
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
	"github.com/loaapp/arbor/usecase"
)

// archiveApp is keeperApp with a label a session is found by.
const archiveApp = `import { agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'Keep things.' }).wake('chat');

export default bundle({
  app: 'keeper',
  roots: [table],
  session: { partition: 'campaign', exposed: [table] },
  inputs: { campaign: { type: 'string' } },
  labels: { ticket: { type: 'string' } },
  uses: {
    memory: { scopes: ['session/all', 'partition/all', 'app/all'] },
    artifacts: { kinds: { scene: {}, lore: { across: 'partition' }, rules: { across: 'app' } } },
  },
});
`

// Retention end to end (docs/2026-10-04-design-archive.md, §2.13): two sessions of
// one campaign keep notes and artifacts at the session's, the partition's
// and the app's reach and talk a little; one is closed. The node's sweeper,
// on the app's retention.archive_after and the injected clock, archives it
// once it has been closed long enough: it is found by its label among the
// archived sessions; its ledger and its outbox read back from the archive
// file as they read before; its session notes and artifacts leave the
// modules, its blobs stay beside the archive file; a post to it is
// refused. On retention.purge_after it is purged: the row, the blobs and
// the file go. The partition's and the app's notes and artifacts stay, and
// so does the other session, whole.
func scnRetentionSweep(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(archiveApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)},
		// The clock advances past a day below; the default lifetime (six hours) would
		// close the other session by its own rule, which is not what the last check is about.
		AppWideSettings: domain.AppWideSettings{Lifetime: &domain.LifetimeConfig{Max: domain.Duration(30 * 24 * time.Hour), OnCrash: domain.CrashRetry, MaxRetries: 3, RetryWakes: 5},
			Retention: &domain.RetentionSettings{ArchiveAfter: domain.Retain(time.Hour), PurgeAfter: domain.Retain(24 * time.Hour)}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	svc := arbortest.Caller{Identity: arbortest.Service}
	open := func(ticket string) string {
		t.Helper()
		res, err := n.App.CreateSession.Do(svc.Context(n.Ctx),
			usecase.CreateSessionCmd{App: app, Params: json.RawMessage(`{"campaign":"ashfall"}`), Labels: map[string]string{"ticket": ticket}})
		require.NoError(t, err)
		return res.Session.ID
	}
	sid, other := open("T-1"), open("T-2")
	put := func(path, body, contentType string) {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, http.MethodPut, n.URL()+"/v1/apps/"+app+"/m/"+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+ops.Token)
		req.Header.Set("Content-Type", contentType)
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Less(t, res.StatusCode, 300, "PUT %s", path)
	}
	for _, s := range []string{sid, other} {
		put("memory/notes/scene?session="+s, `{"text":"the mill at dusk","scope":"session/all"}`, "application/json")
		put("artifacts/items/scene/now?session="+s, "the mill at dusk", "text/markdown")
		_, err := n.App.Stores.Artifacts.Put(n.Ctx, s, "text/plain", []byte("an upload"), "ops", n.Clock.Now())
		require.NoError(t, err)
	}
	put("memory/notes/world?partition=ashfall", `{"text":"ash falls","scope":"partition/all"}`, "application/json")
	put("memory/notes/rules?session="+sid, `{"text":"roll high","scope":"app/all"}`, "application/json")
	put("artifacts/items/lore/mill?session="+sid, "the mill is old", "text/markdown")
	put("artifacts/items/rules/dice?session="+sid, "2d6", "text/markdown")
	table := n.Say(sid, "table", "what is at the mill?", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, table)) > 0 })

	keys := func(s string) []string {
		t.Helper()
		ns, err := n.App.Memory.List(n.Ctx, memory.Viewer{App: app, Partition: "ashfall", Session: s, Operator: true, By: "operator:ops"}, memory.Decl{}, "", "")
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
	blobs := func(s string) int {
		t.Helper()
		bs, err := n.App.Stores.Artifacts.List(n.Ctx, s)
		require.NoError(t, err)
		return len(bs)
	}
	// what an operator reads of the ledger and of the outbox, as the wire has it
	reads := func(s string) (string, string) {
		t.Helper()
		l, err := arbortest.CallAs(ops.Context(n.Ctx), n.App.ReadLedger.Coord, s, "", n.App.ReadLedger.Do, usecase.ReadLedgerQuery{Limit: 1000})
		require.NoError(t, err)
		l.Session = domain.Session{} // the row moves to archived; the rest must not
		o, err := arbortest.CallAs(ops.Context(n.Ctx), n.App.ReadOutbox.Coord, s, "", n.App.ReadOutbox.Do, usecase.ReadOutboxQuery{})
		require.NoError(t, err)
		lb, err := json.Marshal(l)
		require.NoError(t, err)
		ob, err := json.Marshal(o)
		require.NoError(t, err)
		return string(lb), string(ob)
	}
	status := func(s string) domain.SessionStatus {
		t.Helper()
		row, err := n.App.Stores.Coord.GetSession(n.Ctx, s)
		if domain.HasCode(err, "not_found.session") {
			return "purged"
		}
		require.NoError(t, err)
		return row.Status
	}
	require.ElementsMatch(t, []string{"scene@" + sid, "world@", "rules@"}, keys(sid))
	require.Equal(t, []string{"scene/now"}, instances(artifacts.Filter{SessionTree: sid}))
	held := blobs(sid) // the upload, the scene's content, the turn's exchange record
	require.GreaterOrEqual(t, held, 2)

	// what an operator reads of the session and of its costs, and what the
	// other reads answer, as the wire has them (the row itself moves to
	// archived; the rest must not)
	views := func(s string) (string, string, string) {
		t.Helper()
		v, err := arbortest.Call0(ops.Context(n.Ctx), n.App.GetSession.Coord, s, n.App.GetSession.Do)
		require.NoError(t, err)
		require.NotEmpty(t, v.Agents)
		v.Session = domain.Session{}
		cs, err := arbortest.Call0(ops.Context(n.Ctx), n.App.ReadCosts.Coord, s, n.App.ReadCosts.Do)
		require.NoError(t, err)
		require.NotEmpty(t, cs.Agents)
		root, err := arbortest.CallAs(ops.Context(n.Ctx), n.App.Roots.Coord, s, "", n.App.Roots.FindRoot, "table")
		require.NoError(t, err)
		require.NotNil(t, root.Agent, "the root's row is found")
		vb, err := json.Marshal(v)
		require.NoError(t, err)
		cb, err := json.Marshal(cs)
		require.NoError(t, err)
		rb, err := json.Marshal(root)
		require.NoError(t, err)
		return string(vb), string(cb), string(rb)
	}

	arbortest.CloseAndWait(t, n, sid, svc)
	ledger, outbox := reads(sid)
	view, costs, rootRow := views(sid)
	n.App.Node.Sweep()
	assert.Equal(t, domain.SessionClosed, status(sid), "closed just now: kept")

	n.Clock.Advance(61 * time.Minute)
	n.App.Node.Sweep()
	require.Equal(t, domain.SessionArchived, status(sid), "past archive_after: archived")
	found, err := n.App.Stores.Coord.FindSessions(n.Ctx, domain.SessionFilter{App: app, Status: domain.SessionArchived, Labels: map[string]string{"ticket": "T-1"}})
	require.NoError(t, err)
	require.Len(t, found, 1, "found by its label among the archived sessions")
	assert.Equal(t, sid, found[0].ID)
	require.NotNil(t, found[0].Archive)
	listed, err := n.App.Stores.Coord.FindSessions(n.Ctx, domain.SessionFilter{App: app, Labels: map[string]string{"ticket": "T-1"}})
	require.NoError(t, err)
	assert.Empty(t, listed, "a listing that does not ask for archived sessions leaves it out")
	agents, err := n.App.Stores.Coord.ListAgents(n.Ctx, sid)
	require.NoError(t, err)
	assert.Empty(t, agents, "its rows left the kernel's tables")

	l2, o2 := reads(sid)
	assert.JSONEq(t, ledger, l2, "the ledger reads back from the archive as it read before")
	assert.JSONEq(t, outbox, o2, "and the outbox")
	view2, costs2, rootRow2 := views(sid)
	assert.JSONEq(t, view, view2, "the session view lists the actors it listed before, read from the archive")
	assert.JSONEq(t, costs, costs2, "the costs read lists each actor's spend as before")
	assert.JSONEq(t, rootRow, rootRow2, "a root is found by name as before")
	_, err = arbortest.CallAs(ops.Context(n.Ctx), n.App.Tail.Coord, sid, "", n.App.Tail.ByID, table)
	assert.True(t, domain.HasCode(err, domain.CodeSessionArchived), "a live tail of an archived session is refused, not not_found: %v", err)
	firstBlob, err := n.App.Stores.Artifacts.List(n.Ctx, sid)
	require.NoError(t, err)
	require.NotEmpty(t, firstBlob)
	opsCaller, err := usecase.Callers{Coord: n.App.Stores.Coord}.Session(ops.Context(n.Ctx), sid)
	require.NoError(t, err)
	_, _, err = n.App.Blobs.Get(ops.Context(n.Ctx), opsCaller, firstBlob[0].Ref)
	assert.NoError(t, err, "an archived session's blobs stay readable beside the archive file")
	waiting, err := arbortest.Call0(ops.Context(n.Ctx), n.App.ListCalls.Coord, sid, n.App.ListCalls.Do)
	require.NoError(t, err)
	assert.Empty(t, waiting, "no actor of an archived session holds a call")
	people, err := arbortest.Call0(ops.Context(n.Ctx), n.App.Stores.Coord, sid, n.App.ListParticipants.Do)
	require.NoError(t, err)
	assert.NotNil(t, people)
	_, err = arbortest.CallAs(svc.Context(n.Ctx), n.App.PostMessage.Coord, sid, "", n.App.PostMessage.Do, usecase.PostMessageCmd{AgentID: table, Payload: json.RawMessage(`{"text":"anyone?"}`)})
	assert.True(t, domain.HasCode(err, domain.CodeSessionArchived), "a post is refused: %v", err)

	assert.ElementsMatch(t, []string{"world@", "rules@"}, keys(sid), "the session's note left the module (it is in the archive); the partition's and the app's stay")
	assert.Empty(t, instances(artifacts.Filter{SessionTree: sid}), "the session's artifact left the module")
	assert.Equal(t, held+1, blobs(sid), "its blobs stay, beside the archive file")
	assert.ElementsMatch(t, []string{"scene@" + other, "world@", "rules@"}, keys(other), "the other session keeps its own")
	assert.Equal(t, []string{"scene/now"}, instances(artifacts.Filter{SessionTree: other}))

	n.Clock.Advance(24*time.Hour + time.Minute)
	n.App.Node.Sweep()
	assert.Equal(t, domain.SessionStatus("purged"), status(sid), "past purge_after: purged")
	assert.Zero(t, blobs(sid), "its blobs and its archive file went")
	page, err := n.App.Stores.Coord.LedgerSince(n.Ctx, sid, 0, 10)
	assert.True(t, err != nil || len(page) == 0, "no ledger left: %v", page)

	assert.Equal(t, []string{"lore/mill"}, instances(artifacts.Filter{Scopes: []string{artifacts.PartitionScope("ashfall")}}), "the partition's stays")
	assert.Equal(t, []string{"rules/dice"}, instances(artifacts.Filter{Scopes: []string{artifacts.ScopeApp}}), "the app's stays")
	assert.Equal(t, 2, blobs(other), "the other session's stay")
	assert.Equal(t, domain.SessionRunning, status(other), "the sweep never touches a session that is not closed")
}
