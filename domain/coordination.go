package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Error codes owned by the coordination layer.
const (
	CodeLeaseHeld   = "conflict.lease_held"
	CodeAgentClosed = "conflict.agent_closed"
	// CodeActorMoved refuses an insert whose precondition failed
	// (Message.IfLedgerHead): the actor committed a step since the caller
	// read it. Nothing was stored; read the actor again and decide again.
	CodeActorMoved        = "conflict.actor_moved"
	CodeSessionClosing    = "conflict.session_closing"
	CodeStepOrder         = "conflict.step_order"
	CodeTurnFinal         = "conflict.turn_final"
	CodeInvalidTransition = "conflict.invalid_transition"
	CodeDuplicate         = "conflict.duplicate"
	CodeStaleVersion      = "conflict.stale_version"
	// CodeNotAddressable is a send to an address the sender does not hold
	// (Holds, §7.3b): not itself, its parent, a child, or one granted to it.
	// The commit that staged it is refused whole; a bundle sending to
	// strangers is a bug, not a retry.
	CodeNotAddressable = "conflict.not_addressable"
	// CodeStoreRetry is a store transaction the database aborted to break a
	// conflict between concurrent ones (a deadlock, a serialization
	// failure). Nothing of it was applied, so the same call may be made
	// again; it is retryable, and a store retries it a few times itself
	// before surfacing it.
	CodeStoreRetry = "conflict.store_retry"
	// CodeParked is returned by a behavior that refuses to resume a crashed
	// turn (a tool call was in flight whose tool's interrupted setting is
	// park, InterruptPark). The runtime parks the
	// agent whatever the crash policy says: a park is a decision, not a
	// failure to retry.
	CodeParked = "conflict.parked"
	// CodeBudgetExhausted refuses a new user message to a session whose
	// budget is spent when the app's budget says onExhausted: refuse
	// (model.md §10.2): no turn starts, so nothing more is spent.
	CodeBudgetExhausted = "conflict.budget_exhausted"
	// CodeSessionOpen refuses to archive or purge a session that is not
	// closed (ArchiveSession, DeleteSession): terminate it first.
	CodeSessionOpen = "conflict.session_open"
	// CodeNotConsumable refuses a commit that consumes a message it may
	// not: one not in the committing agent's inbox, already consumed, or
	// not yet due at the commit's now (a timer before its time). A step
	// consumes what a claim or a drain handed it; anything else is a bug
	// in the caller, not a retry. The whole commit is refused.
	CodeNotConsumable = "conflict.not_consumable"
)

// NotConsumable is the refusal of a commit consuming seq.
func NotConsumable(agentID string, seq int64, why string) *Error {
	return Conflict(CodeNotConsumable, fmt.Sprintf("agent %s may not consume message %d: %s", agentID, seq, why)).WithRetryable(false)
}

// CodeNotWithdrawable refuses a commit that withdraws a message that is
// not its actor's to withdraw: one another actor sent, or one addressed
// to another actor (Step.Withdraw, CheckWithdrawal).
const CodeNotWithdrawable = "conflict.not_withdrawable"

// NotWithdrawable is the refusal of agentID's withdrawal of message id.
func NotWithdrawable(agentID, id, why string) *Error {
	return Conflict(CodeNotWithdrawable, fmt.Sprintf("agent %s may not withdraw message %s: %s", agentID, id, why)).WithRetryable(false)
}

// SessionOpen is the refusal to delete a session that is not closed.
func SessionOpen(sessionID string, status SessionStatus) *Error {
	return New(CodeSessionOpen, fmt.Sprintf("session %q is %s, not closed: terminate it first, then delete it once it has closed", sessionID, status))
}

// Claim is the result of winning an agent: the post-claim row, the messages
// due at claim time (bindings' deliveries among them), and, when the
// agent's newest step is not final, its unfinished turn: every step since
// its last final step, across however many epochs the turn took, oldest
// first (the runtime's: it counts a crash and records it, and hands it to the
// behavior as Activation.Resume; the same turn UnfinishedTurn reads from the
// ledger). A claim that resumes a
// turn counts a failure (FailedTurns), unless the agent is parked: then the
// turn was cut by a cap's stop, the kernel's hold, not a crash.
type Claim struct {
	Agent  Agent
	Due    []Message
	Resume []TurnStep
}

// RootInstance is an instanced root's row made on demand (model.md §4
// "Route modes"): the row (no parent; InstanceKey set; Name
// InstanceName(Definition, key)), its boot message, and the bindings its
// definition makes for it (each targeting it: what it declares it
// watches, the session's facts). Its stream binding the store makes when it is
// exposed (IsExposed). A
// binding of another root over its definition or the forest needs nothing
// new: it matches the instance's entries by its definition.
type RootInstance struct {
	Agent      Agent
	Definition string
	Boot       Message
	Bindings   []Binding
}

