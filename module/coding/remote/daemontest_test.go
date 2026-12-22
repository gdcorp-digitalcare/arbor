package remote_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools/mcp"
	"github.com/loaapp/workspace/engine"
)

// The operations end to end against the module's own stand-in
// (module/coding/daemontest): the Workspace module's tool set over a real
// engine and a real git, behind the daemon's MCP binding, so each tool
// answers in the shapes the daemon gives, over tools/mcp's real caller. This
// is the proof of the table-driven tests' fixtures that no recorded shape
// can be: they are held against the host's own answers at the version this
// module pins. git_push is the one tool of the translation the stand-in does
// not serve (standin_test.go answers it).

const e2eToken = "wst_E2E-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func e2e(t *testing.T) (*daemontest.Daemon, func(op string, args map[string]any) (engine.Reply, error)) {
	t.Helper()
	d := daemontest.New(t, daemontest.Config{Token: e2eToken, RealTimers: true})
	d.Ready()
	r, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: d.MCPURL(), Token: e2eToken, Clock: memory.NewClock(time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	c := remote.New(viaMCP{r})
	n := 0
	return d, func(op string, args map[string]any) (engine.Reply, error) {
		n++
		return c.Do(context.Background(), remote.Request{Call: engine.Call{ID: "e2e-" + op + "-" + string(rune('a'+n))}, Op: op, Args: asJSON(args)})
	}
}

func TestTheFileOperationsAgainstTheStandIn(t *testing.T) {
	d, run := e2e(t)
	shown := map[string]string{}
	keep := func(r engine.Reply) {
		for k, v := range r.State.Shown {
			shown[k] = v
		}
	}

	r, err := run("read", map[string]any{"path": "calc.go"})
	require.NoError(t, err)
	keep(r)
	assert.Equal(t, "calc.go", result(t, r)["path"])
	assert.True(t, strings.HasPrefix(result(t, r)["text"].(string), "1: "), result(t, r)["text"])
	assert.Len(t, shown["calc.go"], 12)

	r, err = run("read", map[string]any{"path": "."})
	require.NoError(t, err)
	contains(t, result(t, r)["text"], "calc.go")

	r, err = run("write", map[string]any{"path": "notes/a.txt", "content": "one\ntwo\n"})
	require.NoError(t, err)
	keep(r)
	assert.Equal(t, true, body(t, r.Fact)["created"])
	assert.Equal(t, "8", num(result(t, r)["bytes"]))

	r, err = run("edit", map[string]any{"path": "notes/a.txt", "old_string": "one", "new_string": "uno", "shown": shown["notes/a.txt"]})
	require.NoError(t, err)
	keep(r)
	assert.Equal(t, "uno\ntwo\n", readTree(t, d, "notes/a.txt"))
	assert.Equal(t, "1", num(result(t, r)["replaced"]))

	_, err = run("write", map[string]any{"path": "notes/a.txt", "content": "x\n", "shown": "000000000000"})
	e := requireCode(t, err, "conflict.stale_read", false)
	assert.NotEmpty(t, detail(e, "next"))
	_, err = run("write", map[string]any{"path": "notes/a.txt", "content": "x\n"})
	requireCode(t, err, "conflict.stale_read", false)
	_, err = run("edit", map[string]any{"path": "notes/a.txt", "old_string": "zzz", "new_string": "y"})
	requireCode(t, err, "not_found.edit_match", false)
	_, err = run("read", map[string]any{"path": "nope.txt"})
	requireCode(t, err, "not_found.file", false)

	r, err = run("patch", map[string]any{"patch": "*** Begin Patch\n*** Add File: p.txt\n+hi\n*** End Patch"})
	require.NoError(t, err)
	require.Len(t, r.Facts, 1)
	assert.Equal(t, "p.txt", object(t, r.Facts[0].Body)["path"])
	assert.Equal(t, "hi\n", readTree(t, d, "p.txt"))

	r, err = run("list", nil)
	require.NoError(t, err)
	contains(t, result(t, r)["text"], "notes/", "calc.go")
	r, err = run("glob", map[string]any{"pattern": "*.txt"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []any{"notes/a.txt", "p.txt"}, result(t, r)["paths"])
	r, err = run("grep", map[string]any{"pattern": "uno"})
	require.NoError(t, err)
	contains(t, result(t, r)["text"], "notes/a.txt (1)")
	r, err = run("grep", map[string]any{"pattern": "uno", "mode": "content"})
	require.NoError(t, err)
	contains(t, result(t, r)["text"], "notes/a.txt:1: uno")
	r, err = run("outline", map[string]any{"path": "calc.go"})
	require.NoError(t, err)
	contains(t, result(t, r)["text"], "calc.go")
}

func readTree(t *testing.T, d *daemontest.Daemon, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(d.Root(), path))
	require.NoError(t, err)
	return string(b)
}

