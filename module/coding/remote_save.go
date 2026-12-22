package coding

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/workspace/engine"
)

// Saving the work of a workspace on a host (docs/2026-12-15-design-remote-
// workspaces.md §5.4, §7): the host's daemon commits the tree and pushes the
// workspace's own branch (POST /control/save), so the work outlives the host.
//
// Arbor asks for a save at a workspace's close and before an idle host is
// stopped (remote_life.go), and only where the policy lets the workspace push
// its own branch (coding repo push is branch) and the repository has a
// credential the node can resolve, since the daemon holds none of its own. The
// credential is resolved on this node and goes in the body of that one call:
// never in a row, a log, a result or an error. There is no save on a cadence in
// this release.
//
// What a close does with the answer:
//
//   - saved: the branch is on the remote at the head the save names and
//     nothing was left out: the host is destroyed and the close says saved.
//   - saved with paths left out (protected paths, and paths the owner hides
//     from reading, which are never pushed), or with the tree changed while
//     the save was made: the close says which kind and how many, and the
//     host is not destroyed: it is stopped, its disk kept until the
//     workspace's keep ends (the prune), so nothing that was not pushed is
//     lost before then.
//   - a save that was never asked (the policy forbids the push, the
//     repository has no credential, the host was not open): the close is as
//     it was before saves existed: the host is destroyed and the close says
//     unsaved, with why.
//   - a save that failed: for a close the agent asked for, a refusal that
//     is retryable (the remote or the host could not be reached) is the
//     close's refusal and nothing was changed, so the caller asks again; a
//     refusal that is final (the remote's branch moved, a credential the
//     remote refused) keeps the host as a save with paths left out does and
//     the close says unsaved, with the daemon's words. A session's close
//     cannot be refused: any failed save keeps the host stopped.
//
// A host destroyed by a session's delete or purge, or past its keep, is
// destroyed whatever it holds; where its row says work was done on it since
// its last save, the node logs a warning naming the workspace (endHost).

// CodeRemoteSave is a save the host's daemon refused or could not carry.
const CodeRemoteSave = "unavailable.workspace_remote.save"

// saveTimeout bounds one save: a push of a large branch outlasts a call's
// bound.
const saveTimeout = 2 * time.Minute

// hostSave is what a close learned of the save it asked for.
type hostSave struct {
	// Asked says a save was asked of the host; false says Why.
	Asked bool
	// Why is, of a save not asked or one that failed, why, in words an agent
	// can read.
	Why string
	// Result is what the daemon answered (zero when it was not asked).
	Result control.SaveResult
	// Left is the row's fact of what the save left out.
	Left LeftOut
	// Err is why a save that was asked failed, nil when the daemon answered
	// one.
	Err error
	// Emptied says the host's machine was ended by its backend and came back empty (remote_wake.go): there
	// was nothing to save, the host has been taken through the path of a lost host, and Why says so.
	Emptied bool
}

// Clean says the whole of the workspace is on the remote: nothing was left
// out and nothing changed during the save.
func (s *hostSave) Clean() bool { return s != nil && s.Asked && s.Err == nil && s.Result.Saved }

// Kept says the save was asked and was not whole, so that what it did not
// carry is on the host's disk and the host is kept.
func (s *hostSave) Kept() bool { return s != nil && s.Asked && !s.Clean() }

// leftOutOfSave is the row's fact of a save's left-out paths, as a checkpoint's. It reads the
// daemon's structured result (Workspace v0.13.0) and nothing of its prose: `left_out` holds the
// protected paths, which are named (path and change, at most LeftOutListed); `left_out_hidden`
// counts the paths the owner hides from reading, which are never named; the rest of the total is
// counted. It fails closed on the daemon's version, which the status reports (engine_version,
// from v0.13.0): a daemon that has not said it is a release at or above v0.13.0 (an older one has
// no field; a dev or a dryrun build, or a version that cannot be read, says nothing sure) may list
// a hidden path in `left_out` with no count, so nothing is named, and the paths are counted alone.
func leftOutOfSave(version string, r control.SaveResult) LeftOut {
	l := LeftOut{Total: r.LeftOutTotal, Only: r.LeftOutTotal > 0 && r.ChangedDuring == 0}
	if !namesLeftOut(version) {
		return l
	}
	l.Hidden = r.LeftOutHidden
	if r.LeftOutHidden < 0 || r.LeftOutHidden+len(r.LeftOut) > r.LeftOutTotal {
		return l
	}
	for _, c := range r.LeftOut {
		if len(l.Names) < LeftOutListed {
			l.Names = append(l.Names, c.Path+" ("+c.Change+")")
		}
	}
	return l
}

