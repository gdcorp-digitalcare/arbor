package remote_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/workspace/engine"
)

func TestStatusIsTheEnginesBranchHeadAndFiles(t *testing.T) {
	d := script(t, "status_dirty")
	r, err := do(t, d, "status", nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "arbor/s1/work", res["branch"])
	assert.Equal(t, "0123456789abcdef0123456789abcdef01234567", res["head"])
	assert.Equal(t, true, res["dirty"])
	files := res["files"].([]any)
	require.Len(t, files, 3)
	assert.Equal(t, map[string]any{"path": "b.txt", "state": "renamed", "from": "a.txt"}, files[2])
	assert.Equal(t, "on arbor/s1/work at 0123456789ab\nmodified src/app.go\nuntracked new.txt\nrenamed b.txt", res["text"])
	assert.Equal(t, "0123456789abcdef0123456789abcdef01234567", r.State.Head)
	require.NotNil(t, r.State.Dirty)
	assert.True(t, *r.State.Dirty)
}

func TestACleanStatusAndAPagedOne(t *testing.T) {
	r, err := do(t, script(t, "status_clean"), "status", nil)
	require.NoError(t, err)
	assert.Equal(t, "on main at fedcba987654, the tree is clean", result(t, r)["text"])
	assert.False(t, *r.State.Dirty)

	d := script(t, "status_page_1", "status_page_2")
	r, err = do(t, d, "status", nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{"cursor":"s1"}`, d.argsOf(1))
	assert.Len(t, result(t, r)["files"], 2)
}

func TestDiffIsTheEnginesTextWithTheWholeDiffsCounts(t *testing.T) {
	d := script(t, "diff_ok")
	r, err := do(t, d, "diff", map[string]any{"ref": "HEAD~1", "path": "x"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"from":"HEAD~1","path":"x"}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1,2 @@\n-old\n+new\n+more\n", res["text"])
	assert.Equal(t, "2", num(res["added"]))
	assert.Equal(t, "1", num(res["removed"]))
	assert.NotContains(t, res, "diff_truncated")

	r, err = do(t, script(t, "diff_empty"), "diff", nil)
	require.NoError(t, err)
	assert.Equal(t, "no changes", result(t, r)["text"])

	_, err = do(t, script(t, "diff_bad_ref"), "diff", map[string]any{"ref": "nosuch"})
	requireCode(t, err, "not_found.ref", false)
}

func TestADiffPastTheInlineLimitIsCutAndSaysWhatToNarrowBy(t *testing.T) {
	d := script(t, "diff_cut", "diff_cut_2")
	r, err := do(t, d, "diff", nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{"offset":2001}`, d.argsOf(1))
	assert.NotContains(t, result(t, r), "diff_truncated") // two short pages: all of it

	// a page of more than the inline limit
	long := strings.Repeat("+x\n", engine.MaxInlineDiff)
	big := &fake{t: t}
	big.then(step{tool: "git_diff", res: remote.Result{Text: fmt.Sprintf("from: abc\nto: working tree\nfiles: 1\ninsertions: %d\ndeletions: 0\ntotal_lines: %d\ncut: false\n---\n%s", engine.MaxInlineDiff, engine.MaxInlineDiff, long)}})
	r, err = do(t, big, "diff", nil)
	require.NoError(t, err)
	res := result(t, r)
	assert.Equal(t, true, res["diff_truncated"])
	contains(t, res["text"], "the first 65536 bytes are shown: narrow it with path")
	assert.Equal(t, fmt.Sprint(engine.MaxInlineDiff), num(res["added"]))
}

func TestLogIsTheEnginesCommitList(t *testing.T) {
	d := script(t, "log_ok")
	r, err := do(t, d, "log", map[string]any{"limit": 2})
	require.NoError(t, err)
	assert.JSONEq(t, `{"limit":2}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, "0123456789ab 2026-12-15 09:30 add the engine (Ada Lovelace)\n111111111111 2026-12-14 08:00 start (bot)", res["text"])
	commits := res["commits"].([]any)
	assert.Equal(t, map[string]any{"hash": "0123456789abcdef0123456789abcdef01234567", "author": "Ada Lovelace", "email": "ada@example.org", "at": "2026-12-15T09:30:00Z", "subject": "add the engine"}, commits[0])
}

func TestCommitIsTheEnginesResultFactAndHead(t *testing.T) {
	d := script(t, "commit_ok", "status_after_commit")
	r, err := do(t, d, "commit", map[string]any{"message": "fix it", "paths": []string{"src/app.go"}, "at": "0123"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"message":"fix it","paths":["src/app.go"]}`, d.argsOf(0))
	res := result(t, r)
	assert.Equal(t, true, res["committed"])
	assert.Equal(t, "abcdef0123456789abcdef0123456789abcdef01", res["hash"])
	assert.Equal(t, "committed abcdef012345 on arbor/s1/work", res["text"])
	f := body(t, r.Fact)
	assert.Equal(t, engine.FactCommit, r.Fact.Kind)
	assert.Equal(t, "fix it", f["message"])
	assert.Equal(t, []any{"src/app.go"}, f["paths"])
	// where the tree stands after it is read, not guessed
	assert.Equal(t, "abcdef0123456789abcdef0123456789abcdef01", r.State.Head)
	require.NotNil(t, r.State.Dirty)
	assert.False(t, *r.State.Dirty)
}

