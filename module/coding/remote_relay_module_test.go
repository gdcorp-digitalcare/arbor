package coding_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/remote"
)

// The relay at the module's methods, on a node that is rebuilt over the same
// stores as a restart is: what a call that is sent again answers, what a push
// carries and what it never does, a command judged on the node before the host
// is reached.

// callAs is a call of the workspace's method under the id the actor's recorded call has.
func (h *hostWorld) callAs(m *coding.Module, actor, id, method string, args any) (reply, error) {
	h.t.Helper()
	raw, _ := json.Marshal(args)
	out, err := h.methods(m, actor)[method](context.Background(), module.CallInfo{CallID: id, Session: hostRef, Actor: actor}, raw)
	if err != nil {
		return reply{}, err
	}
	var r reply
	require.NoError(h.t, json.Unmarshal(out, &r), string(out))
	return r, nil
}

// nodeWithSecrets is a node that resolves the repository's credential, as the root's does.
func (h *hostWorld) nodeWithSecrets(name, secret string) *coding.Module {
	h.t.Helper()
	d := h.deps(name)
	d.Secrets = func(_ context.Context, _ domain.SecretContext, ref string) (string, error) {
		assert.Equal(h.t, "secret:gh", ref)
		return secret, nil
	}
	m, err := coding.New(d)
	require.NoError(h.t, err)
	m.OpenOn(provision.MemoryBackend)
	h.nodes[name] = m
	return m
}

func (h *hostWorld) toolsCalled() []string {
	var out []string
	for _, q := range h.d.Requests() {
		if q.Tool != "" {
			out = append(out, q.Tool)
		}
	}
	return out
}

func count(list []string, what string) int {
	n := 0
	for _, s := range list {
		if s == what {
			n++
		}
	}
	return n
}

// A changing call carries the actor's call id to the daemon, and one sent
// again after the node that sent it first died is answered the way the first
// was: the daemon says it was repeated, and the same reply and fact come back.
func TestAChangingCallSentAgainAfterARestartIsAnsweredRepeated(t *testing.T) {
	for _, op := range []struct {
		name, method string
		args         map[string]any
		tool         string
	}{
		{"a write", "write", map[string]any{"path": "notes/a.txt", "content": "hello\n"}, "write"},
		{"a commit", "commit", map[string]any{"message": "again"}, "git_commit"},
	} {
		t.Run(op.name, func(t *testing.T) {
			h := newHosts(t)
			a := h.node("node-a")
			h.up(a, "p.w1")
			if op.method == "commit" {
				_, err := h.callAs(a, "p.w1", "setup-write", "write", map[string]any{"path": "n.txt", "content": "x\n"})
				require.NoError(t, err)
			}
			// the daemon runs the call and its reply is lost on the way back
			h.d.CutNext(op.tool)
			_, err := h.callAs(a, "p.w1", "c-1", op.method, op.args)
			require.Error(t, err, "the actor did not get the answer")
			assert.True(t, domain.IsRetryable(err), "the step is retried: %v", err)

			// the node is gone; another, over the same rows, is handed the same call again
			b := h.node("node-b")
			first, err := h.callAs(b, "p.w1", "c-1", op.method, op.args)
			if op.method == "commit" {
				// the daemon answers a repeat of a commit from its memory only (a restart loses it): not sent again,
				// and the agent is told it may have run
				code, _ := refusalOf(t, first, err)
				assert.Equal(t, coding.CodeCallMayHaveRun, code)
				assert.Equal(t, 1, count(h.toolsCalled(), op.tool), "the daemon saw the commit once")
				assert.Equal(t, "2", strings.TrimSpace(h.d.Git("rev-list", "--count", "HEAD")), "one commit on the seed, one made once")
				return
			}
			require.NoError(t, err)
			require.Nil(t, first.Error, "%+v", first.Error)
			require.NotNil(t, first.Fact, "the fact of the first run comes back")
			// and a third time, on yet another: the same
			c := h.node("node-c")
			second, err := h.callAs(c, "p.w1", "c-1", op.method, op.args)
			require.NoError(t, err)
			assert.Equal(t, first, second)

			assert.Equal(t, 3, count(h.toolsCalled(), op.tool), "the daemon was asked three times and ran it once")
			assert.Equal(t, "hello\n", readFile(t, h.d.Root(), "notes/a.txt"))
		})
	}
}

