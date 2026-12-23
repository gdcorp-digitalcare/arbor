package domain

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
)

// NoteActivity is the note the runtime keeps with every step: which of its
// actor's activities the step is in (the Activity view's unit, an actor's
// busy period, ActivityState), computed at the commit from the actor's
// previous step and this step's own facts, so a reader finds a step's
// activity on its row and never walks the session to learn it.
//
// The note carries the activity's whole state after the step (ActivityNote:
// its epoch and number, what keeps it open, the calls pending), so a claim
// restores it from the newest step's note and never replays the actor's
// ledger (ReadActivity). A fork or an import renames agent ids, so it
// re-keys the ids the note names (RekeyActivityNote: the owed children, and
// the held and pending calls, whose minted ids hold their actor's id), and
// nothing else of it (the other notes that name ids: RekeyNotes). The activity's id is
// built by the reader from the row's own actor, which a fork re-keys
// (ActivityID(row's actor, Epoch)). An inline actor's step (one told inside
// the actor it serves, a workspace's) carries Inline and no activity of its
// own.
const NoteActivity = "arbor.activity"

// ActivityNote is a NoteActivity note's body.
type ActivityNote struct {
	Epoch  int64 `json:"epoch,omitempty"`
	N      int   `json:"n,omitempty"`
	Open   bool  `json:"open,omitempty"`
	Inline bool  `json:"inline,omitempty"`
	// Held are the calls requested and not settled, Owed the children that
	// report and have not, Pending the calls recorded as the actor's own
	// function call with no result yet (a held call's function_call is
	// journaled at the model checkpoint, its hold in the turn's final step:
	// a crash between them is resumed by a turn that holds it). Each sorted.
	Held    []string `json:"held,omitempty"`
	Owed    []string `json:"owed,omitempty"`
	Pending []string `json:"pending,omitempty"`
	// Crashed, Parked, TurnOpen and Closing are the flags of ActivityState.
	Crashed  bool `json:"crashed,omitempty"`
	Parked   bool `json:"parked,omitempty"`
	TurnOpen bool `json:"turn_open,omitempty"`
	Closing  bool `json:"closing,omitempty"`
}

// ActivityStateOfNote is agent's activity as the note of its newest step
// says: the state ActivityNoteOf was made from.
func ActivityStateOfNote(agent string, n ActivityNote) *ActivityState {
	s := ActivityStateAt(agent, n.Epoch, n.N)
	for _, c := range n.Held {
		s.Hold(c)
	}
	for _, c := range n.Owed {
		s.Spawned(c)
	}
	for _, c := range n.Pending {
		s.Recorded(c)
	}
	s.Crashed, s.Parked, s.TurnOpen, s.Closing = n.Crashed, n.Parked, n.TurnOpen, n.Closing
	return s
}

// ActivityNoteOf is the note of a step after which the actor's activity is s.
func ActivityNoteOf(s *ActivityState) Note {
	body, _ := json.Marshal(ActivityNote{Epoch: s.Epoch, N: s.N, Open: s.Open(), Held: s.Held(), Owed: s.OwedBy(), Pending: s.Pending(),
		Crashed: s.Crashed, Parked: s.Parked, TurnOpen: s.TurnOpen, Closing: s.Closing})
	return Note{Type: NoteActivity, Body: body}
}

// RekeyActivityNote is notes with the ids the activity note names renamed
// by ids (old agent id to new) as a fork re-keys its copied entries
// (RekeyIDs: every whole-token occurrence of an old id): the owed children,
// whole agent ids, and the held and pending calls, whose ids the loop mints
// as "<agent>:<epoch>:<calls>:<idx>" when the model gave none, so they hold
// their actor's id as a token and are re-keyed in the journal as the actor
// is. Each list is sorted again, bytewise. Every other field of the note is
// kept as it was written, whether ActivityNote holds it or not (the one
// rule of every note: only the ids it names change, Postgres's
// _fork_rekey_activity_note writes body || the re-keyed lists), a list read
// as Postgres reads it (rekeyListElement: a number or a boolean becomes its
// text as a string, null stays and sorts last; a field that is not a list is
// kept), and every
// other note is as it was, byte for byte (RekeyNotes is the whole rule). It
// shares notes when nothing changes.
func RekeyActivityNote(notes []Note, ids map[string]string) []Note {
	for i, n := range notes {
		if n.Type != NoteActivity {
			continue
		}
		var body map[string]json.RawMessage
		if json.Unmarshal(n.Body, &body) != nil {
			return notes
		}
		changed := false
		for _, k := range []string{"owed", "held", "pending"} {
			var elems []json.RawMessage
			if json.Unmarshal(body[k], &elems) != nil || len(elems) == 0 {
				continue
			}
			l := make([]*string, len(elems))
			for j, e := range elems {
				l[j] = rekeyListElement(e, ids)
			}
			slices.SortStableFunc(l, func(a, b *string) int {
				switch {
				case a == nil || b == nil:
					return cmp.Compare(boolInt(a == nil), boolInt(b == nil))
				default:
					return strings.Compare(*a, *b)
				}
			})
			body[k], _ = json.Marshal(l)
			changed = true
		}
		if !changed {
			return notes
		}
		raw, _ := json.Marshal(body)
		out := slices.Clone(notes)
		out[i] = Note{Type: n.Type, Body: raw}
		return out
	}
	return notes
}

