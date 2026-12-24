package usecase

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// The session's console views (docs/2026-11-08-design-console-views.md §5): view/overview
// and view/topology, each one call for its page, composed of the session's
// reads (the session read, the costs read, the ledger's tail) and merged
// into the page's shape. A view gathers nothing a read does not answer: it
// is a reading of what they return. A session reader reads both; the parts
// that are a ledger reader's (spend, the steps, the activity, the flows,
// the costs per actor) are absent for anyone else (domain.Caller.ReadsLedger),
// as on the reads themselves.

// SessionViewTail is how many of the session ledger's newest rows a view
// reads: the activity, the series, the errors, the flows and each actor's
// recent steps are over them.
const SessionViewTail = 500

// SessionViews are the session's views, over its reads. A nil read
// leaves its part out.
type SessionViews struct {
	// Books keeps the activities assembled over a session's ledger, once
	// per session and head (ActivityBooks); nil assembles them per read.
	Books *ActivityBooks
	// LedgerCap is the most ledger rows a cold view/ledger read loads (0:
	// DefaultLedgerColdCap).
	LedgerCap  int
	Get        func(ctx context.Context, c domain.Caller) (GetSessionResult, error)
	Costs      func(ctx context.Context, c domain.Caller) (ReadCostsResult, error)
	ReadLedger func(ctx context.Context, c domain.Caller, q ReadLedgerQuery) (ReadLedgerResult, error)
	// Grades is the quality module's grades on a session (view/ledger's
	// grade windows); nil leaves them out.
	Grades func(ctx context.Context, app, session string) ([]LedgerGrade, error)
	// QualityOf is the quality module's reading of a session
	// (view/quality); nil: the module is off.
	// The session's labels are its marks: a run's replay names its run,
	// case and arm in them.
	QualityOf func(ctx context.Context, app, session string, labels map[string]string) (json.RawMessage, error)
	// Dev is whether the node is a development node (view/chat's dev).
	Dev bool
	// Answers reads which held calls an answer has landed for (each need
	// that is a held call carries its State); the zero value: none does.
	Answers CallAnswers
	// Env is the environment's name (arbor.WithEnvironmentName); "" none.
	Env string
	// Spans is the trace read's spans (view/diagnostics' turns; the
	// node's telemetry.TraceReader, a fleet's shared store where it has
	// one); nil when the node keeps none.
	Spans func(ctx context.Context, q telemetry.TraceQuery) ([]telemetry.Span, error)
	// Logs is the session's log lines (ReadLogs); nil leaves them out.
	Logs func(ctx context.Context, c domain.Caller, q domain.LogQuery) (ReadLogsResult, error)
	// Outbound is the session's outbound delivery (ReadOutbound); nil
	// leaves it out.
	Outbound func(ctx context.Context, c domain.Caller) (ReadOutboundResult, error)
	// Bindings is the session's bindings (the topology's subscriptions).
	Bindings func(ctx context.Context, sessionID string) ([]domain.Binding, error)
	// Exchange reads one recorded model call (GetExchange): the step
	// view's latency and purpose; nil leaves them out.
	Exchange func(ctx context.Context, c domain.Caller, ref string) (domain.Exchange, error)
	// Notes is the memory notes an actor sees (the memory module's
	// reading; nil notes: the app uses no memory); nil leaves the actor
	// page's memory part out.
	Notes func(ctx context.Context, s domain.Session, a domain.Agent) ([]ActorNote, error)
	// TraceURLTemplate is the exporter's trace link (--trace-url-template,
	// TraceIDPlaceholder where the id goes); "" names none.
	TraceURLTemplate string
	// States reads a state document by its hash for a session (StateDocs:
	// the step's drawer's documents and diff); nil gives the actor row's
	// document alone.
	States func(ctx context.Context, s domain.Session, sha256 string) (json.RawMessage, bool, error)
	Clock  domain.Clock
}

// SessionHead is what the session's every page draws in its head.
type SessionHead struct {
	Env        string               `json:"env,omitempty"` // the environment's name
	ID         string               `json:"id"`
	ExternalID string               `json:"external_id,omitempty"`
	App        string               `json:"app"`
	Release    string               `json:"release"`
	Revision   int                  `json:"revision,omitempty"`
	Ingress    string               `json:"ingress,omitempty"` // the ingress it was opened through (arbor.ingress)
	Partition  *SessionPartition    `json:"partition,omitempty"`
	Placement  string               `json:"placement"` // domain.PlacementOf its id; "" the default
	Status     domain.SessionStatus `json:"status"`
	// State is the session in one word: running (a turn is open),
	// waiting (a call is held on a human), idle, parked (a root is
	// parked), closing, closed, archived.
	State        string             `json:"state"`
	Kind         domain.SessionKind `json:"kind"`
	CreatedAt    time.Time          `json:"created_at"`
	ClosedAt     *time.Time         `json:"closed_at,omitempty"`
	ElapsedMS    int64              `json:"elapsed_ms"`                 // since created, until closed
	LastActivity *time.Time         `json:"last_activity_at,omitempty"` // the newest ledger row's time, or the newest turn's
	// ForkedFrom is a fork's origin with its fork point as a step of
	// the origin (the session read's forked_from).
	ForkedFrom *SessionForkHead `json:"forked_from,omitempty"`
	Outcome    *domain.Outcome  `json:"outcome,omitempty"` // how a closed session ended
	Successor  string           `json:"successor,omitempty"`
	// ClockOffsetMS is how far the session's clock has been advanced
	// past the node's (Sessions.AdvanceClock), absent at zero.
	ClockOffsetMS int64 `json:"clock_offset_ms,omitempty"`
}

