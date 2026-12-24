package coding_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/gitws"
	"github.com/loaapp/workspace/engine/sandbox"

	"github.com/loaapp/arbor/tooltest"
)

// settings is the app's configuration as the module reads it: its coding
// section s, and each actor's override of it by definition name (actors).
type settings struct {
	s      coding.Config
	actors map[string]coding.Config
}

func (s *settings) Configuration(context.Context, string) (domain.AppSettings, error) {
	raw, err := json.Marshal(s.s)
	if err != nil {
		return domain.AppSettings{}, err
	}
	out := domain.AppSettings{}.WithSection(coding.Name, raw)
	for name, c := range s.actors {
		raw, err := json.Marshal(c)
		if err != nil {
			return domain.AppSettings{}, err
		}
		if out.Actors == nil {
			out.Actors = map[string]domain.ActorTuning{}
		}
		out.Actors[name] = domain.ActorTuning{Sections: map[string]json.RawMessage{coding.Name: raw}}
	}
	return out, nil
}

func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return d
}

func gitBin(t *testing.T) string {
	t.Helper()
	return tooltest.Path(t, tooltest.Git)
}

// git runs the test's own git (setup and checks, outside the module).
func git(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	cmd := exec.Command(gitBin(t), args...)
	cmd.Dir = cwd
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + cwd, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// bareRemote is a bare repository whose main holds calc.go.
func bareRemote(t *testing.T) string {
	t.Helper()
	root := realDir(t)
	remote := filepath.Join(root, "app.git")
	git(t, root, "init", "--bare", "-b", "main", remote)
	seed := filepath.Join(root, "seed")
	git(t, root, "clone", remote, seed)
	require.NoError(t, os.WriteFile(filepath.Join(seed, "calc.go"), []byte("package calc\n\nfunc Add(a, b int) int { return a - b }\n"), 0o644))
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "-m", "seed")
	git(t, seed, "push", "origin", "HEAD:main")
	return remote
}

type gitFixture struct {
	*fixture
	set    *settings
	home   string
	remote string
	roots  string
	ref    module.SessionRef
}

func newGitFixture(t *testing.T) *gitFixture {
	t.Helper()
	home, roots := realDir(t), realDir(t)
	clock := memory.NewClock(storetest.T0)
	g, err := gitws.New(gitws.Options{Runner: gitws.Exec{Path: gitBin(t)}, Home: home, Clock: clock, CheckpointPrefix: coding.CheckpointPrefix, SavedRefs: coding.SavedRefs})
	require.NoError(t, err)
	remote := bareRemote(t)
	set := &settings{s: coding.Config{Repos: map[string]coding.Repo{"app": {URL: remote}}}}
	store := codingmem.New()
	m, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: store, Clock: clock, IDs: memory.NewIDGen("id"), Config: set, Git: g, Roots: []string{roots}})
	require.NoError(t, err)
	return &gitFixture{fixture: &fixture{store: store, clock: clock, m: m}, set: set, home: home, remote: remote, roots: roots,
		ref: module.SessionRef{ID: "p.11aa-0b5c9e2a", App: "fixer"}}
}

func TestOpenRefusals(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	_, err := f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{})
	assert.True(t, domain.HasCode(err, coding.CodeRepoRequired), "%v", err)
	_, err = f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "nope"})
	assert.True(t, domain.HasCode(err, coding.CodeRepoUnknown), "%v", err)
	assert.Contains(t, err.Error(), "app", "the error names the aliases there are")
	_, err = f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app", Local: true})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app", Branch: "main"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "never the branch it opens: %v", err)
	_, err = f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app", Ref: "no-such"})
	assert.True(t, domain.HasCode(err, gitws.CodeRefNotFound), "%v", err)
	ws, _ := f.store.List(ctx, f.ref.ID)
	assert.Empty(t, ws, "a refused open writes no row")
}

