package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"time"
)

// The agent's own state (docs/2026-10-04-design-agent.md 3b, "the loop's state is the
// agent's state"). An agent is an actor whose receive is the loop; what the
// loop and the SDK's agent() keep between steps is part of the agent's state
// (Step.State, opaque to the kernel), committed with the step that changes
// it, under one key of that state: StateKeyAgent. Nothing is rebuilt from
// ledger events, and nothing of it is a column of the actor row.
//
// The type lives in domain, not in the loop's package, because the loop,
// the script host (the SDK's agent()) and the answer route's check of a
// held call (CheckCallAnswer) share it. No read model and nothing of the
// kernel reads it: a read shows the agent's projection (ProjectAgent,
// Shown), and the wake policy reads the inbox (docs/2026-10-04-design-agent.md
// decisions 1 and 2).

// StateKeyAgent is the key of an agent's state that holds AgentState.
const StateKeyAgent = "arbor"

// AgentState is what the agent implementation keeps in the agent's state.
type AgentState struct {
	// Phase is the bundle's own phase marker (ctx.transition): a label the
	// bundle sets, shown beside the agent.
	Phase string `json:"phase,omitempty"`
	// Summary is the one line saying what the agent was made for (a
	// child's task, in short), set at spawn.
	Summary string `json:"summary,omitempty"`
	// Status is what the agent is doing now, in a line: the latest it
	// emitted (set_status, or the host's "reported"). Every change is also
	// an emitted `status` entry (StatusSend).
	Status *TaskStatus `json:"status,omitempty"`
	// Skills is the loaded skills, in load order.
	Skills *SkillsState `json:"skills,omitempty"`
	// Tools is the loaded tool set (progressive loading).
	Tools *ToolsState `json:"tools,omitempty"`
	// Held is the calls waiting for an answer (held calls).
	Held *HoldState `json:"held,omitempty"`
	// Join is the pending join on children.
	Join *JoinState `json:"join,omitempty"`
	// Children is which children have reported, durably.
	Children *ChildrenState `json:"children,omitempty"`
	// Inbox is the inbox control (inbox.go): the roles whose user
	// messages the actor does not take while it stays open; nil accepts
	// everyone. Kept for an actor() as well as an agent: the one key of
	// an actor's state that is the platform's. Every change is also an
	// emitted `inbox` entry (InboxSend).
	Inbox *InboxState `json:"inbox,omitempty"`
	// Timers are the ids of the messages the actor sent itself through its
	// own sends (ctx.send to itself, ctx.wake) that are still pending: what
	// ctx.withdraw may take back (Step.Withdraw). The script host adds a
	// step's sends to itself and drops what a step received or withdrew
	// (script/withdraw.go). Kept for an actor() as for an agent.
	Timers []string `json:"timers,omitempty"`
	// Calls counts the tool call ids the agent's loop handed out
	// (CallsState).
	Calls *CallsState `json:"calls,omitempty"`
	// Shown is what a behavior the library ships projects beside the
	// actor's status (shown.go): namespaced keys, each written at the top
	// level of the projection. Kept for an actor() as for an agent.
	Shown map[string]json.RawMessage `json:"shown,omitempty"`
}

// CallsState is how many tool calls the agent's loop has journaled, every
// one under an id of its own (loop.stamp, model.md §3.3 "The idempotency
// key"). A call's id is its idempotency key, so it is unique in the whole
// conversation, not only in the window: a provider that numbers its calls
// from zero repeats an id the window no longer holds once a fold or the
// window's cut dropped it. The count is the agent's, committed with the
// response that journals the calls and never recomputed from the window
// (defect pass P1): a window holding fewer calls than it says lost some,
// and every id from then on is one the loop mints
// (<agent>:<epoch>:<call>:<idx>, unique by its epoch).
type CallsState struct {
	Count int64 `json:"count"`
}

// IsZero says nothing is kept.
func (s AgentState) IsZero() bool {
	return s.Phase == "" && s.Summary == "" && s.Status == nil && s.Skills == nil && s.Tools == nil &&
		s.Held == nil && s.Join == nil && s.Children == nil && s.Inbox == nil && s.Calls == nil && len(s.Shown) == 0 && len(s.Timers) == 0
}