// BudgetLeverPayload is a budget_lever event's payload: a lever the
// platform pulled on its own under budget pressure (§10.2), and on what.
type BudgetLeverPayload struct {
	Lever    string   `json:"lever"`
	Children []string `json:"children,omitempty"`
}

// Budget levers the platform pulls itself (BudgetLeverPayload.Lever).
const (
	// BudgetLeverCloseIdleChildren: at the end of a parent's turn in
	// wrap_up or exhausted, its children that have reported and that the
	// turn sent nothing to are closed (model.md §7.3a, §10.2).
	BudgetLeverCloseIdleChildren = "close_idle_children"
)

// The places a turn_crashed record was written (TurnCrashedPayload.Recorded).
const (
	CrashRecordedCrash  = "crash"
	CrashRecordedResume = "resume"
)

// TurnCrashedPayload is a turn_crashed event's payload: a turn that ended
// without its final step. The epoch, the last step it committed (the
// marker itself, when the node recorded the end), why (one of the TurnEnd
// reasons), and the error when the reason is a crash.

type TurnCrashedPayload struct {
	Epoch  int64  `json:"epoch"`
	Step   int    `json:"step"`
	Reason string `json:"reason"`
	Error  string `json:"error,omitempty"`
	// Recorded says where the event was written: "crash" (the marker the
	// ending node committed) or "resume" (the first commit of the turn that
	// resumes it, when the ending node could not write: its lease was gone,
	// or the store refused).
	Recorded string `json:"recorded"`
	// Policy is the lifetime crash policy the marker was written under
	// (retry), and Watchdog why the watchdog ended it (stalled,
	// max_turn_duration) when Reason is watchdog.
	Policy   string `json:"policy,omitempty"`
	Watchdog string `json:"watchdog,omitempty"`
	// Provider says the model, not the bundle, failed (a crash marker): the
	// park that spends lifetime.max_retries reads it back from the ledger to
	// decide on a retry wake. It is the crash history the runtime reads; a
	// step records nothing else about how its turn ended.
	Provider bool `json:"provider_error,omitempty"`
	// Crash is the crash as a park says it ({code?, reason}, CrashCauseOf:
	// the code of a domain error, the reason bounded to CrashReasonMax),
	// written with the marker; the max_retries park reads the last one back
	// as its own crash. Absent on a marker with no error (a watchdog's).
	// Not the payload's reason, which is how the turn ended (TurnEnd*).
	Crash *CrashCause `json:"crash,omitempty"`
	// Batch is the batch the turn was claimed with, by the seqs of its
	// messages (the positions of their message rows; at most
	// TurnCrashedBatchMax, BatchMore counting the rest): a turn that
	// crashes before its first step consumed nothing, and this is what it
	// held. Absent on a record the resuming turn writes (Recorded
	// "resume"), which never saw the ended turn's batch.
	Batch     []int64 `json:"batch,omitempty"`
	BatchMore int     `json:"batch_more,omitempty"`
}

// TurnCrashedBatchMax is the most seqs a turn_crashed row names of its
// turn's batch.
const TurnCrashedBatchMax = 8

// CrashBatch is a turn's batch as its turn_crashed row records it: the
// first TurnCrashedBatchMax seqs and how many more.
func CrashBatch(seqs []int64) ([]int64, int) {
	if len(seqs) <= TurnCrashedBatchMax {
		return append([]int64(nil), seqs...), 0
	}
	return append([]int64(nil), seqs[:TurnCrashedBatchMax]...), len(seqs) - TurnCrashedBatchMax
}

// TurnCrashedMarked is where a marker step's turn_crashed event says it
// was written (TurnCrashedPayload.Recorded).
const TurnCrashedMarked = "crash"

// Why a turn ended without its final step (model.md §7.2 "The step is the
// only unit"): a turn ends final, or it ends with one of these. They are
// the turn_crashed reason, the turn span's and metric's exit, and the node
// event's.
const (
	TurnEndCrash     = "crash"      // the behavior failed, or the store refused a commit
	TurnEndLeaseLost = "lease_lost" // the lease went (evicted, renewal not kept, given up unproven at the margin, re-hosted); also what the resuming turn records for an end nobody wrote
	TurnEndWatchdog  = "watchdog"   // stalled, or ran past max_turn_duration, under the retry policy
	TurnEndShutdown  = "shutdown"   // the node is stopping; committed steps stand
	TurnEndStale     = "stale"      // the store fenced a commit: our epoch is history
	// TurnEndStopped: a commit crossed a cap's stop and the kernel held the
	// actor (docs/model.md §2.7). The crossing commit is the cut: nothing
	// more is written, the turn stays unfinished, and the unpark that
	// releases the actor resumes it. Never a turn_crashed reason.
	TurnEndStopped = "stopped"
)

// LedgerEventInput is one typed platform decision to record; the store
// gives it a position at the commit.
type LedgerEventInput struct {
	Kind    string
	Payload json.RawMessage
}

