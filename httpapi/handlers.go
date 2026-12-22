package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// ---- wire shapes (snake_case) ---------------------------------------------------

type createSessionResponse struct {
	SessionID  string `json:"session_id"`
	ExternalID string `json:"external_id,omitempty"`
	App        string `json:"app"`
	Release    string `json:"release"`            // the release (its version) the session runs
	Revision   int    `json:"revision,omitempty"` // the revision (rN) it pinned (model.md §6)
	// Ingress is what the session came through (docs/2026-10-23-design-ingress.md
	// §3.3; none on the explicit open).
	Ingress string            `json:"ingress,omitempty"`
	Roots   map[string]string `json:"roots"`
	// Instances is every instanced root's rows the caller may see, by name
	// (model.md §4 "Route modes"); none at creation.
	Instances     map[string][]instanceJSON `json:"instances,omitempty"`
	Token         string                    `json:"token,omitempty"`
	Participants  []participantJSON         `json:"participants,omitempty"`   // the creator, joined as p1 (model.md §4)
	Partition     string                    `json:"partition,omitempty"`      // the partition the session is in (model.md §2), none when the app declares none
	PartitionMode domain.PartitionMode      `json:"partition_mode,omitempty"` // its mode (model.md §2.1)
	// Warnings is what the open found and did not refuse (a
	// contract_drift: docs/2026-10-10-design-application.md §9), absent when none.
	Warnings []warningJSON `json:"warnings,omitempty"`
}

// ContractHeader names, on a session open, the contract hash the caller's
// client was built against (docs/2026-10-10-design-application.md §9): a hash other
// than the one the session runs answers with a contract_drift warning.
const ContractHeader = "X-Arbor-Contract"

// warningJSON is a warning on the wire: the error envelope's code, reason
// and details, for something that was not refused.
type warningJSON struct {
	Code    string          `json:"code"`
	Reason  string          `json:"reason"`
	Details []domain.Detail `json:"details"`
}

func toWarningsJSON(ws []usecase.Warning) []warningJSON {
	if len(ws) == 0 {
		return nil
	}
	out := make([]warningJSON, 0, len(ws))
	for _, w := range ws {
		d := w.Details
		if d == nil {
			d = []domain.Detail{}
		}
		out = append(out, warningJSON{Code: w.Code, Reason: w.Reason, Details: d})
	}
	return out
}

// instanceJSON is one row of an instanced root.
type instanceJSON struct {
	Key     string             `json:"key"`
	AgentID string             `json:"agent_id"`
	Status  domain.AgentStatus `json:"status"`
}

func toInstancesJSON(in map[string][]usecase.InstanceRef) map[string][]instanceJSON {
	if in == nil {
		return nil
	}
	out := make(map[string][]instanceJSON, len(in))
	for name, refs := range in {
		list := make([]instanceJSON, 0, len(refs))
		for _, r := range refs {
			list = append(list, instanceJSON{Key: r.Key, AgentID: r.AgentID, Status: r.Status})
		}
		out[name] = list
	}
	return out
}

type sessionJSON struct {
	ID         string               `json:"id"`
	ExternalID string               `json:"external_id,omitempty"`
	EntryAgent string               `json:"entry_agent,omitempty"`
	App        string               `json:"app"`
	Release    string               `json:"release"`            // the release (its version) the session runs
	Revision   int                  `json:"revision,omitempty"` // the revision (rN) it pinned (model.md §6)
	Status     domain.SessionStatus `json:"status"`
	Kind       domain.SessionKind   `json:"kind"` // live or replay (model.md §2.12 "Replays")
	Labels     map[string]string    `json:"labels"`
	Params     json.RawMessage      `json:"params,omitempty"`
	// BudgetMicros, Meter and Caps are spend: a ledger reader's only
	// (domain.Caller.ReadsLedger; live RPG third run N9), absent for anyone
	// else.
	BudgetMicros  int64                `json:"budget_micros,omitempty"` // the pool it pinned (BudgetConfig.Pool)
	Meter         domain.Meter         `json:"meter,omitempty"`         // every counter's sum (docs/2026-10-04-design-kernel.md §7)
	Caps          []domain.Cap         `json:"caps,omitempty"`          // the session's caps
	Steps         *domain.StepsConfig  `json:"steps,omitempty"`         // its steps cap, read from Caps (domain.StepsOf; model.md §2.7)
	CreatedAt     time.Time            `json:"created_at"`
	ClosedAt      *time.Time           `json:"closed_at,omitempty"`
	ForkedFrom    *forkedFromJSON      `json:"forked_from,omitempty"`    // a fork's origin: {session, at, as_of, step} (model.md §20)
	Outcome       *outcomeJSON         `json:"outcome,omitempty"`        // a single-session read of a closed session: how it ended (its outcome entry)
	Imported      *domain.ImportParams `json:"imported,omitempty"`       // an imported session's origin: {digest, head, at} (model.md §2.13 "Import")
	Archive       *archiveRecordJS     `json:"archive,omitempty"`        // an archived session's archive record (docs/2026-10-04-design-archive.md §4)
	Partition     string               `json:"partition,omitempty"`      // the app's partition the session is in (model.md §2); none when it is in none
	PartitionMode domain.PartitionMode `json:"partition_mode,omitempty"` // the partition's mode (model.md §2.1); none when it is in none
	Successor     string               `json:"successor,omitempty"`      // the session that continues it (model.md §2.1 "The successor")
	Predecessor   string               `json:"predecessor,omitempty"`    // the session it continues
	// ClockOffsetMS is how far the session's clock has been advanced
	// past the node's (domain.Session.ClockOffset), absent at zero
	ClockOffsetMS int64               `json:"clock_offset_ms,omitempty"`
	Parked        *parkedRootJSON     `json:"parked,omitempty"`       // listing only: a root the runtime parked (the session's status still reads running)
	Participants  []participantJSON   `json:"participants,omitempty"` // everyone who joined, present or left (model.md §4); none on a fork
	Me            *callerViewJSON     `json:"me,omitempty"`           // a single-session read only: the caller's own view (model.md §4), never on a FindSessions listing
	Roles         map[string]roleJSON `json:"roles,omitempty"`        // a single-session read only: every role, joined with what admits to it (model.md §4), never on a FindSessions listing
	// Roots and Instances (a single-session read only, model.md §4 "Route
	// modes"): the singleton roots' ids by name, and every instanced
	// root's rows the caller may see.
	Roots     map[string]string         `json:"roots,omitempty"`
	Instances map[string][]instanceJSON `json:"instances,omitempty"`
}

// forkedFromJSON is a fork's origin (domain.ForkOrigin): the session, the
// ledger position the copy stops at and that entry's time, and, on a
// single-session read, the position as a step of the origin (the steps
// it had committed there; usecase.GetSessionResult.ForkStep).
type forkedFromJSON struct {
	Session string    `json:"session"`
	At      int64     `json:"at"`
	AsOf    time.Time `json:"as_of,omitzero"`
	Step    int       `json:"step,omitempty"`
}

// outcomeJSON is a closed session's outcome (domain.Outcome) as the read
// shows it.
type outcomeJSON struct {
	Status    string   `json:"status"`
	EndReason string   `json:"end_reason"`
	Summary   string   `json:"summary,omitempty"`
	Artifacts []string `json:"artifacts,omitempty"`
}

// roleJSON is a role as the session sees it (domain.SessionRole): the
// manifest's spec joined with the admission entries pinned at creation —
// each an audience (a string) or {attr, value} — so an inviter can pick an
// audience, or the attribute to give the invitee, without being shown the
// app's whole audience list.
type roleJSON struct {
	Max       int                    `json:"max"`
	Principal bool                   `json:"principal,omitempty"`
	Join      domain.ParticipantJoin `json:"join"`
	Admits    []domain.Admit         `json:"admits"`
}

func toRolesJSON(roles map[string]domain.SessionRole) map[string]roleJSON {
	out := make(map[string]roleJSON, len(roles))
	for name, r := range roles {
		admits := r.Admits
		if admits == nil {
			admits = []domain.Admit{}
		}
		out[name] = roleJSON{Max: r.Max, Principal: r.Principal, Join: r.Join, Admits: admits}
	}
	return out
}