// SessionPartition is the session's partition and its mode.
type SessionPartition struct {
	Name string               `json:"name"`
	Mode domain.PartitionMode `json:"mode"`
}

// SessionForkHead is a fork's origin.
type SessionForkHead struct {
	Session string `json:"session"`
	At      int64  `json:"at"`
	Step    int    `json:"step,omitempty"`
}

// SessionLabel is one label, in the key's order.
type SessionLabel struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// SessionSpend is the session's spend: what it spent of its pool, the
// spend after each of the tail's steps (oldest first), its mode, what it
// does when the pool is spent, and every cap read as lines.
type SessionSpend struct {
	SpentMicros  int64             `json:"spent_micros"`
	BudgetMicros int64             `json:"budget_micros,omitempty"`
	Series       []int64           `json:"series"`
	Mode         domain.BudgetMode `json:"mode"`
	OnExhausted  string            `json:"on_exhausted"`
	CapLines     []domain.CapLine  `json:"cap_lines"`
}

// SessionSteps is the session's step count and its newest turn.
type SessionSteps struct {
	Count int64        `json:"count"`
	Turn  *SessionTurn `json:"turn,omitempty"`
}

// SessionTurn is the turn the newest step belongs to: its actor, the
// turn (its epoch), the step in it, and the step across the session.
type SessionTurn struct {
	Agent       string `json:"agent"`
	Actor       string `json:"actor"`
	Epoch       int64  `json:"epoch"`
	Step        int    `json:"step"`
	SessionStep int64  `json:"session_step"`
	Receiving   bool   `json:"receiving"`
}

// SessionNeed is one thing waiting on a human: a held call (Kind held),
// an actor whose retries are spent (failed), or a park (park), each with
// the routes it admits by their names in the route table.
type SessionNeed struct {
	Kind  string `json:"kind"` // held | failed | park
	Agent string `json:"agent"`
	Actor string `json:"actor"`
	// a held call's
	CallID      string                `json:"call_id,omitempty"`
	Tool        string                `json:"tool,omitempty"`
	Reason      string                `json:"reason,omitempty"` // held: approval | client | external; park: its reason
	Arguments   json.RawMessage       `json:"arguments,omitempty"`
	Params      json.RawMessage       `json:"params,omitempty"`
	Prompt      string                `json:"prompt,omitempty"`
	Interrupted bool                  `json:"interrupted,omitempty"` // in flight when its node restarted (domain.HeldCall.Interrupted): the runtime asks to run it again
	To          *domain.CallAddressee `json:"to,omitempty"`
	RequestedAt *time.Time            `json:"requested_at,omitempty"`
	ExpiresAt   *time.Time            `json:"expires_at,omitempty"`
	MayAnswer   bool                  `json:"may_answer,omitempty"`
	// State is a held call's: waiting while no answer to it has landed,
	// answered once one has (pending in the actor's inbox, recorded by a
	// pass or decided by the answering turn) and the call has not left the
	// actor's state; the calls listing's reading (CallAnswers). The need
	// stays listed while answered. A need that is not a held call has none.
	State string `json:"state,omitempty"`
	// SessionStep is a held call's step across the session: the step whose
	// write requested it, when the tail holds it.
	SessionStep int64 `json:"session_step,omitempty"`
	// a park's (and a failed actor's); Code, Message and Details a limit
	// at the edge's: limit.budget or limit.rate, the plain words the
	// person was told, the provider's details
	Error        string          `json:"error,omitempty"`
	Step         int             `json:"step,omitempty"`
	At           *time.Time      `json:"at,omitempty"`
	RetryAttempt int             `json:"retry_attempt,omitempty"`
	Code         string          `json:"code,omitempty"`
	Message      string          `json:"message,omitempty"`
	Details      []domain.Detail `json:"details,omitempty"`
	// Routes is the verbs it admits: answer (call.answer), unpark
	// (agent.unpark), caps (caps.set).
	Routes map[string]string `json:"routes"`
}

// SessionErrors is how many of the tail's rows are failures (a crashed
// turn, a model failure, a blocked call, a refused lever), since the
// oldest row the tail holds.
type SessionErrors struct {
	Count int        `json:"count"`
	Since *time.Time `json:"since,omitempty"`
}

// SessionParticipant is one participant, present or left, with its last
// message or call in the tail.
type SessionParticipant struct {
	ID           string          `json:"id"`
	Subject      string          `json:"subject"`
	Audience     domain.Audience `json:"audience"`
	Role         string          `json:"role"`
	Name         string          `json:"name,omitempty"`
	JoinedAt     time.Time       `json:"joined_at"`
	LeftAt       *time.Time      `json:"left_at,omitempty"`
	LastActiveAt *time.Time      `json:"last_active_at,omitempty"`
	You          bool            `json:"you,omitempty"`
}

