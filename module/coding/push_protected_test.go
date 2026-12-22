package coding_test

// The workspace engine's guard of protected paths (workspace v0.9.0: commit,
// checkpoint and push refuse a protected path, auth.forbidden.protected_path,
// its paths in the details) is the only one: every way a push leaves Arbor
// ends at the engine's push, and these tests show it refuses there, with
// nothing of Arbor's own judging first.
//
// The ways a push leaves Arbor: the agent's ws_push (the person's approval
// asked, answered, or remembered), the operator's route and a participant's
// post to an exposed workspace (both post to the workspace actor), and the
// workspace actor's own push method, which every one of them reaches. A
// checkpoint and a close never push.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/egress"
	"github.com/loaapp/workspace/engine/fault"
	"github.com/loaapp/workspace/engine/gitws"
	"github.com/loaapp/workspace/engine/proxy"
	"github.com/loaapp/workspace/engine/sandbox"
)

const workflow = ".github/workflows/x.yml"

// protectedOf reads the paths of an engine refusal's details (one
// protected_path each, Value the path, Message its change).
func protectedOf(t *testing.T, details []fault.Detail) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, d := range details {
		if d.Code == gitws.DetailProtected {
			got[d.Value] = d.Message
		}
	}
	return got
}

// refusedAtPush asserts err is the engine's refusal of a push of a protected
// path: the code, not retryable, the paths with their change, the push as
// what was refused; and that nothing was sent to the remote.
func refusedAtPush(t *testing.T, f *pushFixture, code string, details []fault.Detail, want map[string]string) {
	t.Helper()
	assert.Equal(t, "auth.forbidden.protected_path", code)
	assert.Equal(t, want, protectedOf(t, details))
	refused := ""
	for _, d := range details {
		if d.Code == gitws.DetailRefused {
			refused = d.Value
		}
	}
	assert.Equal(t, "push", refused, "what was refused")
	assert.Empty(t, git(t, f.remote, "branch", "--list", pushBranch), "the remote never has the branch")
}

// ws_push: the plan the engine reads at the ask is its refusal, so nobody is
// asked about a push it will refuse, and nothing is remembered or sent.
func TestWsPushOfAProtectedPathIsTheEnginesRefusalBeforeAPersonIsAsked(t *testing.T) {
	f := newPushFixture(t)
	f.write(t, workflow, "on: push\n")
	f.write(t, "ok.txt", "ok\n")
	f.commit(t, "a workflow and a file")
	_, h, err := f.pushAs(t, "c1", `{}`, "")
	require.Error(t, err)
	_, held := domain.AsHold(err)
	require.False(t, held, "no person is asked about a push that will be refused")
	de := domain.As(err)
	require.NotNil(t, de, "%v", err)
	assert.Equal(t, "auth.forbidden.protected_path", de.Code)
	assert.False(t, de.Retryable)
	assert.Equal(t, []string{workflow}, detailValues(de, gitws.DetailProtected))
	assert.Empty(t, h.sends)
	_, remembered, rerr := f.store.Approval(context.Background(), f.ref.ID, "push:p.w1")
	require.NoError(t, rerr)
	assert.False(t, remembered)
	assert.Empty(t, git(t, f.remote, "branch", "--list", pushBranch))
}

func detailValues(de *domain.Error, code string) []string {
	var out []string
	for _, d := range de.Details {
		if d.Code == code {
			out = append(out, d.Value)
		}
	}
	return out
}

