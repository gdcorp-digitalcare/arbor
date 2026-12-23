package coding_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/workspace/engine/gitws"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/provision"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

// refsOf lists every ref of repo, "<name>" a line.
func refsOf(t *testing.T, repo string) []string {
	t.Helper()
	out := strings.TrimSpace(git(t, repo, "for-each-ref", "--format=%(refname)"))
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

func sessionRefs(t *testing.T, repo, short string) []string {
	var found []string
	for _, r := range refsOf(t, repo) {
		if strings.Contains(r, "arbor/"+short+"/") {
			found = append(found, r)
		}
	}
	return found
}

// purge is what a node does at a purge: the archive's SessionDeleted, then
// SessionPurged once the clock is past the prune's grace.
func (f *pushFixture) purge(t *testing.T, ref module.SessionRef) error {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, f.m.SessionDeleted(ctx, ref))
	f.clock.Advance(2 * time.Hour)
	return f.m.SessionPurged(ctx, ref)
}

// A purge takes the workspace's branch, its snapshot and saved refs and the
// objects only they reached out of the mirror; an archive alone takes none.
func TestAPurgeErasesTheWorkspacesBranchAndObjectsFromTheMirror(t *testing.T) {
	ctx := context.Background()
	logs := &logLines{}
	f := newLoggedPushFixture(t, nil, slog.New(slog.NewJSONHandler(logs, nil)))
	f.write(t, "only-here.txt", "reached by the workspace's branch alone\n")
	require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	mirror := w.Mirror
	tip := strings.TrimSpace(git(t, mirror, "rev-parse", w.Branch))
	require.NotEmpty(t, sessionRefs(t, mirror, "0b5c9e2a"))

	// an archive keeps the branch
	require.NoError(t, f.m.SessionDeleted(ctx, f.ref))
	assert.Contains(t, refsOf(t, mirror), "refs/heads/"+w.Branch)
	_, err = f.store.Get(ctx, "p.w1")
	require.Error(t, err, "the rows are gone at the archive")

	// the purge erases it, with the rows gone
	f.clock.Advance(2 * time.Hour)
	old := time.Now().Add(-48 * time.Hour) // the prune's grace reads the files' own age
	require.NoError(t, filepath.WalkDir(filepath.Join(mirror, "objects"), func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, old, old)
	}))
	require.NoError(t, f.m.SessionPurged(ctx, f.ref))
	assert.Empty(t, sessionRefs(t, mirror, "0b5c9e2a"), "no branch, snapshot or saved ref of the session is left")
	assert.Contains(t, refsOf(t, mirror), "refs/remotes/origin/main", "the repository's own refs stay")
	cat := exec.Command(gitBin(t), "cat-file", "-e", tip+"^{commit}")
	cat.Dir = mirror
	assert.Error(t, cat.Run(), "the commit only the workspace's branch reached is pruned")
	lines := logs.matching(t, "coding: a purged workspace's branch and snapshots were erased")
	require.Len(t, lines, 1)
	assert.Equal(t, w.Branch, lines[0]["branch"])
	assert.Equal(t, true, lines[0]["pruned"])
	assert.NotZero(t, lines[0]["objects"])
	assert.Contains(t, lines[0], "took")

	// a repeat finds nothing to do
	require.NoError(t, f.m.SessionPurged(ctx, f.ref))
}

// A purge of the origin leaves the commits of a fork reachable by the fork's own ref.
func TestAForksBranchIsMadeAtTheForkAndSurvivesAPurgeOfTheOrigin(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	f.write(t, "kept.txt", "kept\n")
	require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	fork := module.SessionRef{ID: "p.22-77ffee00", App: "fixer"}
	require.NoError(t, f.m.SessionForkedAs(ctx, f.ref, fork, 9, time.Time{}, map[string]string{"p.w1": "p.w2"}))
	forkBranch := coding.BranchOf(fork.ID, "repo")
	assert.Equal(t, strings.TrimSpace(git(t, w.Mirror, "rev-parse", w.Head)), strings.TrimSpace(git(t, w.Mirror, "rev-parse", forkBranch)),
		"the fork's branch stands at the origin's head from the fork on")

	require.NoError(t, f.purge(t, f.ref))
	assert.Empty(t, sessionRefs(t, w.Mirror, "0b5c9e2a"))
	assert.Contains(t, refsOf(t, w.Mirror), "refs/heads/"+forkBranch)

	r := openFork(t, f, fork)
	require.Nil(t, r.Error, "%+v", r.Error)
	fw, err := f.store.Get(ctx, "p.w2")
	require.NoError(t, err)
	b, err := os.ReadFile(filepath.Join(fw.Clone, "kept.txt"))
	require.NoError(t, err)
	assert.Equal(t, "kept\n", string(b), "the fork finds the origin's commits on its own branch")
}

