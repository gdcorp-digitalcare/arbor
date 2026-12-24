package usecase

import (
	"time"

	"github.com/loaapp/arbor/domain"
)

// The shapes of view/activity (docs/2026-11-10-design-activity.md §3 as §6 and §7
// amend it): the session told as activities, an actor's busy periods,
// each made of acts, the sentences the node writes. The assembly is
// session_activity.go; the sentences are session_activity_words.go.

// DefaultActivityViewLimit is the activities a page holds when the query
// names none; MaxActivityViewLimit the most it may ask for.
const (
	DefaultActivityViewLimit = 50
	MaxActivityViewLimit     = 500
)

// ReplyTextMax is the bytes of a final reply view/activity carries whole
// (Act.Text on a replied act): past it the text is cut and TextCut says so.
const ReplyTextMax = 64 * 1024

// OutputLines is how many of a served call's output lines an asked act
// carries (Act.Output); OutputMore counts the rest.
const OutputLines = 3

// ActivityViewQuery selects a page of view/activity: Limit activities (0:
// DefaultActivityViewLimit) ending before the activity BeforeActivity (""
// the newest), and with Actor (an actor's id or name) only that actor's.
// With After, a forward read (S17; activityForward): the activities with a
// row past the ledger position After, at most Limit of them; State the
// print of the page's cursor (newer.state), and AtLeast a ledger position
// the caller expects the view to hold (LedgerViewQuery's).
type ActivityViewQuery struct {
	BeforeActivity string
	Limit          int
	Actor          string
	After          *int64
	State          string
	AtLeast        *int64
}

// SessionActivityView is view/activity.
type SessionActivityView struct {
	AsOf time.Time `json:"as_of"`
	// Served is which path served this read (ViewServed: a hint about the
	// cost of the next read, never needed to read correctly); a session
	// with grades is the reference's here while its Ledger may be the fold's
	Served ViewServed       `json:"served"`
	Head   SessionHead      `json:"head"`
	Labels []SessionLabel   `json:"labels"`
	People []ActivityPerson `json:"people"`
	Actors []ActivityActor  `json:"actors"`
	// Activities is the page, oldest first (newest last).
	Activities []Activity    `json:"activities"`
	Next       *ActivityNext `json:"next,omitempty"`
	// Newer is where to read forward from (?after=; LedgerNewer's meaning):
	// on the newest page and every forward read, never on an older page
	Newer *LedgerNewer `json:"newer,omitempty"`
	// Total is how many activities the read holds in all, the page's and
	// every other (the actor filter's when one is given), and how many of
	// them are mechanical (V13)
	Total ActivityTotal `json:"total"`
}

// ActivityTotal counts a read's activities in all: the page reads "6 of
// 23".
type ActivityTotal struct {
	Activities int `json:"activities"`
	Mechanical int `json:"mechanical"`
}

// ActivityPerson is one of the session's participants.
type ActivityPerson struct {
	ID       string          `json:"id"`
	Subject  string          `json:"subject"`
	Name     string          `json:"name,omitempty"`
	Role     string          `json:"role"`
	Audience domain.Audience `json:"audience"`
}

// ActivityActor is one of the session's actors, in tree order: its kind
// (agent, actor, workspace, relay), its parent, what its definition says
// of itself; Inline when it is told inline under the acts that asked it
// (a definition whose instances never report, domain.AgentDef.Reports:
// the workspace) and has no activities of its own.
type ActivityActor struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	ParentID    string `json:"parent_id,omitempty"`
	Description string `json:"description,omitempty"`
	Inline      bool   `json:"inline,omitempty"`
}

// ActivityNext is the cursor of the page before: the activity it ends
// before (the first of this page).
type ActivityNext struct {
	BeforeActivity string `json:"before_activity"`
}