var releaseVersion = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

// namesLeftOut says the daemon's reported build is a release at or above v0.13.0, whose save
// result separates the protected paths from the hidden ones.
func namesLeftOut(version string) bool {
	m := releaseVersion.FindStringSubmatch(strings.TrimSpace(version))
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return major > 0 || minor >= 13
}

// wholeSave is the save an earlier attempt of the workspace's close made whole,
// as the row remembers it: the host is stopped, or its end is begun or done,
// and the workspace was last saved whole after the last work on the host. nil
// when the row says no such thing.
func wholeSave(w Workspace) *hostSave {
	ended := w.Host.State == HostLost && w.Host.Reason == hostEndedReason
	if (w.Host.State != HostStopped && !ended && w.Host.State != HostClosed) || w.Host.SavedAt.IsZero() || w.Host.SavedAt.Before(w.Host.ActiveAt) {
		return nil
	}
	return &hostSave{Asked: true, Result: control.SaveResult{Saved: true, BranchSaved: true, Branch: w.Branch, Head: w.Head}}
}

// saveHost asks w's host to save, as the module's own: nothing of it is
// the place's, since the module resolves the credential and writes the row.
// The error is a save that was asked and failed (hostSave.Err is the same
// error, with the result the daemon gave before it refused, where it gave one).
func (m *Module) saveHost(ctx context.Context, w Workspace, reason string) (*hostSave, error) {
	not := func(why string) (*hostSave, error) { return &hostSave{Why: why}, nil }
	// a host that was saved whole and is not open (stopped, or an end that was
	// begun and not finished) was saved by an earlier attempt of this close:
	// the save is not asked again, and said as it was
	if s := wholeSave(w); s != nil {
		return s, nil
	}
	switch w.Host.State {
	case HostOpen:
	case HostStopped:
		return not("the workspace's host was stopped with work on it that was not saved")
	case HostLost:
		return not("the workspace's host was lost" + hostWhy(w) + ", and the work on it with it")
	default:
		return not("the workspace's host was not open, so it held no work")
	}
	p := PolicyOf(w)
	if p.Repo.PushOf() != PushBranch {
		return not("this workspace may not push its own branch (its repository's push is none), so its work is not saved")
	}
	if strings.TrimSpace(p.Repo.Auth) == "" {
		return not("the workspace's repository has no credential the node can give its host, so nothing can save or push its work")
	}
	// what keeps the node from asking is a save that failed, not one that
	// was not wanted: the host holds work. Nothing may write after the save
	// the reply calls saved: the processes end first, as a local close ends
	// them, and a host whose processes cannot be confirmed ended is not saved
	if err := m.quiesce(ctx, w); err != nil {
		if m.wasEmptied(w) {
			return &hostSave{Why: hostEmptiedWords, Emptied: true}, nil
		}
		return nil, saveRefusal(err)
	}
	token, _, err := m.hostToken(ctx, w.Actor, w.Host.Generation)
	if err != nil {
		return nil, saveRefusal(err)
	}
	ctl, err := m.controlOf(ctx, w, token)
	if err != nil {
		return nil, saveRefusal(err)
	}
	c, err := m.credential(ctx, w, p)
	if err != nil {
		return nil, saveRefusal(err)
	}
	step, cancel := context.WithTimeout(ctx, saveTimeout)
	defer cancel()
	res, err := ctl.Save(step, control.SaveRequest{Reason: saveReason(reason),
		Credential: &control.Credential{Remote: w.Remote, Token: c.Secret, Operations: []string{control.OpPush}, ExpiresAt: m.d.Clock.Now().Add(credentialLife)}})
	if err != nil {
		// a daemon that holds no workspace is a machine made again, wherever it is met
		_ = m.emptiedHost(ctx, w, err, false)
		if m.wasEmptied(w) {
			return &hostSave{Why: hostEmptiedWords, Emptied: true}, nil
		}
	}
	s := &hostSave{Asked: true, Result: res, Left: leftOutOfSave(m.daemonVersion(ctx, ctl, res), res)}
	if err != nil {
		s.Err = saveRefusal(err)
		s.Why = domain.As(s.Err).Reason
		return s, s.Err
	}
	if res.Saved {
		// the row says when the workspace was last saved whole: a branch with
		// paths left out is not that, and the host is kept for what it holds
		now := m.d.Clock.Now()
		// a swap lost is another node's change: this fact is read again
		cur, gerr := m.d.Store.Get(ctx, w.Actor)
		if gerr != nil && !domain.HasCode(gerr, CodeWorkspaceNotFound) {
			return s, gerr
		}
		if gerr == nil {
			if _, _, serr := m.setHost(ctx, cur, func(h *HostPlacement) { h.SavedAt = now }); serr != nil {
				return s, serr
			}
		}
	}
	return s, nil
}