// SessionActor is one actor as the views show it.
type SessionActor struct {
	ID          string `json:"id"`
	Name        string `json:"name"`       // its display name
	Definition  string `json:"definition"` // the definition's name
	Kind        string `json:"kind"`       // agent | actor | relay
	InstanceKey string `json:"instance_key,omitempty"`
	Instanced   bool   `json:"instanced"`
	// Principal is who the actor acts for (docs/2026-11-10-design-connections.md §1).
	Principal domain.ActorPrincipal `json:"principal"`
	ParentID  string                `json:"parent_id,omitempty"`
	Status    domain.AgentStatus    `json:"status"`
	Receiving bool                  `json:"receiving"`
	Epoch     int64                 `json:"epoch"`
	// Needs is what on it waits on a human: held, failed, park; "" none.
	Needs string `json:"needs,omitempty"`
	// Held is the held calls' tools, in order (what it waits on).
	Held  []string    `json:"held"`
	Retry *ActorRetry `json:"retry,omitempty"`
	// Park is a parked actor's park: its reason, and for a limit at the
	// edge its code (limit.budget, limit.rate), the plain words the person
	// was told and the provider's details.
	Park  *ActorPark    `json:"park,omitempty"`
	Says  *ActorSays    `json:"says,omitempty"`
	Spend *ActorSpend   `json:"spend,omitempty"` // a ledger reader's
	Last  *ActorLast    `json:"last,omitempty"`
	Steps []ActorStep   `json:"recent,omitempty"` // topology: its newest steps in the tail, newest first
	Flow  *ActorTraffic `json:"traffic,omitempty"`
	// Inbox is how many messages wait in its inbox (delivered, consumed
	// by no step of the tail); a ledger reader's.
	Inbox *ActorInbox `json:"inbox,omitempty"`
	// CreatedAt and LastTurnAt are the row's.
	CreatedAt  time.Time  `json:"created_at"`
	LastTurnAt *time.Time `json:"last_turn_at,omitempty"`
}

// ActorRetry is a pending retry wake, or the retries spent.
//
// A rate-limit wake (Code limit.rate) is a wait the endpoint named: its
// Attempt is the count of consecutive rate-limit wakes and Of
// domain.RateLimitWakes; it spends none of lifetime.retry_wakes.
type ActorRetry struct {
	Attempt   int        `json:"attempt"`
	Of        int        `json:"of"`
	Exhausted bool       `json:"exhausted,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	Code      string     `json:"code,omitempty"`
	DueAt     *time.Time `json:"due_at,omitempty"`
}

// ActorPark is a parked actor's park as the views tell it (domain.Park).
type ActorPark struct {
	Reason  string          `json:"reason"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
	Details []domain.Detail `json:"details,omitempty"`
}

// ActorSays is what the actor shows of itself: its status line, what it
// was made for, its phase, the children it waits on, and what its inbox
// control refused.
type ActorSays struct {
	Status    string                `json:"status,omitempty"`
	Summary   string                `json:"summary,omitempty"`
	Phase     string                `json:"phase,omitempty"`
	WaitingOn []string              `json:"waiting_on,omitempty"`
	Refused   *domain.InboxRefusals `json:"refused,omitempty"`
}

// ActorSpend is an actor's own and inclusive spend and its sums.
type ActorSpend struct {
	OwnMicros       int64 `json:"own_micros"`
	InclusiveMicros int64 `json:"inclusive_micros"`
	Calls           int64 `json:"calls"`
	TokensIn        int64 `json:"tokens_in"`
	TokensOut       int64 `json:"tokens_out"`
	Steps           int64 `json:"steps"`
}

// ActorLast is an actor's newest step in the tail.
type ActorLast struct {
	SessionStep int64     `json:"session_step"`
	At          time.Time `json:"at"`
}

// ActorStep is one step of an actor in the tail.
type ActorStep struct {
	SessionStep int64     `json:"session_step"`
	Epoch       int64     `json:"epoch"`
	Step        int       `json:"step"`
	Final       bool      `json:"final"`
	At          time.Time `json:"at"`
	CostMicros  int64     `json:"cost_micros"`
	Consumed    int       `json:"consumed"`
	// ActedFor is the subjects the step's calls acted for (domain.ActedForOf).
	ActedFor []string `json:"acted_for"`
}

// ActorTraffic is how many messages an actor sent and received in the tail.
type ActorTraffic struct {
	Sent     int `json:"sent"`
	Received int `json:"received"`
}

// SessionActivity is one row of the ledger's tail.
type SessionActivity struct {
	Pos         int64     `json:"pos"`
	At          time.Time `json:"at"`
	Entry       string    `json:"entry"` // message | processed | outbox | event | step
	Kind        string    `json:"kind,omitempty"`
	FromAgent   string    `json:"from_agent,omitempty"`
	ToAgent     string    `json:"to_agent,omitempty"`
	Epoch       int64     `json:"epoch,omitempty"`
	Step        int       `json:"step,omitempty"`         // a step row's step in its turn
	SessionStep int64     `json:"session_step,omitempty"` // a step row's step across the session
	CostMicros  int64     `json:"cost_micros,omitempty"`  // a step row's
	Final       bool      `json:"final,omitempty"`
	// Mark says what it is to the console's marks: held (a call
	// requested of a human), failed (a crashed turn, a model failure),
	// park, cap (a cap reached), refusal (a blocked call or lever).
	Mark string `json:"mark,omitempty"`
}