// rekeyListElement is one element of an activity note's list as Postgres
// reads it (jsonb_array_elements_text, then jsonb_agg): a string is
// re-keyed, null stays null (nil), and a number or a boolean is read as its
// text and written as a string ("7", "true"; a number by its literal, so one
// written with an exponent is outside the rule). An array or an object is
// read as its compact text, which Postgres spells with its own spacing: no
// writer makes one.
func rekeyListElement(e json.RawMessage, ids map[string]string) *string {
	var s string
	switch {
	case string(e) == "null":
		return nil
	case json.Unmarshal(e, &s) == nil:
	default:
		s = string(e)
	}
	s = RekeyIDs(s, ids)
	return &s
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// noteText is a note body's bytes with the characters encoding/json escapes
// for HTML and for JavaScript ("<", ">", "&", U+2028, U+2029: \u003c,
// \u003e, \u0026, \u2028, \u2029) written as themselves, as Postgres's
// jsonb holds them: an id next to one is a token whichever store the body
// came from (memory keeps the bytes it was given, SQLite the escaped form
// its marshal writes). A backslash escaped by a backslash is not the start of
// an escape.
func noteText(body json.RawMessage) string {
	s := string(body)
	if !strings.Contains(s, "\\u") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			if s[i+1] == 'u' && i+6 <= len(s) {
				if c, ok := unescapedHTML[strings.ToLower(s[i+2:i+6])]; ok {
					b.WriteString(c)
					i += 5
					continue
				}
			}
			b.WriteByte(s[i])
			b.WriteByte(s[i+1])
			i++
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

var unescapedHTML = map[string]string{"003c": "<", "003e": ">", "0026": "&", "2028": "\u2028", "2029": "\u2029"}

// RekeyNotes is the notes of a copied step as a fork or an import writes
// them: every note whose body names an id the copy renames re-keyed with
// the same maps as the state and the entries (RekeyIDs, whole tokens), and
// no other note touched. ids is the agent ids (old to new) and bindingIDs
// the binding ids (old to new). The notes that name ids are the loop's
// ("loop.*": a call's id holds its actor's, a replayed call names its agent;
// approval, call and replay notes), arbor.bound (a binding's id, the address
// it watches, the actor it delivers to), arbor.closed (the actors a
// terminate closed) and arbor.activity (its lists:
// RekeyActivityNote); arbor.state names a hash (RekeyStateNote's), and
// arbor.summary, arbor.labels, arbor.no_progress, arbor.retry and a
// behavior's own notes name no id the kernel renames. A body is read with
// its HTML escapes as the characters (noteText); one that no id changes is
// the origin's bytes, one that does is written with the characters, as
// Postgres's jsonb holds them. Postgres's
// fork_session does the same in _fork_rekey_note. It shares notes when
// nothing changes.
func RekeyNotes(notes []Note, ids, bindingIDs map[string]string) []Note {
	out := RekeyActivityNote(notes, ids)
	var withBindings map[string]string
	for i, n := range out {
		var m map[string]string
		switch {
		case n.Type == NoteBound:
			if withBindings == nil {
				withBindings = make(map[string]string, len(ids)+len(bindingIDs))
				for k, v := range ids {
					withBindings[k] = v
				}
				for k, v := range bindingIDs {
					withBindings[k] = v
				}
			}
			m = withBindings
		case n.Type == NoteClosed, strings.HasPrefix(n.Type, LoopNotePrefix):
			m = ids
		default:
			continue
		}
		text := noteText(n.Body)
		rekeyed := RekeyIDs(text, m)
		if rekeyed == text {
			continue // no id changes: the origin's bytes, escapes and all
		}
		body := json.RawMessage(rekeyed)
		if &out[0] == &notes[0] {
			out = slices.Clone(notes)
		}
		out[i] = Note{Type: n.Type, Body: body}
	}
	return out
}

// InlineActivityNote is the note of an inline actor's step.
func InlineActivityNote() Note {
	body, _ := json.Marshal(ActivityNote{Inline: true})
	return Note{Type: NoteActivity, Body: body}
}

// ActivityNoteIn is the NoteActivity note among notes, and an internal error
// when there is none: a step written before the note existed, which no reader
// walks (a database from before the note is deleted, no backwards
// compatibility).
func ActivityNoteIn(notes []Note) (ActivityNote, error) {
	for _, n := range notes {
		if n.Type != NoteActivity {
			continue
		}
		var a ActivityNote
		if err := json.Unmarshal(n.Body, &a); err != nil {
			return ActivityNote{}, Internal("an arbor.activity note that does not decode", err)
		}
		return a, nil
	}
	return ActivityNote{}, Internal("a step without its arbor.activity note: a database from before the activity note, which is deleted, not read", nil)
}

// ActivityStep is what one step of an actor does to its activity (the busy
// rule's inputs, in the order the rule applies them): whether it is its
// turn's first step and that turn's epoch, whether it is final, the
// children whose reports it consumed, the calls its held-call notes record
// requested and settled, the reporting children it spawned, whether it sent
// itself a terminate, and whether it closed the actor.
type ActivityStep struct {
	// Calls are the function calls the step's entries record as its own.
	Calls []string
	// Results are the calls the step's entries record a result of.
	Results   []string
	Epoch     int64
	FirstStep bool
	Final     bool
	Reported  []string
	Held      []string
	Settled   []string
	Spawned   []string
	Closing   bool
	Closed    bool
}

// Step applies step x of agent: a turn's first step begins a new activity
// when the actor is idle (none yet, or the last one not open), then the
// step's facts in the walk's order. It says whether x began one.
func (s *ActivityState) Step(agent string, x ActivityStep) (began bool) {
	if x.FirstStep && (s.ID == "" || !s.Open()) {
		s.Begin(agent, x.Epoch, 0)
		began = true
	}
	s.Stepped(x.Final)
	for _, c := range x.Calls {
		s.Recorded(c)
	}
	for _, c := range x.Reported {
		s.Reported(c)
	}
	// A call is held only while it is pending, and results are applied after
	// the holds: no step holds a call and records its result. A held call is
	// journaled unanswered (a held call runs again, or is answered, only in
	// a later turn: loop/held.go, "A lost final step leaves the calls
	// unanswered"), and its answer's step carries the settling note and the
	// result, never a request for the same call.
	for _, c := range x.Held {
		if s.IsPending(c) {
			s.Hold(c)
		}
	}
	for _, c := range x.Settled {
		s.Settle(c)
	}
	for _, c := range x.Results {
		s.Resulted(c)
	}
	for _, c := range x.Spawned {
		s.Spawned(c)
	}
	if x.Closing {
		s.Closing = true
	}
	if x.Closed {
		s.Closed()
	}
	return began
}

// Crash applies a turn of agent that crashed at epoch: an idle actor's
// crash begins an activity (a turn that crashed before its first step).
func (s *ActivityState) Crash(agent string, epoch int64) {
	if s.ID == "" || !s.Open() {
		s.Begin(agent, epoch, 0)
	}
	s.CrashedTurn()
}

// Park applies a park of agent at epoch: an actor with no activity yet
// begins one.
func (s *ActivityState) Park(agent string, epoch int64) {
	if s.ID == "" {
		s.Begin(agent, epoch, 0)
	}
	s.Parked = true
}

// heldRequested and heldSettled are the held-call note kinds (the loop's
// notes of a step, LoopNoteKind) that hold a call and that settle one.
var (
	heldRequested = map[string]bool{LedgerEventCallRequested: true, LedgerEventApprovalRequested: true}
	heldSettled   = map[string]bool{LedgerEventApprovalGranted: true, LedgerEventApprovalDenied: true, LedgerEventApprovalTimedOut: true,
		LedgerEventCallAnswered: true, LedgerEventCallTimedOut: true}
)

// ActivityCalls is the calls a step's entries record as its own function
// calls and the calls they record a result of (a run tool's inner calls are
// none).
func ActivityCalls(entries json.RawMessage) (calls, results []string) {
	var items []Item
	_ = json.Unmarshal(entries, &items)
	for _, it := range items {
		switch {
		case it.Type == ItemFunctionCall && it.CallID != "":
			calls = append(calls, it.CallID)
		case it.Type == ItemFunctionCallResult && it.CallID != "":
			results = append(results, it.CallID)
		}
	}
	return calls, results
}

// HeldCalls is the calls a step's notes record held and settled, in order.
func HeldCalls(notes []Note) (held, settled []string) {
	for _, n := range notes {
		k, ok := LoopNoteKind(n.Type)
		if !ok || (!heldRequested[k] && !heldSettled[k]) {
			continue
		}
		var p struct {
			CallID string `json:"call_id"`
		}
		if json.Unmarshal(n.Body, &p) != nil || p.CallID == "" {
			continue
		}
		if heldRequested[k] {
			held = append(held, p.CallID)
		} else {
			settled = append(settled, p.CallID)
		}
	}
	return held, settled
}

// ActivityCommit is what applying a commit to an actor's activity needs
// beside the commit: who sent each consumed message that is a child's report
// or child event, and whether a spawned child reports (the session's
// manifest, ActivityReports).
type ActivityCommit struct {
	ReportFrom   func(seq int64) (child string, ok bool)
	ChildReports func(child Agent) bool
}

// ApplyCommit applies commit c of agent to s: the step's facts (its turn's
// first step, its finality, the reports it consumed, its held calls, the
// reporting children it spawned, a terminate to itself, its close), then the
// events it writes (a crash, a park, an unpark), in the order the commit
// writes its rows. The runtime applies it at every commit; a test fixture
// that writes a step itself, through coordtest.CommitStamped.
func (s *ActivityState) ApplyCommit(agent string, c StepCommit, in ActivityCommit) {
	x := ActivityStep{Epoch: c.Epoch, FirstStep: c.Step == 1, Final: c.Out.Done, Closed: c.Out.Status == AgentClosed}
	for _, seq := range c.Out.Consumed {
		if in.ReportFrom == nil {
			break
		}
		if child, ok := in.ReportFrom(seq); ok {
			x.Reported = append(x.Reported, child)
		}
	}
	x.Held, x.Settled = HeldCalls(c.Out.Notes)
	x.Calls, x.Results = ActivityCalls(c.Out.Recorded)
	for _, snd := range c.Out.Send {
		switch {
		case snd.Spawn != nil:
			if in.ChildReports == nil || in.ChildReports(snd.Spawn.Agent) {
				x.Spawned = append(x.Spawned, snd.Spawn.Agent.ID)
			}
		case string(snd.To) == agent && snd.Type == string(KindTerminate):
			x.Closing = true
		}
	}
	var events []ActivityEvent
	for _, snd := range c.Out.Send {
		if snd.To == ToNoOne {
			events = append(events, ActivityEventOf(snd.Type, snd.Body))
		}
	}
	s.Commit(agent, x, events)
}

// ActivityEvent is a published fact of a commit as the busy rule reads it:
// its kind, and for a turn_crashed record its payload.
type ActivityEvent struct {
	Kind  string
	Crash TurnCrashedPayload
}

// ActivityEventOf reads a published fact of kind with its body.
func ActivityEventOf(kind string, body json.RawMessage) ActivityEvent {
	ev := ActivityEvent{Kind: kind}
	if kind == LedgerEventTurnCrashed {
		// the node writes this payload itself (turnCrashed); a body that
		// does not parse reads as a marker's, applied after the step, the
		// rule before resume records were ordered
		_ = json.Unmarshal(body, &ev.Crash)
	}
	return ev
}

// CrashBeforeStep says a turn_crashed record applies before the step whose
// commit carries it: one recorded "resume" is written by the first commit of
// the turn that resumes the crashed one (its row follows the step's, as a
// commit's caused rows do), so it is the record of the turn that very step
// resumes and belongs before it. Applied after the step instead, a resumed
// turn whose first step is final would leave the actor idle and the crash
// would begin an activity of its own. ApplyCommit, the claim's rebuild
// (ReadActivity) and the Activity walk all order a commit's crash records by
// it.
func CrashBeforeStep(ev ActivityEvent) bool {
	return ev.Kind == LedgerEventTurnCrashed && ev.Crash.Recorded == CrashRecordedResume
}

// Commit applies one commit of agent: the crash records CrashBeforeStep puts
// before its step (each a crash of the turn the step resumes, at that turn's
// epoch), then the step x, then its other published facts.
func (s *ActivityState) Commit(agent string, x ActivityStep, events []ActivityEvent) {
	for _, ev := range events {
		if CrashBeforeStep(ev) {
			s.Crash(agent, ev.Crash.Epoch)
		}
	}
	s.Step(agent, x)
	for _, ev := range events {
		if !CrashBeforeStep(ev) {
			s.Event(agent, x.Epoch, ev.Kind)
		}
	}
}

// Event applies an event agent's commit at epoch writes.
func (s *ActivityState) Event(agent string, epoch int64, kind string) {
	switch kind {
	case LedgerEventTurnCrashed:
		s.Crash(agent, epoch)
	case LedgerEventPark:
		s.Park(agent, epoch)
	case LedgerEventUnpark:
		s.Parked = false
	}
}

// ActivityInline says a is told inline in the Activity view (its
// definition's instances never report: they only serve calls) by the
// session's manifest; such an actor has no activity of its own.
func ActivityInline(man *Manifest, a Agent) bool {
	if man == nil {
		return false
	}
	def, ok := man.Agents[a.Template()]
	return ok && !def.Reports()
}

// ActivityReports says a spawned child owes its parent a report: its
// definition's instances report, or the manifest does not name it.
func ActivityReports(man *Manifest, child Agent) bool {
	if man == nil {
		return true
	}
	def, ok := man.Agents[child.Template()]
	return !ok || def.Reports()
}

// ActivityReader is what ReadActivity reads: an actor's own ledger.
type ActivityReader interface {
	ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]ActorEntry, error)
}

