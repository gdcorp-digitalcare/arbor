package loop

import (
	"bytes"
	"encoding/json"

	"github.com/loaapp/arbor/domain"
)

// A tool call's handle reaches the step that makes the call
// (domain.StepCall): a resource module's tool emits entries on the agent's
// outbox, keeps its own key of the agent's state, and sets what the journal
// keeps of its result. Effects land with the call's result, as every
// platform tool's do (model.md §7.2).

var _ domain.StepCall = (*callHandle)(nil)

// stepState is the run's part of what tools did to the agent's state: the
// keys a module tool changed this turn (current values), the state as
// committed so far with those changes (base: what a checkpoint commits, the
// rest of the state staying as claimed until the final step), and the
// placeholders the journal keeps for results by call id.
type stepState struct {
	changed map[string]json.RawMessage
	base    json.RawMessage
	journal map[string]string
}

// Emit implements domain.StepCall: an entry For none on the agent's outbox,
// committed with the call's result.
func (h *callHandle) Emit(typ string, body json.RawMessage) {
	ev := domain.LedgerEventInput{Kind: typ, Payload: append(json.RawMessage(nil), body...)}
	if h.stage != nil {
		h.stage.events = append(h.stage.events, ev)
		return
	}
	h.run.b.stageEvent(typ, body)
}

// EmitFor implements domain.StepCall: an entry sent outside for an
// audience, committed with the call's result.
func (h *callHandle) EmitFor(typ string, body json.RawMessage, audience domain.EntryFor) {
	send := domain.Send{To: domain.ToOutside, Type: typ, Body: append(json.RawMessage(nil), body...), For: audience}
	h.run.b.stageWith(h, func(s *effects) { s.sends = append(s.sends, send) })
}

var _ domain.SendingCall = (*callHandle)(nil)

// StageSend implements domain.SendingCall: the send lands in the call's
// bucket and commits with its result.
func (h *callHandle) StageSend(send domain.Send) {
	h.run.b.stageWith(h, func(s *effects) { s.sends = append(s.sends, send) })
}

// State implements domain.StepCall.
func (h *callHandle) State(key string) json.RawMessage {
	h.run.b.mu.Lock()
	defer h.run.b.mu.Unlock()
	return h.run.stateKey(key)
}

// UpdateState implements domain.StepCall: fn runs under the run's lock, so
// concurrent calls of one response change the key one after the other.
func (h *callHandle) UpdateState(key string, fn func(cur json.RawMessage) (json.RawMessage, error)) error {
	r := h.run
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	next, err := fn(r.stateKey(key))
	if err != nil {
		return err
	}
	if r.b.steps.changed == nil {
		r.b.steps.changed = map[string]json.RawMessage{}
	}
	prev, had := r.b.steps.changed[key]
	set := append(json.RawMessage(nil), next...)
	r.b.steps.changed[key] = set
	h.remember(func() {
		// a dropped attempt's change goes, unless a call running beside it
		// changed the key since
		if cur, ok := r.b.steps.changed[key]; !ok || !bytes.Equal(cur, set) {
			return
		}
		if had {
			r.b.steps.changed[key] = prev
		} else {
			delete(r.b.steps.changed, key)
		}
	})
	if h.stage != nil {
		h.stage.stateChanged = true
	}
	return nil
}

// agentStateChanged marks the call as changing the agent's own state (the
// loaded tool set): its result commits the state with it.
func (r *run) agentStateChanged(call domain.ToolCall) {
	r.b.stageWith(call, func(s *effects) { s.stateChanged = true })
}

// JournalAs implements domain.StepCall.
func (h *callHandle) JournalAs(placeholder json.RawMessage) {
	r := h.run
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if r.b.steps.journal == nil {
		r.b.steps.journal = map[string]string{}
	}
	id, set := h.ID(), string(placeholder)
	prev, had := r.b.steps.journal[id]
	r.b.steps.journal[id] = set
	h.remember(func() {
		if r.b.steps.journal[id] != set {
			return
		}
		if had {
			r.b.steps.journal[id] = prev
		} else {
			delete(r.b.steps.journal, id)
		}
	})
}

// stateKey is the agent's state at key as this turn has it; called with
// r.b.mu held.
func (r *run) stateKey(key string) json.RawMessage {
	if v, ok := r.b.steps.changed[key]; ok {
		return v
	}
	return stateField(r.b.state, key)
}

// takeJournalAs is the placeholder a call set for its result, once.
func (r *run) takeJournalAs(callID string) (string, bool) {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	ph, ok := r.b.steps.journal[callID]
	delete(r.b.steps.journal, callID)
	return ph, ok
}

// stepStateBase is the state a checkpoint commits after a call changed the
// agent's state: the state as claimed (or as last committed so) with every
// module key changed so far, and the agent's own loaded skills, tool set and
// status as they stand (docs/2026-10-04-design-agent.md 3b: they commit with the step
// that changes them). What the turn's end decides (a join, held calls, the
// children's reports) commits with the final step.
func (r *run) stepStateBase() json.RawMessage {
	skills, skillsChanged := r.tools.skills.current()
	tools, toolsChanged := r.tools.set.current()
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if r.b.steps.base == nil {
		r.b.steps.base = r.req.Turn.Agent.State
	}
	for k, v := range r.b.steps.changed {
		r.b.steps.base = withField(r.b.steps.base, k, v)
	}
	status := r.b.status
	count, counted := r.callCount()
	r.b.steps.base = domain.UpdateAgentState(r.b.steps.base, func(s *domain.AgentState) {
		if counted {
			s.Calls = &domain.CallsState{Count: count}
		}
		if skillsChanged {
			s.Skills = &skills
		}
		if toolsChanged {
			s.Tools = &tools
		}
		if status != nil {
			s.Status = status
		}
	})
	return r.b.steps.base
}

// stepStateFinal applies the changed keys to the run's state for the final
// step; false when no tool changed one (an end-of-turn stage).
func (r *run) stepStateFinal() bool {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if len(r.b.steps.changed) == 0 {
		return false
	}
	for k, v := range r.b.steps.changed {
		r.b.state = withField(r.b.state, k, v)
	}
	return true
}

// agentNow is the agent as a context source sees it this call: its state
// with what the turn's tools changed.
func (r *run) agentNow() domain.Agent {
	a := r.agent
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	st := r.b.state
	for k, v := range r.b.steps.changed {
		st = withField(st, k, v)
	}
	a.State = st
	return a
}

// stateField is a key of a JSON object state (nil when absent).
func stateField(state json.RawMessage, key string) json.RawMessage {
	if len(bytes.TrimSpace(state)) == 0 {
		return nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(state, &obj) != nil {
		return nil
	}
	return obj[key]
}

// withField is state with key set to v (an empty or non-object state
// becomes {key: v}).
func withField(state json.RawMessage, key string, v json.RawMessage) json.RawMessage {
	obj := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(state)) > 0 {
		_ = json.Unmarshal(state, &obj)
		if obj == nil {
			obj = map[string]json.RawMessage{}
		}
	}
	obj[key] = v
	out, err := json.Marshal(obj)
	if err != nil {
		return state
	}
	return out
}
