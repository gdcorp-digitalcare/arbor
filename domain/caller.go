package domain

import (
	"fmt"
	"slices"
)

// The caller (docs/2026-10-04-design-access.md §2 "One caller"): who a request is
// from, resolved once at the edge against the scope it touches (an app, a
// partition, a session), and asked every permission question. The edge's
// route table decides coarse access by it; the use cases ask it the fine
// questions. Resolving one needs the store (usecase.Callers); everything
// here is pure.

// CallerKind is what a caller is to the scope it was resolved against.
type CallerKind string

const (
	// CallerOperator reads any session (it holds sessions:read_all, which
	// the authorizer grants the deployment's operator audiences). Never
	// anonymous.
	CallerOperator CallerKind = "operator"
	// CallerService is the platform's machinery and an application's backend: the
	// reserved service audience. Never anonymous. Of the two only the
	// machinery acting in process (Identity.Internal) reaches an internal
	// actor (ReachesInternal).
	CallerService CallerKind = "service"
	// CallerParticipant is a present participant of the scope's session
	// (or, at a partition, of the newest session of it where they are
	// present).
	CallerParticipant CallerKind = "participant"
	// CallerOutsider is anyone else: what they may do on a session is what
	// its grants give them (a creator's subject grant, an audience grant).
	CallerOutsider CallerKind = "outsider"
)

// ActionLedgerRead is the grant that opens the journal to a role
// (docs/2026-10-04-design-access.md §4 "Decided" 1): the ledger and its follow, the
// agents' logs and exchanges, an actor's state, the read models whole. It
// is written in the same vocabulary as a module's actions (a role's may:
// ['ledger.read']) and no role holds it by default; operators and services
// read the journal without it.
const ActionLedgerRead Action = "ledger.read"

// ActionUpload is the grant that lets a role put a blob in the session
// (POST /v1/apps/{app}/sessions/{id}/artifacts): its own grant, not carried by
// session.post. Like ledger.read it is a role's may (['session.upload']);
// operators and services upload without it.
const ActionUpload Action = "session.upload"

// KernelGrantNamespace is the namespace of the grants the kernel itself
// honours (ActionLedgerRead): no resource module may take its name, and a
// role granting it needs no module declared.
const KernelGrantNamespace = "ledger"

// IsKernelNamespace says name is a namespace of the kernel's own grants
// (ledger, and session for ActionUpload): no resource module may take it.
func IsKernelNamespace(name string) bool {
	return name == KernelGrantNamespace || name == ModuleOfAction(string(ActionUpload))
}

// IsKernelGrant says grant g (a role's may) is one of the kernel's
// (ActionLedgerRead, ActionUpload, or a namespace's wildcard), not a
// module's.
func IsKernelGrant(g string) bool { return IsKernelNamespace(ModuleOfAction(g)) }

// Scope is where a caller was resolved, and where a module request or call
// lands: the app, and the partition and the session when the route or the
// call names them.
type Scope struct {
	App       string `json:"app"`
	Partition string `json:"partition,omitempty"`
	Session   string `json:"session,omitempty"`
}

// Caller is a request's caller, resolved against its scope.
type Caller struct {
	// Identity is who the request is judged as: the caller's own, or, when
	// a service delegated (Identity.Actor), the person's it acts for. The
	// caller knows nothing about delegation beyond the stamp
	// (docs/2026-10-04-design-access.md §4 "Decided" 2).
	Identity Identity
	Kind     CallerKind
	// Participant is the present participant Identity is in the scope
	// (whatever the kind: an operator who joined a table is one too); nil
	// for none.
	Participant *Participant
	// Grants is what the participant's role may do with the app's modules
	// and the kernel's granted actions (ParticipantRole.May, as the session
	// pinned it or the latest release declares it).
	Grants []string
	Scope  Scope
	// Session is the session the caller was resolved against (scope
	// session), as it was read; nil at an app or a partition.
	Session *Session
	// AnonymousOK is whether the scope supports anonymous callers: the
	// app's settings admit the anonymous audience (docs/model.md §4
	// "Anonymous callers"). Only resolved for an anonymous caller
	// (usecase.Callers); true where the scope names no app. It decides
	// whether a refusal is 401 or 403 (Refuse).
	AnonymousOK bool
}

