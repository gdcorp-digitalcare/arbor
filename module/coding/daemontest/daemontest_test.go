package daemontest_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools/mcp"
)

const (
	token      = "wst_STANDIN-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	gitToken   = "ghs_GITTOKEN-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	codeHost   = "unavailable.workspace_host"
	codeAuth   = "auth.forbidden.workspace_host"
	codeProto  = "internal.workspace_host"
	headerName = "X-Workspace-Token"
)

var t0 = time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)

// ready is a stand-in whose workspace is placed, and a caller of its tools.
func ready(t *testing.T, cfg daemontest.Config) (*daemontest.Daemon, *mcp.Remote) {
	t.Helper()
	cfg.Token = token
	d := daemontest.New(t, cfg)
	d.Ready()
	return d, dial(t, d, cfg.TokenHeader)
}

func dial(t *testing.T, d *daemontest.Daemon, header string) *mcp.Remote {
	t.Helper()
	r, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: d.MCPURL(), Token: token, TokenHeader: header, Clock: memory.NewClock(t0)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// call makes a call that the test expects the daemon to answer, as a result.
func call(t *testing.T, r *mcp.Remote, name string, args any, meta map[string]any) mcp.RemoteResult {
	t.Helper()
	raw, err := json.Marshal(args)
	require.NoError(t, err)
	res, err := r.Call(context.Background(), name, raw, meta)
	require.NoError(t, err, name)
	return res
}

// ok is a call that is not refused, its structured result as a map.
func ok(t *testing.T, r *mcp.Remote, name string, args any, meta map[string]any) map[string]any {
	t.Helper()
	res := call(t, r, name, args, meta)
	require.False(t, res.IsError, "%s: %s", name, res.Text)
	var out map[string]any
	require.NoError(t, json.Unmarshal(res.Structured, &out), res.Text)
	return out
}

// refused is a call the daemon refused, with the code it names.
func refused(t *testing.T, r *mcp.Remote, name string, args any, meta map[string]any, code string) mcp.Refusal {
	t.Helper()
	res := call(t, r, name, args, meta)
	ref, isRefusal := res.Refusal()
	require.True(t, isRefusal, "%s was not refused: %s", name, res.Text)
	assert.Equal(t, code, ref.Code, "%+v", ref)
	assert.NotEmpty(t, ref.Now)
	assert.NotEmpty(t, ref.Next)
	return ref
}

func hex12(s any) string { v, _ := s.(string); return v }

// A tool answers in the daemon's shapes, over a real tree: a file written,
// read in its text form with its version in the header, edited under that
// version, listed, found, and the change committed in a real git.
func TestTheFileAndGitToolsAnswerInTheDaemonsShapes(t *testing.T) {
	d, r := ready(t, daemontest.Config{})

	w := ok(t, r, "write", map[string]any{"path": "notes/a.txt", "content": "one\ntwo\n"}, nil)
	t.Logf("write: %v", w)
	data, err := os.ReadFile(filepath.Join(d.Root(), "notes", "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "one\ntwo\n", string(data), "the tree is a real directory")

	rd := call(t, r, "read", map[string]any{"path": "notes/a.txt"}, nil)
	require.False(t, rd.IsError, rd.Text)
	assert.Empty(t, rd.Structured, "read answers in its text form alone")
	head, body, found := strings.Cut(rd.Text, "---\n")
	require.True(t, found, "a header, a line of ---, the text: %q", rd.Text)
	assert.Contains(t, head, "version: ")
	assert.Equal(t, "1: one\n2: two\n", body, "the text is numbered by line")
	version := ""
	for _, line := range strings.Split(head, "\n") {
		if v, is := strings.CutPrefix(line, "version: "); is {
			version = strings.Trim(v, `"`)
		}
	}
	require.NotEmpty(t, version)

	// an edit under the version, and a refusal for a stale one
	e := ok(t, r, "edit", map[string]any{"path": "notes/a.txt", "version": version, "edits": []any{map[string]any{"old": "two", "new": "three"}}}, nil)
	t.Logf("edit: %v", e)
	ref := refused(t, r, "edit", map[string]any{"path": "notes/a.txt", "version": version, "edits": []any{map[string]any{"old": "three", "new": "four"}}}, nil, "conflict.version")
	assert.Equal(t, "no", ref.Retry)

	l := ok(t, r, "list", map[string]any{"path": "notes"}, nil)
	t.Logf("list: %v", l)
	g := call(t, r, "grep", map[string]any{"pattern": "three"}, nil)
	t.Logf("grep: %s", g.Text)
	assert.Contains(t, g.Text, "notes/a.txt")
	gl := ok(t, r, "glob", map[string]any{"pattern": "**/*.txt"}, nil)
	t.Logf("glob: %v", gl)

	st := ok(t, r, "git_status", map[string]any{}, nil)
	t.Logf("git_status: %v", st)
	cm := ok(t, r, "git_commit", map[string]any{"message": "notes"}, nil)
	t.Logf("git_commit: %v", cm)
	assert.Equal(t, true, cm["committed"])
	lg := ok(t, r, "git_log", map[string]any{}, nil)
	t.Logf("git_log: %v", lg)
	assert.Contains(t, d.Git("log", "--format=%s", "-1"), "notes")
	df := call(t, r, "git_diff", map[string]any{}, nil)
	t.Logf("git_diff: %q", df.Text)
	ws := ok(t, r, "workspace", map[string]any{}, nil)
	t.Logf("workspace: %v", ws)
}

// A call that carries an id is done once: the same id again is the first
// call's answer, marked in the result's _meta, and does nothing.
func TestARepeatedCallIsMarkedRepeatedAndDoesNothingTwice(t *testing.T) {
	d, r := ready(t, daemontest.Config{})
	meta := map[string]any{daemontest.CallKey: "call-1"}
	first := call(t, r, "write", map[string]any{"path": "a.txt", "content": "x"}, meta)
	require.False(t, first.IsError, first.Text)
	assert.Nil(t, first.Meta[daemontest.RepeatedKey], "the first answer is not a repeat")
	require.NoError(t, os.WriteFile(filepath.Join(d.Root(), "a.txt"), []byte("changed by someone else"), 0o644))
	again := call(t, r, "write", map[string]any{"path": "a.txt", "content": "x"}, meta)
	require.False(t, again.IsError, again.Text)
	assert.Equal(t, true, again.Meta[daemontest.RepeatedKey])
	data, _ := os.ReadFile(filepath.Join(d.Root(), "a.txt"))
	assert.Equal(t, "changed by someone else", string(data), "the repeat did nothing")
}

// A tool the stand-in does not serve is the daemon's own unknown tool: the
// protocol's error, and the list does not hold it.
func TestAToolNotServedIsTheProtocolsUnknownTool(t *testing.T) {
	_, r := ready(t, daemontest.Config{})
	for _, name := range []string{"no_such_tool", "Shell", "git_status_x"} {
		_, err := r.Call(context.Background(), name, nil, nil)
		require.Error(t, err, name)
		assert.False(t, domain.IsRetryable(err), name)
		assert.True(t, domain.HasCode(err, codeProto), "%s: %s", name, domain.CodeOf(err))
	}
	// and the session serves the next call
	ok(t, r, "workspace", map[string]any{}, nil)
}

// A shell command runs in the tree, its output in the text form; one that is
// still running at the call's bound goes on as a process the process tools
// read and end, and the bound is a timer the test fires.
func TestAShellCommandRunsAndOneThatOutlastsTheBoundBecomesAProcess(t *testing.T) {
	d, r := ready(t, daemontest.Config{CallBound: 5 * time.Second})
	sh := call(t, r, "shell", map[string]any{"command": "echo hello; echo done > made.txt"}, nil)
	require.False(t, sh.IsError, sh.Text)
	assert.Contains(t, sh.Text, "hello")
	assert.Contains(t, sh.Text, "---\n", "the text form")
	data, err := os.ReadFile(filepath.Join(d.Root(), "made.txt"))
	require.NoError(t, err)
	assert.Equal(t, "done\n", string(data))

	type answered struct {
		res mcp.RemoteResult
		err error
	}
	d.MarkTimers() // the first call's bound is armed still
	done := make(chan answered, 1)
	go func() {
		raw, _ := json.Marshal(map[string]any{"command": "echo started; sleep 300"})
		res, err := r.Call(context.Background(), "shell", raw, nil)
		done <- answered{res, err}
	}()
	name := d.FireContaining(t, "bound")
	assert.Contains(t, name, "shell")
	a := <-done
	require.NoError(t, a.err)
	require.False(t, a.res.IsError, a.res.Text)
	t.Logf("shell past its bound: %s", a.res.Text)

	pl := ok(t, r, "process_list", map[string]any{}, nil)
	t.Logf("process_list: %v", pl)
	procs, _ := pl["processes"].([]any)
	require.Len(t, procs, 1)
	id := procs[0].(map[string]any)["process"]
	assert.Equal(t, "running", procs[0].(map[string]any)["state"])
	po := call(t, r, "process_output", map[string]any{"process": id}, nil)
	t.Logf("process_output: %s", po.Text)
	k := ok(t, r, "process_kill", map[string]any{"process": id}, nil)
	t.Logf("process_kill: %v", k)
}

// Before the workspace is ready the route is 503 in a refusal's form with
// the state, and a client is told to wait; it serves once the placement the
// control routes drive is done.
func TestTheRouteIs503UntilThePlacementIsReady(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token})
	_, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: d.MCPURL(), Token: token, Clock: memory.NewClock(t0)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, codeHost), domain.CodeOf(err))
	assert.True(t, domain.IsRetryable(err))

	c, err := control.New(control.Config{Endpoint: d.URL(), Token: token})
	require.NoError(t, err)
	ctx := context.Background()
	res, err := c.Setup(ctx, control.SetupSpec{Remote: "https://example.test/r.git", Branch: "arbor/s_1/api", Author: control.Author{Name: "A", Email: "a@example.test"}})
	require.NoError(t, err)
	assert.Equal(t, control.StatePlacing, res.Status.State)
	_, err = mcp.Dial(ctx, mcp.RemoteConfig{URL: d.MCPURL(), Token: token, Clock: memory.NewClock(t0)})
	require.Error(t, err, "placing is not ready")

	d.Control().Advance()
	d.Control().Advance()
	st, err := c.Status(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, control.StateReady, st.State)
	r := dial(t, d, "")
	ws := ok(t, r, "workspace", map[string]any{}, nil)
	assert.Contains(t, fmt.Sprint(ws), "arbor/s_1/api", "the tree is on the branch the setup named")
}