// SessionOverview is view/overview.
type SessionOverview struct {
	AsOf         time.Time            `json:"as_of"`
	Head         SessionHead          `json:"head"`
	Labels       []SessionLabel       `json:"labels"`
	Spend        *SessionSpend        `json:"spend,omitempty"`
	Steps        *SessionSteps        `json:"steps,omitempty"`
	NeedsMe      []SessionNeed        `json:"needs_me"`
	Errors       *SessionErrors       `json:"errors,omitempty"`
	Participants []SessionParticipant `json:"participants"`
	Actors       []SessionActor       `json:"actors"`
	Activity     []SessionActivity    `json:"activity"`
}

// SessionTopology is view/topology.
type SessionTopology struct {
	AsOf   time.Time      `json:"as_of"`
	Head   SessionHead    `json:"head"`
	Labels []SessionLabel `json:"labels"`
	Spend  *SessionSpend  `json:"spend,omitempty"`
	Steps  *SessionSteps  `json:"steps,omitempty"`
	Actors []SessionActor `json:"actors"`
	Edges  []TopologyEdge `json:"edges"`
	Entry  *TopologyEntry `json:"entry,omitempty"`
	Flows  []TopologyFlow `json:"flows"`
	// Participants is the session's, as view/overview reads them (S1).
	Participants []SessionParticipant `json:"participants"`
}

// RosterActor is one actor of the roster (S4): tree order, depth first,
// children in spawn order.
type RosterActor struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	ParentID  string `json:"parent_id,omitempty"`
	Instanced bool   `json:"instanced"`
}

// roster is the session's actors in tree order with their kinds.
func (r sessionRead) roster() []RosterActor {
	out := []RosterActor{}
	for _, a := range r.actors(false) {
		out = append(out, RosterActor{ID: a.ID, Name: a.Name, Kind: a.Kind, ParentID: a.ParentID, Instanced: a.Instanced})
	}
	return out
}

// TopologyEdge is an edge the tree does not draw by nesting: a peer
// binding of the bundle's (@root:<def>) or a subscription a binding
// makes; From binds or subscribes to To, Via how.
type TopologyEdge struct {
	Kind string `json:"kind"` // peer | subscription
	From string `json:"from"`
	To   string `json:"to"`
	Via  string `json:"via"`
}

// TopologyEntry is where the outside meets the session: the root it was
// opened at and the ingress it came through.
type TopologyEntry struct {
	Agent   string `json:"agent"`
	Ingress string `json:"ingress,omitempty"`
}

// TopologyFlow is one direction of the tail's messages: From sent To
// Count ("" is the outside), PerMinute over the tail's span, by kind.
type TopologyFlow struct {
	From      string         `json:"from"`
	To        string         `json:"to"`
	Count     int            `json:"count"`
	PerMinute float64        `json:"per_minute"`
	Kinds     map[string]int `json:"kinds"`
}

// sessionRead is what both views gather: the session read, the costs and
// the tail when the caller reads the ledger.
type sessionRead struct {
	env    string
	now    time.Time
	c      domain.Caller
	get    GetSessionResult
	costs  *ReadCostsResult
	tail   []domain.LedgerEntry
	steps  map[int64]int64 // a step row's pos -> its step across the session
	byID   map[string]domain.Agent
	manif  domain.Manifest
	hasMan bool
	// print is the book's print the read's overlay was made with
	// (bookPrint; under the floor the held book's), set by ledgerBook
	print string
}

func (u SessionViews) read(ctx context.Context, c domain.Caller) (sessionRead, error) {
	r := sessionRead{now: u.Clock.Now(), c: c, env: u.Env}
	if u.Get == nil {
		return r, domain.New("unavailable.views", "this node serves no session views")
	}
	var err error
	if r.get, err = u.Get(ctx, c); err != nil {
		return r, err
	}
	r.byID = make(map[string]domain.Agent, len(r.get.Agents))
	for _, a := range r.get.Agents {
		r.byID[a.ID] = a
	}
	if m, err := domain.ManifestOf(r.get.Session); err == nil {
		r.manif, r.hasMan = m, true
	}
	if !c.Against(r.get.Session).ReadsLedger() {
		return r, nil
	}
	if u.Costs != nil {
		costs, err := u.Costs(ctx, c)
		if err != nil {
			return r, err
		}
		r.costs = &costs
	}
	if u.ReadLedger != nil {
		page, err := u.ReadLedger(ctx, c, ReadLedgerQuery{AfterPos: max(r.get.Head-SessionViewTail, 0), Limit: SessionViewTail})
		if err != nil {
			return r, err
		}
		r.tail = page.Entries
	}
	// the tail's steps numbered across the session: the newest is the
	// session's step count, each before it one less
	r.steps = map[int64]int64{}
	n := r.get.Session.Meter.Get(domain.CounterSteps)
	for i := len(r.tail) - 1; i >= 0; i-- {
		if r.tail[i].Entry == domain.EntryStep {
			r.steps[r.tail[i].Pos] = n
			n--
		}
	}
	return r, nil
}

