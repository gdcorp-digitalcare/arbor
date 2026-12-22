package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// `arbor label` moves a label with a PUT on the revision's label route,
// removes one with a DELETE and lists them; the label is the argument, with
// no default.
func TestLabelRequests(t *testing.T) {
	var reqs []struct {
		method, path string
		body         map[string]any
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		reqs = append(reqs, struct {
			method, path string
			body         map[string]any
		}{r.Method, r.URL.Path, body})
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok": true}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL, Token: "tok"}

	label := newLabelCmd(cfg)
	label.SetArgs([]string{"set", "stable", "--app", "care", "--revision", "3"})
	label.SetOut(io.Discard)
	require.NoError(t, label.ExecuteContext(context.Background()))
	require.Len(t, reqs, 1)
	assert.Equal(t, "PUT", reqs[0].method)
	assert.Equal(t, "/v1/admin/apps/care/revisions/3/labels/stable", reqs[0].path)
	assert.Nil(t, reqs[0].body, "the path names everything")

	label = newLabelCmd(cfg)
	label.SetArgs([]string{"rm", "stable", "--app", "care", "--revision", "3", "--yes"})
	label.SetOut(io.Discard)
	require.NoError(t, label.ExecuteContext(context.Background()))
	require.Len(t, reqs, 2)
	assert.Equal(t, "DELETE", reqs[1].method)
	assert.Equal(t, "/v1/admin/apps/care/revisions/3/labels/stable", reqs[1].path)

	label = newLabelCmd(cfg)
	label.SetArgs([]string{"list", "--app", "care"})
	require.NoError(t, label.ExecuteContext(context.Background()))
	require.Len(t, reqs, 3)
	assert.Equal(t, "GET", reqs[2].method)
	assert.Equal(t, "/v1/admin/apps/care/labels", reqs[2].path)

	for _, args := range [][]string{
		{"set", "stable", "--app", "care"},          // --revision is required
		{"set", "--app", "care", "--revision", "3"}, // the label is required: there is no default
		{"set", "stable", "--revision", "3"},        // outside a project, --app is required
	} {
		label = newLabelCmd(cfg)
		label.SetArgs(args)
		label.SetOut(io.Discard)
		label.SetErr(io.Discard)
		assert.Error(t, label.ExecuteContext(context.Background()), "%v", args)
	}
	require.Len(t, reqs, 3, "nothing sent")
}

// `arbor ingress` reads an app's ingresses: the list, one, and its log;
// nothing writes one but the draft (arbor ingress set, arbor ingress rm).
func TestIngressRequests(t *testing.T) {
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL, Token: "tok"}
	run := func(args ...string) error {
		ingress := newIngressCmd(cfg)
		ingress.SetArgs(args)
		ingress.SetOut(io.Discard)
		ingress.SetErr(io.Discard)
		return ingress.ExecuteContext(context.Background())
	}
	require.NoError(t, run("list", "--app", "care"))
	require.NoError(t, run("get", "prod", "--app", "care"))
	require.NoError(t, run("log", "prod", "--app", "care"))
	assert.Equal(t, []string{"GET /v1/admin/apps/care/ingress", "GET /v1/admin/apps/care/ingress/prod", "GET /v1/admin/apps/care/ingress/prod/log"}, reqs)
	assert.Error(t, run("get", "--app", "care"), "the ingress is required")
	err := run("list")
	assert.True(t, domain.HasCode(err, "req.invalid"), "outside a project --app is required: %v", err)
	var de *domain.Error
	require.ErrorAs(t, err, &de)
	require.NotEmpty(t, de.Details)
	assert.Equal(t, "app", de.Details[0].Field)
	require.Len(t, reqs, 3, "nothing sent")
}

// `arbor release list` reads the release list (model.md §6 "Builds,
// releases, revisions").
func TestReleaseListRequest(t *testing.T) {
	var reqs []struct {
		method, path string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, struct {
			method, path string
		}{r.Method, r.URL.Path})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"app":"care","releases":[]}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL, Token: "tok"}

	release := newReleaseCmd(cfg)
	release.SetArgs([]string{"list", "--app", "care"})
	release.SetOut(io.Discard)
	require.NoError(t, release.ExecuteContext(context.Background()))
	require.Len(t, reqs, 1)
	assert.Equal(t, "GET", reqs[0].method)
	assert.Equal(t, "/v1/admin/apps/care/releases", reqs[0].path)
}