// Activity is one actor's busy period: from a wake when it was idle to
// idle again with no call, child or join outstanding (a timer of its own
// pending holds none open). ID is stable (the actor and the epoch of its
// first turn); N counts the actor's activities from 1. Causes is the batch
// that woke it; Follows, when a timer of its own is among them, is the
// activity and the step that set it.
type Activity struct {
	ID    string `json:"id"`
	Actor string `json:"actor"`
	Name  string `json:"name"`
	N     int    `json:"n"`
	// Pos is the ledger position of its newest row (the number space of
	// view/ledger's rows' pos): an open activity's moves as it grows
	Pos        int64            `json:"pos"`
	Causes     []ActivityCause  `json:"causes"`
	Follows    *ActivityFollows `json:"follows,omitempty"`
	StartedAt  time.Time        `json:"started_at"`
	EndedAt    *time.Time       `json:"ended_at,omitempty"`
	Turns      []ActivityTurn   `json:"turns"`
	Steps      int              `json:"steps"`
	CostMicros int64            `json:"cost_micros"`
	// the totals of its acts (V9): tokens in (the cached among them) and
	// out, model calls, tool calls; how long it took, once it ended
	TokensIn   int64  `json:"tokens_in"`
	TokensOut  int64  `json:"tokens_out"`
	ModelCalls int    `json:"model_calls"`
	ToolCalls  int    `json:"tool_calls"`
	DurationMS *int64 `json:"duration_ms,omitempty"`
	Outcome    string `json:"outcome"` // replied | waiting | waiting_on_person | failed | parked | running | done
	// Expecting is who a replied activity still waits on: the children
	// that owe it a report, the actors serving a call it holds
	Expecting []ActivityExpected `json:"expecting,omitempty"`
	Acts      []Act              `json:"acts"`
	Quiet     []QuietRun         `json:"quiet"`
	// Mechanical marks an activity that is only bookkeeping: every act in
	// it mechanical or the framework's lifecycle (a start with the session
	// and nothing else, a stop and its close, a child's close read)
	Mechanical bool             `json:"mechanical,omitempty"`
	Needs      *ActivityNeed    `json:"needs,omitempty"`
	Failure    *ActivityFailure `json:"failure,omitempty"`
}

// The outcomes of an activity.
const (
	OutcomeReplied         = "replied"
	OutcomeWaiting         = "waiting"
	OutcomeWaitingOnPerson = "waiting_on_person"
	OutcomeFailed          = "failed"
	OutcomeParked          = "parked"
	OutcomeRunning         = "running"
	OutcomeDone            = "done"
	OutcomeHanded          = "handed" // a turn's: it ended having handed work to another actor
)

// ActivityCause is one message of the batch that woke an activity: from a
// person (From the participant), an actor (From its id), the outside with
// no participant (service: an app's own service, a schedule's firing), the
// session's start (a root's boot), or the actor's own timer.
type ActivityCause struct {
	Kind string `json:"kind"` // person | actor | schedule | service | start | timer
	From string `json:"from,omitempty"`
	// Schedule is a schedule's tick's schedule, by name (the firing's
	// schedule_fired fact, domain.LedgerEventScheduleFired)
	Schedule string `json:"schedule,omitempty"`
	Type     string `json:"type,omitempty"`
	Preview  string `json:"preview,omitempty"`
}

// ActivityExpected is an actor a replied activity still expects to hear
// from.
type ActivityExpected struct {
	Actor string `json:"actor"`
	Name  string `json:"name"`
}

// ActivityFollows is the activity an activity continues: the one holding
// the session step that sent the timer of its own that woke it (the timer's
// message row names its sender's step).
type ActivityFollows struct {
	Activity string `json:"activity"`
	Step     int64  `json:"step"`
}

// ActivityTurn is one turn of an activity: its epoch, what woke it, its
// outcome, its steps (the first and last as session steps), when it began
// and ended, what it cost.
type ActivityTurn struct {
	Epoch      int64       `json:"epoch"`
	Woke       *LedgerWoke `json:"woke,omitempty"`
	Outcome    string      `json:"outcome"`
	Steps      int         `json:"steps"`
	FirstStep  int64       `json:"first_step"`
	LastStep   int64       `json:"last_step"`
	StartedAt  time.Time   `json:"started_at"`
	EndedAt    *time.Time  `json:"ended_at,omitempty"`
	CostMicros int64       `json:"cost_micros"`
}

