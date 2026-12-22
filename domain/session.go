package domain

import "time"

// SessionStatus is the platform lifecycle of a session.
type SessionStatus string

const (
	SessionRunning SessionStatus = "running"
	SessionClosing SessionStatus = "closing"
	SessionClosed  SessionStatus = "closed"
	// SessionArchived is a closed session whose rows are in its archive
	// file (docs/2026-10-04-design-archive.md): only its row is left, with its
	// archive record (Session.Archive). A listing shows it only when it
	// asks for it (SessionFilter.Status).
	SessionArchived SessionStatus = "archived"
	// SessionStatusAll is a filter's value only (SessionFilter.Status): the
	// sessions of every status, the archived too. It is not "", which keeps
	// every status but the archived.
	SessionStatusAll SessionStatus = "*"
)

// LiveSessionStatuses are the statuses of a session that is not over: the
// sessions a tally reads the agents of to derive a chip. A store builds its
// positive status set from this list and EndedSessionStatuses, never a
// negation, so an index on the status can seek it. Every SessionStatus
// constant is in exactly one of the two (a test reads the constants).
func LiveSessionStatuses() []SessionStatus {
	return []SessionStatus{SessionRunning, SessionClosing}
}

// EndedSessionStatuses are the statuses of a session that is over (closed,
// then archived): its chip is its status and its outcome is its own.
func EndedSessionStatuses() []SessionStatus {
	return []SessionStatus{SessionClosed, SessionArchived}
}

// SessionKind says what a session is to the kernel (model.md §2.12
// "Replays"): live (the app's traffic) or replay (an experiment on it). It is
// set when the session is created or forked and never changed, and the
// kernel treats a replay differently: out of the listing unless asked for,
// never in the spend record or the stats, admitted on any node, archived on
// close, never pushed to an outbound target. A fork of a replay is a replay.
type SessionKind string

const (
	SessionLive   SessionKind = "live"
	SessionReplay SessionKind = "replay"
	// SessionKindAny is a filter's value only (SessionFilter.Kind): live
	// and replay sessions both.
	SessionKindAny SessionKind = "any"
)

// OrLive is the kind, live when unset: what a store writes for a session
// created without one.
func (k SessionKind) OrLive() SessionKind {
	if k == "" {
		return SessionLive
	}
	return k
}

// ParseSessionKind reads a session's kind: live or replay ("" is live);
// anything else is req.invalid.
func ParseSessionKind(raw string) (SessionKind, error) {
	switch k := SessionKind(raw).OrLive(); k {
	case SessionLive, SessionReplay:
		return k, nil
	}
	return "", Invalid("a session's kind is live or replay", FieldDetail("kind", "enum", raw))
}

// Action is something a principal may do to a session or one of its agents.
type Action string

const (
	ActionRead      Action = "session.read"
	ActionPost      Action = "session.post"
	ActionTail      Action = "session.tail"
	ActionTerminate Action = "session.terminate"
	ActionGrant     Action = "session.grant"
)

// PrincipalKind selects how a Principal matches an Identity.
type PrincipalKind string

const (
	PrincipalSubject  PrincipalKind = "subject"
	PrincipalAudience PrincipalKind = "audience"
	// PrincipalRole matches a present participant holding the role (Value);
	// only a Caller can resolve it, Matches never does.
	PrincipalRole PrincipalKind = "role"
)

// Principal names who a grant applies to.
type Principal struct {
	Kind  PrincipalKind `json:"kind"`
	Value string        `json:"value"`
}

// Matches reports whether the identity is this principal.
func (p Principal) Matches(id Identity) bool {
	switch p.Kind {
	case PrincipalSubject:
		return id.Subject == p.Value
	case PrincipalAudience:
		return string(id.Audience) == p.Value
	}
	return false
}

// Grant lets a principal perform actions on a session, optionally scoped to
// one agent. An empty AgentID means every agent in the session.
type Grant struct {
	Principal Principal `json:"principal"`
	Actions   []Action  `json:"actions"`
	AgentID   string    `json:"agent_id,omitempty"`
	// Definition scopes the grant to the rows of an instanced root
	// definition (model.md §4 "Route modes"), whose ids do not exist when
	// the session is created; Instance is that definition's mode, which
	// says whose instance a participant reaches (InstanceKeyMatches). A
	// definition grant also covers the exposed children of a definition
	// (a spawned relay's rows, model.md §3 "The relay"), with no
	// Instance. Both empty on every other grant.
	Definition string       `json:"definition,omitempty"`
	Instance   InstanceMode `json:"instance,omitempty"`
}