// A placement that fails is the control routes' failed state, and the tools
// stay unlisted until the same spec is sent again and goes through.
func TestAFailedPlacementKeepsTheToolsUnlisted(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token})
	c, err := control.New(control.Config{Endpoint: d.URL(), Token: token})
	require.NoError(t, err)
	_, err = c.Setup(context.Background(), control.SetupSpec{Remote: "https://example.test/r.git", Branch: "b", Author: control.Author{Name: "A", Email: "a@example.test"}})
	require.NoError(t, err)
	d.Control().Fail("needs.credential", "the remote asked for a credential and none was given")
	status, body := post(t, d.MCPURL(), token, "")
	assert.Equal(t, http.StatusServiceUnavailable, status)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &got))
	assert.Equal(t, "failed", got["state"])
	assert.Equal(t, "no", got["retry"])
}

// The token is asked first. Any other token, the hash, no scheme, a Bearer in
// the configured header: a 401 in plain text that repeats no token and says
// how a token is presented.
func TestABadTokenIs401AndNamesNoToken(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token, TokenHeader: headerName})
	d.Ready()
	for name, c := range map[string]struct{ header, value string }{
		"no token":                      {"", ""},
		"another token":                 {"Authorization", "Bearer wst_AAAA"},
		"no scheme":                     {"Authorization", token},
		"Bearer in the configured name": {headerName, "Bearer " + token},
		"the token in another header":   {"X-Other-Token", token},
	} {
		req, err := http.NewRequest(http.MethodPost, d.MCPURL(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if c.header != "" {
			req.Header.Set(c.header, c.value)
		}
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err, name)
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, res.StatusCode, name)
		assert.Contains(t, res.Header.Get("WWW-Authenticate"), "Bearer", name)
		assert.Contains(t, string(raw), "Authorization: Bearer <token>, or "+headerName+": <token>", name)
		assert.NotContains(t, string(raw), token, name)
		assert.NotContains(t, string(raw), "tools", name)
	}
	for _, rq := range d.Requests() {
		assert.False(t, rq.Authorized)
	}

	r, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: d.MCPURL(), Token: "wst_AAAA", Clock: memory.NewClock(t0)})
	require.Nil(t, r)
	assert.True(t, domain.HasCode(err, codeAuth), domain.CodeOf(err))
	assert.False(t, domain.IsRetryable(err))
	assert.NotContains(t, fmt.Sprintf("%+v", err), token)

	// the token alone in the configured header opens the daemon as Authorization's does
	viaHeader := dial(t, d, headerName)
	ok(t, viaHeader, "workspace", map[string]any{}, nil)
}

