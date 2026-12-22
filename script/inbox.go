package script

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/loaapp/arbor/domain"
)

// The inbox control (docs/model.md §2.2 "The inbox control"): an actor's
// own verbs (ctx.refuse, ctx.accept, the getter ctx.agent.inbox or
// ctx.actor.inbox) and an operator's write (a domain.KindInbox message),
// which the host applies at the start of the step that takes it, with no
// receive when nothing else is in the batch. Either is staged on the
// step's effects and committed with it: the control under the actor's own
// state key (domain.AgentState.Inbox, an actor's and an agent's alike), in
// its projection, and one `inbox` entry for the step when the control it
// leaves differs from the one it found.
//
// Protocol (sdk/src/runtime.ts, sdk/src/actorRuntime.ts):
//
//	.effect("inbox", {op: "get"})                                  -> the control as it stands
//	.effect("inbox", {op: "refuse", roles?, reason?, message?})    -> the control after it
//	.effect("inbox", {op: "accept", roles?})                       -> the control after it
//
// roles absent (null) is every role the app declares.

// inboxView is the control as a ctx reads it: refuse empty when the actor
// accepts everyone.
type inboxView struct {
	Refuse  []string `json:"refuse"`
	Reason  string   `json:"reason,omitempty"`
	Message string   `json:"message,omitempty"`
	By      string   `json:"by,omitempty"`
	At      string   `json:"at,omitempty"`
}

func viewOf(s *domain.InboxState) inboxView {
	if s == nil {
		return inboxView{Refuse: []string{}}
	}
	return inboxView{Refuse: append([]string{}, s.Refuse...), Reason: s.Reason, Message: s.Message, By: s.By, At: timeString(s.At)}
}

// committedInbox is the control the step began with: the committed state's.
func (e *effects) committedInbox() *domain.InboxState {
	return domain.AgentStateOf(e.a.tc.Agent.State).Inbox
}

// currentInbox is the control as of this point in the step: what a verb
// or an operator's write staged, else the committed one.
func (e *effects) currentInbox() *domain.InboxState {
	if e.inboxStaged {
		return e.inbox
	}
	return e.committedInbox()
}

// stageInbox applies ch to the control as it stands, by by.
func (e *effects) stageInbox(ch domain.InboxChange, by string) error {
	next, err := domain.ApplyInbox(e.currentInbox(), ch, domain.InboxRoles(e.a.app.Manifest), by, e.now())
	if err != nil {
		return err
	}
	e.inbox, e.inboxStaged, e.inboxBy = next, true, by
	return nil
}

// inboxEffect is the verbs and the getter.
func (e *effects) inboxEffect(payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Op      string    `json:"op"`
		Roles   *[]string `json:"roles"`
		Reason  *string   `json:"reason"`
		Message *string   `json:"message"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, fmt.Errorf("inbox: %w", err)
	}
	if in.Op != "get" {
		if e.a.scope != nil {
			return nil, domain.Invalid(in.Op + ": a tool returns a result; the actor refuses or accepts a role from a hook or its receive")
		}
		ch := domain.InboxChange{All: in.Roles == nil, Reason: in.Reason, Message: in.Message}
		if in.Roles != nil {
			ch.Roles = *in.Roles
		}
		switch in.Op {
		case domain.InboxRefuse:
			ch.Op = domain.InboxRefuse
		case domain.InboxAccept:
			if in.Reason != nil || in.Message != nil {
				return nil, domain.Invalid("accept: it takes the roles to accept, no words")
			}
			ch.Op = domain.InboxAccept
		default:
			return nil, fmt.Errorf("inbox: %q is not get, refuse or accept", in.Op)
		}
		if err := e.stageInbox(ch, domain.InboxBySelf); err != nil {
			return nil, fmt.Errorf("%s: %w", in.Op, err)
		}
	}
	return json.Marshal(viewOf(e.currentInbox()))
}

// takeInboxWrites applies the operator's writes in batch (each the whole
// list, by operator, in order) and returns the batch without them and how
// many of its first resumed messages remain: a write is the host's, never
// the receive's. A resumed write applies again: the same list set again is
// no change.
func (a *activation) takeInboxWrites(batch []domain.Message, resumed int) ([]domain.Message, int, int) {
	var kept []domain.Message
	taken, keptResumed := 0, 0
	var refusals []domain.InboxRefusedPayload
	for i, m := range batch {
		if m.Kind == domain.KindInboxRefused {
			// the door's record of a refused message: counted on the
			// control (domain.RecordRefusals), never the receive's
			taken++
			var p domain.InboxRefusedPayload
			if err := json.Unmarshal(m.Payload, &p); err == nil {
				refusals = append(refusals, p)
			}
			continue
		}
		if m.Kind != domain.KindInbox {
			kept = append(kept, m)
			if i < resumed {
				keptResumed++
			}
			continue
		}
		taken++
		var set domain.InboxSet
		if err := json.Unmarshal(m.Payload, &set); err != nil {
			a.app.loader.opts.Log.WarnContext(a.ctx, "inbox: an operator's write that is not one; skipped", slog.Int64("seq", m.Seq), slog.Any("error", err))
			continue
		}
		ch := domain.InboxChange{Op: domain.InboxReplace, Roles: set.Refuse, Reason: &set.Reason, Message: &set.Message}
		if err := a.fx.stageInbox(ch, domain.InboxByOperator); err != nil {
			a.app.loader.opts.Log.WarnContext(a.ctx, "inbox: an operator's write the app's roles refuse; skipped", slog.Int64("seq", m.Seq), slog.Any("error", err))
		}
	}
	if len(refusals) > 0 {
		if counted := domain.RecordRefusals(a.fx.currentInbox(), refusals); counted != a.fx.currentInbox() {
			a.fx.inbox, a.fx.inboxStaged, a.fx.inboxCounted = counted, true, true
			if a.fx.inboxBy == "" {
				a.fx.inboxBy = counted.By
			}
		}
	}
	return kept, keptResumed, taken
}

// inboxOutput renders the staged control into the step: the state's key
// and, when it changed, the `inbox` entry; an actor's projection takes the
// control whenever the step commits one, or the control changed.
func (e *effects) inboxOutput() {
	changed := e.inboxStaged && domain.InboxChanged(e.committedInbox(), e.inbox)
	if changed || (e.inboxStaged && e.inboxCounted) {
		// a change, or only refusals counted (no `inbox` entry: the
		// control did not change)
		base := e.state
		if base == nil {
			base = e.a.currentState()
		}
		e.state = domain.UpdateAgentState(base, func(s *domain.AgentState) { s.Inbox = e.inbox })
	}
	if changed {
		e.sends = append(e.sends, domain.InboxSend(e.a.tc.Agent.ID, e.inbox, e.inboxBy, e.now()))
	}
	changed = changed || (e.inboxStaged && e.inboxCounted)
	if !e.actor {
		return // an agent's projection is built from its state (output)
	}
	if changed || e.projection != nil {
		base := e.projection
		if base == nil {
			base = e.a.tc.Agent.Projection
		}
		e.projection = domain.WithProjectedInbox(base, e.currentInbox())
	}
}
