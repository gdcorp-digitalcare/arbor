// Package usecase holds the domain use cases: protocol-agnostic commands and
// queries reused by REST, CLI, MCP, and agent tools. Each use case is a struct
// carrying its dependencies with one Do method. Coarse authorization happened
// at the edge; use cases read the Identity from context and apply only
// fine-grained rules.
package usecase

import (
	"encoding/json"

	"github.com/loaapp/arbor/domain"
)

// CreateSessionCmd creates a session of an app through an ingress, or on an
// explicit revision (docs/2026-10-23-design-ingress.md §3.3), talking to one root.
type CreateSessionCmd struct {
	App    string
	Params json.RawMessage
	// Labels are checked against the app's declarations; a replay also
	// carries the harness's marks undeclared (domain.HarnessLabel).
	Labels map[string]string
	// ExternalID is the caller's own key, unique per app (§7.1): a repeat
	// with the same key returns the existing session instead of a second one,
	// to the caller who opened it (and an operator) only; anyone else is
	// conflict.duplicate. An anonymous caller's is at least 32 characters, and
	// none starts with a reserved prefix (docs/model.md §2.1, K-65).
	ExternalID string
	// Key is the caller's idempotency key (domain.IdempotencyKeyHeader; ""
	// none): with no ExternalID of its own the open takes one derived from
	// the caller, the address it opens at and the key (KeyedExternalID), so
	// a retry of an open whose reply was lost returns the session the first
	// one made. An ExternalID the caller gives stays theirs, and a caller's
	// own never starts with KeyedExternalPrefix (req.invalid.params).
	Key string
	// BudgetMicros is the session's pool (§10.1); 0 takes the app settings'
	// default, which may be none.
	BudgetMicros int64
	// Ingress names the ingress the session opens through
	// (docs/2026-10-23-design-ingress.md §3.3): its target chooses the revision among
	// those with Root, and a private one admits only an operator or a
	// service. "" with no Revision is latest, the system's ingress.
	Ingress string
	// Root names the root the session talks to (its entry,
	// Session.EntryAgent: whose reply is the answer and whose outcome is
	// the session's), by its definition name: an exposed root of the
	// revision (docs/2026-11-06-design-exposure.md D3; auth.forbidden for an internal
	// one), any root for Arbor's own machinery and an operator on a
	// development node (domain.Caller.ReachesInternal). "" is the first
	// exposed root.
	Root string
	// Revision names the revision to run, the explicit open
	// (docs/2026-10-23-design-ingress.md §3.3): only an operator or a service opens
	// one (auth.forbidden otherwise, telling the ingress path), never with
	// an Ingress. It stamps no ingress. 0: the ingress decides.
	Revision int
	// Explicit says the open came by the explicit open's own route
	// (POST /v1/apps/{app}/sessions): an operator's or a service's
	// (auth.forbidden otherwise, telling the ingress path, whatever else the
	// command says), naming its Revision (req.invalid.params otherwise: the
	// route never falls back to an ingress).
	Explicit bool
	// Contract is the contract hash the caller's client was built against
	// (the request's X-Arbor-Contract; docs/2026-10-10-design-application.md §9), ""
	// when it named none. One that differs from the contract of the build
	// the session runs is a warning on the result, never a refusal.
	Contract string
	// Partition is the partition address (POST
	// /v1/apps/{app}/partitions/{key}/messages, PostToPartition): the
	// session opens in this partition or not at all. From the input it is
	// the partition input's value (an input naming another is
	// req.invalid.params); from the identity it must be the caller's own
	// (auth.forbidden). An app that declares no partition has no partition
	// address (req.invalid.partition). "": the inputs decide, as ever.
	Partition string
	// Steps is the open's steps cap (docs/model.md §2.7 "The steps cap"):
	// its cap and grace replace the settings' (AppSettings.Steps) where
	// set; zero takes the settings', which may be none.
	Steps domain.StepsConfig
	// Settings is the session level of the configuration
	// (docs/configuration-model.md §5): values by flat key for keys whose
	// scopes allow the session level (domain.CheckSessionSettings refuses
	// any other, req.invalid.params), over the revision's for this session
	// alone, pinned on it (SessionParams.Settings) and read through
	// domain.Resolve. app.caps is the first such key: its caps replace the
	// app's for the session. Nil: none.
	Settings domain.SessionSettings
	// Kind is the session's kind (domain.SessionKind): "" or live opens
	// the app's traffic, replay an experiment on it (model.md §2.12
	// "Replays"), which only the node's own callers in process ask for (the
	// quality module); the open route never sets it.
	Kind domain.SessionKind
	// Overlay is put over the revision's document before anything is
	// resolved (domain.Overlay.Effective; model.md §2.12 "An overlay"):
	// the session pins what the one document resolves to. Until
	// bounds it to that many steps (a session stop on steps from 0; "An
	// until"); both are recorded (params.overlay, params.until). A replay
	// takes either anywhere; a live session only on a node in development
	// mode (CreateSession.Dev), as a fork does. Zero: none.
	Overlay domain.Overlay
	Until   domain.Until
	// Resolutions is prompt pointers resolved before the open (an evals
	// run's, resolved once when the run started): a pointer the document
	// names that is here pins this resolution, never the store's now.
	Resolutions domain.PromptResolutions
	// Intercepts is a fresh replay's table (model.md §2.12 "Intercepts"),
	// checked against the definition (no recorded row: there is no
	// origin) and recorded as params.intercepts; Seed and Scenario as a
	// fork's (params.seed, params.scenario). A live session takes them on
	// a --dev node only, as an overlay.
	Intercepts []domain.Intercept
	Seed       *int64
	Scenario   string
	// successorOf is the session this open continues (OpenSuccessor): the
	// partition is its, the inputs' partition overruled, the caller's
	// partition rules not applied (the kernel opens it), and its present
	// participants carried over. A predecessor opened on an explicit
	// revision continues on it (Revision) whoever its creator is.
	successorOf *domain.Session
	// scheduled says a schedule opens it (FireSchedule): the app's own
	// machinery, as the app's service identity. The partition is the
	// schedule's (Partition, whatever the declaration's partition source:
	// the schedule chose it, not a caller), and the settings' audiences
	// are not asked (the environment armed the schedule).
	scheduled bool
	// nodeID says ExternalID is one the node derived (WithNodeExternalID):
	// the reserved prefixes and the anonymous floor do not apply to it.
	nodeID bool
}