// AgentStateOf reads the agent's own state from an actor's state; the zero
// value when it carries none (or the state is not an object).
func AgentStateOf(state json.RawMessage) AgentState {
	raw, ok := stateField(state, StateKeyAgent)
	if !ok {
		return AgentState{}
	}
	var s AgentState
	if json.Unmarshal(raw, &s) != nil {
		return AgentState{}
	}
	return s
}

// WithAgentState returns state with its StateKeyAgent set to s, or removed
// when s keeps nothing. Empty or null state is treated as {}; a non-object
// state is returned as is.
func WithAgentState(state json.RawMessage, s AgentState) json.RawMessage {
	if s.IsZero() {
		return withStateField(state, StateKeyAgent, nil)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return state
	}
	return withStateField(state, StateKeyAgent, raw)
}

// UpdateAgentState applies f to the agent's own state in state.
func UpdateAgentState(state json.RawMessage, f func(*AgentState)) json.RawMessage {
	s := AgentStateOf(state)
	f(&s)
	return WithAgentState(state, s)
}

// The agent's projection (docs/core-model.md "What a step commits",
// docs/2026-10-04-design-agent.md decision 2): what an agent shows of itself, which a
// read takes instead of its state. The loop and the SDK's agent() build it
// from the agent's own state (ProjectAgent) and commit it with every step
// that changes that state (Step.Projection); the kernel stores it opaque on
// the actor row (Agent.Projection).

// AgentProjection is an agent's projection: its status, its summary, the
// bundle's phase marker, the calls it waits on (less what stays private:
// a completion token's hash), its inbox control and the join it waits in. An actor() returns
// its own projection; the host keeps its inbox control under the same
// key (WithProjectedInbox), so a read finds it there too.
type AgentProjection struct {
	Status  *TaskStatus `json:"status,omitempty"`
	Summary string      `json:"summary,omitempty"`
	Phase   string      `json:"phase,omitempty"`
	Held    []HeldCall  `json:"held,omitempty"`
	Inbox   *InboxState `json:"inbox,omitempty"`
	// Join is the pending join on children (AgentState.Join): the
	// children it waits on and the deadline; nil when it waits on none.
	Join *JoinState `json:"join,omitempty"`
}

