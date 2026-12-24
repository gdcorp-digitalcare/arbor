package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/remote"
	"github.com/loaapp/workspace/engine"
)

// A changing call is not run twice on account of a host that was replaced or a reply that was lost.
//
// A call that fails before it is answered (a host cut off, a node that died, a step retried) is sent
// again with the same call id. What the daemon does with a repeat of an id (workspace-1 §3.7, read in the
// workspace module's code at the version the node links; the table is remote.Decisions, forced complete by
// a test): write, edit and patch answer it from the change's receipt and shell from the process the call
// started, both kept in the daemon's state files, so a repeat to the same host is safe whatever happened to
// the daemon, as long as the daemon still holds the record (the last 100 receipts: the node trusts it for resendWindow);
// git_commit and process_kill answer it from the daemon's memory, which a restart loses; git_push is safe to send
// again by its nature; and a host built again is another daemon with no memory at all, so for every changing call
// across hosts a repeat would run the call a second time.
//
// The node therefore keeps, before the one place a changing call is sent (remotePlace.Operate: after
// everything that can refuse it unsent), the generation of the host it was sent to, who sends it, how many
// times it was taken and what the last send came to (coding.CallStore: first writer wins). A call that comes
// again is not sent when it went to a host of another generation, when another node is sending it, or when
// it was sent to this host and no answer is on record and the daemon does not answer a repeat from disk
// (remote.RepeatOf: refuse, or send within resendWindow, or send): the agent is answered, finally, that it may or may not have run, with the tree as it
// is, and decides for itself. A read is not recorded and is sent again whenever it is asked.

// callRecordKeep is how long the record of a call is kept: well past any retry of a step.
const callRecordKeep = 7 * 24 * time.Hour

// CodeCallMayHaveRun is the answer to a changing call that was sent to a host that has since been replaced.
const CodeCallMayHaveRun = "conflict.workspace_call_may_have_run"

// CodeCallInFlight is the answer to a changing call that another node is sending: retryable, since
// the call was not sent by this one.
const CodeCallInFlight = "unavailable.workspace_host.call_in_flight"

// guardSend keeps that this changing call is about to be sent to w's host, by this node, and says (an error)
// that it is not to be sent: an earlier attempt went to a host of another generation, or another node is sending
// it now (the record's holder, within its lease), or an earlier attempt on this very host was sent and has no
// answer on record and the daemon does not answer a repeat of that call from what it keeps on disk (remote.Persisted).
// It is called at the one place a byte can leave, remotePlace.Operate, after everything that can refuse a call
// before it is sent (the node's own judgement, the host's address, a host that is ending), so that a call that
// was never sent is never on record as sent. The returned func lets go of the hold when the call is answered, and records what the
// send came to. The decision is the store's, one statement: the first writer sends.
//
// What the daemon does with a repeat of a call id (workspace-1 §3.7, read in the workspace module's code at the
// version the node links, and kept in one table with the changing set, remote.Decisions): write, edit and patch
// answer it from the change's receipt and shell from the process the call started, both kept in the daemon's state
// files, so they are sent again to the same host within resendWindow; git_push is safe to send again; git_commit and
// process_kill answer it from the daemon's memory, which a daemon that restarted has lost, so a repeat of one of those
// that was sent and has no answer (or whose answer was lost) is not sent again. Across hosts of another generation
// nothing is remembered, for any of them. Only an agent's call (remotePlace.agent) is recorded: the module's own calls
// to a host (quiesce's kill, the standing read, the process table, the push plan) are its own idempotent steps.
func (m *Module) guardSend(ctx context.Context, w Workspace, call engine.Call, op string, args json.RawMessage, p place) (end func(error), err error) {
	if !w.Host.Remote() || call.ID == "" || !remote.ChangesCall(op, args) {
		return func(error) {}, nil
	}
	now := m.d.Clock.Now()
	kept, mine, rerr := m.d.Store.RecordCall(ctx, CallRecord{Actor: w.Actor, Session: w.Session, CallID: call.ID, Generation: w.Host.Generation,
		Holder: m.d.Node, At: now, Until: now.Add(inFlightFor(w))})
	if rerr != nil {
		return nil, rerr // nothing is sent, and the step is retried (a store that is down is retryable)
	}
	if kept.Generation != w.Host.Generation {
		return nil, m.callMayHaveRun(ctx, w, op, args, kept, p, "")
	}
	if !mine {
		e := provision.Unavailable("this "+op+" is being sent by another node (the same call, to the same host): it is not sent twice; ask again in a moment", nil).
			WithDetails(domain.FieldDetail("call", "in_flight", "held by "+kept.Holder))
		e.Code = CodeCallInFlight
		return nil, e
	}
	release := func(outcome string) {
		_ = m.d.Store.EndCall(context.WithoutCancel(ctx), w.Actor, call.ID, m.d.Node, outcome)
	}
	if kept.Attempts > 1 && kept.Outcome != CallRefused {
		var why string
		switch remote.RepeatOf(op, args) {
		case remote.RepeatRefuse:
			why = whyForgotten
		case remote.RepeatSendWithin:
			if now.Sub(kept.At) > resendWindow {
				why = whyTooLate
			}
		}
		if why != "" {
			release(kept.Outcome) // not sent: the hold is let go as it was found
			return nil, m.callMayHaveRun(ctx, w, op, args, kept, p, why)
		}
	}
	return func(err error) { release(outcomeOf(err)) }, nil
}

