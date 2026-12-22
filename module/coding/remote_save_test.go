package coding_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
)

// The save at a close (remote_save.go): the host's daemon commits the tree and
// pushes the workspace's branch, where the policy lets it, before the host is
// destroyed.

// savingWorld is a world whose repository has the credential and the push rule
// given, and a host that is up for p.w1 with a file written and not committed.
func savingWorld(t *testing.T, repo coding.Repo) (*hostWorld, *coding.Module) {
	t.Helper()
	h := newHostsOf(t, daemontest.Config{})
	repo.URL = gitRemote
	h.set.s.Repos["app"] = repo
	m := h.nodeWithSecrets("node-a", daemontest.MadeUpGitToken)
	h.up(m, "p.w1")
	_, err := h.callAs(m, "p.w1", "w1", "write", map[string]any{"path": "work.txt", "content": "work\n"})
	require.NoError(t, err)
	return h, m
}

func withAuth() coding.Repo { return coding.Repo{Auth: "secret:gh"} }

func (r reply) flag(t *testing.T, key string) (value, present bool) {
	t.Helper()
	raw, ok := r.Result[key]
	if !ok {
		return false, false
	}
	return string(raw) == "true", true
}

func (h *hostWorld) hosts(t *testing.T) []provision.HostInfo {
	t.Helper()
	l, err := h.prov.List(context.Background())
	require.NoError(t, err)
	return l
}

// A close saves the workspace first: the branch is on the remote at the head
// the close names with the work in it, nothing is said unsaved, the host is
// destroyed after, and the git credential is in no reply, log, row or post.
func TestClosingAWorkspaceOnAHostSavesItsBranchBeforeTheHostIsDestroyed(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)

	_, present := r.flag(t, "unsaved")
	assert.False(t, present, "a save that carried everything says nothing is unsaved")
	saved, _ := r.flag(t, "saved")
	assert.True(t, saved)
	w := h.row("p.w1")
	assert.Equal(t, 1, h.d.Saves())
	assert.Equal(t, strings.TrimSpace(h.d.Git("rev-parse", "HEAD")), strings.TrimSpace(h.d.RemoteGit("rev-parse", w.Branch)), "the branch is on the remote at the host's head")
	assert.Contains(t, h.d.RemoteGit("show", w.Branch+":work.txt"), "work")
	assert.Contains(t, r.text(t), "was saved")
	assert.Contains(t, r.text(t), w.Branch)
	require.NotNil(t, r.Fact)
	assert.Equal(t, "true", string(r.Fact.Body["saved"]))
	_, present = r.Fact.Body["unsaved"]
	assert.False(t, present)

	assert.Equal(t, coding.StateClosed, w.State)
	assert.Equal(t, coding.HostClosed, w.Host.State)
	assert.False(t, w.Host.SavedAt.IsZero(), "the row says when it was saved")
	assert.Empty(t, h.hosts(t), "the host is destroyed")
	assert.NotContains(t, h.logs.String(), "was not saved", "no warning: nothing unsaved was destroyed")

	for what, where := range map[string]string{
		"the reply": fmt.Sprint(r), "the logs": h.logs.String(), "the row": fmt.Sprintf("%+v", w), "the posts": fmt.Sprint(h.poster.seen()),
		"the daemon's requests": fmt.Sprintf("%+v", h.d.Requests()),
	} {
		assert.NotContains(t, where, daemontest.MadeUpGitToken, what)
	}
}

