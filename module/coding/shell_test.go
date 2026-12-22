package coding_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/workspace/engine/sandbox"
)

// timers is the module's injected timer (Deps.After): every timer the
// module arms is a channel the test fires, so a timeout is the test's, never
// the wall clock's.
type timers struct {
	mu    sync.Mutex
	asked []timer
	cond  chan struct{}
}

type timer struct {
	d  time.Duration
	ch chan time.Time
}

func newTimers() *timers { return &timers{cond: make(chan struct{}, 64)} }

func (ts *timers) after(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ts.mu.Lock()
	ts.asked = append(ts.asked, timer{d: d, ch: ch})
	ts.mu.Unlock()
	ts.cond <- struct{}{}
	return ch
}

// fire waits for a timer of d (a hang guard of 10s) and fires it.
func (ts *timers) fire(t *testing.T, d time.Duration) {
	t.Helper()
	guard := time.After(10 * time.Second)
	for {
		ts.mu.Lock()
		for i, x := range ts.asked {
			if x.d == d {
				ts.asked = append(ts.asked[:i], ts.asked[i+1:]...)
				ts.mu.Unlock()
				x.ch <- time.Time{}
				return
			}
		}
		ts.mu.Unlock()
		select {
		case <-ts.cond:
		case <-guard:
			t.Fatalf("no timer of %s was armed", d)
		}
	}
}

func (f *shellFixture) call(t *testing.T, actor, method string, args any) reply {
	t.Helper()
	ws := module.ActorScope{Session: f.ref, Actor: actor, Definition: coding.Definition, Kind: domain.DefinitionActor}
	raw, _ := json.Marshal(args)
	out, err := f.m.For(ws, nil).Methods()[method](context.Background(), module.CallInfo{CallID: "x", Session: f.ref, Actor: actor}, raw)
	require.NoError(t, err, method)
	var r reply
	require.NoError(t, json.Unmarshal(out, &r), string(out))
	return r
}

func (r reply) str(t *testing.T, key string) string {
	t.Helper()
	var s string
	require.NoError(t, json.Unmarshal(r.Result[key], &s), key)
	return s
}

func (r reply) num(t *testing.T, key string) int {
	t.Helper()
	var n int
	require.NoError(t, json.Unmarshal(r.Result[key], &n), key)
	return n
}

// openShell opens a workspace of actor under strategy.
func openShell(t *testing.T, f *shellFixture, actor, strategy string) {
	t.Helper()
	f.set.s.Sandbox = strategy
	open := f.call(t, actor, "open", map[string]any{"repo": "app", "name": strings.ReplaceAll(actor, ".", "-")})
	require.Nil(t, open.Error, "%+v", open.Error)
}

// shell runs one command (docs/2026-11-09-design-coding-tools.md §2.7): bash -c in the
// clone's root under the workspace's sandbox, stdout and stderr merged in
// order, the exit code stated; a cwd inside the clone moves it, one outside
// is refused. Under every strategy the machine has.
func TestShellRunsOneCommandInTheWorkspace(t *testing.T) {
	for i, strategy := range strategies(t) {
		t.Run(strategy, func(t *testing.T) {
			f := newShellFixture(t, nil, hosts{})
			actor := fmt.Sprintf("p.s%d", i)
			openShell(t, f, actor, strategy)
			w, err := f.store.Get(context.Background(), actor)
			require.NoError(t, err)

			r := f.call(t, actor, "shell", map[string]any{"command": "echo one; echo two >&2; echo three; pwd; exit 3"})
			require.Nil(t, r.Error, "%+v", r.Error)
			assert.Equal(t, 3, r.num(t, "exit"))
			out := r.str(t, "output")
			assert.Equal(t, "one\ntwo\nthree\n"+w.Clone+"\n", out, "merged in order")
			assert.Contains(t, r.text(t), "exit code 3")
			assert.Equal(t, "coding.exec", r.Fact.Kind)
			assert.Equal(t, strategy, r.str(t, "sandbox"))

			require.NoError(t, os.MkdirAll(filepath.Join(w.Clone, "src", "a"), 0o755))
			r = f.call(t, actor, "shell", map[string]any{"command": "pwd", "cwd": "src/a"})
			require.Nil(t, r.Error)
			assert.Equal(t, filepath.Join(w.Clone, "src", "a")+"\n", r.str(t, "output"))
			for _, bad := range []string{"..", "/tmp", "calc.go", "nope"} {
				r = f.call(t, actor, "shell", map[string]any{"command": "pwd", "cwd": bad})
				require.NotNil(t, r.Error, bad)
				assert.True(t, strings.HasPrefix(r.Error.Code, "req.invalid") || strings.HasPrefix(r.Error.Code, "not_found"), "%s: %s", bad, r.Error.Code)
			}
			r = f.call(t, actor, "shell", map[string]any{"command": ""})
			require.NotNil(t, r.Error)
		})
	}
}