// ws_push, answered: a person approved the push asked about, and a protected
// path was committed since. The plan's head moved, so the push is not sent
// (push_moved); a push of that same head, had it not moved, is refused by the
// plan the same way as at the ask.
func TestAProtectedPathCommittedWhileThePushIsHeldIsNotSent(t *testing.T) {
	f := newPushFixture(t)
	f.workspaceCommit(t, "one.txt")
	hold, _, err := f.pushAs(t, "c1", `{}`, "")
	require.NoError(t, err)
	require.Equal(t, domain.HoldApproval, hold.Reason)
	f.write(t, workflow, "on: push\n")
	f.commit(t, "a workflow")
	_, h, err := f.pushAs(t, "c1", `{}`, "ops")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, coding.CodePushMoved), "%v", err)
	assert.Empty(t, h.sends)
	assert.Empty(t, git(t, f.remote, "branch", "--list", pushBranch))
	// asked again, the plan is the engine's refusal
	_, h, err = f.pushAs(t, "c2", `{}`, "")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "auth.forbidden.protected_path"), "%v", err)
	assert.Empty(t, h.sends)
}

// ws_push under a remembered approval is not judged at the tool (Arbor holds
// no guard of its own), so the send is staged; the workspace's own push
// refuses it, and so does the workspace's push method called by any other
// door: the operator's route and a participant's post both post to the
// actor, which answers with this refusal. The remote never has the branch.
func TestTheWorkspacesOwnPushRefusesAProtectedPath(t *testing.T) {
	f := newPushFixture(t)
	f.write(t, workflow, "on: push\n")
	f.commit(t, "a workflow")
	require.NoError(t, f.store.RememberApproval(context.Background(), f.ref.ID, "push:p.w1", "ops", f.clock.Now()))

	hold, h, err := f.pushAs(t, "c1", `{}`, "")
	require.NoError(t, err)
	assert.Equal(t, domain.HoldExternal, hold.Reason, "a remembered approval stages the send")
	assert.Len(t, h.sends, 1)

	r := call(t, f.gitFixture, "push", nil)
	require.NotNil(t, r.Error, "the workspace's own push refuses")
	refusedAtPush(t, f, r.Error.Code, r.Error.Details, map[string]string{workflow: "added"})

	// the operator's route posts the push to the actor; the actor's reply
	// is the refusal above
	var route module.Route
	for _, rt := range f.m.Routes() {
		if rt.Method == http.MethodPost {
			route = rt
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/workspaces/p.w1/ops", strings.NewReader(`{"kind":"push"}`))
	req.SetPathValue("actor", "p.w1")
	w := httptest.NewRecorder()
	require.NoError(t, route.Handler(w, req, module.Request{Scope: domain.ModuleScope{App: "fixer", Session: f.ref.ID}}))
	assert.Equal(t, http.StatusAccepted, w.Code)
	assert.Len(t, f.posts.got, 1, "the route posts to the workspace, which refuses")

	// checked out to before the change, a clean branch is pushed as before
	co := call(t, f.gitFixture, "checkout", map[string]any{"ref": "HEAD~1"})
	require.Nil(t, co.Error, "%+v", co.Error)
	f.workspaceCommit(t, "ok.txt")
	r = call(t, f.gitFixture, "push", nil)
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.Equal(t, git(t, f.clone(t), "rev-parse", "HEAD"), git(t, f.remote, "rev-parse", "refs/heads/"+pushBranch))
}

// A changed and a deleted protected path are refused, each with its change,
// by the push and (with a whole-tree commit) by the commit.
func TestAPushChangingOrDeletingAProtectedPathIsRefused(t *testing.T) {
	f := newSeededPushFixture(t, map[string]string{".github/workflows/ci.yml": "on: push\n", ".npmrc": "registry=https://registry.npmjs.org/\n"})
	f.write(t, ".github/workflows/ci.yml", "on: [push, pull_request]\n")
	require.NoError(t, os.Remove(filepath.Join(f.clone(t), ".npmrc")))
	f.commit(t, "change ci, drop npmrc")
	r := call(t, f.gitFixture, "push", nil)
	require.NotNil(t, r.Error)
	refusedAtPush(t, f, r.Error.Code, r.Error.Details, map[string]string{".github/workflows/ci.yml": "changed", ".npmrc": "deleted"})
}

// A push with no protected path asks a person as before and pushes on the
// approval.
func TestAPushWithNoProtectedPathIsAskedAndSent(t *testing.T) {
	f := newSeededPushFixture(t, map[string]string{".github/workflows/ci.yml": "on: push\n"})
	head := f.workspaceCommit(t, "src/new.txt")
	hold, h, err := f.pushAs(t, "c1", `{}`, "")
	require.NoError(t, err)
	require.Equal(t, domain.HoldApproval, hold.Reason)
	assert.Empty(t, h.sends)
	hold, h, err = f.pushAs(t, "c1", `{}`, "ops")
	require.NoError(t, err)
	require.Equal(t, domain.HoldExternal, hold.Reason)
	require.Len(t, h.sends, 1)
	push := call(t, f.gitFixture, "push", nil)
	require.Nil(t, push.Error, "%+v", push.Error)
	assert.Equal(t, head, git(t, f.remote, "rev-parse", "refs/heads/"+pushBranch))
}

// The checkpoints. Each of the three ways a checkpoint is made (the
// workspace's checkpoint method, the final checkpoint of a close through a
// live engine, the final checkpoint through git with no live engine) leaves
// a protected file out of its commit, keeps the fact on the row (the names,
// the total, only_left_out), and a whole-tree commit after it is refused
// naming the file, while the branch the checkpoint made pushes without it.
func TestACheckpointLeavesAProtectedPathOutOnEveryPath(t *testing.T) {
	ctx := context.Background()
	for _, path := range []string{"method", "final, live engine", "final, no live engine"} {
		t.Run(path, func(t *testing.T) {
			f := newPushFixture(t)
			f.write(t, workflow, "on: push\n")
			before := git(t, f.clone(t), "rev-parse", "HEAD")
			var viaMethod *reply
			switch path {
			case "method":
				r := call(t, f.gitFixture, "checkpoint", map[string]any{"reason": "the end of a turn"})
				require.Nil(t, r.Error, "%+v", r.Error)
				viaMethod = &r
			case "final, live engine":
				f.write(t, "kept.txt", "kept\n")
				require.Nil(t, call(t, f.gitFixture, "status", nil).Error)
				require.True(t, f.m.Live("p.w1"))
				_, err := f.m.FinalCheckpoint(ctx, "p.w1", "the session closed")
				require.NoError(t, err)
			case "final, no live engine":
				f.write(t, "kept.txt", "kept\n")
				require.Nil(t, call(t, f.gitFixture, "status", nil).Error)
				f.m.Stop(ctx)
				m, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: f.store, Clock: f.clock, IDs: memory.NewIDGen("id2"), Config: f.set,
					Git: f.m.Git(), Roots: []string{f.roots}, Actors: f.acts})
				require.NoError(t, err)
				require.False(t, m.Live("p.w1"))
				_, err = m.FinalCheckpoint(ctx, "p.w1", "the session closed")
				require.NoError(t, err)
				require.False(t, m.Live("p.w1"), "git made it, not an engine")
				f.m = m
			}
			if viaMethod != nil {
				// the checkpoint method's reply says it: nothing but a protected path was changed
				assert.Contains(t, viaMethod.text(t), "protected or hidden path(s) were left out")
				assert.JSONEq(t, "true", string(viaMethod.Result["only_left_out"]))
				assert.JSONEq(t, "1", string(viaMethod.Result["left_out_total"]))
			} else {
				require.NotEqual(t, before, git(t, f.clone(t), "rev-parse", "HEAD"), "the checkpoint is on the branch")
				assert.True(t, strings.HasPrefix(git(t, f.clone(t), "log", "-1", "--format=%s"), coding.CheckpointPrefix))
				assert.Contains(t, git(t, f.clone(t), "show", "--name-only", "--format=", "HEAD"), "kept.txt")
			}
			assert.NotContains(t, git(t, f.clone(t), "show", "--name-only", "--format=", "HEAD"), workflow, "never committed")
			_, err := os.Stat(filepath.Join(f.clone(t), workflow))
			require.NoError(t, err, "it stays in the tree until a person removes it")

			// the fact is on the row
			w, err := f.store.Get(ctx, "p.w1")
			require.NoError(t, err)
			assert.Equal(t, coding.LeftOut{Names: []string{workflow + " (added)"}, Total: 1, Only: true}, w.LeftOut)

			// and said in the status
			st := call(t, f.gitFixture, "status", nil)
			require.Nil(t, st.Error, "%+v", st.Error)
			assert.JSONEq(t, `1`, string(st.Result["left_out_total"]))
			assert.Contains(t, st.text(t), "left out 1 protected or hidden path(s)")

			// a whole-tree commit is the engine's refusal naming it
			c := call(t, f.gitFixture, "commit", map[string]any{"message": "all of it"})
			require.NotNil(t, c.Error)
			assert.Equal(t, "auth.forbidden.protected_path", c.Error.Code)
			assert.Equal(t, map[string]string{workflow: "added"}, protectedOf(t, c.Error.Details))

			// the branch's checkpoint pushes without it
			push := call(t, f.gitFixture, "push", nil)
			require.Nil(t, push.Error, "%+v", push.Error)
			assert.NotContains(t, git(t, f.remote, "ls-tree", "-r", "--name-only", "refs/heads/"+pushBranch), workflow)
		})
	}
}

