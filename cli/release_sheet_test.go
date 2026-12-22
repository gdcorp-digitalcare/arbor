package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// `arbor release sheet [<version>] --app <app>` prints the sheet's Markdown
// (GET …/sheet.md); --json the document (GET …/sheet); the version and
// --draft pass through.
func TestReleaseSheet(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GET", r.Method)
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		got = append(got, r.URL.RequestURI())
		if r.URL.Path == "/v1/admin/apps/hall/sheet.md" {
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = w.Write([]byte("# Capability sheet: hall\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"app":"hall","release":"1.3.0"}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL, Token: "tok"}
	run := func(args ...string) (string, error) {
		var err error
		out := capture(t, func() {
			release := newReleaseCmd(cfg)
			release.SetArgs(append([]string{"sheet", "--app", "hall"}, args...))
			release.SetOut(io.Discard)
			release.SetErr(io.Discard)
			err = release.ExecuteContext(context.Background())
		})
		return out, err
	}

	out, err := run()
	require.NoError(t, err)
	assert.Equal(t, "# Capability sheet: hall\n", out)
	out, err = run("1.3.0", "--draft")
	require.NoError(t, err)
	assert.Equal(t, "# Capability sheet: hall\n", out)
	out, err = run("--json", "0.1.0-dev.2")
	require.NoError(t, err)
	assert.Contains(t, out, `"release": "1.3.0"`)
	assert.Equal(t, []string{
		"/v1/admin/apps/hall/sheet.md",
		"/v1/admin/apps/hall/sheet.md?draft=1&release=1.3.0",
		"/v1/admin/apps/hall/sheet?release=0.1.0-dev.2",
	}, got)

	for _, bad := range []string{"v3", "3"} {
		_, err = run(bad)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", bad, err)
	}
	_, err = run("x")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Len(t, got, 3, "nothing sent")
}