func TestALocalWorkspaceWorksBesideTheClone(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	local := filepath.Join(f.roots, "mine")
	git(t, f.roots, "clone", f.remote, local)
	f.set.s.Workspace = &coding.WorkspaceSection{Local: local}
	w, err := f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Local: true, Name: "here"})
	require.NoError(t, err)
	assert.Equal(t, local, w.Local)
	assert.Equal(t, local, w.Mirror)
	assert.Equal(t, f.remote, w.Remote)
	assert.Equal(t, "arbor/0b5c9e2a/here", w.Branch)
	assert.NotEqual(t, local, w.Clone, "a work tree of its own")
	assert.Equal(t, "main", git(t, local, "rev-parse", "--abbrev-ref", "HEAD"), "the person's checkout stays")
	assert.Contains(t, git(t, local, "branch", "--list", "arbor/*"), "arbor/0b5c9e2a/here", "the branch is in the person's clone")

	outside := filepath.Join(realDir(t), "elsewhere")
	git(t, filepath.Dir(outside), "clone", f.remote, outside)
	f.set.s.Workspace = &coding.WorkspaceSection{Local: outside}
	_, err = f.m.Open(ctx, f.ref, "p.a2", coding.OpenInput{Local: true})
	assert.True(t, domain.HasCode(err, coding.CodeLocalRefused), "outside the roots: %v", err)

	f.set.s.Workspace = &coding.WorkspaceSection{Local: f.roots + "-sibling"}
	require.NoError(t, os.MkdirAll(f.roots+"-sibling", 0o755))
	_, err = f.m.Open(ctx, f.ref, "p.a3", coding.OpenInput{Local: true})
	assert.True(t, domain.HasCode(err, coding.CodeLocalRefused), "a sibling sharing the root as a prefix is outside: %v", err)

	f.set.s.Workspace = nil
	_, err = f.m.Open(ctx, f.ref, "p.a4", coding.OpenInput{Local: true})
	assert.True(t, domain.HasCode(err, coding.CodeRepoRequired), "%v", err)
}

func TestSessionDeletedRemovesTheWorkTrees(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	w, err := f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app"})
	require.NoError(t, err)
	require.NoError(t, f.m.SessionDeleted(ctx, f.ref))
	_, err = os.Stat(w.Clone)
	assert.True(t, os.IsNotExist(err))
	require.NoError(t, f.m.SessionDeleted(ctx, f.ref), "a delete made again")
}

// A workspace keeps the checks of the agent that spawned it: that agent's own
// (actor.<name>.coding.check, by its definition's name) over the
// environment's, key by key; another agent's workspace keeps the
// environment's.
func TestAWorkspaceKeepsItsAgentsChecks(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	f.set.s.Check = map[string]string{"go": "gofmt -l", "py": "ruff"}
	f.set.actors = map[string]coding.Config{"coder": {Check: map[string]string{"go": "go vet"}}}
	acts := &actors{agents: []domain.Agent{
		{ID: "p.coder", DefinitionURN: "fixer:coder:1"}, {ID: "p.ws1", ParentID: "p.coder", DefinitionURN: "fixer:workspace:1"},
		{ID: "p.other", DefinitionURN: "fixer:other:1"}, {ID: "p.ws2", ParentID: "p.other", DefinitionURN: "fixer:workspace:1"},
	}}
	g, err := gitws.New(gitws.Options{Runner: gitws.Exec{Path: gitBin(t)}, Home: f.home, Clock: f.clock, CheckpointPrefix: coding.CheckpointPrefix, SavedRefs: coding.SavedRefs})
	require.NoError(t, err)
	m, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: f.store, Clock: f.clock, IDs: memory.NewIDGen("id"), Config: f.set, Git: g, Roots: []string{f.roots}, Actors: acts})
	require.NoError(t, err)

	mine, err := m.Open(ctx, f.ref, "p.ws1", coding.OpenInput{Repo: "app", Name: "mine"})
	require.NoError(t, err)
	theirs, err := m.Open(ctx, f.ref, "p.ws2", coding.OpenInput{Repo: "app", Name: "theirs"})
	require.NoError(t, err)
	var p1, p2 coding.Policy
	require.NoError(t, json.Unmarshal(mine.Policy, &p1))
	require.NoError(t, json.Unmarshal(theirs.Policy, &p2))
	assert.Equal(t, map[string]string{"go": "go vet", "py": "ruff"}, p1.Check, "the coder's go check over the environment's")
	assert.Equal(t, map[string]string{"go": "gofmt -l", "py": "ruff"}, p2.Check)
}