// callerMayJSON is the caller's fine-grained holdings on a session.
type callerMayJSON struct {
	Post  bool `json:"post"`
	Tail  bool `json:"tail"`
	Grant bool `json:"grant"`
}

// joinOptionJSON is a role the caller could still take, and how.
type joinOptionJSON struct {
	Role string                 `json:"role"`
	How  domain.ParticipantJoin `json:"how"`
}

// meParticipantJSON is the caller's own participant row, trimmed to what a
// composer needs to say who it posts as.
type meParticipantJSON struct {
	ID   string `json:"id"`
	Role string `json:"role"`
}

// callerViewJSON is the session's "me": the caller's own view (model.md §4
// "Participants"), computed fresh on every read so a UI knows, before the
// caller types, whether they may post and how to join if they may not.
type callerViewJSON struct {
	Participant *meParticipantJSON `json:"participant"`
	May         callerMayJSON      `json:"may"`
	Join        []joinOptionJSON   `json:"join"`
	// Instances is, per instanced root, the key of the instance the caller
	// reaches by its name (model.md §4 "Route modes").
	Instances map[string]string `json:"instances,omitempty"`
}

func toCallerViewJSON(v domain.CallerView) *callerViewJSON {
	j := &callerViewJSON{May: callerMayJSON{Post: v.May.Post, Tail: v.May.Tail, Grant: v.May.Grant}, Join: []joinOptionJSON{}}
	if v.Participant != nil {
		j.Participant = &meParticipantJSON{ID: v.Participant.ID, Role: v.Participant.Role}
	}
	for _, o := range v.Join {
		j.Join = append(j.Join, joinOptionJSON{Role: o.Role, How: o.How})
	}
	j.Instances = v.Instances
	return j
}

// parkJSON is a parked agent's park (domain.Park): the facts of the park
// event that parked it.
type parkJSON struct {
	Reason string    `json:"reason"`
	Error  string    `json:"error"`
	Step   int       `json:"step"`
	At     time.Time `json:"at"`
	// RetryAttempt and RetryExhausted are a provider park's: the attempt
	// that found lifetime.retry_wakes spent (domain.Park.RetryExhausted).
	RetryAttempt   int  `json:"retry_attempt,omitempty"`
	RetryExhausted bool `json:"retry_exhausted,omitempty"`
	// Code, Message and Details are a limit at the edge's (limit.budget,
	// limit.rate): its code, the plain words the person was told, the
	// provider's details.
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
	Details []domain.Detail `json:"details,omitempty"`
}

// parkedRootJSON is a listed session's parked root.
type parkedRootJSON struct {
	AgentID string `json:"agent_id"`
	parkJSON
}

