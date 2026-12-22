package coding_test

import (
	"context"
	"log/slog"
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
	"github.com/loaapp/workspace/engine/gitws"
)

const (
	sweptTreesMsg  = "coding: swept work trees no workspace's row names"
	skippedTreeMsg = "coding: a work tree was skipped by the sweep"
)

// treeFixture is a module over a coding home with a repository alias, its
// logs read, its start driven as runtimeFixture's is.
type treeFixture struct {
	m       *coding.Module
	store   coding.Store
	clock   *memory.Clock
	home    string
	logs    *logLines
	ref     module.SessionRef
	waiting chan struct{}
}

func newTreeFixture(t *testing.T, wrap func(coding.Store) coding.Store) *treeFixture {
	t.Helper()
	home := realDir(t)
	clock := memory.NewClock(storetest.T0)
	g, err := gitws.New(gitws.Options{Runner: gitws.Exec{Path: gitBin(t)}, Home: home, Clock: clock, CheckpointPrefix: coding.CheckpointPrefix, SavedRefs: coding.SavedRefs})
	require.NoError(t, err)
	var store coding.Store = codingmem.New()
	if wrap != nil {
		store = wrap(store)
	}
	logs := &logLines{}
	never, waiting := make(chan time.Time), make(chan struct{}, 1)
	after := func(time.Duration) <-chan time.Time {
		select {
		case waiting <- struct{}{}:
		default:
		}
		return never
	}
	set := &settings{s: coding.Config{Repos: map[string]coding.Repo{"app": {URL: bareRemote(t)}}}}
	m, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: store, Clock: clock, IDs: memory.NewIDGen("id"), Config: set, Git: g,
		After: after, Logger: slog.New(slog.NewJSONHandler(logs, nil))})
	require.NoError(t, err)
	t.Cleanup(m.Release)
	return &treeFixture{m: m, store: store, clock: clock, home: home, logs: logs, waiting: waiting,
		ref: module.SessionRef{ID: "p.11aa-0b5c9e2a", App: "fixer"}}
}

// start runs the module's start (the sweeps among it) and stops it.
func (f *treeFixture) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.m.Run(ctx) }()
	select {
	case <-f.waiting:
	case <-time.After(10 * time.Second):
		t.Fatal("the module's start did not finish")
	}
	cancel()
	<-done
	select {
	case <-f.waiting:
	default:
	}
}

// open opens a workspace of the fixture's session for actor, named name.
func (f *treeFixture) open(t *testing.T, actor, name string) coding.Workspace {
	t.Helper()
	w, err := f.m.Open(context.Background(), f.ref, actor, coding.OpenInput{Repo: "app", Name: name})
	require.NoError(t, err)
	return w
}

func (f *treeFixture) past() time.Time { return f.clock.Now().Add(-coding.RuntimeMargin - time.Minute) }

// keyOf is a tree's key in the sweep's lines: <app>/<its directory>.
func (f *treeFixture) keyOf(t *testing.T, tree string) string {
	t.Helper()
	rel, err := filepath.Rel(filepath.Join(f.home, "clones"), tree)
	require.NoError(t, err)
	return rel
}

func (f *treeFixture) whys(t *testing.T) map[any]any {
	t.Helper()
	out := map[any]any{}
	for _, l := range f.logs.matching(t, skippedTreeMsg) {
		out[l["key"]] = l["why"]
	}
	return out
}

// An opened workspace's tree has its actor file beside it, holding the
// actor's id, and never inside it.
func TestATreesActorFileIsBesideIt(t *testing.T) {
	f := newTreeFixture(t, nil)
	w := f.open(t, "p.a1", "repo")
	raw, err := os.ReadFile(w.Clone + coding.TreeActorSuffix)
	require.NoError(t, err)
	assert.Equal(t, "p.a1", string(raw))
	fi, err := os.Lstat(w.Clone + coding.TreeActorSuffix)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	_, err = os.Lstat(filepath.Join(w.Clone, coding.ActorFile))
	assert.True(t, os.IsNotExist(err), "nothing of Arbor's in the person's tree")

	require.NoError(t, f.m.SessionDeleted(context.Background(), f.ref))
	assert.True(t, isGone(t, w.Clone))
	assert.True(t, isGone(t, w.Clone+coding.TreeActorSuffix), "the actor file goes with its tree")
}

