package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/fault"
)

// What a workspace on a host adds to the relay of its operations: the
// judgement of a command before the host is reached, the plan of a push as the
// host can give it, and the check of the daemon's own word at open.

// judgeShell holds a command for a person when the rules hold it, exactly as a
// local engine does (engine.Judge over the policy's patterns, the call's
// approval key): the refusal is the engine's own needs.approval, so the
// module's confirmation of a participant's command and the agent's hold read it
// as they read a local one. The daemon is to run what it is sent, so this is the
// only judgement: a command held here is never sent.
func judgeShell(w Workspace, call engine.Call, args json.RawMessage) error {
	var a struct {
		Command string `json:"command"`
	}
	if err := engine.DecodeArgs(args, &a); err != nil {
		return err
	}
	if strings.TrimSpace(a.Command) == "" {
		return nil // the daemon's own refusal of an empty command
	}
	why := engine.Judge(a.Command, PolicyOf(w).Approve)
	if why == "" {
		return nil
	}
	key := engine.ApprovalKey(a.Command)
	if call.Approved == key {
		return nil
	}
	details := []fault.Detail{
		{Field: "command", Code: engine.DetailApprovalKey, Message: "the key an approval of this command is for", Value: key},
		{Field: "command", Code: engine.DetailApprovalReason, Message: why}}
	if in := engine.Instead(a.Command); in != "" {
		details = append(details, fault.Detail{Field: "command", Code: engine.DetailApprovalInstead, Message: "a form of the command the rule does not hold", Value: in})
	}
	return fault.New(engine.CodeNeedsApproval, "this command needs a person's approval: "+why).WithRetryable(false).WithDetails(details...)
}

// hostedUnknown marks a push plan whose commit count the host did not give.
const hostedUnknown = -1

// PushPlan is what the host can say of a push: where the branch stands (the
// head the person is shown, which the approved push is held to) and, where the
// branch tracks an upstream, how many commits it is ahead of it. The host
// lists no paths: the prompt is a count only for a workspace on a host.
func (p remotePlace) PushPlan(ctx context.Context, w Workspace) (engine.PushPlan, error) {
	r, err := p.Operate(ctx, w, engine.Call{}, engine.OpStatus, json.RawMessage(`{}`), nil)
	if err != nil {
		return engine.PushPlan{}, err
	}
	var st struct {
		Head  string `json:"head"`
		Ahead *int64 `json:"ahead"`
	}
	if err := json.Unmarshal(r.Result, &st); err != nil {
		return engine.PushPlan{}, domain.New(remote.CodeHostFault, "the workspace host's status is not in its contract's form").WithCause(err).WithRetryable(false)
	}
	plan := engine.PushPlan{Head: st.Head, CommitCount: hostedUnknown}
	if st.Ahead != nil {
		plan.CommitCount = int(*st.Ahead)
		plan.UpToDate = *st.Ahead == 0
	}
	return plan, nil
}

// hostedPlanLines are the prompt's lines of a push on a host: a count where
// the host gave one, never a path.
func hostedPlanLines(p engine.PushPlan) []string {
	switch {
	case p.UpToDate:
		return []string{"it sends no commit: the branch is not ahead of its upstream"}
	case p.CommitCount > 0:
		return []string{fmt.Sprintf("it sends %s the branch is ahead of its upstream by; the paths are not listed for a workspace on a host", plural(p.CommitCount, "commit"))}
	}
	return []string{"the workspace's host does not say what the push sends: the commits of the branch the remote lacks; no count and no paths are shown for a workspace on a host"}
}

// verifyHost reads the daemon's workspace tool of a host that says it is ready
// and holds it to what the node needs of it: every tool of the translation's
// table listed (git_push where the workspace may push), and the repository
// the one the workspace was placed for. unfit is one of those three findings,
// read from a well formed answer: the host is not opened, and its reason names
// what is missing. Anything else (a transport error, a daemon's refusal, an
// answer that is malformed or odd, one listing no repository) is err, retried
// by the next pass with its backoff until the deadline, like any door error.
func (m *Module) verifyHost(ctx context.Context, w Workspace) (unfit string, err error) {
	c, err := m.clientOf(ctx, w)
	if err != nil {
		return "", err
	}
	info, err := c.Workspace(ctx)
	if err != nil {
		return "", err
	}
	if info.Repositories == 0 {
		return "", domain.Unavailable("the workspace host's answer lists no repository: it may still be starting", nil)
	}
	mayPush := PolicyOf(w).Repo.PushOf() == PushBranch
	switch missing := info.Missing(mayPush); {
	case len(missing) > 0:
		return remote.CodeHostFault + ": the workspace host does not list " + strings.Join(missing, ", ") + ", which a workspace needs of its host", nil
	case info.Remote != "" && !sameRepository(info.Remote, w.Remote):
		return remote.CodeHostFault + ": the workspace host holds another repository (" + repositoryName(info.Remote) + ") than the one the workspace is for (" + repositoryName(w.Remote) + ")", nil
	case mayPush && !info.Push:
		return remote.CodeHostFault + ": the workspace host reports that it may not push, though the workspace's repository allows it", nil
	}
	return "", nil
}

// repositoryName is a remote as it may be said: its host and path, never a
// user, a password or a query.
func repositoryName(remote string) string {
	u, err := url.Parse(strings.TrimSpace(remote))
	if err != nil || u.Host == "" {
		return "(a repository that is not a URL)"
	}
	return strings.ToLower(u.Host) + "/" + strings.Trim(strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git"), "/")
}

func sameRepository(a, b string) bool { return repositoryName(a) == repositoryName(b) }
