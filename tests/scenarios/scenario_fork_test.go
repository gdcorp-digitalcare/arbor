package scenarios_test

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

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/usecase"
)

// A fork with both modules (§2.12, §3.4): a session of a campaign keeps a
// session note, a session artifact and a partition note, and its agent has
// answered. The fork copies the session's note and artifact under its own
// session and shares the partition's; it runs on its own (its agent
// answers); a write on either side does not reach the other; deleting the
// origin leaves the fork's copies, content included, readable.
func scnForkWithModules(t *testing.T, boot booter) {
	n := boot(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(arbortest.KeeperApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	ops := n.Identity("ops", domain.AudienceEmployee)
	res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Params: json.RawMessage(`{"campaign":"ashfall"}`)})
	require.NoError(t, err)
	sid := res.Session.ID

	mod := func(method, path, body, contentType string) (int, string) {
		t.Helper()
		var rd io.Reader = http.NoBody
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+"/v1/apps/"+app+"/m/"+path, rd)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+ops.Token)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	must := func(method, path, body, contentType string) string {
		t.Helper()
		code, out := mod(method, path, body, contentType)
		require.Less(t, code, 300, "%s %s: %s", method, path, out)
		return out
	}
	must(http.MethodPut, "memory/notes/scene?session="+sid, `{"text":"the mill at dusk","scope":"session/all"}`, "application/json")
	must(http.MethodPut, "artifacts/items/scene/now?session="+sid, "the mill at dusk", "text/markdown")
	must(http.MethodPut, "memory/notes/world?partition=ashfall", `{"text":"ash falls","scope":"partition/all"}`, "application/json")

	table := n.Say(sid, "table", "what do you keep?", svc)
	led := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, table)) == 1 })
	at := led.Entries[len(led.Entries)-1].Pos
	require.True(t, led.Entries[len(led.Entries)-1].ForkPoint, "a read's last row ends a write: a fork point")
	// the post is a write of its own; its consumption is inside the turn's
	// commit: a fork is offered at the first, refused at the second
	for _, e := range led.Entries {
		if e.Kind == string(domain.KindUserMsg) && e.ToAgent == table {
			assert.Equal(t, e.Entry == "message", e.ForkPoint, "%s at %d", e.Entry, e.Pos)
			if e.Entry == "processed" {
				_, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: e.Pos})
				require.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "a fork inside the turn's commit: %v", err)
				before, after := domain.ForkPointsOf(err)
				// a retry of the message forks there: it arrived at or before
				// it, and is consumed after
				assert.GreaterOrEqual(t, before, e.Seq, "the write end before the consumption is at or after the arrival")
				assert.Less(t, before, e.Pos)
				assert.Greater(t, after, e.Pos)
			}
		}
	}

	fork, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at})
	require.NoError(t, err)
	fid := fork.Session.ID
	require.NotEqual(t, sid, fid)
	forkTable, ok := fork.Agents[table]
	require.True(t, ok, "the fork copies the root: %v", fork.Agents)

	notes := func(s string) map[string]string {
		t.Helper()
		ns, err := n.App.Memory.List(n.Ctx, memory.Viewer{App: app, Partition: "ashfall", Session: s, Operator: true, By: "operator:ops"}, memory.Decl{}, "", "")
		require.NoError(t, err)
		out := map[string]string{}
		for _, x := range ns {
			out[x.Key+"@"+x.Session] = x.Text
		}
		return out
	}
	assert.Equal(t, map[string]string{"scene@" + fid: "the mill at dusk", "world@": "ash falls"}, notes(fid),
		"the fork has its own copy of the session's note and shares the partition's")
	assert.Contains(t, must(http.MethodGet, "artifacts/items/scene/now?session="+fid, "", ""), "the mill at dusk", "the artifact is copied")

	// each side writes; neither reaches the other
	must(http.MethodPut, "memory/notes/scene?session="+fid, `{"text":"the mill burns","scope":"session/all"}`, "application/json")
	must(http.MethodPut, "artifacts/items/scene/now?session="+sid, "the mill at night", "text/markdown")
	assert.Equal(t, "the mill at dusk", notes(sid)["scene@"+sid], "the fork's write stays in the fork")
	assert.Equal(t, "the mill burns", notes(fid)["scene@"+fid])
	assert.Contains(t, must(http.MethodGet, "artifacts/items/scene/now?session="+fid, "", ""), "the mill at dusk", "the origin's write stays in the origin")

	// the fork runs on its own
	n.Say(fid, "table", "and now?", svc)
	fr := n.WaitLedger(fid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, forkTable)) == 2 })
	assert.Len(t, arbortest.Replies(fr, forkTable), 2, "the copied reply and the fork's own")
	assert.Len(t, arbortest.Replies(n.Ledger(sid), table), 1, "the origin did not hear the fork")

	// the origin closed: a fork at its end is born closed (every actor it
	// copies had closed), and the route's answer says so; the calls its
	// fork and its close owe the modules are made with it, and nothing
	// being left to end it, it is purged at once
	arbortest.CloseAndWait(t, n, sid, svc)
	ended := n.Ledger(sid).Entries
	body, err := json.Marshal(map[string]any{"at": ended[len(ended)-1].Pos})
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(n.Ctx, http.MethodPost, n.URL()+"/v1/apps/"+app+"/sessions/"+sid+"/fork", strings.NewReader(string(body)))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+ops.Token)
	req.Header.Set("Content-Type", "application/json")
	answer, err := n.Server().Client().Do(req)
	require.NoError(t, err)
	var closedFork struct {
		SessionID string               `json:"session_id"`
		Status    domain.SessionStatus `json:"status"`
	}
	require.Equal(t, http.StatusCreated, answer.StatusCode)
	require.NoError(t, json.NewDecoder(answer.Body).Decode(&closedFork))
	require.NoError(t, answer.Body.Close())
	assert.Equal(t, domain.SessionClosed, closedFork.Status, "the route answers the fork's real status")
	got, err := n.App.Stores.Coord.GetSession(n.Ctx, closedFork.SessionID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, got.Status, "born closed")
	owed, err := n.App.Stores.Coord.OwedLifecycleCalls(n.Ctx, closedFork.SessionID, 0)
	require.NoError(t, err)
	assert.Empty(t, owed, "the modules heard of the fork and of its close")
	_, err = arbortest.PurgeAs(n.Ctx, n.App, closedFork.SessionID)
	require.NoError(t, err, "a fork born closed is purged at once")

	// the origin purged: the fork keeps its copies
	_, err = arbortest.PurgeAs(n.Ctx, n.App, sid)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"scene@" + fid: "the mill burns", "world@": "ash falls"}, notes(fid))
	assert.Contains(t, must(http.MethodGet, "artifacts/items/scene/now?session="+fid, "", ""), "the mill at dusk", "the fork's artifact outlives its origin")
}