// retryJSON is an agent's pending retry wake (domain.PendingRetry): its last
// turn failed because the model was out of reach and a wake is staged to try
// again at due_at; the agent is running, between attempts.
//
// Of is how many attempts it gets (lifetime.retry_wakes); Exhausted says
// they are spent: the agent is parked (its park's retry_exhausted), with
// no wake due.
//
// A rate-limit wake (code limit.rate) counts its consecutive wakes against
// domain.RateLimitWakes instead, and spends no retry wake.
type retryJSON struct {
	Attempt   int       `json:"attempt"`
	Of        int       `json:"of"`
	Exhausted bool      `json:"exhausted,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Code      string    `json:"code,omitempty"`
	Error     string    `json:"error,omitempty"`
	DueAt     time.Time `json:"due_at,omitzero"`
}

func toParkJSON(p domain.Park) parkJSON {
	return parkJSON{Reason: p.Reason, Error: p.Error, Step: p.Step, At: p.At, RetryAttempt: p.RetryAttempt, RetryExhausted: p.RetryExhausted,
		Code: p.Code, Message: p.Message, Details: p.Details}
}

type agentJSON struct {
	ID string `json:"id"`
	// Principal is who the actor acts for (docs/2026-11-10-design-connections.md §1):
	// {kind: app} or {kind: participant, participant: <id>}.
	Principal     domain.ActorPrincipal `json:"principal"`
	SessionID     string                `json:"session_id"`
	ParentID      string                `json:"parent_id,omitempty"`
	DefinitionURN string                `json:"definition_urn"`
	Modules       []string              `json:"modules"`
	Status        domain.AgentStatus    `json:"status"`
	Phase         string                `json:"phase,omitempty"`
	Epoch         int64                 `json:"epoch"`
	TurnCount     int                   `json:"turn_count"`
	FailedTurns   int                   `json:"failed_turns"`
	LeaseHolder   string                `json:"lease_holder,omitempty"` // the node hosting it now
	// Meter, Subtree and Caps are spend: a ledger reader's only
	// (domain.Caller.ReadsLedger; live RPG third run N9).
	Meter      domain.Meter `json:"meter,omitempty"`   // its own sums
	Subtree    domain.Meter `json:"subtree,omitempty"` // its subtree's
	Caps       []domain.Cap `json:"caps,omitempty"`    // its actor and subtree caps
	LastTurnAt *time.Time   `json:"last_turn_at,omitempty"`
	CreatedAt  time.Time    `json:"created_at"`
	ClosedAt   *time.Time   `json:"closed_at,omitempty"`
	Parked     *parkJSON    `json:"parked,omitempty"` // status parked: why (its park event)
	Retry      *retryJSON   `json:"retry,omitempty"`  // running, a retry wake pending after a provider outage; or parked, the wakes spent
	// WaitingOn is the children a pending join waits on (its
	// projection's join), by id; a ledger reader's only.
	WaitingOn []string   `json:"waiting_on,omitempty"`
	Held      []heldJSON `json:"held,omitempty"` // every held call: approval, client, external (§7.3c)
	// Name, Summary and TaskStatus say what the agent was for and what it
	// is doing now (§7.3a); a viewer shows Name, else the definition's
	// agent name (domain.Agent.DisplayName). Phase, Summary, TaskStatus
	// and Held come from its projection, never its state
	// (domain.Shown, docs/2026-10-04-design-agent.md decision 2).
	Name       string          `json:"name,omitempty"`
	Summary    string          `json:"summary,omitempty"`
	TaskStatus *taskStatusJSON `json:"task_status,omitempty"`
	// Inbox is the actor's inbox control (model.md §2.2 "The inbox
	// control"), from its projection as the status is: the roles whose
	// user messages it does not take, why, the words a client may show,
	// by whom (self, operator) and when; absent when it accepts everyone.
	Inbox *domain.InboxState `json:"inbox,omitempty"`
	// Relay says its definition is a relay (model.md §3 "The relay"), as
	// the session's pinned definition says: an actor that re-emits each
	// message to the audience the message calls for.
	Relay bool `json:"relay,omitempty"`
	// Projection is what the actor shows of itself, as its behavior
	// returned it (an agent's: domain.AgentProjection); Receiving says a
	// turn is running on it now (domain.Receiving: its claim live and not
	// through its final step).
	Projection json.RawMessage `json:"projection,omitempty"`
	Receiving  bool            `json:"receiving"`
	// Definition is the definition's agent name; InstanceKey an instanced
	// root's key (model.md §4 "Route modes"), none on any other agent.
	Definition  string `json:"definition,omitempty"`
	InstanceKey string `json:"instance_key,omitempty"`
}

// taskStatusJSON is an agent's task status: by is "agent" (its own
// set_status) or "platform" (reported, parked, closed).
type taskStatusJSON struct {
	Text string    `json:"text"`
	At   time.Time `json:"at"`
	By   string    `json:"by"`
}

// taskStatusOf is what the agent is doing now: its projection's status,
// the lifecycle's parked and closed over it (domain.Shown).
func taskStatusOf(p domain.AgentProjection) *taskStatusJSON {
	ts := p.StatusShown()
	if ts.IsZero() {
		return nil
	}
	return &taskStatusJSON{Text: ts.Text, At: ts.At, By: ts.By}
}

// heldJSON is a held call as a client sees it (domain.HeldCall less what
// stays in the state: the token's hash).
type heldJSON struct {
	CallID      string                `json:"call_id"`
	Tool        string                `json:"tool"`
	Reason      domain.HoldReason     `json:"reason"`
	Arguments   json.RawMessage       `json:"arguments,omitempty"`
	Prompt      string                `json:"prompt,omitempty"`
	Interrupted bool                  `json:"interrupted,omitempty"` // an approval to run again a call in flight at a restart
	To          *domain.CallAddressee `json:"to,omitempty"`
	Params      json.RawMessage       `json:"params,omitempty"`
	Correlation string                `json:"correlation,omitempty"`
	RequestedAt time.Time             `json:"requested_at"`
	ExpiresAt   time.Time             `json:"expires_at"`
}

func toHeldJSON(c domain.HeldCall) heldJSON {
	var args json.RawMessage
	if c.Reason != domain.HoldExternal {
		args = c.Arguments
		if len(args) == 0 {
			args = json.RawMessage(`{}`)
		}
	}
	return heldJSON{CallID: c.CallID, Tool: c.Tool, Reason: c.Reason, Arguments: args, Prompt: c.Prompt, Interrupted: c.Interrupted, To: c.To, Params: c.Params, Correlation: c.Correlation, RequestedAt: c.RequestedAt, ExpiresAt: c.ExpiresAt}
}

func heldOf(p domain.AgentProjection) []heldJSON {
	if len(p.Held) == 0 {
		return nil
	}
	out := make([]heldJSON, 0, len(p.Held))
	for _, c := range p.Held {
		out = append(out, toHeldJSON(c))
	}
	return out
}

// seenBy is session s as caller c may be told of it: its external id is
// its opener's and the operators' alone (domain.Caller.SeesExternalID).
func seenBy(c domain.Caller, s domain.Session) domain.Session {
	if !c.SeesExternalID(s) {
		s.ExternalID = ""
	}
	return s
}

// toSessionJSON renders a session; spend says the reader reads spend (a
// ledger reader: domain.Caller.ReadsLedger), else the spend fields are
// absent.
func toSessionJSON(s domain.Session, spend bool) sessionJSON {
	labels := s.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	j := sessionJSON{ID: s.ID, ExternalID: s.ExternalID, EntryAgent: s.EntryAgent, App: s.App, Release: s.Release, Revision: s.Revision, Status: s.Status, Kind: s.Kind.OrLive(), Labels: labels,
		Params: domain.RedactParams(s.Params), CreatedAt: s.CreatedAt, ClosedAt: s.ClosedAt,
		Participants: toParticipantsJSON(s.Participants), Partition: s.Partition, PartitionMode: s.PartitionMode,
		Successor: s.Successor, Predecessor: s.Predecessor, ClockOffsetMS: s.ClockOffset.Milliseconds()}
	if f := s.ForkedFrom; f != nil {
		j.ForkedFrom = &forkedFromJSON{Session: f.Session, At: f.At, AsOf: f.AsOf}
	}
	if s.Archive != nil {
		a := archiveRecordOf(*s.Archive)
		j.Archive = &a
	}
	if imp, ok := domain.ImportOf(s.Params); ok {
		j.Imported = &imp
	}
	if spend {
		j.BudgetMicros, j.Meter, j.Caps = domain.BudgetOf(s).Pool(), s.Meter, s.Caps
		if steps := domain.StepsOf(s); steps.Cap > 0 {
			j.Steps = &steps
		}
	}
	return j
}

// toAgentJSON renders an agent as of now; st (a forest read's
// usecase.Stuck) lifts a parked agent's park and a retrying agent's pending
// wake beside it; spend says the reader reads spend (toSessionJSON).
func toAgentJSON(a domain.Agent, st usecase.Stuck, now time.Time, spend bool) agentJSON {
	shown := domain.Shown(a)
	modules := make([]string, 0, len(a.Modules))
	for name := range a.Modules {
		modules = append(modules, name)
	}
	sort.Strings(modules)
	j := agentJSON{ID: a.ID, Principal: a.Principal.Normal(), SessionID: a.SessionID, ParentID: a.ParentID, DefinitionURN: a.DefinitionURN,
		Modules: modules, Status: a.Status, Phase: shown.Phase, Epoch: a.Epoch, TurnCount: a.TurnCount,
		FailedTurns: a.FailedTurns, LeaseHolder: a.LeaseHolder, LastTurnAt: a.LastTurnAt, CreatedAt: a.CreatedAt, ClosedAt: a.ClosedAt,
		Parked: parkedOf(a, st), Retry: retryOf(a, st), Held: heldOf(shown),
		Name: a.Name, Summary: shown.Summary, TaskStatus: taskStatusOf(shown), Inbox: shown.Inbox, Definition: a.Template(), InstanceKey: a.InstanceKey,
		Projection: a.Projection, Receiving: domain.Receiving(a, now)}
	if spend {
		j.Meter, j.Subtree, j.Caps = a.Meter, a.Subtree, a.Caps
		if shown.Join != nil {
			j.WaitingOn = shown.Join.Children
		}
	}
	return j
}

// relayDefinitions is the session's relay definitions by name, from its
// pinned definition (domain.AgentDef.Relay); none when it carries none.
func relayDefinitions(s domain.Session) map[string]bool {
	m, err := domain.ManifestOf(s)
	if err != nil {
		return nil
	}
	return m.RelayDefinitions()
}

// parkedOf and retryOf are the read model's: a parked agent always carries
// parked (empty facts if its park event could not be read); nothing of the
// state reaches the wire: what an agent shows is its projection.
func parkedOf(a domain.Agent, st usecase.Stuck) *parkJSON {
	if a.Status != domain.AgentParked {
		return nil
	}
	j := toParkJSON(st.Parks[a.ID])
	return &j
}

func retryOf(a domain.Agent, st usecase.Stuck) *retryJSON {
	life, _ := domain.LifetimeOf(a)
	if a.Status == domain.AgentParked {
		// a park that spent the retry wakes: the retry, exhausted
		if p, ok := st.Parks[a.ID]; ok && p.RetryExhausted {
			return &retryJSON{Attempt: p.RetryAttempt, Of: life.RetryWakes, Exhausted: true, Reason: p.Reason, Error: p.Error}
		}
		return nil
	}
	r, ok := st.Retries[a.ID]
	if !ok || !a.Status.Live() {
		return nil
	}
	if r.Rate > 0 {
		return &retryJSON{Attempt: r.Rate, Of: domain.RateLimitWakes, Reason: r.Reason, Code: domain.CodeLimitRate, Error: r.Error, DueAt: r.DueAt}
	}
	return &retryJSON{Attempt: r.Attempt, Of: life.RetryWakes, Reason: r.Reason, Error: r.Error, DueAt: r.DueAt}
}

// ---- sessions -----------------------------------------------------------------------

// openBody is a session open's body: the inputs and what the open takes
// beside them; Root is the root the session talks to ("" the first
// exposed); Ingress and Revision are the explicit open's (createSession),
// which the ingress path refuses (the path is the address).
type openBody struct {
	Params       json.RawMessage   `json:"params"`
	Labels       map[string]string `json:"labels"`
	ExternalID   string            `json:"external_id"`
	BudgetMicros int64             `json:"budget_micros"`
	Root         string            `json:"root"`
	Ingress      json.RawMessage   `json:"ingress"`
	Revision     json.RawMessage   `json:"revision"`
	// Steps is the session's steps cap over the settings' (model.md
	// §2.7): {cap, grace}
	Steps domain.StepsConfig `json:"steps"`
	// Settings is the session level of the configuration
	// (docs/configuration-model.md §5): values by flat key for keys tagged
	// session (app.caps first), pinned on this session alone; any other
	// key is req.invalid.params (the use case's)
	Settings domain.SessionSettings `json:"settings"`
	// Overlay and Until (model.md §2.12 "An overlay", "An until"): a
	// node in development mode only, as a fork
	Overlay domain.Overlay `json:"overlay"`
	Until   domain.Until   `json:"until"`
	// Intercepts, Seed and Scenario (model.md §2.12 "Intercepts"): a
	// fresh session's table, as a fork's, on a --dev node
	Intercepts []domain.Intercept `json:"intercepts"`
	Seed       *int64             `json:"seed"`
	Scenario   string             `json:"scenario"`
}

// decodeOpenBody reads an open's body, refusing any of refused it names
// (req.invalid.params, the field named) and checking the shapes.
func decodeOpenBody(w http.ResponseWriter, r *http.Request, refused ...string) (openBody, error) {
	var body openBody
	if err := decodeJSON(w, r, &body, true); err != nil {
		return openBody{}, err
	}
	named := map[string]json.RawMessage{"ingress": body.Ingress, "revision": body.Revision}
	for _, f := range refused {
		if jsonPresent(named[f]) {
			return openBody{}, domain.Invalid("the path is the address: the body names no "+f,
				domain.FieldDetail(f, "address", "an open through an ingress names the ingress in its path, and no revision"))
		}
	}
	if body.BudgetMicros < 0 {
		return openBody{}, domain.Invalid("budget_micros must be 0 or more", domain.FieldDetail("budget_micros", "range", "a budget is a whole number of micro-dollars, 0 or more"))
	}
	if len(body.ExternalID) > 256 {
		return openBody{}, domain.Invalid("external_id too long", domain.FieldDetail("external_id", "max_length", "256"))
	}
	if !jsonPresent(body.Params) {
		body.Params = nil
	} else if !jsonObject(body.Params) {
		return openBody{}, domain.Invalid("params must be an object", domain.FieldDetail("params", "type.object", "params must be a JSON object"))
	}
	return body, nil
}

// cmd is the open of app the body asks for, the address aside.
func (b openBody) cmd(app string, r *http.Request) usecase.CreateSessionCmd {
	return usecase.CreateSessionCmd{
		App: app, Params: b.Params, Labels: b.Labels, ExternalID: b.ExternalID, BudgetMicros: b.BudgetMicros, Root: b.Root,
		Contract: strings.TrimSpace(r.Header.Get(ContractHeader)), Steps: b.Steps, Settings: b.Settings,
		Overlay: b.Overlay, Until: b.Until, Intercepts: b.Intercepts, Seed: b.Seed, Scenario: b.Scenario,
	}
}

// createSession answers POST /v1/apps/{app}/sessions, the explicit open
// (docs/2026-10-23-design-ingress.md §3.3): an operator's or a service's, on a
// revision the body names ({revision, root?, …}; the revision is
// required), with no ingress. Anyone else is auth.forbidden, told the
// ingress path: the use case decides who may, and that the revision is
// named (CreateSessionCmd.Explicit).
// openerReads is the opener as a reader of the session an open answers: a
// keyed open may answer a session that existed, whose other participants'
// identities are not the opener's to read (domain.Caller.SeesIdentityOf).
func openerReads(r *http.Request) domain.Caller {
	id := domain.IdentityFrom(r.Context())
	return domain.Caller{Identity: id, Kind: domain.KindOf(id, false)}
}

func (s *Server) createSession(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	app := r.PathValue("app")
	body, err := decodeOpenBody(w, r, "ingress")
	if err != nil {
		return err
	}
	var revision int
	if jsonPresent(body.Revision) {
		if err := json.Unmarshal(body.Revision, &revision); err != nil || revision <= 0 {
			return domain.Invalid("a revision is a positive integer", domain.FieldDetail("revision", "format", string(body.Revision)))
		}
	}
	cmd := body.cmd(app, r)
	cmd.Explicit = true
	return s.open(w, r, cmd, "", revision)
}

// open runs cmd through ingress, or on revision (the explicit open), and
// writes the open's answer: 201, or 200 when the external id named a
// session that already existed.
func (s *Server) open(w http.ResponseWriter, r *http.Request, cmd usecase.CreateSessionCmd, ingress string, revision int) error {
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	cmd.Ingress, cmd.Revision, cmd.Key = ingress, revision, key
	res, err := s.deps.CreateSession.Do(r.Context(), cmd)
	if err != nil {
		return err
	}
	trace.SpanFromContext(r.Context()).SetAttributes(telemetry.Facets{
		SessionID: res.Session.ID, BundleRelease: res.Session.Release, BundleRevision: res.Session.Revision,
	}.Attributes()...)
	roots := res.Roots
	if roots == nil {
		roots = map[string]string{}
	}
	status := http.StatusCreated
	if res.Existing {
		status = http.StatusOK // the key named a session that already existed (§7.1)
	}
	writeJSON(w, status, createSessionResponse{
		SessionID: res.Session.ID, ExternalID: res.Session.ExternalID, App: res.Session.App, Release: res.Session.Release, Revision: res.Session.Revision,
		Ingress: res.Session.Labels[domain.LabelIngress], Roots: roots, Token: res.Token,
		Participants: toParticipantsJSON(openerReads(r).ParticipantsRead(res.Session.Participants)), Partition: res.Session.Partition, PartitionMode: res.Session.PartitionMode, Warnings: toWarningsJSON(res.Warnings),
	})
	return nil
}

// findSessions answers GET /v1/sessions?app=&status=&partition=&label=k=v&limit=&after=&mine=&id=;
// label repeats; id keeps the one session of that id (usecase.FindSessionsQuery.ID). Shape is checked here; the use case checks the values.
// after is a page's next (SessionCursorParam): the listing continues past
// that session, newest first, by the keyset the stores read
// (domain.SessionFilter.After); next is "" when the page was not full.
// Without mine it is an operator's listing; with mine=true, the caller's
// own sessions (a present participant's): the route's declaration admits
// each.
func (s *Server) findSessions(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	q := r.URL.Query()
	mine := false
	if raw := q.Get("mine"); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return domain.Invalid("mine is not a boolean", domain.FieldDetail("mine", "format", raw))
		}
		mine = b
	}
	f := domain.SessionFilter{App: q.Get("app"), Status: domain.SessionStatus(q.Get("status")), Partition: q.Get("partition")}
	for _, kv := range q["label"] {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return domain.Invalid("malformed label filter", domain.FieldDetail("label", "format", kv+" (want k=v)"))
		}
		if f.Labels == nil {
			f.Labels = map[string]string{}
		}
		f.Labels[k] = v
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return domain.Invalid("limit is not a number", domain.FieldDetail("limit", "format", raw))
		}
		f.Limit = n
	}
	if raw := q.Get("after"); raw != "" {
		c, err := ParseSessionCursor(raw)
		if err != nil {
			return err
		}
		f.After = &c
	}
	// replays are listed only when asked for (model.md §2.12 "Replays"):
	// kind=live (the default), replay or any
	switch raw := domain.SessionKind(q.Get("kind")); raw {
	case "", domain.SessionLive, domain.SessionReplay, domain.SessionKindAny:
		f.Kind = raw
	default:
		return domain.Invalid("kind is live, replay or any", domain.FieldDetail("kind", "enum", string(raw)))
	}
	rows, err := s.deps.FindSessions.List(r.Context(), usecase.FindSessionsQuery{SessionFilter: f, Mine: mine, ID: q.Get("id")})
	if err != nil {
		return err
	}
	var parked map[string]usecase.ParkedRoot
	if s.deps.ParkedRoots != nil {
		if parked, err = s.deps.ParkedRoots.Listed(r.Context(), rows); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, SessionsView(rows, parked, NextSessions(rows, f.Limit)))
	return nil
}

// NextSessions is the after of the page past rows, read with limit (0: the
// store's default): "" when the page was not full.
func NextSessions(rows []usecase.ListedSession, limit int) string {
	if limit <= 0 {
		limit = domain.DefaultFindLimit
	}
	if len(rows) == 0 || len(rows) < limit {
		return ""
	}
	return SessionCursorParam(domain.CursorOf(rows[len(rows)-1].Session))
}

// SessionCursorParam is a listing position as the after parameter carries
// it: opaque to the caller, the session's creation time and id.
func SessionCursorParam(c domain.SessionCursor) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(c.CreatedAt.UnixNano(), 10) + ":" + c.ID))
}

// ParseSessionCursor reads an after parameter SessionCursorParam wrote.
func ParseSessionCursor(raw string) (domain.SessionCursor, error) {
	bad := domain.Invalid("after is not a position of this listing", domain.FieldDetail("after", "format", "the next of an earlier page"))
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return domain.SessionCursor{}, bad
	}
	at, id, ok := strings.Cut(string(b), ":")
	n, err := strconv.ParseInt(at, 10, 64)
	if !ok || err != nil || id == "" {
		return domain.SessionCursor{}, bad
	}
	return domain.SessionCursor{CreatedAt: time.Unix(0, n).UTC(), ID: id}, nil
}

func (s *Server) getSession(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	res, err := s.deps.GetSession.Do(r.Context(), c)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, SessionView(res, c, s.deps.Clock.Now()))
	return nil
}

// costs are micro-dollars, split by what was bought, own and inclusive
// (the agent plus its descendants) per agent, and the session's pool.
type spendJSON struct {
	LLMMicros     int64 `json:"llm_micros"`
	ToolMicros    int64 `json:"tool_micros"`
	TotalMicros   int64 `json:"total_micros"`
	Calls         int   `json:"calls"`
	UnpricedCalls int   `json:"unpriced_calls"`
}

func toSpendJSON(s usecase.Spend) spendJSON {
	return spendJSON{LLMMicros: s.LLMMicros, ToolMicros: s.ToolMicros, TotalMicros: s.TotalMicros(), Calls: s.Calls, UnpricedCalls: s.Unpriced}
}

func (s *Server) readCosts(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	res, err := s.deps.ReadCosts.Do(r.Context(), c)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, CostsView(res))
	return nil
}

func (s *Server) terminateSession(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	res, err := s.deps.TerminateSession.Do(r.Context(), c)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, TerminatedView(res))
	return nil
}

// terminateSessionAsOperator is POST /v1/admin/sessions/{id}/terminate:
// the operator's, answered as the participant's terminate is.
func (s *Server) terminateSessionAsOperator(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if c.Session == nil {
		return domain.NotFound("session", r.PathValue("id"))
	}
	res, err := s.deps.TerminateSession.ByOperator(r.Context(), c)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, TerminatedView(res))
	return nil
}

// advanceSessionClock answers POST /v1/admin/sessions/{id}/clock/advance
// {by: "<duration>"} (docs/model.md §2.11 "The session's clock"): 200
// {session_id, clock_offset_ms, due}; 409 conflict.clock_fixed for a live
// session on a node not in development mode, 400 for a by that is not a
// positive whole number of milliseconds.
func (s *Server) advanceSessionClock(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.AdvanceSessionClock == nil {
		return domain.New("unavailable.clock", "this node does not advance a session's clock")
	}
	if c.Session == nil {
		return domain.NotFound("session", r.PathValue("id"))
	}
	var body struct {
		By string `json:"by"`
	}
	if err := DecodeJSON(w, r, &body, false); err != nil {
		return err
	}
	by, err := time.ParseDuration(body.By)
	if err != nil {
		return domain.Invalid("by is a duration", domain.FieldDetail("by", "format", `a Go duration, such as "1h" or "90m"`))
	}
	res, err := s.deps.AdvanceSessionClock.Do(r.Context(), c, by)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		SessionID     string `json:"session_id"`
		ClockOffsetMS int64  `json:"clock_offset_ms"`
		Due           int    `json:"due"`
	}{c.Session.ID, res.Offset.Milliseconds(), res.Due})
	return nil
}

// purgeSession answers DELETE /v1/admin/sessions/{id}: 200 with what went
// (purged is false when there was no such session: a second call is a
// no-op; traces_erased false with traces_error when the trace store did
// not erase the session's spans and records, which a second call
// finishes; keys_error when the per-actor ephemeral keys of an archive of
// another version could not be named and stay), 409 conflict.session_open for a session neither closed nor
// archived.
func (s *Server) purgeSession(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.PurgeSession == nil {
		return domain.New("unavailable.purge", "this node does not purge sessions")
	}
	id := r.PathValue("id")
	force, err := forceOf(r)
	if err != nil {
		return err
	}
	do := s.deps.PurgeSession.Do
	if force {
		do = s.deps.PurgeSession.Force
	}
	res, err := do(r.Context(), c, id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		SessionID string                 `json:"session_id"`
		Purged    bool                   `json:"purged"`
		Blobs     int                    `json:"blobs"`
		Keys      int                    `json:"keys"`
		Traces    bool                   `json:"traces_erased"`
		TraceErr  string                 `json:"traces_error,omitempty"`
		KeysErr   string                 `json:"keys_error,omitempty"`
		Actors    []string               `json:"actors,omitempty"`
		Modules   []domain.ModuleOutcome `json:"modules,omitempty"`
	}{id, res.Purged, res.Blobs, res.Keys, res.TracesErased, res.TracesError, res.KeysError, res.Actors, res.Modules})
	return nil
}

// archiveSession answers POST /v1/admin/sessions/{id}/archive: 200 with the
// session's archive record (archived is false when it was archived
// already), 409 conflict.session_open for a session not closed,
// conflict.archive_stale when late writes kept moving it.
func (s *Server) archiveSession(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.ArchiveSession == nil {
		return domain.New("unavailable.archive", "this node does not archive sessions")
	}
	id := r.PathValue("id")
	force, err := forceOf(r)
	if err != nil {
		return err
	}
	do := s.deps.ArchiveSession.Do
	if force {
		do = s.deps.ArchiveSession.Force
	}
	res, err := do(r.Context(), c, id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		SessionID string          `json:"session_id"`
		Archived  bool            `json:"archived"`
		Archive   archiveRecordJS `json:"archive"`
	}{id, res.Archived, archiveRecordOf(res.Archive)})
	return nil
}

// forceOf reads ?force= of an archive or a purge: true drops what a module
// is still owed for the session (an outbound target's entries left), on the
// module's log, instead of refusing conflict.outbound_undelivered.
func forceOf(r *http.Request) (bool, error) {
	raw := r.URL.Query().Get("force")
	if raw == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return false, domain.Invalid("force is not a boolean", domain.FieldDetail("force", "format", raw))
	}
	return b, nil
}

// archiveRecordJS is an archive record on the wire.
type archiveRecordJS struct {
	Ref  string    `json:"ref"`
	Size int64     `json:"size"`
	Head int64     `json:"head"`
	At   time.Time `json:"at"`
}

func archiveRecordOf(a domain.SessionArchive) archiveRecordJS {
	return archiveRecordJS{Ref: a.Ref, Size: a.Size, Head: a.Head, At: a.At}
}

// archiveFile answers GET /v1/admin/sessions/{id}/archive[?head=<pos>]:
// the archive file, gzip-compressed JSON Lines, as an attachment: an
// archived session's as it is stored, any other session's written now from
// the session read whole; ?head= cuts it at that position, the end of a
// write (400 req.invalid.params with the nearest otherwise), the prefix an
// import makes a session of (docs/model.md §2.13).
func (s *Server) archiveFile(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.ArchiveFile == nil {
		return domain.New("unavailable.archive", "this node does not read archives")
	}
	id := r.PathValue("id")
	var head int64
	if raw := r.URL.Query().Get("head"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			return domain.Invalid("head is a ledger position", domain.FieldDetail("head", "format", raw))
		}
		head = n
	}
	rec, data, err := s.deps.ArchiveFile.Do(r.Context(), c, id, head)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", domain.ArchiveMime)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Content-Disposition", `attachment; filename="`+id+`.arbor-archive.jsonl.gz"`)
	w.Header().Set("ETag", `"`+rec.Ref+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return nil
}

