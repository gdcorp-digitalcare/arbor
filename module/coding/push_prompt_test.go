package coding_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/engine/gitws"
)

const pushBranch = "arbor/0b5c9e2a/repo"

// pushFixture is a git fixture whose agent p.a1 has the workspace p.w1
// (named repo) as its child, so that its ws_push asks as an agent's would.
type pushFixture struct {
	*gitFixture
	acts  *actors
	posts *posts
}

func newPushFixture(t *testing.T) *pushFixture {
	t.Helper()
	return newSeededPushFixture(t, nil)
}

// newSeededPushFixture is newPushFixture whose remote's main also holds
// files (path: content) before the workspace opens.
func newSeededPushFixture(t *testing.T, files map[string]string) *pushFixture {
	t.Helper()
	return newLoggedPushFixture(t, files, nil)
}

// newLoggedPushFixture is newSeededPushFixture whose module logs to logger
// (nil discards).
func newLoggedPushFixture(t *testing.T, files map[string]string, logger *slog.Logger) *pushFixture {
	t.Helper()
	return newConfiguredPushFixture(t, files, logger, nil)
}

// newConfiguredPushFixture is newLoggedPushFixture whose settings configure
// changes before the workspace opens (nil: as they are).
func newConfiguredPushFixture(t *testing.T, files map[string]string, logger *slog.Logger, configure func(*coding.Config)) *pushFixture {
	t.Helper()
	home, roots := realDir(t), realDir(t)
	clock := memory.NewClock(storetest.T0)
	g, err := gitws.New(gitws.Options{Runner: gitws.Exec{Path: gitBin(t)}, Home: home, Clock: clock, CheckpointPrefix: coding.CheckpointPrefix, SavedRefs: coding.SavedRefs})
	require.NoError(t, err)
	remote := bareRemote(t)
	// a second file on the remote's main, for a commit to delete
	seed := filepath.Join(realDir(t), "more")
	git(t, filepath.Dir(seed), "clone", remote, seed)
	require.NoError(t, os.WriteFile(filepath.Join(seed, "old.txt"), []byte("old\n"), 0o644))
	for p, content := range files {
		abs := filepath.Join(seed, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
		require.NoError(t, os.WriteFile(abs, []byte(content), 0o644))
	}
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "-m", "old")
	git(t, seed, "push", "origin", "HEAD:main")
	set := &settings{s: coding.Config{Repos: map[string]coding.Repo{"app": {URL: remote}}}}
	if configure != nil {
		configure(&set.s)
	}
	store := codingmem.New()
	acts := &actors{agents: []domain.Agent{{ID: "p.w1", Name: "repo", ParentID: "p.a1", DefinitionURN: "fixer:workspace:1", Status: domain.AgentRunning}}}
	p := &posts{}
	m, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: store, Clock: clock, IDs: memory.NewIDGen("id"), Config: set, Git: g, Roots: []string{roots}, Actors: acts, Post: p, Logger: logger})
	require.NoError(t, err)
	f := &pushFixture{gitFixture: &gitFixture{fixture: &fixture{store: store, clock: clock, m: m}, set: set, home: home, remote: remote, roots: roots,
		ref: module.SessionRef{ID: "p.11aa-0b5c9e2a", App: "fixer"}}, acts: acts, posts: p}
	open := call(t, f.gitFixture, "open", map[string]any{"repo": "app", "name": "repo"})
	require.Nil(t, open.Error)
	require.Equal(t, pushBranch, open.State.Branch)
	return f
}

// clone is the work tree of p.w1.
func (f *pushFixture) clone(t *testing.T) string {
	t.Helper()
	w, err := f.store.Get(context.Background(), "p.w1")
	require.NoError(t, err)
	return w.Clone
}

// commit commits the work tree as it is with the test's own git: a
// protected path is made this way, since the file tools refuse it.
func (f *pushFixture) commit(t *testing.T, message string) {
	t.Helper()
	git(t, f.clone(t), "add", "-A")
	git(t, f.clone(t), "commit", "-q", "-m", message)
}

