package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// viewServer answers every request with body, recording the request URIs.
func viewServer(t *testing.T, body string) (*cliConfig, *[]string) {
	t.Helper()
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	t.Chdir(t.TempDir())
	return &cliConfig{Server: srv.URL, Token: "tok"}, &got
}

const configurationBody = `{"app":"care","revision":2,"release":"2.0.0","settings_version":3,"previous":1,
 "fields":[{"key":"var","path":"var","type":"map","home":"any","fields":[
   {"key":"var.TONE","path":"var.*","home":"any","default":"warm","override":"terse","effective":"terse"},
   {"key":"var.X","path":"var.*","home":"any","default":null,"override":null,"effective":null}]},
  {"key":"model","path":"model","type":"map","home":"environment","fields":[
   {"key":"model.fast","path":"model.*","type":"object","home":"environment","fields":[
    {"key":"model.fast.model","path":"model.*.model","type":"string","home":"environment","default":null,"override":"m1","effective":"m1"}]}]}],
 "diff":[{"key":"var.TONE","change":"changed","from":"warm","to":"terse"}]}`

func TestSettingsTreeReadsTheConfigurationView(t *testing.T) {
	cfg, got := viewServer(t, configurationBody)
	for _, c := range []struct {
		args []string
		uri  string
	}{
		{[]string{"tree", "--app", "care", "--json"}, "GET /v1/admin/apps/care/view/configuration"},
		{[]string{"tree", "--app", "care", "--revision", "2", "--json"}, "GET /v1/admin/apps/care/view/configuration?revision=2"},
		{[]string{"tree", "--app", "care", "--draft", "--json"}, "GET /v1/admin/apps/care/view/configuration?draft=true"},
	} {
		cmd := newSettingsCmd(cfg)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(c.args)
		require.NoError(t, cmd.ExecuteContext(context.Background()), "%v", c.args)
		assert.JSONEq(t, configurationBody, out.String(), "%v: the route's body", c.args)
		assert.Equal(t, c.uri, (*got)[len(*got)-1])
	}

	cmd := newSettingsCmd(cfg)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"tree", "--app", "care"})
	require.NoError(t, cmd.ExecuteContext(context.Background()))
	assert.Equal(t, `care on local, r2 (release 2.0.0):
  var.TONE = "terse" (default "warm")
  model.fast.model = "m1" [environment]
Changed since r1:
  var.TONE: "warm" → "terse"
`, out.String())

	cmd = newSettingsCmd(cfg)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"tree", "--app", "care", "--draft", "--revision", "2"})
	assert.Error(t, cmd.ExecuteContext(context.Background()), "--draft and --revision are exclusive")
}

func TestSettingsDriftReadsTheDriftView(t *testing.T) {
	const body = `{"app":"care","revision":1,"pinned_settings_version":1,"settings_version":2,
	  "keys":[{"key":"var.TONE","change":"changed","from":"terse","to":"warm"}],"drifted":true,"draft":false,"publish_pending":true}`
	cfg, got := viewServer(t, body)
	cmd := newSettingsCmd(cfg)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"drift", "--app", "care", "--json"})
	require.NoError(t, cmd.ExecuteContext(context.Background()))
	assert.JSONEq(t, body, out.String())
	assert.Equal(t, []string{"GET /v1/admin/apps/care/view/drift"}, *got)

	cmd = newSettingsCmd(cfg)
	out.Reset()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"drift", "--app", "care"})
	require.NoError(t, cmd.ExecuteContext(context.Background()))
	assert.Equal(t, `care on local: the live configuration against r1, which latest names:
  var.TONE: "terse" → "warm"
Sessions run what latest pinned until the next publish (arbor deploy, or arbor draft publish --env local).
`, out.String())
}