// The control routes take the same token, from either header.
func TestTheControlRoutesAreBehindTheSameToken(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token, TokenHeader: headerName})
	req, _ := http.NewRequest(http.MethodGet, d.URL()+"/control/status", nil)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	res.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, res.StatusCode)

	req, _ = http.NewRequest(http.MethodGet, d.URL()+"/control/status", nil)
	req.Header.Set(headerName, token)
	res, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	assert.Equal(t, http.StatusOK, res.StatusCode, string(raw))
	assert.Contains(t, string(raw), `"unplaced"`)
}

// A credential in a call's _meta is refused by every tool served, naming the
// key and never repeating the token, and it is kept out of what the stand-in
// records of the request.
func TestACredentialOnAToolThatTakesNoneIsRefusedWithoutRepeatingIt(t *testing.T) {
	d, r := ready(t, daemontest.Config{})
	meta := map[string]any{
		daemontest.CredentialKey: map[string]any{"remote": "https://example.test/r.git", "token": gitToken, "operations": []any{"git_push"}, "expires_at": "2026-12-16T10:00:00Z"},
	}
	res, err := r.Call(context.Background(), "git_status", json.RawMessage(`{}`), meta)
	require.NoError(t, err)
	ref, isRefusal := res.Refusal()
	require.True(t, isRefusal, res.Text)
	assert.Equal(t, "req.invalid.params", ref.Code)
	assert.Equal(t, "no", ref.Retry)
	assert.JSONEq(t, `{"field":"_meta.run.loa.workspace/credential"}`, string(ref.Details))
	assert.NotContains(t, res.Text+string(res.Structured), gitToken)
	assert.NotContains(t, fmt.Sprintf("%+v", d.Requests()), gitToken)
}

