package daemontest_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools/mcp"
)

const pushRemote = "https://example.test/r.git"

// pushed is a stand-in set up as a node sets one up (a spec naming the remote), ready, with a commit to push.
func pushed(t *testing.T, cfg daemontest.Config) (*daemontest.Daemon, *mcp.Remote, *memory.Clock) {
	t.Helper()
	clock := memory.NewClock(t0)
	cfg.Token, cfg.Clock = token, clock
	d := daemontest.New(t, cfg)
	_, err := controlOf(t, d, token).Setup(context.Background(), specOf(""))
	require.NoError(t, err)
	d.Control().Advance()
	d.Control().Advance()
	r := dial(t, d, "")
	ok(t, r, "write", map[string]any{"path": "pushed.txt", "content": "pushed\n"}, nil)
	ok(t, r, "git_commit", map[string]any{"message": "to push"}, nil)
	return d, r, clock
}

func credential(token string, at time.Time, ops ...string) map[string]any {
	list := make([]any, len(ops))
	for i, o := range ops {
		list[i] = o
	}
	return map[string]any{"remote": pushRemote, "token": token, "operations": list, "expires_at": at.Format(time.RFC3339)}
}

// git_push is served for real: the tree's branch lands in the bare repository the stand-in owns, with the
// credential the call carried and no other, and a call id seen before is answered, not pushed again.
func TestGitPushPushesToTheStandInsOwnRemote(t *testing.T) {
	d, r, clock := pushed(t, daemontest.Config{})
	assert.Contains(t, d.ToolNames(), "git_push")
	assert.NotContains(t, d.ToolNames(), "git_fetch", "git_fetch is not modelled")
	head := strings.TrimSpace(d.Git("rev-parse", "HEAD"))

	res := ok(t, r, "git_push", map[string]any{}, map[string]any{
		daemontest.CallKey:       "push-1",
		daemontest.CredentialKey: credential(daemontest.MadeUpGitToken, clock.Now().Add(time.Hour), "git_push"),
	})
	assert.Equal(t, true, res["pushed"])
	assert.Equal(t, head, res["head"])
	assert.Equal(t, head, strings.TrimSpace(d.RemoteGit("rev-parse", "arbor/s_1/api")), "the branch is on the remote")
	assert.Contains(t, d.RemoteGit("show", "arbor/s_1/api:pushed.txt"), "pushed")

	// the same call id again: answered from memory, as the daemon does
	again := call(t, r, "git_push", map[string]any{}, map[string]any{
		daemontest.CallKey:       "push-1",
		daemontest.CredentialKey: credential(daemontest.MadeUpGitToken, clock.Now().Add(time.Hour), "git_push"),
	})
	require.False(t, again.IsError, again.Text)
	assert.Contains(t, fmt.Sprint(again.Meta[daemontest.RepeatedKey]), "true")
}

// The credential is judged as the daemon judges it, before any git runs.
func TestGitPushJudgesTheCredentialAsTheDaemonDoes(t *testing.T) {
	d, r, clock := pushed(t, daemontest.Config{})
	now := clock.Now()
	good := func() map[string]any { return credential(daemontest.MadeUpGitToken, now.Add(time.Hour), "git_push") }

	// none: the remote asks, and the call carried none
	ref := refused(t, r, "git_push", map[string]any{}, nil, "needs.credential")
	assert.Equal(t, "no", ref.Retry)
	assert.Empty(t, strings.TrimSpace(d.RemoteGit("branch", "--list", "arbor/*")), "nothing was pushed")

	wrongRemote := good()
	wrongRemote["remote"] = "https://other.example.test/r.git"
	refused(t, r, "git_push", map[string]any{}, map[string]any{daemontest.CredentialKey: wrongRemote}, "req.invalid.params")

	fetchOnly := credential(daemontest.MadeUpGitToken, now.Add(time.Hour), "git_fetch")
	refused(t, r, "git_push", map[string]any{}, map[string]any{daemontest.CredentialKey: fetchOnly}, "req.invalid.params")

	refused(t, r, "git_push", map[string]any{}, map[string]any{daemontest.CredentialKey: credential(daemontest.MadeUpGitToken, now.Add(-time.Minute), "git_push")}, "unavailable.credential")
	refused(t, r, "git_push", map[string]any{}, map[string]any{daemontest.CredentialKey: credential(daemontest.MadeUpGitToken, now.Add(3*time.Hour), "git_push")}, "req.invalid.params")

	// a token the remote does not take is the remote's refusal, and the token is nowhere in the answer
	bad := "ghs_NOTTHETOKEN-0000000000000000000000000000"
	res := call(t, r, "git_push", map[string]any{}, map[string]any{daemontest.CredentialKey: credential(bad, now.Add(time.Hour), "git_push")})
	assert.True(t, res.IsError, res.Text)
	assert.NotContains(t, res.Text, bad)
	assert.Empty(t, strings.TrimSpace(d.RemoteGit("branch", "--list", "arbor/*")), "nothing was pushed")
}

