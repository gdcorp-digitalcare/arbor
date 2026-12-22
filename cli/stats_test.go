package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `arbor stats` reads the app's stats by revision (or ingress), or every
// app's by app, over a window.
func TestStatsRequests(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"window":"24h","by":"revision","rows":[]}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL, Token: "tok"}
	run := func(args ...string) error {
		c := newStatsCmd(cfg)
		c.SetOut(io.Discard)
		c.SetErr(io.Discard)
		c.SetArgs(args)
		return c.ExecuteContext(context.Background())
	}
	require.NoError(t, run("--app", "care", "--by", "revision", "--window", "24h"))
	require.NoError(t, run("--app", "care", "--by", "ingress", "--window", "7d"))
	require.NoError(t, run("--app", "care", "--by", "ingress"))
	require.NoError(t, run("--app", "care"))
	require.NoError(t, run("--window", "1h"))
	assert.Equal(t, []string{
		"/v1/admin/apps/care/stats?by=revision&window=24h",
		"/v1/admin/apps/care/stats?by=ingress&window=7d",
		"/v1/admin/apps/care/stats?by=ingress&window=24h",
		"/v1/admin/apps/care/stats?by=revision&window=24h",
		"/v1/admin/stats?by=app&window=1h",
	}, got)
	assert.Error(t, run("--by", "revision"), "grouping by revision needs an app")
	assert.Error(t, run("--by", "ingress"), "grouping by ingress needs an app")
	assert.Len(t, got, 5, "nothing sent")
}

// `arbor stats --by actor` reads an app's actors; `--by model` the
// models, of an app or of every app (the fleet's route).
func TestStatsByActorAndModel(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"window":"24h","by":"actor","source":"metrics","rows":[]}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL, Token: "tok"}
	run := func(args ...string) error {
		c := newStatsCmd(cfg)
		c.SetOut(io.Discard)
		c.SetErr(io.Discard)
		c.SetArgs(args)
		return c.ExecuteContext(context.Background())
	}
	require.NoError(t, run("--app", "rpg", "--by", "actor"))
	require.NoError(t, run("--app", "rpg", "--by", "model", "--window", "1h"))
	require.NoError(t, run("--by", "model"))
	assert.Equal(t, []string{
		"/v1/admin/apps/rpg/stats?by=actor&window=24h",
		"/v1/admin/apps/rpg/stats?by=model&window=1h",
		"/v1/admin/stats?by=model&window=24h",
	}, got)
	assert.Error(t, run("--by", "actor"), "an actor's name is an app's: grouping by actor needs an app")
	assert.Len(t, got, 3, "nothing sent")
}

// Inside a project, a grouping that needs an app reads the project's app
// (walkthrough 2026-10-25 §1 item 3); the fleet's groupings stay the
// fleet's, and --app still names another.
func TestStatsDefaultsToTheProjectsApp(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"window":"24h","by":"revision","rows":[]}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "arbor.yaml"), []byte("name: care\n"), 0o644))
	t.Chdir(dir)
	cfg := &cliConfig{Server: srv.URL, Token: "tok"}
	run := func(args ...string) error {
		c := newStatsCmd(cfg)
		c.SetOut(io.Discard)
		c.SetErr(io.Discard)
		c.SetArgs(args)
		return c.ExecuteContext(context.Background())
	}
	require.NoError(t, run("--by", "revision"))
	require.NoError(t, run("--by", "actor", "--window", "1h"))
	require.NoError(t, run("--by", "revision", "--app", "other"))
	require.NoError(t, run("--by", "app"))
	require.NoError(t, run("--by", "model"))
	require.NoError(t, run())
	assert.Equal(t, []string{
		"/v1/admin/apps/care/stats?by=revision&window=24h",
		"/v1/admin/apps/care/stats?by=actor&window=1h",
		"/v1/admin/apps/other/stats?by=revision&window=24h",
		"/v1/admin/stats?by=app&window=24h",
		"/v1/admin/stats?by=model&window=24h",
		"/v1/admin/stats?by=app&window=24h",
	}, got)
}