// readOutbound is a session's outbound delivery, by ingress (an
// operator's read).
func (s *Server) readOutbound(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.ReadOutbound == nil {
		return domain.New("unavailable.outbound", "this node does not read outbound delivery")
	}
	res, err := s.deps.ReadOutbound.Do(r.Context(), c)
	if err != nil {
		return err
	}
	WriteJSON(w, http.StatusOK, res)
	return nil
}

// readSessionStreams answers GET /v1/admin/sessions/{id}/streams: the
// session's streams beside its ledger and the follows open on it.
func (s *Server) readSessionStreams(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.ReadSessionStreams == nil {
		return domain.New("unavailable.streams", "this node does not read a session's streams")
	}
	res, err := s.deps.ReadSessionStreams.Do(r.Context(), c)
	if err != nil {
		return err
	}
	WriteJSON(w, http.StatusOK, res)
	return nil
}

// unparkAgent returns a parked agent to service (tasks 28c): 202, the
// unpark message left for it; 409 conflict.not_parked when it is not.
func (s *Server) unparkAgent(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.UnparkAgent == nil {
		return domain.New("unavailable.unpark", "this node does not unpark agents")
	}
	res, err := s.deps.UnparkAgent.Do(r.Context(), c, usecase.UnparkAgentCmd{AgentID: r.PathValue("agent")})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, res)
	return nil
}