// refusedBeforeAnything are the codes a daemon answers with before it does anything with a call: its door's authentication
// (the token refused, the front door's refusal), arguments that do not fit, the policy's refusal before execution (a
// command held for approval, a path or a call its policy forbids, a push with no credential), and, below, a daemon that
// holds no workspace. A call answered with one of them did nothing, so a repeat of it is a new decision. Every other
// answer the daemon gives with an error (a command killed for its output, a conflict found while it worked, a failed
// check) is an answer the call may have changed something under, and follows the rules of an answered call.
func refusedBeforeAnything() []string {
	return []string{"req.invalid", "auth", "needs.approval", "needs.credential", control.CodeHostToken}
}

// outcomeOf is what a send came to: CallRefused (the daemon did nothing: one of refusedBeforeAnything, or no workspace
// to run it in, which is also how the node tells an emptied host, callNeverRan), CallAnswered (it answered, or answered with
// an error the call may have run under), or "" (no answer: the host could not be reached, the reply was cut, the call's
// context ended).
func outcomeOf(err error) string {
	switch {
	case err == nil:
		return CallAnswered
	case callNeverRan(err):
		return CallRefused
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return ""
	}
	for _, c := range refusedBeforeAnything() {
		if domain.HasCode(err, c) {
			return CallRefused
		}
	}
	if domain.HasCode(err, "unavailable") || domain.HasCode(err, "internal") {
		return ""
	}
	return CallAnswered
}

// Why a repeat on the same host is not sent.
const (
	// whyForgotten: the daemon answers a repeat of this call from its memory only, which a restart loses.
	whyForgotten = "forgotten"
	// whyTooLate: the daemon answers a repeat from a record it keeps for a while (a receipt among the last 100, a process),
	// and this one is past the window the node trusts.
	whyTooLate = "late"
)

// resendWindow is how long after its first send a call the daemon answers from a record on disk is still sent again: the
// receipts the daemon keeps are the last 100 (workspace-1 §6.3), pruned with the call ids they hold, and the node cannot know
// how many changes were made since, so a repeat of a write, an edit, a patch or a shell command is sent again only if its first
// send was this recent; a step's retry comes within seconds or a minute or two, a node's restart within minutes. Past it
// the call is refused as the others are, and the agent looks.
const resendWindow = 10 * time.Minute

