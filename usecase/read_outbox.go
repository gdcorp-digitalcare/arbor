package usecase

import (
	"context"
	"encoding/json"

	"github.com/loaapp/arbor/domain"
)

// ReadOutbox is the outbox read (docs/2026-10-04-design-access.md §4 "Decided" 1): what
// a participant reads of a session, from its first entry to the latest,
// never the ledger. It is the session's exchange with the outside
// (Bindings.OutsideSince: the entries the exposed roots' streams carry,
// what was posted to its actors from outside, its participant facts), as
// the caller reads it:
//
//   - an emitted entry of an actor the caller reaches, admitted by its
//     audience (domain.Caller.Admits: for all, for the caller's role, for
//     the caller; never for none, never another participant's), a
//     call_waiting signal without the call's arguments unless the caller
//     may answer it (domain.Caller.OutboxPayload);
//   - a post to an actor the caller reaches: what anyone said there (the
//     conversation of a root they share, as the ledger read gave it before
//     4b), but an external call's completion (a tool's result by another
//     road) only to who posted it;
//   - a participant fact (who joined, left, was identified): the
//     participants list is every reader's.
//
// It pages by position: Next is the last position this read fetched,
// hidden entries included, so a reader resumes from it without stalling
// behind entries it may not see; the live stream (a root's tail, whose
// stream ids are {pos}-0) continues from the same position.
//
// An archived session's outbox is served from its archive file
// (docs/2026-10-04-design-archive.md §4), with the same audience rule.
type ReadOutbox struct {
	Coord    domain.Ledger
	Archives ArchiveReader // nil: an archived session's outbox is unavailable
}

// ReadOutboxQuery selects what to read: entries past After, at most Limit
// (0: DefaultOutboxLimit), and with Agent only one actor's (its emits and
// the posts to it; the facts stay).
type ReadOutboxQuery struct {
	After int64
	Limit int
	Agent string
}

// DefaultOutboxLimit and MaxOutboxLimit bound a read.
const (
	DefaultOutboxLimit = 200
	MaxOutboxLimit     = 1000
)

// ReadOutboxResult is one page.
type ReadOutboxResult struct {
	Entries []domain.OutsideEntry
	// Next is the position to read after next time; More says the page was
	// full (more may follow).
	Next int64
	More bool
	// Live is the exposed actors the caller may tail (its live text: a
	// follower streams their deltas).
	Live []string
}

// Do runs the read for the caller, resolved against the session (judged
// again against the session as it is now: a follower reads again and
// again, and a participant who joined since is present).
func (u ReadOutbox) Do(ctx context.Context, c domain.Caller, q ReadOutboxQuery) (ReadOutboxResult, error) {
	if q.Limit < 0 || q.Limit > MaxOutboxLimit {
		return ReadOutboxResult{}, domain.Invalid("limit out of range", domain.FieldDetail("limit", "range", "0..1000"))
	}
	if q.After < 0 {
		return ReadOutboxResult{}, domain.Invalid("after is a position", domain.FieldDetail("after", "range", "0 or more"))
	}
	if q.Limit == 0 {
		q.Limit = DefaultOutboxLimit
	}
	session, err := callerSession(c)
	if err != nil {
		return ReadOutboxResult{}, err
	}
	// the session, its actors and its exchange with the outside, in one
	// snapshot
	snap, err := snapshotOf(ctx, u.Coord, u.Archives, domain.SnapshotQuery{SessionIDs: []string{session.ID}, Outside: true, OutsideAfter: q.After, OutsideLimit: q.Limit},
		func(s domain.Session) error {
			if !c.Against(s).May(domain.ActionRead) {
				return c.Refuse("no read grant on this session")
			}
			return nil
		})
	if err != nil {
		return ReadOutboxResult{}, err
	}
	return outboxPage(c, snap, q)
}

