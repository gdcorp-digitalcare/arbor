package loop

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The step builder (docs/2026-10-04-design-agent.md §2, 3c): one place that accumulates
// what a step commits. A checkpoint commits what one model response or one
// tool result recorded, with the effects its call staged; the turn's final
// step is the result (domain.LoopResult) the host commits, with what the run
// staged outside any call and, when the turn ended on its calls, what those
// calls staged. Activation.Checkpoint is called from commit, and only there.

// effects is what a tool call (or the run itself, outside any call) staged
// for a step: a call's own bucket splits when the call is journaled: its
// sends, labels and state change (takeEffects) commit with the call's result,
// in that checkpoint (model.md §7.2: effects land at the step boundary); the
// join and the children bookkeeping merge into the run's. A join ends the
// turn, so the step that answered it is the final one and its record and
// deadline wake commit with it (finish). The run's own sends and labels
// (staged outside any call: a checkup's next wake, an approval's timeout
// wake, a join's deadline wake, a spawn recovered on resume) commit with the
// final step, through the result.
type effects struct {
	// sends are the sends to actors, in the order staged: spawns, messages,
	// wakes, and the terminates a close (or supervisor.terminate) sends its
	// children, whose subtrees close with the call's result.
	sends  []domain.Send
	labels map[string]string
	// withdraw are the pending messages the agent sent itself that the
	// step takes back (Step.Withdraw): a wake that can only arrive stale
	withdraw []string
	join     *joinStage
	// noProgress is the reason the step adds nothing the turn can build on
	// (domain.NoteNoProgress), empty for a step that does: an empty
	// completion.
	noProgress string
	// events are ledger events (state transitions): a tool call's own
	// bucket keeps them with the call (execute moves them onto its outcome,
	// merge leaves them); the run's are what the next checkpoint carries.
	events []domain.LedgerEventInput
	// childrenCleared is which children's durable "reported" entry
	// (state.children) is dropped at the end of the turn: a child_event
	// closed (noteConsumed; it will not report again, and its row's own
	// status already says "closed") or a send to a child (a new task is
	// owed a new report, model.md §7.3a). Harmless to list an id that was
	// never in the set.
	childrenCleared []string
	// foreign are the sends to another agent's outbox (the supervisor's
	// replies for a parked root, §7.8), in call order; they commit with
	// the final step, numbered there (finish).
	foreign []domain.Send
	// stateChanged says the call changed the agent's state: a module tool
	// its key (domain.StepCall.UpdateState), or a loop tool the agent's own
	// (skill_load, tool_load, set_status: domain.AgentState). The call's
	// result commits the state with it.
	stateChanged bool
	// continues says a call of a tool that ends the turn (join) found
	// nothing to wait for: every listed child had already reported, in
	// this turn or an earlier one. The turn goes on and the model reads
	// the result, since nothing would wake the agent again otherwise.
	continues bool
}

// joinStage is what the join calls of a turn asked for, merged: the
// children to wait for (call order, no repeats), the latest deadline and the
// timeout that set it, and the first status note. The join's id and its
// deadline wake are made once, at the end of the turn (joinState), so any
// number of join calls make one join and one wake.
type joinStage struct {
	children []string
	// named is how the model named each child (id → the name or id it
	// wrote): what the call's result reads back. The join keeps ids.
	named    map[string]string
	deadline time.Time
	timeout  time.Duration
	message  string
	note     string // the call's own remark for its result (children already reported); not merged
}

// addJoin merges a join call into the effects: the children unioned, the
// later deadline kept, the first status note kept.
func (s *effects) addJoin(j *joinStage) {
	if j == nil {
		return
	}
	if s.join == nil {
		c := *j
		c.children = append([]string(nil), j.children...)
		c.named = map[string]string{}
		for id, n := range j.named {
			c.named[id] = n
		}
		s.join = &c
		return
	}
	s.join.children = union(s.join.children, j.children)
	for id, n := range j.named {
		if _, ok := s.join.named[id]; !ok {
			s.join.named[id] = n
		}
	}
	if j.deadline.After(s.join.deadline) {
		s.join.deadline, s.join.timeout = j.deadline, j.timeout
	}
	if s.join.message == "" {
		s.join.message = j.message
	}
}