// KindOf is what id is, participant saying whether it is a present
// participant of the scope. Anonymous is never an operator or a service,
// whatever scopes it carries.
func KindOf(id Identity, participant bool) CallerKind {
	switch {
	case id.IsAnonymous():
	case id.Audience == AudienceService:
		return CallerService
	case id.HasScope(ScopeSessionsReadAll):
		return CallerOperator
	}
	if participant {
		return CallerParticipant
	}
	return CallerOutsider
}

// NewCaller is id resolved against scope: the session it was resolved
// against (nil at an app or a partition), the participant it is there
// (nil: none) and the participant's role's grants.
func NewCaller(id Identity, scope Scope, s *Session, participant *Participant, grants []string) Caller {
	return Caller{Identity: id, Kind: KindOf(id, participant != nil), Participant: participant, Grants: grants, Scope: scope, Session: s}
}

// SessionCaller is id resolved against session s: a participant when its
// subject is a present participant, with the role's grants the session
// pinned.
func SessionCaller(id Identity, s Session) Caller {
	var participant *Participant
	var grants []string
	if p, ok := PresentParticipant(s, id.Subject); ok && id.Subject != "" {
		participant, grants = &p, ParamsOf(s).May[p.Role]
	}
	return NewCaller(id, Scope{App: s.App, Partition: s.Partition, Session: s.ID}, &s, participant, grants)
}

// Against is the caller judged again against s, a newer read of its
// session: its participation and grants as they are now (a participant
// who left is one no longer). A stream or a follower asks it before every
// judgement, so a participant who joined after it opened is judged as
// present.
func (c Caller) Against(s Session) Caller {
	return SessionCaller(c.Identity, s)
}

// AppCaller is id at an app, with no session and no standing.
func AppCaller(id Identity, app string) Caller {
	return NewCaller(id, Scope{App: app}, nil, nil, nil)
}

// Privileged reports whether the caller passes every coarse check in its
// scope and reads everything there: an operator or a service.
func (c Caller) Privileged() bool { return c.Kind == CallerOperator || c.Kind == CallerService }

// ReadsLedger reports whether the caller reads the agents' journal: every
// ledger row as stored, held calls whole, an actor's state, its exchanges,
// logs, a park's and a retry's causes. Operators and services, and a
// participant whose role is granted ledger.read (ActionLedgerRead); anyone
// else reads the outbox (docs/2026-10-04-design-access.md §4 "Decided" 1).
func (c Caller) ReadsLedger() bool {
	return c.Privileged() || (c.Participant != nil && GrantsAllow(c.Grants, string(ActionLedgerRead)))
}

// May is the edge's coarse question: whether the caller may do action
// somewhere in its scope. An operator or a service always (the route is
// open to them; the use case still asks the fine question, Reaches);
// otherwise, on a session, Holds; a module action (anything not a session
// action) when the participant's role is granted it. Default closed.
func (c Caller) May(action Action) bool {
	if c.Privileged() {
		return true
	}
	if !sessionAction(action) {
		return c.Participant != nil && GrantsAllow(c.Grants, string(action))
	}
	return c.Holds(action)
}