// StepSpan is a run of session steps, from and to inclusive: the steps of
// one actor between them (other actors' steps interleave).
type StepSpan struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// QuietRun is a run of an activity's turns that told nothing: they changed
// the actor's state alone (state_only) or nothing at all (settled).
// Lead is the run in words, as an act's lead (V12): "Took 3 turns that
// changed nothing".
type QuietRun struct {
	Kind  string   `json:"kind"` // state_only | settled
	Count int      `json:"count"`
	Steps StepSpan `json:"steps"`
	Lead  Clause   `json:"lead"`
}

// An end cause's kinds (ActEndCause.Kind).
const (
	EndCauseParentClosed = "parent_closed"
	EndCauseTerminated   = "terminated"
)

// ActEndCause is what ended an actor that heard the kernel's terminate:
// Kind parent_closed (it ended with an ancestor's close: Parent is the
// actor that closed and Step its closing session step, both read off the
// write the terminate was in) or terminated (a terminate of its own: an
// operator's; By the participant who said it, when the row names one).
type ActEndCause struct {
	Kind   string `json:"kind"`
	Parent string `json:"parent,omitempty"`
	Step   int64  `json:"step,omitempty"`
	By     string `json:"by,omitempty"`
}

// Act is one thing an actor did, as a sentence the node wrote (Lead, then
// Rest) and its typed fields. Steps is the runs of the actor's steps the act
// tells, each a run of its own consecutive steps: one run mostly, more when
// something else happened between (a message heard while a call was held,
// a report read while a join waited); none when another act of the same
// step tells it. Every step is told by one act or one quiet run.
// SessionStep and Turn are where it happened. Mechanical marks bookkeeping
// a reader may hide.
type Act struct {
	// Key names the act in every later read of the session, however its
	// activity's list of acts changes (S22; docs/2026-11-13-design-activity-assembler.md
	// §4.8): the position of the ledger row whose walk made it, with its
	// ordinal among the acts that row made after a dot ("812", "812.2"); a
	// judged act's "grade:" and its grade's id. Unique in the session;
	// opaque to a reader.
	Key         string    `json:"key"`
	Kind        string    `json:"kind"`
	At          time.Time `json:"at"`
	Turn        int64     `json:"turn"`
	SessionStep int64     `json:"session_step,omitempty"`
	// Pos is the ledger position of the newest row it is told from: its
	// newest step row, or an event row of its own (a crash, a park, a
	// refusal at the door) when that is newer
	Pos        int64      `json:"pos"`
	Steps      []StepSpan `json:"steps"`
	Lead       Clause     `json:"lead"`
	Rest       []Clause   `json:"rest"`
	Mechanical bool       `json:"mechanical,omitempty"`
	// Cause marks a heard act that is one of the activity's causes
	Cause bool `json:"cause,omitempty"`

	// said, replied, noted, heard's text; replied's whole (TextCut past
	// ReplyTextMax), every other one a preview
	Text    string `json:"text,omitempty"`
	TextCut bool   `json:"text_cut,omitempty"`
	// called, asked, asked_person
	Tool          string `json:"tool,omitempty"`
	CallID        string `json:"call_id,omitempty"`
	ArgsPreview   string `json:"args_preview,omitempty"`
	ResultPreview string `json:"result_preview,omitempty"`
	Error         string `json:"error,omitempty"`
	DurationMS    *int64 `json:"duration_ms,omitempty"`
	// heard, sent, asked, started: whom and what
	To      string `json:"to,omitempty"`
	From    string `json:"from,omitempty"`
	Type    string `json:"type,omitempty"`
	Preview string `json:"preview,omitempty"`
	// asked of an inline actor: its output's first lines
	Output     []string `json:"output,omitempty"`
	OutputMore int      `json:"output_more,omitempty"`
	// asked_person: how long it waited, who answered and how
	WaitedMS   *int64 `json:"waited_ms,omitempty"`
	AnsweredBy string `json:"answered_by,omitempty"`
	Answer     string `json:"answer,omitempty"` // approved | denied | answered | timed_out
	// waited: on whom, how it ended, who had not reported
	Children []string `json:"children,omitempty"`
	Ended    string   `json:"ended,omitempty"` // reported | timed_out
	Missing  []string `json:"missing,omitempty"`
	// started: the child's first activity, when it has its own; a
	// workspace's open, as its open recorded it (V6)
	Activity  string        `json:"activity,omitempty"`
	Workspace *ActWorkspace `json:"workspace,omitempty"`
	Served    *ActServed    `json:"served,omitempty"`
	// sent, heard: a copy of another message (V17), Preview its text
	Copy *ActCopy `json:"copy,omitempty"`
	// heard: an operator's inbox control (the list it set, its words);
	// refused: a role the door refused, its reason
	Inbox  *ActInbox `json:"inbox,omitempty"`
	Role   string    `json:"role,omitempty"`
	Reason string    `json:"reason,omitempty"`
	// closed: how many of its own messages were still pending
	Pending int `json:"pending,omitempty"`
	// crashed: the batch the crashed turn was claimed with, read from its
	// messages' rows as a cause is, and how many more it held
	Batch     []ActivityCause `json:"batch,omitempty"`
	BatchMore int             `json:"batch_more,omitempty"`
	// a child_event's (heard, or the child's own telling of it): the event
	// (closed, parked, crashed, stalled, max_steps) and what the child spent;
	// a framework wake's kind (checkup, retry)
	Event       string `json:"event,omitempty"`
	SpentMicros int64  `json:"spent_micros,omitempty"`
	// a stop's reason (heard terminate), as domain's end reasons name it;
	// Limit the limit a stop on idle or max_lifetime reached, as a person
	// reads a duration (V8)
	EndReason string `json:"end_reason,omitempty"`
	Limit     string `json:"limit,omitempty"`
	// heard terminate with reason terminated: what ended it, read off the
	// write the terminate was in
	EndCause *ActEndCause `json:"end_cause,omitempty"`
	// the session's outcome its step posted (the root's close)
	Outcome *ActOutcome `json:"outcome,omitempty"`
	// said: a model call (V1): what served it, its tokens (in counts the
	// cached), what it chose to call; CostMicros is any act's own cost (a
	// model call's, a tool's result's, the rest of its step's on the act
	// that owns the step), so an activity's cost is its acts'
	Model        string   `json:"model,omitempty"`
	Provider     string   `json:"provider,omitempty"`
	TokensIn     int64    `json:"tokens_in,omitempty"`
	TokensOut    int64    `json:"tokens_out,omitempty"`
	TokensCached int64    `json:"tokens_cached,omitempty"`
	CostMicros   int64    `json:"cost_micros,omitempty"`
	Calls        []string `json:"calls,omitempty"`
	// the timers of its own its step set (not a held call's timeout or a
	// join's deadline): when each is due
	Timers []time.Time `json:"timers,omitempty"`
	// judged: the eval, its version, the score, its threshold; the grade
	// it reads (V14) and the window it judged (V16)
	Eval      string     `json:"eval,omitempty"`
	Version   int        `json:"version,omitempty"`
	Score     *float64   `json:"score,omitempty"`
	Threshold *float64   `json:"threshold,omitempty"`
	Passed    *bool      `json:"passed,omitempty"`
	Grade     *ActGrade  `json:"grade,omitempty"`
	Window    *ActWindow `json:"window,omitempty"`

	Needs   *ActivityNeed    `json:"needs,omitempty"`
	Failure *ActivityFailure `json:"failure,omitempty"`
	Refs    *ActRefs         `json:"refs,omitempty"`

	// the act's lesser facts, written as Rest by the words; a served call's
	// argument that says what it was about, its exit code
	extras []actExtra
	detail string
	exit   string
	// found is a recall's answer: whether the note was there
	found *bool
	// replied marks a model call whose text is the final reply: its lead
	// says "→ replied", the replied act carries the text
	replied bool
	// to is who a held call waits on, as its hold recorded it (nil: anyone
	// who may post)
	to *domain.CallAddressee
	// resultCost is a call's result's own cost (its result item's)
	resultCost int64
	// touched is the session steps that recorded something of the act
	// (its call, its result, its answer, its end): each is in its Steps
	touched []int64
	// rowPos is the position of a row other than a step it is told from
	// (a crash's, a park's, a refusal's event row)
	rowPos int64
	// lifecycle marks an act of the framework's lifecycle (a boot, a stop,
	// a child's event, a close): bookkeeping when nothing else is in it
	lifecycle bool
}