// Ledger event kinds.
const (
	LedgerEventSpawn = "spawn" // a child was created (written by the store)
	// LedgerEventBudgetDenied and LedgerEventBudgetLever are the loop's
	// own entries about its budget levers (§10.2, §10.3), not the
	// kernel's: the kernel's fact is cap_reached (TypeCapReached).
	LedgerEventBudgetDenied   = "budget_denied"     // a lever refused something (§10.3)
	LedgerEventBudgetLever    = "budget_lever"      // the loop pulled a lever itself (BudgetLeverPayload, §10.2)
	LedgerEventGuardrailBlock = "guardrail_block"   // a tool call was blocked: a repeating failure, or the settings' guardrails (rule, cap, repeat, signature)
	LedgerEventGuardrailWarn  = "guardrail_warn"    // a tool call a warn rule matched ran, and is on the record
	LedgerEventPark           = "park"              // the runtime parked the agent
	LedgerEventUnpark         = "unpark"            // a parked agent returned to service (UnparkPayload)
	LedgerEventCompacted      = "context_compacted" // the window was folded into a summary (§9)
	// LedgerEventFoldFailed is a fold the model answered with no summary
	// (FoldFailedPayload, K-74): the window stands and the fold is asked
	// again only after the history has grown by another slack.
	LedgerEventFoldFailed = "context_fold_failed"
	// LedgerEventReplyInvalid is a typed final reply the check refused
	// (ReplyInvalidPayload, defect pass P4): the loop's note, in the step of
	// the model call that wrote it.
	LedgerEventReplyInvalid = "reply_invalid"
	// LedgerEventCostCall names one priced thing no item records (a cut
	// model call, an extension's ctx.cost outside a tool call): its body
	// is the CostCall (CostCallNote), read back by StepCallsOf.
	LedgerEventCostCall     = "cost_call"
	LedgerEventModelFailure = "model_failure" // the gateway exhausted every candidate (§8)
	// LedgerEventStatus is the entry an agent emits when its task status
	// changes (TaskStatusPayload, StatusSend, model.md §7.3a); the latest
	// is kept in its own state (AgentState.Status).
	LedgerEventStatus = "status"
	// LedgerEventTurnCrashed records a turn that ended without its final
	// step, whatever the reason (TurnCrashedPayload, TurnEnd*): written
	// with a marker step by the node that saw the end when it still can
	// (crash, watchdog, shutdown), else with the first commit of the turn
	// that resumes it (a killed node, a lost or fenced lease, a refused
	// commit), as lease_lost.
	LedgerEventTurnCrashed = "turn_crashed"

	// State transitions (events.go): the ledger is their record.
	LedgerEventToolsChanged    = "tools_changed"    // the tool set offered to the model changed (ToolsChangedPayload)
	LedgerEventSkillLoaded     = "skill_loaded"     // a skill was loaded (SkillEventPayload, model.md §6 "Skills")
	LedgerEventSkillUnloaded   = "skill_unloaded"   // a skill was unloaded (SkillEventPayload)
	LedgerEventMemoryExtracted = "memory_extracted" // ctx.extract: temporal fact triples handed to a memory service outside the node (MemoryExtractedPayload, §9 "Extraction")
	// An extension's own events are namespaced (`tldr.toolset_loaded`,
	// ValidEventKind) and recorded through ToolCall.RecordEvent.
)

// EntryEvent is the LedgerEntry.Entry of a ledger event row.
const EntryEvent = "event"

// EntryStep is the LedgerEntry.Entry of a committed step row (LedgerEntry.Step
// carries the step itself): one ordered ledger stream interleaves a turn's
// steps with the message/processed/outbox/event rows they produced, instead
// of two separately cursored lists.
const EntryStep = "step"

// EntryWithdrawn is the LedgerEntry.Entry of a withdrawal: a message its
// sender took back before it was consumed (Step.Withdraw), at the
// withdrawing commit's position, as "processed" is a consumption at the
// consuming commit's. Its Seq is the message's.
const EntryWithdrawn = "withdrawn"

// WorkNotice says an agent has something claimable. Merged is how many
// notices for the same actor and hint the watch folded into this one while it
// waited to be handed over (zero for a notice alone): the watch never drops a
// notice, it merges the ones that would say the same thing, and says how many
// it did.
type WorkNotice struct {
	AgentID   string
	SessionID string
	NodeHint  string
	Merged    int
}

// EvictNotice says a node's resident copy of an agent is stale.
type EvictNotice struct {
	AgentID  string
	NewEpoch int64
}