// Overview runs view/overview for the caller, resolved against the session.
func (u SessionViews) Overview(ctx context.Context, c domain.Caller) (SessionOverview, error) {
	r, err := u.read(ctx, c)
	if err != nil {
		return SessionOverview{}, err
	}
	needs := r.needs()
	if err := u.Answers.State(ctx, r.get.Agents, needs); err != nil {
		return SessionOverview{}, err
	}
	out := SessionOverview{AsOf: r.now, Head: r.head(), Labels: r.labels(), Spend: r.spend(), Steps: r.stepsOf(),
		NeedsMe: needs, Participants: r.participants(), Actors: r.actors(false), Activity: r.activity()}
	if r.costs != nil {
		out.Errors = r.errors()
	}
	return out, nil
}

// Topology runs view/topology for the caller, resolved against the session.
func (u SessionViews) Topology(ctx context.Context, c domain.Caller) (SessionTopology, error) {
	r, err := u.read(ctx, c)
	if err != nil {
		return SessionTopology{}, err
	}
	out := SessionTopology{AsOf: r.now, Head: r.head(), Labels: r.labels(), Steps: r.stepsOf(), Actors: r.actors(true), Edges: []TopologyEdge{}, Flows: r.flows(),
		Participants: r.participants()}
	if sp := r.spend(); sp != nil {
		out.Spend = &SessionSpend{SpentMicros: sp.SpentMicros, BudgetMicros: sp.BudgetMicros, Series: []int64{}, Mode: sp.Mode, OnExhausted: sp.OnExhausted, CapLines: sp.CapLines}
	}
	if out.Edges, err = r.edges(ctx, u.Bindings); err != nil {
		return SessionTopology{}, err
	}
	if s := r.get.Session; s.EntryAgent != "" {
		out.Entry = &TopologyEntry{Agent: s.EntryAgent, Ingress: s.Labels[domain.LabelIngress]}
	}
	return out, nil
}

func (r sessionRead) head() SessionHead {
	s := r.get.Session
	h := SessionHead{Env: r.env, ID: s.ID, ExternalID: s.ExternalID, App: s.App, Release: s.Release, Revision: s.Revision, Ingress: s.Labels[domain.LabelIngress],
		Placement: domain.PlacementOf(s.ID), Status: s.Status, State: r.state(), Kind: s.Kind.OrLive(), CreatedAt: s.CreatedAt, ClosedAt: s.ClosedAt,
		Outcome: r.get.Outcome, Successor: s.Successor, ClockOffsetMS: s.ClockOffset.Milliseconds()}
	if s.Partition != "" {
		h.Partition = &SessionPartition{Name: s.Partition, Mode: s.PartitionMode}
	}
	end := r.now
	if s.ClosedAt != nil {
		end = *s.ClosedAt
	}
	h.ElapsedMS = max(end.Sub(s.CreatedAt).Milliseconds(), 0)
	if f := s.ForkedFrom; f != nil {
		h.ForkedFrom = &SessionForkHead{Session: f.Session, At: f.At, Step: r.get.ForkStep}
	}
	var last time.Time
	if len(r.tail) > 0 {
		last = r.tail[len(r.tail)-1].At
	}
	for _, a := range r.get.Agents {
		if a.LastTurnAt != nil && a.LastTurnAt.After(last) {
			last = *a.LastTurnAt
		}
	}
	if !last.IsZero() {
		h.LastActivity = &last
	}
	return h
}

// state is the session in one word (SessionHead.State).
func (r sessionRead) state() string { return sessionStateOf(r.get.Session, r.get.Agents, r.now) }

// sessionStateOf is domain.SessionStateOf: the one definition the stores'
// listings share.
func sessionStateOf(s domain.Session, agents []domain.Agent, now time.Time) string {
	return domain.SessionStateOf(s, agents, now)
}

func (r sessionRead) labels() []SessionLabel { return labelsOf(r.get.Session.Labels) }