// A tree whose actor file names an actor with no row, old: removed at the
// start (a node died between placing it and recording its row), by git as
// a work tree of its mirror (the mirror lists it no more), with its actor
// file and its engine's state; and so is a purged actor's tree whose file
// outlived the purge. One line names both.
func TestTheTreeSweepRemovesATreeNoRowNames(t *testing.T) {
	ctx := context.Background()
	f := newTreeFixture(t, nil)
	require.NoError(t, f.m.Hold(ctx))
	w := f.open(t, "p.a1", "repo")
	require.NoError(t, f.store.Delete(ctx, "p.a1"))
	purged := f.open(t, "p.a2", "gone")
	require.NoError(t, f.store.Close(ctx, "p.a2", storetest.T0))
	require.NoError(t, f.store.Prune(ctx, "p.a2"))
	age(t, w.Clone, f.past())
	age(t, purged.Clone, f.past())

	f.start(t)
	assert.True(t, isGone(t, w.Clone), "the orphan tree is removed")
	assert.True(t, isGone(t, w.Clone+coding.TreeActorSuffix), "and its actor file")
	assert.True(t, isGone(t, w.StateDir), "and its engine's state")
	assert.True(t, isGone(t, purged.Clone), "a pruned row keeps no tree")
	assert.NotContains(t, git(t, w.Mirror, "worktree", "list"), w.Clone, "git removed it from the mirror's list")
	lines := f.logs.matching(t, sweptTreesMsg)
	require.Len(t, lines, 1)
	assert.Equal(t, float64(2), lines[0]["count"])
	assert.ElementsMatch(t, []any{f.keyOf(t, w.Clone), f.keyOf(t, purged.Clone)}, lines[0]["keys"])
}

// A tree with no actor file is kept, however old and idle, when it is a
// worktree the home's mirror registered, and said so by its path: a tree
// placed before the actor file existed (an open workspace's). So is a tree
// whose actor file is empty or cannot be read. (What a detached process
// recreated is no registered worktree and is swept: the next tests.) A rule
// that removes work fails toward keeping it.
func TestTheTreeSweepKeepsATreeWithNoActorFile(t *testing.T) {
	ctx := context.Background()
	f := newTreeFixture(t, nil)
	require.NoError(t, f.m.Hold(ctx))
	// an open workspace whose tree predates the actor file
	before := f.open(t, "p.before", "before")
	require.NoError(t, os.Remove(before.Clone+coding.TreeActorSuffix))
	empty := filepath.Join(f.home, "clones", "fixer", "0b5c9e2a-empty-0022ccdd")
	require.NoError(t, os.MkdirAll(empty, 0o755))
	require.NoError(t, os.WriteFile(empty+coding.TreeActorSuffix, nil, 0o600))
	unreadable := filepath.Join(f.home, "clones", "fixer", "0b5c9e2a-unread-0033eeff")
	require.NoError(t, os.MkdirAll(unreadable, 0o755))
	require.NoError(t, os.WriteFile(unreadable+coding.TreeActorSuffix, []byte("p.x"), 0o000))
	for _, dir := range []string{before.Clone, empty, unreadable} {
		age(t, dir, f.past())
	}

	f.start(t)
	for _, dir := range []string{before.Clone, empty, unreadable} {
		assert.False(t, isGone(t, dir), "%s is kept", dir)
	}
	assert.Empty(t, f.logs.matching(t, sweptTreesMsg))
	whys := map[any]any{}
	for _, l := range f.logs.matching(t, skippedTreeMsg) {
		whys[l["path"]] = l["why"]
	}
	assert.Equal(t, "it has no actor file", whys[before.Clone])
	assert.Equal(t, "its actor file is empty or cannot be read", whys[empty])
	assert.Equal(t, "its actor file is empty or cannot be read", whys[unreadable])
	assert.Len(t, f.logs.matching(t, skippedTreeMsg), 3, "once each")
}