// A branch of the person's own (spawned with {branch}) is never erased.
func TestAPurgeLeavesABranchThePersonNamed(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	w, err := f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app", Name: "repo", Branch: "feature/mine"})
	require.NoError(t, err)
	require.NoError(t, f.m.SessionDeleted(ctx, f.ref))
	f.clock.Advance(2 * time.Hour)
	require.NoError(t, f.m.SessionPurged(ctx, f.ref))
	assert.Contains(t, refsOf(t, w.Mirror), "refs/heads/feature/mine")
}

// recordOf reads the session's purge record as generic JSON.
func recordOf(t *testing.T, f *pushFixture, session string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(f.m.PurgeRecordPath(session))
	require.NoError(t, err)
	var r map[string]any
	require.NoError(t, json.Unmarshal(raw, &r))
	return r
}

func keysOf(m map[string]any) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// The record holds ids, the repository's path, the branch and the recorded
// head, and nothing else (no path of a tree, no content, no secret): the
// archive's record has exactly those keys, a purge adds its times.
func TestThePurgeRecordHoldsOnlyIdsPathsBranchAndHead(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	f.write(t, "x.txt", "content that never goes in the record\n")
	require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	require.NoError(t, f.m.SessionDeleted(ctx, f.ref))
	r := recordOf(t, f, f.ref.ID)
	assert.Equal(t, []string{"refs", "session"}, keysOf(r))
	refs := r["refs"].([]any)
	require.Len(t, refs, 1)
	ref := refs[0].(map[string]any)
	assert.Equal(t, []string{"actor", "branch", "head", "mirror"}, keysOf(ref))
	assert.Equal(t, w.Head, ref["head"])
	assert.Equal(t, w.Mirror, ref["mirror"])

	require.NoError(t, f.m.SessionPurged(ctx, f.ref))
	r = recordOf(t, f, f.ref.ID)
	assert.Equal(t, []string{"purged_at", "refs", "session"}, keysOf(r))
	assert.Equal(t, []string{"actor", "branch", "head", "mirror", "removed_at"}, keysOf(r["refs"].([]any)[0].(map[string]any)))
}

// The archive does not proceed past the module's hook without its record: a
// record that cannot be written fails SessionDeleted, and keeps the rows.
func TestAnArchiveWhoseRecordCannotBeWrittenFails(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.home, "purge"), []byte("in the way"), 0o600))
	err := f.m.SessionDeleted(ctx, f.ref)
	require.Error(t, err)
	_, gerr := f.store.Get(ctx, "p.w1")
	assert.NoError(t, gerr, "the rows stay for the retry")
}

// ticks are the module's timers, handed out by duration.
type ticks struct {
	mu    sync.Mutex
	chans map[time.Duration]chan time.Time
	asked chan time.Duration
}

func newTicks() *ticks {
	return &ticks{chans: map[time.Duration]chan time.Time{}, asked: make(chan time.Duration, 64)}
}

func (k *ticks) after(d time.Duration) <-chan time.Time {
	k.mu.Lock()
	c := make(chan time.Time, 1)
	k.chans[d] = c
	k.mu.Unlock()
	k.asked <- d
	return c
}

func (k *ticks) fire(d time.Duration) {
	k.mu.Lock()
	c := k.chans[d]
	k.mu.Unlock()
	c <- time.Time{}
}