// outboxPage is one page of the outbox read from the snapshot it was read
// in, as caller c reads it.
func outboxPage(c domain.Caller, snap domain.SessionSnapshot, q ReadOutboxQuery) (ReadOutboxResult, error) {
	c = c.Against(snap.Session)
	if !c.May(domain.ActionRead) {
		return ReadOutboxResult{}, c.Refuse("no read grant on this session")
	}
	agents, rows := snap.Agents, snap.Outside
	f := c.ReadFilter(agents)
	if q.Agent != "" && !f.Reaches(q.Agent) {
		return ReadOutboxResult{}, c.Refuse("no grant to read this agent")
	}
	res := ReadOutboxResult{Entries: []domain.OutsideEntry{}, Next: q.After, More: len(rows) == q.Limit}
	if len(rows) > 0 {
		res.Next = rows[len(rows)-1].Pos
	}
	for _, a := range agents {
		if domain.IsExposed(a) && f.Reaches(a.ID) && c.Reaches(domain.ActionTail, a) && c.HearsLive(a) && (q.Agent == "" || q.Agent == a.ID) {
			res.Live = append(res.Live, a.ID)
		}
	}
	relays := relayRows(snap.Session, agents)
	for _, e := range rows {
		if q.Agent != "" && e.Entry != domain.OutsideFact && e.Agent != q.Agent {
			continue
		}
		if seen, ok := outsideAs(c, f, relays, e); ok {
			res.Entries = append(res.Entries, seen)
		}
	}
	return res, nil
}

// relayRows is the session's actors whose definition is a relay, by id, as
// the session's pinned definition says (domain.AgentDef.Relay); none when
// it carries none.
func relayRows(s domain.Session, agents []domain.Agent) map[string]bool {
	m, err := domain.ManifestOf(s)
	if err != nil {
		return nil
	}
	defs := m.RelayDefinitions()
	if len(defs) == 0 {
		return nil
	}
	out := map[string]bool{}
	for _, a := range agents {
		if defs[a.Template()] {
			out[a.ID] = true
		}
	}
	return out
}

// outsideAs is entry e as the caller reads it, or false. relays are the
// session's relay rows (relayRows).
func outsideAs(c domain.Caller, f domain.ReadFilter, relays map[string]bool, e domain.OutsideEntry) (domain.OutsideEntry, bool) {
	switch e.Entry {
	case domain.OutsideEmitted:
		if !f.Reaches(e.Agent) || !c.Admits(e.For) {
			return e, false
		}
		e.Payload = c.OutboxPayload(e.Kind, e.Payload)
		return e, true
	case domain.OutsidePosted:
		return e, f.Reaches(e.Agent) && postSeen(c, e, relays[e.Agent])
	case domain.OutsideFact:
		// a participant fact loses another participant's identity
		// (domain.Caller.SeesIdentityOf)
		e.Payload = c.OutboxPayload(e.Kind, e.Payload)
		return e, true
	}
	return e, false
}

// postSeen says the caller reads post e: every post, but an external
// call's completion (its result is a tool's, delivered by another road)
// only by whoever posted it, and a post to a relay (toRelay; model.md §3
// "The relay") only by its poster: the relay's re-emission is how anyone
// else reads it, under the audience the message calls for, so a staff
// note or a whisper is not undone by the post itself. A ledger reader
// reads every post.
func postSeen(c domain.Caller, e domain.OutsideEntry, toRelay bool) bool {
	if c.ReadsLedger() {
		return true
	}
	if toRelay {
		return postedBy(c, e)
	}
	if domain.MessageKind(e.Kind) != domain.KindClientEvent {
		return true
	}
	var a domain.CallAnswer
	if json.Unmarshal(e.Payload, &a) == nil && a.Subtype == domain.ClientEventCallAnswer && a.Kind == domain.AnswerComplete {
		return a.By == c.Identity.Subject || a.PostedBy == c.Identity.Subject
	}
	return true
}

// postedBy says the caller posted e (usecase.PostMessage): its speaker
// (the entry's field) is the caller's participant, or the caller is the
// service its stamped payload says posted it for someone.
func postedBy(c domain.Caller, e domain.OutsideEntry) bool {
	if e.Speaker != nil && c.Participant != nil && e.Speaker.Participant == c.Participant.ID {
		return true
	}
	var p struct {
		PostedBy string `json:"posted_by"`
	}
	if json.Unmarshal(e.Payload, &p) != nil {
		return false
	}
	return p.PostedBy != "" && p.PostedBy == c.Identity.Subject
}