// LedgerEntry is one row of the session ledger in position order: a message
// arrival ("message", at its seq), a consumption ("processed", at the
// consuming commit's position), an outbox event ("outbox", at its pos), a
// platform event ("event"), or a committed step ("step", Step set, allocated
// a position by CommitStep so it interleaves with the rows it caused). This
// is the marble diagram's source and what `arbor admin session watch` tails.
type LedgerEntry struct {
	Pos          int64
	Entry        string // message | processed | withdrawn | outbox | event | step
	Kind         string
	FromAgent    string // empty = client
	ToAgent      string // empty for outbox
	Seq          int64  // message seq for message/processed rows
	Payload      json.RawMessage
	At           time.Time
	Epoch        int64
	TraceContext string
	Step         *TurnStep // set when Entry == EntryStep; nil otherwise
	// OriginPos is, in a forked session, the position this row had in the
	// origin's ledger (0 for a row the fork made itself, and in a session
	// that is not a fork).
	OriginPos int64
	// ForkPoint says this row is the end of a write (WriteEnd): the last row
	// one kernel transaction added to the session's ledger, and so a position
	// a fork may be taken at (ForkCmd.At). A fork's copies keep their
	// origin's.
	ForkPoint bool
	// Speaker is a message row's or an outbox row's speaker
	// (Message.Speaker, OutboxEvent.Speaker); nil for every other entry
	Speaker *Speaker `json:",omitempty"`
	// DeliverAt is a message row's due time when it is later than the
	// row's At (a timer, a send scheduled for later); nil on a message due
	// at its arrival and on every other entry.
	DeliverAt *time.Time `json:",omitempty"`
	// For is an outbox row's audience as the store keeps it
	// (OutboxEvent.For): every participant (the zero value), one, a role,
	// or none; zero on every other entry.
	For EntryFor `json:",omitempty"`
	// Uncarried is an outbox row's mark that no stream binding can carry it
	// (OutboxEvent.Uncarried); false on every other entry.
	Uncarried bool `json:",omitempty"`
}

// DueLater is a message row's LedgerEntry.DeliverAt: its due time when it
// is later than its arrival, nil otherwise. Every store reads it so.
func DueLater(deliverAt, createdAt time.Time) *time.Time {
	if !deliverAt.After(createdAt) {
		return nil
	}
	at := deliverAt.UTC()
	return &at
}

// SweepResult reports what a sweep did.
type SweepResult struct {
	Terminated int
}

// The kernel's store is eight interfaces, named for the model's constructs
// (docs/core-model.md "Three layers"): Sessions, Actors, Participants, Inbox,
// Bindings, Claims, Steps and Ledger. The catalog (package catalog) and the
// directory (package directory) bring their own stores beside it
// (docs/2026-10-04-design-catalog.md). One struct per technology implements the eight;
// a consumer takes the one or two it uses. Every time-dependent method takes
// now explicitly so one contract suite drives every implementation
// deterministically. Postgres implements them with stored procedures; the
// in-memory implementation is the unit-test substrate.

// CoordinationStore is the union of the eight (44 methods; the newest,
// Sessions.TallySessions, is the listing's aggregate): what a
// store implements and what the composition root holds. Nothing else names it (internal/boundaries
// fails a struct field or a parameter of this type outside the root, the
// stores, the contract suite and arbortest): a consumer declares the
// interfaces it uses.
type CoordinationStore interface {
	Sessions
	Actors
	Participants
	Inbox
	Bindings
	Claims
	Steps
	Ledger
}