func (k *ticks) wait(t *testing.T, d time.Duration) {
	t.Helper()
	timeout := time.After(30 * time.Second) // a hang guard
	for {
		select {
		case got := <-k.asked:
			if got == d {
				return
			}
		case <-timeout:
			t.Fatalf("the module never asked for a %v timer", d)
		}
	}
}

// ownedPurge leaves a purge owed: the session is archived, then purged while
// a work tree holds its branch (a refusal), and returns what undoes it.
func ownedPurge(t *testing.T, f *pushFixture) (mirror, branch string, release func()) {
	t.Helper()
	ctx := context.Background()
	f.write(t, "owed.txt", "owed\n")
	require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	require.NoError(t, f.m.SessionDeleted(ctx, f.ref))
	hold := filepath.Join(realDir(t), "hold")
	git(t, w.Mirror, "worktree", "add", hold, w.Branch)
	require.Error(t, f.m.SessionPurged(ctx, f.ref), "a branch a tree holds is not removed")
	require.NotEmpty(t, sessionRefs(t, w.Mirror, "0b5c9e2a"))
	return w.Mirror, w.Branch, func() { git(t, w.Mirror, "worktree", "remove", "--force", hold) }
}

func (f *pushFixture) second(t *testing.T, k *ticks) *coding.Module {
	t.Helper()
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots},
		Runtime: shortTemp(t), After: k.after, WatchEvery: time.Minute, PruneEvery: 10 * time.Minute, Node: "node-1", Actors: &actors{}})
	require.NoError(t, err)
	return m
}

func runFor(t *testing.T, m *coding.Module) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx) }()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second): // a hang guard
			t.Fatal("Run did not end")
		}
	}
}

// A purge a failure left owed is completed by the module's start.
func TestAnOwedPurgeIsCompletedAtTheModulesStart(t *testing.T) {
	f := newPushFixture(t)
	mirror, _, release := ownedPurge(t, f)
	release()
	k := newTicks()
	stop := runFor(t, f.second(t, k))
	k.wait(t, 10*time.Minute) // the timers are asked once the start is done
	stop()
	assert.Empty(t, sessionRefs(t, mirror, "0b5c9e2a"))
}

// ... and by the module's tick.
func TestAnOwedPurgeIsCompletedByTheModulesTick(t *testing.T) {
	f := newPushFixture(t)
	mirror, _, release := ownedPurge(t, f)
	k := newTicks()
	stop := runFor(t, f.second(t, k))
	k.wait(t, 10*time.Minute)
	assert.NotEmpty(t, sessionRefs(t, mirror, "0b5c9e2a"), "the start's try was refused too")
	release()
	k.fire(10 * time.Minute)
	k.wait(t, 10*time.Minute) // asked again once the pass is done
	stop()
	assert.Empty(t, sessionRefs(t, mirror, "0b5c9e2a"))
}

func exists(t *testing.T, repo, sha string) bool {
	t.Helper()
	c := exec.Command(gitBin(t), "cat-file", "-e", sha+"^{commit}")
	c.Dir = repo
	return c.Run() == nil
}

// backdate makes the repository's objects look old, as time passing would: a
// cruft pack keeps each object's age in its own file, so unreachable objects
// are first made loose again.
func backdate(t *testing.T, repo string) {
	t.Helper()
	git(t, repo, "repack", "-A", "-d", "-q", "--no-cruft")
	old := time.Now().Add(-48 * time.Hour)
	require.NoError(t, filepath.WalkDir(filepath.Join(repo, "objects"), func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, old, old)
	}))
}