func (f *pushFixture) write(t *testing.T, path, content string) {
	t.Helper()
	abs := filepath.Join(f.clone(t), filepath.FromSlash(path))
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
	require.NoError(t, os.WriteFile(abs, []byte(content), 0o644))
}

// push calls ws_push as the agent p.a1, approved by approvedBy ("": not).
func (f *pushFixture) push(t *testing.T, args, approvedBy string) (*domain.Hold, *sendingCall) {
	t.Helper()
	hold, h, err := f.pushAs(t, "c", args, approvedBy)
	require.NoError(t, err)
	return hold, h
}

// pushAs is push as the call callID, answering its error when it is no
// hold.
func (f *pushFixture) pushAs(t *testing.T, callID, args, approvedBy string) (*domain.Hold, *sendingCall, error) {
	t.Helper()
	agent := module.ActorScope{Session: f.ref, Actor: "p.a1", Definition: "fixer", Kind: domain.DefinitionAgent, Modules: listsWorkspace}
	h := &sendingCall{ToolCallRecorder: domain.NewToolCallRecorder(callID)}
	if approvedBy != "" {
		h.Approval = &domain.CallApproval{By: approvedBy}
	}
	_, err := toolByName(t, f.m.For(agent, nil).Tools(), "ws_push").Call(context.Background(),
		module.CallInfo{CallID: callID, Session: f.ref, Actor: "p.a1", Handle: h}, json.RawMessage(args))
	if hold, ok := domain.AsHold(err); ok {
		return hold, h, nil
	}
	return nil, h, err
}

// The prompt names the branch, the repository, the commits and each path
// under its kind, and the approval's reach.
func TestAPushPromptSaysWhatThePushCarries(t *testing.T) {
	f := newPushFixture(t)
	w0Base := git(t, f.clone(t), "rev-parse", "HEAD")
	f.write(t, "new.txt", "new\n")
	f.write(t, "calc.go", "package calc\n\nfunc Add(a, b int) int { return a + b }\n")
	f.commit(t, "add and change")
	require.NoError(t, os.Remove(filepath.Join(f.clone(t), "old.txt")))
	f.commit(t, "delete")

	hold, h := f.push(t, `{}`, "")
	require.Equal(t, domain.HoldApproval, hold.Reason)
	assert.Empty(t, h.sends)
	p := hold.Prompt
	tip := git(t, f.clone(t), "rev-parse", "HEAD")
	assert.True(t, strings.HasPrefix(p, "push branch "+pushBranch+" at "+tip[:12]+" of workspace repo to repository app ("+f.remote+")\n"), p)
	assert.Contains(t, p, "\nit sends 2 commits: the remote has no such branch; the nearest commit it has is "+w0Base[:12]+"\n")
	assert.Contains(t, p, "\nadded, 1 path:\n  new.txt\n")
	assert.Contains(t, p, "\nchanged, 1 path:\n  calc.go\n")
	assert.Contains(t, p, "\ndeleted, 1 path:\n  old.txt\n")
	assert.True(t, strings.HasSuffix(p, "\nthis approves further pushes of this branch for the session: they are not asked about or shown again"), p)
}

// The prompt lists each kind of path bounded, the engine's plan counting
// the rest whole.
func TestAPushPromptBoundsThePathsItLists(t *testing.T) {
	f := newPushFixture(t)
	for i := 0; i < 200; i++ {
		f.write(t, fmt.Sprintf("gen/f%03d.txt", i), "x\n")
	}
	f.commit(t, "many")

	prompt, _, err := f.m.PushPrompt(context.Background(), f.acts.agents[0])
	require.NoError(t, err)
	lines := strings.Split(prompt, "\n")
	require.Greater(t, len(lines), 4, prompt)
	assert.Contains(t, lines[1], "it sends 1 commit: the remote has no such branch; the nearest commit it has is ")
	assert.Equal(t, "added, 200 paths:", lines[2])
	listed := 0
	for _, l := range lines[3:] {
		if !strings.HasPrefix(l, "  gen/") {
			break
		}
		listed++
	}
	assert.Equal(t, coding.PushListed, listed)
	assert.Equal(t, "  and 180 more added", lines[3+listed])
}

