package coding

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/gitws"
)

// What a person approving a push reads (docs/2026-11-09-design-coding-tools.md §6
// "Pushing"): the branch and the repository, the commits the push sends and
// the paths they add, change and delete, the protected ones first and all of
// them, each other kind bounded, and the reach of the approval, which is
// remembered for the session. It is computed when the approval is asked
// for; a later push under the remembered approval is shown to nobody.
const (
	// PushListed is how many paths of each kind (added, changed, deleted)
	// the prompt lists; the rest are counted ("and 37 more added").
	PushListed = 20
	// PushPathChars is the longest path the prompt shows whole; a longer
	// one is cut in its middle.
	PushPathChars = 160
)

// pushReach is the prompt's last line: what the approval approves.
const pushReach = "this approves further pushes of this branch for the session: they are not asked about or shown again"

// pushPrompt is the approval's prompt for a push of ws, and the head of
// the plan it describes: what the engine says it would send (Engine.
// PushPlan), read from the remote now, never computed here. A push the
// engine would refuse (a protected path, a remote that cannot be read, a
// branch the remote has moved off) is that refusal, so no person is asked
// to approve it.
func (m *Module) pushPrompt(ctx context.Context, ws domain.Agent) (string, string, error) {
	w, err := m.rowOf(ctx, ws.ID)
	if err != nil {
		return "", "", err
	}
	plan, err := m.pushPlan(ctx, w)
	if err != nil {
		return "", "", err
	}
	if plan.Refused != nil {
		return "", "", plan.Refused
	}
	at := ""
	if plan.Head != "" {
		at = " at " + short(plan.Head)
	}
	lines := []string{fmt.Sprintf("push branch %s%s of workspace %s to %s", orNone(w.Branch, "(none)"), at, ws.Name, repositoryOf(w))}
	return strings.Join(append(append(lines, planLines(plan)...), pushReach), "\n"), plan.Head, nil
}

// pushPlan is the engine's plan of w's push: the remote read now with the
// push's credential, the commits and paths between what the remote has and
// the branch, judged as the push judges them.
func (m *Module) pushPlan(ctx context.Context, w Workspace) (engine.PushPlan, error) {
	if w.Branch == "" {
		return engine.PushPlan{}, domain.Invalid("the workspace has no branch of its own")
	}
	if w.Node != "" && m.d.Node != "" && w.Node != m.d.Node {
		return engine.PushPlan{}, domain.Unavailable("the workspace's tree is on node "+w.Node+", not this one", nil)
	}
	e, err := m.engineFor(ctx, w)
	if err != nil {
		return engine.PushPlan{}, err
	}
	plan, err := e.PushPlan(ctx)
	if plan.Refused != nil {
		plan.Refused = hideRefusalErr(plan.Refused)
	}
	return plan, hideRefusalErr(err)
}

// planLines are the prompt's lines of what the push sends.
func planLines(p engine.PushPlan) []string {
	if p.Local {
		return []string{"the workspace is beside a person's clone: its push sends nothing"}
	}
	var out []string
	switch {
	case p.UpToDate:
		return []string{fmt.Sprintf("it sends no commit: the remote's branch is at %s already", short(p.Head))}
	case p.RemoteHead != "":
		out = append(out, fmt.Sprintf("it sends %s since the remote's branch (%s)", plural(p.CommitCount, "commit"), short(p.RemoteHead)))
	case p.Base == gitws.EmptyTree || p.Base == "":
		out = append(out, fmt.Sprintf("it sends %s: the remote has no such branch and nothing of this history", plural(p.CommitCount, "commit")))
	default:
		out = append(out, fmt.Sprintf("it sends %s: the remote has no such branch; the nearest commit it has is %s", plural(p.CommitCount, "commit"), short(p.Base)))
	}
	if p.FileCount == 0 {
		return append(out, "no path differs from what the remote has")
	}
	by := map[string][]string{}
	for _, f := range p.Files {
		by[kindOf(f.Change)] = append(by[kindOf(f.Change)], f.Path)
	}
	for _, k := range []string{"added", "changed", "deleted"} {
		paths := by[k]
		if len(paths) == 0 {
			continue
		}
		out = append(out, fmt.Sprintf("%s, %s:", k, plural(len(paths), "path")))
		for i, path := range paths {
			if i == PushListed {
				out = append(out, fmt.Sprintf("  and %d more %s", len(paths)-PushListed, k))
				break
			}
			out = append(out, "  "+shownPath(path))
		}
	}
	if more := p.FileCount - len(p.Files); more > 0 {
		out = append(out, fmt.Sprintf("and %d more paths the plan does not name", more))
	}
	return out
}