// A checkout is the host's git_reset: the engine's own operation, its result the actor's checkout reply and fact, the
// head and whether the tree is dirty from what the host says, the call id riding on it.
func TestCheckoutIsTheHostsResetAndTheEnginesReply(t *testing.T) {
	d := script(t, "reset_checkpointed", "status_after_commit")
	r, err := do(t, d, "checkout", map[string]any{"ref": "111111111111"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"ref":"111111111111"}`, d.argsOf(0))
	assert.JSONEq(t, `"call-1"`, string(d.Calls[0].Meta[remote.MetaCall]))
	assert.Equal(t, "git_reset", d.Calls[0].Tool)
	res := result(t, r)
	assert.Equal(t, "the tree is at 111111111111 on arbor/s1/work; the dirty tree was committed first as checkpoint cccccccccccc", res["text"])
	assert.Equal(t, "cccccccccccc0123456789abcdef0123456789ab", res["checkpoint"])
	require.NotNil(t, r.Fact)
	assert.Equal(t, engine.FactCheckout, r.Fact.Kind)
	assert.Equal(t, "111111111111", body(t, r.Fact)["ref"])
	assert.Equal(t, "111111111111aaaaaaaaaaaaaaaaaaaaaaaaaaaa", res["head"], "the head the host moved the branch to")
	assert.Equal(t, "abcdef0123456789abcdef0123456789abcdef01", r.State.Head, "where the tree stands is the standing read's")
	assert.True(t, r.State.ClearShown)
}

func TestACheckoutThatMovedTheBranchSaysWhereTheOldCommitsAre(t *testing.T) {
	r, err := do(t, script(t, "reset_ok", "status_after_commit"), "checkout", map[string]any{"ref": "111111111111"})
	require.NoError(t, err)
	assert.Equal(t, "refs/workspace/saved/arbor/s1/work/abcdef012345", body(t, r.Fact)["saved"])
	require.NotNil(t, r.State.Dirty)
	assert.False(t, *r.State.Dirty)
}

func TestACheckoutWithNoRefIsRefusedBeforeItIsSent(t *testing.T) {
	d := script(t)
	_, err := do(t, d, "checkout", map[string]any{"ref": " "})
	requireCode(t, err, "req.invalid", false)
	assert.Empty(t, d.Calls)
}

func TestACommitWithNothingToCommitIsAResultNotARefusal(t *testing.T) {
	r, err := do(t, script(t, "commit_nothing", "status_after_commit"), "commit", map[string]any{"message": "x"})
	require.NoError(t, err)
	assert.Equal(t, false, result(t, r)["committed"])
	assert.Nil(t, r.Fact)
	assert.Equal(t, "abcdef0123456789abcdef0123456789abcdef01", r.State.Head)
}

// A commit sent again after the host forgot it (a restart loses the ids of
// commits) finds nothing to commit and a head that is not the one the actor
// recorded: if the newest commit is this one's message, it is answered as the
// first time was.
func TestARepeatedCommitIsAnsweredAsTheFirstWasUsingAt(t *testing.T) {
	d := script(t, "commit_nothing", "log_ok", "status_after_commit")
	r, err := do(t, d, "commit", map[string]any{"message": "add the engine\n\nwhy", "at": "00000000"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"limit":1}`, d.argsOf(1))
	assert.Equal(t, true, result(t, r)["committed"])
	assert.Equal(t, "abcdef0123456789abcdef0123456789abcdef01", result(t, r)["hash"])
	require.NotNil(t, r.Fact)
	assert.Equal(t, engine.FactCommit, r.Fact.Kind)
	assert.Equal(t, "add the engine\n\nwhy", body(t, r.Fact)["message"])

	// another message at the newest commit, or no at, or the head still at it: nothing was committed
	for name, args := range map[string]map[string]any{
		"another message": {"message": "something else", "at": "00000000"},
		"head unmoved":    {"message": "add the engine", "at": "abcdef0123456789abcdef0123456789abcdef01"},
		"no at":           {"message": "add the engine"},
	} {
		steps := []string{"commit_nothing"}
		if name == "another message" {
			steps = append(steps, "log_ok")
		}
		r, err = do(t, script(t, steps...), "commit", args)
		require.NoError(t, err, name)
		assert.Equal(t, false, result(t, r)["committed"], name)
		assert.Nil(t, r.Fact, name)
	}
}

func TestACommitOfAProtectedPathIsRefusedWithItsDetails(t *testing.T) {
	_, err := do(t, script(t, "commit_protected"), "commit", map[string]any{"message": "x"})
	e := requireCode(t, err, "auth.forbidden.write", false)
	assert.Equal(t, "commit the other files by naming them in paths", detail(e, "next"))
	contains(t, detail(e, "details"), "protected_paths", ".github/workflows/ci.yml")
	_, err = do(t, script(t), "commit", map[string]any{"message": ""})
	requireCode(t, err, "req.invalid", false)
}

