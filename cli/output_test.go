package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A command that fails prints the error envelope as one JSON object on
// stderr when it ran with --json, prose otherwise; the exit code is the
// category's either way (docs/2026-10-25-design-agent-cli.md §6 "Errors").
func TestErrorsUnderJSONAreTheEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"not_found.app","reason":"no app nosuch","details":[{"field":"app","code":"missing","message":"nosuch"}],"retryable":false,"trace_id":"t-9"}`))
	}))
	defer srv.Close()
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	args := []string{"release", "list", "--app", "nosuch", "--server", srv.URL, "--token", "tok"}

	var stderr bytes.Buffer
	code := execute(context.Background(), NewRoot(), append(args, "--json"), &stderr)
	assert.Equal(t, 4, code, "not_found's exit code")
	lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
	require.Len(t, lines, 1, "one object: %s", stderr.String())
	assert.JSONEq(t, `{"code":"not_found.app","reason":"no app nosuch","details":[{"field":"app","code":"missing","message":"nosuch"}],"retryable":false,"trace_id":"t-9"}`, lines[0])

	stderr.Reset()
	code = execute(context.Background(), NewRoot(), args, &stderr)
	assert.Equal(t, 4, code)
	assert.Equal(t, "error: not_found.app: no app nosuch (trace t-9)\n  app: nosuch (missing)\n", stderr.String())
}

// An error the CLI raises itself (no node answered it) is the envelope
// too: its code, no trace.
func TestALocalErrorUnderJSONIsTheEnvelope(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	var stderr bytes.Buffer
	code := execute(context.Background(), NewRoot(), []string{"revision", "get", "rx", "--app", "care", "--json"}, &stderr)
	assert.Equal(t, 2, code)
	var env map[string]any
	require.NoError(t, json.Unmarshal(stderr.Bytes(), &env), stderr.String())
	assert.Equal(t, "req.invalid.params", env["code"])
	assert.Equal(t, "a revision is a positive integer (12 or r12)", env["reason"])
	assert.Equal(t, "", env["trace_id"])
}

// session outbox --limit reads one page: the human form ends with where to
// continue when more is left, the JSON carries it as next, absent at the
// end (docs/2026-10-25-design-agent-cli.md §6 "Paging").
func TestSessionOutboxPagesWithLimitAndAfter(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("after") == "0" {
			_, _ = w.Write([]byte(`{"entries":[{"pos":3,"kind":"user_msg"}],"next":{"after":3},"more":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"entries":[{"pos":5,"kind":"reply"}],"next":{"after":5},"more":false}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	out, errOut, err := runSession(t, cfg, "outbox", "--session", "s1", "--app", "care", "--limit", "1")
	require.NoError(t, err)
	assert.Equal(t, []string{"after=0&limit=1"}, queries, "one page")
	assert.JSONEq(t, `{"pos":3,"kind":"user_msg"}`, out)
	assert.Equal(t, "more entries (--after 3)\n", errOut, "never ends quietly")

	out, _, err = runSession(t, cfg, "outbox", "--session", "s1", "--app", "care", "--limit", "1", "--json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"entries":[{"pos":3,"kind":"user_msg"}],"next":3}`, out)

	out, errOut, err = runSession(t, cfg, "outbox", "--session", "s1", "--app", "care", "--limit", "1", "--after", "3", "--json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"entries":[{"pos":5,"kind":"reply"}]}`, out, "no next at the end")
	assert.Empty(t, errOut)

	queries = nil
	out, _, err = runSession(t, cfg, "outbox", "--session", "s1", "--app", "care", "--json")
	require.NoError(t, err)
	assert.Equal(t, []string{"after=0", "after=3"}, queries, "without --limit, every page")
	assert.JSONEq(t, `{"entries":[{"pos":3,"kind":"user_msg"},{"pos":5,"kind":"reply"}]}`, out)
}

// A command with no route body prints the small object its help names
// (arbor docs list and get, which read the shipped documents: tests/shipped).
func TestCommandsWithNoRouteBodyPrintTheirOwnObject(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	var tok map[string]any
	out := capture(t, func() {
		root := NewRoot()
		root.SetArgs([]string{"admin", "token", "--secret", "s", "--subject", "pat", "--scope", "admin:read", "--json"})
		require.NoError(t, root.Execute())
	})
	require.NoError(t, json.Unmarshal([]byte(out), &tok))
	assert.Equal(t, "pat", tok["subject"])
	assert.Equal(t, []any{"admin:read"}, tok["scopes"])
	assert.NotEmpty(t, tok["token"])
}

// Colour only on a terminal, and never with NO_COLOR set (to anything,
// even empty).
func TestColorOnlyOnATerminalWithoutNoColor(t *testing.T) {
	unset := func(string) (string, bool) { return "", false }
	set := func(k string) (string, bool) { return "", k == "NO_COLOR" }
	var buf bytes.Buffer
	assert.False(t, colorOn(&buf, unset), "a buffer is no terminal")
	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = r.Close(); _ = w.Close() }()
	assert.False(t, colorOn(w, unset), "a pipe is no terminal")
	if tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0); err == nil {
		defer func() { _ = tty.Close() }()
		assert.True(t, colorOn(tty, unset), "a terminal")
		assert.False(t, colorOn(tty, set), "a terminal, NO_COLOR set")
	}
	assert.False(t, colorOn(os.Stdout, set))
}

// admin session watch's lines carry no escape codes off a terminal.
func TestWatchLinesArePlainOffATerminal(t *testing.T) {
	var buf bytes.Buffer
	w := &watcher{out: &buf, names: map[string]string{}, agents: map[string]agentView{}}
	w.frame("session", "", `{"id":"s-1","app":"care","release":"1.0.0","status":"running"}`)
	w.line(cGreen, "→", "care", "hello")
	assert.NotContains(t, buf.String(), "\033[")
	assert.Contains(t, buf.String(), "watching session s-1")

	buf.Reset()
	w = &watcher{out: &buf, color: true, names: map[string]string{}, agents: map[string]agentView{}}
	w.line(cGreen, "→", "care", "hello")
	assert.Contains(t, buf.String(), "\033[")
}