// Sessions is the session as a whole: making one (from nothing, as a fork
// or from an archive), finding and reading it, its partitions, its caps, ending it, and
// the lifecycle calls its ends owe the resource modules.
type Sessions interface {
	// CreateSession is atomic: session, root rows, boot messages, each
	// exposed root's stream binding (StreamBinding: one carrying the http
	// module, IsExposed; an internal root has none), the bindings given (made
	// after the creator's participant_joined, so a StartNow binding does
	// not deliver it), and one work notice per root, or nothing. A
	// binding's actor target and actor source must be roots being created
	// (not_found.agent); a duplicate id is conflict.duplicate. The
	// partition's mode is applied in the same transaction
	// (PartitionRefusal, with the partition's owed successors holding it);
	// with s.Predecessor set, s is that session's successor: the link is
	// judged first (SuccessorLinkRefusal), and the predecessor's Successor
	// and the deletion of its owed KernelSessionSuccessor row are written
	// with s (model.md §2.1 "The successor").
	CreateSession(ctx context.Context, s Session, roots []Agent, boots []Message, bindings []Binding) error
	GetSession(ctx context.Context, id string) (Session, error)
	// ForkSession copies the origin's ledger up to cmd.At (inclusive) into a
	// new running session, atomically, and writes a fork event on the
	// origin (model.md §20; the rule is PlanFork's). A position that is no
	// row of the origin is req.invalid; a closed origin may be forked.
	ForkSession(ctx context.Context, cmd ForkCmd, now time.Time) (Session, error)
	// ImportSession writes a session from an archive (model.md §2.13
	// "Import"; the rule is PlanImport's), atomically: the session row,
	// its actors, bindings, messages, steps (their entries as the
	// session's own ledger blobs), outbox rows (their payloads likewise,
	// marked pumped), events, each actor's own ledger and the write ends,
	// at positions this store allocates in the archive's order after an
	// imported event; one ModuleSessionImported call owed per module the
	// app uses, carrying that module's export (ImportCallsOf), then, when
	// it is born closed, the close's. A session id that exists, or an
	// agent or binding id, is conflict.duplicate; a head that ends no write
	// of the archive is req.invalid (ErrForkPosition); nothing is written
	// then. The session has no ForkedFrom.
	ImportSession(ctx context.Context, cmd ImportCmd, now time.Time) (Session, error)
	// FindSessions lists the sessions matching f, newest first.
	FindSessions(ctx context.Context, f SessionFilter) ([]Session, error)
	// TallySessions is the listing's own aggregate: it counts the rows
	// FindSessions pages under f, ignoring f.States, f.After and f.Limit and
	// honouring every other filter, and computes only the parts q asks for
	// (SessionTally). The chips and the needs-me flag are read as of f.Now,
	// which the counts and the buckets require (req.invalid, field "now"); the
	// facets read the app's partitions, placements and first creation over
	// f.App, f.Partition and f.Kind only. A done context or a store down is
	// unavailable, as for every read.
	TallySessions(ctx context.Context, f SessionFilter, q TallyQuery) (SessionTally, error)
	// ListPartitions is an app's named partitions (model.md §2), by value:
	// each with its session count, its running sessions, and its last
	// activity (the latest session creation or agent turn). An app with
	// none: empty, never an error.
	ListPartitions(ctx context.Context, app string) ([]PartitionSummary, error)
	// SetCaps replaces the caps of one agent of the session (actor and
	// subtree caps), or the session's own when agentID is "" (session
	// caps): validated with ValidateCaps; not_found.session or
	// not_found.agent (an agent of another session is not found). The sums
	// are untouched and nothing is evaluated: a threshold the new caps put
	// below a sum is reached for MeterView, and a stop holds whoever next
	// commits to its counter. Releasing an actor a stop held is an unpark
	// (usecase SetCaps leaves one).
	SetCaps(ctx context.Context, sessionID, agentID string, caps []Cap) error
	TerminateSession(ctx context.Context, sessionID string, now time.Time) (int, error)
	// ArchiveSession archives a closed session whose archive file was
	// written (docs/2026-10-04-design-archive.md §3), in one transaction: the session
	// must be closed (CodeSessionOpen otherwise) and its ledger head still
	// rec.Head, the position its archive was read at (CodeArchiveStale
	// otherwise: a late write moved it; read it again); every row it owns
	// but its own row goes, as DeleteSession removes them, and the row
	// becomes archived with rec as its archive record (Session.Archive).
	// Archiving an archived session again with the same rec.Ref is a no-op;
	// with another, CodeSessionArchived. not_found.session when there is no
	// such session. An archived session refuses every write that names it
	// (CodeSessionArchived: a post to one of its former actors, a
	// participant, a fact, caps, a terminate, an instance, a fork of it);
	// its reads answer as for a session with no rows, its row aside.
	ArchiveSession(ctx context.Context, sessionID string, rec SessionArchive) error
	// DeleteSession removes a closed or archived session (a purge) and
	// every row it owns, in one transaction (docs/2026-10-04-design-archive.md §4): the session (its
	// participants with it), its actors, their inbox messages, steps, own
	// ledgers and outbox entries, its kernel facts, its bindings with their
	// positions, and what a fork recorded of its rows' origin positions.
	// Nothing of another session is touched: a fork and its origin are
	// separate sessions, and a fork whose origin is deleted keeps its
	// ForkedFrom as it was (the record of where it came from; the origin
	// it names reads not_found). A session that is neither closed nor
	// archived is refused (CodeSessionOpen: terminate it first) and nothing
	// is removed.
	// deleted is false, with no error, when there is no such session, so a
	// second call is a no-op.
	DeleteSession(ctx context.Context, sessionID string) (deleted bool, err error)

	// The lifecycle calls the kernel owes the resource modules
	// (LifecycleCall): the write that closes a session, ForkSession,
	// ArchiveSession and DeleteSession each write one row per module the
	// session's app uses, in their own transaction (a refused or failed
	// write leaves none); a ModuleSessionDeleted row removes the session's
	// other owed rows. The rows outlive the session's: a purged session's
	// calls are still owed.
	//
	// OwedLifecycleCalls lists the owed calls, at most limit (≤ 0: every
	// one), of one session (sessionID "": of every session, existing or
	// not): those never attempted first, oldest first (by id), then the
	// attempted ones by their last attempt, oldest first (then by id), so a
	// call that keeps failing goes to the back of the line and never
	// starves a newer one (DeferLifecycleCall).
	OwedLifecycleCalls(ctx context.Context, sessionID string, limit int) ([]LifecycleCall, error)
	// DeferLifecycleCall records that the owed call id of session
	// sessionID (LifecycleCall.Session, ID) was attempted at at and not
	// made (its module failed, or this node lacks it): it stays owed,
	// AttemptedAt at, behind every call attempted before at. A call owed no
	// more, or not of that session, is a no-op. The session places the row
	// (docs/2026-11-07-design-placement.md §3.4).
	DeferLifecycleCall(ctx context.Context, sessionID string, id int64, at time.Time) error
	// AckLifecycleCall acknowledges the owed call id of session sessionID
	// the module made without error: the row goes. Idempotent: a call owed
	// no more (acknowledged, or superseded by a deleted call), or not of
	// that session, is a no-op.
	AckLifecycleCall(ctx context.Context, sessionID string, id int64) error

	// AdvanceClock advances the session's clock by by (docs/model.md §2.11
	// "The session's clock"): every unprocessed message of the session due
	// later than now has its due moved earlier by by, in one write, so a
	// timer fires as the session's time passes it and no due read changes;
	// one that thereby becomes due at now raises a work notice for its
	// actor, as a message inserted due does. The session's ClockOffset
	// grows by by, and a clock_advanced fact (ClockAdvancedPayload,
	// session-wide) records it at the next position. by is a whole number
	// of milliseconds above zero (ValidClockAdvance: req.invalid); a
	// processed message, and one due at now already, is untouched.
	// Answered with the new offset and how many messages became due.
	// Refused, changing nothing: req.invalid, not_found.session,
	// conflict.session_archived. The session's row is taken first, then
	// its messages', as a commit takes them: a claim or a commit runs
	// wholly before or after it.
	AdvanceClock(ctx context.Context, sessionID string, by time.Duration, now time.Time) (ClockAdvance, error)

	// MarkPartitionErasing marks the app's partition as being erased until
	// until, or clears the mark when until is zero (one method, so the
	// interface grows by one: the clear is the set's zero value). While a
	// mark is set and not past, CreateSession refuses an open into the
	// partition, inside the transaction that writes its row, as
	// conflict.partition_erasing (retryable, PartitionErasing); the
	// session's CreatedAt is the instant the mark is judged against, so
	// the store reads no clock: a mark is past when CreatedAt is not
	// before until. A set over a mark that stands keeps the later until
	// (a renewal never shortens it); a set whose until is already past
	// whatever the clock says admits opens as a cleared one does. A mark
	// outlives nothing: a crashed erase leaves one that stops refusing at
	// its until, and nothing else removes it. app and partition are
	// required (req.invalid); a clear of no mark is a no-op. It is the
	// partition's, not a session's: a router sends it to every handle,
	// since the partition's placement is the placer's, not the store's.
	// The mark's row is its own table, never the session's.
	MarkPartitionErasing(ctx context.Context, app, partition string, until time.Time) error
}