// A save that leaves a protected path out says which kind and how many, and
// the host is not destroyed: it is stopped and its disk kept until the keep is
// out, when the prune destroys it, saying so at Warn without a path.
func TestASaveThatLeavesAPathOutKeepsTheHostStoppedUntilTheKeepIsOut(t *testing.T) {
	ctx := context.Background()
	h, m := savingWorld(t, withAuth())
	path := filepath.Join(h.d.Root(), ".github", "workflows", "ci.yml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("on: push\n"), 0o644))

	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	unsaved, _ := r.flag(t, "unsaved")
	assert.True(t, unsaved)
	saved, _ := r.flag(t, "saved")
	assert.False(t, saved)
	assert.Equal(t, "1", string(r.Result["left_out_total"]))
	// a protected path is named, by the daemon's own structured list
	assert.Contains(t, r.text(t), "1 protected path (.github/workflows/ci.yml (added))")
	assert.Contains(t, r.text(t), "stopped")
	w := h.row("p.w1")
	assert.Contains(t, h.d.RemoteGit("show", w.Branch+":work.txt"), "work", "what could be pushed was")

	assert.Equal(t, coding.StateClosed, w.State)
	assert.Equal(t, coding.HostStopped, w.Host.State)
	hs := h.hosts(t)
	require.Len(t, hs, 1, "the host and its disk are kept")
	assert.Equal(t, provision.StateStopped, hs[0].State)
	assert.True(t, w.Host.SavedAt.IsZero(), "it was not saved whole")

	n, err := m.Prune(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, n, "kept first")
	h.clock.Advance(coding.DefaultKeep() + time.Hour)
	n, err = m.Prune(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Empty(t, h.hosts(t))
	assert.Contains(t, h.logs.String(), "was destroyed with work on it that was not saved")
	assert.Contains(t, h.logs.String(), "p.w1", "the workspace is named")
	assert.NotContains(t, h.logs.String(), "ci.yml", "no path is")
}

// A path the owner hides from reading is never named, in the reply, the fact, the row or a log,
// whatever the daemon's wording of it is.
func TestAHiddenPathThatASaveLeftOutIsNamedNowhere(t *testing.T) {
	h := newHostsOf(t, daemontest.Config{DenyRead: []string{"vault.txt"}})
	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh"}
	m := h.nodeWithSecrets("node-a", daemontest.MadeUpGitToken)
	h.up(m, "p.w1")
	require.NoError(t, os.WriteFile(filepath.Join(h.d.Root(), "vault.txt"), []byte("SECRET=1\n"), 0o644))
	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	unsaved, _ := r.flag(t, "unsaved")
	assert.True(t, unsaved)
	for what, where := range map[string]string{"the reply": fmt.Sprint(r), "the row": fmt.Sprintf("%+v", h.row("p.w1")),
		"the logs": h.logs.String(), "the posts": fmt.Sprint(h.poster.seen())} {
		assert.NotContains(t, where, "vault.txt", what)
	}
}

// A close writes nothing after its save: the processes of the host are ended first, so that
// what the reply calls saved is what the host held, and a host whose processes cannot be
// confirmed ended is not reported saved.
func TestACloseEndsTheHostsProcessesBeforeItSavesAndSaysSavedOnlyOverWhatTheyLeft(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.start(m, "p.w1", "while true; do echo line >> loop.txt; done")
	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	saved, _ := r.flag(t, "saved")
	require.True(t, saved)
	w := h.row("p.w1")
	onHost := strings.Count(strings.TrimSpace(readFile(t, h.d.Root(), "loop.txt")), "\n")
	onRemote := strings.Count(h.d.RemoteGit("show", w.Branch+":loop.txt"), "\n")
	assert.Equal(t, onHost, onRemote, "nothing was written after the save: the process was ended first")
}

func TestACloseIsNotSavedWhenTheHostsProcessesCannotBeConfirmedEnded(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.start(m, "p.w1", "while true; do echo line >> loop.txt; done")
	h.d.FailNext("process_kill", daemontest.Refusal{Code: "unavailable.busy", Reason: "the host is busy", Now: "nothing was ended", Next: "try again", Retry: "yes"})
	_, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.Error(t, err, "the close is refused as a save that failed and may pass")
	assert.True(t, domain.HasCode(err, coding.CodeRemoteSave))
	assert.Equal(t, 0, h.d.Saves(), "nothing was saved over a tree a process may still write to")
	assert.Equal(t, coding.HostOpen, h.row("p.w1").Host.State)
	assert.Len(t, h.hosts(t), 1)
}

// A daemon that takes no caller's credential refuses the save for good: the host is kept, and the
// close says so.
func TestASaveARefusingDaemonCannotTakeKeepsTheHostAndTheCloseSaysWhy(t *testing.T) {
	h := newHostsOf(t, daemontest.Config{NoCallerCredential: true})
	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh"}
	m := h.nodeWithSecrets("node-a", daemontest.MadeUpGitToken)
	h.up(m, "p.w1")
	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	unsaved, _ := r.flag(t, "unsaved")
	assert.True(t, unsaved)
	assert.Contains(t, r.text(t), "could not be saved")
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
}

// destroyGate holds the first Destroy at the door until released.
type destroyGate struct {
	provision.Provisioner
	entered, release chan struct{}
	used             atomic.Bool
}

func (g *destroyGate) Destroy(ctx context.Context, ref provision.HostRef) error {
	if g.used.CompareAndSwap(false, true) {
		close(g.entered)
		<-g.release
	}
	return g.Provisioner.Destroy(ctx, ref)
}

// A workspace that may not push its branch, or whose repository has no
// credential, is not saved: the close is as it was, the host destroyed and the
// close saying so, and a warning names the workspace.
func TestAWorkspaceThatMayNotPushIsNotSavedAndItsHostIsDestroyed(t *testing.T) {
	for name, repo := range map[string]coding.Repo{
		"push none":     {Auth: "secret:gh", Push: coding.PushNone},
		"no credential": {},
	} {
		t.Run(name, func(t *testing.T) {
			h, m := savingWorld(t, repo)
			r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
			require.NoError(t, err)
			require.Nil(t, r.Error, "%+v", r.Error)
			unsaved, _ := r.flag(t, "unsaved")
			assert.True(t, unsaved)
			assert.Contains(t, r.text(t), "not pushed")
			assert.Equal(t, 0, h.d.Saves(), "the daemon was not asked to save")
			assert.Equal(t, coding.HostClosed, h.row("p.w1").Host.State)
			assert.Empty(t, h.hosts(t))
			assert.Contains(t, h.logs.String(), "was destroyed with work on it that was not saved")
		})
	}
}

// A save that fails where it may pass (the remote could not be reached) is the
// close's refusal and changes nothing: the row, the host and the work are as
// they were, and the close asked again saves.
func TestASaveThatMayPassRefusesTheCloseAndChangesNothing(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.d.FailNextSave(daemontest.Refusal{Code: "unavailable.remote", Reason: "the remote could not be reached", Now: "nothing was sent", Next: "send it again", Retry: "yes"})
	// a refusal that may pass is the node's failure to carry the call: the step
	// is tried again, as for any call that could not be made
	_, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.Error(t, err, "the close is refused")
	assert.True(t, domain.IsRetryable(err))
	assert.True(t, domain.HasCode(err, coding.CodeRemoteSave))
	assert.Contains(t, err.Error(), "could not be saved")
	assert.Contains(t, err.Error(), "its host is kept")
	assert.Contains(t, err.Error(), "the remote could not be reached")
	w := h.row("p.w1")
	assert.Equal(t, coding.StateOpen, w.State)
	assert.Equal(t, coding.HostOpen, w.Host.State)
	assert.Len(t, h.hosts(t), 1)
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy)+h.prov.Calls(provision.OpStop))

	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	saved, _ := r.flag(t, "saved")
	assert.True(t, saved)
	assert.Empty(t, h.hosts(t))
}

