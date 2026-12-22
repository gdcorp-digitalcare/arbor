package arbor_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/usecase"
)

// A session's archive file (GET …/archive, written now for a session not
// archived) imports on another node as a replay (model.md §2.13 "Import"):
// a node with no session of its own, only the same app published (the same
// build, by digest). The import runs the archived pin, carries the
// archive's history (its agent's next model call reads the conversation it
// had; its actor's module state is restored from the export, the counter
// going on from where it stood), names where it came from (params.import)
// and no origin session; a live import is refused off --dev, a file that
// is no archive is req.invalid.archive, and a node without the build is
// not_found.build with the digest.
func TestAnArchiveImportsOnAnotherNodeAsAReplay(t *testing.T) {
	prodCounter := moduletest.NewCounter()
	prod := arbortest.Counting(t, prodCounter, false)
	app := arbortest.PublishCounting(t, prod)
	ops := prod.Identity("ops", domain.AudienceEmployee)
	ses := prod.OpenAs(ops, app, nil)
	sid := ses.Session.ID
	table := prod.Say(sid, "table", "count the apples", ops)
	prod.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, table)) > 0 })
	tally := prod.Say(sid, "tally", "count", ops)
	prod.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) > 0 })
	origin := prod.WaitQuiet(sid)
	v, _ := prodCounter.Value(sid)
	require.Equal(t, int64(13), v)

	rec, file, err := arbortest.ArchiveFileAs(prod.Ctx, prod.App, sid, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(len(file)), rec.Size)

	ciCounter := moduletest.NewCounter()
	ci := arbortest.Counting(t, ciCounter, false)
	require.Equal(t, app, arbortest.PublishCounting(t, ci))
	ciOps := ci.Identity("ops", domain.AudienceEmployee)

	_, err = ci.App.ImportSession.Do(ciOps.Context(ci.Ctx), usecase.ImportSessionCmd{App: app, File: bytes.NewReader(file)})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a live import off --dev: %v", err)
	_, err = ci.App.ImportSession.Do(ciOps.Context(ci.Ctx), usecase.ImportSessionCmd{App: app, File: strings.NewReader("not an archive"), Kind: domain.SessionReplay})
	assert.True(t, domain.HasCode(err, usecase.CodeInvalidArchive), "a file that is no archive: %v", err)

	res, err := ci.App.ImportSession.Do(ciOps.Context(ci.Ctx), usecase.ImportSessionCmd{App: app, File: bytes.NewReader(file), Kind: domain.SessionReplay,
		Labels: map[string]string{}})
	require.NoError(t, err)
	imp := res.Session
	assert.Equal(t, domain.SessionReplay, imp.Kind)
	assert.Nil(t, imp.ForkedFrom, "no origin on this node")
	assert.Equal(t, ses.Session.Build, imp.Build, "the archived pin")
	mark, ok := domain.ImportOf(imp.Params)
	require.True(t, ok)
	assert.Equal(t, ses.Session.Build, mark.Digest)
	assert.Equal(t, rec.Head, mark.Head)
	assert.True(t, mark.Replay)
	_, isFork := domain.ForkOf(imp.Params)
	assert.False(t, isFork)
	got := ci.Ledger(imp.ID)
	require.Len(t, got.Entries, len(origin.Entries)+1, "the imported event, then the archive's rows")
	assert.Equal(t, domain.LedgerEventImported, got.Entries[0].Kind)

	// the module's state came with it: the counter goes on from 13
	ciTally := res.Agents[tally]
	require.NotEmpty(t, ciTally)
	v, _ = ciCounter.Value(imp.ID)
	assert.Equal(t, int64(13), v, "the export restored")
	assert.Contains(t, ciCounter.Calls(imp.ID), "imported:"+sid)
	svc := arbortest.Caller{Identity: arbortest.Service} // an import, as a fork, has no participant of the archive's
	ci.Say(imp.ID, "tally", "count", svc)
	r := ci.WaitLedger(imp.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, ciTally)) > 1 })
	assert.Equal(t, `tally {"value":23}`, arbortest.Replies(r, ciTally)[1])

	// the agent's next call reads the conversation it had on the other node
	ciTable := res.Agents[table]
	ci.Say(imp.ID, "table", "and the pears", svc)
	ci.WaitLedger(imp.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, ciTable)) > 1 })
	reqs := ci.Model.Requests()
	require.NotEmpty(t, reqs)
	window, _ := json.Marshal(reqs[0].Items)
	assert.Contains(t, string(window), "count the apples", "the imported history is in the window")
	assert.Contains(t, string(window), "and the pears")

	// a node without the build has nothing to run the archived pin with
	bare := arbortest.Counting(t, moduletest.NewCounter(), false)
	_, err = bare.App.ImportSession.Do(bare.Identity("ops", domain.AudienceEmployee).Context(bare.Ctx), usecase.ImportSessionCmd{App: app, File: bytes.NewReader(file), Kind: domain.SessionReplay})
	require.True(t, domain.HasCode(err, "not_found.build"), "%v", err)
	require.NotEmpty(t, domain.As(err).Details)
	assert.Equal(t, ses.Session.Build, domain.As(err).Details[0].Value)
}

// The route (POST /v1/apps/{app}/sessions/import): the archive file as the
// body, the options as JSON in the query; 201 with the session view (its
// imported origin) and the agents' new ids; a participant's token is
// refused (an operator's route); a prefix of the session (GET
// …/archive?head=) imports at that position.
func TestTheImportRoute(t *testing.T) {
	n := arbortest.Counting(t, moduletest.NewCounter(), true)
	app := arbortest.PublishCounting(t, n)
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	tally := n.Say(sid, "tally", "count", ops)
	first := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) > 0 })
	n.Say(sid, "tally", "count", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) > 1 })
	n.WaitQuiet(sid)
	head := first.Entries[len(first.Entries)-1].Pos

	get := func(path, token string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, http.MethodGet, n.URL()+path, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b
	}
	post := func(path, token string, body []byte) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, http.MethodPost, n.URL()+path, bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/gzip")
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	code, file := get("/v1/admin/sessions/"+sid+"/archive?head="+itoa64(head), ops.Token)
	require.Equal(t, http.StatusOK, code, string(file))

	options := url.QueryEscape(`{"replay":true,"until":{"steps":5},"labels":{}}`)
	code, out := post("/v1/apps/"+app+"/sessions/import?options="+options, ops.Token, file)
	require.Equal(t, http.StatusCreated, code, "%v", out)
	assert.Equal(t, "replay", out["kind"])
	imported, _ := out["imported"].(map[string]any)
	require.NotNil(t, imported, "the session view says it was imported: %v", out)
	assert.Equal(t, float64(head), imported["head"])
	agents, _ := out["agents"].(map[string]any)
	assert.NotEmpty(t, agents[tally])
	assert.Nil(t, out["forked_from"])
	newID, _ := out["id"].(string)
	l := n.Ledger(newID)
	var replies int
	for _, e := range l.Entries {
		if e.Entry == "outbox" && e.Kind == "reply" {
			replies++
		}
	}
	assert.Equal(t, 1, replies, "the prefix: the first turn's reply, not the second's")

	player := n.Identity("pat", "player")
	code, out = post("/v1/apps/"+app+"/sessions/import?options="+options, player.Token, file)
	assert.Equal(t, http.StatusForbidden, code, "%v", out)
	code, out = post("/v1/apps/"+app+"/sessions/import", ops.Token, []byte("nope"))
	assert.Equal(t, http.StatusBadRequest, code, "%v", out)
	assert.Equal(t, usecase.CodeInvalidArchive, out["code"])
}