func TestPushSendsTheCredentialInMetaAloneAndTellsWhatItPushed(t *testing.T) {
	cred := credential()
	d := script(t, "push_ok")
	r, err := doWith(t, d, remote.Request{Call: engine.Call{ID: "call-9"}, Op: "push", Credential: cred})
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, d.argsOf(0))
	var env map[string]any
	require.NoError(t, json.Unmarshal(d.Calls[0].Meta[remote.MetaCredential], &env))
	assert.Equal(t, map[string]any{"remote": "https://git.example.org/o/r.git", "token": "ghs_SECRETTOKEN123", "operations": []any{"git_push"}, "expires_at": "2026-12-16T11:00:00Z"}, env)
	assert.JSONEq(t, `"call-9"`, string(d.Calls[0].Meta[remote.MetaCall]))
	res := result(t, r)
	assert.Equal(t, "pushed arbor/s1/work at abcdef012345", res["text"])
	assert.Equal(t, engine.FactPush, r.Fact.Kind)
	assert.Equal(t, "abcdef0123456789abcdef0123456789abcdef01", body(t, r.Fact)["head"])
	// never in a reply
	assert.NotContains(t, string(r.Result)+string(r.Fact.Body), "ghs_")

	r, err = doWith(t, script(t, "push_already"), remote.Request{Call: engine.Call{ID: "call-10"}, Op: "push", Credential: cred})
	require.NoError(t, err)
	assert.Equal(t, "arbor/s1/work is at abcdef012345 on the remote already", result(t, r)["text"])
}

func TestPushWithNoCredentialSendsNoneAndTheHostsRefusalIsTheAnswer(t *testing.T) {
	d := script(t, "push_needs_credential")
	_, err := doWith(t, d, remote.Request{Call: engine.Call{ID: "c"}, Op: "push"})
	requireCode(t, err, "needs.credential", false)
	assert.NotContains(t, d.Calls[0].Meta, remote.MetaCredential)
}

func TestPushRefusalsKeepTheirCodesAndRetryHints(t *testing.T) {
	_, err := do(t, script(t, "push_diverged"), "push", nil)
	requireCode(t, err, "conflict.git", false)
	e := requireCode(t, err, "conflict.git", false)
	assert.NotEmpty(t, detail(e, "now"))
	// a host's retry yes is a hint for the agent, never a retry of the step
	_, err = do(t, script(t, "push_remote_down"), "push", nil)
	e = requireCode(t, err, "unavailable.remote", false)
	assert.Equal(t, "yes", detailValue(e, "retry"))
	contains(t, e.Reason, "Next: call ws_push again shortly")
	for _, name := range []string{"push_needs_credential"} {
		_, err = do(t, script(t, name), "push", nil)
		requireCode(t, err, "needs.credential", false)
	}
}

// A transport failure before any answer keeps the code of the caller that
// made it, and a context that ends ends the call.
func TestTransportFailuresKeepTheirCodes(t *testing.T) {
	down := domain.New("unavailable.workspace_host", "the workspace host is not ready").WithRetryable(true)
	refused := domain.New("auth.forbidden.workspace_host", "the host refused the token")
	for _, e := range []*domain.Error{down, refused} {
		d := (&fake{t: t}).then(step{tool: "read", err: e})
		_, err := do(t, d, "read", map[string]any{"path": "a"})
		got := requireCode(t, err, e.Code, e.Retryable)
		assert.Equal(t, e.Reason, got.Reason)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := remote.New(script(t)).Do(ctx, remote.Request{Op: "read", Args: asJSON(map[string]any{"path": "a"})})
	require.ErrorIs(t, err, context.Canceled)
}

// A host that does not list a tool answers the protocol's own error: it is the
// host at fault, naming the tool, and never a retry of the step.
func TestAToolTheHostDoesNotListIsNamed(t *testing.T) {
	protocol := domain.New(remote.CodeHostFault, "the workspace host refused the call: unknown tool")
	d := (&fake{t: t}).then(step{tool: "outline", err: protocol})
	_, err := do(t, d, "outline", nil)
	e := requireCode(t, err, remote.CodeHostFault, false)
	assert.Equal(t, "outline", detailValue(e, "tool"))
}

func TestAHostThatAnswersOutOfItsContractIsAFaultNotAnEmptyResult(t *testing.T) {
	d := (&fake{t: t}).then(step{tool: "git_status", res: remote.Result{Structured: json.RawMessage(`{"files":"many"}`), Text: `{"files":"many"}`}})
	_, err := do(t, d, "status", nil)
	requireCode(t, err, remote.CodeHostFault, false)
	d = (&fake{t: t}).then(step{tool: "read", res: remote.Result{Text: "no header at all"}})
	_, err = do(t, d, "read", map[string]any{"path": "a"})
	requireCode(t, err, remote.CodeHostFault, false)
}