// A save that fails for good (the remote's branch moved, a credential refused)
// keeps the host stopped, the close goes on saying it is unsaved and why, and
// nothing is destroyed before the keep is out.
func TestASaveThatFailsForGoodKeepsTheHostStoppedAndTheCloseSaysWhy(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.d.FailNextSave(daemontest.Refusal{Code: "conflict.git", Reason: "the remote's branch has commits this workspace lacks, and a save never forces", Now: "the commits are kept", Next: "bring the two together", Retry: "no"})
	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	unsaved, _ := r.flag(t, "unsaved")
	assert.True(t, unsaved)
	assert.Contains(t, r.text(t), "could not be saved")
	assert.Contains(t, r.text(t), "the remote's branch has commits this workspace lacks")
	assert.Contains(t, r.text(t), "disk is kept")
	w := h.row("p.w1")
	assert.Equal(t, coding.StateClosed, w.State)
	assert.Equal(t, coding.HostStopped, w.Host.State)
	assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy), "unsaved work is never destroyed by a failed save")
	assert.Len(t, h.hosts(t), 1)
}

// A session's close cannot be refused: a host it could not save, however the
// save failed, is stopped with its disk; one it saved whole is destroyed.
func TestASessionsCloseKeepsAHostItCouldNotSaveAndDestroysOneItSaved(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		fail    bool
		retry   string
		stopped bool
	}{
		"saved":                   {stopped: false},
		"a refusal that may pass": {fail: true, retry: "yes", stopped: true},
		"a final refusal":         {fail: true, retry: "no", stopped: true},
	} {
		t.Run(name, func(t *testing.T) {
			h, m := savingWorld(t, withAuth())
			if tc.fail {
				h.d.FailNextSave(daemontest.Refusal{Code: "unavailable.remote", Reason: "the remote could not be reached", Now: "nothing was sent", Next: "send it again", Retry: tc.retry})
			}
			require.NoError(t, m.SessionClosed(ctx, hostRef))
			w := h.row("p.w1")
			assert.Equal(t, coding.StateClosed, w.State)
			if tc.stopped {
				assert.Equal(t, coding.HostStopped, w.Host.State)
				assert.Len(t, h.hosts(t), 1)
				assert.Equal(t, 0, h.prov.Calls(provision.OpDestroy))
			} else {
				assert.Equal(t, coding.HostClosed, w.Host.State)
				assert.Empty(t, h.hosts(t))
			}
			// the lifecycle call is owed again until it is acknowledged: a repeat changes nothing
			require.NoError(t, m.SessionClosed(ctx, hostRef))
			assert.Equal(t, w.Host.State, h.row("p.w1").Host.State)
			assert.Equal(t, 1, h.d.Saves(), "the repeat saves nothing again")
		})
	}
}