// The record stays owed until a prune after the grace has run: the objects
// only the purged branch reached are pruned then, and a commit another
// workspace's branch reaches stays.
func TestThePurgeIsCompleteOnlyAfterAPruneBeyondTheGrace(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	f.write(t, "gone.txt", "reached only by the purged branch\n")
	require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	tip := git(t, w.Mirror, "rev-parse", w.Branch)

	other := module.SessionRef{ID: "p.33-aa11bb22", App: "fixer"}
	ow, err := f.m.Open(ctx, other, "p.a2", coding.OpenInput{Repo: "app", Name: "other"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(ow.Clone, "kept.txt"), []byte("reached by the other branch\n"), 0o644))
	git(t, ow.Clone, "add", "-A")
	git(t, ow.Clone, "commit", "-q", "-m", "other")
	keep := git(t, ow.Clone, "rev-parse", "HEAD")

	require.NoError(t, f.m.SessionDeleted(ctx, f.ref))
	require.NoError(t, f.m.SessionPurged(ctx, f.ref))
	assert.Empty(t, sessionRefs(t, w.Mirror, "0b5c9e2a"))
	_, err = os.Stat(f.m.PurgeRecordPath(f.ref.ID))
	assert.NoError(t, err, "the record stays owed until the prune beyond the grace has run")
	assert.True(t, exists(t, w.Mirror, tip), "young objects are kept by the first prune")

	// before the grace is out, a sweep changes nothing
	backdate(t, w.Mirror)
	f.clock.Advance(30 * time.Minute)
	require.NoError(t, f.m.SweepPurges(ctx))
	assert.True(t, exists(t, w.Mirror, tip))
	_, err = os.Stat(f.m.PurgeRecordPath(f.ref.ID))
	assert.NoError(t, err)

	f.clock.Advance(2 * time.Hour)
	require.NoError(t, f.m.SweepPurges(ctx))
	assert.False(t, exists(t, w.Mirror, tip), "an object only the purged branch reached is gone")
	assert.True(t, exists(t, w.Mirror, keep), "a commit another workspace's branch reaches stays")
	_, err = os.Stat(f.m.PurgeRecordPath(f.ref.ID))
	assert.True(t, os.IsNotExist(err), "the record is gone with the prune")
}

// The checker's coding face reports an owed record older than the bound.
func TestTheCheckerReportsAnOwedPurgeRecordPastItsBound(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	require.NoError(t, f.m.SessionDeleted(ctx, f.ref))
	require.NoError(t, f.m.SessionPurged(ctx, f.ref))
	q := domain.CheckRowsQuery{What: domain.CheckRowsResidue, Budget: 10, Residue: &domain.CheckResidueSet{App: "fixer", Sessions: []string{f.ref.ID}}}
	page, err := f.m.CheckRows(ctx, nil, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings, "owed, within its bound")

	f.clock.Advance(f.m.PurgeRecordBound() + time.Minute)
	page, err = f.m.CheckRows(ctx, nil, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, "coding.residue", page.Findings[0].What)
	assert.Contains(t, page.Findings[0].Detail, "purge")

	require.NoError(t, f.m.SweepPurges(ctx))
	page, err = f.m.CheckRows(ctx, nil, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings, "the sweep completed it")
}

// A fork that was never opened has no branch on its row, and its eager branch
// is still the fork's to erase: archived and purged, then swept past the
// grace, its branch and the objects only it reached are gone.
func TestAForkNeverOpenedLeavesNoBranchAfterItsPurge(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	f.write(t, "pinned.txt", "pinned by the fork's branch\n")
	require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	tip := git(t, w.Mirror, "rev-parse", w.Branch)
	fork := module.SessionRef{ID: "p.22-77ffee00", App: "fixer"}
	require.NoError(t, f.m.SessionForkedAs(ctx, f.ref, fork, 9, time.Time{}, map[string]string{"p.w1": "p.w2"}))
	forkBranch := coding.BranchOf(fork.ID, "repo")
	require.Contains(t, refsOf(t, w.Mirror), "refs/heads/"+forkBranch)

	for _, s := range []module.SessionRef{f.ref, fork} {
		require.NoError(t, f.m.SessionDeleted(ctx, s))
		require.NoError(t, f.m.SessionPurged(ctx, s))
	}
	backdate(t, w.Mirror)
	f.clock.Advance(2 * time.Hour)
	require.NoError(t, f.m.SweepPurges(ctx))
	assert.NotContains(t, refsOf(t, w.Mirror), "refs/heads/"+forkBranch, "the never-opened fork's branch is erased")
	assert.False(t, exists(t, w.Mirror, tip), "and the commit only it pinned")
	for _, s := range []module.SessionRef{f.ref, fork} {
		_, err = os.Stat(f.m.PurgeRecordPath(s.ID))
		assert.True(t, os.IsNotExist(err), "no record is left owed")
	}
}