// Session is a keyed instance of an app's forest, pinned to one revision
// for life (model.md §6 "Builds, releases, revisions"): a release and a
// settings snapshot.
type Session struct {
	ID string
	// Placement is the key that places the session and every row of it
	// (docs/2026-11-07-design-placement.md): the placer's answer at creation, carried
	// by the id as its prefix (SessionID), which a fork keeps, a successor
	// takes from its predecessor and an import is given anew. The stores
	// derive it from the id (PlacementOf) and fill it on every read; a
	// write never sets it. "" is the default placement.
	Placement  string
	ExternalID string // the caller's own key, unique per app (§7.1); "" = none
	EntryAgent string // the entry root's id: whose reply is the answer and whose outcome is the session's (§7.5a)
	// Definition is the pinned definition (definition.go): the app, its
	// release, revision and partition, the build's digest, the tree and the
	// params, produced by the catalog at creation and never changed (a fork
	// keeps it and adds its mark to the params). Its fields are the
	// session's: s.App, s.Revision, s.Params.
	Definition
	Status SessionStatus
	// Kind is live or replay (SessionKind), set at creation or fork and
	// never changed; a store reads it back as live when it was written "".
	Kind   SessionKind
	Grants []Grant
	Labels map[string]string
	// Meter is every agent's sums, added at every commit; Caps are the
	// session's caps (scope session): the budget policy's
	// (BudgetConfig.Caps) and the settings', pinned at creation, changed
	// by SetCaps (docs/2026-10-04-design-kernel.md §7).
	Meter     Meter
	Caps      []Cap
	CreatedAt time.Time
	ClosedAt  *time.Time
	// ForkedFrom is set on a fork (model.md §20): the origin session and
	// the ledger position the copy stopped at. nil for every other session.
	ForkedFrom *ForkOrigin
	// Participants is everyone who has joined, present or left, in id
	// order (model.md §4 "Participants"); ParticipantsOf is the present.
	Participants []Participant
	// Archive is an archived session's record (status archived): where its
	// archive file is, its size, the head it was read at and when. nil for
	// every other session.
	Archive *SessionArchive
	// Outcome is how the session ended: a fact of the session, computed at
	// its close from the entry actor's last step (the outcome event a hook
	// staged in it, else the one the close derives from the end reason,
	// OutcomeStatusFor), and kept by the kernel because the close is the
	// kernel's commit: the write that closes the session writes it, so a
	// listing reads it off the row and never opens a ledger. nil for a
	// session not closed, and for one whose close wrote none (no actor).
	// A fork born closed carries its copied outcome row's, an import its
	// archive's; an archived session keeps it.
	Outcome *Outcome
	// Successor and Predecessor link a session that ended naming its
	// successor to the session that continues it (docs/model.md §2.1 "The
	// successor"): the successor's id on the ended session, the ended
	// one's on its successor. Both are written by the transaction that
	// creates the successor (Sessions.CreateSession with Predecessor set,
	// SuccessorLinkRefusal), never changed after, and never copied by a
	// fork. "" for none.
	Successor   string
	Predecessor string
	// ClockOffset is how far the session's clock has been advanced past
	// the node's (Sessions.AdvanceClock, docs/model.md §2.11 "The
	// session's clock"): the sum of its clock_advanced facts, whole
	// milliseconds, 0 for a session never advanced. A fork, an import and
	// a successor start at 0.
	ClockOffset time.Duration
	// OriginApp and OriginPartition are the partition an import's rows come
	// from: the app and partition of the first session whose ledger the
	// import copies (an import of an import carries the first origin
	// through, never the immediate one), written by ImportSession from the
	// archive's session row (PlanImport, ImportOriginOf) and never changed.
	// An import is in no partition (Partition is "": the archive's partition
	// is its node's), so a partition's erase finds the copies of its ledger
	// by these (SessionFilter.OriginApp, OriginPartition), not by Partition.
	// "" for every session not made by an import, and for an import of an
	// archive that names no partition (an outside transcript). The archive
	// carries them, so a whole-archive import keeps them.
	OriginApp       string
	OriginPartition string
}

// SessionFilter selects sessions for FindSessions: every set field must
// match; Labels match when the session carries each pair.
// DefaultFindLimit bounds a FindSessions page when the filter names none.
const DefaultFindLimit = 100

