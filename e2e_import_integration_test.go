//go:build integration

package arbor_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// publishSeed publishes one seed app as seed does (build, settings, the
// same sources again for a revision with them) and returns its name.
func (s *e2e) publishSeed(dir string) string {
	s.t.Helper()
	appDir := filepath.Join("examples", "seed", dir)
	settings, err := arbor.ReadSettingsFile(filepath.Join(appDir, "settings.yaml"))
	require.NoError(s.t, err)
	src, err := usecase.CollectBundleSources(appDir, "app.ts")
	require.NoError(s.t, err)
	for i := 0; i < 2; i++ {
		var res struct {
			OK          bool              `json:"ok"`
			Diagnostics []json.RawMessage `json:"diagnostics"`
		}
		s.must(http.StatusOK, http.MethodPost, "/v1/admin/build", s.svcTok,
			map[string]any{"app": settings.App, "entry": src.Entry, "files": src.Files, "publish": true, "dev": true, "label": "latest"}, &res)
		require.True(s.t, res.OK, "%s: %s", dir, res.Diagnostics)
		if i == 0 {
			s.must(http.StatusOK, http.MethodPut, "/v1/admin/apps/"+url.PathEscape(settings.App)+"/settings/environment", s.svcTok, settings, nil)
		}
	}
	return settings.App
}

// A case's prefix on the real stores (model.md §2.13 "Import"): a session
// of the echo app talks twice; its archive file cut after the first reply
// (GET …/archive?head=) imports on a node off --dev as a replay (POST
// /v1/apps/{app}/sessions/import, the file as the body), Postgres writing
// it in one import_session; the replay holds the first exchange and not the
// second, is listed only as a replay, and runs on: its root answers the
// next message.
func TestE2EAPrefixImportsAndRunsAsAReplayOnRealStores(t *testing.T) {
	s := bootE2E(t, true)
	s.model.SetResponder(func(model.Request) scripted.Reply { return scripted.Text("unused: an actor has no loop") })
	app := s.publishSeed("01-echo")
	ses := s.open(app, nil)
	front := ses.Roots["front"]
	s.say(ses, "one")
	first := s.waitLedger(ses.ID, "the first reply", func(v ledgerView) bool { return len(v.replies(front)) == 1 })
	head := first.Entries[len(first.Entries)-1].Pos
	s.say(ses, "two")
	s.waitLedger(ses.ID, "the second reply", func(v ledgerView) bool { return len(v.replies(front)) == 2 })

	status, file := s.call(http.MethodGet, "/v1/admin/sessions/"+ses.ID+"/archive?head="+strconv.FormatInt(head, 10), s.svcTok, nil)
	require.Equal(t, http.StatusOK, status, string(file))

	options := url.QueryEscape(`{"replay":true,"labels":{}}`)
	req, err := http.NewRequestWithContext(s.ctx, http.MethodPost, s.srv.URL+"/v1/apps/"+url.PathEscape(app)+"/sessions/import?options="+options, bytes.NewReader(file))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+s.svcTok)
	req.Header.Set("Content-Type", "application/gzip")
	res, err := s.srv.Client().Do(req)
	require.NoError(t, err)
	raw, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	require.Equal(t, http.StatusCreated, res.StatusCode, string(raw))
	var imported struct {
		ID       string            `json:"id"`
		Kind     string            `json:"kind"`
		Imported map[string]any    `json:"imported"`
		Agents   map[string]string `json:"agents"`
	}
	require.NoError(t, json.Unmarshal(raw, &imported), string(raw))
	assert.Equal(t, "replay", imported.Kind)
	require.NotNil(t, imported.Imported)
	assert.Equal(t, float64(head), imported.Imported["head"])
	ifront := imported.Agents[front]
	require.NotEmpty(t, ifront, "the root, renamed: %s", raw)
	assert.NotEqual(t, front, ifront)

	v := s.ledger(imported.ID)
	assert.Equal(t, []string{"one"}, v.replies(ifront), "the prefix: the first exchange, not the second:\n%s", v.dump())

	var listed struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
	}
	ids := func(q string) []string {
		t.Helper()
		listed.Sessions = nil
		s.must(http.StatusOK, http.MethodGet, "/v1/sessions?app="+url.QueryEscape(app)+q, s.svcTok, nil, &listed)
		var out []string
		for _, x := range listed.Sessions {
			out = append(out, x.ID)
		}
		return out
	}
	assert.Equal(t, []string{ses.ID}, ids(""), "the replay is not in the everyday listing")
	assert.Equal(t, []string{imported.ID}, ids("&kind=replay"))

	s.must(http.StatusAccepted, http.MethodPost, "/v1/apps/"+app+"/sessions/"+imported.ID+"/agents/"+ifront+"/messages", s.svcTok,
		map[string]any{"payload": map[string]string{"text": "three"}}, nil)
	s.app.Node.Kick()
	v = s.waitLedger(imported.ID, "the replay's reply", func(v ledgerView) bool { return len(v.replies(ifront)) == 2 })
	assert.Equal(t, []string{"one", "three"}, v.replies(ifront))
	orig := s.ledger(ses.ID)
	assert.Equal(t, []string{"one", "two"}, orig.replies(front), "the origin is untouched")
}