// A session's delete and purge destroy the host whatever it holds, asking no
// save, and say at Warn that work was destroyed, naming the workspace.
func TestADeleteDestroysAHostWithUnsavedWorkAndSaysSo(t *testing.T) {
	ctx := context.Background()
	h, m := savingWorld(t, withAuth())
	require.NoError(t, m.SessionDeleted(ctx, hostRef))
	assert.Equal(t, 0, h.d.Saves())
	assert.Empty(t, h.hosts(t))
	assert.Contains(t, h.logs.String(), "was destroyed with work on it that was not saved")
	assert.Contains(t, h.logs.String(), "p.w1")
	assert.NotContains(t, h.logs.String(), "work.txt")
}

// The crash after a save and before the host's destroy: the close asked again
// finds the host's end begun and its save done, and says saved, as it was.
func TestACloseRepeatedAfterTheDestroyFailedStillSaysSaved(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	h.prov.FailNext(provision.OpDestroy)
	_, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.Error(t, err, "the destroy that failed is the node's failure: the step is tried again")
	w := h.row("p.w1")
	require.Equal(t, coding.StateOpen, w.State, "the close did not finish")
	require.Equal(t, coding.HostLost, w.Host.State, "the host's end is begun")

	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	saved, _ := r.flag(t, "saved")
	assert.True(t, saved)
	_, present := r.flag(t, "unsaved")
	assert.False(t, present)
	assert.Equal(t, 1, h.d.Saves(), "the save was not asked twice")
	assert.Empty(t, h.hosts(t))
	assert.Equal(t, coding.HostClosed, h.row("p.w1").Host.State)
}