// Holds reports whether the session grants the caller action somewhere: a
// participant reads it, and holds every action a grant names for its role or
// its identity, wherever in the session the grant is scoped (a grant on an
// instanced definition only for a participant). What the caller holds as a
// party to the session, its operator powers aside.
func (c Caller) Holds(action Action) bool {
	if c.Session == nil {
		return false
	}
	if c.Participant != nil && action == ActionRead {
		return true
	}
	// session.grant (inviting, removing, identifying participants) is an
	// operator's and a service's (the console, the app's backend), and with
	// session.terminate a role's may (roleMay)
	if action == ActionGrant && c.Privileged() {
		return true
	}
	if c.roleMay(action) {
		return true
	}
	for _, g := range c.Session.Grants {
		if !slices.Contains(g.Actions, action) {
			continue
		}
		if g.Principal.Kind == PrincipalRole {
			if c.Participant != nil && g.Principal.Value == c.Participant.Role {
				return true
			}
			continue
		}
		if g.Principal.Matches(c.Identity) && (g.Definition == "" || c.Participant != nil) {
			return true
		}
	}
	return false
}

func sessionAction(a Action) bool {
	switch a {
	case ActionRead, ActionPost, ActionTail, ActionTerminate, ActionGrant:
		return true
	}
	return false
}

// MayOnSession reports whether the caller holds action on the session as a
// whole (no agent): what terminating it needs, what reading it needs.
func (c Caller) MayOnSession(action Action) bool {
	return c.Reaches(action, Agent{})
}

// Reaches reports whether the caller holds action on agent (the zero Agent:
// the session as a whole): the route-mode rule (model.md §4 "Route
// modes"). A service (the platform's machinery) reaches every actor; an
// operator reads every actor, and any other action of an operator's is the
// session's grants' (it posts to, tails or ends a session it was granted;
// on a development node it may delegate, and is then judged as the
// person), so an instance stays its participant's. The grants:
// participation first: a present participant holds read on the whole
// session and every action a grant names for its role, optionally scoped
// to one actor; then the session's other grants (a subject's, an
// audience's), session-wide or scoped to the actor. A grant scoped to an instanced
// definition covers a row of it only when the row's key is the participant's
// (InstanceKeyMatches): a participant reaches its own instance, never
// another's.
func (c Caller) Reaches(action Action, agent Agent) bool {
	if c.Kind == CallerService || (c.Kind == CallerOperator && action == ActionRead) {
		return true
	}
	return c.granted(action, agent)
}

// granted is Reaches by the session's grants alone.
func (c Caller) granted(action Action, agent Agent) bool {
	if c.Session == nil {
		return false
	}
	if c.Participant != nil {
		if action == ActionRead || c.roleMay(action) {
			return true
		}
		for _, g := range c.Session.Grants {
			if g.Principal.Kind == PrincipalRole && g.Principal.Value == c.Participant.Role && g.coversAgent(action, agent, c.Participant) {
				return true
			}
		}
	}
	for _, g := range c.Session.Grants {
		if g.Principal.Matches(c.Identity) && g.coversAgent(action, agent, c.Participant) {
			return true
		}
	}
	return false
}

// roleMay says the caller's role's may grants a session-wide action:
// session.grant (who manages the seats) and session.terminate (who ends
// the session), the app's say in the bundle, as session.upload is
// (docs/2026-11-06-design-exposure.md D6: the configuration's grants are gone).
// Post and tail are the gate's (an actor's participants), never a may.
func (c Caller) roleMay(action Action) bool {
	return c.Participant != nil && (action == ActionGrant || action == ActionTerminate) && GrantsAllow(c.Grants, string(action))
}

// ReachesInternal says the caller may post to an internal actor (one not
// exposed, IsExposed; docs/2026-11-06-design-exposure.md D3): Arbor's own machinery
// acting in process (a service whose identity is Internal: the evals
// host, a schedule's firing) and, on a development node (dev), an
// operator testing something. Nothing else does, whatever its role,
// grants or audience: a service arriving through the API (an
// application's backend) is outside.
func (c Caller) ReachesInternal(dev bool) bool {
	return (c.Kind == CallerService && c.Identity.Internal) || (dev && c.Kind == CallerOperator)
}

