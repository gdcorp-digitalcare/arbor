package domain

import (
	"context"
)

// Behavior is what an actor does: the one function the kernel calls when
// messages are due (docs/2026-10-04-design-kernel.md §2). Every actor definition has
// exactly one. The runtime owns claims, leases, step commits and resume;
// the behavior owns what happens inside a step (the script host with the
// loop in production; a Go stand-in in tests).
type Behavior interface {
	// Receive prepares an activation of a claimed actor over its batch. A
	// behavior that needs the turn the previous claim left unfinished asks
	// the activation (Unfinished): the claim's own, or the ledger's.
	Receive(ctx context.Context, in Activation) (Turn, error)
}

// Turn is one activation. The kernel calls Step until a step is Done,
// passing any messages the wake policy let in since the last step (mid-turn
// merge). Messages handed to a step are consumed when that step commits.
type Turn interface {
	Step(ctx context.Context, more []Message) (Step, error)
}

// Activation is what a behavior sees at the start of a turn.
type Activation struct {
	Session  Session
	Agent    Agent
	Identity Identity  // the derived per-turn identity
	Batch    []Message // everything the wake policy delivered
	Deltas   DeltaSink // nil when the agent is not exposed

	// Meter is the meter as this activation sees it (docs/2026-10-04-design-kernel.md
	// §7): the sums and caps of every scope its commits count in, at the
	// claim, plus what the turn staged since. A recorded call asks it
	// first (MeterView.Allows); nil (the caller is not the runtime) allows
	// everything.
	Meter *MeterView

	// Ledger is the claimed agent's own ledger, read by its index from any
	// point (docs/2026-10-04-design-kernel.md §2 "The ledger reader"). The runtime
	// binds it to the agent; nil when the caller is not the runtime.
	Ledger LedgerReader

	// Resume is the claim's unfinished turn (Claim.Resume): the steps since
	// the actor's last final step, oldest first, as UnfinishedTurn reads
	// them from Ledger at Agent.Epoch. It means something only when
	// ResumeGiven, and Unfinished is how a behavior reads it.
	Resume []TurnStep
	// ResumeGiven says the runtime set Resume, so a nil Resume is the claim's
	// "no unfinished turn" and nobody reads the ledger for it again; false
	// when the caller is not the runtime, and Unfinished then reads Ledger.
	ResumeGiven bool

	// Prior is every step the runtime committed at the epoch before
	// Agent.Epoch, oldest first, as the store keeps them (CommittedStep:
	// their Pos is not known). The runtime gives it (PriorGiven) only when
	// every commit it made at that epoch succeeded and the claim's epoch is
	// the next one: a claim is the only thing that moves an actor's epoch,
	// and the kernel's fence admits a step at an epoch only from that
	// epoch's holder, so no other step of that epoch exists and no other
	// epoch came between. A behavior may read it in place of the ledger's
	// rows of that epoch; false when the caller is not the runtime.
	Prior      []TurnStep
	PriorGiven bool

	// StepNo is the step in flight, as the kernel counts it (checkpoints
	// move it); nil when the caller is not the runtime. Use StepNumber.
	StepNo func() int

	// Activity tells the runtime the turn is making progress. The runtime's
	// stall watchdog cancels a turn that reports nothing for StallTimeout;
	// deltas and step commits stamp it on their own, so a behavior calls it
	// on tool start, tool finish, and every model response. Nil when the
	// caller is not the runtime; use MarkActive, which is nil-safe.
	Activity func()

	// Drain returns the messages that became due since the claim (or the
	// last drain) and that the wake policy lets in mid-turn, marking them
	// consumed by the step in flight. The engine calls it before each model
	// call so a child report or a client event arriving mid-turn reaches
	// the model at the next step boundary (model.md §7.2). Nil when the
	// caller is not the runtime; the engine then merges nothing.
	Drain func(ctx context.Context) []Message

	// Interrupts fires when a message the wake policy would let in becomes
	// due mid-turn and the agent's wake module escalates new messages
	// (onNewMessage redirect or interrupt, model.md §7.2a). It is buffered
	// (one pending signal; later ones are dropped while it is unread) and
	// never closed. The engine decides what a signal does: cancel the model
	// call in flight (redirect) or the turn (interrupt), or nothing (a tool
	// is running under redirect, the redirect cap is spent, children are
	// live under interrupt), in which case the message is merged at the next
	// step boundary through Drain. Nil for steer, and when the caller is not
	// the runtime.
	Interrupts <-chan Interrupt

	// Checkpoint commits a non-final step right now, mid-step, so the
	// journal records what happened before the behavior goes on (model.md
	// §7.2 commit points). s carries what to record (Recorded, Meter) and
	// what the call it records staged (Send, Labels); the
	// runtime adds whatever this step consumed and has not yet committed
	// (inbox seqs, subscription cursors). State, when set, is the agent's
	// state as of this call (a module tool changed its key of it,
	// StepCall.UpdateState) and forces the commit; Status and Done are the
	// step's own and are ignored here. The step counter then advances, so
	// the Step the behavior eventually returns for "this step" commits as
	// the next step number. A behavior uses it to journal the assistant
	// entry with its requested tool calls BEFORE executing any of them, so
	// a reclaim knows which calls were in flight; tool results then commit
	// as the next row.
	//
	// Whether a call actually commits depends on the runtime's commit
	// policy: every-event always commits; every-model-call commits when the
	// call stages something or is marked ModelResponse; on-effect commits
	// only when it stages something. Anything staged (a send to an actor or
	// an outbox, a label, a binding) forces a commit: it lands at the
	// step boundary that journals the call that staged it (model.md §7.2),
	// so a crash can never leave a journaled spawn result without its child.
	// A declined checkpoint's entries, meter and published facts (ToNoOne)
	// ride ahead of whatever commits next. Pass the step's ctx so the row
	// carries the step's trace context. Every call counts as activity. Nil
	// when the caller is not the runtime.
	Checkpoint func(ctx context.Context, s Step, opts ...CheckpointOpts) error
}