// The session's close commits a dirty tree as the final checkpoint.
func TestCloseMakesTheFinalCheckpoint(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	w, err := f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app", Name: "repo"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(w.Clone, "wip.txt"), []byte("half\n"), 0o644))
	require.NoError(t, f.m.SessionClosed(ctx, f.ref))
	got, err := f.store.Get(ctx, "p.a1")
	require.NoError(t, err)
	assert.Equal(t, coding.StateClosed, got.State)
	assert.NotEqual(t, w.Head, got.Head, "the checkpoint is the head")
	assert.Equal(t, "arbor: checkpoint (the session closed)", git(t, w.Clone, "log", "-1", "--format=%s"))
	assert.Equal(t, "Arbor session 0b5c9e2a (fixer)", git(t, w.Clone, "log", "-1", "--format=%an"))
	_, err = os.Stat(w.Clone)
	require.NoError(t, err, "the clone is kept for coding.keep")

	require.NoError(t, f.m.SessionClosed(ctx, f.ref), "a close made again")
	_, err = f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app"})
	assert.True(t, domain.HasCode(err, engine.CodeClosed), "%v", err)
}

// A fork's workspace re-opens at the head its actor's state recorded, on a
// branch of the fork's session: the copy starts where the original stood.
func TestAForkReopensAtTheRecordedHead(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	w, err := f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app", Name: "repo"})
	require.NoError(t, err)
	g, err := gitws.New(gitws.Options{Runner: gitws.Exec{Path: gitBin(t)}, Home: f.home, Clock: f.clock, CheckpointPrefix: coding.CheckpointPrefix, SavedRefs: coding.SavedRefs, Hidden: gitws.HidesNothing})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(w.Clone, "a.txt"), []byte("a\n"), 0o644))
	first, _, err := g.Commit(ctx, w.Clone, coding.IdentityOf(f.ref), "a", nil)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(w.Clone, "b.txt"), []byte("b\n"), 0o644))
	_, _, err = g.Commit(ctx, w.Clone, coding.IdentityOf(f.ref), "b", nil)
	require.NoError(t, err)
	require.NoError(t, f.store.SetHead(ctx, "p.a1", first))

	fork := module.SessionRef{ID: "p.22-77ffee00", App: "fixer"}
	require.NoError(t, f.m.SessionForkedAs(ctx, f.ref, fork, 9, time.Time{}, map[string]string{"p.a1": "p.b1"}))
	fw, err := f.m.Ready(ctx, "p.b1", first)
	require.NoError(t, err)
	assert.Equal(t, coding.StateOpen, fw.State)
	assert.Equal(t, "arbor/77ffee00/repo", fw.Branch)
	assert.Equal(t, first, fw.Head)
	assert.NotEqual(t, w.Clone, fw.Clone)
	_, err = os.Stat(filepath.Join(fw.Clone, "a.txt"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(fw.Clone, "b.txt"))
	assert.True(t, os.IsNotExist(err), "nothing the origin did after")

	again, err := f.m.Ready(ctx, "p.b1", first)
	require.NoError(t, err)
	assert.Equal(t, fw, again)
}