// SeesInternal says the caller reads an internal actor's outbox and sees
// it in the session's reads: an operator or a service (who read the
// journal, ReadsLedger); a participant or an outsider sees exposed actors
// only.
func (c Caller) SeesInternal() bool { return c.Privileged() }

// AgentByID is a known-only-by-id agent, for Reaches: a grant scoped to an
// instanced definition never matches it.
func AgentByID(id string) Agent { return Agent{ID: id} }

// MayAnswer reports whether the caller may answer held call hc without its
// token (what a listing of waiting calls shows them): an approval or a
// client call its addressee (the participant, or a holder of the role), or
// anyone when it names none; an operator or a service answering as itself
// any of them; an external call an operator or a service.
func (c Caller) MayAnswer(hc HeldCall) bool {
	switch hc.Reason {
	case HoldApproval, HoldClient:
		return hc.To == nil || c.addressed(*hc.To) || c.Privileged()
	case HoldExternal:
		return c.Privileged()
	}
	return hc.To == nil
}

// addressed reports whether the caller is the addressee to: the
// participant, or a present participant holding the role.
func (c Caller) addressed(to CallAddressee) bool {
	if c.Participant == nil {
		return false
	}
	return (to.Participant != "" && c.Participant.ID == to.Participant) || (to.Role != "" && c.Participant.Role == to.Role)
}

// ReadsBlob reports whether the caller may read the session's stored blob
// a by its ref. A ledger reader reads every one. Anyone else who may read
// the session reads what a client put in the conversation: a blob a
// participant of the session (present or left) or the caller uploaded.
// The blobs an agent or the platform stores (a model exchange, a
// remembered result, a compaction) are the journal, whoever could name
// their ref.
func (c Caller) ReadsBlob(a Artifact) bool {
	if c.ReadsLedger() {
		return true
	}
	if !c.May(ActionRead) || a.CreatedBy == "" || a.Mime == ExchangeMIME {
		return false
	}
	if a.CreatedBy == c.Identity.Subject {
		return true
	}
	if c.Session != nil {
		for _, p := range c.Session.Participants {
			if p.Subject == a.CreatedBy {
				return true
			}
		}
	}
	return false
}

// Admits says the caller, listening at a stream or reading the outbox, is
// admitted to an entry addressed f: an operator or a service to every one
// but For none, anyone else as the present participant it is
// (EntryFor.Admits). The floor that makes a whisper safe whatever the
// bundle's code does; a role granted ledger.read reads the ledger, never
// another participant's whispers on the outbox.
func (c Caller) Admits(f EntryFor) bool {
	return f.Admits(c.Participant, c.Privileged())
}

// Poster is who a message the caller posts is from (model.md §4 "The
// speaker is the authenticated identity"): its participant as the speaker
// (nil for a caller who is none), its subject as by, and, when a service
// delegated (Identity.Actor), who really called as posted_by.
func (c Caller) Poster() Poster {
	out := Poster{By: c.Identity.Subject}
	if c.Participant != nil {
		out.Speaker = &Speaker{Participant: c.Participant.ID, Role: c.Participant.Role}
	}
	if c.Identity.Actor != nil {
		out.PostedBy = c.Identity.Actor.Subject
	}
	return out
}

