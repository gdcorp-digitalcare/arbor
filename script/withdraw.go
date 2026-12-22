package script

import (
	"encoding/json"
	"slices"

	"github.com/loaapp/arbor/domain"
)

// ctx.withdraw (docs/scripting.md "Timers and withdrawal"): an actor, or
// an agent's hook or tool, takes back a message it sent itself that is
// still pending, by the handle ctx.send or ctx.wake returned (the message's
// id). The kernel's Step.Withdraw commits it with the step; the host keeps
// which of its own sends to itself are pending (domain.AgentState.Timers),
// so a withdrawal says truthfully whether it took one back:
//
//	.effect("send", {...})      -> {id}   ('' for a fan-out to several)
//	.effect("wake", {...})      -> {id}
//	.effect("withdraw", {id})   -> {withdrawn}
//
// A timer is pending from the step that sends it until a step of this
// actor receives it (in its batch, an unfinished turn's, or drained mid
// turn) or withdraws it. An id that is none of these (received, withdrawn,
// another actor's, unknown) withdraws nothing and is no error, so a step
// run again repeats it; nothing reaches the kernel for it, so the kernel's
// refusal of another actor's message is never met from here.

// handleJSON is a send's answer: its message's id when it made one
// message, empty otherwise.
func handleJSON(ids []string) json.RawMessage {
	id := ""
	if len(ids) == 1 {
		id = ids[0]
	}
	raw, _ := json.Marshal(map[string]string{"id": id})
	return raw
}

// ownTimer notes s when it is a send to this actor itself: pending once
// the step commits.
func (e *effects) ownTimer(s domain.Send) {
	if s.Spawn == nil && s.ID != "" && s.To == domain.Address(e.a.tc.Agent.ID) {
		e.timers = append(e.timers, s.ID)
	}
}

// pendingTimers is the timers pending as the step began: the committed
// state's, less what this turn received.
func (e *effects) pendingTimers() []string {
	committed := domain.AgentStateOf(e.a.tc.Agent.State).Timers
	if len(committed) == 0 {
		return nil
	}
	received := map[string]bool{}
	for _, m := range e.a.tc.Batch {
		received[m.ID] = true
	}
	for _, id := range e.a.received {
		received[id] = true
	}
	out := make([]string, 0, len(committed))
	for _, id := range committed {
		if !received[id] {
			out = append(out, id)
		}
	}
	return out
}

// withdrawOwn withdraws id: a send to itself staged this step is taken out
// of the step's sends; a pending one is withdrawn with the commit. False
// when id is neither.
func (e *effects) withdrawOwn(id string) bool {
	self := domain.Address(e.a.tc.Agent.ID)
	for i, s := range e.sends {
		if s.ID == id && s.To == self && s.Spawn == nil {
			e.sends = slices.Delete(e.sends, i, i+1)
			e.unsent = append(e.unsent, s)
			return true
		}
	}
	if slices.Contains(e.withdraw, id) {
		return false // withdrawn earlier in the step
	}
	if slices.Contains(e.pendingTimers(), id) {
		e.withdraw = append(e.withdraw, id)
		return true
	}
	return false
}

// timersOutput keeps the timers pending after the step in the actor's own
// state: those pending before it, less what it withdrew, and the sends to
// itself it staged and still sends. A step that leaves them as they were
// writes nothing.
func (e *effects) timersOutput() {
	before := domain.AgentStateOf(e.a.tc.Agent.State).Timers
	var next []string
	for _, id := range e.pendingTimers() {
		if !slices.Contains(e.withdraw, id) {
			next = append(next, id)
		}
	}
	for _, id := range e.timers {
		staged := slices.ContainsFunc(e.sends, func(s domain.Send) bool { return s.ID == id })
		if staged && !slices.Contains(next, id) {
			next = append(next, id)
		}
	}
	if slices.Equal(before, next) {
		return
	}
	base := e.state
	if base == nil {
		base = e.a.currentState()
	}
	e.state = domain.UpdateAgentState(base, func(s *domain.AgentState) { s.Timers = next })
}
