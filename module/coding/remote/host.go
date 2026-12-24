package remote

import (
	"context"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
)

// HostInfo is what the daemon's workspace tool says that the node holds a
// placement to: the tools it lists and its one repository.
type HostInfo struct {
	// Tools are the tools the daemon lists.
	Tools []string
	// Remote is the repository's remote the daemon holds, Push whether it may
	// push to it, Branch and Head where the tree stands.
	Remote, Branch, Head string
	Push                 bool
	// Repositories is how many repositories the answer lists.
	Repositories int
	// Restored is, of a tree that opened at the head of a branch the remote
	// already had (a host built again from what a save pushed), where from
	// and what a save never carries; nil where the tree began at its ref.
	Restored *Restored
}

// Restored is the daemon's report of a tree built again from a saved branch.
type Restored struct {
	// From is the branch, At the commit the tree opened at, SavedAt when that
	// commit was made (the zero time when the daemon's answer had none that read).
	From, At string
	SavedAt  time.Time
	// NotRestored is what a save never carries, in the daemon's words: ignored
	// files, the snapshots, running processes and their output, the record of
	// answered call ids.
	NotRestored []string
}

// Workspace reads the daemon's workspace tool: the first read of a host that
// is ready, before the workspace is said to be open.
func (c *Client) Workspace(ctx context.Context) (HostInfo, error) {
	r := &run{c: c, ctx: ctx}
	res, err := r.invoke("workspace", nil, false, false)
	if err != nil {
		return HostInfo{}, err
	}
	var d struct {
		Tools        []string `json:"tools"`
		Repositories []struct {
			Branch string `json:"branch"`
			Head   string `json:"head"`
			Remote string `json:"remote"`
			Push   bool   `json:"push"`
		} `json:"repositories"`
		Restored *struct {
			From        string   `json:"from"`
			At          string   `json:"at"`
			SavedAt     string   `json:"saved_at"`
			NotRestored []string `json:"not_restored"`
		} `json:"restored"`
	}
	if err := into("workspace", res, nil, &d); err != nil {
		return HostInfo{}, err
	}
	info := HostInfo{Tools: d.Tools, Repositories: len(d.Repositories)}
	if len(d.Repositories) > 0 {
		repo := d.Repositories[0]
		info.Remote, info.Branch, info.Head, info.Push = repo.Remote, repo.Branch, repo.Head, repo.Push
	}
	if r := d.Restored; r != nil {
		info.Restored = &Restored{From: r.From, At: r.At, NotRestored: r.NotRestored}
		if t, err := time.Parse(time.RFC3339, r.SavedAt); err == nil {
			info.Restored.SavedAt = t
		}
	}
	return info, nil
}

// NeededTools are the tools of the daemon an operation of the table calls:
// git_push only where the workspace may push, the others always.
func NeededTools(push bool) []string {
	seen := map[string]bool{"workspace": true}
	for _, e := range table {
		for _, t := range e.tools {
			seen[t] = true
		}
	}
	for _, a := range processTable {
		if a.tool != "" {
			seen[a.tool] = true
		}
	}
	if !push {
		delete(seen, "git_push")
	}
	out := make([]string, 0, len(seen))
	for t := range seen {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// Missing are the tools the table needs that the daemon does not list.
func (h HostInfo) Missing(push bool) []string {
	have := map[string]bool{}
	for _, t := range h.Tools {
		have[t] = true
	}
	var out []string
	for _, t := range NeededTools(push) {
		if !have[t] {
			out = append(out, t)
		}
	}
	return out
}

// CodeHostHolds is a command the daemon held for an approval of its own: a
// host that serves a workspace runs what it is sent (held_commands: run), the
// node having judged the command, and nobody on a host can answer a hold.
const CodeHostHolds = "internal.workspace_host_policy"

func hostHolds(scrubbed string) *domain.Error {
	return domain.New(CodeHostHolds, "the workspace's host held the command for an approval of its own, which nobody on a host can give: "+
		"a host that serves a workspace is configured to run what it is sent (held_commands: run), the node having judged the command first. The command was not run. "+scrubbed).WithRetryable(false)
}