// A call that changes the host and has no id is not sent: nothing could tell
// a repeat of it.
func TestAChangingCallWithNoIdIsNotSent(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	before := len(h.toolsCalled())
	r, err := h.callAs(a, "p.w1", "", "write", map[string]any{"path": "x.txt", "content": "x"})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Contains(t, r.Error.Reason, "no call id")
	assert.Equal(t, before, len(h.toolsCalled()), "nothing reached the daemon")
}

const gitRemote = "https://git.example.test/app.git"

// withCredential is a world whose repository carries a credential the node resolves.
func withCredential(t *testing.T, cfg daemontest.Config) (*hostWorld, *coding.Module) {
	t.Helper()
	h := newHostsOf(t, cfg)
	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh"}
	m := h.nodeWithSecrets("node-a", daemontest.MadeUpGitToken)
	h.up(m, "p.w1")
	return h, m
}

// A push goes to the host's own remote with the credential the node resolved,
// carried only in the call's _meta: the remote's branch is the workspace's,
// and the token is in no reply, no log, no row, no post and no request the
// stand-in kept.
func TestAPushOnAHostLandsOnTheRemoteAndTheTokenIsNowhereElse(t *testing.T) {
	h, m := withCredential(t, daemontest.Config{})
	_, err := h.callAs(m, "p.w1", "w1", "write", map[string]any{"path": "pushed.txt", "content": "pushed\n"})
	require.NoError(t, err)
	c, err := h.callAs(m, "p.w1", "c1", "commit", map[string]any{"message": "to push"})
	require.NoError(t, err)
	require.Nil(t, c.Error)

	r, err := h.callAs(m, "p.w1", "push-1", "push", map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	require.NotNil(t, r.Fact)
	assert.Equal(t, "coding.push", r.Fact.Kind)
	branch := h.row("p.w1").Branch
	assert.Equal(t, strings.TrimSpace(h.d.Git("rev-parse", "HEAD")), strings.TrimSpace(h.d.RemoteGit("rev-parse", branch)))
	assert.Contains(t, h.d.RemoteGit("show", branch+":pushed.txt"), "pushed")

	for what, where := range map[string]string{
		"the reply": fmt.Sprint(r), "the logs": h.logs.String(), "the row": fmt.Sprintf("%+v", h.row("p.w1")),
		"the posts": fmt.Sprint(h.poster.seen()), "the daemon's requests": fmt.Sprintf("%+v", h.d.Requests()),
	} {
		assert.NotContains(t, where, daemontest.MadeUpGitToken, what)
	}
	assert.NotContains(t, h.logs.String(), remote.MetaCredential, "nothing logs a call's _meta")
	assert.NotContains(t, h.logs.String(), "_meta")
	require.NotEmpty(t, h.d.GitServerSaw())
	assert.NotEmpty(t, h.d.GitServerSaw()[len(h.d.GitServerSaw())-1].Authorization, "git was asked, and answered it with the token")

	// pushed again, the same call id: a push is safe to send again, and the host answers from memory, nothing is pushed twice
	again, err := h.callAs(m, "p.w1", "push-1", "push", map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, r, again)
}

// A push whose repository carries no credential sends none: the daemon asks, and says so.
func TestAPushWithNoCredentialIsTheHostsToRefuse(t *testing.T) {
	h := newHosts(t)
	m := h.node("node-a")
	h.up(m, "p.w1")
	r, err := h.callAs(m, "p.w1", "push-1", "push", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, "needs.credential", r.Error.Code)
	assert.Empty(t, strings.TrimSpace(h.d.RemoteGit("branch", "--list", "arbor/*")))
}

// The prompt a person approves a push by is a count only for a workspace on a host: the branch and the
// head, never a path; and a branch that moved since is the push_moved refusal.
func TestAPushPromptOnAHostIsACountAndNoPaths(t *testing.T) {
	h, m := withCredential(t, daemontest.Config{})
	_, err := h.callAs(m, "p.w1", "w1", "write", map[string]any{"path": "secret-plans.txt", "content": "x\n"})
	require.NoError(t, err)
	_, err = h.callAs(m, "p.w1", "c1", "commit", map[string]any{"message": "plans"})
	require.NoError(t, err)

	prompt, head, err := m.PushPrompt(context.Background(), domain.Agent{ID: "p.w1", Name: "repo"})
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(h.d.Git("rev-parse", "HEAD")), head)
	assert.Contains(t, prompt, "push branch "+h.row("p.w1").Branch)
	assert.Contains(t, prompt, "repository app (https://git.example.test/app.git)")
	assert.Contains(t, prompt, "does not say what the push sends")
	assert.NotContains(t, prompt, "secret-plans.txt", "no path of a workspace on a host is listed")
	assert.Contains(t, prompt, "approves further pushes of this branch for the session")
}