// A push the engine would refuse for a protected path is that refusal at
// the ask, naming the path: no prompt, nobody asked.
func TestAPushPromptOfAProtectedPathIsTheEnginesRefusal(t *testing.T) {
	f := newPushFixture(t)
	f.write(t, ".github/workflows/x.yml", "on: push\n")
	f.write(t, "arbor.yaml", "name: x\n")
	f.commit(t, "protected")

	prompt, head, err := f.m.PushPrompt(context.Background(), f.acts.agents[0])
	require.Error(t, err)
	assert.Empty(t, prompt)
	assert.Empty(t, head)
	assert.True(t, domain.HasCode(err, "auth.forbidden.protected_path"), "%v", err)
}

// The approval is remembered for the workspace, whose push always sends
// its own one branch (engine.Config.Branch): a second push of it does not
// ask, nor one after the tree was switched to another branch, since the
// push still sends the workspace's branch and never the one checked out;
// the session's other workspace asks for itself.
func TestARememberedPushApprovalIsThisWorkspacesBranch(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	f.write(t, "new.txt", "new\n")
	f.commit(t, "one")

	hold, _ := f.push(t, `{}`, "")
	require.Equal(t, domain.HoldApproval, hold.Reason)
	hold, h := f.push(t, `{}`, "ops")
	require.Equal(t, domain.HoldExternal, hold.Reason)
	require.Len(t, h.sends, 1)
	hold, _ = f.push(t, `{}`, "")
	assert.Equal(t, domain.HoldExternal, hold.Reason, "remembered for the session")

	tip := git(t, f.clone(t), "rev-parse", "HEAD")

	// ws_checkout resets the workspace's own branch (gitws.Checkout); a
	// switch to another branch by hand changes nothing the push sends
	git(t, f.clone(t), "checkout", "-q", "-b", "elsewhere")
	f.write(t, "elsewhere.txt", "x\n")
	f.commit(t, "elsewhere")
	hold, _ = f.push(t, `{}`, "")
	assert.Equal(t, domain.HoldExternal, hold.Reason, "the push still sends the branch approved")
	push := call(t, f.gitFixture, "push", nil)
	require.Nil(t, push.Error, "%+v", push.Error)
	assert.JSONEq(t, `"`+pushBranch+`"`, string(push.Fact.Body["branch"]), "the push sends the workspace's own branch")
	assert.Equal(t, tip, git(t, f.remote, "rev-parse", "refs/heads/"+pushBranch))
	assert.Empty(t, git(t, f.remote, "branch", "--list", "elsewhere"), "never the branch checked out")
	assert.Equal(t, tip, git(t, f.clone(t), "rev-parse", "refs/remotes/origin/"+pushBranch),
		"the push leaves the remote's branch where the next prompt compares from")
	// the engine moves the workspace's own branch only, so the tree is put back on it first
	git(t, f.clone(t), "checkout", "-q", pushBranch)
	co := call(t, f.gitFixture, "checkout", map[string]any{"ref": w.Base})
	require.Nil(t, co.Error)
	hold, _ = f.push(t, `{}`, "")
	assert.Equal(t, domain.HoldExternal, hold.Reason)

	_, err = f.m.Open(ctx, f.ref, "p.w2", coding.OpenInput{Repo: "app", Name: "other"})
	require.NoError(t, err)
	f.acts.agents = append(f.acts.agents, domain.Agent{ID: "p.w2", Name: "other", ParentID: "p.a1", DefinitionURN: "fixer:workspace:1", Status: domain.AgentRunning})
	hold, _ = f.push(t, `{"workspace":"other"}`, "")
	assert.Equal(t, domain.HoldApproval, hold.Reason, "another workspace asks for its own branch")
	assert.Regexp(t, `^push branch arbor/0b5c9e2a/other at [0-9a-f]{12} of workspace other `, hold.Prompt)
}