// The act kinds.
const (
	ActHeard       = "heard"
	ActSaid        = "said"
	ActCalled      = "called"
	ActAsked       = "asked"
	ActAskedPerson = "asked_person"
	ActStarted     = "started"
	ActWaited      = "waited"
	ActSent        = "sent"
	ActReplied     = "replied"
	ActNoted       = "noted"
	ActRemembered  = "remembered"
	ActBound       = "bound"
	ActChanged     = "changed"
	ActCrashed     = "crashed"
	ActParked      = "parked"
	ActRefused     = "refused"
	ActBounced     = "bounced"
	ActWithdrawn   = "withdrawn"
	ActClosed      = "closed"
	ActJudged      = "judged"
)

// Clause is one clause of an act's sentence: the act it tells, its verb
// and its parts, a tone when it went badly, Mechanical when it is
// bookkeeping.
type Clause struct {
	Act        string `json:"act"`
	Verb       string `json:"verb"`
	Parts      []Part `json:"parts"`
	Tone       string `json:"tone,omitempty"` // bad | warn
	Mechanical bool   `json:"mechanical,omitempty"`
}

// Part is one run of a clause (the console's Part): plain words (text), an
// actor's name (actor, ID its id), a tool, quoted content (quote), a value
// (code).
type Part struct {
	K  string `json:"k"`
	V  string `json:"v"`
	ID string `json:"id,omitempty"`
}