// The age guard: a tree no row names that changed within the margin is
// kept and said so; past the margin, the next start removes it.
func TestTheTreeSweepsAgeGuard(t *testing.T) {
	ctx := context.Background()
	f := newTreeFixture(t, nil)
	require.NoError(t, f.m.Hold(ctx))
	w := f.open(t, "p.a1", "repo")
	require.NoError(t, f.store.Delete(ctx, "p.a1"))
	// one file deep in the tree is fresh: the walk finds it
	fresh := filepath.Join(w.Clone, "deep", "new.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(fresh), 0o755))
	require.NoError(t, os.WriteFile(fresh, []byte("x"), 0o644))
	age(t, w.Clone, f.past())
	at := f.clock.Now().Add(-coding.RuntimeMargin + time.Minute)
	require.NoError(t, os.Chtimes(fresh, at, at))

	f.start(t)
	assert.False(t, isGone(t, w.Clone), "kept while fresh")
	assert.Contains(t, f.whys(t)[f.keyOf(t, w.Clone)], "changed within")
	assert.Empty(t, f.logs.matching(t, sweptTreesMsg))

	f.clock.Advance(2 * time.Minute)
	f.start(t)
	assert.True(t, isGone(t, w.Clone), "removed past the margin")
	require.Len(t, f.logs.matching(t, sweptTreesMsg), 1)
}

// A tree a row names is kept, however old: an open row's, a closed row's
// (not pruned yet), a forked row's (its tree placed, its row not yet
// materialized), and one whose actor file was lost but which a closed row
// lists as its clone.
func TestTheTreeSweepKeepsWhatARowNames(t *testing.T) {
	ctx := context.Background()
	f := newTreeFixture(t, nil)
	require.NoError(t, f.m.Hold(ctx))
	open := f.open(t, "p.open", "open")
	closed := f.open(t, "p.closed", "closed")
	require.NoError(t, f.store.Close(ctx, "p.closed", storetest.T0))
	listed := f.open(t, "p.listed", "listed")
	require.NoError(t, f.store.Close(ctx, "p.listed", storetest.T0))
	require.NoError(t, os.Remove(listed.Clone+coding.TreeActorSuffix))
	_, _, err := f.store.Create(ctx, coding.Workspace{Actor: "p.forked", Session: f.ref.ID, App: f.ref.App, Name: "forked",
		State: coding.StateForked, Origin: "p.open", OpenedAt: storetest.T0})
	require.NoError(t, err)
	forked := filepath.Join(f.home, "clones", "fixer", "0b5c9e2a-forked-00ff00ff")
	require.NoError(t, os.MkdirAll(forked, 0o755))
	require.NoError(t, os.WriteFile(forked+coding.TreeActorSuffix, []byte("p.forked"), 0o600))
	for _, dir := range []string{open.Clone, closed.Clone, listed.Clone, forked} {
		age(t, dir, f.past())
	}

	f.start(t)
	for _, dir := range []string{open.Clone, closed.Clone, listed.Clone, forked} {
		assert.False(t, isGone(t, dir), "%s is kept", dir)
	}
	assert.Empty(t, f.logs.matching(t, "coding: swept work trees"))
	assert.Empty(t, f.logs.matching(t, skippedTreeMsg), "nothing to say of a tree a row names")
}

// A link where a tree would be is skipped and said so; its target is
// untouched.
func TestTheTreeSweepSkipsALink(t *testing.T) {
	ctx := context.Background()
	f := newTreeFixture(t, nil)
	require.NoError(t, f.m.Hold(ctx))
	target := realDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(target, "keep"), []byte("x"), 0o644))
	age(t, target, f.past())
	link := filepath.Join(f.home, "clones", "fixer", "0b5c9e2a-link-12345678")
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
	require.NoError(t, os.Symlink(target, link))

	f.start(t)
	assert.False(t, isGone(t, link))
	assert.False(t, isGone(t, filepath.Join(target, "keep")), "the link's target is untouched")
	assert.Equal(t, "it is a symbolic link", f.whys(t)["fixer/0b5c9e2a-link-12345678"])
	assert.Empty(t, f.logs.matching(t, sweptTreesMsg))
}