// CheckpointOpts qualifies a Checkpoint call for the commit policy.
type CheckpointOpts struct {
	ModelResponse bool // the entries are a model response (with its requested tool calls)
	// Call marks the entries as a recorded call's result (an actor's
	// ctx.call, docs/2026-10-04-design-kernel.md §9): it commits under every policy,
	// because a handler resumed after a crash returns it instead of
	// running the call again.
	Call bool
}

// Staged says the step stages something that forces a commit: a send that
// is not a published fact, a label, a binding, or a withdrawal.
func (s Step) Staged() bool {
	if len(s.Labels) > 0 || len(s.Subscribe) > 0 || len(s.Withdraw) > 0 {
		return true
	}
	for _, x := range s.Send {
		if x.To != ToNoOne {
			return true
		}
	}
	return false
}

// Unfinished is the turn the previous claims left without its final step:
// the claim's own when the runtime handed it over (ResumeGiven, even when it
// holds none), else what UnfinishedTurn reads from r, the reader of the
// actor's ledger (nil: none), at the activation's epoch.
func (in Activation) Unfinished(ctx context.Context, r LedgerReader) ([]TurnStep, error) {
	if in.ResumeGiven {
		return in.Resume, nil
	}
	return UnfinishedTurn(ctx, r, in.Agent.ID, in.Agent.Epoch)
}

// StepNumber is the step in flight; 0 when the caller is not the runtime.
func (in Activation) StepNumber() int {
	if in.StepNo == nil {
		return 0
	}
	return in.StepNo()
}

// MarkActive calls Activity when it is set.
func (in Activation) MarkActive() {
	if in.Activity != nil {
		in.Activity()
	}
}

// DeltaSink is the agent's live stream: streamed tokens and a tool's
// progress frames. Best-effort, never journaled, never in the ledger or the
// outbox.
type DeltaSink interface {
	Delta(ctx context.Context, text string)
	// ToolProgress writes one StreamKindToolProgress frame.
	ToolProgress(ctx context.Context, p ToolProgress)
}