func TestShellProcessesAndGitAgainstTheStandIn(t *testing.T) {
	d, run := e2e(t)
	r, err := run("shell", map[string]any{"command": "echo hello; echo done > made.txt"})
	require.NoError(t, err)
	res := result(t, r)
	assert.Equal(t, "0", num(res["exit"]))
	assert.Equal(t, "hello\n[exit code 0]\n", res["text"])
	assert.Equal(t, engine.FactExec, r.Fact.Kind)

	// a long output is cut to a head and a tail, and the whole is read as the process's
	r, err = run("shell", map[string]any{"command": "seq 1 20000"})
	require.NoError(t, err)
	res = result(t, r)
	ref, _ := res["output_ref"].(string)
	require.NotEmpty(t, ref, res["text"])
	r, err = run("read", map[string]any{"path": "artifact:" + ref, "offset": 19999})
	require.NoError(t, err)
	contains(t, result(t, r)["text"], "19999: 19999", "20000: 20000")

	// a command that runs on is a process: listed, then killed
	r, err = run("shell", map[string]any{"command": "sleep 60", "background": true})
	require.NoError(t, err)
	id, _ := result(t, r)["process"].(string)
	require.NotEmpty(t, id)
	r, err = run("process", map[string]any{"action": "list"})
	require.NoError(t, err)
	var running *engine.ProcessView
	for i, v := range r.State.Processes {
		if v.ID == id {
			running = &r.State.Processes[i]
		}
	}
	require.NotNil(t, running)
	assert.Equal(t, "running", running.State)
	assert.Equal(t, "sleep 60", running.Command)
	r, err = run("process", map[string]any{"action": "wait", "id": "p1", "until": "exit"})
	require.NoError(t, err)
	contains(t, result(t, r)["text"], "process p1 exited with exit code 0")
	r, err = run("process", map[string]any{"action": "kill", "id": id})
	require.NoError(t, err)
	assert.Equal(t, "killed process "+id, result(t, r)["text"])
	_, err = run("process", map[string]any{"action": "output", "id": "p99"})
	requireCode(t, err, "not_found.process", false)

	// git: the tree is dirty, a diff names the file, a commit moves the head
	r, err = run("status", nil)
	require.NoError(t, err)
	assert.Equal(t, true, result(t, r)["dirty"])
	contains(t, result(t, r)["text"], "made.txt")
	r, err = run("diff", nil)
	require.NoError(t, err)
	contains(t, result(t, r)["text"], "made.txt")
	r, err = run("commit", map[string]any{"message": "made it"})
	require.NoError(t, err)
	head := strings.TrimSpace(d.Git("rev-parse", "HEAD"))
	assert.Equal(t, head, r.State.Head)
	assert.Equal(t, head, result(t, r)["hash"])
	assert.Equal(t, "made it", body(t, r.Fact)["message"])
	r, err = run("log", map[string]any{"limit": 1})
	require.NoError(t, err)
	commits := result(t, r)["commits"].([]any)
	require.Len(t, commits, 1)
	assert.Equal(t, "made it", commits[0].(map[string]any)["subject"])
	assert.Equal(t, head, commits[0].(map[string]any)["hash"])
	r, err = run("status", nil)
	require.NoError(t, err)
	assert.Equal(t, false, result(t, r)["dirty"])
	r, err = run("commit", map[string]any{"message": "again"})
	require.NoError(t, err)
	assert.Equal(t, false, result(t, r)["committed"])
}

// A call sent again after a lost reply is answered from the host's memory of
// the actor's call id, and the translation says so.
func TestARepeatedWriteIsAnsweredFromTheHostsMemory(t *testing.T) {
	d, _ := e2e(t)
	r, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: d.MCPURL(), Token: e2eToken, Clock: memory.NewClock(time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	c := remote.New(viaMCP{r})
	req := remote.Request{Call: engine.Call{ID: "same-call"}, Op: "write", Args: asJSON(map[string]any{"path": "w.txt", "content": "x\n"})}
	first, err := c.Do(context.Background(), req)
	require.NoError(t, err)
	assert.NotContains(t, result(t, first)["text"], "repeated")
	again, err := c.Do(context.Background(), req)
	require.NoError(t, err)
	contains(t, result(t, again)["text"], "a repeated call")
	assert.Equal(t, true, body(t, again.Fact)["repeated"])
	var seen []string
	for _, q := range d.Requests() {
		if q.Tool == "write" {
			seen = append(seen, q.CallID)
		}
	}
	assert.Equal(t, []string{"same-call", "same-call"}, seen)
}

// A commit sent again after the host restarted (which forgets the ids of
// commits) is answered as the first time was, from the newest commit's message
// and the head the actor recorded (at).
func TestARepeatedCommitAfterTheHostRestartedIsAnsweredFromAt(t *testing.T) {
	d, run := e2e(t)
	before := strings.TrimSpace(d.Git("rev-parse", "HEAD"))
	_, err := run("write", map[string]any{"path": "c.txt", "content": "c\n"})
	require.NoError(t, err)
	r, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: d.MCPURL(), Token: e2eToken, Clock: memory.NewClock(time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	client := remote.New(viaMCP{r})
	req := remote.Request{Call: engine.Call{ID: "commit-1"}, Op: "commit", Args: asJSON(map[string]any{"message": "add c", "at": before})}
	first, err := client.Do(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, true, result(t, first)["committed"])
	head := strings.TrimSpace(d.Git("rev-parse", "HEAD"))
	require.NotEqual(t, before, head)

	d.Restart()
	again, err := client.Do(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, true, result(t, again)["committed"], result(t, again)["text"])
	assert.Equal(t, head, result(t, again)["hash"])
	require.NotNil(t, again.Fact)
	assert.Equal(t, engine.FactCommit, again.Fact.Kind)
	assert.Equal(t, "add c", body(t, again.Fact)["message"])
	assert.Equal(t, head, strings.TrimSpace(d.Git("rev-parse", "HEAD")), "nothing was committed twice")
}