func TestReleaseCapabilitiesReadsTheCapabilitiesView(t *testing.T) {
	const body = `{"app":"care","release":"1.0.0","revision":null,"against":"live","settings_version":2,
	  "capabilities":[{"name":"arbor:http","kind":"host","declared":true,"state":"refused","policy":false,"check":"refused","detail":"the environment refuses arbor:http"},
	  {"name":"arbor:shell","declared":false,"state":"granted","policy":true}],
	  "connections":[{"name":"jira","provider":"atlassian","scopes":["read:jira-work"],"as":["participant"],"recipe":"present","not_offered":["read:jira-work"]},
	  {"name":"repo","provider":"github","scopes":[],"as":["participant","app"],"recipe":"incomplete"},
	  {"name":"team","provider":"microsoft","scopes":[],"as":["partition"],"role":"admin","recipe":"absent"}]}`
	cfg, got := viewServer(t, body)
	for _, c := range []struct {
		args []string
		uri  string
	}{
		{[]string{"capabilities", "--app", "care", "--json"}, "GET /v1/admin/apps/care/view/capabilities?release=latest"},
		{[]string{"capabilities", "1.0.0", "--app", "care", "--json"}, "GET /v1/admin/apps/care/view/capabilities?release=1.0.0"},
		{[]string{"capabilities", "--revision", "3", "--app", "care", "--json"}, "GET /v1/admin/apps/care/view/capabilities?revision=3"},
	} {
		cmd := newReleaseCmd(cfg)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(c.args)
		require.NoError(t, cmd.ExecuteContext(context.Background()), "%v", c.args)
		assert.JSONEq(t, body, out.String())
		assert.Equal(t, c.uri, (*got)[len(*got)-1])
	}
	cmd := newReleaseCmd(cfg)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"capabilities", "--app", "care"})
	require.NoError(t, cmd.ExecuteContext(context.Background()))
	assert.Equal(t, `care 1.0.0 on local, against the live configuration:
  arbor:http: refused (false), refused: the environment refuses arbor:http
  arbor:shell: granted (true), not declared
Connections:
  jira: atlassian, held by participant, scopes read:jira-work; recipe present; not offered: read:jira-work
  repo: github, held by participant then app, no scopes declared (the provider's defaults apply; declare what the app needs); recipe incomplete (complete it: arbor admin recipe set github)
  team: microsoft, held by partition (role admin), no scopes declared (the provider's defaults apply; declare what the app needs); recipe absent (put it: arbor admin recipe set microsoft)
`, out.String())

	cmd = newReleaseCmd(cfg)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"capabilities", "v1", "--app", "care"})
	assert.Error(t, cmd.ExecuteContext(context.Background()), "not a version")
}

func TestReleaseTreeAndDiffReadTheirViews(t *testing.T) {
	const tree = `{"app":"care","release":"1.2.0","digest":"d","entry":"app.ts","files":2,"size":5,
	  "tree":[{"name":"src","path":"src","kind":"dir","size":1,"children":[{"name":"x.ts","path":"src/x.ts","kind":"ts","size":1}]},
	  {"name":"app.ts","path":"app.ts","kind":"ts","size":4}]}`
	cfg, got := viewServer(t, tree)
	cmd := newReleaseCmd(cfg)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"tree", "1.2.0", "--app", "care", "--json"})
	require.NoError(t, cmd.ExecuteContext(context.Background()))
	assert.JSONEq(t, tree, out.String())
	assert.Equal(t, "GET /v1/admin/apps/care/view/release-tree?release=1.2.0", (*got)[len(*got)-1])
	cmd = newReleaseCmd(cfg)
	out.Reset()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"tree", "--app", "care"})
	require.NoError(t, cmd.ExecuteContext(context.Background()))
	assert.Equal(t, "care 1.2.0 on local: 2 files, 5 bytes, entry app.ts\n  src/\n    x.ts  1\n  app.ts  4\n", out.String())
	assert.Equal(t, "GET /v1/admin/apps/care/view/release-tree?release=latest", (*got)[len(*got)-1])

	const diff = `{"app":"care","from":"1.1.0","to":"1.2.0","from_sources":true,"to_sources":true,
	  "files":[{"path":"app.ts","change":"changed","diff":"--- a/app.ts\n+++ b/app.ts\n@@ -1 +1 @@\n-one\n+two\n"}],"declarations":{},"empty":false}`
	cfg, got = viewServer(t, diff)
	for _, c := range []struct {
		args []string
		uri  string
	}{
		{[]string{"diff", "1.2.0", "--app", "care", "--json"}, "GET /v1/admin/apps/care/view/release-diff?release=1.2.0"},
		{[]string{"diff", "--from", "1.0.0", "--app", "care", "--json"}, "GET /v1/admin/apps/care/view/release-diff?from=1.0.0&release=latest"},
		{[]string{"diff", "--from=", "--app", "care", "--json"}, "GET /v1/admin/apps/care/view/release-diff?from=&release=latest"},
	} {
		cmd := newReleaseCmd(cfg)
		out.Reset()
		cmd.SetOut(&out)
		cmd.SetArgs(c.args)
		require.NoError(t, cmd.ExecuteContext(context.Background()), "%v", c.args)
		assert.JSONEq(t, diff, out.String())
		assert.Equal(t, c.uri, (*got)[len(*got)-1])
	}
	cmd = newReleaseCmd(cfg)
	out.Reset()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"diff", "--app", "care"})
	require.NoError(t, cmd.ExecuteContext(context.Background()))
	assert.Equal(t, "care on local: 1.1.0 → 1.2.0\n--- a/app.ts\n+++ b/app.ts\n@@ -1 +1 @@\n-one\n+two\n", out.String())
}