// setInbox is an operator's write of an actor's inbox control (model.md
// §2.2 "The inbox control"): {refuse: [roles] | "all", reason?, message?},
// the whole list (none or [] accepts everyone). 202: the inbox message
// left for the actor, which its next step applies.
func (s *Server) setInbox(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.SetInbox == nil {
		return domain.New("unavailable.inbox", "this node does not set an actor's inbox")
	}
	var body struct {
		Refuse  json.RawMessage `json:"refuse"`
		Reason  string          `json:"reason"`
		Message string          `json:"message"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	cmd := usecase.SetInboxCmd{AgentID: r.PathValue("agent"), Reason: body.Reason, Message: body.Message}
	if raw := bytes.TrimSpace(body.Refuse); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		var all string
		if err := json.Unmarshal(raw, &all); err == nil {
			if all != "all" {
				return domain.Invalid(`refuse is a list of roles or "all"`, domain.FieldDetail("refuse", "type", `a list of roles, or "all"`))
			}
			cmd.All = true
		} else if err := json.Unmarshal(raw, &cmd.Refuse); err != nil {
			return domain.Invalid(`refuse is a list of roles or "all"`, domain.FieldDetail("refuse", "type", `a list of roles, or "all"`))
		}
	}
	res, err := s.deps.SetInbox.Do(r.Context(), c, cmd)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, res)
	return nil
}

func (s *Server) setCaps(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.SetCaps == nil {
		return domain.New("unavailable.caps", "this node does not set caps")
	}
	var body struct {
		AgentID string       `json:"agent_id"`
		Caps    []domain.Cap `json:"caps"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	res, err := s.deps.SetCaps.Do(r.Context(), c, usecase.SetCapsCmd{AgentID: body.AgentID, Caps: body.Caps})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// ---- messages ---------------------------------------------------------------------------

// idempotencyKey is the request's Idempotency-Key (docs/model.md §7.2, "A
// key on a post"): "" when the header is absent, req.invalid.params (field
// Idempotency-Key) when it is not one to 256 visible ASCII characters. The
// one reading every route that posts a message, a client event or opens a
// session takes; the resource modules' routes ask the same function
// (domain.CheckIdempotencyKey).
func idempotencyKey(r *http.Request) (string, error) {
	return domain.CheckIdempotencyKey(r.Header.Values(domain.IdempotencyKeyHeader))
}

func (s *Server) postMessage(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	return s.post(w, r, c, r.PathValue("agent"))
}

// post delivers the request's message to agentID as the caller (a
// delegated identity is the person's: the authenticator resolved that).
func (s *Server) post(w http.ResponseWriter, r *http.Request, c domain.Caller, agentID string) error {
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	var body struct {
		Kind    string          `json:"kind"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	if !jsonPresent(body.Payload) {
		return domain.Invalid("payload is required", domain.FieldDetail("payload", "required", "payload is required"))
	}
	if !jsonObject(body.Payload) {
		return domain.Invalid("payload must be an object", domain.FieldDetail("payload", "type.object", "payload must be a JSON object"))
	}
	span := trace.SpanFromContext(r.Context())
	if body.Kind != "" {
		span.SetAttributes(telemetry.KeyMessageKind.String(body.Kind))
	}
	res, err := s.deps.PostMessage.Do(r.Context(), c, usecase.PostMessageCmd{
		AgentID:      agentID,
		Kind:         domain.MessageKind(body.Kind),
		Payload:      body.Payload,
		TraceContext: s.traceContext(r),
		Key:          key,
	})
	if err != nil {
		return err
	}
	span.SetAttributes(telemetry.KeyMessageSeq.Int64(res.Seq))
	writeJSON(w, http.StatusAccepted, struct {
		MessageID string `json:"message_id"`
		Seq       int64  `json:"seq"`
		AgentID   string `json:"agent_id"`
		Repeated  bool   `json:"repeated,omitempty"` // a keyed post the node had already stored
	}{res.MessageID, res.Seq, agentID, res.Repeated})
	return nil
}

// rootJSON is the row a caller reaches by a root's name (model.md §4
// "Route modes").
type rootJSON struct {
	Name     string     `json:"name"`
	Instance string     `json:"instance"`      // singleton | participant | role | label:<k>
	Key      string     `json:"key,omitempty"` // the caller's key; none for a singleton
	Agent    *agentJSON `json:"agent"`
	Created  bool       `json:"created,omitempty"`
}

func toRootJSON(t usecase.RootTarget, now time.Time, spend bool) rootJSON {
	j := rootJSON{Name: t.Name, Instance: string(t.Mode.Normal()), Key: t.Key, Created: t.Created}
	if t.Agent != nil {
		a := toAgentJSON(*t.Agent, usecase.Stuck{}, now, spend)
		j.Agent = &a
	}
	return j
}

// getRoot answers the row the caller reaches by the root's name: a
// singleton's, or the caller's own instance; not_found.instance when an
// instanced root has none for the caller yet.
func (s *Server) getRoot(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.Roots == nil {
		return domain.New("unavailable.roots", "this node does not address roots by name")
	}
	t, err := s.deps.Roots.FindRoot(r.Context(), c, r.PathValue("name"))
	if err != nil {
		return err
	}
	if t.Agent == nil {
		return domain.NotFound("instance", domain.InstanceName(t.Name, t.Key))
	}
	writeJSON(w, http.StatusOK, toRootJSON(t, s.deps.Clock.Now(), c.ReadsLedger()))
	return nil
}

// postToRoot posts to a root by name: the caller's instance of an
// instanced root is opened first when it has none (model.md §4 "Route
// modes"), then the message goes the way of any post. The answer names
// the agent it reached.
func (s *Server) postToRoot(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.Roots == nil {
		return domain.New("unavailable.roots", "this node does not address roots by name")
	}
	t, err := s.deps.Roots.OpenRoot(r.Context(), c, r.PathValue("name"), domain.ActionPost)
	if err != nil {
		return err
	}
	return s.post(w, r, c, t.Agent.ID)
}

// answerCall answers a held call (model.md §7.3c): {approved, note?} for
// an approval, {result} or {error} (and token?, an external call's
// completion token) for a client or external call. A client_event of
// subtype call_answer under the hood, so the post use case checks it (the
// post grant, a call that waits, an answer that fits its reason, who may
// answer) and the wake policy claims the agent on it at once. Answers 202
// like a posted message.
func (s *Server) answerCall(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	// an answer is one message per hold already (usecase.CallAnswerID): a
	// key adds nothing, and is checked as every route's is
	if _, err := idempotencyKey(r); err != nil {
		return err
	}
	var body struct {
		Approved *bool           `json:"approved"`
		Note     string          `json:"note"`
		Result   json.RawMessage `json:"result"`
		Error    *string         `json:"error"`
		Token    string          `json:"token"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	payload := map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": r.PathValue("call_id")}
	if body.Approved != nil {
		payload["approved"] = *body.Approved
	}
	if body.Note != "" {
		payload["note"] = body.Note
	}
	if body.Result != nil {
		payload["result"] = body.Result
	}
	if body.Error != nil {
		payload["error"] = *body.Error
	}
	if body.Token != "" {
		payload["token"] = body.Token
	}
	return s.postAnswer(w, r, c, payload)
}

// listCalls lists the session's held calls the caller may answer (model.md
// §7.3c): a client that reconnects finds what waits on it.
func (s *Server) listCalls(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.ListCalls == nil {
		return domain.New("unavailable.calls", "this node does not list held calls")
	}
	calls, err := s.deps.ListCalls.Do(r.Context(), c)
	if err != nil {
		return err
	}
	type callJSON struct {
		AgentID string `json:"agent_id"`
		heldJSON
		// State is waiting, or answered once an answer to the call landed
		// and before it leaves the actor's state (usecase.ListCalls)
		State string `json:"state"`
	}
	out := make([]callJSON, 0, len(calls))
	for _, wc := range calls {
		out = append(out, callJSON{AgentID: wc.AgentID, heldJSON: toHeldJSON(wc.Call), State: wc.State})
	}
	writeJSON(w, http.StatusOK, struct {
		Calls []callJSON `json:"calls"`
	}{out})
	return nil
}

// getMessage answers GET …/messages/{mid}[?agent=<id>]: the message a post's
// 202 named, with consumed_pos, the position of the step that consumed it
// (absent until one has). Only its sender or an operator reads it; one sent
// to another actor than ?agent= names is not found.
func (s *Server) getMessage(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.GetMessage == nil {
		return domain.New("unavailable.messages", "this node does not read a message")
	}
	v, err := s.deps.GetMessage.Do(r.Context(), c, usecase.GetMessageQuery{ID: r.PathValue("mid"), AgentID: r.URL.Query().Get("agent")})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		MessageID   string    `json:"message_id"`
		Seq         int64     `json:"seq"`
		AgentID     string    `json:"agent_id"`
		Kind        string    `json:"kind"`
		At          time.Time `json:"at"`
		ConsumedPos int64     `json:"consumed_pos,omitempty"` // absent until a turn consumed it
		Withdrawn   bool      `json:"withdrawn,omitempty"`    // taken back instead of consumed
	}{v.ID, v.Seq, v.AgentID, string(v.Kind), v.At, v.ConsumedPos, v.Withdrawn})
	return nil
}

// traceContext is the producer trace context stored on a message: the
// caller's traceparent verbatim when they sent one, else this request's
// server span so the consuming turn can still link back.
func (s *Server) traceContext(r *http.Request) string {
	if tp := r.Header.Get("traceparent"); tp != "" {
		return tp
	}
	carrier := propagation.MapCarrier{}
	s.propagator.Inject(r.Context(), carrier)
	return carrier.Get("traceparent")
}

// ---- artifacts ------------------------------------------------------------------------------

func (s *Server) putArtifact(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.Blobs == nil {
		return domain.New("unavailable.artifacts", "this node does not store session artifacts")
	}
	ct := r.Header.Get("Content-Type")
	if ct == "" {
		return domain.Invalid("Content-Type is required", domain.FieldDetail("content_type", "required", "Content-Type header names the artifact's mime type"))
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return domain.Invalid("Content-Type is not a valid media type", domain.FieldDetail("content_type", "format.mime", err.Error()))
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.deps.MaxArtifactBytes))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return domain.New(codeTooLarge, fmt.Sprintf("artifact exceeds %d bytes", s.deps.MaxArtifactBytes)).
				WithDetails(domain.FieldDetail("body", "too_large", err.Error()))
		}
		return domain.New(codeBody, "could not read request body").WithCause(err)
	}
	art, err := s.deps.Blobs.Put(r.Context(), c, mediaType, data)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, struct {
		Ref   string `json:"ref"`
		Mime  string `json:"mime"`
		Bytes int64  `json:"bytes"`
	}{art.Ref, art.Mime, art.Bytes})
	return nil
}