// Two nodes close the same workspace at once: the first is held in the host's destroy, after
// its save and the swap of the row; the second closes meanwhile, finds the save done and says so,
// and the host is destroyed with no second save and the row closed once.
func TestTwoNodesClosingTheSameWorkspaceAtOnceSaveItOnceWholeAndDestroyOneHost(t *testing.T) {
	h, _ := savingWorld(t, withAuth())
	gate := &destroyGate{Provisioner: h.prov, entered: make(chan struct{}), release: make(chan struct{})}
	d := h.deps("node-g")
	d.Provisioners = map[string]provision.Provisioner{provision.MemoryBackend: gate}
	d.Secrets = func(context.Context, domain.SecretContext, string) (string, error) {
		return daemontest.MadeUpGitToken, nil
	}
	a, err := coding.New(d)
	require.NoError(t, err)
	a.OpenOn(provision.MemoryBackend)
	b := h.nodeWithSecrets("node-b", daemontest.MadeUpGitToken)

	type out struct {
		r   reply
		err error
	}
	first := make(chan out, 1)
	go func() { r, err := h.call(a, "p.w1", coding.MethodClose, map[string]any{}); first <- out{r, err} }()
	<-gate.entered // saved, the row's end begun, the destroy held
	rb, err := h.call(b, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, rb.Error, "%+v", rb.Error)
	close(gate.release)
	ra := <-first
	require.NoError(t, ra.err)
	for _, r := range []reply{ra.r, rb} {
		require.Nil(t, r.Error, "%+v", r.Error)
		saved, _ := r.flag(t, "saved")
		assert.True(t, saved)
	}
	assert.Equal(t, 1, h.d.Saves(), "saved once")
	assert.Empty(t, h.hosts(t))
	assert.Equal(t, coding.HostClosed, h.row("p.w1").Host.State)
}

// A protected path and a hidden one together: the protected one is named, the hidden one counted, and
// the hidden one's name is in no reply, fact, row or log. A result whose counts do not add up (an older
// daemon, whose list may hold a hidden path) names nothing.
func TestAProtectedAndAHiddenPathLeftOutByASaveAreNamedAndCountedAndTheHiddenNameIsNowhere(t *testing.T) {
	h := newHostsOf(t, daemontest.Config{DenyRead: []string{"vault.txt"}})
	h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh"}
	m := h.nodeWithSecrets("node-a", daemontest.MadeUpGitToken)
	h.up(m, "p.w1")
	require.NoError(t, os.WriteFile(filepath.Join(h.d.Root(), "vault.txt"), []byte("SECRET=1\n"), 0o644))
	wf := filepath.Join(h.d.Root(), ".github", "workflows", "ci.yml")
	require.NoError(t, os.MkdirAll(filepath.Dir(wf), 0o755))
	require.NoError(t, os.WriteFile(wf, []byte("on: push\n"), 0o644))
	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.Contains(t, r.text(t), "1 protected path (.github/workflows/ci.yml (added))")
	assert.Contains(t, r.text(t), "1 hidden from reading, not named")
	assert.Equal(t, "2", string(r.Result["left_out_total"]))
	assert.Equal(t, "1", string(r.Result["left_out_hidden"]))
	for what, where := range map[string]string{"the reply": fmt.Sprint(r), "the fact": fmt.Sprint(r.Fact), "the row": fmt.Sprintf("%+v", h.row("p.w1")),
		"the logs": h.logs.String(), "the posts": fmt.Sprint(h.poster.seen())} {
		assert.NotContains(t, where, "vault.txt", what)
	}
}