// ClockAdvance is what Sessions.AdvanceClock did: the session's clock
// offset after it, and how many of its messages became due.
type ClockAdvance struct {
	Offset time.Duration
	Due    int
}

// LedgerEventClockAdvanced is the fact Sessions.AdvanceClock writes
// (ClockAdvancedPayload, session-wide, written by the store).
const LedgerEventClockAdvanced = "clock_advanced"

// ClockAdvancedPayload is a clock_advanced fact: by how much the clock
// moved, the session's offset after it, and how many messages became due.
type ClockAdvancedPayload struct {
	ByMS     int64 `json:"by_ms"`
	OffsetMS int64 `json:"offset_ms"`
	Due      int   `json:"due"`
}

// ClockAdvancedEvent is the clock_advanced fact of an advance by by to
// offset that made due messages due.
func ClockAdvancedEvent(by, offset time.Duration, due int) LedgerEvent {
	b, _ := json.Marshal(ClockAdvancedPayload{ByMS: by.Milliseconds(), OffsetMS: offset.Milliseconds(), Due: due})
	return LedgerEvent{Kind: LedgerEventClockAdvanced, Payload: b}
}

// ValidClockAdvance refuses an advance of a session's clock that is not
// a whole number of milliseconds above zero (Sessions.AdvanceClock).
func ValidClockAdvance(by time.Duration) error {
	if by <= 0 || by%time.Millisecond != 0 {
		return Invalid("a session's clock moves forward by whole milliseconds",
			FieldDetail("by", "range", fmt.Sprintf("%s is not a whole number of milliseconds above zero", by)))
	}
	return nil
}