// failingClosed is a store whose listing of the closed rows fails.
type failingClosed struct{ coding.Store }

func (failingClosed) Closed(context.Context, time.Time, int) ([]coding.Workspace, error) {
	return nil, domain.Unavailable("the store is down", nil)
}

// A store that fails keeps every tree, and the start goes on.
func TestTheTreeSweepKeepsEverythingWhenTheStoreFails(t *testing.T) {
	ctx := context.Background()
	f := newTreeFixture(t, func(s coding.Store) coding.Store { return failingClosed{s} })
	require.NoError(t, f.m.Hold(ctx))
	w := f.open(t, "p.a1", "repo")
	require.NoError(t, f.store.Delete(ctx, "p.a1"))
	age(t, w.Clone, f.past())

	f.start(t) // its start finishes
	assert.False(t, isGone(t, w.Clone), "nothing is removed")
	assert.Empty(t, f.logs.matching(t, sweptTreesMsg))
	require.Len(t, f.logs.matching(t, "coding: the workspaces could not be read: the sweep keeps every work tree"), 1)
}

// Without the coding home's lock the trees are not swept: another node
// could be placing one.
func TestTheTreeSweepNeedsTheLock(t *testing.T) {
	ctx := context.Background()
	f := newTreeFixture(t, nil)
	w := f.open(t, "p.a1", "repo")
	require.NoError(t, f.store.Delete(ctx, "p.a1"))
	age(t, w.Clone, f.past())

	f.start(t)
	assert.False(t, isGone(t, w.Clone), "not held: not swept")
	assert.Empty(t, f.logs.matching(t, "coding: swept work trees"))

	require.NoError(t, f.m.Hold(ctx))
	f.start(t)
	assert.True(t, isGone(t, w.Clone), "held: swept")
}

// An actor file left by an open that failed before its tree was placed
// goes once it is past the margin, and says nothing.
func TestTheTreeSweepRemovesAnOldActorFileWithNoTree(t *testing.T) {
	ctx := context.Background()
	f := newTreeFixture(t, nil)
	require.NoError(t, f.m.Hold(ctx))
	dir := filepath.Join(f.home, "clones", "fixer")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	stale, fresh := filepath.Join(dir, "0b5c9e2a-a-00000001.actor"), filepath.Join(dir, "0b5c9e2a-b-00000002.actor")
	require.NoError(t, os.WriteFile(stale, []byte("p.a"), 0o600))
	require.NoError(t, os.WriteFile(fresh, []byte("p.b"), 0o600))
	old := f.past()
	require.NoError(t, os.Chtimes(stale, old, old))
	now := f.clock.Now()
	require.NoError(t, os.Chtimes(fresh, now, now))

	f.start(t)
	assert.True(t, isGone(t, stale))
	assert.False(t, isGone(t, fresh))
	for _, l := range f.logs.matching(t, "coding: ") {
		assert.False(t, strings.Contains(l["msg"].(string), "work tree"), "nothing said: %v", l)
	}
}

// At a clean stop the node removes its runtime root when no key is left in
// it, and leaves one that holds a key.
func TestACleanStopRemovesAnEmptyRuntimeRoot(t *testing.T) {
	f := newRuntimeFixture(t)
	f.start(t)
	assert.True(t, isGone(t, f.root), "empty: removed")

	dir := f.key(t, "p.ws1")
	f.start(t)
	assert.False(t, isGone(t, dir), "a key keeps it")
}

// RemoveRuntimeRoot removes the root whole, a link in it removed and its
// target untouched.
func TestRemoveRuntimeRootTakesEveryKey(t *testing.T) {
	f := newRuntimeFixture(t)
	f.key(t, "p.ws1")
	target := shortTemp(t)
	require.NoError(t, os.WriteFile(filepath.Join(target, "keep"), []byte("x"), 0o600))
	require.NoError(t, os.Symlink(target, filepath.Join(f.root, coding.RuntimeKey("p.link"))))
	require.NoError(t, f.m.RemoveRuntimeRoot())
	assert.True(t, isGone(t, f.root))
	assert.False(t, isGone(t, filepath.Join(target, "keep")))
	require.NoError(t, f.m.RemoveRuntimeRoot(), "none: nothing to do")
}