// ActWorkspace is a workspace's open as the coding module's open fact
// records it (WorkspaceOpenFact): the repository by its alias, the branch
// its work goes on, the ref it started from and its head.
type ActWorkspace struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch,omitempty"`
	Base   string `json:"base,omitempty"`
	Head   string `json:"head,omitempty"`
}

// WorkspaceOpenFact is the outbox kind of a workspace's open, the coding
// module's (module/coding.FactOpen; the root's test holds them equal):
// {repo, branch, base, head, ...}.
const WorkspaceOpenFact = "coding.open"

// ActCopy is a copy of a message, the framework's (V17): an agent's copy
// of a message it read, for the listeners bound to it (Kind heard, the
// heard entry, domain.HeardBody), one of its own outbox entries delivered
// to a listener (Kind outbox: a wiretap of its replies), or a relay's
// re-emission of a message it received (Kind relay, its body carrying
// from and message_id). Type is
// the copied message's type, From who said it (a participant's or an
// actor's id, FromKind person|actor|outside).
type ActCopy struct {
	Kind     string `json:"kind"` // heard | outbox | relay
	Type     string `json:"type"`
	From     string `json:"from,omitempty"`
	FromKind string `json:"from_kind"`
}

// The copies' kinds.
const (
	CopyHeard  = "heard"
	CopyOutbox = "outbox"
	CopyRelay  = "relay"
)

// ActInbox is an inbox control as an operator set it (domain.InboxSet):
// the roles it refuses (none: it accepts everyone again), why, the words a
// client is shown.
type ActInbox struct {
	Refuse  []string `json:"refuse"`
	Reason  string   `json:"reason,omitempty"`
	Message string   `json:"message,omitempty"`
}

// ActOutcome is the outcome a root's close posted: how the session ended.
type ActOutcome struct {
	Status    string `json:"status"`
	EndReason string `json:"end_reason,omitempty"`
	Summary   string `json:"summary,omitempty"`
}

// ActServed is a call another actor served, told inline: who, in how many
// of its steps and which (session steps), and whether it failed.
type ActServed struct {
	Actor    string `json:"actor"`
	Name     string `json:"name"`
	Steps    int    `json:"steps"`
	FromStep int64  `json:"from_step,omitempty"`
	ToStep   int64  `json:"to_step,omitempty"`
	Failed   bool   `json:"failed,omitempty"`
}

