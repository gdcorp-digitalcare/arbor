package daemontest_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/daemontest"
)

// savable is a ready stand-in with a file written and not committed, and the
// client of its control routes.
func savable(t *testing.T) (*daemontest.Daemon, *control.Client, time.Time) {
	t.Helper()
	return savableWith(t, daemontest.Config{})
}

func savableWith(t *testing.T, cfg daemontest.Config) (*daemontest.Daemon, *control.Client, time.Time) {
	t.Helper()
	d, r, clock := pushed(t, cfg)
	ok(t, r, "write", map[string]any{"path": "unsaved.txt", "content": "work\n"}, nil)
	return d, controlOf(t, d, token), clock.Now()
}

func pushCredential(now time.Time, tok string) *control.Credential {
	return &control.Credential{Remote: pushRemote, Token: tok, Operations: []string{control.OpPush}, ExpiresAt: now.Add(time.Hour)}
}

// A save is the engine's own: the tree's work is committed and the branch is on
// the stand-in's remote at the head the result names, and the result says
// what a save never carries.
func TestASaveCommitsTheTreeAndPushesTheBranch(t *testing.T) {
	d, c, now := savable(t)
	res, err := c.Save(context.Background(), control.SaveRequest{Reason: "the host is stopping", Credential: pushCredential(now, daemontest.MadeUpGitToken)})
	require.NoError(t, err)
	assert.True(t, res.Saved)
	assert.True(t, res.BranchSaved)
	assert.True(t, res.Checkpoint)
	assert.True(t, res.Pushed)
	assert.Equal(t, strings.TrimSpace(d.Git("rev-parse", "HEAD")), res.Head)
	assert.Equal(t, res.Head, strings.TrimSpace(d.RemoteGit("rev-parse", res.Branch)))
	assert.Contains(t, d.RemoteGit("show", res.Branch+":unsaved.txt"), "work")
	assert.Contains(t, d.RemoteGit("log", "-1", "--format=%s", res.Branch), "the host is stopping")
	assert.Empty(t, res.LeftOut)
	joined := strings.Join(res.NotSaved, "\n")
	assert.Contains(t, joined, "ignored files")
	assert.Contains(t, joined, "processes that are running")
	assert.Equal(t, 1, d.Saves())

	again, err := c.Save(context.Background(), control.SaveRequest{Credential: pushCredential(now, daemontest.MadeUpGitToken)})
	require.NoError(t, err)
	assert.True(t, again.Saved, "a clean tree already on the remote is saved")
	assert.False(t, again.Checkpoint)
	assert.False(t, again.Pushed)
}

// A protected path is left out and named, and the save says it is not the whole.
func TestASaveLeavesAProtectedPathOutAndSaysSo(t *testing.T) {
	d, c, now := savable(t)
	path := filepath.Join(d.Root(), ".github", "workflows", "ci.yml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("on: push\n"), 0o644))
	res, err := c.Save(context.Background(), control.SaveRequest{Credential: pushCredential(now, daemontest.MadeUpGitToken)})
	require.NoError(t, err)
	assert.True(t, res.BranchSaved)
	assert.False(t, res.Saved)
	require.Len(t, res.LeftOut, 1)
	assert.Equal(t, ".github/workflows/ci.yml", res.LeftOut[0].Path)
	assert.Equal(t, 1, res.LeftOutTotal)
	assert.Contains(t, d.RemoteGit("show", res.Branch+":unsaved.txt"), "work")
	assert.NotContains(t, d.RemoteGit("ls-tree", "-r", "--name-only", res.Branch), ".github")
}

// Without a credential the remote's ask is refused and the commit is kept;
// a credential that has ended, or is for another remote, is refused before git runs.
func TestASaveWithoutAGoodCredentialIsRefusedAndTheCommitIsKept(t *testing.T) {
	d, c, now := savable(t)
	res, err := c.Save(context.Background(), control.SaveRequest{})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "needs.credential"), "%v", err)
	assert.True(t, res.Checkpoint, "the local commit is kept and the result says so")
	assert.False(t, res.Pushed)
	assert.NotEmpty(t, res.Head)

	_, err = c.Save(context.Background(), control.SaveRequest{Credential: pushCredential(now, "a-token-the-remote-refuses")})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "needs.credential"), "%v", err)
	assert.NotContains(t, err.Error(), "a-token-the-remote-refuses", "the token is in no refusal")

	other := pushCredential(now, daemontest.MadeUpGitToken)
	other.Remote = "https://example.test/another.git"
	_, err = c.Save(context.Background(), control.SaveRequest{Credential: other})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Equal(t, 3, d.Saves())
}