// A fork copies module state as of its position (docs/2026-10-04-design-resource.md
// §5): a session writes a scene artifact and a note, its agent answers
// (the fork point), then the clock moves on and the session writes the
// scene's second version and a new note, rewrites one note and deletes
// another. A fork at the earlier position reads the first version, each
// note as it stood then (the rewritten one's earlier text, the deleted one),
// and the note written after the position is absent from it.
func scnForkCopiesModuleStateAsOfThePosition(t *testing.T, boot booter) {
	n := boot(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(arbortest.KeeperApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	svc := arbortest.Caller{Identity: arbortest.Service}
	ops := n.Identity("ops", domain.AudienceEmployee)
	res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Params: json.RawMessage(`{"campaign":"ashfall"}`)})
	require.NoError(t, err)
	sid := res.Session.ID
	must := func(method, path, body, contentType string) string {
		t.Helper()
		var rd io.Reader = http.NoBody
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+"/v1/apps/"+app+"/m/"+path, rd)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+ops.Token)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		require.Less(t, res.StatusCode, 300, "%s %s: %s", method, path, b)
		return string(b)
	}

	must(http.MethodPut, "artifacts/items/scene/now?session="+sid, "the mill at dusk", "text/markdown")
	must(http.MethodPut, "memory/notes/mood?session="+sid, `{"text":"calm","scope":"session/all"}`, "application/json")
	must(http.MethodPut, "memory/notes/place?session="+sid, `{"text":"the mill","scope":"session/all"}`, "application/json")
	table := n.Say(sid, "table", "what do you keep?", svc)
	led := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, table)) == 1 })
	at := led.Entries[len(led.Entries)-1].Pos
	require.True(t, led.Entries[len(led.Entries)-1].ForkPoint)

	n.Clock.Advance(time.Minute)
	must(http.MethodPut, "artifacts/items/scene/now?session="+sid, "the mill burns", "text/markdown")
	must(http.MethodPut, "memory/notes/omen?session="+sid, `{"text":"smoke","scope":"session/all"}`, "application/json")
	must(http.MethodPut, "memory/notes/mood?session="+sid, `{"text":"afraid","scope":"session/all"}`, "application/json")
	must(http.MethodDelete, "memory/notes/place?session="+sid+"&scope=session/all", "", "")
	assert.Contains(t, must(http.MethodGet, "artifacts/items/scene/now?session="+sid, "", ""), "the mill burns", "the origin moved on")

	fork, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at})
	require.NoError(t, err)
	fid := fork.Session.ID
	require.NotNil(t, fork.Session.ForkedFrom)
	assert.True(t, led.Entries[len(led.Entries)-1].At.Equal(fork.Session.ForkedFrom.AsOf), "as of the position's time")

	got := must(http.MethodGet, "artifacts/items/scene/now?session="+fid, "", "")
	assert.Contains(t, got, "the mill at dusk", "the fork reads the version written by the position")
	assert.NotContains(t, got, "the mill burns")
	ns, err := n.App.Memory.List(n.Ctx, memory.Viewer{App: app, Partition: "ashfall", Session: fid, Operator: true, By: "operator:ops"}, memory.Decl{}, "", "")
	require.NoError(t, err)
	keys := map[string]string{}
	for _, x := range ns {
		if x.Session == fid {
			keys[x.Key] = x.Text
		}
	}
	assert.Equal(t, map[string]string{"mood": "calm", "place": "the mill"}, keys,
		"each note as it stood at the position: the one rewritten after reads its earlier text, the one deleted after is there, the one written after is absent")
}
