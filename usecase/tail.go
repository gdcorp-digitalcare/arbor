package usecase

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// TailReadLimit bounds entries per stream per read, and the rows of one
// page of a heal (TailHealPage).
const TailReadLimit = 100

// TailHealPage is how many of a stream's rows one page of a heal reads
// from the durable store (one StreamBacklog): the store is held for one
// page, never for a whole catch-up, and the page's frames are sent before
// the next is read.
const TailHealPage = TailReadLimit

// Tail is an agent's stream (its outbox entries, as the pump appended
// them) and its live stream (token deltas, tools' progress) as a caller
// reads them: the edge's SSE tail of an agent or a root, and arbor run's
// follower. Who may tail is decided here, once (domain.Caller.Reaches),
// and every entry passes through the caller: an entry addressed to a
// participant the caller is not is skipped (domain.Caller.Admits), and a
// call_waiting signal for a call the caller may not answer carries no
// arguments (domain.Caller.OutboxPayload). It is the outbox read
// (ReadOutbox) continuing live: a stream id is {pos}-0, the entry's
// position there.
//
// The stream is a cache of the durable outbox, not its source of truth.
// A tail that heals (TailCursor.Heals, the edge's SSE tail) reads from the
// store what the stream does not hold past its cursor: the rows a cursor
// below the stream's start, or an empty or expired stream, left out at the
// open (TailCursor.HealFrom), and while connected the rows of a hole each
// entry's prev shows (domain.StreamPrev), so a client that gave a cursor
// is sent every durable entry after it, once and in order.
type Tail struct {
	Coord     TailStore
	Ephemeral domain.EphemeralStore
	Clock     domain.Clock
}

// TailStore is what a tail reads of the kernel's store: the session as it
// is now (an entry judged against its participants) and a stream's rows
// after a position (a heal).
type TailStore interface {
	SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error)
	StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error)
}

// TailCursor is where a tail is: the last outbox entry read (zero: from
// the start, or from a client's ?cursor=) and the last live entry read
// (zero until one arrives: the live stream is tailed from the moment the
// tail opens, never replayed).
type TailCursor struct {
	Outbox domain.StreamID
	Live   domain.StreamID
	// Heals makes Read heal a hole in the stream from the durable store
	// (an entry whose prev is past the cursor, or that carries none) once
	// the cursor is not zero. Off, Read reads the stream alone.
	Heals bool
	// Healed are the heals Read finished, for the caller to report; it
	// empties them.
	Healed []TailHealed

	heal *tailHeal // a heal under way: Read reads its next page
}

// TailFrame is one frame of a tail: an outbox entry (Event its kind, ID
// its stream id, a client resumes from it), or a live one (Event "delta"
// or a progress kind, no ID). Text is a delta's text (Data its JSON). A
// heal that could not be supplied adds a "gap" frame (no ID).
type TailFrame struct {
	Event, ID, Data string
	Live            bool
	Text            string
	Epoch           string
}

// TailHealed is one heal done: its cause (domain.TailHeal*), the cursor
// it began at (From) and ended at (To), how many rows it read from the
// store (sent or hidden from the caller), and, when the store could not
// supply a row an entry's prev names (the session's rows left the
// kernel's tables: archived or purged while followed), Gap: the entry the
// stream holds after the hole, which a gap frame was sent for.
type TailHealed struct {
	Cause    string
	From, To domain.StreamID
	Count    int
	Gap      *domain.StreamID
}

// tailHeal is a heal under way: the rows after the cursor are read a page
// at a time up to upto (exclusive; nil: up to what the store holds), and
// prev is the entry in hand's (known: it carried one).
type tailHeal struct {
	cause string
	from  domain.StreamID
	upto  *domain.StreamID
	prev  int64
	known bool
	count int
}

// HealFrom starts the open's heal from where the cursor stands against
// the stream (gap, Tail.Gap): a stream empty or gone heals up to what the
// store holds, a cursor below the stream's first entry up to that entry.
// A zero cursor never heals: it means from now, and what the stream
// happens to hold.
func (cur *TailCursor) HealFrom(gap TailGap) {
	cur.Heals = true
	if cur.Outbox.IsZero() {
		return
	}
	switch {
	case gap.Empty:
		cur.heal = &tailHeal{cause: domain.TailHealEmpty, from: cur.Outbox}
	case gap.First != nil:
		first := *gap.First
		cur.heal = &tailHeal{cause: domain.TailHealBehind, from: cur.Outbox, upto: &first}
	}
}