// A directory a detached writer recreated at a purged tree's path never looks
// like a registered worktree of the home's mirror; a placed one does.
func TestARecreatedDirectoryNeverLooksLikeARegisteredWorktree(t *testing.T) {
	f := newTreeFixture(t, nil)
	a := f.open(t, "p.a1", "one")
	b := f.open(t, "p.a2", "two")
	assert.True(t, coding.RegisteredWorktree(f.home, a.Clone), "a placed worktree is registered")
	assert.True(t, coding.RegisteredWorktree(f.home, b.Clone))

	entryOf := func(w coding.Workspace) string {
		raw, err := os.ReadFile(filepath.Join(w.Clone, ".git"))
		require.NoError(t, err)
		return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(raw)), "gitdir:"))
	}
	fresh := func(name string) string {
		d := filepath.Join(f.home, "clones", "fixer", name)
		require.NoError(t, os.MkdirAll(d, 0o755))
		return d
	}
	gitFile := func(dir, content string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".git"), []byte(content), 0o644))
	}
	outside := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(outside, "worktrees", "x"), 0o755))

	cases := map[string]func(dir string){
		"no .git": func(string) {},
		"nonexistent path": func(d string) {
			gitFile(d, "gitdir: "+filepath.Join(f.home, "mirrors", "nope.git", "worktrees", "x")+"\n")
		},
		"outside the mirrors":              func(d string) { gitFile(d, "gitdir: "+filepath.Join(outside, "worktrees", "x")+"\n") },
		"a real entry naming another tree": func(d string) { gitFile(d, "gitdir: "+entryOf(a)+"\n") },
		"relative into a real entry": func(d string) {
			gitFile(d, "gitdir: "+entryOf(b)+"/../../../"+filepath.Base(filepath.Dir(filepath.Dir(entryOf(b))))+"/worktrees/"+filepath.Base(entryOf(b))+"\n")
		},
		"empty gitdir":     func(d string) { gitFile(d, "gitdir:\n") },
		"a directory .git": func(d string) { require.NoError(t, os.MkdirAll(filepath.Join(d, ".git"), 0o755)) },
		"a symlink .git": func(d string) {
			real := filepath.Join(outside, "dotgit")
			require.NoError(t, os.WriteFile(real, []byte("gitdir: "+entryOf(a)+"\n"), 0o644))
			require.NoError(t, os.Symlink(real, filepath.Join(d, ".git")))
		},
	}
	i := 0
	for name, build := range cases {
		i++
		d := fresh("0b5c9e2a-case" + string(rune('a'+i)) + "-0011aabb")
		build(d)
		assert.False(t, coding.RegisteredWorktree(f.home, d), name)
	}
	// a's own tree with its .git swapped for b's entry no longer matches
	gitFile(a.Clone, "gitdir: "+entryOf(b)+"\n")
	assert.False(t, coding.RegisteredWorktree(f.home, a.Clone))
}