// A second checkpoint of a tree dirty only by what the first left out makes
// no commit (only_left_out), and the close says what was left out in its
// reply and fact.
func TestACloseSaysWhatItsCheckpointLeftOut(t *testing.T) {
	f := newPushFixture(t)
	f.write(t, workflow, "on: push\n")
	f.write(t, "kept.txt", "kept\n")
	first := call(t, f.gitFixture, "checkpoint", nil)
	require.Nil(t, first.Error, "%+v", first.Error)
	head := git(t, f.clone(t), "rev-parse", "HEAD")
	second := call(t, f.gitFixture, "checkpoint", nil)
	require.Nil(t, second.Error, "%+v", second.Error)
	assert.JSONEq(t, "true", string(second.Result["only_left_out"]))
	assert.Equal(t, head, git(t, f.clone(t), "rev-parse", "HEAD"), "no second checkpoint for left-out paths alone")

	closed := call(t, f.gitFixture, "close", map[string]any{"reason": "done"})
	require.Nil(t, closed.Error, "%+v", closed.Error)
	assert.JSONEq(t, `["`+workflow+` (added)"]`, string(closed.Result["left_out"]))
	assert.JSONEq(t, "1", string(closed.Result["left_out_total"]))
	assert.JSONEq(t, `["`+workflow+` (added)"]`, string(closed.Fact.Body["left_out"]), "recorded with coding.close")
	w, err := f.store.Get(context.Background(), "p.w1")
	require.NoError(t, err)
	assert.Equal(t, coding.StateClosed, w.State)
	assert.Equal(t, 1, w.LeftOut.Total, "the row keeps it after the close")
}