// A tree whose head is off the branch (detached by hand) still describes
// the branch: its head and its paths.
func TestAPushPromptOffTheBranchDescribesTheBranch(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	f.write(t, "new.txt", "new\n")
	f.commit(t, "one")
	tip := git(t, f.clone(t), "rev-parse", "HEAD")
	git(t, f.clone(t), "checkout", "-q", "--detach", w.Base)

	hold, _ := f.push(t, `{}`, "")
	assert.Contains(t, hold.Prompt, " at "+tip[:12]+" of workspace repo")
	assert.Contains(t, hold.Prompt, "\nadded, 1 path:\n  new.txt\n")
}

// When the engine cannot plan the push (the tree gone), the ask is its
// refusal, never a prompt: nobody is asked about a push that cannot be
// described, and the push is never sent unjudged.
func TestAPushThatCannotBePlannedIsRefusedBeforeAPersonIsAsked(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	require.NoError(t, os.RemoveAll(f.clone(t)))

	prompt, _, err := f.m.PushPrompt(ctx, f.acts.agents[0])
	require.Error(t, err)
	assert.Empty(t, prompt)
	_, h, err := f.pushAs(t, "c1", `{}`, "")
	require.Error(t, err)
	_, held := domain.AsHold(err)
	assert.False(t, held, "nobody is asked about a push that cannot be planned")
	assert.Empty(t, h.sends)

	// a workspace with no row names no branch; its push answers the row's
	// own refusal
	m, _ := newToolFixture(t, child("s1.w1", "repo", domain.AgentRunning))
	_, _, err = m.PushPrompt(ctx, child("s1.w1", "repo", domain.AgentRunning))
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceNotFound), "%v", err)
	h, err = shellCall(t, m, "ws_push", `{}`, "")
	_, held = domain.AsHold(err)
	assert.False(t, held)
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceNotFound), "%v", err)
	assert.Empty(t, h.sends)
}

// Once the branch was pushed, the prompt compares with the remote's branch
// as the push left it: only the commits since then are sent.
func TestAPushPromptComparesWithTheRemotesBranch(t *testing.T) {
	f := newPushFixture(t)
	f.write(t, "new.txt", "new\n")
	f.commit(t, "one")
	push := call(t, f.gitFixture, "push", nil)
	require.Nil(t, push.Error, "%+v", push.Error)
	f.write(t, "later.txt", "later\n")
	f.commit(t, "two")

	hold, _ := f.push(t, `{}`, "")
	assert.Contains(t, hold.Prompt, "it sends 1 commit since the remote's branch ("+git(t, f.remote, "rev-parse", "refs/heads/"+pushBranch)[:12]+")")
	assert.Contains(t, hold.Prompt, "\nadded, 1 path:\n  later.txt\n")
	assert.NotContains(t, hold.Prompt, "new.txt")
}

// A branch with a merge is counted as the engine counts it (rev-list
// --count, a merge's sides included), and every path the merge brought is
// named.
func TestAPushPromptOnAMergeCountsAsTheEngineDoes(t *testing.T) {
	f := newPushFixture(t)
	clone := f.clone(t)
	git(t, clone, "checkout", "-q", "-b", "side")
	f.write(t, "side.txt", "side\n")
	f.commit(t, "side")
	git(t, clone, "checkout", "-q", pushBranch)
	f.write(t, "mine.txt", "mine\n")
	f.commit(t, "mine")
	git(t, clone, "merge", "-q", "--no-ff", "-m", "merge side", "side")

	hold, _ := f.push(t, `{}`, "")
	lines := strings.Split(hold.Prompt, "\n")
	require.Greater(t, len(lines), 3, hold.Prompt)
	assert.Equal(t, "it sends 3 commits: the remote has no such branch; the nearest commit it has is "+git(t, clone, "rev-parse", "HEAD~1~1")[:12], lines[1])
	assert.Contains(t, hold.Prompt, "\nadded, 2 paths:\n  mine.txt\n  side.txt\n")
}