func (s *Server) getArtifact(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.Blobs == nil {
		return domain.New("unavailable.artifacts", "this node does not store session artifacts")
	}
	art, data, err := s.deps.Blobs.Get(r.Context(), c, r.PathValue("ref"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", art.Mime)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable") // content-addressed
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return nil
}

// getExchange answers one recorded model call (domain.Exchange) as stored:
// the ref is what a step's cost record names (steps[].cost.calls[].exchange).
func (s *Server) getExchange(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.GetExchange == nil {
		return domain.New("unavailable.exchanges", "this node does not serve model exchanges")
	}
	x, err := s.deps.GetExchange.Do(r.Context(), c, usecase.GetExchangeQuery{Ref: r.PathValue("ref")})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, x)
	return nil
}

// getHTTPExchange answers one recorded outbound HTTP call
// (domain.HTTPExchange, arbor:http) as stored: the ref is what its record
// names (a host entry's exchange, an http.exchange event's).
func (s *Server) getHTTPExchange(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.GetHTTPExchange == nil {
		return domain.New("unavailable.exchanges", "this node does not serve HTTP exchanges")
	}
	x, err := s.deps.GetHTTPExchange.Do(r.Context(), c, usecase.GetHTTPExchangeQuery{Ref: r.PathValue("ref")})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, x)
	return nil
}