// activityPage is how many entries of an actor's own ledger ReadActivity
// takes at a time.
const activityPage = 64

// ReadActivity is agent's activity after its newest step: what that step's
// note says (ActivityNoteOf: everything the busy rule reads), whether the
// activity is open or over, so a claim reads one page of the actor's own
// ledger however long its activity has been open. A newest step without its
// note is an internal error (ActivityNoteIn).
func ReadActivity(ctx context.Context, r ActivityReader, sessionID, agentID string) (*ActivityState, error) {
	from := int64(0)
	for {
		page, err := r.ActorLedger(ctx, sessionID, agentID, from, activityPage, true)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return &ActivityState{}, nil // no step yet: before its first activity
		}
		for _, e := range page {
			if e.Kind != ActorRecorded || e.Recorded == nil {
				continue
			}
			n, err := ActivityNoteIn(e.Recorded.Notes)
			if err != nil {
				return nil, err
			}
			if n.Inline {
				return &ActivityState{}, nil
			}
			return ActivityStateOfNote(agentID, n), nil
		}
		from = page[len(page)-1].Index - 1
		if from < 1 {
			return &ActivityState{}, nil
		}
	}
}

// RekeyStateNote is notes with the hashes an arbor.state note names (its
// sha256 and its before) renamed by hashes (old hash to the hash of the
// document re-keyed to a fork's ids): a fork re-keys its actors' states, so
// the note of a step it copies names the document the fork keeps, never the
// origin's. Every other note is as it was; notes are shared when nothing
// changes, and an empty hashes changes nothing. Postgres's fork_session does
// the same in _fork_rekey_state_note.
func RekeyStateNote(notes []Note, hashes map[string]string) []Note {
	if len(hashes) == 0 {
		return notes
	}
	for i, n := range notes {
		if n.Type != NoteState {
			continue
		}
		var b struct {
			SHA256 string `json:"sha256"`
			Before string `json:"before,omitempty"`
		}
		if json.Unmarshal(n.Body, &b) != nil || b.SHA256 == "" {
			return notes
		}
		nsha, nbefore := b.SHA256, b.Before
		if h, ok := hashes[nsha]; ok {
			nsha = h
		}
		if h, ok := hashes[nbefore]; ok {
			nbefore = h
		}
		if nsha == b.SHA256 && nbefore == b.Before {
			return notes
		}
		b.SHA256, b.Before = nsha, nbefore
		body, _ := json.Marshal(b)
		out := slices.Clone(notes)
		out[i] = Note{Type: n.Type, Body: body}
		return out
	}
	return notes
}
