package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// `arbor session archive --session s1 --at 42 -o <file>` writes GET
// /v1/admin/sessions/s1/archive?head=42 to the file as it came; without
// --at it asks for the session's own head; -o - writes it to stdout.
func TestSessionArchiveWritesTheFile(t *testing.T) {
	var gotURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURL = r.Method + " " + r.URL.RequestURI()
		w.Header().Set("Content-Type", domain.ArchiveMime)
		_, _ = w.Write([]byte("\x1f\x8bgz"))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}
	file := filepath.Join(t.TempDir(), "case.arbor-archive.jsonl.gz")

	_, _, err := runSession(t, cfg, "archive", "--session", "s1", "--at", "42", "-o", file)
	require.NoError(t, err)
	assert.Equal(t, "GET /v1/admin/sessions/s1/archive?head=42", gotURL)
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "\x1f\x8bgz", string(raw))

	out, _, err := runSession(t, cfg, "archive", "--session", "s1", "-o", "-")
	require.NoError(t, err)
	assert.Equal(t, "GET /v1/admin/sessions/s1/archive", gotURL)
	assert.Equal(t, "\x1f\x8bgz", out)

	_, _, err = runSession(t, cfg, "archive", "--session", "s1")
	assert.Error(t, err, "-o is required")
}

// `arbor session import --app care <file> --replay --label stable
// --intercept … --seed 0 --until-steps 3` posts the file as the body
// (application/gzip) to /v1/apps/care/sessions/import with the options as
// JSON in the query; it prints the session id first.
func TestSessionImportPostsTheFile(t *testing.T) {
	var gotPath, gotType string
	var gotBody []byte
	var gotOptions map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotType = r.Method+" "+r.URL.Path, r.Header.Get("Content-Type")
		gotBody, _ = io.ReadAll(r.Body)
		gotOptions = nil
		if raw := r.URL.Query().Get("options"); raw != "" {
			_ = json.Unmarshal([]byte(raw), &gotOptions)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"i1","kind":"replay","imported":{"digest":"d1","head":42},"agents":{"a1":"b1"}}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}
	file := filepath.Join(t.TempDir(), "case.gz")
	require.NoError(t, os.WriteFile(file, []byte("\x1f\x8bfile"), 0o644))

	out, _, err := runSession(t, cfg, "import", "--app", "care", file, "--replay", "--label", "stable",
		"--intercept", `tool:lookup=stub:{"ok":true}`, "--seed", "0", "--until-steps", "3")
	require.NoError(t, err)
	assert.Equal(t, "POST /v1/apps/care/sessions/import", gotPath)
	assert.Equal(t, "application/gzip", gotType)
	assert.Equal(t, "\x1f\x8bfile", string(gotBody), "the file as the body, as it is")
	assert.Equal(t, map[string]any{"replay": true, "label": "stable", "seed": float64(0), "until": map[string]any{"steps": float64(3)},
		"intercepts": []any{map[string]any{"cutpoint": "tool:lookup", "mode": "stub", "values": []any{map[string]any{"ok": true}}}}}, gotOptions)
	lines := strings.SplitN(out, "\n", 2)
	assert.Equal(t, "i1", lines[0])
	var rest map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &rest))
	assert.Equal(t, map[string]any{"a1": "b1"}, rest["agents"])

	// no option: no options
	_, _, err = runSession(t, cfg, "import", "--app", "care", file)
	require.NoError(t, err)
	assert.Nil(t, gotOptions)

	_, _, err = runSession(t, cfg, "import", "--app", "care", file, "--label", "stable", "--revision", "3")
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	_, _, err = runSession(t, cfg, "import", file)
	assert.Error(t, err, "--app is required")
}