// workspaceCommit is the workspace's own commit of a new file, as the
// agent's ws_commit in the same response performs it.
func (f *pushFixture) workspaceCommit(t *testing.T, path string) string {
	t.Helper()
	w := call(t, f.gitFixture, "write", map[string]any{"path": path, "content": path + "\n"})
	require.Nil(t, w.Error, "%+v", w.Error)
	c := call(t, f.gitFixture, "commit", map[string]any{"message": "add " + path})
	require.Nil(t, c.Error, "%+v", c.Error)
	return c.State.Head
}

// A commit between the ask and the answer: the approved push is not sent
// nor remembered, its refusal names both heads; the agent's next ws_push
// asks again with the new contents, and that approval pushes exactly the
// head it showed and is remembered.
func TestAPushWhoseBranchMovedBeforeTheAnswerIsAskedAgain(t *testing.T) {
	f := newPushFixture(t)
	first := f.workspaceCommit(t, "one.txt")
	remoteBefore := git(t, f.remote, "branch", "--list", pushBranch)

	hold, _, err := f.pushAs(t, "c1", `{}`, "")
	require.NoError(t, err)
	require.Equal(t, domain.HoldApproval, hold.Reason)
	assert.Contains(t, hold.Prompt, " at "+first[:12]+" ")
	second := f.workspaceCommit(t, "two.txt")

	_, h, err := f.pushAs(t, "c1", `{}`, "ops")
	require.Error(t, err)
	de := domain.As(err)
	require.NotNil(t, de, "%v", err)
	assert.Equal(t, coding.CodePushMoved, de.Code)
	assert.False(t, de.Retryable)
	assert.Contains(t, de.Reason, "from "+first[:12]+" to "+second[:12])
	assert.Contains(t, de.Reason, "call ws_push again")
	assert.Empty(t, h.sends, "the push is not sent")
	assert.Equal(t, remoteBefore, git(t, f.remote, "branch", "--list", pushBranch), "the remote's branch is unchanged")
	_, remembered, err := f.store.Approval(context.Background(), f.ref.ID, "push:p.w1")
	require.NoError(t, err)
	assert.False(t, remembered, "an approval of a head never pushed is not remembered")

	hold, _, err = f.pushAs(t, "c2", `{}`, "")
	require.NoError(t, err)
	require.Equal(t, domain.HoldApproval, hold.Reason, "a new call is a new ask")
	assert.Contains(t, hold.Prompt, " at "+second[:12]+" ")
	assert.Contains(t, hold.Prompt, "\nadded, 2 paths:\n  one.txt\n  two.txt\n")
	hold, h, err = f.pushAs(t, "c2", `{}`, "ops")
	require.NoError(t, err)
	require.Equal(t, domain.HoldExternal, hold.Reason)
	require.Len(t, h.sends, 1)
	push := call(t, f.gitFixture, "push", nil)
	require.Nil(t, push.Error, "%+v", push.Error)
	assert.Equal(t, second, git(t, f.remote, "rev-parse", "refs/heads/"+pushBranch), "pushed at exactly the head shown")

	// remembered now: a later head is sent without a person
	f.workspaceCommit(t, "three.txt")
	hold, h, err = f.pushAs(t, "c3", `{}`, "")
	require.NoError(t, err)
	assert.Equal(t, domain.HoldExternal, hold.Reason)
	assert.Len(t, h.sends, 1)
}

// A head unchanged between the ask and the answer is pushed on approval.
func TestAPushWhoseBranchStayedIsSentOnApproval(t *testing.T) {
	f := newPushFixture(t)
	f.workspaceCommit(t, "one.txt")
	hold, _, err := f.pushAs(t, "c1", `{}`, "")
	require.NoError(t, err)
	require.Equal(t, domain.HoldApproval, hold.Reason)
	hold, h, err := f.pushAs(t, "c1", `{}`, "ops")
	require.NoError(t, err)
	assert.Equal(t, domain.HoldExternal, hold.Reason)
	assert.Len(t, h.sends, 1)
	_, remembered, err := f.store.Approval(context.Background(), f.ref.ID, "push:p.w1")
	require.NoError(t, err)
	assert.True(t, remembered)
}
