package domain

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Participant is a human (or system) in a session's conversation, holding
// one role the app declares (docs/model.md §4 "Participants"). ID is short
// and unique in the session ("p1", "p2" …) and never reused, even after a
// leave. Subject is the identity's subject ("session:<id>" for the
// anonymous creator); Name is a display name. Subject and Name are payload:
// never a label or a facet. ID and Role are control data.
//
// Scopes is the scopes the identity carried when it joined, refreshed when
// the same subject posts with a different set (docs/model.md §4.1 "The
// identity a turn runs as"): what a turn the participant woke runs with,
// and nothing else reads it (not the read filter, not the wire's
// participant, not a ledger event). Sorted and without repeats
// (NormalizeScopes); nil for none, or for an identity not yet seen
// signing in (an invitee).
type Participant struct {
	ID       string     `json:"id"`
	Role     string     `json:"role"`
	Subject  string     `json:"subject"`
	Audience Audience   `json:"audience"`
	Scopes   []string   `json:"scopes,omitempty"`
	Name     string     `json:"name,omitempty"`
	JoinedAt time.Time  `json:"joined_at"`
	LeftAt   *time.Time `json:"left_at,omitempty"`
}

// NormalizeScopes is the form a participant row keeps its scopes in:
// sorted, without repeats or empty entries, nil for none.
func NormalizeScopes(in []string) []string {
	var out []string
	for _, s := range in {
		if s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// SameScopes reports whether the participant holds exactly scopes, as sets.
func (p Participant) SameScopes(scopes []string) bool {
	return slices.Equal(NormalizeScopes(p.Scopes), NormalizeScopes(scopes))
}

// Present reports whether the participant has not left.
func (p Participant) Present() bool { return p.LeftAt == nil }

// ParticipantJoin is how a role is entered: by the caller themselves, or
// by a session.grant holder naming the subject.
type ParticipantJoin string

const (
	ParticipantJoinSelf   ParticipantJoin = "self"
	ParticipantJoinInvite ParticipantJoin = "invite"
)

// ParticipantRole is one role the app declares (manifest "session.roles"):
// how many may hold it at once (present participants), whether it is the
// principal role (exactly one per manifest: the one turns derive identity
// from), and how it is joined.
type ParticipantRole struct {
	Max       int             `json:"max"`
	Principal bool            `json:"principal,omitempty"`
	Join      ParticipantJoin `json:"join,omitempty"` // "" = self
	// May is the module actions the role is granted
	// (docs/2026-10-04-design-resource.md §2): "<module>.<verb>", or "<module>.*" for
	// every action of a module (ValidModuleGrant). An action no role is
	// granted is open only to operators and the service audience.
	May []string `json:"may,omitempty"`
}

// JoinMode is the role's join mode, self when unset.
func (r ParticipantRole) JoinMode() ParticipantJoin {
	if r.Join == "" {
		return ParticipantJoinSelf
	}
	return r.Join
}

// ImplicitParticipantRole is the one role of an app that declares none:
// max 1, principal, self-joined — today's single-creator model exactly.
const ImplicitParticipantRole = "user"

// ManifestAgent is a manifest's agent definition (manifest "agents").
type ManifestAgent = AgentDef

// Speaker names who spoke: the participant and its role. The platform's
// field on a message (Message.Speaker), an outbox row (OutboxEvent.Speaker)
// and a send (Send.Speaker): set by PostMessage from the caller's present
// participant and by the runtime from the turn's speaker on every send,
// never by a client or a sender's code. A user message's payload keeps a
// copy written from the same value (its "speaker"), which a behavior reads
// and which decides nothing; carried into the item as ItemMeta.Speaker.
type Speaker struct {
	Participant string `json:"participant"`
	Role        string `json:"role"`
}

// CloneSpeaker copies a speaker (nil stays nil).
func CloneSpeaker(s *Speaker) *Speaker {
	if s == nil {
		return nil
	}
	c := *s
	return &c
}

// Participant ledger events and the client_event subtypes of the same
// names, delivered to every root that admits the role.
const (
	LedgerEventParticipantJoined     = "participant_joined"
	LedgerEventParticipantLeft       = "participant_left"
	LedgerEventParticipantIdentified = "participant_identified"
)

// ParticipantEventPayload is the payload of the participant ledger events
// and client events. Subject and Name are payload data (encrypted with it).
type ParticipantEventPayload struct {
	Type        string   `json:"type,omitempty"` // the client_event subtype; empty on the ledger event
	Participant string   `json:"participant"`
	Role        string   `json:"role"`
	Subject     string   `json:"subject,omitempty"`
	Audience    Audience `json:"audience,omitempty"`
	Name        string   `json:"name,omitempty"`
}

// Participant error codes.
const (
	CodeParticipantsFull   = "conflict.participants_full"
	CodeParticipantPresent = "conflict.participant_present"
	CodeSessionPrincipal   = "conflict.session_principal"
)

// roleIDRE is the shape of a role name: an id like a label (lower-case,
// at most 32 bytes).
var roleIDRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// ValidRoleName reports whether s is a well-formed role name.
func ValidRoleName(s string) bool { return roleIDRE.MatchString(s) }

// ParticipantRoles is the roles the session declaration declares
// (Manifest.Session.Roles); the implicit one ("user": max 1, principal,
// self) when it declares none. An actor's participants (its gate) name
// these roles and declare none of their own (participantDetails).
func (m Manifest) ParticipantRoles() map[string]ParticipantRole {
	if len(m.Session.Roles) == 0 {
		return map[string]ParticipantRole{ImplicitParticipantRole: {Max: 1, Principal: true, Join: ParticipantJoinSelf}}
	}
	return maps.Clone(m.Session.Roles)
}

// PrincipalRole is the principal role's name ("user" for an app that
// declares no participants). With an invalid declaration (none or several
// principals) it is the first principal by name, or "".
func (m Manifest) PrincipalRole() string {
	roles := m.ParticipantRoles()
	for _, name := range sortedRoleNames(roles) {
		if roles[name].Principal {
			return name
		}
	}
	return ""
}

// AdmittedRoles is the roles the named root admits: its declared
// participants, else [the principal role].
func (m Manifest) AdmittedRoles(agent string) []string {
	if def, ok := m.Agents[agent]; ok && len(def.Participants) > 0 {
		return append([]string(nil), def.Participants...)
	}
	if p := m.PrincipalRole(); p != "" {
		return []string{p}
	}
	return nil
}

// RootsAdmitting is the roots (by name, manifest order) that admit role.
func (m Manifest) RootsAdmitting(role string) []string {
	var out []string
	for _, r := range m.Roots {
		if contains(m.AdmittedRoles(r), role) {
			out = append(out, r)
		}
	}
	return out
}

func sortedRoleNames(roles map[string]ParticipantRole) []string {
	names := make([]string, 0, len(roles))
	for k := range roles {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// participantDetails validates the session declaration's roles and the
// agents' participants lists (their gates): role names are ids, Max ≥ 1,
// join is known, exactly one principal (when any role is declared), and
// every agent's roles are declared.
func participantDetails(m Manifest) []Detail {
	var details []Detail
	names := sortedRoleNames(m.Session.Roles)
	principals := 0
	for _, name := range names {
		r := m.Session.Roles[name]
		field := "session.roles." + name
		if !ValidRoleName(name) {
			details = append(details, FieldDetail(field, "format.role", "a role is lower-case letters, digits and _, starting with a letter, at most 32 bytes"))
		}
		if r.Max < 1 {
			details = append(details, FieldDetail(field+".max", "range", "max must be 1 or more"))
		}
		switch r.Join {
		case "", ParticipantJoinSelf, ParticipantJoinInvite:
		default:
			details = append(details, FieldDetail(field+".join", "enum", `join must be "self" or "invite"`))
		}
		if r.Principal {
			principals++
		}
	}
	if len(names) > 0 && principals != 1 {
		details = append(details, FieldDetail("session.roles", "principal", fmt.Sprintf("exactly one role must be principal; %d are", principals)))
	}
	roles := m.ParticipantRoles()
	agents := make([]string, 0, len(m.Agents))
	for n := range m.Agents {
		agents = append(agents, n)
	}
	sort.Strings(agents)
	for _, n := range agents {
		for i, role := range m.Agents[n].Participants {
			if _, ok := roles[role]; !ok {
				details = append(details, FieldDetail(fmt.Sprintf("agents.%s.participants[%d]", n, i), "unknown_role", fmt.Sprintf("role %q is not declared in session.roles", role)))
			}
		}
	}
	return details
}

// ParticipantsOf is the session's present participants, in id order.
func ParticipantsOf(s Session) []Participant {
	var out []Participant
	for _, p := range s.Participants {
		if p.Present() {
			out = append(out, p)
		}
	}
	return out
}

// PresentParticipant is the session's present participant whose subject is
// subject; ok is false when there is none.
func PresentParticipant(s Session, subject string) (Participant, bool) {
	for _, p := range s.Participants {
		if p.Present() && p.Subject == subject {
			return p, true
		}
	}
	return Participant{}, false
}

// FindParticipant is the session's participant with the id, present or not.
func FindParticipant(s Session, id string) (Participant, bool) {
	for _, p := range s.Participants {
		if p.ID == id {
			return p, true
		}
	}
	return Participant{}, false
}

// NextParticipantID is the id the next participant to join gets: one past
// the highest ever assigned ("p1" for none). Ids are never reused: a left
// participant keeps its row.
func NextParticipantID(existing []Participant) string {
	max := 0
	for _, p := range existing {
		if n, ok := participantNumber(p.ID); ok && n > max {
			max = n
		}
	}
	return "p" + strconv.Itoa(max+1)
}

func participantNumber(id string) (int, bool) {
	if !strings.HasPrefix(id, "p") {
		return 0, false
	}
	n, err := strconv.Atoi(id[1:])
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

// PresentInRole counts the present participants holding role.
func PresentInRole(existing []Participant, role string) int {
	n := 0
	for _, p := range existing {
		if p.Present() && p.Role == role {
			n++
		}
	}
	return n
}

// CallerMay is what a caller holds on the session: post and tail scoped to
// its entry root (the question a composer must answer before showing one,
// model.md §4), and grant anywhere in the session (what lets them invite).
type CallerMay struct {
	Post  bool `json:"post"`
	Tail  bool `json:"tail"`
	Grant bool `json:"grant"`
}

// JoinOption is a role the caller could still take, and how: self when they
// can take it themselves, invite when only a grant holder inviting them (or
// anyone) can.
type JoinOption struct {
	Role string          `json:"role"`
	How  ParticipantJoin `json:"how"`
}

// CallerView is the caller's own view of a session (model.md §4
// "Participants"): the participant they are, if any; the fine-grained
// actions they hold; and, when they are not yet a participant, every role
// still open to them and how they could take it.
type CallerView struct {
	Participant *Participant
	May         CallerMay
	Join        []JoinOption
	// Instances is, per instanced root (model.md §4 "Route modes"), the
	// key of the instance the caller reaches by the root's name; a root
	// whose key does not resolve for the caller (no participant, an unset
	// label) is absent.
	Instances map[string]string
}

// RoleAdmits is who may self-join which role in a session, by audience or
// attribute: what its params pinned from the configuration's role map
// (AppSettings.RoleAdmits; every session pins it; the v1 manifest's
// audiences are not read). None pinned: nobody self-joins.
func RoleAdmits(s Session, _ Manifest) map[string][]Admit {
	var p SessionParams
	if len(s.Params) > 0 && json.Unmarshal(s.Params, &p) == nil && p.Roles != nil {
		return p.Roles
	}
	return map[string][]Admit{}
}

// SessionRole is a role as a session sees it: the manifest's spec (how
// many may hold it at once, whether it is the principal role, how it is
// joined) joined with the admission entries pinned at creation
// (RoleAdmits): the audiences and attribute values that may self-join it;
// Admits is empty when the role admits nobody.
type SessionRole struct {
	Max       int             `json:"max"`
	Principal bool            `json:"principal,omitempty"`
	Join      ParticipantJoin `json:"join"`
	Admits    []Admit         `json:"admits"`
}

// SessionRoles is every role the session's manifest declares (or the
// implicit "user" role, ParticipantRoles), each joined with what
// RoleAdmits admits to it: what a caller minting an identity for a role
// (the operator inviting a tile, model.md §4 "Participants") needs to pick
// an admitted audience, or the attribute to give the invitee, without
// being shown the app's whole audience list.
func SessionRoles(s Session, m Manifest) map[string]SessionRole {
	admitted := RoleAdmits(s, m)
	roles := m.ParticipantRoles()
	out := make(map[string]SessionRole, len(roles))
	for name, r := range roles {
		as := admitted[name]
		if as == nil {
			as = []Admit{}
		}
		out[name] = SessionRole{Max: r.Max, Principal: r.Principal, Join: r.JoinMode(), Admits: as}
	}
	return out
}

// PlanJoin is the store's join rule, shared by every implementation: the
// subject must not already be present (conflict.participant_present), the
// role must have room among present participants given max
// (conflict.participants_full); the result is p with the next id. max ≤ 0
// means no limit is known to the store (the use case checked the role).
func PlanJoin(existing []Participant, p Participant, max int) (Participant, error) {
	for _, e := range existing {
		if e.Present() && e.Subject == p.Subject {
			return Participant{}, Conflict(CodeParticipantPresent, "that identity is already a participant of the session ("+e.ID+")").WithRetryable(false)
		}
	}
	if max > 0 && PresentInRole(existing, p.Role) >= max {
		return Participant{}, Conflict(CodeParticipantsFull, fmt.Sprintf("role %q is full (%d present)", p.Role, max)).WithRetryable(false)
	}
	p.ID = NextParticipantID(existing)
	p.LeftAt = nil
	p.Scopes = NormalizeScopes(p.Scopes)
	return p, nil
}

// PlanIdentify is the store's identify rule (the anonymous creator signing
// in, model.md §4; the same subject's scopes refreshed, §4.1): the
// participant must exist and be present (not_found.participant). For the
// subject the participant already has, the audience stays and the scopes
// become scopes: changed (one write, no event) when they differ from the
// row's, else a no-op. Otherwise a participant already identified as
// someone else (not anonymous) is conflict.session_principal, another
// present participant holding the subject is conflict.participant_present,
// and the subject, audience and scopes become the new ones: changed and
// identified (the participant_identified event). Id and role never change.
func PlanIdentify(existing []Participant, participantID, subject string, audience Audience, scopes []string) (out []Participant, p Participant, changed, identified bool, err error) {
	idx := -1
	for i, e := range existing {
		if e.ID == participantID {
			idx = i
		}
	}
	if idx < 0 || !existing[idx].Present() {
		return nil, Participant{}, false, false, NotFound("participant", participantID)
	}
	cur := existing[idx]
	scopes = NormalizeScopes(scopes)
	if cur.Subject == subject {
		if cur.SameScopes(scopes) {
			return existing, cur, false, false, nil
		}
		out = CloneParticipants(existing)
		cur.Scopes = scopes
		out[idx] = cur
		return out, cur, true, false, nil
	}
	if cur.Audience != AudienceAnonymous {
		return nil, Participant{}, false, false, Conflict(CodeSessionPrincipal, "participant "+cur.ID+" is already identified as another subject").WithRetryable(false)
	}
	for _, e := range existing {
		if e.Present() && e.Subject == subject {
			return nil, Participant{}, false, false, Conflict(CodeParticipantPresent, "that identity is already another participant of the session ("+e.ID+")").WithRetryable(false)
		}
	}
	out = CloneParticipants(existing)
	cur.Subject = subject
	cur.Audience = audience
	cur.Scopes = scopes
	out[idx] = cur
	return out, cur, true, true, nil
}

// PlanLeave is the store's leave rule: the participant must exist
// (not_found.participant); one that already left is returned unchanged
// (changed=false: no second event); otherwise it leaves at now.
func PlanLeave(existing []Participant, participantID string, now time.Time) (out []Participant, p Participant, changed bool, err error) {
	for i, e := range existing {
		if e.ID != participantID {
			continue
		}
		if !e.Present() {
			return existing, e, false, nil
		}
		out = append([]Participant(nil), existing...)
		t := now
		e.LeftAt = &t
		out[i] = e
		return out, e, true, nil
	}
	return nil, Participant{}, false, NotFound("participant", participantID)
}

// ParticipantEvent is the payload of the ledger event recording a
// participant change.
func ParticipantEvent(p Participant) ParticipantEventPayload {
	return ParticipantEventPayload{Participant: p.ID, Role: p.Role, Subject: p.Subject, Audience: p.Audience, Name: p.Name}
}

// ParticipantLedgerEvent is the ledger event of kind for p, as a store
// writes it (session-wide: no agent).
func ParticipantLedgerEvent(kind string, p Participant) LedgerEvent {
	raw, _ := json.Marshal(ParticipantEvent(p))
	return LedgerEvent{Kind: kind, Payload: raw}
}

// CloneParticipants deep-copies a participant list.
func CloneParticipants(in []Participant) []Participant {
	if in == nil {
		return nil
	}
	out := make([]Participant, len(in))
	for i, p := range in {
		if p.LeftAt != nil {
			t := *p.LeftAt
			p.LeftAt = &t
		}
		p.Scopes = slices.Clone(p.Scopes)
		out[i] = p
	}
	return out
}

// Poster is who a client-posted message is from, as the platform stamps it
// (model.md §4 "The speaker is the authenticated identity"): Speaker is the
// present participant of the identity judged (nil for a caller who is no
// participant), By that identity's subject, and PostedBy the subject of the
// caller who actually posted when it delegated for the participant
// (Identity.Actor), or
// "". Every client-posted kind is stamped from it — a user message and a
// client event (speaker, posted_by), and an answer to a held call (by,
// posted_by: CallAnswer) — and a client never names any of it.
type Poster struct {
	Speaker  *Speaker
	By       string
	PostedBy string
}

// ResolveParticipant finds the present participant a reference names: its
// id, or its display name, compared trimmed and case-insensitively (a
// client tool's per-call addressee, ClientToolTo.Arg). A reference that
// names nobody, or more than one participant, is an error whose text lists
// the valid names: the model reads it as the call's error and can ask again.
func ResolveParticipant(s Session, ref string) (Participant, error) {
	ref = strings.TrimSpace(ref)
	present := ParticipantsOf(s)
	var found []Participant
	if ref != "" {
		for _, p := range present {
			if strings.EqualFold(p.ID, ref) {
				return p, nil
			}
		}
		for _, p := range present {
			if p.Name != "" && strings.EqualFold(strings.TrimSpace(p.Name), ref) {
				found = append(found, p)
			}
		}
	}
	if len(found) == 1 {
		return found[0], nil
	}
	names := make([]string, 0, len(present))
	for _, p := range present {
		if p.Name != "" {
			names = append(names, fmt.Sprintf("%s (%s, %s)", p.Name, p.ID, p.Role))
		} else {
			names = append(names, fmt.Sprintf("%s (%s)", p.ID, p.Role))
		}
	}
	valid := "nobody is present"
	if len(names) > 0 {
		valid = "name one of: " + strings.Join(names, "; ")
	}
	switch {
	case ref == "":
		return Participant{}, Invalid("no participant named; " + valid)
	case len(found) > 1:
		return Participant{}, Invalid(fmt.Sprintf("%q names more than one participant; use the id: %s", ref, valid))
	}
	return Participant{}, Invalid(fmt.Sprintf("%q names no participant present; %s", ref, valid))
}