// ProjectAgent is the projection of an agent whose state is state: never
// nil, so a step that commits it replaces the previous one ({} for an agent
// that shows nothing).
func ProjectAgent(state json.RawMessage) json.RawMessage {
	as := AgentStateOf(state)
	p := AgentProjection{Status: as.Status, Summary: as.Summary, Phase: as.Phase, Inbox: as.Inbox}
	if as.Join != nil && len(as.Join.Children) > 0 {
		j := *as.Join
		j.Children = append([]string(nil), j.Children...)
		p.Join = &j
	}
	if as.Held != nil {
		for _, c := range as.Held.Calls {
			c.TokenHash = ""
			p.Held = append(p.Held, c)
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return WithShown(raw, as.Shown)
}

// AgentProjectionOf reads an agent's projection; the zero value for none
// (or one that is not an agent's).
func AgentProjectionOf(raw json.RawMessage) AgentProjection {
	var p AgentProjection
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil {
		return AgentProjection{}
	}
	return p
}

// Shown is what a read shows of an agent (the session read, the agents
// list, the console, a parent's view of its children, the supervisor's
// inspect): its last committed projection, with the kernel's lifecycle over
// its status where it says the agent stopped (closed at the close, parked
// at the last turn). Zero status = never set.
func Shown(a Agent) AgentProjection {
	p := AgentProjectionOf(a.Projection)
	switch a.Status {
	case AgentClosed:
		var at time.Time
		if a.ClosedAt != nil {
			at = *a.ClosedAt
		}
		st := PlatformTaskStatus(TaskStatusClosed, at)
		p.Status = &st
	case AgentParked:
		var at time.Time
		if a.LastTurnAt != nil {
			at = *a.LastTurnAt
		}
		st := PlatformTaskStatus(TaskStatusParked, at)
		p.Status = &st
	}
	return p
}

// StatusShown is Shown(a)'s status; zero for none.
func (p AgentProjection) StatusShown() TaskStatus {
	if p.Status == nil {
		return TaskStatus{}
	}
	return *p.Status
}

// Receiving says a turn is open on the actor right now, as a reader of its
// projection sees it: its claim is live (the lease) and that claim's epoch
// has not committed a final step (Epoch above FinalEpoch), both read off
// the row. A resident idling on its lease between turns reads false; so
// does a turn a crash left open, once its lease lapses, until a claim
// resumes it. A claim the wake policy holds before it runs (the resident's
// held state) reads true: the kernel has opened the turn.
func Receiving(a Agent, now time.Time) bool { return a.LeaseLive(now) && a.Epoch > a.FinalEpoch }

// StatusSend is the `status` entry an agent emits when its status changes:
// on its own outbox, for no member (ToNoOne), so the record shows it and a
// binding that asks for `status` hears it.
func StatusSend(agentID string, st TaskStatus) Send {
	payload, _ := json.Marshal(TaskStatusPayload{AgentID: agentID, Text: st.Text, By: st.By})
	return Send{To: ToNoOne, Type: LedgerEventStatus, Body: payload}
}

// UnfinishedTurn is the turn the previous claims left without its final
// step, read from the agent's own ledger (docs/2026-10-04-design-kernel.md §2: a
// handler that needs its unfinished turn reads the ledger): every step
// committed since the actor's last final step, across however many epochs
// the turn took (a resumed turn that crashed again, or a claim that ended
// with no commit, does not cut it short), oldest first, each with what it
// consumed, so the first carries the batch the turn began with; nil when
// the newest step is final. epoch is the activation's (Agent.Epoch): what
// it committed itself is not read. A nil reader reads as no unfinished
// turn. It is what a claim's Resume holds (Claim).
func UnfinishedTurn(ctx context.Context, r LedgerReader, agentID string, epoch int64) ([]TurnStep, error) {
	if r == nil || epoch <= 1 {
		return nil, nil
	}
	type at struct {
		epoch int64
		step  int
	}
	var steps []TurnStep
	received := map[at][]int64{} // the seqs each step consumed, newest first
	it := r.Back(ctx, 0)
	for {
		e, ok, err := it.Next(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		if e.Epoch >= epoch {
			continue
		}
		if e.Kind == ActorReceived {
			if e.Seq != 0 {
				received[at{e.Epoch, e.Step}] = append(received[at{e.Epoch, e.Step}], e.Seq)
			}
			continue
		}
		if e.Kind != ActorRecorded {
			continue
		}
		if e.Recorded != nil && e.Recorded.Final {
			break // the newest final step: the turn began after it
		}
		steps = append(steps, recordedStep(agentID, e))
	}
	if len(steps) == 0 {
		return nil, nil
	}
	// oldest first
	for i, j := 0, len(steps)-1; i < j; i, j = i+1, j-1 {
		steps[i], steps[j] = steps[j], steps[i]
	}
	// a step read without its whole row (a reader that carries none) takes
	// its consumed seqs from the received entries of the same epoch and step
	for i := range steps {
		if steps[i].Processed != nil {
			continue
		}
		seqs := received[at{steps[i].Epoch, steps[i].Step}]
		for k := len(seqs) - 1; k >= 0; k-- {
			steps[i].Processed = append(steps[i].Processed, seqs[k])
		}
	}
	return steps, nil
}

// recordedStep is the step row of a recorded entry: the whole row when the
// reader carries it, else what the entry says.
func recordedStep(agentID string, e ActorEntry) TurnStep {
	if e.Recorded != nil {
		s := *e.Recorded
		if s.AgentID == "" {
			s.AgentID = agentID
		}
		return s
	}
	return TurnStep{AgentID: agentID, Epoch: e.Epoch, Step: e.Step, Pos: e.Pos, Entries: bytes.Clone(e.Body), CommittedAt: e.At}
}