// labelsOf is a session's labels as the views carry them, by key (none:
// an empty list). The console names a session by its name label when it
// has one (a convention, LabelName).
func labelsOf(labels map[string]string) []SessionLabel {
	out := []SessionLabel{}
	for k, v := range labels {
		out = append(out, SessionLabel{Key: k, Value: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// LabelName is the label a session's name is by convention: shown on a
// list row when present; nothing in the kernel reads it.
const LabelName = "name"

func (r sessionRead) spend() *SessionSpend {
	if r.costs == nil {
		return nil
	}
	c := r.costs
	sp := &SessionSpend{SpentMicros: c.SpentMicros, BudgetMicros: c.BudgetMicros, Mode: c.Mode, OnExhausted: c.OnExhausted, CapLines: c.CapLines, Series: []int64{}}
	if sp.CapLines == nil {
		sp.CapLines = []domain.CapLine{}
	}
	// the spend after each of the tail's steps, oldest first, ending at
	// what the session spent
	var costs []int64
	for _, e := range r.tail {
		if e.Entry == domain.EntryStep && e.Step != nil {
			costs = append(costs, e.Step.Meter.Get(domain.CounterCostMicros))
		}
	}
	at := c.SpentMicros
	series := make([]int64, len(costs))
	for i := len(costs) - 1; i >= 0; i-- {
		series[i] = at
		at -= costs[i]
	}
	sp.Series = series
	return sp
}

func (r sessionRead) stepsOf() *SessionSteps {
	if r.costs == nil {
		return nil
	}
	st := &SessionSteps{Count: r.get.Session.Meter.Get(domain.CounterSteps)}
	for i := len(r.tail) - 1; i >= 0; i-- {
		e := r.tail[i]
		if e.Entry != domain.EntryStep || e.Step == nil {
			continue
		}
		a := r.byID[e.Step.AgentID]
		st.Turn = &SessionTurn{Agent: e.Step.AgentID, Actor: a.DisplayName(), Epoch: e.Step.Epoch, Step: e.Step.Step, SessionStep: r.steps[e.Pos],
			Receiving: domain.Receiving(a, r.now) && a.Epoch == e.Step.Epoch}
		break
	}
	return st
}

// Route names (httpapi's route table) a need admits.
const (
	RouteCallAnswer  = "call.answer"
	RouteAgentUnpark = "agent.unpark"
	RouteCapsSet     = "caps.set"
)

func (r sessionRead) needs() []SessionNeed {
	out := needsOf(r.get.Agents, r.get.Parks, r.c.MayAnswer)
	// a held call's step: the step of the write that requested it
	requested := map[string]int64{}
	for _, e := range r.tail {
		for _, ev := range heldFacts(e) {
			if id := callIDOf(ev.Payload); id != "" && (ev.Kind == domain.LedgerEventCallRequested || ev.Kind == domain.LedgerEventApprovalRequested) && r.steps[e.Pos] > 0 {
				requested[id] = r.steps[e.Pos]
			}
		}
	}
	for i := range out {
		if out[i].Kind == "held" {
			out[i].SessionStep = requested[out[i].CallID]
		}
	}
	return out
}

func needSince(n SessionNeed) time.Time {
	switch {
	case n.RequestedAt != nil:
		return *n.RequestedAt
	case n.At != nil:
		return *n.At
	}
	return time.Time{}
}

// heldKinds are the loop's facts of a held call: asked, then approved,
// denied, answered or timed out. The loop records each as a note of the
// step that met it (domain.LoopEntries: none of them is emitted), never
// as a ledger event; the client hears the call_waiting outbox row.
var heldKinds = map[string]bool{
	domain.LedgerEventCallRequested: true, domain.LedgerEventApprovalRequested: true,
	domain.LedgerEventApprovalGranted: true, domain.LedgerEventApprovalDenied: true,
	domain.LedgerEventCallAnswered: true, domain.LedgerEventCallTimedOut: true, domain.LedgerEventApprovalTimedOut: true,
}

// heldFacts is a step row's held-call notes as the events they record
// (the step's position and time, its actor, the kind, the note's body as
// the payload); none for any other row.
func heldFacts(e domain.LedgerEntry) []domain.LedgerEntry {
	if e.Entry != domain.EntryStep || e.Step == nil {
		return nil
	}
	var out []domain.LedgerEntry
	for _, n := range e.Step.Notes {
		if k, ok := domain.LoopNoteKind(n.Type); ok && heldKinds[k] {
			out = append(out, domain.LedgerEntry{Pos: e.Pos, At: e.At, Entry: domain.EntryEvent, Kind: k, FromAgent: e.Step.AgentID, Payload: n.Body})
		}
	}
	return out
}

// errorKinds are the ledger events a view counts as errors.
var errorKinds = map[string]bool{
	domain.LedgerEventTurnCrashed: true, domain.LedgerEventModelFailure: true,
	domain.LedgerEventGuardrailBlock: true, domain.LedgerEventBudgetDenied: true,
}

func (r sessionRead) errors() *SessionErrors {
	e := &SessionErrors{}
	if len(r.tail) > 0 {
		since := r.tail[0].At
		e.Since = &since
	}
	for _, row := range r.tail {
		if row.Entry == domain.EntryEvent && errorKinds[row.Kind] {
			e.Count++
		}
	}
	return e
}

func (r sessionRead) participants() []SessionParticipant {
	last := map[string]time.Time{}
	for _, e := range r.tail {
		if e.Speaker != nil && e.Speaker.Participant != "" && e.Entry == "message" {
			last[e.Speaker.Participant] = e.At
		}
	}
	me := ""
	if r.c.Participant != nil {
		me = r.c.Participant.ID
	}
	out := []SessionParticipant{}
	for _, p := range r.get.Session.Participants {
		p = r.c.ParticipantRead(p) // another's identity is the record's (domain.Caller.SeesIdentityOf)
		sp := SessionParticipant{ID: p.ID, Subject: p.Subject, Audience: p.Audience, Role: p.Role, Name: p.Name, JoinedAt: p.JoinedAt, LeftAt: p.LeftAt, You: p.ID == me}
		if t, ok := last[p.ID]; ok {
			sp.LastActiveAt = &t
		}
		out = append(out, sp)
	}
	return out
}

func (r sessionRead) kindOf(a domain.Agent) string {
	if !r.hasMan {
		return domain.DefinitionAgent
	}
	def, ok := r.manif.Agents[a.Template()]
	switch {
	case !ok:
		return domain.DefinitionAgent
	case def.Relay:
		return "relay"
	}
	return def.DefinitionKind()
}

// actors is every actor as the views show it, roots first in their order,
// each child after its parent's earlier children; steps adds each one's
// newest steps in the tail (the topology's drawer).
func (r sessionRead) actors(steps bool) []SessionActor {
	costs := map[string]AgentCost{}
	if r.costs != nil {
		for _, a := range r.costs.Agents {
			costs[a.AgentID] = a
		}
	}
	recent := map[string][]ActorStep{}
	last := map[string]ActorLast{}
	traffic := map[string]*ActorTraffic{}
	for i := len(r.tail) - 1; i >= 0; i-- {
		e := r.tail[i]
		switch {
		case e.Entry == domain.EntryStep && e.Step != nil:
			id := e.Step.AgentID
			if _, ok := last[id]; !ok {
				last[id] = ActorLast{SessionStep: r.steps[e.Pos], At: e.At}
			}
			if steps && len(recent[id]) < 5 {
				recent[id] = append(recent[id], ActorStep{SessionStep: r.steps[e.Pos], Epoch: e.Step.Epoch, Step: e.Step.Step, Final: e.Step.Final,
					At: e.At, CostMicros: e.Step.Meter.Get(domain.CounterCostMicros), Consumed: len(e.Step.Processed), ActedFor: append([]string{}, domain.ActedForOf(e.Step.Entries)...)})
			}
		case e.Entry == "message":
			for _, id := range []string{e.FromAgent, e.ToAgent} {
				if id != "" && traffic[id] == nil {
					traffic[id] = &ActorTraffic{}
				}
			}
			if e.FromAgent != "" {
				traffic[e.FromAgent].Sent++
			}
			if e.ToAgent != "" {
				traffic[e.ToAgent].Received++
			}
		}
	}
	children := map[string][]domain.Agent{}
	var roots []domain.Agent
	for _, a := range r.get.Agents {
		if a.ParentID == "" || r.byID[a.ParentID].ID == "" {
			roots = append(roots, a)
		} else {
			children[a.ParentID] = append(children[a.ParentID], a)
		}
	}
	out := []SessionActor{}
	var walk func(a domain.Agent)
	walk = func(a domain.Agent) {
		out = append(out, r.actor(a, costs, last, recent, traffic))
		for _, ch := range children[a.ID] {
			walk(ch)
		}
	}
	for _, a := range roots {
		walk(a)
	}
	return out
}

func (r sessionRead) actor(a domain.Agent, costs map[string]AgentCost, last map[string]ActorLast, recent map[string][]ActorStep, traffic map[string]*ActorTraffic) SessionActor {
	shown := domain.Shown(a)
	out := SessionActor{ID: a.ID, Name: a.DisplayName(), Definition: a.Template(), Kind: r.kindOf(a), InstanceKey: a.InstanceKey, Instanced: a.InstanceKey != "", Principal: a.Principal.Normal(),
		ParentID: a.ParentID, Status: a.Status, Receiving: domain.Receiving(a, r.now), Epoch: a.Epoch, CreatedAt: a.CreatedAt, LastTurnAt: a.LastTurnAt,
		Steps: recent[a.ID], Held: []string{}}
	for _, h := range shown.Held {
		out.Held = append(out.Held, h.Tool)
	}
	life, _ := domain.LifetimeOf(a)
	switch {
	case a.Status == domain.AgentParked && r.get.Parks[a.ID].Resumable():
		// the model, not the bundle: its retry wakes spent, or a limit at
		// the edge; the next message brings it back
		p := r.get.Parks[a.ID]
		out.Needs = "failed"
		if p.RetryExhausted {
			out.Retry = &ActorRetry{Attempt: p.RetryAttempt, Of: life.RetryWakes, Exhausted: true, Reason: p.Reason}
		}
	case a.Status == domain.AgentParked:
		out.Needs = "park"
	case len(shown.Held) > 0:
		out.Needs = "held"
	}
	if p, ok := r.get.Parks[a.ID]; ok && a.Status == domain.AgentParked {
		out.Park = &ActorPark{Reason: p.Reason, Code: p.Code, Message: p.Message, Details: p.Details}
	}
	if rt, ok := r.get.Retries[a.ID]; ok && a.Status.Live() && a.Status != domain.AgentParked {
		due := rt.DueAt
		out.Retry = &ActorRetry{Attempt: rt.Attempt, Of: life.RetryWakes, Reason: rt.Reason, DueAt: &due}
		if rt.Rate > 0 {
			out.Retry.Attempt, out.Retry.Of, out.Retry.Code = rt.Rate, domain.RateLimitWakes, domain.CodeLimitRate
		}
	}
	says := ActorSays{Summary: shown.Summary, Phase: shown.Phase}
	if st := shown.StatusShown(); !st.IsZero() {
		says.Status = st.Text
	}
	if r.costs != nil {
		if shown.Join != nil {
			says.WaitingOn = shown.Join.Children
		}
		if shown.Inbox != nil {
			says.Refused = shown.Inbox.Refused
		}
	}
	if says.Status != "" || says.Summary != "" || says.Phase != "" || says.WaitingOn != nil || says.Refused != nil {
		out.Says = &says
	}
	if c, ok := costs[a.ID]; ok {
		out.Spend = &ActorSpend{OwnMicros: c.Own.TotalMicros(), InclusiveMicros: c.Inclusive.TotalMicros(),
			Calls:    c.Meter.Get(domain.CounterModelCalls) + c.Meter.Get(domain.CounterToolCalls),
			TokensIn: c.Meter.Get(domain.CounterTokensIn), TokensOut: c.Meter.Get(domain.CounterTokensOut), Steps: c.Meter.Get(domain.CounterSteps)}
	}
	if l, ok := last[a.ID]; ok {
		out.Last = &l
	}
	if t := traffic[a.ID]; t != nil {
		out.Flow = t
	}
	if r.costs != nil {
		out.Inbox = r.inboxOf(a, false)
	}
	return out
}

// activityMark is what a ledger row is to the console's marks.
func activityMark(e domain.LedgerEntry) string {
	if e.Kind == domain.TypeCapReached && e.Entry != "message" {
		return "cap" // the kernel's fact, wherever it is written
	}
	if e.Entry == "outbox" && e.Kind == domain.OutboxCallWaiting {
		return "held" // the held call's signal to the outside
	}
	for _, ev := range heldFacts(e) {
		if ev.Kind == domain.LedgerEventCallRequested || ev.Kind == domain.LedgerEventApprovalRequested {
			return "held" // the step that staged the hold
		}
	}
	if e.Entry != domain.EntryEvent {
		return ""
	}
	switch e.Kind {
	case domain.LedgerEventTurnCrashed, domain.LedgerEventModelFailure:
		return "failed"
	case domain.LedgerEventPark:
		return "park"
	case domain.LedgerEventGuardrailBlock, domain.LedgerEventBudgetDenied:
		return "refusal"
	}
	return ""
}

// activity is the tail, newest first, at most activityRows.
const activityRows = 50

func (r sessionRead) activity() []SessionActivity {
	out := []SessionActivity{}
	for i := len(r.tail) - 1; i >= 0 && len(out) < activityRows; i-- {
		e := r.tail[i]
		a := SessionActivity{Pos: e.Pos, At: e.At, Entry: e.Entry, Kind: e.Kind, FromAgent: e.FromAgent, ToAgent: e.ToAgent, Epoch: e.Epoch, Mark: activityMark(e)}
		if e.Entry == domain.EntryStep && e.Step != nil {
			a.FromAgent, a.Epoch, a.Step, a.Final = e.Step.AgentID, e.Step.Epoch, e.Step.Step, e.Step.Final
			a.SessionStep, a.CostMicros = r.steps[e.Pos], e.Step.Meter.Get(domain.CounterCostMicros)
		}
		out = append(out, a)
	}
	return out
}

// edges is the bundle's peer edges between the session's roots and the
// subscriptions its bindings make (a spawn's binding is the tree's).
func (r sessionRead) edges(ctx context.Context, bindings func(context.Context, string) ([]domain.Binding, error)) ([]TopologyEdge, error) {
	out := []TopologyEdge{}
	if r.hasMan {
		rows := map[string][]string{} // a root's definition name -> its rows
		for _, a := range r.get.Agents {
			if a.ParentID == "" {
				rows[a.Template()] = append(rows[a.Template()], a.ID)
			}
		}
		for _, e := range r.manif.Peers {
			for _, from := range rows[e.From] {
				for _, to := range rows[e.To] {
					out = append(out, TopologyEdge{Kind: "peer", From: from, To: to, Via: "@root:" + e.To})
				}
			}
		}
	}
	if bindings == nil || r.costs == nil {
		return out, nil
	}
	bs, err := bindings(ctx, r.get.Session.ID)
	if err != nil {
		return nil, err
	}
	for _, b := range bs {
		if b.Target.Actor == "" || b.Made == domain.MadeBySpawn || r.byID[b.Target.Actor].ID == "" {
			continue
		}
		via := "outbox"
		if len(b.Types) > 0 {
			via = strings.Join(b.Types, ",")
		}
		switch b.Source.Kind {
		case domain.BindActor:
			out = append(out, TopologyEdge{Kind: "subscription", From: b.Target.Actor, To: b.Source.Actor, Via: via})
		case domain.BindDefinition:
			for _, a := range r.get.Agents {
				if a.ParentID == "" && a.Template() == b.Source.Definition {
					out = append(out, TopologyEdge{Kind: "subscription", From: b.Target.Actor, To: a.ID, Via: via})
				}
			}
		case domain.BindForest:
			for _, a := range r.get.Agents {
				if a.ParentID == "" && a.ID != b.Source.Actor {
					out = append(out, TopologyEdge{Kind: "subscription", From: b.Target.Actor, To: a.ID, Via: via})
				}
			}
		}
	}
	return out, nil
}

// flows is the tail's messages by direction ("" the outside), oldest
// direction first.
func (r sessionRead) flows() []TopologyFlow {
	out := []TopologyFlow{}
	if len(r.tail) == 0 {
		return out
	}
	span := r.now.Sub(r.tail[0].At).Minutes()
	idx := map[[2]string]int{}
	for _, e := range r.tail {
		if e.Entry != "message" {
			continue
		}
		k := [2]string{e.FromAgent, e.ToAgent}
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, TopologyFlow{From: e.FromAgent, To: e.ToAgent, Kinds: map[string]int{}})
		}
		out[i].Count++
		out[i].Kinds[e.Kind]++
	}
	for i := range out {
		if span > 0 {
			out[i].PerMinute = float64(out[i].Count) / span
		}
	}
	return out
}