// callMayHaveRun is the readable refusal: what happened, what is known, what the agent may do. why is "" for a call sent to a
// host of another generation, else whyForgotten or whyTooLate (the same host); the words follow the operation and whether the
// record shows the call was answered.
func (m *Module) callMayHaveRun(ctx context.Context, w Workspace, op string, args json.RawMessage, kept CallRecord, p place, why string) error {
	tree := "the tree could not be read"
	if st, err := p.Standing(ctx, w); err == nil {
		dirty := "clean"
		if st.Dirty {
			dirty = "with uncommitted changes"
		}
		tree = fmt.Sprintf("the workspace's tree is at %s on %s, %s", short(st.Head), st.Branch, dirty)
	}
	look := "Look at the tree (status, diff, read) and send the " + op + " again as a new call if it is still wanted."
	switch op {
	case engine.OpCommit:
		look = "Check ws_log: the commit may already be there; if it is not, commit again as a new call."
	case engine.OpProcess:
		look = "Check the process list (ws_process list): the process may already be ended; kill it again as a new call if it is not."
	}
	var reason string
	switch {
	case why == "" && remote.EffectsOutsideHost(op, args) && m.emptiedGeneration(w.Actor) == kept.Generation:
		reason = fmt.Sprintf("this %s was sent to the workspace's host (generation %d) and no answer came before that host was found to have ended and been replaced (this is generation %d), so it may have run. If it did, what it did to the workspace is gone with the machine, and anything it did outside the workspace may have happened (a service it called, a message it sent); so it is not run again. The tree is as the new host was built: %s. %s",
			op, kept.Generation, w.Host.Generation, tree, look)
	case why == "":
		reason = fmt.Sprintf("this %s may or may not have run: it was sent to the workspace's host (generation %d) before that host was replaced (this is generation %d), "+
			"and the new host has no record of it, so it is not sent again. The new host's tree is what the last save held when it was built, plus whatever has been done on it since: %s. %s",
			op, kept.Generation, w.Host.Generation, tree, look)
	case kept.Outcome == CallAnswered:
		reason = fmt.Sprintf("this %s ran on the workspace's host and its reply was lost on the way: the host answered it, but the answer did not reach the agent, and the host may not remember a repeat of it, so it is not sent again. Now %s. %s", op, tree, look)
	case why == whyTooLate:
		reason = fmt.Sprintf("this %s was sent to the workspace's host a while ago and no answer is on record: the host keeps what it needs to recognise a repeat only for a while, and this one is past it, so it may or may not have run and is not sent again. Now %s. %s", op, tree, look)
	default:
		reason = fmt.Sprintf("this %s was sent to the workspace's host and no answer to it was received, so it may or may not have run; the host may not remember a repeat of it, so it is not sent again. Now %s. %s", op, tree, look)
	}
	return domain.New(CodeCallMayHaveRun, reason).WithRetryable(false).
		WithDetails(domain.FieldDetail("host_generation", "replaced", fmt.Sprintf("sent to generation %d, now %d", kept.Generation, w.Host.Generation)))
}

// forgetCalls removes the records of calls past their keep (a pass of Prune).
func (m *Module) forgetCalls(ctx context.Context) {
	if len(m.d.Provisioners) == 0 {
		return
	}
	if _, err := m.d.Store.ForgetCalls(ctx, m.d.Clock.Now().Add(-callRecordKeep)); err != nil {
		m.d.Logger.WarnContext(ctx, "coding: the records of calls sent to hosts could not be pruned", "error", err)
	}
}

// ---- calls in flight -------------------------------------------------------------------------

