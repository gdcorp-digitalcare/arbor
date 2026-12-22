package domain

import (
	"encoding/json"
	"fmt"
	"slices"
)

// Principals (docs/2026-11-10-design-connections.md §1, docs/configuration-model.md §7
// "Principals"): every actor acts for the app or for exactly one
// participant of its session. It is a fact of the actor's row, set when the
// row is made and never changed, never inferred from who spoke: a root's
// from its definition's declaration (AgentDef.Principal) and the arrival
// that created it (RootPrincipal), a child's from its parent's unless the
// spawn says otherwise (SpawnPrincipal). A participant's credential is
// injected only into a call made by an actor whose principal is that
// participant, and a bound actor's outbox is addressed to its principal by
// default (Audience).
//
// It is named ActorPrincipal because Principal is a grant's (who a grant
// applies to). The row keeps the participant's id, never the subject: the
// id is control data, as a speaker's is, and the subject is the session's
// participant row's (Session.PrincipalSubject reads it).

// ActorPrincipalKind is what an actor acts for: the app, or a participant.
type ActorPrincipalKind string

const (
	PrincipalApp         ActorPrincipalKind = "app"
	PrincipalParticipant ActorPrincipalKind = "participant"
)

// ActorPrincipal is who an actor acts for (Agent.Principal). The zero value
// is the app's, as AppPrincipal is.
type ActorPrincipal struct {
	Kind ActorPrincipalKind `json:"kind"`
	// Participant is the participant's id (Participant.ID) when Kind is
	// participant; "" otherwise.
	Participant string `json:"participant,omitempty"`
}

// AppPrincipal is the app's own principal: no participant's credentials.
func AppPrincipal() ActorPrincipal { return ActorPrincipal{Kind: PrincipalApp} }

// ParticipantPrincipal binds an actor to the participant id.
func ParticipantPrincipal(id string) ActorPrincipal {
	return ActorPrincipal{Kind: PrincipalParticipant, Participant: id}
}

// Bound says the actor acts for a participant.
func (p ActorPrincipal) Bound() bool { return p.Kind == PrincipalParticipant && p.Participant != "" }

// Normal is p with the app's kind spelled out for the zero value.
func (p ActorPrincipal) Normal() ActorPrincipal {
	if p.Bound() {
		return p
	}
	return AppPrincipal()
}

// Audience is the default audience of what the actor says to the outside
// (an emit or a reply that names none): its principal alone when it is
// bound, everyone otherwise.
func (p ActorPrincipal) Audience() EntryFor {
	if p.Bound() {
		return ForParticipant(p.Participant)
	}
	return ForAll
}

// PrincipalSubject is the subject of the participant p names in s ("" for
// the app, or a participant s does not hold): what a call record's
// acted_for carries.
func (s Session) PrincipalSubject(p ActorPrincipal) string {
	if !p.Bound() {
		return ""
	}
	for _, x := range s.Participants {
		if x.ID == p.Participant {
			return x.Subject
		}
	}
	return ""
}

// The declaration a definition makes (AgentDef.Principal).
const (
	// PrincipalDeclApp is the default: the actor acts for the app.
	PrincipalDeclApp = "app"
	// PrincipalOpener is the participant whose arrival created the actor:
	// the session's creator for a singleton root, the person whose instance
	// it is for a root in participant mode.
	PrincipalOpener = "opener"
)

// PrincipalDecl is the definition's declaration with the default spelled
// out.
func (d AgentDef) PrincipalDecl() string {
	if d.Principal == "" {
		return PrincipalDeclApp
	}
	return d.Principal
}

// RootPrincipal is the principal a root row of def is made with: for an
// opener root, the instance's participant (key) in participant mode, else
// the session's creator (creator; nil when no participant created it: a
// schedule's or a service's open, which leaves the app); the app for every
// other declaration.
func RootPrincipal(def AgentDef, key string, creator *Participant) ActorPrincipal {
	if def.PrincipalDecl() != PrincipalOpener {
		return AppPrincipal()
	}
	switch def.InstanceMode() {
	case InstanceParticipant:
		if key != "" {
			return ParticipantPrincipal(key)
		}
	case InstanceSingleton:
		if creator != nil && creator.ID != "" {
			return ParticipantPrincipal(creator.ID)
		}
	}
	return AppPrincipal()
}