// saveReason is the line a save's checkpoint commit carries.
func saveReason(reason string) string {
	reason = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(reason))
	if len(reason) > control.MaxReason {
		reason = reason[:control.MaxReason]
	}
	return reason
}

// saveRefusal is a failed save as the close answers it: what could not be
// done and that the host is kept, retryable as the daemon's refusal is.
func saveRefusal(err error) error {
	reason := "the workspace could not be saved to its remote, so its host is kept"
	if de := domain.As(err); de != nil {
		reason += ": " + de.Reason
	}
	return domain.New(CodeRemoteSave, reason).WithRetryable(domain.IsRetryable(err)).WithCause(err)
}

// warnUnsaved logs that work done on w's host since its last save is about
// to be destroyed with it: the workspace is named, never a path or a line of
// what the host held.
func (m *Module) warnUnsaved(ctx context.Context, w Workspace) {
	if w.Host.ActiveAt.IsZero() || !w.Host.SavedAt.Before(w.Host.ActiveAt) {
		return
	}
	m.d.Logger.WarnContext(ctx, "coding: a workspace's host was destroyed with work on it that was not saved",
		slog.String("workspace", w.Actor), slog.String("session", w.Session), slog.Int("generation", w.Host.Generation))
}

// savedText says what a close's save did, for the reply and the fact; the
// actor repeats the sentence and never rewords it.
func (m *Module) savedText(w Workspace, s *hostSave) string {
	var b strings.Builder
	r := s.Result
	switch {
	case s.Clean():
		if r.SaveBranch != "" {
			fmt.Fprintf(&b, "the workspace was saved: its save %s is on the remote at %s (a save is not reviewed work; the branch %s is written only by an approved push)", r.SaveBranch, short(r.Head), r.Branch)
		} else {
			fmt.Fprintf(&b, "the workspace was saved: its branch %s is on the remote at %s", r.Branch, short(r.Head))
		}
		b.WriteString("; its ignored files, its running processes and their output, and the record of answered calls are not saved, and its host was destroyed")
	case s.Asked && s.Err == nil:
		if r.SaveBranch != "" {
			fmt.Fprintf(&b, "the workspace's save %s is on the remote at %s, but not all of its work is: ", r.SaveBranch, short(r.Head))
		} else {
			fmt.Fprintf(&b, "the workspace's branch %s is on the remote at %s, but not all of its work is: ", r.Branch, short(r.Head))
		}
		var parts []string
		if s.Left.Total > 0 {
			parts = append(parts, leftOutWords(s.Left))
		}
		if r.ChangedDuring > 0 {
			parts = append(parts, fmt.Sprintf("%d paths changed while it was being saved", r.ChangedDuring))
		}
		b.WriteString(strings.Join(parts, "; "))
		b.WriteString("; " + m.keptWords(w))
	case s.Asked:
		b.WriteString("the workspace could not be saved: " + s.Why + "; " + m.keptWords(w))
	default:
		b.WriteString("the workspace's host was destroyed with the work on it: whatever was not pushed from it is lost")
		if s != nil && s.Why != "" {
			b.WriteString(" (" + s.Why + ")")
		}
	}
	return b.String()
}

// leftOutWords says what a save left out, by kind and number.
func leftOutWords(l LeftOut) string {
	var parts []string
	if n := len(l.Names); n > 0 {
		said := strconv.Itoa(n) + " protected path"
		if n != 1 {
			said += "s"
		}
		parts = append(parts, said+" ("+strings.Join(l.Names, ", ")+")")
	}
	if rest := l.Total - len(l.Names) - l.Hidden; rest > 0 {
		said := strconv.Itoa(rest) + " path"
		if rest != 1 {
			said += "s"
		}
		if len(l.Names) == 0 && l.Hidden == 0 {
			parts = append(parts, said+" of a kind the host does not say, not named")
		} else {
			parts = append(parts, said+" more protected beyond those named")
		}
	}
	if l.Hidden > 0 {
		parts = append(parts, strconv.Itoa(l.Hidden)+" hidden from reading, not named")
	}
	return strings.Join(parts, " and ") + " left out"
}