// ---- admin ---------------------------------------------------------------------------------

// putEnvironmentSettings writes the app's environment document (PUT
// …/settings/environment) and putOverrideSettings its overrides (PUT
// …/settings/overrides, the console's): putSettingsDoc.
func (s *Server) putEnvironmentSettings(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	return s.putSettingsDoc(w, r, catalog.SettingsEnvironment)
}

func (s *Server) putOverrideSettings(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	return s.putSettingsDoc(w, r, catalog.SettingsOverrides)
}

// putSettingsDoc stores one of an app's settings documents. The body is the
// document: a partial domain.AppSettings in its JSON form. Its "version",
// when given, is the document version the caller read (a stale one is
// conflict.stale_version); its "app", when given, must be the path's. The
// answer is the document as stored (credentials redacted), the effective
// settings it made ("settings", redacted) and a "warnings" array (empty
// when the bundle's requirements are all satisfied, or when there is no
// bundle yet to check against) listing anything catalog.RequirementsOf
// still finds unsatisfied: the put is never refused for these alone.
func (s *Server) putSettingsDoc(w http.ResponseWriter, r *http.Request, kind catalog.SettingsKind) error {
	var body map[string]json.RawMessage
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	if body == nil {
		return domain.Invalid("the settings document is a JSON object", domain.FieldDetail("body", "format.json", "want an object"))
	}
	app := r.PathValue("app")
	if raw, ok := body["name"]; ok {
		var named string
		if err := json.Unmarshal(raw, &named); err != nil || (named != "" && named != app) {
			return domain.Invalid("the app named in the body does not match the path",
				domain.FieldDetail("name", "mismatch", fmt.Sprintf("body names app %s; path names %q", raw, app)))
		}
	}
	version := 0
	if raw, ok := body["version"]; ok {
		if err := json.Unmarshal(raw, &version); err != nil {
			return domain.Invalid("version is the document version read", domain.FieldDetail("version", "format.int", err.Error()))
		}
	}
	doc, err := json.Marshal(body)
	if err != nil {
		return domain.Internal("encode settings document", err)
	}
	res, err := s.deps.PutAppSettings.Do(r.Context(), usecase.PutAppSettingsCmd{App: app, Kind: kind, Doc: doc, Version: version})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, SettingsPutView(res))
	return nil
}

// getAppSettingsDoc answers GET …/settings/{kind}: one document
// (defaults, environment or overrides), credentials redacted.
func (s *Server) getAppSettingsDoc(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.GetAppSettingsDoc == nil {
		return domain.New("unavailable.settings", "this node does not read settings documents")
	}
	kind, err := catalog.ParseSettingsKind(r.PathValue("kind"))
	if err != nil {
		return err
	}
	d, err := s.deps.GetAppSettingsDoc.Do(r.Context(), r.PathValue("app"), kind)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, d)
	return nil
}