// The start removes each fileless tree that is no registered worktree and
// keeps a real one; nothing outside the trees directory is touched.
func TestTheTreeSweepRemovesWhatADetachedWriterRecreated(t *testing.T) {
	ctx := context.Background()
	f := newTreeFixture(t, nil)
	require.NoError(t, f.m.Hold(ctx))
	real := f.open(t, "p.real", "real")
	require.NoError(t, os.Remove(real.Clone+coding.TreeActorSuffix))
	outsideDir := t.TempDir()
	keep := filepath.Join(outsideDir, "keep.txt")
	require.NoError(t, os.WriteFile(keep, []byte("mine"), 0o644))
	sibling := filepath.Join(f.home, "sibling.txt")
	require.NoError(t, os.WriteFile(sibling, []byte("mine"), 0o644))

	plain := filepath.Join(f.home, "clones", "fixer", "0b5c9e2a-old-0011aabb")
	require.NoError(t, os.MkdirAll(filepath.Join(plain, "out"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(plain, "out", "log"), []byte("late"), 0o644))
	forged := filepath.Join(f.home, "clones", "fixer", "0b5c9e2a-forged-0022ccdd")
	require.NoError(t, os.MkdirAll(forged, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(forged, ".git"), []byte("gitdir: "+filepath.Join(outsideDir, "worktrees", "x")+"\n"), 0o644))
	// a link inside a leftover to a file outside: removed as a link, never followed
	linked := filepath.Join(f.home, "clones", "fixer", "0b5c9e2a-link-0033eeff")
	require.NoError(t, os.MkdirAll(linked, 0o755))
	require.NoError(t, os.Symlink(outsideDir, filepath.Join(linked, "out")))
	// the link's own time (age leaves links alone), as the guard reads it
	touch, err := exec.Command("touch", "-h", "-t", f.past().Local().Format("200601021504.05"), filepath.Join(linked, "out")).CombinedOutput()
	require.NoError(t, err, string(touch))
	for _, d := range []string{real.Clone, plain, forged, linked} {
		age(t, d, f.past())
	}

	f.start(t)
	assert.False(t, isGone(t, real.Clone), "a registered worktree is kept")
	for _, d := range []string{plain, forged, linked} {
		assert.True(t, isGone(t, d), "%s is swept", d)
	}
	for _, p := range []string{keep, sibling} {
		_, err := os.Stat(p)
		assert.NoError(t, err, "%s is untouched", p)
	}
	paths := map[any]bool{}
	for _, l := range f.logs.matching(t, "coding: swept a work tree that is no registered worktree") {
		paths[l["path"]] = true
	}
	assert.Equal(t, map[any]bool{plain: true, forged: true, linked: true}, paths)
}

// A link on the way to a leftover's state directory (at state/<app> or at
// state itself) makes the sweep remove nothing, the tree included, and
// nothing through the link: the outside directory keeps its contents. One
// line names the link.
func TestTheLeftoverSweepRemovesNothingThroughALink(t *testing.T) {
	const name = "0b5c9e2a-old-0011aabb"
	for _, tc := range []struct {
		label string
		// link makes the link in home pointing at outside, and says where
		// the leftover's state sits beneath outside and which path is the link
		link func(t *testing.T, home, outside string) (stateInside, linkPath string)
	}{
		{"state/<app>", func(t *testing.T, home, outside string) (string, string) {
			require.NoError(t, os.MkdirAll(filepath.Join(home, "state"), 0o755))
			l := filepath.Join(home, "state", "fixer")
			require.NoError(t, os.Symlink(outside, l))
			return filepath.Join(outside, name), l
		}},
		{"state", func(t *testing.T, home, outside string) (string, string) {
			require.NoError(t, os.RemoveAll(filepath.Join(home, "state")))
			l := filepath.Join(home, "state")
			require.NoError(t, os.Symlink(outside, l))
			return filepath.Join(outside, "fixer", name), l
		}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			ctx := context.Background()
			f := newTreeFixture(t, nil)
			require.NoError(t, f.m.Hold(ctx))
			outside := t.TempDir()
			inside, link := tc.link(t, f.home, outside)
			require.NoError(t, os.MkdirAll(inside, 0o755))
			victim := filepath.Join(inside, "data")
			require.NoError(t, os.WriteFile(victim, []byte("not ours"), 0o644))
			tree := filepath.Join(f.home, "clones", "fixer", name)
			require.NoError(t, os.MkdirAll(filepath.Join(tree, "out"), 0o755))
			age(t, tree, f.past())

			f.start(t)
			_, err := os.Stat(victim)
			assert.NoError(t, err, "nothing is removed through the link")
			assert.False(t, isGone(t, tree), "the tree stays too: nothing is removed")
			lines := f.logs.matching(t, "coding: a leftover work tree was kept: a link is on its path")
			require.Len(t, lines, 1)
			assert.Equal(t, link, lines[0]["path"])
			assert.Empty(t, f.logs.matching(t, "coding: swept a work tree that is no registered worktree"))
		})
	}
}