// A save the test made fail answers its refusal and does nothing.
func TestFailNextSaveAnswersTheRefusalOnce(t *testing.T) {
	d, c, now := savable(t)
	d.FailNextSave(daemontest.Refusal{Code: "unavailable.remote", Reason: "the remote could not be reached", Now: "nothing was sent", Next: "send it again", Retry: "yes"})
	_, err := c.Save(context.Background(), control.SaveRequest{Credential: pushCredential(now, daemontest.MadeUpGitToken)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable.remote"), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	res, err := c.Save(context.Background(), control.SaveRequest{Credential: pushCredential(now, daemontest.MadeUpGitToken)})
	require.NoError(t, err)
	assert.True(t, res.Saved)
}

// The save's result is Workspace v0.13.0's: a protected path is named in `left_out`, a path the owner
// hides from reading is counted in `left_out_hidden` and named nowhere, and the total is both.
func TestTheSavesResultNamesAProtectedPathAndOnlyCountsAHiddenOne(t *testing.T) {
	d, c, now := savableWith(t, daemontest.Config{DenyRead: []string{"vault.txt"}})
	cred := pushCredential(now, daemontest.MadeUpGitToken)
	require.NoError(t, os.WriteFile(filepath.Join(d.Root(), "vault.txt"), []byte("SECRET=1\n"), 0o644))
	res, err := c.Save(context.Background(), control.SaveRequest{Credential: cred})
	require.NoError(t, err)
	assert.False(t, res.Saved)
	assert.Empty(t, res.LeftOut, "a hidden path is not listed")
	assert.Equal(t, 1, res.LeftOutHidden)
	assert.Equal(t, 1, res.LeftOutTotal)
	assert.NotContains(t, strings.Join(res.NotSaved, "\n"), "vault.txt", "nor in the words")

	wf := filepath.Join(d.Root(), ".github", "workflows", "ci.yml")
	require.NoError(t, os.MkdirAll(filepath.Dir(wf), 0o755))
	require.NoError(t, os.WriteFile(wf, []byte("on: push\n"), 0o644))
	res, err = c.Save(context.Background(), control.SaveRequest{Credential: cred})
	require.NoError(t, err)
	require.Len(t, res.LeftOut, 1, "both together: the protected path is listed")
	assert.Equal(t, ".github/workflows/ci.yml", res.LeftOut[0].Path)
	assert.Equal(t, 1, res.LeftOutHidden)
	assert.Equal(t, 2, res.LeftOutTotal)
	assert.NotContains(t, strings.Join(res.NotSaved, "\n"), "vault.txt")
}

// A daemon that takes no caller's credential refuses a save that carries one, as the real one does.
func TestADaemonWithNoCallerCredentialRefusesASavesCredential(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token, NoCallerCredential: true})
	_, err := controlOf(t, d, token).Setup(context.Background(), specOf(""))
	require.NoError(t, err)
	d.Control().Advance()
	d.Control().Advance()
	_, err = controlOf(t, d, token).Save(context.Background(), control.SaveRequest{Credential: pushCredential(time.Now(), daemontest.MadeUpGitToken)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
}