// InstanceKey resolves the instance the caller reaches on a root of mode:
// a participant-keyed root its participant's id, a role-keyed one its role
// (auth.forbidden when the caller is no participant), a label-keyed one the
// session's current value of the label (req.invalid.instance_key when
// unset). A singleton root has no key (""), and a key-keyed root none the
// caller derives (req.invalid.instance_key: its key is chosen at its open).
func (c Caller) InstanceKey(mode InstanceMode) (string, error) {
	mode = mode.Normal()
	if !mode.Instanced() {
		return "", nil
	}
	if mode == InstanceKeyed {
		return "", New(CodeInstanceKey, "this root is instanced by a key chosen when the instance is opened: open one through POST /v1/apps/{app}/ingress/{ingress}/roots/{root}/instances and post to it by its id").
			WithDetails(FieldDetail("key", "keyed", "a key-keyed root is reached by its instance's id")).WithRetryable(false)
	}
	if l := mode.Label(); l != "" {
		var v string
		if c.Session != nil {
			v = c.Session.Labels[l]
		}
		if v == "" {
			return "", New(CodeInstanceKey, fmt.Sprintf("this root is keyed by label %q, which the session does not carry", l)).
				WithDetails(FieldDetail("labels."+l, "required", "set the label before addressing the root")).WithRetryable(false)
		}
		return v, nil
	}
	if c.Participant == nil {
		return "", Forbidden("only a participant of the session reaches its own instance of this root")
	}
	if mode == InstanceRole {
		return c.Participant.Role, nil
	}
	return c.Participant.ID, nil
}

// OpensThrough says whether the caller may open (or reach a root) through
// an ingress public or not: a private ingress is an operator's or a
// service's alone (docs/2026-10-23-design-ingress.md §3.2).
func (c Caller) OpensThrough(public bool) bool { return public || c.Privileged() }

// PartyThrough says whether the caller, resolved against a session, reaches
// it through app's ingress as a party (the Agent2Agent binding's rule,
// docs/2026-11-07-design-a2a.md): the session is the app's, came through that ingress
// (an operator or a service reaches it through any), and the caller holds
// a seat in it (or is an operator or a service). A caller resolved against
// no session reaches none.
func (c Caller) PartyThrough(app, ingress string) bool {
	if c.Session == nil || c.Session.App != app {
		return false
	}
	if c.Privileged() {
		return true
	}
	return c.Session.Labels[LabelIngress] == ingress && c.Participant != nil
}

// CameThrough refuses a session that is not app's (not_found.session, as
// for a session there is not) or that came through an ingress other than
// ingress (req.invalid.params, field session): where a root's instance
// opens through an ingress (usecase.Roots.OpenInstanceThrough). A session
// that came through no ingress (an explicit open) is any ingress's.
func (c Caller) CameThrough(app, ingress string) error {
	if c.Session == nil {
		return Internal("an entrance's rule needs a caller resolved against the session", nil)
	}
	if c.Session.App != app {
		return NotFound("session", c.Session.ID)
	}
	if via := c.Session.Labels[LabelIngress]; via != "" && via != ingress {
		return Invalid(fmt.Sprintf("session %s came through ingress %q, not %q", c.Session.ID, via, ingress),
			FieldDetail("session", "ingress", via))
	}
	return nil
}

// Refuse is the error for a caller refused an operation its scope supports
// anonymous callers at or not (AnonymousOK): Identity.Refusal.
func (c Caller) Refuse(why string) error {
	return c.Identity.Refusal(c.AnonymousOK, why)
}

// View is the caller's own view of the session (model.md §4
// "Participants"): what the session grants the caller as a party to it,
// its operator and service powers aside, scoped to the entry root for post
// and tail and to anywhere for grant (Holds); Join lists the roles still
// open to a caller who holds no seat (Seats.Open, the roles' one seam).
func (c Caller) View(m Manifest) CallerView {
	s := Session{}
	if c.Session != nil {
		s = *c.Session
	}
	v := CallerView{May: CallerMay{
		Post:  c.granted(ActionPost, AgentByID(s.EntryAgent)),
		Tail:  c.granted(ActionTail, AgentByID(s.EntryAgent)),
		Grant: c.Holds(ActionGrant),
	}}
	for _, name := range m.InstancedRoots() {
		if key, err := c.InstanceKey(m.Agents[name].InstanceMode()); err == nil {
			if v.Instances == nil {
				v.Instances = map[string]string{}
			}
			v.Instances[name] = key
		}
	}
	if c.Participant != nil {
		p := *c.Participant
		v.Participant = &p
		return v
	}
	v.Join = SeatsOf(s, m).Open(c)
	return v
}