// A purge told of a session whose rows still exist notes its branches from
// the rows first and erases them: the call that finds no record does not
// complete without erasing.
func TestAPurgeWithNoRecordNotesTheBranchesFromTheRows(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	require.Contains(t, refsOf(t, w.Mirror), "refs/heads/"+w.Branch)
	// the tree is gone (a removal made apart from the archive), the rows and no record are not
	git(t, w.Mirror, "worktree", "remove", "--force", w.Clone)
	_, err = os.Stat(f.m.PurgeRecordPath(f.ref.ID))
	require.True(t, os.IsNotExist(err))
	require.NoError(t, f.m.SessionPurged(ctx, f.ref))
	assert.Empty(t, sessionRefs(t, w.Mirror, "0b5c9e2a"), "the purge noted the branch from the rows and erased it")
}

// An archive does not wait behind a prune: the purge records' lock is held
// around their reads and writes, never across git.
func TestAnArchiveIsNotBlockedByAPruneInFlight(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	require.NoError(t, f.m.SessionDeleted(ctx, f.ref))
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots},
		Runtime: shortTemp(t), Actors: &actors{}, BeforePrune: func(context.Context, string) {
			once.Do(func() { close(entered) })
			<-release
		}})
	require.NoError(t, err)
	purged := make(chan error, 1)
	go func() { purged <- m.SessionPurged(ctx, f.ref) }()
	select {
	case <-entered:
	case <-time.After(30 * time.Second): // a hang guard
		t.Fatal("the prune never began")
	}
	other := module.SessionRef{ID: "p.44-cc33dd44", App: "fixer"}
	done := make(chan error, 1)
	go func() { done <- m.SessionDeleted(ctx, other) }()
	select {
	case err := <-done:
		require.NoError(t, err, "the archive was not held behind the prune")
	case <-time.After(30 * time.Second): // a hang guard
		t.Fatal("SessionDeleted waited behind a prune")
	}
	close(release)
	require.NoError(t, <-purged)
}

// A stat error that is not absence is not "the repository is gone": the
// purge fails and its record stays owed.
func TestAStatErrorThatIsNotAbsenceLeavesThePurgeOwed(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	require.NoError(t, f.m.SessionDeleted(ctx, f.ref))
	dir := filepath.Dir(w.Mirror)
	require.NoError(t, os.Chmod(dir, 0))
	restore := func() { _ = os.Chmod(dir, 0o755) }
	t.Cleanup(restore)
	require.Error(t, f.m.SessionPurged(ctx, f.ref), "a permission error is not absence")
	_, err = os.Stat(f.m.PurgeRecordPath(f.ref.ID))
	require.NoError(t, err, "the record stays owed")
	restore()
	require.NoError(t, f.m.SessionPurged(ctx, f.ref))
	assert.Empty(t, sessionRefs(t, w.Mirror, "0b5c9e2a"))
}

// A purge call does not wait behind a sweep's prune: it answers retryably at
// once and stays owed.
func TestAPurgeDoesNotWaitBehindASweep(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	require.NoError(t, f.m.SessionDeleted(ctx, f.ref))
	require.NoError(t, f.m.SessionPurged(ctx, f.ref))
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots},
		Runtime: shortTemp(t), Actors: &actors{}, BeforePrune: func(context.Context, string) {
			once.Do(func() { close(entered) })
			<-release
		}})
	require.NoError(t, err)
	f.clock.Advance(2 * time.Hour) // the record's grace is out: the sweep prunes
	swept := make(chan error, 1)
	go func() { swept <- m.SweepPurges(ctx) }()
	select {
	case <-entered:
	case <-time.After(30 * time.Second): // a hang guard
		t.Fatal("the sweep's prune never began")
	}
	done := make(chan error, 1)
	go func() { done <- m.SessionPurged(ctx, f.ref) }()
	select {
	case err := <-done:
		require.Error(t, err)
		assert.True(t, domain.IsRetryable(err), "%v", err)
	case <-time.After(30 * time.Second): // a hang guard
		t.Fatal("SessionPurged waited behind the sweep")
	}
	_, err = os.Stat(m.PurgeRecordPath(f.ref.ID))
	assert.NoError(t, err, "the record is still owed")
	close(release)
	require.NoError(t, <-swept)
}