// Actors is the actors of a session: reading them, opening an instanced
// root on demand, ending a subtree (gracefully or not), and the sweep that
// ends what has outlived its lifetime.
type Actors interface {
	ListAgents(ctx context.Context, sessionID string) ([]Agent, error)
	GetAgent(ctx context.Context, id string) (Agent, error)
	// EnsureRootInstance finds or creates, atomically, the open (neither
	// closing nor closed) row of an instanced root for (session, definition, key)
	// (model.md §4 "Route modes"). Found: that row, created=false, and
	// nothing written (inst's ids are unused). Not found: inst.Agent is
	// inserted (path "/<id>"), with its boot message (and a work notice),
	// its stream binding when it is exposed, inst.Bindings, and an instance_opened ledger
	// event (InstanceOpenedPayload, about the new agent; Previous names the
	// newest closing or closed row of the same key, which is never reused),
	// which the session's bindings match like any entry. Two concurrent
	// ensures of one key create one row. The session must be running
	// (conflict.session_closing; not_found.session); every binding's actor
	// target and actor source must be the new row or an agent of the
	// session (not_found.agent).
	EnsureRootInstance(ctx context.Context, inst RootInstance, now time.Time) (Agent, bool, error)
	TerminateSubtree(ctx context.Context, rootID string, now time.Time) (int, error)
	// KillSubtree closes the subtree with no final turn. When it closes the
	// session's last live actor the store writes the session's outcome row
	// in this call, outside any commit, and nothing pumps a row written
	// outside a commit: a use case that reaches KillSubtree must pump the
	// session afterwards, or the outcome reaches a tail only by the sweeper
	// (docs/read-write.md W7). No use case reaches it today.
	KillSubtree(ctx context.Context, rootID string, now time.Time) (int, error)
	Sweep(ctx context.Context, now time.Time) (SweepResult, error)
}

// Participants is who takes part in a session (model.md §4 "Participants").
// CreateSession writes a participant_joined event for each of
// Session.Participants. Every method is atomic with its ledger event
// (participant_joined | left | identified, ParticipantEventPayload,
// session-wide) and follows the shared rules PlanJoin, PlanLeave and
// PlanIdentify.
type Participants interface {
	// JoinParticipant assigns the next id (never reused), refuses a subject
	// already present (conflict.participant_present) and a role with max
	// present participants (conflict.participants_full; max ≤ 0: no limit),
	// on a running session only (conflict.session_closing).
	JoinParticipant(ctx context.Context, sessionID string, p Participant, max int) (Participant, error)
	// LeaveParticipant is idempotent on a participant that left.
	LeaveParticipant(ctx context.Context, sessionID, participantID string, now time.Time) (Participant, error)
	// IdentifyParticipant changes an anonymous participant's subject,
	// audience and scopes, keeping id and role (a participant_identified
	// event); for the subject the participant already has it refreshes the
	// scopes when they differ (one write, no event) and is otherwise a no-op
	// (PlanIdentify).
	IdentifyParticipant(ctx context.Context, sessionID, participantID, subject string, audience Audience, scopes []string, now time.Time) (Participant, error)
}

// Inbox is an actor's mailbox: a message put in, and what is due.
type Inbox interface {
	// InsertMessage assigns Seq and notifies if due at now. It is idempotent
	// on the message's id within its session: stored is true when this call
	// inserted the row, false when the id was already held, and then the held
	// message's seq is returned and nothing is notified. It is one write's
	// answer, so of concurrent inserts of one id exactly one is stored.
	InsertMessage(ctx context.Context, m Message, now time.Time) (seq int64, stored bool, err error)
	PeekDue(ctx context.Context, agentID string, now time.Time) ([]Message, error)
	// MessageByID is the message of the session stored under that id,
	// whether a turn consumed it or not (one key probe of the session's
	// message ids); false when there is none, and for a session whose rows
	// have left the kernel's tables (an archived one): no error, nothing
	// there. A message a fork copied is the fork's own, under the fork's
	// session id alone. InsertMessage stores one row an id within a session
	// (a repeat answers the stored row); were two ever stored under one id,
	// the one stored first, the lowest seq, is the answer on every store. A
	// done context or a store down is unavailable, as every kernel read is.
	MessageByID(ctx context.Context, sessionID, id string) (Message, bool, error)
}

// Bindings is the session's bindings (docs/2026-10-04-design-kernel.md §5) and the
// stream's side of them: its backlog, its delivery mark, and the outbox
// read. Every write that adds entries (a commit, a close, a participant
// joining, AppendEvents, an instance opening) matches its new entries
// against the session's bindings in the same transaction and delivers
// them: to an actor as one inbox message per (binding, entry)
// (DeliveryMessage, idempotent on the pair; a work notice for the target),
// in entry order, the binding's Position moved to the highest delivered; to
// a stream by leaving the entry for StreamBacklog. Nothing reaches a
// closed target, and an actor never hears its own entries.
type Bindings interface {
	// ListBindings is a session's bindings, by id (not_found.session).
	ListBindings(ctx context.Context, sessionID string) ([]Binding, error)
	// StreamBacklog is the entries their stream has yet to append to its
	// stream, in position order (StreamQuery): outbox rows of a source a
	// stream binding watches, of a type it matches, For anything but none.
	// With StreamQuery.Delivered the rows already appended are read too: a
	// stream's rows after a position, paged by Limit (a tail's heal). Each
	// entry's Prev is its stream's previous row. An unknown or archived
	// session has no rows: nothing, no error.
	StreamBacklog(ctx context.Context, q StreamQuery) ([]StreamEntry, error)
	// MarkDelivered records that a stream binding appended the entry at
	// pos: it leaves the backlog, and the binding's Position moves to it
	// when higher. Idempotent; not_found.binding when there is no such
	// binding.
	MarkDelivered(ctx context.Context, bindingID string, pos int64, now time.Time) error
	// OutsideSince is the session's exchange with the outside past
	// afterPos, in position order, at most limit (0 = no limit): every
	// outbox row a stream binding of the session carries (delivered to
	// its stream or not; For none never; Agent the stream, the lowest
	// binding id when several match), every user_msg and client_event
	// posted to one of its actors from outside (FromAgent "", no binding
	// delivered it), and its participant facts (SessionFactTypes). The
	// outbox read (docs/2026-10-04-design-access.md §4 "Decided" 1): a participant's
	// whole history, from the first entry. not_found.session when there is
	// no such session.
	OutsideSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]OutsideEntry, error)
}