// A command the rules hold is judged on the node before the host is reached: a participant's, not yet
// confirmed, is asked for and sends nothing; confirmed, it is sent and the host runs it.
func TestAHeldCommandIsJudgedOnTheNodeBeforeTheHostIsReached(t *testing.T) {
	h := newHosts(t)
	h.set.s.Approve = []string{"echo held*"}
	m := h.node("node-a")
	h.up(m, "p.w1")
	before := count(h.toolsCalled(), "shell")

	r, err := h.callAs(m, "p.w1", "s1", "shell", map[string]any{"command": "echo held one", "asker": "participant"})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, "conflict.confirm_required", r.Error.Code, "the participant's confirmation is asked for")
	assert.Equal(t, before, count(h.toolsCalled(), "shell"), "nothing was sent to the host")

	// an agent's command whose key nobody approved is refused as the engine refuses it
	r, err = h.callAs(m, "p.w1", "s2", "shell", map[string]any{"command": "echo held two", "call": map[string]any{"agent": "p.a1", "id": "x"}})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, "needs.approval", r.Error.Code)
	assert.Equal(t, before, count(h.toolsCalled(), "shell"))

	r, err = h.callAs(m, "p.w1", "s3", "shell", map[string]any{"command": "echo held one", "asker": "participant", "confirm": true})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.Contains(t, r.text(t), "held one")
	assert.Equal(t, before+1, count(h.toolsCalled(), "shell"), "confirmed, it was sent once")
}

// A host that holds the command anyway (held_commands: hold) is a fault the relay says in so many words,
// and it neither hangs nor is retried. The node has let the command through (a plain actor's command is
// never asked about), so the hold is the host's own.
func TestAHostThatHoldsACommandIsAClearFault(t *testing.T) {
	h := newHostsOf(t, daemontest.Config{HoldCommands: true})
	m := h.node("node-a")
	h.up(m, "p.w1")
	r, err := h.callAs(m, "p.w1", "s1", "shell", map[string]any{"command": "git push --dry-run origin HEAD"})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, "internal.workspace_host_policy", r.Error.Code)
	assert.Contains(t, r.Error.Reason, "held_commands: run")
	assert.Equal(t, 1, count(h.toolsCalled(), "shell"), "the host was asked once and never again")
}

// A host whose daemon lacks a tool the translation needs is not opened: it is lost, with the missing tool named,
// and the workspace's next operation says so.
func TestAHostWhoseDaemonLacksAToolIsNotOpened(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		tools  string
		remote string
		push   bool
		says   string
	}{
		"a tool of the table missing": {tools: `"workspace","read","list","write","edit","patch","outline","glob","grep","shell","process_list","process_output","process_kill","git_status","git_diff","git_log","git_push"`, remote: gitRemote, push: true, says: "does not list git_commit"},
		"git_push missing":            {tools: allTools(false), remote: gitRemote, push: true, says: "does not list git_push"},
		"another repository":          {tools: allTools(true), remote: "https://git.example.test/other.git", push: true, says: "another repository"},
		"a host that may not push":    {tools: allTools(true), remote: gitRemote, push: false, says: "may not push"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHosts(t)
			d := h.deps("node-a")
			d.Dial = func(context.Context, coding.DaemonAddress) (coding.Daemon, error) {
				return fakeDaemon{call: func(tool string, _ map[string]json.RawMessage) (coding.DaemonResult, error) {
					body := fmt.Sprintf(`{"contract":"workspace/1","tools":[%s],"repositories":[{"branch":"b","head":"h","remote":%q,"push":%v}]}`, tc.tools, tc.remote, tc.push)
					return coding.DaemonResult{Structured: json.RawMessage(body), Text: body}, nil
				}}, nil
			}
			m, err := coding.New(d)
			require.NoError(t, err)
			m.OpenOn(provision.MemoryBackend)
			h.begin(m, "p.w1")
			h.ready()
			h.sweep(m)
			w := h.row("p.w1")
			assert.Equal(t, coding.HostLost, w.Host.State)
			assert.Contains(t, w.Host.Reason, tc.says)
			r, err := h.callAs(m, "p.w1", "r1", "read", map[string]any{"path": "calc.go"})
			require.NoError(t, err)
			require.NotNil(t, r.Error)
			assert.Contains(t, r.Error.Reason, tc.says)
			_ = ctx
		})
	}
}