// A node that has a provisioner purges two things: its workspaces' hosts and
// their branches in the mirror. They are independent: when the host half
// fails, the mirror half still runs, and the call returns the host half's
// failure, so the purge stays owed and is told again.
func TestAFailingHostPurgeStillErasesTheMirrorsBranch(t *testing.T) {
	ctx := context.Background()
	f := newLoggedPushFixture(t, nil, slog.New(slog.NewJSONHandler(&logLines{}, nil)))
	f.write(t, "only-here.txt", "reached by the workspace's branch alone\n")
	require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	mirror := w.Mirror
	require.NotEmpty(t, sessionRefs(t, mirror, "0b5c9e2a"))
	require.NoError(t, f.m.SessionDeleted(ctx, f.ref)) // the purge record, the rows gone

	// the same node with a provisioner: its host half reads the session's rows first
	g, err := gitws.New(gitws.Options{Runner: gitws.Exec{Path: gitBin(t)}, Home: f.home, Clock: f.clock, CheckpointPrefix: coding.CheckpointPrefix, SavedRefs: coding.SavedRefs})
	require.NoError(t, err)
	m2, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: f.store, Clock: f.clock, IDs: memory.NewIDGen("id2"), Config: f.set, Git: g,
		Roots: []string{f.roots}, Actors: f.acts, Post: f.posts, Logger: slog.New(slog.NewJSONHandler(&logLines{}, nil)),
		Provisioners: map[string]provision.Provisioner{provision.MemoryBackend: provision.NewMemory(f.clock)}})
	require.NoError(t, err)

	f.store.FailNext(codingmem.OpList, 1)
	err = m2.SessionPurged(ctx, f.ref)
	require.Error(t, err, "the host half's failure is the call's")
	assert.True(t, domain.IsRetryable(err), "an unavailable store is told again: %v", err)
	assert.Empty(t, sessionRefs(t, mirror, "0b5c9e2a"), "the mirror half ran although the host half failed")

	// told again with the store healthy, both halves finish
	require.NoError(t, m2.SessionPurged(ctx, f.ref))
}

// A purge leaves the remote's branch (the remote is not the node's to erase
// from) and removes the mirror's remote-tracking reference to it, so the
// mirror holds nothing of the session.
func TestAPurgeRemovesTheMirrorsRemoteTrackingRefAndLeavesTheRemotesBranch(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	f.write(t, "pushed.txt", "pushed\n")
	require.Nil(t, call(t, f.gitFixture, "checkpoint", nil).Error)
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	// the branch is on the remote, and a fetch left its tracking ref in the mirror
	git(t, w.Mirror, "push", f.remote, "refs/heads/"+w.Branch+":refs/heads/"+w.Branch)
	git(t, w.Mirror, "fetch", f.remote, "+refs/heads/"+w.Branch+":refs/remotes/origin/"+w.Branch)
	require.Contains(t, refsOf(t, w.Mirror), "refs/remotes/origin/"+w.Branch)
	remoteTip := strings.TrimSpace(git(t, f.remote, "rev-parse", "refs/heads/"+w.Branch))

	require.NoError(t, f.purge(t, f.ref))
	assert.Empty(t, sessionRefs(t, w.Mirror, "0b5c9e2a"), "the mirror holds no ref of the session, the remote-tracking one included")
	assert.Equal(t, remoteTip, strings.TrimSpace(git(t, f.remote, "rev-parse", "refs/heads/"+w.Branch)), "the remote's branch is untouched")
	assert.Contains(t, refsOf(t, w.Mirror), "refs/remotes/origin/main", "the repository's own refs stay")

	// a repeat finds nothing to do
	require.NoError(t, f.m.SessionPurged(ctx, f.ref))
}