// Claims is who runs an actor now: winning it (which bumps the epoch, the
// fence every commit is checked against), keeping it, handing it back, and
// the notices that say there is work or that a resident copy is stale.
type Claims interface {
	// ClaimAgent wins iff the agent is not closed, its lease is free,
	// expired or the node's own, and its park does not hold it (ParkHolds:
	// a parked agent is claimed only when an unpark or a terminate is due,
	// never because its turn is unfinished); it bumps the epoch. ok=false
	// means lost the race or held. Stealing an expired lease emits an evict
	// notice for the old holder.
	ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (Claim, bool, error)
	// ClaimDue claims up to limit (0: no limit) agents with a free or
	// expired lease that have work: a message due, or an unfinished turn
	// (the newest step, whichever epoch committed it, not final). Those
	// with an unfinished turn come first, then by oldest due message (its
	// seq), then by id (ClaimDueOrder); a limit takes the head of that
	// order, and the claims come back in it. A parked agent is passed over
	// as ClaimAgent holds it.
	ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]Claim, error)
	RenewLeases(ctx context.Context, node string, agentIDs []string, ttl time.Duration, now time.Time) ([]string, error)
	ReleaseLease(ctx context.Context, agentID string, epoch int64) error
	// Watches. Channels close when ctx is done.
	WatchWork(ctx context.Context) (<-chan WorkNotice, error)
	WatchEvict(ctx context.Context) (<-chan EvictNotice, error)
}

// Steps is the unit of commit: committing a step, loading a turn's steps to
// resume it, and appending a kernel fact outside any step.
type Steps interface {
	CommitStep(ctx context.Context, c StepCommit, now time.Time) error
	// AppendEvents writes ledger events outside any step, each at the next
	// position, in order, atomically: what the platform records about a
	// session outside any step (a module's failed lifecycle call). The
	// session must exist (not_found.session) and an event's AgentID, when
	// set, must be one of its agents (not_found.agent). No fence: there is
	// no epoch to check.
	AppendEvents(ctx context.Context, sessionID string, events []LedgerEvent, now time.Time) error
	LoadSteps(ctx context.Context, agentID string, epoch int64) ([]TurnStep, error)
}

// Ledger reads the record (read-only, for behaviors, on-call tooling and
// live views): the session-wide ledger, an actor's own ledger by its index,
// a session read whole (its steps among the parts), and the kernel's facts.
// A limit of 0 (or less) on a read reads every row, however many there
// are, in every store.
type Ledger interface {
	LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]LedgerEntry, error)
	// LedgerEvents is LedgerSince narrowed to Entry == EntryEvent rows,
	// optionally further restricted to kinds (nil or empty: every kind): a
	// reader that only wants some facts (the parks, the spawns, a fork's
	// marks) is not made to page every message, outbox and step row of a
	// long session to find them. Ordered by position, afterPos exclusive,
	// like LedgerSince.
	LedgerEvents(ctx context.Context, sessionID string, kinds []string, afterPos int64, limit int) ([]LedgerEntry, error)
	// SessionSnapshot reads the sessions q names whole in one snapshot (one
	// read-only repeatable-read transaction, one read transaction, one
	// lock): each one's row, its actors, its ledger head, and the parts q asks
	// for (SnapshotQuery), each as its own read reads it. A read that needs
	// more than one of them takes this one, never several calls: a commit
	// landing between two calls would show in one answer and not the
	// other. The result has a snapshot for every id that names a session, in
	// the ids' order; an id that names none is absent, and the call is
	// not_found.session only when none does (SnapshotQuery); a done context
	// is refused as unavailable. A reader of one session takes
	// SessionSnapshotOf.
	SessionSnapshot(ctx context.Context, q SnapshotQuery) ([]SessionSnapshot, error)
	// ActorLedgers reads one agent's own ledger by its index (ledger.go):
	// what NewLedgerReader reads through. A done context is refused as
	// unavailable, like every other call.
	ActorLedgers
}