// A call that is running on a host is in use of it, and a host in use is neither idle-stopped nor
// recycled before its last safe moment. The rule:
//
//   - on the node that relays the call it is counted from the moment it begins to the moment it is
//     answered, in memory (callBegan), exactly: no stamp, no throttle, no bound;
//   - for every other node the row says it, by the bound of the calls (HostPlacement.Deadline): a call
//     that begins finds the stored bound covering it for at least its own bound (inFlightFor, a shell's
//     longest timeout included), or writes a bound a minute past its own (coverCall: at most one write a minute, the throttle's own), so a call is never begun
//     inside the write throttle of touch (once a minute) with a stored bound that ends before it can;
//   - and where a host may be ended under a call (from the time the backend's lifetime nears: the soft
//     time of a recycle), beginning a call and ending the host are one compare-and-swap on the row's
//     version: a call that begins there writes the row (even to say nothing new), and the end swaps the
//     version it read after it read what is in use. Of the two one loses and knows it: a call that loses
//     finds the host ending (or replaced) and is not sent, answered CodeHostEnding, retryable, and the
//     retry waits for the rebuilt host; an end that loses leaves the host up.
//
// What remains: a call that begins when no end can be near is not written to the row unless the stored bound
// does not cover it; the only end that does not read the bound is the forced one at the last safe
// moment, which is in the window above; a host the backend ends by itself, or one that dies, is no
// end the node decides, and its calls fail as any call on a lost host does.

// CodeHostEnding is the answer to a call that began on a host the node is ending (recycling): not sent,
// retryable.
const CodeHostEnding = "unavailable.workspace_host.ending"

// callBegan counts a call on w's host in flight, and returns what ends it; an error says the host is
// being ended and nothing is sent.
func (m *Module) callBegan(ctx context.Context, w Workspace) (func(), error) {
	if !w.Host.Remote() {
		return func() {}, nil
	}
	m.amu.Lock()
	m.flight[w.Actor]++
	m.amu.Unlock()
	undo := func() {
		m.amu.Lock()
		if m.flight[w.Actor] <= 1 {
			delete(m.flight, w.Actor)
		} else {
			m.flight[w.Actor]--
		}
		m.amu.Unlock()
	}
	if err := m.coverCall(ctx, w); err != nil {
		undo()
		return nil, err
	}
	return undo, nil
}

// inFlight says a call is running on this node against the actor's host.
func (m *Module) inFlight(actor string) bool {
	m.amu.Lock()
	defer m.amu.Unlock()
	return m.flight[actor] > 0
}

// coverCall makes the row say a call is beginning (see above). A swap that is lost is read again: the
// host that is no longer open, or no longer the one the call was made for, ends the call before it is sent.
func (m *Module) coverCall(ctx context.Context, w Workspace) error {
	if w.Host.State != HostOpen {
		return nil
	}
	bound := inFlightFor(w)
	for try := 0; try < 4; try++ {
		now := m.d.Clock.Now()
		soft, _, ok := m.recycleTimes(w.Host)
		inWindow := ok && !now.Before(soft)
		if !inWindow && w.Host.Deadline.After(now.Add(bound)) {
			return nil
		}
		until := now.Add(bound + hostActiveEvery)
		next, swapped, err := m.setHost(ctx, w, func(h *HostPlacement) {
			if until.After(h.Deadline) {
				h.Deadline = until
			}
		})
		if err != nil {
			return err
		}
		if swapped {
			return nil
		}
		if next.Host.State != HostOpen || next.Host.Generation != w.Host.Generation || next.Host.ID != w.Host.ID {
			return hostEnding(next)
		}
		w = next
	}
	return provision.Unavailable("the workspace's host row is changing too fast to begin a call: ask again in a moment", nil)
}

// hostEnding is the refusal of a call that found its host ended or replaced as it began.
func hostEnding(w Workspace) error {
	e := provision.Unavailable("the workspace's host is being ended (it is "+string(w.Host.State)+", generation "+strconv.Itoa(w.Host.Generation)+"): this call was not sent; ask again and it waits for the host that is built from the last save", nil)
	e.Code = CodeHostEnding
	return e
}