// gone waits (a hang guard of 10s, never a sleep) until pid is no process:
// the group's kill reached what the command left running.
func gone(t *testing.T, pid int) {
	t.Helper()
	guard := time.After(10 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		select {
		case <-guard:
			t.Fatalf("process %d outlived its group's kill", pid)
		default:
			runtime.Gosched()
		}
	}
}

// The tool tells the model what the shell is: stateless, not interactive,
// and the flags to use instead.
func TestTheShellToolSaysWhatItIs(t *testing.T) {
	m, _ := newToolFixture(t)
	d := toolByName(t, m.For(agentScope(), nil).Tools(), "ws_shell").Description
	for _, s := range []string{"stateless", "interactive", "--yes", "background", "timeout"} {
		assert.Contains(t, d, s)
	}
}

// A secret's value a command prints is replaced by the setting that named
// it, [coding.env.<name>]: the engine's label is the embedder's
// (engine.Config.SecretLabel), and Arbor's is its own key.
func TestASecretInACommandsOutputReadsAsItsSetting(t *testing.T) {
	// a node that allows none holds no coding.env secret (the node rule), so
	// the node here allows only the OS's strategies
	confined := strategies(t)[1:]
	if len(confined) == 0 {
		t.Skip("no OS sandbox on this machine")
	}
	f := newShellFixtureAllowing(t, secretsMap{"npm": "tok-acme-1234"}, hosts{}, sandbox.Seatbelt, sandbox.Bubblewrap)
	f.set.s.Env = map[string]string{"NPM_TOKEN": "secret:npm"}
	openShell(t, f, "p.sec", confined[0]) // the label is the engine's under any strategy
	r := f.call(t, "p.sec", "shell", map[string]any{"command": `echo "token=$NPM_TOKEN"`})
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.Equal(t, "token=[coding.env.NPM_TOKEN]\n", r.str(t, "output"))
}

// Under a confinement git in the shell only reads: the repository's git
// directory is not writable to a command, so a commit there fails and the
// tree's history is moved by the workspace's own operations (commit,
// checkout, push), as ws_shell's description says.
func TestGitInAConfinedShellOnlyReads(t *testing.T) {
	for i, strategy := range strategies(t) {
		if strategy == "none" {
			continue
		}
		t.Run(strategy, func(t *testing.T) {
			f := newShellFixture(t, nil, hosts{})
			actor := fmt.Sprintf("p.g%d", i)
			openShell(t, f, actor, strategy)

			r := f.call(t, actor, "shell", map[string]any{"command": "git status --short && git log -1 --format=%s"})
			require.Nil(t, r.Error, "%+v", r.Error)
			assert.Equal(t, 0, r.num(t, "exit"), r.str(t, "output"))

			r = f.call(t, actor, "shell", map[string]any{"command": "echo x > new.txt && git add new.txt && git -c user.name=a -c user.email=a@b.test commit -m x"})
			require.Nil(t, r.Error, "%+v", r.Error)
			assert.NotEqual(t, 0, r.num(t, "exit"), r.str(t, "output"))

			c := f.call(t, actor, "commit", map[string]any{"message": "add new.txt"})
			require.Nil(t, c.Error, "%+v", c.Error)
		})
	}
}