// WarningContractDrift is the warning a session open carries when the
// client names another contract than the one the session runs.
const WarningContractDrift = "contract_drift"

// Warning is something a command found and did not refuse: shaped like
// the error envelope's code, reason and details.
type Warning struct {
	Code    string
	Reason  string
	Details []domain.Detail
}

// CreateSessionResult is what the caller gets back. Token is set only when
// the caller was anonymous.
type CreateSessionResult struct {
	Session domain.Session
	Roots   map[string]string // agent name -> agent id: the singleton roots
	// Instances is every instanced root's open rows, by definition name
	// (model.md §4 "Route modes"): empty lists at creation, none made yet.
	Instances map[string][]InstanceRef
	Token     string
	// Existing says the caller's external_id named a session that already
	// existed, which is what was returned.
	Existing bool
	// Warnings is what the open found and did not refuse: a
	// contract_drift when the caller's contract is not the one served.
	Warnings []Warning
}

// PostMessageCmd delivers a message to an agent. Kind defaults to user_msg.
// The session and who posts are the caller's (domain.Caller: a delegated
// identity is judged and stamped as the person, with the real caller
// recorded as posted_by).
type PostMessageCmd struct {
	AgentID      string
	Kind         domain.MessageKind
	Payload      json.RawMessage
	TraceContext string
	// MessageID is the message's id when Arbor's own machinery names it
	// (a schedule's firing, FiringMessageID): the post is idempotent on
	// it, a post made again landing nothing new (domain.Inbox.InsertMessage).
	// "" mints one.
	MessageID string
	// Key is the caller's idempotency key (domain.IdempotencyKeyHeader;
	// "" none): the message's id is derived from the caller, the actor and
	// the key (KeyedMessageID), and a post made again under it lands
	// nothing new, answers the first one's id and seq with Repeated set,
	// and is refused (domain.CodeIdempotencyKey) when its kind or payload
	// differs from the one stored. Ignored when MessageID is set and for
	// an answer to a held call (its id is the call's already).
	Key string
	// AsParent is the actor answering a call its child holds as that
	// child's parent (domain.AnswerInput.ByParent). Set by AnswerChildHold
	// alone, never by an edge: a route builds its command without it.
	AsParent string
}

// PostMessageResult identifies the accepted message.
type PostMessageResult struct {
	MessageID string
	Seq       int64
	// Repeated says the message was already stored under its keyed id: the
	// first attempt's, answered again. False for a message stored now.
	Repeated bool
}

// TerminateSessionResult reports how many agents were told to terminate.
type TerminateSessionResult struct {
	Terminated int
}

// InstanceRef is one row of an instanced root (model.md §4 "Route modes").
type InstanceRef struct {
	Key     string
	AgentID string
	Status  domain.AgentStatus
}

// GetSessionResult is the session and its forest.
type GetSessionResult struct {
	Session domain.Session
	Agents  []domain.Agent
	Stuck   // the parked agents' parks and the retrying agents' pending wakes
	// Me is the caller's own view of the session (domain.Caller.View):
	// what they may do, and, when they are not a participant, how they
	// could become one.
	Me domain.CallerView
	// Roles is every role the session's manifest declares, joined with the
	// audiences pinned at creation that may self-join each
	// (domain.SessionRoles): what an inviter needs to pick an admitted
	// audience for a role (model.md §4 "Participants").
	Roles map[string]domain.SessionRole
	// Roots is the singleton roots' ids by name; Instances every instanced
	// root's rows the caller may see, by name (model.md §4 "Route modes").
	Roots     map[string]string
	Instances map[string][]InstanceRef
	// Outcome is a closed session's outcome (the outcome entry its close
	// wrote last); nil while it is open.
	Outcome *domain.Outcome
	// ForkStep is a fork's fork point as a step of its origin: the steps
	// the origin had committed at Session.ForkedFrom.At; 0 for no fork.
	ForkStep int
	// Head is the session ledger's head at the read (a view reads its
	// tail from there).
	Head int64
}
