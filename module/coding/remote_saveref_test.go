package coding_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
)

// A save on a backend that keeps no disk goes to a ref of its own (coding.SaveBranchOf), never the
// workspace's branch: only an approved push writes the branch (Workspace v0.13.4,
// docs/decisions/2026-12-19-decision-save-branch.md).

func TestSaveBranchOfIsOneRuleBesideBranchOf(t *testing.T) {
	session, name := hostRef.ID, "Repo Name"
	save := coding.SaveBranchOf(session, name)
	assert.Equal(t, "arbor/save/"+coding.ShortID(session)+"/repo-name", save)
	assert.NotEqual(t, coding.BranchOf(session, name), save, "the save ref is never the branch")
	assert.Equal(t, save, coding.SaveBranchOf(session, name), "the same on every send")
	assert.NotEqual(t, save, coding.SaveBranchOf(session, "other"))
	assert.Equal(t, "arbor/save/"+coding.ShortID(session)+"/workspace", coding.SaveBranchOf(session, ""))
}

func (h *hostWorld) refExists(ref string) bool {
	h.t.Helper()
	return strings.TrimSpace(h.d.RemoteGit("branch", "--list", ref)) != ""
}

// A close of a workspace on a backend that keeps no disk saves it to the save ref and writes no branch.
func TestACloseOnABackendThatKeepsNoDiskWritesTheSaveRefAndNotTheBranch(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	w := h.row("p.w1")
	save := coding.SaveBranchOf(w.Session, w.Name)
	require.NotEqual(t, w.Branch, save)
	assert.Equal(t, save, h.d.Control().SaveBranch(), "the setup named the save ref")

	r, err := h.call(m, "p.w1", coding.MethodClose, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.False(t, h.refExists(w.Branch), "no branch is written without an approved push")
	assert.True(t, h.refExists(save), "the save ref holds the work")
	assert.Contains(t, h.d.RemoteGit("show", save+":work.txt"), "work")
}

// The idle stop is the same: the work is on the save ref, the branch is not there.
func TestAnIdleStopOnABackendThatKeepsNoDiskWritesTheSaveRefAndNotTheBranch(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	w := h.row("p.w1")
	save := coding.SaveBranchOf(w.Session, w.Name)
	h.idle(m)
	assert.Equal(t, coding.HostStopped, h.row("p.w1").Host.State)
	assert.False(t, h.refExists(w.Branch))
	assert.Contains(t, h.d.RemoteGit("show", save+":work.txt"), "work")
}

// A host built again begins from the save ref, and the agent is told which ref, at what commit, and that
// a save is not the branch.
func TestAHostBuiltAgainRestoresFromTheSaveRefAndTheNoticeNamesIt(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	w0 := h.row("p.w1")
	save := coding.SaveBranchOf(w0.Session, w0.Name)
	h.idle(m)
	head := strings.TrimSpace(h.d.RemoteGit("rev-parse", "refs/heads/"+save))
	h.d.RestartLosingTree()

	w := h.rebuild(m)
	_, text := h.noticeText(m, w)
	assert.Contains(t, text, "the save "+save)
	assert.Contains(t, text, head[:7])
	assert.Contains(t, text, "not reviewed work")
	assert.Contains(t, text, "not the branch")
	assert.False(t, h.refExists(w.Branch), "rebuilding writes no branch")
	read, err := h.callAs(m, "p.w1", "rd", "read", map[string]any{"path": "work.txt"})
	require.NoError(t, err)
	require.Nil(t, read.Error, "%+v", read.Error)
	assert.Contains(t, read.text(t), "work")
}

// An approved push still writes the branch, and the save ref follows it.
func TestAPushOnABackendThatKeepsNoDiskWritesTheBranchAndTheSaveRefFollows(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	w := h.row("p.w1")
	save := coding.SaveBranchOf(w.Session, w.Name)
	c, err := h.callAs(m, "p.w1", "c1", "commit", map[string]any{"message": "to push"})
	require.NoError(t, err)
	require.Nil(t, c.Error, "%+v", c.Error)
	r, err := h.callAs(m, "p.w1", "push-1", "push", map[string]any{})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	head := strings.TrimSpace(h.d.Git("rev-parse", "HEAD"))
	assert.Equal(t, head, strings.TrimSpace(h.d.RemoteGit("rev-parse", "refs/heads/"+w.Branch)), "the push wrote the branch")
	assert.Equal(t, head, strings.TrimSpace(h.d.RemoteGit("rev-parse", "refs/heads/"+save)), "the save ref follows the push")
}

// A backend that keeps its disk sends no save ref, and a save writes the branch as before.
func TestABackendThatKeepsItsDiskSendsNoSaveRefAndItsSaveWritesTheBranch(t *testing.T) {
	h, m := savingWorld(t, withAuth())
	w := h.row("p.w1")
	_, has := h.d.Control().Spec()["save_branch"]
	assert.False(t, has, "the setup carries no save_branch")
	h.idle(m)
	assert.Contains(t, h.d.RemoteGit("show", w.Branch+":work.txt"), "work")
}