// Down is a host whose address answers and whose process does not: every
// request, a tool's or a control route's, meets a dropped connection, a
// failure a caller may retry; and Up ends it.
func TestADownDaemonDropsEveryConnection(t *testing.T) {
	d, r := ready(t, daemontest.Config{})
	d.Down()
	_, err := r.Call(context.Background(), "workspace", json.RawMessage(`{}`), nil)
	require.Error(t, err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
	c, cerr := control.New(control.Config{Endpoint: d.URL(), Token: token})
	require.NoError(t, cerr)
	_, err = c.Status(context.Background(), 0)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable.workspace_host"), domain.CodeOf(err))
	dropped := 0
	for _, rq := range d.Requests() {
		if rq.Dropped {
			dropped++
		}
	}
	assert.GreaterOrEqual(t, dropped, 2)

	d.Up()
	ok(t, r, "workspace", map[string]any{}, nil)
}

// FailNext is a refusal the daemon makes once and does nothing for; a refusal
// that is not whole is a defect of the test.
func TestFailNextAnswersTheRefusalOnceAndDoesNothing(t *testing.T) {
	d, r := ready(t, daemontest.Config{})
	d.FailNext("write", daemontest.Refusal{Code: "unavailable.busy", Reason: "the workspace is busy", Now: "another change is being made", Next: "call write again", Retry: "after 3"})
	ref := refused(t, r, "write", map[string]any{"path": "a.txt", "content": "x"}, nil, "unavailable.busy")
	assert.Equal(t, "after 3", ref.Retry)
	assert.NoFileExists(t, filepath.Join(d.Root(), "a.txt"))
	ok(t, r, "write", map[string]any{"path": "a.txt", "content": "x"}, nil)
	assert.FileExists(t, filepath.Join(d.Root(), "a.txt"))
}

// A reply cut in the middle is a call that was applied and whose answer is
// lost: the caller sees a failure it may retry, and sending the call again
// under its id is answered from memory, marked repeated, and does nothing
// twice.
func TestAReplyCutMidStreamLeavesTheCallAppliedAndItsRepeatMarked(t *testing.T) {
	d, r := ready(t, daemontest.Config{})
	d.CutNext("write")
	meta := map[string]any{daemontest.CallKey: "call-7"}
	_, err := r.Call(context.Background(), "write", json.RawMessage(`{"path":"a.txt","content":"x"}`), meta)
	require.Error(t, err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
	assert.FileExists(t, filepath.Join(d.Root(), "a.txt"), "the call was applied")

	again := call(t, r, "write", map[string]any{"path": "a.txt", "content": "x"}, meta)
	require.False(t, again.IsError, again.Text)
	assert.Equal(t, true, again.Meta[daemontest.RepeatedKey])
}

// A held call hangs before it does anything, until it is released; a caller
// that gives up leaves the others alone.
func TestAHeldCallHangsUntilReleased(t *testing.T) {
	d, r := ready(t, daemontest.Config{})
	h := d.HoldNext("write")
	type answered struct {
		res mcp.RemoteResult
		err error
	}
	done := make(chan answered, 1)
	go func() {
		res, err := r.Call(context.Background(), "write", json.RawMessage(`{"path":"a.txt","content":"x"}`), nil)
		done <- answered{res, err}
	}()
	h.Wait(t)
	assert.NoFileExists(t, filepath.Join(d.Root(), "a.txt"), "nothing was applied while it is held")
	select {
	case <-done:
		t.Fatal("the held call answered")
	default:
	}
	other := ok(t, r, "workspace", map[string]any{}, nil)
	assert.NotNil(t, other, "a call of another tool is served while one is held")
	h.Release()
	a := <-done
	require.NoError(t, a.err)
	require.False(t, a.res.IsError, a.res.Text)
	assert.FileExists(t, filepath.Join(d.Root(), "a.txt"))
}

// controlOf is a client of the stand-in's control routes under a token.
func controlOf(t *testing.T, d *daemontest.Daemon, tok string) *control.Client {
	t.Helper()
	c, err := control.New(control.Config{Endpoint: d.URL(), Token: tok})
	require.NoError(t, err)
	return c
}

func specOf(rotate string) control.SetupSpec {
	return control.SetupSpec{Remote: "https://example.test/r.git", Branch: "arbor/s_1/api", Author: control.Author{Name: "A", Email: "a@example.test"}, TokenSHA256: rotate}
}

func sha(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }

// A restart is the daemon's adopt: the token the accepted setup chose is the
// token again, a placed workspace with its tree is ready without being asked,
// the tree and what was written stay, and a different spec is still refused.
func TestARestartKeepsTheRotatedTokenThePlacementAndTheTree(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token})
	const rotated = "wst_ROTATED-cccccccccccccccccccccccccccccccccccccc"
	c := controlOf(t, d, token)
	_, err := c.Setup(context.Background(), specOf(sha(rotated)))
	require.NoError(t, err)
	d.Control().Advance()
	d.Control().Advance()
	r := dialWith(t, d, rotated)
	ok(t, r, "write", map[string]any{"path": "kept.txt", "content": "kept"}, nil)

	d.Restart()

	st, err := controlOf(t, d, rotated).Status(context.Background(), 0)
	require.NoError(t, err)
	assert.Equal(t, control.StateReady, st.State, "a placed workspace is served again, never unplaced")
	assert.Empty(t, st.Need)
	status, _ := post(t, d.MCPURL(), token, "")
	assert.Equal(t, http.StatusUnauthorized, status, "the token the daemon was made with is not the token: the setup's is")
	g := call(t, dialWith(t, d, rotated), "read", map[string]any{"path": "kept.txt"}, nil)
	require.False(t, g.IsError, g.Text)
	assert.Contains(t, g.Text, "kept")

	other := specOf(sha(rotated))
	other.Branch = "arbor/s_2/other"
	_, err = controlOf(t, d, rotated).Setup(context.Background(), other)
	assert.True(t, domain.HasCode(err, "conflict.setup_differs"), "ever ready survives a restart: %v", err)
}