// SpawnFor values a spawn's for may take besides a participant id.
const SpawnForApp = "app"

// SpawnPrincipal is a child's principal: its parent's when for is "", the
// app's for "app", else the present participant of the session for names
// (req.invalid.params, field for, when it names none).
func SpawnPrincipal(parent ActorPrincipal, forArg string, participants []Participant) (ActorPrincipal, error) {
	switch forArg {
	case "":
		return parent.Normal(), nil
	case SpawnForApp:
		return AppPrincipal(), nil
	}
	if slices.ContainsFunc(participants, func(p Participant) bool { return p.ID == forArg && p.Present() }) {
		return ParticipantPrincipal(forArg), nil
	}
	return ActorPrincipal{}, Invalid(fmt.Sprintf("spawn: for %q names no present participant of the session; it is 'app' or a present participant's id", forArg),
		FieldDetail("for", "not_present", "a spawn's for is 'app' or the id of a present participant of the session"))
}

// principalDetails validates the definitions' principal declarations: one
// of app or opener; opener on a root only (a spawn decides a child's), and
// on a root one person's arrival makes, a singleton or a participant-mode
// root: a row shared by a role, a label or a key acts for no one person.
func principalDetails(m Manifest, names []string) []Detail {
	var details []Detail
	for _, n := range names {
		def := m.Agents[n]
		if def.Principal == "" {
			continue
		}
		field := "agents." + n + ".principal"
		switch def.Principal {
		case PrincipalDeclApp:
			continue
		case PrincipalOpener:
		default:
			details = append(details, FieldDetail(field, "enum", `principal must be "app" or "opener"`))
			continue
		}
		if !contains(m.Roots, n) {
			details = append(details, FieldDetail(field, "not_root", fmt.Sprintf("agent %q is not a root: a child acts for its parent's principal unless its spawn's for says otherwise", n)))
			continue
		}
		if mode := def.InstanceMode(); mode != InstanceSingleton && mode != InstanceParticipant {
			details = append(details, FieldDetail(field, "shared_instance", fmt.Sprintf("agent %q is instanced by %s, a row shared by everyone it admits; only a singleton or a participant-mode root acts for its opener", n, mode)))
		}
	}
	return details
}

// ForEveryone is an outbox send's explicit audience of every participant
// (an emit's or a reply's for: 'everyone'), which a bound actor needs to
// speak to the room. A behavior stages it; the runtime commits it as ForAll
// (ActorPrincipal.OutboxAudience), so no store keeps it.
const ForEveryone EntryFor = "@everyone"

// OutboxAudience is the audience send s of an actor acting for p is
// committed with: on its own outbox (ToOutside), an entry that names no
// audience is for p's participant when p is bound (Audience), ForEveryone
// is ForAll, and a named audience stands. A hold's signals (call_waiting,
// call_settled, addressed by the hold's own to) and the session's outcome
// keep theirs. Any other send's audience is its own.
func (p ActorPrincipal) OutboxAudience(s Send) EntryFor {
	if s.For == ForEveryone {
		return ForAll
	}
	if s.For != ForAll || s.To != ToOutside {
		return s.For
	}
	switch s.Type {
	case OutboxCallWaiting, OutboxCallSettled, KindOutcome:
		return ForAll
	}
	return p.Audience()
}

// HearsLive says the caller hears a's live text (its streamed tokens and
// tool progress): everyone a's stream admits for an app-principal actor,
// its principal alone (and the privileged) for a bound one, as its
// replies are.
func (c Caller) HearsLive(a Agent) bool { return c.Admits(a.Principal.Audience()) }

// ActedForOf is the subjects a step's calls acted for, read from its
// entries (TurnStep.Entries): a tool result's item (ItemMeta.ActedFor), a
// recorded call's or a host call's entry (acted_for), each once, in order;
// nil when none did.
func ActedForOf(entries json.RawMessage) []string {
	var rows []struct {
		ActedFor string `json:"acted_for"`
		Arbor    *struct {
			ActedFor string `json:"acted_for"`
		} `json:"arbor"`
	}
	if json.Unmarshal(entries, &rows) != nil {
		return nil
	}
	var out []string
	for _, r := range rows {
		s := r.ActedFor
		if s == "" && r.Arbor != nil {
			s = r.Arbor.ActedFor
		}
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
