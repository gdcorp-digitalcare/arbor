package daemontest

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// What the stand-in models of existing_branch: open. The setup says to open the
// branch the remote already has (what a save left there): the tree is placed
// at that branch's head, and the workspace
// tool says what it restored (`restored`: the branch, the commit, when it was
// made, and what a save never carries), as the daemon's does for a tree that
// opened at the head of a branch of the remote's. A remote with no branch of the
// name leaves the tree at its ref and says nothing was restored. Not modelled:
// `existing_branch: refuse` where the remote has the branch (the placement
// would fail `conflict.branch_exists`); the control status's `opened_from`.

// restoredBranch is a branch the remote has: its name, head and when it was made.
type restoredBranch struct {
	branch, head string
	at           time.Time
}

// remoteBranch is the stand-in's remote's branch of that name, nil when it has none.
func (d *Daemon) remoteBranch(branch string) *restoredBranch {
	if branch == "" || d.fx == nil {
		return nil
	}
	out, err := exec.Command("git", "-C", d.fx.Remote, "log", "-1", "--format=%H %ct", "refs/heads/"+branch).Output()
	if err != nil {
		return nil // no such branch
	}
	f := strings.Fields(string(out))
	if len(f) != 2 {
		return nil
	}
	secs, err := strconv.ParseInt(f[1], 10, 64)
	if err != nil {
		return nil
	}
	return &restoredBranch{branch: branch, head: f[0], at: time.Unix(secs, 0).UTC()}
}

// bringBranch makes the fixture's mirror hold the remote's branch, so that a new
// tree may begin on it: the trees the mirror forgets (a volume that is gone) are
// pruned, and the branch fetched to the remote's head.
//
// The tree's branch is the workspace's own (d.ctl.Branch()), whichever ref it began from: a save
// ref's head is fetched as the branch, so the tree stands on its branch at the saved commit.
func (d *Daemon) bringBranch(r *restoredBranch) error {
	mirror := d.fx.Git.MirrorPath(d.fx.Remote)
	for _, args := range [][]string{
		{"worktree", "prune"},
		{"fetch", "--quiet", d.fx.Remote, "+refs/heads/" + r.branch + ":refs/heads/" + d.ctl.Branch()},
	} {
		if out, err := exec.Command("git", append([]string{"-C", mirror}, args...)...).CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// restoredOpenedFrom is the status's opened_from of a restored tree: save_branch where it began from
// the save ref, remote_branch where from the branch.
func restoredOpenedFrom(from, saveBranch string) string {
	if saveBranch != "" && from == saveBranch {
		return "save_branch"
	}
	return "remote_branch"
}