// A restart in the middle of a placement leaves it placing, and the daemon
// waits for the spec again with a credential made now.
func TestARestartMidPlacementNeedsTheSpecAgainWithACredential(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token})
	c := controlOf(t, d, token)
	_, err := c.Setup(context.Background(), specOf(""))
	require.NoError(t, err)
	d.Control().Advance() // proving

	d.Restart()

	st, err := c.Status(context.Background(), 0)
	require.NoError(t, err)
	assert.Equal(t, control.StatePlacing, st.State)
	assert.Equal(t, "credential", st.Need)
	_, body := post(t, d.MCPURL(), token, "")
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &got))
	assert.Equal(t, "placing", got["state"])
	assert.Equal(t, "send the spec again with a credential made now: PUT /control/setup", got["next"])

	res, err := c.Setup(context.Background(), specOf(""))
	require.NoError(t, err)
	assert.True(t, res.Began, "the same spec again places it again")
	d.Control().Advance()
	d.Control().Advance()
	ok(t, dial(t, d, ""), "workspace", map[string]any{}, nil)
}

// A tree that is gone with its volume is placing and needs the spec again;
// the new tree is a new one, and what was written in the old is not in it.
func TestARestartThatLosesTheTreeNeedsASetupAndMakesANewTree(t *testing.T) {
	d, r := ready(t, daemontest.Config{})
	ok(t, r, "write", map[string]any{"path": "gone.txt", "content": "x"}, nil)
	old := d.Root()

	d.RestartLosingTree()

	assert.NoDirExists(t, old)
	st, err := controlOf(t, d, token).Status(context.Background(), 0)
	require.NoError(t, err)
	assert.Equal(t, control.StatePlacing, st.State)
	assert.Equal(t, "credential", st.Need)
	_, err = controlOf(t, d, token).Setup(context.Background(), control.SetupSpec{})
	require.Error(t, err, "a spec that is not the placed one is refused or invalid")
}