// keepHost stops w's host keeping its disk, for a workspace that ends with
// work on the host that was not saved: the row first (a swap on the version
// read, so a node that lost a race stops nothing), then the provisioner.
// A host stopped already is stopped again, which is harmless. The workspace's
// dialled daemon is let go.
func (m *Module) keepHost(ctx context.Context, w Workspace, why string) error {
	if !m.capsOf(w.Host.Backend).KeepsDisk {
		return nil // nothing is kept on this backend: a stop would end the host (closeWorkspace never asks)
	}
	prov := m.d.Provisioners[w.Host.Backend]
	if prov == nil {
		return domain.New(CodeRemote, "this node has no provisioner named "+w.Host.Backend+": the workspace's host cannot be stopped here").WithRetryable(false)
	}
	m.rmu.Lock()
	if c := m.daemons[w.Actor]; c != nil {
		_ = c.d.Close()
		delete(m.daemons, w.Actor)
	}
	m.rmu.Unlock()
	cur := w
	for try := 0; try < 3 && cur.Host.State != HostStopped; try++ {
		now := m.d.Clock.Now()
		next, swapped, err := m.setHost(ctx, cur, func(h *HostPlacement) {
			h.State, h.StateAt, h.Reason, h.ReadyShown, h.NextAt, h.Endpoint = HostStopped, now, why, true, now, ""
		})
		if err != nil {
			return err
		}
		cur = next
		if swapped {
			break
		}
		if cur.Host.State == HostClosed || cur.Host.State == HostLost {
			// another node ended it: nothing is stopped here
			return nil
		}
	}
	return prov.Stop(ctx, provision.HostRef{Backend: cur.Host.Backend, ID: cur.Host.ID})
}

// quiesce ends the processes of w's host before its save, as a local close
// ends its engine's: the table is kept first (finalTable marks the running
// ones killed, for the waits a close answers), each running process is killed,
// and the table is read again. A host that does not answer the list or a kill,
// or still lists a process running, is an error: the close does not say saved
// over a tree something may still write to.
func (m *Module) quiesce(ctx context.Context, w Workspace) error {
	p := remotePlace{m: m}
	step, cancel := context.WithTimeout(ctx, hostStepTimeout)
	defer cancel()
	vs, err := p.ProcessTable(step, w)
	if err != nil {
		return err
	}
	m.finalTable(ctx, p, w)
	for _, v := range vs {
		if v.State != engine.ProcessRunning {
			continue
		}
		args := mustJSON(map[string]any{"action": "kill", "id": v.ID})
		// a process that ended meanwhile refuses the kill: the table below says
		_, _ = p.Operate(step, w, engine.Call{ID: "quiesce:" + w.Actor + ":" + v.ID}, engine.OpProcess, args, nil)
	}
	after, err := p.ProcessTable(step, w)
	if err != nil {
		return err
	}
	for _, v := range after {
		if v.State == engine.ProcessRunning {
			return domain.New(CodeRemoteSave, "a process of the workspace's host could not be ended, so nothing is saved over what it may still write").WithRetryable(true)
		}
	}
	return nil
}

// daemonVersion is the build the host's daemon says it is, read (one status call) only when the
// save left something out and so has a list to name from; "" where it cannot be read.
func (m *Module) daemonVersion(ctx context.Context, ctl *control.Client, res control.SaveResult) string {
	if res.LeftOutTotal == 0 && len(res.LeftOut) == 0 {
		return ""
	}
	step, cancel := context.WithTimeout(ctx, hostStepTimeout)
	defer cancel()
	st, err := ctl.Status(step, 0)
	if err != nil {
		return ""
	}
	return st.EngineVersion
}

// keptWords says what becomes of the host of a workspace whose save was not whole when it ended: on a
// backend that keeps a disk, that it is stopped and its disk kept; on one that keeps none, that nothing is
// kept, the host is left running, the save is tried again, and what was not pushed is gone when the backend
// ends the host.
func (m *Module) keptWords(w Workspace) string {
	c := m.capsOf(w.Host.Backend)
	if c.KeepsDisk {
		return "its host is stopped and its disk is kept for " + PolicyOf(w).keepFor().String() + " for a person to recover it from, then destroyed"
	}
	return "this backend keeps no host's disk, so nothing is kept: unsaved work sits on its host, which is left running and its save tried again, and the host ends " + endsWords(m.endsBy(w, m.d.Clock.Now())) +
		"; whatever was not saved or pushed is lost with it"
}
