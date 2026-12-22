package domain

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// The supervisor (model.md §7.8): a root in the forest that sleeps until an
// agent of its session parks, crashes a turn or overspends, then inspects
// it, records a diagnosis and, in heal mode, acts within its platform tools
// (supervisor.*). It heals by replacement, never resurrection: there is no
// unpark. The bundle marks the definition with the supervisor host module
// (`modules.supervisor = {}`, the SDK's supervisor() emits it); settings choose the
// mode, pinned into the session like every other policy.

// ModuleSupervisor marks an agent definition as its session's supervisor. The
// config is an empty object today.
const ModuleSupervisor = "supervisor"

// WiretapSourceForest is the wiretap source that taps every other root of
// the session (with descendants: the whole forest but the subscriber).
const WiretapSourceForest = "*"

// TapEvent is the direction of a wiretap message that carries a published
// fact (an event row: WiretapConfig.Events), not an outbox entry or a
// message the source received.
const TapEvent TapDirection = "event"

// IsSupervisor reports whether a is its session's supervisor: a root whose row
// carries the supervisor module. A child never is, whatever its modules say.
func (a Agent) IsSupervisor() bool {
	if a.ParentID != "" {
		return false
	}
	_, ok := a.Modules[ModuleSupervisor]
	return ok
}

// SupervisorMode is what a supervisor may do.
type SupervisorMode string

const (
	// SupervisorObserve diagnoses only: inspect, note, diagnosis.
	SupervisorObserve SupervisorMode = "observe"
	// SupervisorHeal may also steer, terminate a parked agent, and reply for
	// a parked root.
	SupervisorHeal SupervisorMode = "heal"
)

// SupervisorConfig is the settings' supervisor policy (`supervisor: {mode}`), pinned
// into a session's params at creation (SessionParams.Supervisor).
type SupervisorConfig struct {
	Mode SupervisorMode `json:"mode,omitempty" arbor:""` // "" = observe
}

// ModeOrDefault is the mode, observe when unset.
func (c SupervisorConfig) ModeOrDefault() SupervisorMode {
	if c.Mode == "" {
		return SupervisorObserve
	}
	return c.Mode
}

// Validate checks the mode is one of observe and heal.
func (c SupervisorConfig) Validate() error {
	switch c.Mode {
	case "", SupervisorObserve, SupervisorHeal:
		return nil
	}
	return Invalid("invalid supervisor settings", FieldDetail("supervisor.mode", "enum", fmt.Sprintf("unknown supervisor mode %q; want observe or heal", c.Mode)))
}

// SupervisorOf is the supervisor policy the session pinned at creation: observe
// when it pinned none (or its params are free-form).
func SupervisorOf(s Session) SupervisorConfig {
	var p struct {
		Supervisor *SupervisorConfig `json:"supervisor"`
	}
	if json.Unmarshal(s.Params, &p) != nil || p.Supervisor == nil {
		return SupervisorConfig{Mode: SupervisorObserve}
	}
	return SupervisorConfig{Mode: p.Supervisor.ModeOrDefault()}
}

// Supervisor ledger events: namespaced (ValidEventKind) like an extension's, so
// they ride ValidateEvent's rules and the memory read model shows them.
const (
	// LedgerEventSupervisorDiagnosis is the supervisor's diagnosis of one agent
	// (SupervisorDiagnosisPayload). The node that commits it also writes a
	// `supervisor` node activity event (the operator's ping).
	LedgerEventSupervisorDiagnosis = "supervisor.diagnosis"
	// LedgerEventSupervisorAction records what the supervisor did in heal mode
	// (SupervisorActionPayload): steer, terminate, reply.
	LedgerEventSupervisorAction = "supervisor.action"
)

// SupervisorDiagnosisPayload is a supervisor.diagnosis event.
type SupervisorDiagnosisPayload struct {
	AgentID string `json:"agent_id,omitempty"` // the agent diagnosed; "" for the session as a whole
	Summary string `json:"summary"`
	Cause   string `json:"cause"`
	Action  string `json:"action"` // what was done or is recommended, in words
	By      string `json:"by"`     // the supervisor's agent id
}

// Supervisor actions (SupervisorActionPayload.Action).
const (
	SupervisorActionSteer     = "steer"
	SupervisorActionTerminate = "terminate"
	SupervisorActionReply     = "reply"
)

// SupervisorActionPayload is a supervisor.action event.
type SupervisorActionPayload struct {
	Action  string `json:"action"`
	AgentID string `json:"agent_id"`
	Text    string `json:"text,omitempty"`   // steer, reply
	Reason  string `json:"reason,omitempty"` // terminate
	By      string `json:"by"`
}

// SupervisorCauses are the causes a diagnosis names (the SDK's instructions
// list the same); anything else is "unknown".
func SupervisorCauses() []string {
	return []string{"bundle_bug", "tool_failure", "provider", "budget", "user_input", "unknown"}
}

// SupervisorNotePrefix is the app-note key prefix the supervisor writes under
// (`supervisor:<cause>:<n>`): an agent that IsSupervisor and declares any
// app-scoped note key may write it without declaring each key.
const SupervisorNotePrefix = "supervisor:"

// SupervisorNoteScope is the memory module's scope the supervisor's notes live at
// (every session of the app reads them); SupervisorNoteModule the module.
const (
	SupervisorNoteScope  = "app/all"
	SupervisorNoteModule = "memory"
)

// SupervisorsWithoutNotes is the supervisor definitions of m (ModuleSupervisor) when the
// bundle's memory declaration (uses.memory.scopes) does not list
// SupervisorNoteScope, sorted: their supervisor.note would fail on first use. A
// declaration that does not parse is the module's to refuse at publish,
// and counts as not listing it.
func (m Manifest) SupervisorsWithoutNotes() []string {
	var supervisors []string
	for name, def := range m.Agents {
		if _, ok := def.Modules[ModuleSupervisor]; ok && !def.IsActor() {
			supervisors = append(supervisors, name)
		}
	}
	if len(supervisors) == 0 {
		return nil
	}
	var decl struct {
		Scopes []string `json:"scopes"`
	}
	if raw, ok := m.Uses[SupervisorNoteModule]; ok && json.Unmarshal(raw, &decl) == nil {
		for _, s := range decl.Scopes {
			if strings.TrimSpace(s) == SupervisorNoteScope {
				return nil
			}
		}
	}
	sort.Strings(supervisors)
	return supervisors
}

// IsSupervisorNoteKey says whether key is under SupervisorNotePrefix.
func IsSupervisorNoteKey(key string) bool {
	return strings.HasPrefix(key, SupervisorNotePrefix) && len(key) > len(SupervisorNotePrefix)
}

// NodeEventSupervisor is the node activity event a supervisor's diagnosis or
// action writes: {session.id, agent.id (the supervisor), target, action, cause}.
const NodeEventSupervisor = "supervisor"

// Node activity fields of a supervisor event.
const (
	NodeFieldTarget = "target" // the agent diagnosed or acted on
	NodeFieldAction = "action" // diagnosis | steer | terminate | reply
	NodeFieldCause  = "cause"  // the diagnosis's cause
)

// NotOutboxWritable is the refusal of an outbox row for a stream the
// committer may not write (CheckSends: its own, or a root's of its session
// for the holder of AddressSession, the supervisor).
func NotOutboxWritable(from, to string) error {
	return Conflict(CodeNotAddressable, fmt.Sprintf("agent %s may not write the outbox of %s: only its own, or a root's for the session's supervisor", from, to)).WithRetryable(false)
}