// A setup that forbids pushing has no git_push, and its call is the loud refusal of what is not modelled.
func TestGitPushIsNotServedWhereTheSetupForbidsIt(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token, ExpectNotModelled: true})
	spec := specOf("")
	spec.Push = "none"
	_, err := controlOf(t, d, token).Setup(context.Background(), spec)
	require.NoError(t, err)
	d.Control().Advance()
	d.Control().Advance()
	assert.NotContains(t, d.ToolNames(), "git_push")
}

// git_fetch stays loud: the engine could do it, the stand-in does not model it.
func TestGitFetchIsStillNotModelled(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token, ExpectNotModelled: true})
	_, err := controlOf(t, d, token).Setup(context.Background(), specOf(""))
	require.NoError(t, err)
	d.Control().Advance()
	d.Control().Advance()
	res := call(t, dial(t, d, ""), "git_fetch", map[string]any{}, nil)
	ref, isRefusal := res.Refusal()
	require.True(t, isRefusal, res.Text)
	assert.Equal(t, "internal.not_modelled", ref.Code)
}

// With HoldCommands the daemon holds what its rules hold, and says nobody can approve it.
func TestHoldCommandsHoldsADestructiveCommand(t *testing.T) {
	_, r := ready(t, daemontest.Config{HoldCommands: true})
	ref := refused(t, r, "shell", map[string]any{"command": "rm -rf /tmp/never"}, nil, "needs.approval")
	assert.Contains(t, ref.Now, "nobody can approve")
}

// By default the daemon runs what it is sent: the node judged.
func TestTheStandInRunsAHeldCommandByDefault(t *testing.T) {
	_, r := ready(t, daemontest.Config{})
	res := call(t, r, "shell", map[string]any{"command": "git push --dry-run origin HEAD"}, nil)
	require.False(t, res.IsError, res.Text)
}

// The stand-in's git is hermetic: a developer's git configuration (a credential helper, a URL rewrite), the
// global files and the network are not reached by a push, which goes to the loopback listener alone.
func TestThePushIsHermetic(t *testing.T) {
	home := t.TempDir()
	marker := filepath.Join(home, "helper-ran")
	cfg := "[credential]\n\thelper = !touch " + marker + "\n[url \"http://203.0.113.1/\"]\n\tinsteadOf = http://127.0.0.1:\n"
	require.NoError(t, os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(cfg), 0o644))
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", filepath.Join(home, ".gitconfig"))

	d, r, clock := pushed(t, daemontest.Config{})
	res := ok(t, r, "git_push", map[string]any{}, map[string]any{daemontest.CredentialKey: credential(daemontest.MadeUpGitToken, clock.Now().Add(time.Hour), "git_push")})
	assert.Equal(t, true, res["pushed"])
	assert.NoFileExists(t, marker, "no credential helper of the developer's ran")
	saw := d.GitServerSaw()
	require.NotEmpty(t, saw)
	assert.NotEmpty(t, d.RemoteGit("rev-parse", "arbor/s_1/api"), "it reached the loopback listener, not the rewritten address")
}