// The engine of a restarted daemon is closed first, and the processes of its
// commands end with it, as the daemon's stop ends them.
func TestARestartEndsTheProcessesOfTheOldEngine(t *testing.T) {
	d, r := ready(t, daemontest.Config{CallBound: 5 * time.Second})
	pidFile := filepath.Join(d.Root(), "pid.txt")
	d.MarkTimers()
	done := make(chan error, 1)
	go func() {
		_, err := r.Call(context.Background(), "shell", json.RawMessage(`{"command":"echo $$ > pid.txt; exec sleep 300"}`), nil)
		done <- err
	}()
	d.FireContaining(t, "bound")
	require.NoError(t, <-done)
	// the call answered at its bound, which says nothing of how far the command is
	var pid int
	require.Eventually(t, func() bool {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(raw)))
		return err == nil
	}, 20*time.Second, 10*time.Millisecond)
	require.NoError(t, syscall.Kill(pid, 0), "the command runs")

	d.Restart()

	assert.ErrorIs(t, syscall.Kill(pid, 0), syscall.ESRCH, "the command ended with the old engine")
	ok(t, dial(t, d, ""), "workspace", map[string]any{}, nil)
}

// What the stand-in does not model is not answered with a success: a refusal
// in the daemon's form that says so, and a failure of the test, unless it
// expected it.
func TestWhatIsNotModelledIsRefusedAndFailsTheTest(t *testing.T) {
	cases := map[string]func(t *testing.T, d *daemontest.Daemon) (code, reason string){
		"the tool git_push": func(t *testing.T, d *daemontest.Daemon) (string, string) {
			res := call(t, dialWith(t, d, token), "git_push", map[string]any{}, nil)
			ref, isRefusal := res.Refusal()
			require.True(t, isRefusal, res.Text)
			return ref.Code, ref.Reason
		},
	}
	for what, make := range cases {
		for _, expected := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s expected=%v", what, expected), func(t *testing.T) {
				spy := &spy{TB: t}
				d := daemontest.New(spy, daemontest.Config{Token: token, ExpectNotModelled: expected})
				d.Ready()
				_, reason := make(t, d)
				assert.Contains(t, reason, what+" is not modelled by the stand-in daemon")
				if expected {
					assert.Empty(t, spy.errs)
				} else {
					require.Len(t, spy.errs, 1)
					assert.Contains(t, spy.errs[0], what)
				}
			})
		}
	}
}

