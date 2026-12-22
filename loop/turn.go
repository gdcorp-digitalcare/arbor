package loop

import (
	"log/slog"

	"github.com/loaapp/arbor/domain"
)

// run is one turn: what several stages of the pipeline share (pipeline.go)
// and the step builder. A feature's own state is a small struct owned by its
// file, on the turn only because another stage reads it.
type run struct {
	e     *Engine
	req   domain.LoopRequest
	agent domain.Agent
	log   *slog.Logger
	cfg   turnConfig
	// tools is the turn's tool table: what may be called, what the model is
	// offered, the guards, the fork's mode (tools.go).
	tools *table
	// b is the step builder (builder.go): what the turn's steps commit.
	b *stepBuilder
	// conv is the conversation the request is built from.
	conv conversation
	// gen is the turn's model calls (the recorded model call).
	gen modelCalls
	// replay is a replay fork's record (replay.go); nil in any other session.
	replay *replayState
	// icpt is the session's table of intercepts (intercept.go); modelIcpt
	// the model's stub or fault row (replay.go), nil for any other.
	icpt      *interceptState
	modelIcpt *modelIntercept

	// Feature state other stages read.
	memory memoryState // the transcript index and the memory tools (memory.go)
	hold   holdTurn    // the held calls (held.go)
	kids   childTurn   // reports, joins and spawns (subagents.go)
	end    closing     // the closing call and the budget's end (cycles.go)
	leak   leakState   // the leaked-call guard (leakguard.go)
	// emptyAsks is the run of empty completions just asked again (cycles.go).
	emptyAsks int
	// pauses is the run of paused responses just continued (pause.go).
	pauses     int
	esc        *escalation    // the new-message policy (interrupt.go)
	supervisor supervisorTurn // the supervisor's note numbering (supervisor.go)
	mock       mockTurn       // the generated answers of mock tools (mock.go)
	prog       programs       // the run tool's programs (program.go)
	// typedReply is the typed final reply's retries and note (reply.go).
	typedReply replyTurn
	// wire is the JSON of the request's items as the turn last marshalled
	// them (wire.go).
	wire itemWire
}

// turnConfig is what the turn reads once at its start: its bounds
// (Config.Knob), the surface's tuning when the agent is exposed, and the
// speakers named on user items (a root admitting more than one role, else
// nil).
type turnConfig struct {
	maxCalls, maxParallel int
	exposure              domain.HTTPConfig
	voices                *voices
}

// conversation is what the model's request is built from: the window of
// prior turns and the resumed epoch (as journaled, with each item's epoch
// for compaction provenance), what this run journaled, what is pending for
// the next call, and how the window was cut.
type conversation struct {
	// resumeSteps is the turn the previous claim left unfinished, the claim's
	// own at the start (Activation.Resume) or else read from the agent's own
	// ledger (domain.UnfinishedTurn): its committed steps, oldest first; nil
	// when there is none.
	resumeSteps []domain.TurnStep
	// walked is the journal read whole once, when the activation needs it
	// (walkJournal); nil otherwise.
	walked  *journalWalk
	history []domain.Item // the window and the resumed epoch, as journaled
	epochs  []int64       // the epoch of each history item, for compaction provenance
	journal []domain.Item // everything this run added to the journal, in order
	// pending are items produced since the last checkpoint: user items for
	// the model's next call, and, without a Checkpoint, everything. Under
	// the builder's mu where held calls take them (heldState).
	pending  []domain.Item
	withheld int // journal items outside the window this activation
	// The context strategy (strategy.go): the one resolved for this
	// activation, and tokens per character as the newest measured step of
	// the history observed it (0 = never).
	strat domain.ContextStrategy
	ratio float64
	// policy is the turn's model policy (preparePolicy): the window its
	// primary states (domain.ModelConfig.ContextWindow) sets the token
	// budget a context module leaves unset, and a fold within the turn
	// summarizes on it.
	policy domain.ModelPolicy
	// journalFrom is how much of the journal a fold within the turn moved
	// into the history (the summary and what it kept): the request reads
	// the journal from there (compact.go, modelFoldInTurn).
	journalFrom int
	// foldFailed is the items the history held when the newest fold that
	// returned no summary was asked, nil when none failed since the newest
	// summary: the next fold waits for another slack (foldBackedOff).
	foldFailed *domain.FoldFailure
}

// modelCalls is the state of the turn's recorded model calls: how many were
// made this activation, the last call's exchange ref and whether a sink
// failure was logged already (Config.Exchanges), whether text streamed, the
// call ids handed out, and whether the call in flight is the turn's own (one
// a signal may cancel; a compaction's is not).
type modelCalls struct {
	calls    int
	exchange string
	provider string // the provider record the call in flight's candidate named (model.provider on its log lines)
	warned   bool
	streamed bool
	ids      map[string]bool
	seeded   bool // ids holds the history's call ids too (stamp)
	// count is the calls the agent's loop has journaled (domain.CallsState)
	// as this turn has it, counted says the turn journaled some, and lost
	// says the window holds fewer than the count: every id is minted.
	// Under the builder's mu (stepStateBase reads it).
	count    int64
	counted  bool
	lost     bool
	watching bool
	// intercepted is the intercept mode that answered the call in flight
	// in a provider's place (stub, fault; replay.go), its exchange's mark.
	intercepted string
}