// union is a followed by what of b is not in a, in order.
func union(a, b []string) []string {
	out := append([]string(nil), a...)
	for _, x := range b {
		if !contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// merge appends what one tool call staged; a later label wins, joins merge
// (addJoin). Events are not merged: they commit with the call that staged
// them.
func (s *effects) merge(o *effects) {
	s.sends = append(s.sends, o.sends...)
	s.withdraw = append(s.withdraw, o.withdraw...)
	for k, v := range o.labels {
		if s.labels == nil {
			s.labels = map[string]string{}
		}
		s.labels[k] = v
	}
	s.addJoin(o.join)
	s.childrenCleared = append(s.childrenCleared, o.childrenCleared...)
	s.foreign = append(s.foreign, o.foreign...)
}

// takeEffects moves the call's sends, labels and state change out of the
// bucket (they commit with its result), leaving what merges into the run's
// (the join, the children).
func (s *effects) takeEffects() effects {
	fx := effects{sends: s.sends, labels: s.labels, withdraw: s.withdraw, stateChanged: s.stateChanged, continues: s.continues}
	s.sends, s.labels, s.withdraw, s.stateChanged, s.continues = nil, nil, nil, false, false
	return fx
}

// stepBuilder accumulates what the turn's steps commit: the run's staged
// effects, the result handed to the host (recorded entries, sends, notes,
// the audit, the meter and the model accounting), the agent's state as the
// final step commits it, what tools changed of it, the children closed, and
// the meter view the caps are read from. mu guards it and every feature's
// state that tool calls write (the calls of one response run on their own
// goroutines).
type stepBuilder struct {
	mu     sync.Mutex
	staged effects
	res    domain.LoopResult
	// state is the agent's state as the final step commits it.
	state json.RawMessage
	// steps is what module tools did to the state, and the journal
	// placeholders (stepcall.go); status the task status a set_status of
	// this turn set (status.go), nil when none did.
	steps  stepState
	status *domain.TaskStatus
	// closed is every child a call of this turn closed (close,
	// supervisor.terminate), committed with the call's result or with the final
	// step: the wrap-up lever does not close them twice.
	closed []string
	// ending says the step in flight ended the turn on its calls (a join, a
	// call held for approval): it is the turn's final step, so what it
	// journals is not checkpointed but handed to the host's final commit
	// (LoopResult.FinalEntries), with everything its calls staged (model.md
	// §7.2 "The step is the only unit").
	ending bool
	// meter is the activation's view of the meter (Activation.Meter), or,
	// when the host gave none, the loop's own over the agent and session
	// rows, to which it adds what it stages (own).
	meter    *domain.MeterView
	ownMeter bool

	// What commit needs of the turn: the agent, the host's checkpoint (nil:
	// everything is the host's final step), and the state a checkpoint
	// commits when a call changed it (stepStateBase).
	self       string
	checkpoint func(context.Context, domain.Step, ...domain.CheckpointOpts) error
	stateBase  func() json.RawMessage
}

// newStepBuilder starts the turn's builder over the activation.
func newStepBuilder(tc domain.Activation) *stepBuilder {
	a := tc.Agent
	b := &stepBuilder{state: a.State, meter: tc.Meter, self: a.ID, checkpoint: tc.Checkpoint}
	if b.meter == nil {
		b.meter, b.ownMeter = domain.NewMeterView(a, nil, tc.Session), true
	}
	return b
}

// record is what one checkpoint commits: the items journaled, whether they
// are a model response, their cost record, the ledger events of the call
// they answer (after whatever the run staged since the last checkpoint) and
// the effects it staged.
type record struct {
	// entries are journaled ahead of the items: step entries that are no
	// conversation item (a program's inner calls, program.go)
	entries []json.RawMessage
	items   []domain.Item
	model   bool
	cost    domain.Meter
	events  []domain.LedgerEventInput
	fx      effects
}

// commit journals a record through the runtime's Checkpoint, with its cost,
// the ledger events and the effects the call these items answer staged: a
// spawn's child and boot commit with the row that journals the spawn's
// result (§7.2), and effects force the commit whatever the policy. Without
// a Checkpoint everything lands in the result for the host; so does the
// turn's final step when it ended on its calls (ending), which the host
// commits final.
func (b *stepBuilder) commit(ctx context.Context, rec record) error {
	raws := make([]json.RawMessage, 0, len(rec.entries)+len(rec.items))
	raws = append(raws, rec.entries...)
	for _, it := range rec.items {
		raws = append(raws, mustJSON(it))
	}
	b.res.Entries = append(b.res.Entries, raws...)
	b.stageMeter(rec.cost)
	events := b.takeEvents(rec.events)
	fx := rec.fx
	if closed := domain.SentTerminates(b.self, fx.sends); len(closed) > 0 {
		b.mu.Lock()
		b.closed = append(b.closed, closed...)
		b.mu.Unlock()
	}
	// the loop's own kinds are its notes (and, what something outside must
	// hear, emitted as well); anything else is emitted (domain.LoopEntries)
	notes, facts := domain.LoopEntries(events)
	if b.checkpoint == nil || b.ending {
		// No runtime (everything is the host's step), or the turn's final
		// step: the host commits it, with what its calls staged.
		b.mu.Lock()
		b.res.Send = append(b.res.Send, facts...)
		b.res.Notes = append(b.res.Notes, notes...)
		b.staged.merge(&effects{sends: fx.sends, labels: fx.labels, withdraw: fx.withdraw})
		if b.checkpoint != nil {
			b.res.FinalEntries = append(b.res.FinalEntries, raws...)
			b.res.FinalMeter = domain.MergeMeters(b.res.FinalMeter, rec.cost)
		}
		b.mu.Unlock()
		return nil
	}
	step := domain.Step{Recorded: mustJSON(raws), Notes: notes, Meter: rec.cost,
		Send:     append(facts, fx.sends...),
		Labels:   fx.labels,
		Withdraw: fx.withdraw}
	if fx.noProgress != "" {
		step.Notes = append(step.Notes, domain.NoProgressNote(fx.noProgress))
	}
	if fx.stateChanged {
		// a module tool changed its key of the state, or a loop tool the
		// agent's own (skills, the tool set, its status): it commits with
		// the call's result, so a resumed turn has it (stepcall.go)
		step.State = b.stateBase()
		// and what the agent shows of itself with it (its status, ...)
		step.Projection = domain.ProjectAgent(step.State)
	}
	return b.checkpoint(ctx, step, domain.CheckpointOpts{ModelResponse: rec.model})
}

// result is the turn's final step as the host commits it: the result so far
// with the exit, the reply and the state the end-of-turn stages settled
// (nil: unchanged), and, in order, the sends the run staged to actors, what
// it sent outside and published as it went, the supervisor's replies on a root's
// outbox, and the facts staged since the last checkpoint.
func (b *stepBuilder) result(exit, reply string, streamed bool, state json.RawMessage) domain.LoopResult {
	res := b.res
	res.Exit, res.Reply, res.Streamed = exit, reply, streamed && reply != ""
	res.State = state
	b.mu.Lock()
	res.Send = append(append([]domain.Send(nil), b.staged.sends...), b.res.Send...)
	res.Send = append(res.Send, b.staged.foreign...)
	notes, facts := domain.LoopEntries(b.staged.events)
	res.Send = append(res.Send, facts...)
	res.Notes = append(res.Notes, notes...)
	res.Labels = b.staged.labels
	res.Withdraw = append([]string(nil), b.staged.withdraw...)
	if len(res.Withdraw) == 0 {
		res.Withdraw = nil
	}
	b.staged.foreign = nil
	b.staged.events = nil
	b.mu.Unlock()
	return res
}

// takeEvents empties the run's staged ledger events and returns them
// followed by extra.
func (b *stepBuilder) takeEvents(extra []domain.LedgerEventInput) []domain.LedgerEventInput {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.staged.events) == 0 {
		return extra
	}
	out := append(b.staged.events, extra...)
	b.staged.events = nil
	return out
}

// withdraw stages the withdrawal of pending messages the agent sent itself
// (their ids) with the turn's final step: a wake that can only arrive
// stale. Callers do not hold mu.
func (b *stepBuilder) withdraw(ids ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.withdrawLocked(ids...)
}

// withdrawLocked is withdraw for a caller holding mu; an empty id (a hold
// or a join recorded before it kept its wake's) is skipped.
func (b *stepBuilder) withdrawLocked(ids ...string) {
	for _, id := range ids {
		if id != "" {
			b.staged.withdraw = append(b.staged.withdraw, id)
		}
	}
}

// stageEvent stages a ledger event for the next checkpoint (or the step's
// output): a transition the run made outside any tool call.
func (b *stepBuilder) stageEvent(kind string, payload any) {
	b.mu.Lock()
	b.staged.events = append(b.staged.events, domain.LedgerEventInput{Kind: kind, Payload: mustJSON(payload)})
	b.mu.Unlock()
}

// stageWith runs fn on the effects a tool call writes: the call's own bucket
// when its handle carries one (merged in call order afterwards, so
// concurrent calls stage deterministically), else the run's, under mu (a
// nil call: the run's own work, a checkup, a spawn recovered on resume).
func (b *stepBuilder) stageWith(call domain.ToolCall, fn func(s *effects)) {
	if h, ok := call.(*callHandle); ok && h.stage != nil {
		fn(h.stage)
		return
	}
	b.mu.Lock()
	fn(&b.staged)
	b.mu.Unlock()
}

// stageCallEvent stages a ledger event with the tool call in progress: it
// commits with the call's result.
func (b *stepBuilder) stageCallEvent(call domain.ToolCall, kind string, payload any) {
	ev := domain.LedgerEventInput{Kind: kind, Payload: mustJSON(payload)}
	b.stageWith(call, func(s *effects) { s.events = append(s.events, ev) })
}

// emit stages one outbox event for the client.
func (b *stepBuilder) emit(kind string, payload map[string]any) {
	b.mu.Lock()
	b.res.Send = append(b.res.Send, domain.Send{To: domain.ToOutside, Type: kind, Body: mustJSON(payload)})
	b.mu.Unlock()
}

// audit appends one row to the turn's audit.
func (b *stepBuilder) audit(fields map[string]any) {
	b.mu.Lock()
	b.res.Audit = append(b.res.Audit, mustJSON(fields))
	b.mu.Unlock()
}

// notice is an audit entry that is also the loop's ledger event of kind
// (a guardrail's or the budget's notice: guardrail_warn, guardrail_block,
// budget_denied), staged for the next checkpoint, so it lands in the step
// where it happened (defect pass P3), as context_compacted does; its
// payload is the audit entry.
func (b *stepBuilder) notice(kind string, fields map[string]any) {
	b.audit(fields)
	b.stageEvent(kind, fields)
}

// stageMeter counts what the loop stages on its own view of the meter, when it
// owns one (no host gave it a view); a host's view counts what its
// checkpoints take.
func (b *stepBuilder) stageMeter(m domain.Meter) {
	if b.ownMeter {
		b.meter.Add(m)
	}
}