// CodePushMoved is an approved push not sent: the workspace's branch moved
// after the person was asked, so what they approved is not what is there.
const CodePushMoved = "conflict.push_moved"

// pushAskKey is the approvals row that keeps the head a push's prompt
// described, for the call that asked: its by holds the head (the
// coding_approval row's only value), read when the person's answer
// invokes the call again. One row an ask, consulted only by that call's
// answer, removed with the session's rows.
func pushAskKey(call module.CallInfo) string {
	return "push-ask:" + call.Actor + "/" + call.CallID
}

// pushAsked keeps the head a push's prompt described for call.
func (m *Module) pushAsked(ctx context.Context, call module.CallInfo, head string) error {
	if head == "" {
		return nil // nothing was described: the answer checks nothing, as before
	}
	return m.d.Store.RememberApproval(ctx, call.Session.ID, pushAskKey(call), head, m.d.Clock.Now())
}

// pushStill refuses an approved push whose plan is no longer the one the
// person was shown: the engine's plan is read again (the remote now) and
// its head compared with the head asked about, so that the push sends
// the commit the person saw; a plan the engine would refuse is that
// refusal. nil when the head is the same, or when none was described.
func (m *Module) pushStill(ctx context.Context, call module.CallInfo, ws domain.Agent) error {
	asked, ok, err := m.d.Store.Approval(ctx, call.Session.ID, pushAskKey(call))
	if err != nil {
		return err
	}
	if !ok || asked == "" {
		return nil
	}
	w, err := m.rowOf(ctx, ws.ID)
	if err != nil {
		return err
	}
	plan, err := m.pushPlan(ctx, w)
	if err != nil {
		return domain.New(CodePushMoved, fmt.Sprintf(
			"the push was not sent: the push's plan could not be read to check the branch is still at %s, the commit the person was shown (%s); call ws_push again so the person is shown what the push carries now",
			short(asked), reasonOf(err))).WithRetryable(false)
	}
	if plan.Head != asked {
		return domain.New(CodePushMoved, fmt.Sprintf(
			"the push was not sent: the branch moved from %s to %s after the person was asked, so what they approved is not what would be pushed; call ws_push again so the person is shown what the push carries now",
			short(asked), short(plan.Head))).WithRetryable(false)
	}
	return plan.Refused
}

func kindOf(change string) string {
	switch change {
	case "added", "deleted":
		return change
	}
	return "changed"
}

// shownPath is a path as the prompt shows it: whole, or cut in its middle
// past PushPathChars.
func shownPath(p string) string {
	r := []rune(p)
	if len(r) <= PushPathChars {
		return p
	}
	half := (PushPathChars - 1) / 2
	return string(r[:half]) + "…" + string(r[len(r)-half:])
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func orNone(s, none string) string {
	if s == "" {
		return none
	}
	return s
}

// repositoryOf names w's repository as the workspace shows it: its alias
// and its URL, never a credential the URL might carry.
func repositoryOf(w Workspace) string {
	remote := w.Remote
	if u, err := url.Parse(remote); err == nil && u.Scheme != "" && u.User != nil {
		u.User = nil
		remote = u.String()
	}
	switch {
	case w.Alias != "" && remote != "":
		return fmt.Sprintf("repository %s (%s)", w.Alias, remote)
	case w.Alias != "":
		return "repository " + w.Alias
	case remote != "":
		return remote
	}
	return "its repository"
}

// reasonOf is an error as a person reads it: its reason.
func reasonOf(err error) string {
	if de := domain.As(err); de != nil && de.Reason != "" {
		return de.Reason
	}
	return err.Error()
}