// spy is a test handle that keeps what the stand-in reports as errors, so that
// a test can see it did.
type spy struct {
	testing.TB
	mu   sync.Mutex
	errs []string
}

func (s *spy) Errorf(format string, a ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.errs = append(s.errs, fmt.Sprintf(format, a...))
}

func dialWith(t *testing.T, d *daemontest.Daemon, tok string) *mcp.Remote {
	t.Helper()
	r, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: d.MCPURL(), Token: tok, Clock: memory.NewClock(t0)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// A command that leaves a child holding its output returns without the test
// firing anything: the engine's grace for output runs on the wall clock.
func TestACommandThatBackgroundsAChildReturnsWithoutATimerFired(t *testing.T) {
	_, r := ready(t, daemontest.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	res, err := r.Call(ctx, "shell", json.RawMessage(`{"command":"sleep 100 & echo parent done"}`), nil)
	require.NoError(t, err)
	assert.Contains(t, res.Text, "parent done")
}

// Closing the stand-in while a call is held, or waits on a timer nobody
// fires, does not hang, and the commands' processes end with it.
func TestCloseDoesNotWaitOnAHeldCallOrAnUnfiredTimer(t *testing.T) {
	d, r := ready(t, daemontest.Config{CallBound: 5 * time.Second})
	pidFile := filepath.Join(d.Root(), "pid.txt")
	h := d.HoldNext("write")
	go func() {
		_, _ = r.Call(context.Background(), "write", json.RawMessage(`{"path":"a.txt","content":"x"}`), nil)
	}()
	h.Wait(t)
	d.MarkTimers()
	go func() {
		_, _ = r.Call(context.Background(), "shell", json.RawMessage(`{"command":"echo $$ > pid.txt; exec sleep 300"}`), nil)
	}()
	d.FireContaining(t, "bound") // the shell is a process now: its call answers
	var pid int
	require.Eventually(t, func() bool {
		raw, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(raw)))
		return err == nil
	}, 20*time.Second, 10*time.Millisecond)
	h2 := d.HoldNext("shell")
	go func() { _, _ = r.Call(context.Background(), "shell", json.RawMessage(`{"command":"true"}`), nil) }()
	h2.Wait(t)

	closed := make(chan struct{})
	go func() { d.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(30 * time.Second):
		t.Fatal("Close waited on a call that is held")
	}
	assert.ErrorIs(t, syscall.Kill(pid, 0), syscall.ESRCH, "the process ended with the stand-in")
}

// The stand-in holds the token's hash alone and writes it nowhere a test
// reads: not in the requests, not in the 401, not in a request's record.
func TestTheTokenIsInNoRecord(t *testing.T) {
	d, r := ready(t, daemontest.Config{})
	ok(t, r, "workspace", map[string]any{}, nil)
	assert.NotContains(t, fmt.Sprintf("%+v %#v", d.Requests(), d.Armed()), token)
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "%v", errors.New("x"))
	assert.NotContains(t, buf.String(), token)
}

// post sends one JSON-RPC message to a URL under the token and answers the
// status and the body.
func post(t *testing.T, url, tok, header string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}