// ActivityNeed is what waits on a person: an approval, an answer (a client
// tool's, an external call's), a connection's authorization; the call, its
// prompt, whom it is addressed to, since when.
//
// A need always says why and who can answer (V18): Prompt is the app's
// reason when it gave one (a tool's ctx.needsApproval(reason)), else the
// node's words for the hold as declared (PromptBy says whose); To is the
// addressee as the hold recorded it, the loop's default applied (the
// operators in an app that declares participants), else anyone who may
// post to the actor (Anyone).
type ActivityNeed struct {
	Kind     string         `json:"kind"` // approval | answer | connection
	CallID   string         `json:"call_id"`
	Tool     string         `json:"tool,omitempty"`
	Prompt   string         `json:"prompt,omitempty"`
	PromptBy string         `json:"prompt_by,omitempty"` // app | node
	To       *NeedAddressee `json:"to"`
	Since    *time.Time     `json:"since,omitempty"`
}

// NeedAddressee is who may answer a need: a participant (by id), anyone
// holding a role, the operators, or anyone who may post to the actor.
type NeedAddressee struct {
	Role        string `json:"role,omitempty"`
	Participant string `json:"participant,omitempty"`
	Operators   bool   `json:"operators,omitempty"`
	Parent      bool   `json:"parent,omitempty"`
	Anyone      bool   `json:"anyone,omitempty"`
}

// needAddressee is a hold's addressee as a need names it: nil is anyone
// who may post.
func needAddressee(to *domain.CallAddressee) *NeedAddressee {
	if to == nil {
		return &NeedAddressee{Anyone: true}
	}
	return &NeedAddressee{Role: to.Role, Participant: to.Participant, Operators: to.Operators, Parent: to.Parent}
}

// ActivityFailure is a failure: its code and reason, whether the turn is
// retried and which attempt it was. A park's code is its reason
// (crash, max_retries, ...), or for a limit at the edge the limit's code
// (limit.budget, limit.rate), whose reason is then the plain words the
// person was told and Details the provider's details.
type ActivityFailure struct {
	Code     string          `json:"code"`
	Reason   string          `json:"reason"`
	Retrying bool            `json:"retrying,omitempty"`
	Attempt  int             `json:"attempt,omitempty"`
	Details  []domain.Detail `json:"details,omitempty"`
}

// ActRefs is where an act's request and response are: the model exchange
// (GET …/exchanges/{ref}), the HTTP exchanges (GET …/http-exchanges/{ref}),
// the call's id for the step read; a judged act's grade by its id (the
// quality module's view/quality/sessions/{id} lists it under that id).
type ActRefs struct {
	Exchange string   `json:"exchange,omitempty"`
	HTTP     []string `json:"http,omitempty"`
	CallID   string   `json:"call_id,omitempty"`
	Grade    string   `json:"grade,omitempty"`
}

// ActGrade is the grade a judged act reads (V14): its id in the quality
// module (Grade.Key: the session, the eval's version, the window's start
// and the source), the component that took it, its window as ledger
// positions, when it was made. The quality module's routes read it:
// GET /v1/apps/{app}/m/quality/grades?eval=&version=&session= (and
// view/quality/sessions/{session}, each grade there under its id).
type ActGrade struct {
	ID      string             `json:"id,omitempty"`
	Source  *LedgerGradeSource `json:"source,omitempty"`
	FromPos int64              `json:"from_pos"`
	ToPos   int64              `json:"to_pos"`
	At      *time.Time         `json:"at,omitempty"`
}

// ActWindow is what a grade judged, as the activity reads it (V16): the
// actor its matcher fired on, that actor's turns in the window (epochs),
// the window's session steps from and to, and Whole when the grade is of
// the whole session so far (its window names no actor).
type ActWindow struct {
	Actor    string  `json:"actor,omitempty"`
	Turns    []int64 `json:"turns"`
	FromStep int64   `json:"from_step,omitempty"`
	ToStep   int64   `json:"to_step,omitempty"`
	Whole    bool    `json:"whole,omitempty"`
}

// RowActivity is a ledger row's link to the act that tells it: the
// activity that holds the step and its act's key (Act.Key, the act's key on
// view/activity; absent for a step of a quiet run). A served call's rows
// name the asker's activity and the act they are folded under.
type RowActivity struct {
	ID  string `json:"id"`
	Key string `json:"key,omitempty"`
}