// allTools is every tool the translation needs, as the daemon lists them.
func allTools(push bool) string {
	names := []string{"workspace", "read", "list", "write", "edit", "patch", "outline", "glob", "grep", "shell", "process_list", "process_output", "process_kill",
		"git_status", "git_diff", "git_log", "git_commit", "git_reset"}
	if push {
		names = append(names, "git_push")
	}
	return `"` + strings.Join(names, `","`) + `"`
}

// A shell command and a push are changing calls too: the daemon ran them, the reply was lost, and another
// node that is handed the call again gets the answer of the first run, the host having run it once (a shell command is
// answered from the process it started, a push is safe to send again).
func TestAShellAndAPushSentAgainAfterARestartAreRunOnce(t *testing.T) {
	t.Run("a shell command", func(t *testing.T) {
		h := newHosts(t)
		h.up(h.node("node-a"), "p.w1")
		args := map[string]any{"command": "echo ran >> runs.txt; cat runs.txt"}
		h.d.CutNext("shell")
		_, err := h.callAs(h.node("node-a"), "p.w1", "c-1", "shell", args)
		require.Error(t, err)
		assert.True(t, domain.IsRetryable(err), "%v", err)
		again, err := h.callAs(h.node("node-b"), "p.w1", "c-1", "shell", args)
		require.NoError(t, err)
		require.Nil(t, again.Error, "%+v", again.Error)
		assert.Equal(t, "ran\n", readFile(t, h.d.Root(), "runs.txt"), "the host ran it once")
		third, err := h.callAs(h.node("node-c"), "p.w1", "c-1", "shell", args)
		require.NoError(t, err)
		assert.Equal(t, again, third)
		assert.Equal(t, 3, count(h.toolsCalled(), "shell"))
	})
	t.Run("a push", func(t *testing.T) {
		h, a := withCredential(t, daemontest.Config{})
		_, err := h.callAs(a, "p.w1", "w1", "write", map[string]any{"path": "p.txt", "content": "p\n"})
		require.NoError(t, err)
		_, err = h.callAs(a, "p.w1", "c1", "commit", map[string]any{"message": "p"})
		require.NoError(t, err)
		h.d.CutNext("git_push")
		_, err = h.callAs(a, "p.w1", "push-1", "push", map[string]any{})
		require.Error(t, err)
		b := h.nodeWithSecrets("node-b", daemontest.MadeUpGitToken)
		again, err := h.callAs(b, "p.w1", "push-1", "push", map[string]any{})
		require.NoError(t, err)
		require.Nil(t, again.Error, "%+v", again.Error)
		assert.Equal(t, strings.TrimSpace(h.d.Git("rev-parse", "HEAD")), strings.TrimSpace(h.d.RemoteGit("rev-parse", h.row("p.w1").Branch)))
		assert.Equal(t, 2, count(h.toolsCalled(), "git_push"))
	})
}