// The traced sequence under bubblewrap: in a clone with no .github, a
// command creates a workflow (the sandbox closes a protected path only if it
// exists when a command is prepared), exits 0; the whole-tree ws_commit is
// the engine's refusal naming it; a commit of another file by name
// succeeds; with a commit carrying the file made by plain git, ws_push is
// refused and the remote never has it. Linux CI runs it
// (ARBOR_REQUIRE_SANDBOX=bubblewrap there: a runner that cannot fails it); a
// runner that cannot run it shows a visible skip.
func TestAWorkflowACommandCreatedUnderBubblewrapIsNeverCommittedOrPushed(t *testing.T) {
	needs(t, sandbox.Bubblewrap, "the traced sequence runs a command under it")
	sf := newShellFixture(t, nil, hosts{})
	acts := &actors{agents: []domain.Agent{{ID: "p.w1", Name: "p-w1", ParentID: "p.a1", DefinitionURN: "fixer:workspace:1", Status: domain.AgentRunning}}}
	g, err := egress.New([]string{"127.0.0.0/8"}, nil)
	require.NoError(t, err)
	probes := sandbox.Detect(context.Background(), sandbox.DetectOptions{GOOS: runtime.GOOS, Temp: t.TempDir(), Helper: helperArgv(t)})
	m, err := coding.New(coding.Deps{Store: sf.store, Clock: sf.clock, IDs: sf.ids(), Config: sf.set, Git: sf.m.Git(), Roots: []string{sf.roots},
		Sandbox: sandbox.NewNode(probes, []string{sandbox.Seatbelt, sandbox.Bubblewrap, sandbox.None}, helperArgv(t)),
		Proxy:   proxy.New(proxy.Options{Guard: g, Resolver: hosts{}}), Runtime: shortTemp(t), PATH: "/usr/bin:/bin:/usr/sbin:/sbin", Actors: acts})
	require.NoError(t, err)
	sf.m = m
	openShell(t, sf, "p.w1", sandbox.Bubblewrap)
	w, err := sf.store.Get(context.Background(), "p.w1")
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(w.Clone, ".github"))
	require.True(t, os.IsNotExist(err), "the clone has no .github")

	r := sf.call(t, "p.w1", "shell", map[string]any{"command": `mkdir -p .github/workflows && printf 'on: push\njobs: {}\n' > ` + workflow})
	require.Nil(t, r.Error, "%+v", r.Error)
	require.Equal(t, 0, r.num(t, "exit"), r.str(t, "output"))

	wr := sf.call(t, "p.w1", "write", map[string]any{"path": "ok.txt", "content": "ok\n"})
	require.Nil(t, wr.Error, "%+v", wr.Error)
	c := sf.call(t, "p.w1", "commit", map[string]any{"message": "everything"})
	require.NotNil(t, c.Error, "the whole tree is not committed")
	assert.Equal(t, "auth.forbidden.protected_path", c.Error.Code)
	assert.Equal(t, map[string]string{workflow: "added"}, protectedOf(t, c.Error.Details))
	c = sf.call(t, "p.w1", "commit", map[string]any{"message": "the other file", "paths": []string{"ok.txt"}})
	require.Nil(t, c.Error, "%+v", c.Error)
	assert.NotContains(t, git(t, w.Clone, "show", "--name-only", "--format=", "HEAD"), workflow)

	// a commit carrying the file, made by plain git (as a person's hand
	// would): the push is the engine's refusal and the remote never has it
	git(t, w.Clone, "add", "-A")
	git(t, w.Clone, "commit", "-q", "-m", "a workflow")
	p := sf.call(t, "p.w1", "push", nil)
	require.NotNil(t, p.Error)
	assert.Equal(t, "auth.forbidden.protected_path", p.Error.Code)
	assert.Equal(t, map[string]string{workflow: "added"}, protectedOf(t, p.Error.Details))
	assert.Empty(t, git(t, sf.remote, "branch", "--list", w.Branch), "the remote never has the branch")
}

// A workspace's close removes its runtime directory on the engine's word: a
// Close that answers nil means nothing it reached still runs, so the
// directory (the engine's own subdirectories and Arbor's actor file) goes
// with the workspace, with no wait for the next start's sweep.
func TestACloseRemovesTheWorkspacesRuntimeDirectory(t *testing.T) {
	f := newPushFixture(t)
	require.Nil(t, call(t, f.gitFixture, "status", nil).Error)
	dir := filepath.Join(f.m.RuntimeRoot(), coding.RuntimeKey("p.w1"))
	_, err := os.Stat(dir)
	require.NoError(t, err, "a live workspace has its runtime directory")

	closed := call(t, f.gitFixture, "close", map[string]any{"reason": "done"})
	require.Nil(t, closed.Error, "%+v", closed.Error)
	_, err = os.Stat(dir)
	assert.True(t, os.IsNotExist(err), "the directory went with the close: %v", err)
}