// ByID is the agent agentID of the caller's session, when the caller may
// tail it: not_found.agent for an agent of another session, auth.forbidden
// without a tail grant on it.
func (u Tail) ByID(ctx context.Context, c domain.Caller, agentID string) (domain.Agent, error) {
	session, err := callerSession(c)
	if err != nil {
		return domain.Agent{}, err
	}
	if session.Status == domain.SessionArchived {
		return domain.Agent{}, domain.ErrSessionArchived(session.ID)
	}
	// the agent among the session's actors
	snap, err := domain.SessionSnapshotOf(ctx, u.Coord, domain.SnapshotQuery{SessionIDs: []string{session.ID}})
	if err != nil {
		return domain.Agent{}, err
	}
	for _, a := range snap.Agents {
		if a.ID == agentID {
			return a, u.May(c, a)
		}
	}
	return domain.Agent{}, domain.NotFound("agent", agentID)
}

// May is whether the caller may tail agent a (a root's row it reached by
// name included).
func (u Tail) May(c domain.Caller, a domain.Agent) error {
	if !c.Reaches(domain.ActionTail, a) {
		return c.Refuse("no grant to tail this agent")
	}
	if !domain.IsExposed(a) && !c.SeesInternal() {
		// the outside reads exposed actors only (docs/2026-11-06-design-exposure.md D3)
		return c.Refuse(fmt.Sprintf("agent %q is internal: its outbox is not the outside's", a.ID))
	}
	if c.Session != nil && c.Session.Status == domain.SessionArchived {
		return domain.ErrSessionArchived(c.Session.ID)
	}
	return nil
}

// TailGap is where a tail's cursor stands against its outbox stream:
// First is the first entry the stream still holds when the cursor fell
// off its start (the client missed entries), nil otherwise; Empty says a
// cursor was given and the stream holds nothing (never written, or
// expired: the entries after the cursor are not on it). Both are false
// for a zero cursor, which misses nothing.
type TailGap struct {
	First *domain.StreamID
	Empty bool
}

// Gap is where cursor stands against agent a's outbox stream (one
// StreamInfo; none for a zero cursor).
func (u Tail) Gap(ctx context.Context, a domain.Agent, cursor domain.StreamID) (TailGap, error) {
	if cursor.IsZero() {
		return TailGap{}, nil
	}
	info, err := u.Ephemeral.StreamInfo(ctx, domain.OutboxStreamKey(a.SessionID, a.ID), u.Clock.Now())
	if err != nil {
		return TailGap{}, err
	}
	if info.First.IsZero() {
		return TailGap{Empty: true}, nil
	}
	if cursor.Less(info.First) {
		first := info.First
		return TailGap{First: &first}, nil
	}
	return TailGap{}, nil
}

// Read is the next frames of agent a's tail after cur, as the caller reads
// them, advancing cur; block waits for something new (or ctx). The caller
// is judged again against the session as it is now before an addressed
// entry or a call_waiting signal (c is updated), so a participant who joined
// after the tail opened is judged as present. While a heal is under way
// (cur.Heals) a read is one page of it from the store and no stream read;
// an entry that shows a hole starts one, and the rest of the stream's
// batch waits for the next read when the hole is longer than a page.
func (u Tail) Read(ctx context.Context, c *domain.Caller, a domain.Agent, cur *TailCursor, block bool) ([]TailFrame, error) {
	if cur.heal != nil {
		out, _, err := u.healPage(ctx, c, a, cur)
		return out, err
	}
	outbox := domain.OutboxStreamKey(a.SessionID, a.ID)
	live := domain.DeltaStreamKey(a.SessionID, a.ID)
	reads := []domain.StreamRead{{Key: outbox, After: cur.Outbox}, {Key: live, After: cur.Live, Tail: cur.Live.IsZero()}}
	batches, err := u.Ephemeral.ReadStreams(ctx, reads, TailReadLimit, block, u.Clock.Now())
	if err != nil {
		return nil, err
	}
	var out []TailFrame
	for _, b := range batches {
		for _, e := range b.Entries {
			if b.Key == live {
				cur.Live = e.ID
				if c.HearsLive(a) { // a bound actor's live text is its principal's
					out = append(out, liveFrame(e))
				}
				continue
			}
			if hole(cur, e) {
				prev, known := domain.StreamPrev(e.Fields)
				upto := e.ID
				cur.heal = &tailHeal{cause: domain.TailHealHole, from: cur.Outbox, upto: &upto, prev: prev, known: known}
				fs, done, err := u.healPage(ctx, c, a, cur)
				out = append(out, fs...)
				if err != nil {
					return out, err
				}
				if !done {
					break // the stream is read again after the page: this entry and the rest of the batch with it
				}
			}
			cur.Outbox = e.ID
			if f, ok := u.outboxFrame(ctx, c, a, e); ok {
				out = append(out, f)
			}
		}
	}
	return out, nil
}