// readMetrics answers GET /v1/admin/metrics: this node's instruments as the
// in-memory sink reads them now (metrics), and the metrics component's
// listing (names: every stored metric with its kind, unit and dimensions,
// the fleet's where the node reads the fleet's).
func (s *Server) readMetrics(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.Metrics == nil {
		return domain.New("unavailable.metrics", "this node keeps no metrics in memory")
	}
	ms, err := s.deps.Metrics.Metrics(r.Context())
	if err != nil {
		return domain.Internal("read metrics", err)
	}
	if ms == nil {
		ms = []telemetry.Metric{}
	}
	names := []telemetry.MetricInfo{}
	if s.deps.ListMetrics != nil {
		if names, err = s.deps.ListMetrics.Do(r.Context()); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Metrics []telemetry.Metric     `json:"metrics"`
		Names   []telemetry.MetricInfo `json:"names"`
	}{ms, names})
	return nil
}

// seriesParams are GET /v1/admin/metrics/series's own parameters; every
// other one is a dimension.
var seriesParams = map[string]bool{"name": true, "window": true, "step": true, "agg": true}

// readMetricSeries answers GET /v1/admin/metrics/series?name=&window=&step=&agg=&<dimension>=…:
// one metric's series (usecase.ReadMetricSeries).
func (s *Server) readMetricSeries(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.MetricSeries == nil {
		return domain.New("unavailable.metrics", "this node reads no metric series")
	}
	q := r.URL.Query()
	query := usecase.MetricSeriesQuery{Name: q.Get("name"), Window: q.Get("window"), Step: q.Get("step"), Agg: q.Get("agg"), Dims: map[string]string{}}
	for k, vs := range q {
		if seriesParams[k] {
			continue
		}
		if len(vs) != 1 {
			return domain.Invalid("a dimension is filtered by one value", domain.FieldDetail(k, "single", "one value per dimension"))
		}
		query.Dims[k] = vs[0]
	}
	res, err := s.deps.MetricSeries.Do(r.Context(), query)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// PriceSheetHeader names the sheet GET /v1/admin/price answered:
// PriceSheetLive or PriceSheetBuiltIn.
const (
	PriceSheetHeader  = "X-Arbor-Price-Sheet"
	PriceSheetLive    = "live"
	PriceSheetBuiltIn = "builtin"
)

// The live price sheet (model.md §17.2): PUT takes the sheet itself, YAML or
// JSON, as the body; GET returns the effective sheet (each absent cache rate
// written in at the input rate) with its version, or the built-in sheet
// when none was put, PriceSheetHeader saying which.
func (s *Server) putPriceSheet(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.PutPriceSheet == nil {
		return domain.New("unavailable.price_sheet", "this node has no live price sheet store")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return domain.Invalid("cannot read the sheet", domain.FieldDetail("body", "io", err.Error()))
	}
	res, err := s.deps.PutPriceSheet.Do(r.Context(), raw)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		Version   string    `json:"version"`
		UpdatedAt time.Time `json:"updated_at"`
	}{res.Version, res.UpdatedAt})
	return nil
}

func (s *Server) getPriceSheet(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.GetPriceSheet == nil {
		return domain.New("unavailable.price_sheet", "this node has no live price sheet store")
	}
	res, err := s.deps.GetPriceSheet.Do(r.Context())
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/yaml")
	w.Header().Set("X-Arbor-Price-Sheet-Version", res.Version)
	source := PriceSheetLive
	if res.BuiltIn {
		source = PriceSheetBuiltIn
	}
	w.Header().Set(PriceSheetHeader, source)
	w.Header().Set("Content-Length", strconv.Itoa(len(res.Sheet)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(res.Sheet)
	return nil
}

func (s *Server) getAppSettings(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	stored, err := s.deps.GetAppSettings.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, stored)
	return nil
}

type spanJSON struct {
	TraceID    string            `json:"trace_id"`
	SpanID     string            `json:"span_id"`
	ParentID   string            `json:"parent_id,omitempty"`
	Name       string            `json:"name"`
	Start      time.Time         `json:"start"`
	End        time.Time         `json:"end"`
	Status     string            `json:"status"`
	Attributes map[string]string `json:"attributes"`
}

type logJSON struct {
	TraceID    string            `json:"trace_id,omitempty"`
	SpanID     string            `json:"span_id,omitempty"`
	Time       time.Time         `json:"time"`
	Severity   string            `json:"severity"`
	Body       string            `json:"body"`
	Attributes map[string]string `json:"attributes"`
}

func attrsJSON(m map[attribute.Key]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[string(k)] = v
	}
	return out
}

func (s *Server) queryTraces(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	// The partition claim (docs/2026-10-04-design-access.md §6): a bound caller reads
	// the traces of a session in its partition, by session_id alone; a
	// trace or an agent id names no partition, so it is refused.
	if id := domain.IdentityFrom(r.Context()); id.Partition != "" {
		sid := r.URL.Query().Get("session_id")
		if sid == "" {
			return id.StandsIn("")
		}
		if _, err := s.deps.Callers.Session(r.Context(), sid); err != nil {
			return err
		}
	}
	if s.deps.Telemetry == nil {
		return domain.New("unavailable.telemetry", "the telemetry store is not enabled on this node")
	}
	q := r.URL.Query()
	traceID, sessionID, agentID := q.Get("trace_id"), q.Get("session_id"), q.Get("agent_id")
	if traceID == "" && sessionID == "" && agentID == "" {
		return domain.Invalid("a filter is required",
			domain.FieldDetail("trace_id", "required", "one of trace_id, session_id, or agent_id is required"))
	}
	if sessionID != "" && agentID != "" {
		return domain.Invalid("session_id and agent_id are mutually exclusive",
			domain.FieldDetail("agent_id", "conflict", "filter by session_id or agent_id, not both"))
	}
	query := telemetry.TraceQuery{TraceID: traceID, SessionID: sessionID, AgentID: agentID}
	found, err := s.deps.Telemetry.TraceSpans(r.Context(), query)
	if err != nil {
		return traceReadError(err)
	}
	spans := []spanJSON{}
	for _, sp := range found {
		spans = append(spans, spanJSON{TraceID: sp.TraceID, SpanID: sp.SpanID, ParentID: sp.ParentID, Name: sp.Name,
			Start: sp.Start, End: sp.End, Status: sp.Status, Attributes: attrsJSON(sp.Attributes)})
	}
	records, err := s.deps.Telemetry.TraceLogs(r.Context(), query)
	if err != nil {
		return traceReadError(err)
	}
	logs := []logJSON{}
	for _, l := range records {
		logs = append(logs, logJSON{TraceID: l.TraceID, SpanID: l.SpanID, Time: l.Time, Severity: l.Severity, Body: l.Body,
			Attributes: attrsJSON(l.Attributes)})
	}
	writeJSON(w, http.StatusOK, struct {
		Spans []spanJSON `json:"spans"`
		Logs  []logJSON  `json:"logs"`
	}{spans, logs})
	return nil
}

// traceReadError is a trace store's failure as the edge reports it: a
// domain error as it is (a shared store down is unavailable), anything
// else unavailable.telemetry.
func traceReadError(err error) error {
	if domain.As(err) != nil {
		return err
	}
	return domain.Unavailable("the trace store did not answer", err)
}

// postAnswer posts an answer's client_event to the agent in the path as
// the caller (a delegated identity is the person's, as for a message).
func (s *Server) postAnswer(w http.ResponseWriter, r *http.Request, c domain.Caller, payload map[string]any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return domain.Internal("encode the answer", err)
	}
	span := trace.SpanFromContext(r.Context())
	span.SetAttributes(telemetry.KeyMessageKind.String(string(domain.KindClientEvent)))
	res, err := s.deps.PostMessage.Do(r.Context(), c, usecase.PostMessageCmd{
		AgentID: r.PathValue("agent"), Kind: domain.KindClientEvent, Payload: raw, TraceContext: s.traceContext(r),
	})
	if err != nil {
		return err
	}
	span.SetAttributes(telemetry.KeyMessageSeq.Int64(res.Seq))
	writeJSON(w, http.StatusAccepted, struct {
		MessageID string `json:"message_id"`
		Seq       int64  `json:"seq"`
	}{res.MessageID, res.Seq})
	return nil
}