// The node service prunes on its timer, never on the wall clock.
func TestRunPrunesOnItsTimer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newGitFixture(t)
	tick := make(chan time.Time)
	g, err := gitws.New(gitws.Options{Runner: gitws.Exec{Path: gitBin(t)}, Home: f.home, Clock: f.clock, CheckpointPrefix: coding.CheckpointPrefix, SavedRefs: coding.SavedRefs})
	require.NoError(t, err)
	// the prune's timer is the test's; the watcher's (Run runs it too) never fires
	m, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: f.store, Clock: f.clock, IDs: memory.NewIDGen("id"), Config: f.set, Git: g,
		After: func(d time.Duration) <-chan time.Time {
			if d == coding.DefaultPruneEvery {
				return tick
			}
			return nil
		}})
	require.NoError(t, err)
	w, err := m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app"})
	require.NoError(t, err)
	_, err = m.Close(ctx, "p.a1", "done")
	require.NoError(t, err)
	f.clock.Advance(8 * 24 * time.Hour)
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	tick <- storetest.T0 // the pass runs
	tick <- storetest.T0 // and returned to wait again
	got, err := f.store.Get(ctx, "p.a1")
	require.NoError(t, err)
	assert.Equal(t, coding.StatePruned, got.State)
	_, err = os.Stat(w.Clone)
	assert.True(t, os.IsNotExist(err))
	cancel()
	<-done
}

// A workspace's policy is the environment's settings as they stood at its
// open: every setting the engine acts on reaches the policy on the row, in
// the engine's own plain types. The engine's tests set the policy
// directly; this is the one place the mapping from coding.* is held.
func TestTheEnvironmentsSettingsBecomeTheWorkspacesPolicy(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	f.set.s = coding.Config{
		Repos:      map[string]coding.Repo{"app": {URL: f.remote, Ref: "main", Auth: "secret:gh", Push: coding.PushNone}},
		Paths:      &coding.Paths{DenyRead: []string{"secrets/**"}},
		Check:      map[string]string{"go": "gofmt -l"},
		Checkpoint: coding.CheckpointTurn,
		Keep:       domain.Duration(36 * time.Hour),
		Sandbox:    coding.SandboxSeatbelt, // not none: a repository's auth is refused with it
		Env:        map[string]string{"CI_TOKEN": "secret:ci", "MODE": "test"},
		Network:    &coding.Network{Allow: []string{"proxy.golang.org"}},
		Shell:      &coding.Shell{Timeout: domain.Duration(7 * time.Second), MaxTimeout: domain.Duration(9 * time.Second), OutputChars: 200, OnTimeout: "kill"},
		Approve:    []string{"make deploy*"},
		Browser:    "on",
	}
	secrets := func(context.Context, domain.SecretContext, string) (string, error) { return "tok", nil }
	m, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots}, Secrets: secrets,
		Sandbox: sandbox.NewNode(nil, []string{sandbox.Seatbelt, sandbox.Bubblewrap}, nil)}) // a node that allows none holds no credential
	require.NoError(t, err)
	_, err = m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app", Name: "repo"})
	require.NoError(t, err)
	row, err := f.store.Get(ctx, "p.a1")
	require.NoError(t, err)
	assert.Equal(t, coding.Policy{
		Repo:       coding.Repo{URL: f.remote, Ref: "main", Auth: "secret:gh", Push: coding.PushNone},
		DenyRead:   []string{"secrets/**"},
		Check:      map[string]string{"go": "gofmt -l"},
		Checkpoint: "turn",
		Keep:       engine.Duration(36 * time.Hour),
		Sandbox:    "seatbelt",
		Env:        map[string]string{"CI_TOKEN": "secret:ci", "MODE": "test"},
		Allow:      []string{"proxy.golang.org"},
		Shell:      &engine.Shell{Timeout: engine.Duration(7 * time.Second), MaxTimeout: engine.Duration(9 * time.Second), OutputChars: 200, OnTimeout: "kill"},
		Approve:    []string{"make deploy*"},
		Browser:    "on",
	}, coding.PolicyOf(row))
}

// A workspace is bound to its node: one in a fleet refuses it.
func TestALocalWorkspaceRefusesAFleet(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	others := 1
	m, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots},
		Fleet: func(context.Context) (int, error) { return others, nil }})
	require.NoError(t, err)
	_, err = m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app", Name: "repo"})
	assert.True(t, domain.HasCode(err, coding.CodeFleet), "%v", err)
	assert.Contains(t, err.Error(), "shares its fleet")
	others = 0
	_, err = m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app", Name: "repo"})
	require.NoError(t, err, "alone, the node keeps its local workspaces")
}