// A command that is sent again is judged again: the approval row it needs is looked for on the node that
// re-drives it, and without one it is refused and the host is never asked.
func TestAHeldCommandSentAgainStillNeedsItsApprovalRow(t *testing.T) {
	args := map[string]any{"command": "echo held one", "call": map[string]any{"agent": "p.a1", "id": "x"}}
	for _, approved := range []bool{true, false} {
		t.Run(fmt.Sprintf("approved=%v", approved), func(t *testing.T) {
			h := newHosts(t)
			h.set.s.Approve = []string{"echo held*"}
			a := h.node("node-a")
			h.up(a, "p.w1")
			if approved {
				require.NoError(t, h.store.RememberApproval(context.Background(), hostRef.ID, "shell:echo held one", "ops", h.clock.Now()))
			}
			h.d.CutNext("shell")
			first, err := h.callAs(a, "p.w1", "c-1", "shell", args)
			second, err2 := h.callAs(h.node("node-b"), "p.w1", "c-1", "shell", args)
			require.NoError(t, err2)
			if approved {
				require.Error(t, err)
				require.Nil(t, second.Error, "%+v", second.Error)
				assert.Equal(t, 2, count(h.toolsCalled(), "shell"))
				return
			}
			require.NoError(t, err)
			for _, r := range []reply{first, second} {
				require.NotNil(t, r.Error)
				assert.Equal(t, "needs.approval", r.Error.Code)
			}
			assert.Zero(t, count(h.toolsCalled(), "shell"), "the host was never asked")
		})
	}
}

// A host is lost only for what a well formed answer says is wrong: an answer that is malformed, one that
// lists no repository, a refusal of the daemon, a failed call are tried again with the backoff of every
// door error, and the host is not lost.
func TestAnOddAnswerOfTheWorkspaceToolIsRetriedNotLost(t *testing.T) {
	for name, answer := range map[string]func() (coding.DaemonResult, error){
		"malformed": func() (coding.DaemonResult, error) {
			return coding.DaemonResult{Structured: json.RawMessage(`{"tools":5}`), Text: `{"tools":5}`}, nil
		},
		"no repositories": func() (coding.DaemonResult, error) {
			b := `{"tools":[` + allTools(true) + `],"repositories":[]}`
			return coding.DaemonResult{Structured: json.RawMessage(b), Text: b}, nil
		},
		"a refusal": func() (coding.DaemonResult, error) {
			b := `{"code":"conflict.busy","reason":"busy","now":"n","next":"x","retry":"yes"}`
			return coding.DaemonResult{IsError: true, Structured: json.RawMessage(b), Text: b}, nil
		},
		"a failed call": func() (coding.DaemonResult, error) {
			return coding.DaemonResult{}, domain.Unavailable("the host dropped the call", nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHosts(t)
			d := h.deps("node-a")
			d.Dial = func(context.Context, coding.DaemonAddress) (coding.Daemon, error) {
				return fakeDaemon{call: func(string, map[string]json.RawMessage) (coding.DaemonResult, error) { return answer() }}, nil
			}
			m, err := coding.New(d)
			require.NoError(t, err)
			m.OpenOn(provision.MemoryBackend)
			h.begin(m, "p.w1")
			h.ready()
			h.sweep(m)
			assert.NotEqual(t, coding.HostLost, h.row("p.w1").Host.State)
			assert.NotEqual(t, coding.HostOpen, h.row("p.w1").Host.State, "not opened either")
		})
	}
}

// What a mismatch says of a repository is its host and path: never the user or the password a URL carries.
func TestAMismatchNamesNoCredentialOfAURL(t *testing.T) {
	h := newHosts(t)
	d := h.deps("node-a")
	d.Dial = func(context.Context, coding.DaemonAddress) (coding.Daemon, error) {
		return fakeDaemon{call: func(string, map[string]json.RawMessage) (coding.DaemonResult, error) {
			b := fmt.Sprintf(`{"tools":[%s],"repositories":[{"remote":"https://x-access-token:ghs_SECRETSECRET@git.example.test/other.git?token=abc","push":true}]}`, allTools(true))
			return coding.DaemonResult{Structured: json.RawMessage(b), Text: b}, nil
		}}, nil
	}
	m, err := coding.New(d)
	require.NoError(t, err)
	m.OpenOn(provision.MemoryBackend)
	h.begin(m, "p.w1")
	h.ready()
	h.sweep(m)
	w := h.row("p.w1")
	require.Equal(t, coding.HostLost, w.Host.State)
	assert.Contains(t, w.Host.Reason, "git.example.test/other")
	for _, secret := range []string{"ghs_SECRETSECRET", "x-access-token", "token=abc"} {
		assert.NotContains(t, w.Host.Reason, secret)
		assert.NotContains(t, h.logs.String(), secret)
	}
}