// hole says entry e, read from the stream after a healing tail's cursor,
// shows rows the stream does not hold between them: its prev is past the
// cursor, or it carries none (not known: the store is asked, never "no
// hole"). A prev at or below the cursor proves nothing was missed. A zero
// cursor reads what the stream holds and has no hole.
func hole(cur *TailCursor, e domain.Entry) bool {
	if !cur.Heals || cur.Outbox.IsZero() {
		return false
	}
	prev, known := domain.StreamPrev(e.Fields)
	return !known || cur.Outbox.Less(domain.StreamEntryID(prev))
}

// healPage reads the heal's next page from the store, the stream's rows
// strictly after the cursor and strictly before the heal's end, and makes
// each the frame the stream would have given (the fields the pump writes,
// domain.StreamFields, judged by outboxFrame as a stream entry is, so a
// row hidden from the caller still moves the cursor). done says the heal
// is over: a short page, or a row at its end; it is recorded in
// cur.Healed, with a gap frame when the store could not supply the row
// the entry in hand's prev names.
func (u Tail) healPage(ctx context.Context, c *domain.Caller, a domain.Agent, cur *TailCursor) ([]TailFrame, bool, error) {
	h := cur.heal
	rows, err := u.Coord.StreamBacklog(ctx, domain.StreamQuery{Session: a.SessionID, Stream: a.ID, After: cur.Outbox.Major,
		Delivered: true, Limit: TailHealPage})
	if err != nil {
		return nil, false, err
	}
	var out []TailFrame
	done := len(rows) < TailHealPage
	for _, r := range rows {
		e := domain.Entry{ID: domain.StreamEntryID(r.Pos), Fields: domain.StreamFields(r)}
		if h.upto != nil && !e.ID.Less(*h.upto) {
			done = true // the entry in hand (or past it): the stream sends it
			break
		}
		h.count++
		// The seam, exactly once: the cursor moves to each row as it is
		// read, the heal reads only rows strictly after the cursor and
		// strictly before the entry in hand (or, on an empty stream, what
		// the store held at the read), and the stream is read strictly
		// after the cursor, so a row both healed and on the stream is sent
		// once, and a row the pump appends later at or below the cursor is
		// never read.
		cur.Outbox = e.ID
		if f, ok := u.outboxFrame(ctx, c, a, e); ok {
			out = append(out, f)
		}
	}
	if !done {
		return out, false, nil
	}
	healed := TailHealed{Cause: h.cause, From: h.from, To: cur.Outbox, Count: h.count}
	if h.upto != nil && h.known && cur.Outbox.Less(domain.StreamEntryID(h.prev)) {
		gap := *h.upto
		healed.Gap = &gap
		out = append(out, TailFrame{Event: "gap", Data: `{"first":"` + gap.String() + `"}`})
	}
	cur.Healed = append(cur.Healed, healed)
	cur.heal = nil
	return out, true, nil
}

// outboxFrame is outbox entry e as the caller reads it, or false when it
// is addressed to someone else.
func (u Tail) outboxFrame(ctx context.Context, c *domain.Caller, a domain.Agent, e domain.Entry) (TailFrame, bool) {
	kind, data := e.Fields[domain.StreamFieldKind], e.Fields[domain.StreamFieldPayload]
	if kind == "" {
		kind = "message"
	}
	if data == "" {
		data = "null"
	}
	f := domain.EntryFor(e.Fields[domain.StreamFieldFor])
	judge := (f != domain.ForAll || kind == domain.OutboxCallWaiting) && !c.Privileged()
	if judge {
		if fresh, err := domain.SessionSnapshotOf(ctx, u.Coord, domain.SnapshotQuery{SessionIDs: []string{a.SessionID}}); err == nil {
			*c = c.Against(fresh.Session)
		}
	}
	if !c.Admits(f) {
		return TailFrame{}, false
	}
	data = string(c.OutboxPayload(kind, json.RawMessage(data)))
	return TailFrame{Event: kind, ID: e.ID.String(), Data: data}, true
}

// liveFrame is an entry of the agent's live stream as a frame: a token
// fragment is a "delta"; a frame with a kind (a tool's progress,
// domain.StreamKindToolProgress) is an event of that name carrying its
// payload.
func liveFrame(e domain.Entry) TailFrame {
	if k := e.Fields[domain.StreamFieldKind]; k != "" {
		data := e.Fields[domain.StreamFieldPayload]
		if data == "" {
			data = "null"
		}
		return TailFrame{Event: k, Data: data, Live: true}
	}
	text := e.Fields[domain.StreamFieldText]
	b, _ := json.Marshal(struct {
		Text string `json:"text"`
	}{text})
	return TailFrame{Event: "delta", Data: string(b), Live: true, Text: text, Epoch: e.Fields[domain.StreamFieldEpoch]}
}