type SessionFilter struct {
	App        string
	ExternalID string // the caller's key; needs App to be unique
	// Status keeps the sessions of that status; "" keeps every one but the
	// archived (an archived session is listed only when asked for);
	// SessionStatusAll keeps every one, the archived included.
	Status    SessionStatus
	Labels    map[string]string
	Partition string // the session's partition; "" = any (not "no partition")
	// OriginApp and OriginPartition keep the imports whose rows came from
	// that partition of that app (Session.OriginApp, OriginPartition): the
	// erase's question, which sessions hold a copy of the partition's ledger
	// outside it. Each "" = any; a store answers them from an index on the
	// pair, so name both.
	OriginApp, OriginPartition string
	// Participant keeps the sessions where this subject is a present
	// participant (PresentParticipant; a closed session's participants
	// stay present); "" = any. The stores answer it from an index on
	// subject, never by reading sessions in turn: it is "my sessions"
	// (GET /v1/sessions?mine=true) and a caller's standing in a partition
	// (the newest such session, model.md §9 "The partition door").
	Participant string
	// ClosedBefore keeps the sessions closed before it (ClosedAt earlier
	// than it; a session not closed never matches); zero = any. The
	// retention sweep's question: which closed sessions are past keeping.
	ClosedBefore time.Time
	// ArchivedBefore keeps the sessions archived before it (their archive
	// record's At earlier than it; a session not archived never matches);
	// zero = any. The retention sweep's purge question.
	ArchivedBefore time.Time
	// Kind keeps the sessions of that kind: "" or live the live ones
	// only (a replay is listed only when asked for), replay the replays only,
	// any both (SessionKindAny).
	Kind SessionKind
	// Revision keeps the sessions pinned to that revision (rN, the number);
	// 0 = any.
	Revision int
	// Outcome keeps the closed or archived sessions whose Outcome.Status
	// equals it ("succeeded", "failed", ...); a session not ended, and one
	// that ended with no outcome, never matches. "" = any.
	Outcome string
	// Text keeps the sessions whose id starts with it, or whose external id
	// or any label value contains it. The comparison folds ASCII letters
	// only (A-Z to a-z, FoldASCII) on both sides, on every store, and
	// compares any other character exactly; the text is a literal (a % or
	// a _ in it matches itself). "" = any.
	Text string
	// CreatedFrom keeps the sessions created at or after it; zero = any.
	CreatedFrom time.Time
	// NeedsMe keeps the sessions that wait on a human (SessionNeedsMe): an
	// open session with a held call or a parked actor. Needs Now.
	NeedsMe bool
	// States keeps the sessions whose derived chip is one of them (running,
	// idle, waiting, parked, closed, archived: SessionChip of
	// SessionStateOf as of Now); empty = any. Needs Now. A tally ignores it.
	States []string
	// Now is the time the derived state is read at (a lease live at it is
	// a turn open): the caller's own, injected clock, never the database's.
	// Required when States or NeedsMe is set, or a tally asks for its
	// counts or buckets (Check); else req.invalid, field "now".
	Now time.Time
	// After keeps the sessions after the cursor in the listing's order
	// (created_at descending, then id descending): a keyset, so a page
	// continues where the last ended whatever was created since, two
	// sessions of one instant are told apart by id, and a router merging
	// the pages of several stores continues each from the same cursor
	// (docs/2026-11-07-design-placement.md §4). Nil = from the newest.
	After *SessionCursor
	Limit int // 0 = the store's default
}

// SessionCursor is a position in the session listing: the last row read,
// by its creation time and id (CursorOf).
type SessionCursor struct {
	CreatedAt time.Time
	ID        string
}

// CursorOf is the position just past s in the listing.
func CursorOf(s Session) SessionCursor { return SessionCursor{CreatedAt: s.CreatedAt, ID: s.ID} }

// MatchesAfter reports whether s comes after the filter's cursor in the
// listing's order (older, or as old with a smaller id): the rule every
// store applies (the SQL stores in their query).
func (f SessionFilter) MatchesAfter(s Session) bool {
	if f.After == nil {
		return true
	}
	c := *f.After
	return s.CreatedAt.Before(c.CreatedAt) || s.CreatedAt.Equal(c.CreatedAt) && s.ID < c.ID
}

// MatchesKind reports whether s passes the filter's Kind: the rule every
// store applies (the SQL stores in their query).
func (f SessionFilter) MatchesKind(s Session) bool {
	if f.Kind == SessionKindAny {
		return true
	}
	return s.Kind.OrLive() == f.Kind.OrLive()
}

// MatchesStatus reports whether s passes the filter's status and time
// fields (Status, ClosedBefore, ArchivedBefore): the rule every store
// applies.
func (f SessionFilter) MatchesStatus(s Session) bool {
	switch {
	case f.Status == "" && s.Status == SessionArchived, f.Status != "" && f.Status != SessionStatusAll && s.Status != f.Status:
		return false
	case !f.ClosedBefore.IsZero() && (s.ClosedAt == nil || !s.ClosedAt.Before(f.ClosedBefore)):
		return false
	case !f.ArchivedBefore.IsZero() && (s.Archive == nil || !s.Archive.At.Before(f.ArchivedBefore)):
		return false
	}
	return true
}

// coversAgent reports whether the grant includes action on agent for the
// caller's participant (nil: the caller is none). A definition-scoped grant
// covers a row of the definition whose key matches the participant.
func (g Grant) coversAgent(action Action, agent Agent, caller *Participant) bool {
	switch {
	case g.Definition != "":
		if agent.ID == "" || agent.Template() != g.Definition {
			return false
		}
		switch {
		case agent.InstanceKey != "":
			if caller == nil || !InstanceKeyMatches(g.Instance, agent.InstanceKey, *caller) {
				return false
			}
		case agent.ParentID != "" && IsExposed(agent):
			// an exposed child of the definition: a spawned relay, whose
			// roles the role map covers (docs/model.md §3 "The relay")
		default:
			return false
		}
	case g.AgentID != "" && g.AgentID != agent.ID:
		return false
	}
	for _, a := range g.Actions {
		if a == action {
			return true
		}
	}
	return false
}

// SessionTokenSubject is the identity subject carried by a minted anonymous
// session token.
func SessionTokenSubject(sessionID string) string { return "session:" + sessionID }