func TestAResultWhoseCountsDoNotAddUpNamesNothing(t *testing.T) {
	l := coding.LeftOutOfSave("v0.13.0", control.SaveResult{LeftOutTotal: 1, LeftOutHidden: 0, LeftOut: []control.LeftOut{{Path: "a", Change: "added"}, {Path: "b", Change: "added"}}})
	assert.Empty(t, l.Names, "two listed of a total of one: an older daemon's list")
	assert.Equal(t, 1, l.Total)
	ok := coding.LeftOutOfSave("v0.13.0", control.SaveResult{LeftOutTotal: 3, LeftOutHidden: 1, LeftOut: []control.LeftOut{{Path: "a", Change: "added"}, {Path: "b", Change: "changed"}}})
	assert.Equal(t, []string{"a (added)", "b (changed)"}, ok.Names)
	assert.Equal(t, 1, ok.Hidden)
}

// A daemon that has not positively said it is Workspace v0.13.0 or later has its left-out paths
// counted and none named: an older daemon puts the paths the owner hides in `left_out` beside the
// protected ones, with no count, and no list that could hold one is named from. A dev build, a dryrun
// build and a version that cannot be read are as an older daemon. The hidden path's name is in no
// reply, fact, row, log or post, and a protected path is not named either.
func TestADaemonNotKnownToBeV013NamesNoLeftOutPath(t *testing.T) {
	for name, version := range map[string]string{
		"an older daemon (no engine_version)": daemontest.OlderDaemon,
		"a dev build":                         "dev",
		"a dryrun build":                      "dryrun-4f2a9c1",
		"a version that cannot be read":       "0.13",
		"a prerelease":                        "v0.13.0-rc1",
		"an older release":                    "v0.12.0",
	} {
		t.Run(name, func(t *testing.T) {
			h := newHostsOf(t, daemontest.Config{DenyRead: []string{"vault.txt"}, EngineVersion: version})
			h.set.s.Repos["app"] = coding.Repo{URL: gitRemote, Auth: "secret:gh"}
			m := h.nodeWithSecrets("node-a", daemontest.MadeUpGitToken)
			h.up(m, "p.w1")
			require.NoError(t, os.WriteFile(filepath.Join(h.d.Root(), "vault.txt"), []byte("SECRET=1\n"), 0o644))
			wf := filepath.Join(h.d.Root(), ".github", "workflows", "ci.yml")
			require.NoError(t, os.MkdirAll(filepath.Dir(wf), 0o755))
			require.NoError(t, os.WriteFile(wf, []byte("on: push\n"), 0o644))
			r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
			require.NoError(t, err)
			require.Nil(t, r.Error, "%+v", r.Error)
			unsaved, _ := r.flag(t, "unsaved")
			assert.True(t, unsaved)
			assert.Contains(t, r.text(t), "paths of a kind the host does not say, not named")
			for what, where := range map[string]string{"the reply": fmt.Sprint(r), "the fact": fmt.Sprint(r.Fact), "the row": fmt.Sprintf("%+v", h.row("p.w1")),
				"the logs": h.logs.String(), "the posts": fmt.Sprint(h.poster.seen())} {
				assert.NotContains(t, where, "vault.txt", what)
				assert.NotContains(t, where, "ci.yml", what)
			}
		})
	}
}

func TestOnlyAReleaseAtOrAboveV013NamesLeftOutPaths(t *testing.T) {
	res := control.SaveResult{LeftOutTotal: 1, LeftOut: []control.LeftOut{{Path: "a", Change: "added"}}}
	for version, named := range map[string]bool{"v0.13.0": true, "v0.13.2": true, "v0.14.0": true, "0.13.0": true, "v1.0.0": true,
		"v0.12.9": false, "v0.12.0": false, "": false, "dev": false, "dryrun-abc": false, "v0.13.0-rc1": false, "v0.13": false} {
		assert.Equal(t, named, len(coding.LeftOutOfSave(version, res).Names) == 1, "version %q", version)
	}
}
