package usecase

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"time"

	"github.com/loaapp/arbor/domain"
)

// view/ledger (docs/2026-11-08-design-console-views.md §6.1 "Session Ledger"): the session's
// steps paged from now backwards, one row a step with what it consumed,
// called and sent, its marks and its cost, numbered across the session;
// the actors as lanes; the grade windows on the session. One read of the
// session and one of the ledger's window per page, and the quality
// module's grades through the hook the root hands it. A ledger reader's
// (domain.Caller.ReadsLedger), as the ledger read is.
//
// Paging: a page is Limit steps, counted across the session (the step
// read's numbering), ending before the step BeforeStep (0: the newest
// steps); a page is whole writes (LedgerEntry.ForkPoint), so a step is
// never split from what it consumed and sent: from the write after the
// one holding the step before the page's first (the session's opening on
// the page holding the first step, which is the last) to the write holding
// its last step (on the newest page, to the head). A node's ledger
// positions are one sequence across its sessions, so a session's are
// sparse and no window of positions says how many steps it holds: the
// page reads the session's ledger from its start, counting steps, as the
// step read does (stepPage).

// DefaultLedgerViewLimit is the steps a page holds when the query names
// none.
const DefaultLedgerViewLimit = 200

// LedgerViewQuery selects a page of view/ledger: Limit steps (0:
// DefaultLedgerViewLimit; at most 1000) before the session step
// BeforeStep (0: the newest); with After, a forward read: the steps whose
// writes reach past the ledger position After (S17; ledgerForward); with
// AroundStep, the page that holds that session step near its middle (S16).
// The three are one cursor each, never two.
type LedgerViewQuery struct {
	BeforeStep int64
	After      *int64
	AroundStep *int64
	Limit      int
	// State is the print of the page's cursor (newer.state; with After
	// alone), AtLeast a ledger position the caller expects the view to
	// hold (the seq its own write got back): a book the floor holds behind
	// it is not served
	State   string
	AtLeast *int64
}

// LedgerGrade is a grade window on the session, as the quality module
// keeps it: the eval and its version, the slice's positions and actors,
// the grade and the eval's threshold.
type LedgerGrade struct {
	Eval      string   `json:"eval"`
	Version   int      `json:"version"`
	Actors    []string `json:"actors,omitempty"`
	FromPos   int64    `json:"from_pos"`
	ToPos     int64    `json:"to_pos"`
	FromStep  int64    `json:"from_step,omitempty"` // the session step at from_pos, when this page holds it
	ToStep    int64    `json:"to_step,omitempty"`
	Value     *float64 `json:"value"`
	Threshold *float64 `json:"threshold,omitempty"`
	// ID is the grade's key in the quality module (its session, version,
	// window start and source), Source the component that took it, At when
	// it was made (V14)
	ID     string             `json:"id,omitempty"`
	Source *LedgerGradeSource `json:"source,omitempty"`
	At     time.Time          `json:"at,omitzero"`
}

// LedgerGradeSource is the component that took a grade, as the quality
// module names it: on_demand, a run (its id and kind), a probe, a monitor.
type LedgerGradeSource struct {
	Kind    string `json:"kind"`
	Run     string `json:"run,omitempty"`
	RunKind string `json:"run_kind,omitempty"`
	Probe   string `json:"probe,omitempty"`
	Monitor string `json:"monitor,omitempty"`
}

// LedgerActor is one actor as a lane: its kind, whether it is instanced,
// when it was created and closed, and the steps of the session that
// spawned it and that it closed at when this page holds them.
type LedgerActor struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
	Instanced   bool       `json:"instanced"`
	ParentID    string     `json:"parent_id,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
	SpawnedStep int64      `json:"spawned_step,omitempty"`
	ClosedStep  int64      `json:"closed_step,omitempty"`
}

// LedgerConsumed is one message a step consumed: its kind and seq, who
// sent it ("" the outside) with the speaker, and the session step that
// sent it when this page holds that step.
type LedgerConsumed struct {
	Kind      string         `json:"kind"`
	Seq       int64          `json:"seq"`
	FromAgent string         `json:"from_agent,omitempty"`
	Speaker   *LedgerSpeaker `json:"speaker,omitempty"`
	FromStep  int64          `json:"from_step,omitempty"`
	// Answers is the held call the message answered (a client event's
	// call_answer), or the join a child's report answered (S13).
	Answers string `json:"answers,omitempty"`
	// Preview is the message in short (ledger_preview.go): its text, else
	// its payload as compact JSON, cut to PreviewMax characters.
	Preview string `json:"preview,omitempty"`
}

// LedgerSpeaker is who said a message: the participant and its role, and
// its name when it gave one.
type LedgerSpeaker struct {
	domain.Speaker
	Name string `json:"name,omitempty"`
}

// LedgerCall is a tool call a step recorded and where it stands: done,
// held, approved, denied, answered, failed; Open while it waits on a
// human now.
type LedgerCall struct {
	Tool   string `json:"tool"`
	CallID string `json:"call_id"`
	State  string `json:"state"`
	Open   bool   `json:"open,omitempty"`
	// ArgsPreview is the call's arguments in short; ResultPreview its
	// result in short when this page holds it (on this row or a later row
	// of its actor's), Error instead when the result is a failure
	// ({"error": ...}), DurationMS how long the call took when the loop
	// recorded it (ledger_preview.go).
	ArgsPreview   string `json:"args_preview,omitempty"`
	ResultPreview string `json:"result_preview,omitempty"`
	DurationMS    *int64 `json:"duration_ms,omitempty"`
	Error         string `json:"error,omitempty"`
	// ResultStep is the session step that recorded the result, when the
	// page holds it: a call answered in a later step reads done (S5).
	ResultStep int64 `json:"result_step,omitempty"`
}

// LedgerResult is a call's result a step recorded: its call and tool, and
// in short (when the caller reads the row whole) what it returned, or its
// error when it failed, and how long the call took when the loop recorded
// it.
type LedgerResult struct {
	CallID     string `json:"call_id"`
	Tool       string `json:"tool"`
	Preview    string `json:"preview,omitempty"`
	Error      string `json:"error,omitempty"`
	DurationMS *int64 `json:"duration_ms,omitempty"`
}

// LedgerSent is one thing a step sent: a message to an actor (ToAgent), an
// outbox entry (ToAgent "": the outside), or a spawn (Spawn, ToAgent the
// child); Via a peer send's address (@root:<def>); DeliverAt a message's
// due time when it is later than its sending (a timer, a scheduled send).
type LedgerSent struct {
	Kind      string     `json:"kind"`
	Pos       int64      `json:"pos"`
	ToAgent   string     `json:"to_agent,omitempty"`
	Outbox    bool       `json:"outbox,omitempty"`
	Spawn     bool       `json:"spawn,omitempty"`
	Via       string     `json:"via,omitempty"`
	DeliverAt *time.Time `json:"deliver_at,omitempty"`
	// Preview is what was sent in short (ledger_preview.go).
	Preview string `json:"preview,omitempty"`
}

// LedgerWithdrawn is one pending message a step withdrew: its kind, its
// seq and the position of the withdrawal, the session step that sent it
// when this page holds that step, and in short what it was.
type LedgerWithdrawn struct {
	Kind     string `json:"kind"`
	Seq      int64  `json:"seq"`
	Pos      int64  `json:"pos"`
	FromStep int64  `json:"from_step,omitempty"`
	Preview  string `json:"preview,omitempty"`
}

// LedgerMark is one of a step's marks: held, failed, park, cap, refusal,
// spawn; Detail the event's kind; Open while it still waits on a human.
type LedgerMark struct {
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
	Open   bool   `json:"open,omitempty"`
	// CallID is a held mark's call: the step that staged its hold, or the
	// step whose call it is.
	CallID string `json:"call_id,omitempty"`
	// ServedBy is the actor a held call waits on, when its hold names one
	// of the session's actors as its correlation (a ws_ call's workspace,
	// the one actor that may answer it).
	ServedBy string `json:"served_by,omitempty"`
}

// LedgerWoke is what woke a turn, on its first step: a message (FromAgent
// its sender, "" the outside), an answer to a held call (CallID, Tool), a
// timer (a wake; CallID a held call's timeout), the boot, a stop (a
// terminate). Read off the messages the step consumed.
type LedgerWoke struct {
	Kind      string `json:"kind"`
	CallID    string `json:"call_id,omitempty"`
	Tool      string `json:"tool,omitempty"`
	FromAgent string `json:"from_agent,omitempty"`
	// Serves is, on a serving actor's turn, the hold it serves: the call
	// and the asker's step that sent it (S13).
	Serves *LedgerServes `json:"serves,omitempty"`
}

// LedgerRow is one step of view/ledger.
type LedgerRow struct {
	SessionStep int64     `json:"session_step"`
	Pos         int64     `json:"pos"`
	At          time.Time `json:"at"`
	Agent       string    `json:"agent"`
	Actor       string    `json:"actor"`
	Epoch       int64     `json:"epoch"`
	Step        int       `json:"step"`
	Final       bool      `json:"final"`
	// Kind is the step in one word: failed, parked, refused, held,
	// spawned, replied (an outbox entry), sent, called, consumed.
	Kind string `json:"kind"`
	// Summary is the step's own one-line summary, its behavior's
	// (domain.NoteSummary, ctx.summary), when it wrote one and the caller
	// reads the row whole.
	Summary string `json:"summary,omitempty"`
	// Woke is what woke the turn, on its first step; nil on every other
	// step, and on a first step that consumed nothing.
	Woke     *LedgerWoke      `json:"woke,omitempty"`
	Consumed []LedgerConsumed `json:"consumed"`
	Calls    []LedgerCall     `json:"calls"`
	// Results is the call results the step recorded (its items'
	// function_call_result), whichever row made the call: a loop's tool
	// runs land in the step after the model's.
	Results []LedgerResult `json:"results"`
	Sent    []LedgerSent   `json:"sent"`
	// Withdrawn is the pending messages the step took back (Step.Withdraw:
	// a timer it no longer wants, a held call's timeout once answered),
	// each never delivered; empty when it withdrew none.
	Withdrawn []LedgerWithdrawn `json:"withdrawn"`
	Marks     []LedgerMark      `json:"marks"`
	// Notes is the step's notes' types (the behavior's records).
	Notes      []string `json:"notes"`
	CostMicros int64    `json:"cost_micros"`
	// Model is the step's model call in short, when it made one: its
	// provider, model, text, the tools it asked for, its tokens.
	Model *LedgerModel `json:"model,omitempty"`
	// What the step did, as its commit recorded it, read off the row and
	// its write (never by reading the session): Changed says it changed
	// its actor's state (its arbor.state note's hashes, domain.StateChangeOf),
	// Bound the bindings it wrote (its arbor.bound note, domain.BoundOf),
	// Remembered the memory notes it wrote or deleted (the memory.note
	// facts of its calls, in its write: key, op and scope, never the
	// text), Closed that its write closed its actor (the actor row's
	// close position, Agent.ClosedPos, is in it).
	Changed    bool               `json:"changed"`
	Bound      []domain.Bound     `json:"bound"`
	Remembered []LedgerRemembered `json:"remembered"`
	Closed     bool               `json:"closed"`
	// ActedFor is the subjects the step's calls acted for
	// (domain.ActedForOf, S2).
	ActedFor []string `json:"acted_for"`
	// ForkPoint says the step's write ended at a fork point, ForkAt that
	// position (what POST …/fork takes as at).
	ForkPoint bool  `json:"fork_point"`
	ForkAt    int64 `json:"fork_at,omitempty"`
	// Activity is the act of view/activity that tells the step: its
	// activity and the act's index (absent for a step of a quiet run); a
	// served call's rows name the asker's activity and its asked act.
	Activity *RowActivity `json:"activity,omitempty"`
}

// LedgerRemembered is a memory note a step wrote or deleted: its key, the
// op (remember, forget) and its scope.
type LedgerRemembered struct {
	Key   string `json:"key"`
	Op    string `json:"op"`
	Scope string `json:"scope"`
}

// memoryNoteFact is the memory module's fact of a note written or deleted
// (memory.FactNote: the module's name for it, which usecase does not
// import).
const memoryNoteFact = "memory.note"

// LedgerNext is the next page's cursor: the session step the older page
// ends before (the first step of this one).
type LedgerNext struct {
	BeforeStep int64 `json:"before_step"`
}

// LedgerNewer is the cursor of a forward read (?after=): After the ledger
// position the read saw to (on the newest page and a forward read with
// nothing held back, the session's head as read; on an older page the end
// of its last write), in the number space of the ledger follow's frame
// ids; More says steps lie past After (a forward read held writes back
// past its limit, an older page has newer steps), so a read from After
// has more.
//
// State is the print of the state the view was overlaid with beside the
// ledger (decision 9 of docs/2026-11-13-design-activity-assembler.md): opaque, sent
// back with After (?after=&state=); a forward read whose state is not the
// one it serves also resends what the overlay touches. Under the books'
// floor it is the held book's, never the read's in hand.
type LedgerNewer struct {
	After int64  `json:"after"`
	State string `json:"state"`
	More  bool   `json:"more,omitempty"`
}

// SessionLedgerView is view/ledger.
type SessionLedgerView struct {
	AsOf time.Time `json:"as_of"`
	// Served is which path served this read (ViewServed: a hint about the
	// cost of the next read, never needed to read correctly)
	Served ViewServed     `json:"served"`
	Head   SessionHead    `json:"head"`
	Labels []SessionLabel `json:"labels"`
	Steps  SessionSteps   `json:"steps"`
	Actors []LedgerActor  `json:"actors"`
	Rows   []LedgerRow    `json:"rows"` // oldest first within the page
	// Turns is the turns the page's rows are steps of, whole wherever they
	// fall (S11): view/activity's turn summaries.
	Turns  []LedgerTurn  `json:"turns"`
	Grades []LedgerGrade `json:"grades"`
	Next   *LedgerNext   `json:"next,omitempty"`
	Newer  *LedgerNewer  `json:"newer,omitempty"`
	// Window is present when the read was cut to the newest rows of a
	// session longer than the cold read's cap (DefaultLedgerColdCap); nil
	// for every session within it.
	Window *LedgerWindow `json:"window,omitempty"`
}

// LedgerWindow says a cold read of a long session loaded only the
// session's newest rows (see SessionViews.LedgerCap).
type LedgerWindow struct {
	// FromPos is the position of the first row loaded; the ledger before it
	// is not in this view.
	FromPos int64 `json:"from_pos"`
	// FromStep is the session step of the window's first step.
	FromStep int64 `json:"from_step"`
	// Relative says the session steps are counted from FromStep = 1, not
	// from the session's own count (a fork, or a meter that does not hold
	// the window's steps).
	Relative bool `json:"relative,omitempty"`
	// Rows is how many ledger rows the read loaded.
	Rows int `json:"rows"`
}

// Ledger runs view/ledger for the caller, resolved against the session.
func (u SessionViews) Ledger(ctx context.Context, c domain.Caller, q LedgerViewQuery) (SessionLedgerView, error) {
	if q.Limit < 0 || q.Limit > 1000 {
		return SessionLedgerView{}, domain.Invalid("limit out of range", domain.FieldDetail("limit", "range", "0..1000"))
	}
	if q.BeforeStep < 0 {
		return SessionLedgerView{}, domain.Invalid("before_step is a session step", domain.FieldDetail("before_step", "range", "1.."))
	}
	if q.After != nil && *q.After < 0 {
		return SessionLedgerView{}, domain.Invalid("after is a ledger position", domain.FieldDetail("after", "range", "0.."))
	}
	if q.AroundStep != nil && (q.BeforeStep != 0 || q.After != nil) {
		return SessionLedgerView{}, domain.Invalid("around_step, after and before_step are three cursors: give one", domain.FieldDetail("around_step", "exclusive", "before_step, after"))
	}
	if q.After != nil && q.BeforeStep != 0 {
		return SessionLedgerView{}, domain.Invalid("after and before_step are two cursors: give one", domain.FieldDetail("after", "exclusive", "before_step"))
	}
	if err := viewCursor(q.After, q.State, q.AtLeast); err != nil {
		return SessionLedgerView{}, err
	}
	if q.Limit == 0 {
		q.Limit = DefaultLedgerViewLimit
	}
	if u.Get == nil || u.ReadLedger == nil {
		return SessionLedgerView{}, domain.New("unavailable.views", "this node serves no session views")
	}
	r, err := u.journal(ctx, c)
	if err != nil {
		return SessionLedgerView{}, err
	}
	// the whole ledger, read once: the page is cut from it, and the
	// activities that link each row to its act are assembled over it; a
	// cold read of a session past the cap reads its newest rows alone
	var all []domain.LedgerEntry
	var book *activityBook
	var win *LedgerWindow
	var off int64 // the session steps before the window's first
	var aroundAbs int64
	if q.AroundStep != nil {
		aroundAbs = *q.AroundStep // the session's own number, for a refusal
	}
	if u.coldPastCap(r) {
		if all, book, win, err = u.ledgerWindow(ctx, c, &r); err != nil {
			return SessionLedgerView{}, err
		}
		if !win.Relative {
			off = win.FromStep - 1
		}
		if q.After != nil {
			// a forward read after a windowed page is read from the window
			// alone: an after older than the window is served from the
			// window's start (the rows between are not in this view, and
			// window.from_pos says so)
			if *q.After < win.FromPos-1 {
				a := win.FromPos - 1
				q.After = &a
			}
		}
		if q.BeforeStep != 0 {
			q.BeforeStep = max(q.BeforeStep-off, 1)
		}
		if q.AroundStep != nil {
			// a step before the window is not in this view: refused, by the
			// session's own number; a step in it is counted from the window
			n := *q.AroundStep
			if n > off {
				n -= off
			} else if off > 0 {
				return SessionLedgerView{}, domain.NotFound("step", strconv.FormatInt(*q.AroundStep, 10))
			}
			q.AroundStep = &n
		}
	} else if all, book, r, err = u.ledgerBook(ctx, c, r, true, atLeastOf(q.AtLeast), nil); err != nil {
		return SessionLedgerView{}, err
	}
	if q.After != nil {
		out, err := u.ledgerForward(ctx, r, all, book, *q.After, q.State, q.Limit, off)
		out.Window = win
		out.Served = book.served // the path that made this read's book, set outside the view's content
		return out, err
	}
	// the session's steps: one row of the book each (what countSteps(all) counts)
	total := int64(len(book.rows))
	if q.AroundStep != nil {
		abs := aroundAbs
		// the page holding the step, the step near its middle: a page
		// before a step past it, never past the head, full from the start
		// (the steps in hand: the caller's, as before_step counts them)
		n := *q.AroundStep
		if n < 1 || n > total {
			return SessionLedgerView{}, domain.NotFound("step", strconv.FormatInt(abs, 10))
		}
		q.BeforeStep = max(n+int64(q.Limit/2)+1, int64(q.Limit)+1)
		if q.BeforeStep > total {
			q.BeforeStep = 0 // the newest page
		}
	}
	var pg stepPageRead
	if q.BeforeStep != 1 && (q.BeforeStep == 0 || q.BeforeStep > total) {
		// the newest page: cut from the end of the ledger in hand, costing
		// the page and not the session
		pg = newestStepPage(all, total, q.Limit)
	} else if pg, err = u.inMemory(all).stepPage(ctx, c, q.BeforeStep, q.Limit); err != nil {
		return SessionLedgerView{}, err
	}
	rows := pg.rows
	out := SessionLedgerView{AsOf: r.now, Head: r.head(), Labels: r.labels(), Steps: SessionSteps{Count: r.get.Session.Meter.Get(domain.CounterSteps)},
		Rows: []LedgerRow{}, Turns: []LedgerTurn{}, Grades: []LedgerGrade{}}
	steps := numberSteps(rows, pg.last+off)
	out.Rows = r.ledgerRows(rows, steps)
	book.linkRowsAt(out.Rows, off)
	fillSpeakers(out.Rows, all, r.get.Session.Participants)
	out.Turns = book.turnsOf(out.Rows, r.byID, nil)
	for i := range out.Turns {
		out.Turns[i].FirstStep += off
		out.Turns[i].LastStep += off
	}
	out.Actors = r.lanes(rows, steps)
	out.Next = pg.next()
	if out.Next != nil {
		out.Next.BeforeStep += off
	}
	out.Window = win
	if out.Grades, err = u.ledgerGrades(ctx, r, rows, steps); err != nil {
		return SessionLedgerView{}, err
	}
	state := viewState(r.print, out.Grades)
	switch {
	case pg.last == total:
		// the newest page: the head as read, to follow from
		out.Newer = &LedgerNewer{After: r.seenTo(all), State: state}
	case len(rows) > 0:
		out.Newer = &LedgerNewer{After: rows[len(rows)-1].Pos, State: state, More: true} // an older page: steps past it
	}
	out.Served = book.served
	return out, nil
}

// inMemory is u reading its ledger from rows, a read already made.
func (u SessionViews) inMemory(rows []domain.LedgerEntry) SessionViews {
	u.ReadLedger = func(_ context.Context, _ domain.Caller, q ReadLedgerQuery) (ReadLedgerResult, error) {
		out := ReadLedgerResult{Entries: []domain.LedgerEntry{}}
		for _, e := range rows {
			if e.Pos > q.AfterPos && len(out.Entries) < q.Limit {
				out.Entries = append(out.Entries, e)
			}
		}
		return out, nil
	}
	return u
}

// fillSpeakers gives a consumed message whose row did not carry its
// speaker the speaker of its message row, wherever in the ledger that is
// (all is in position order: the row is found by its position).
func fillSpeakers(rows []LedgerRow, all []domain.LedgerEntry, people []domain.Participant) {
	for i := range rows {
		for j, c := range rows[i].Consumed {
			if c.Speaker != nil {
				continue
			}
			var sp *domain.Speaker
			if k := sort.Search(len(all), func(k int) bool { return all[k].Pos >= c.Seq }); k < len(all) && all[k].Pos == c.Seq && all[k].Entry == "message" {
				sp = all[k].Speaker
			}
			rows[i].Consumed[j].Speaker = speakerOf(sp, people)
		}
	}
}

// speakerOf is a speaker with the participant's name.
func speakerOf(s *domain.Speaker, people []domain.Participant) *LedgerSpeaker {
	if s == nil {
		return nil
	}
	out := &LedgerSpeaker{Speaker: *s}
	for _, p := range people {
		if p.ID == s.Participant {
			out.Name = p.Name
		}
	}
	return out
}

// LedgerTurn is one turn of view/ledger's page: its actor, the activity it
// belongs to, and its summary (view/activity's).
type LedgerTurn struct {
	Agent    string `json:"agent"`
	Actor    string `json:"actor"`
	Activity string `json:"activity,omitempty"`
	ActivityTurn
}

// turnsOf is the turns rows are steps of, in the order they began.
func (b *activityBook) turnsOf(rows []LedgerRow, byID map[string]domain.Agent, also map[turnKey]bool) []LedgerTurn {
	on := map[turnKey]bool{}
	var keys []turnKey
	add := func(k turnKey) {
		if _, ok := b.turnIndex(k); ok && !on[k] {
			on[k] = true
			keys = append(keys, k)
		}
	}
	for k := range also {
		add(k)
	}
	for _, r := range rows {
		add(turnKey{r.Agent, r.Epoch})
	}
	// in the order they began: what the rows name, not every turn
	order := func(k turnKey) int { i, _ := b.turnIndex(k); return i }
	sort.Slice(keys, func(i, j int) bool { return order(keys[i]) < order(keys[j]) })
	out := []LedgerTurn{}
	for _, k := range keys {
		t := b.turn(k)
		out = append(out, LedgerTurn{Agent: k.agent, Actor: byID[k.agent].DisplayName(), Activity: t.activity, ActivityTurn: t.ActivityTurn})
	}
	return out
}

// linkRows sets each row's link to the act that tells it (§6 "A ledger
// row links to its act").
func (b *activityBook) linkRows(rows []LedgerRow) { b.linkRowsAt(rows, 0) }

// linkRowsAt is linkRows for rows numbered off steps past the book's: a
// windowed read's book numbers its steps from 1, its rows from off+1.
func (b *activityBook) linkRowsAt(rows []LedgerRow, off int64) {
	for i := range rows {
		if l, ok := b.linkOf(rows[i].SessionStep - off); ok {
			l := l
			rows[i].Activity = &l
		}
		if s, ok := b.servesOf(rows[i].SessionStep - off); ok && rows[i].Woke != nil {
			s := s
			if s.Step > 0 {
				s.Step += off
			}
			rows[i].Woke.Serves = &s
		}
		for j, c := range rows[i].Consumed {
			if call, ok := b.joinOf(c.Seq); ok && c.Answers == "" {
				rows[i].Consumed[j].Answers = call
			}
		}
	}
}

// stepPageRead is a page of the session's ledger in steps: its rows, the
// session step of its first and last step (first > last: it holds none).
type stepPageRead struct {
	rows        []domain.LedgerEntry
	first, last int64
}

// next is the cursor of the page before p: absent when p holds the first
// step (or none).
func (p stepPageRead) next() *LedgerNext {
	if p.first <= 1 || p.first > p.last {
		return nil
	}
	return &LedgerNext{BeforeStep: p.first}
}

// stepPage reads the page of limit steps before the session step before
// (0, or past the last: the newest), whole writes, reading the session's
// ledger from its start and counting its steps; it keeps no more of it
// than the page's writes (a write holds one step at most, a commit's, or
// none: the session's opening, a post from outside).
func (u SessionViews) stepPage(ctx context.Context, c domain.Caller, before int64, limit int) (stepPageRead, error) {
	type write struct {
		rows  []domain.LedgerEntry
		steps int64
	}
	var kept []write
	var held, dropped int64 // the steps the kept writes hold; those before them
	var cur write
	done := false
	push := func(w write) {
		kept, held = append(kept, w), held+w.steps
		// drop the oldest write while the page is full without it: one
		// with a step when the rest hold limit steps, one without (what
		// came before a step: its message from outside) only when the rest
		// hold more, so it stays with the step that follows it
		for len(kept) > 1 {
			rest := held - kept[0].steps
			if (kept[0].steps > 0 && rest >= int64(limit)) || (kept[0].steps == 0 && rest > int64(limit)) {
				dropped += kept[0].steps
				held = rest
				kept = kept[1:]
				continue
			}
			break
		}
	}
	if before == 1 {
		return stepPageRead{first: 1}, nil // nothing is before the first step
	}
	var pos int64
	for !done {
		page, err := u.ReadLedger(ctx, c, ReadLedgerQuery{AfterPos: pos, Limit: stepScanPage})
		if err != nil {
			return stepPageRead{}, err
		}
		for _, e := range page.Entries {
			pos = e.Pos
			if e.Entry == domain.EntryStep && e.Step != nil {
				if before > 0 && dropped+held+cur.steps+1 >= before {
					done = true // the page ends before this step's write
					break
				}
				cur.steps++
			}
			cur.rows = append(cur.rows, e)
			if e.ForkPoint {
				push(cur)
				cur = write{}
			}
		}
		if len(page.Entries) < stepScanPage {
			break
		}
	}
	if len(cur.rows) > 0 && !done {
		push(cur) // the head's rows past the last write's end
	}
	if done {
		// the writes after the page's last step belong to the step after it
		for len(kept) > 0 && kept[len(kept)-1].steps == 0 && held > 0 {
			kept = kept[:len(kept)-1]
		}
	}
	out := stepPageRead{first: dropped + 1, last: dropped + held}
	for _, w := range kept {
		out.rows = append(out.rows, w.rows...)
	}
	return out, nil
}

// newestStepPage is stepPage's newest page (before 0, or past the last
// step) cut from a ledger in hand, whose steps number total: the writes
// from the end, each kept until the newer ones hold the page's limit (the
// drop rule of stepPage, which reads from the start and keeps the same
// writes), so it walks the page's rows and not the session's.
func newestStepPage(all []domain.LedgerEntry, total int64, limit int) stepPageRead {
	var held int64 // the steps of the newer writes, all kept
	start := 0
	for end := len(all); end > 0; {
		// the write whose last row is end-1 (its fork point, or the head's
		// last row), back to the row after the fork point before it
		from, steps := end, int64(0)
		for from > 0 && (from == end || !all[from-1].ForkPoint) {
			from--
			if all[from].Entry == domain.EntryStep && all[from].Step != nil {
				steps++
			}
		}
		if (steps > 0 && held >= int64(limit)) || (steps == 0 && held > int64(limit)) {
			start = end // this write is dropped, and every one before it
			break
		}
		held += steps
		end = from
	}
	return stepPageRead{rows: all[start:], first: total - held + 1, last: total}
}

// window is the ledger rows before before, at most limit of them, cut at
// a write's end when the window may begin inside one (a write longer
// than the window is kept whole as far as it reaches).
func (u SessionViews) window(ctx context.Context, c domain.Caller, before int64, limit int) ([]domain.LedgerEntry, error) {
	from := max(before-1-int64(limit), 0)
	page, err := u.ReadLedger(ctx, c, ReadLedgerQuery{AfterPos: from, Limit: limit})
	if err != nil {
		return nil, err
	}
	var rows []domain.LedgerEntry
	for _, e := range page.Entries {
		if e.Pos < before {
			rows = append(rows, e)
		}
	}
	if from > 0 {
		for i, e := range rows {
			if e.ForkPoint && i < len(rows)-1 {
				return rows[i+1:], nil
			}
		}
	}
	return rows, nil
}

// journal is the session read for a ledger reader's view: refused for
// anyone else, as the ledger read is.
func (u SessionViews) journal(ctx context.Context, c domain.Caller) (sessionRead, error) {
	r := sessionRead{now: u.Clock.Now(), c: c, env: u.Env}
	var err error
	if r.get, err = u.Get(ctx, c); err != nil {
		return r, err
	}
	if !c.Against(r.get.Session).ReadsLedger() {
		return r, c.Refuse("the session's journal is an operator's read, or a role's granted ledger.read")
	}
	r.byID = make(map[string]domain.Agent, len(r.get.Agents))
	for _, a := range r.get.Agents {
		r.byID[a.ID] = a
	}
	if m, err := domain.ManifestOf(r.get.Session); err == nil {
		r.manif, r.hasMan = m, true
	}
	return r, nil
}

// numberSteps numbers rows' steps across the session: the newest is n,
// each before it one less.
func numberSteps(rows []domain.LedgerEntry, n int64) map[int64]int64 {
	out := map[int64]int64{}
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Entry == domain.EntryStep {
			out[rows[i].Pos] = n
			n--
		}
	}
	return out
}

// stepAt is the session step of the newest step at or before pos on the
// page (0: the page holds none).
func stepAt(rows []domain.LedgerEntry, steps map[int64]int64, pos int64) int64 {
	var at int64
	for _, e := range rows {
		if e.Pos > pos {
			break
		}
		if e.Entry == domain.EntryStep {
			at = steps[e.Pos]
		}
	}
	return at
}

// callStates is what the page's events say of each call: held, then
// approved, denied, answered or failed.
var callStates = map[string]string{
	domain.LedgerEventCallRequested: "held", domain.LedgerEventApprovalRequested: "held",
	domain.LedgerEventApprovalGranted: "approved", domain.LedgerEventApprovalDenied: "denied",
	domain.LedgerEventCallAnswered: "answered", domain.LedgerEventCallTimedOut: "failed", domain.LedgerEventApprovalTimedOut: "failed",
}

func callIDOf(payload json.RawMessage) string {
	var p struct {
		CallID string `json:"call_id"`
	}
	_ = json.Unmarshal(payload, &p)
	return p.CallID
}

// ledgerRows is one row per step of rows: the processed rows of its write
// before it, and what follows it in its write.
func (r sessionRead) ledgerRows(rows []domain.LedgerEntry, steps map[int64]int64) []LedgerRow {
	sentBy := map[int64]int64{} // a message's position -> the session step that sent it
	// a message's speaker, by its position: the row that consumed it does
	// not carry it
	speakers := map[int64]*domain.Speaker{}
	states := map[string]string{}
	asked := map[string]string{} // a held call -> the kind of its hold's request
	held := map[string]bool{}
	for _, a := range r.get.Agents {
		for _, h := range domain.Shown(a).Held {
			held[h.CallID] = true
		}
	}
	out := []LedgerRow{}
	// what the caller reads whole: a row of an actor its read filter does
	// not reach carries no preview (ledger_preview.go)
	f := r.c.ReadFilter(r.get.Agents)
	shows := func(agent string) bool { return f.Whole() && f.Reaches(agent) }
	results := map[string]domain.Item{} // <agent> <call id> -> the result an item of its step recorded
	resultStep := map[string]int64{}    // <agent> <call id> -> the session step that recorded it
	tools := map[string]string{}        // a call id -> its tool, from the rows before
	var cur *LedgerRow
	var pending []domain.LedgerEntry // processed rows before the write's step
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
	}
	for _, e := range rows {
		if e.Entry == "message" && e.Speaker != nil {
			speakers[e.Pos] = e.Speaker
		}
		switch {
		case e.Entry == domain.EntryStep && e.Step != nil:
			flush()
			cur = r.ledgerRow(e, steps[e.Pos], shows(e.Step.AgentID))
			for _, it := range stepItems(e.Step) {
				if it.Type == domain.ItemFunctionCallResult {
					results[e.Step.AgentID+" "+it.CallID] = it
					resultStep[e.Step.AgentID+" "+it.CallID] = steps[e.Pos]
				}
			}
			for _, p := range pending {
				sp := p.Speaker
				if sp == nil {
					sp = speakers[p.Seq]
				}
				c := LedgerConsumed{Kind: p.Kind, Seq: p.Seq, FromAgent: p.FromAgent, Speaker: speakerOf(sp, r.get.Session.Participants), FromStep: sentBy[p.Seq]}
				if a, ok := domain.IsCallAnswer(domain.Message{Kind: domain.MessageKind(p.Kind), Payload: p.Payload}); ok {
					c.Answers = a.CallID
				}
				if shows(cur.Agent) {
					c.Preview = PayloadPreview(shownPayload(r.c, p))
				}
				cur.Consumed = append(cur.Consumed, c)
			}
			if e.Step.Step == 1 {
				cur.Woke = wokeOf(pending, tools)
			}
			for _, c := range cur.Calls {
				tools[c.CallID] = c.Tool
			}
			pending = nil
		case e.Entry == "processed":
			pending = append(pending, e)
		case cur != nil && e.Entry == domain.EntryWithdrawn && e.FromAgent == cur.Agent:
			w := LedgerWithdrawn{Kind: e.Kind, Seq: e.Seq, Pos: e.Pos, FromStep: sentBy[e.Seq]}
			if shows(cur.Agent) {
				w.Preview = PayloadPreview(shownPayload(r.c, e))
			}
			cur.Withdrawn = append(cur.Withdrawn, w)
		case cur != nil && e.Entry == "message" && e.FromAgent == cur.Agent:
			sentBy[e.Pos] = cur.SessionStep
			s := LedgerSent{Kind: e.Kind, Pos: e.Pos, ToAgent: e.ToAgent, Via: r.via(cur.Agent, e.ToAgent), DeliverAt: e.DeliverAt}
			if shows(cur.Agent) {
				s.Preview = PayloadPreview(shownPayload(r.c, e))
			}
			cur.Sent = append(cur.Sent, s)
		case cur != nil && e.Entry != domain.EntryEvent && activityMark(e) == "cap":
			cur.Marks = append(cur.Marks, LedgerMark{Kind: "cap", Detail: e.Kind})
		case cur != nil && e.Entry == "outbox":
			s := LedgerSent{Kind: e.Kind, Pos: e.Pos, Outbox: true}
			if shows(cur.Agent) {
				s.Preview = PayloadPreview(shownPayload(r.c, e))
			}
			cur.Sent = append(cur.Sent, s)
		case cur != nil && e.Entry == domain.EntryEvent && e.Kind == memoryNoteFact && e.FromAgent == cur.Agent:
			var m LedgerRemembered
			if json.Unmarshal(e.Payload, &m) == nil && m.Key != "" {
				cur.Remembered = append(cur.Remembered, m)
			}
		case e.Entry == domain.EntryEvent:
			r.ledgerEvent(cur, e, states, held)
		}
		// the held calls the step met, which the loop records as its notes
		for _, ev := range heldFacts(e) {
			if ev.Kind == domain.LedgerEventCallRequested || ev.Kind == domain.LedgerEventApprovalRequested {
				asked[callIDOf(ev.Payload)] = ev.Kind
			}
			r.ledgerEvent(cur, ev, states, held)
		}
		if cur != nil {
			// its actor closed in this write: a root's own closing step,
			// a child's child_event row (Agent.ClosedPos)
			if a := r.byID[cur.Agent]; a.ClosedPos > 0 && a.ClosedPos == e.Pos {
				cur.Closed = true
			}
		}
		if cur != nil && e.ForkPoint {
			cur.ForkPoint, cur.ForkAt = true, e.Pos
			flush()
		}
	}
	flush()
	for i := range out {
		for j, c := range out[i].Calls {
			if res, ok := results[out[i].Agent+" "+c.CallID]; ok && shows(out[i].Agent) {
				out[i].Calls[j].ResultPreview, out[i].Calls[j].Error, out[i].Calls[j].DurationMS = resultOf(res)
			}
			if st, ok := states[c.CallID]; ok {
				out[i].Calls[j].State = st
			}
			if at, ok := resultStep[out[i].Agent+" "+c.CallID]; ok && at != out[i].SessionStep {
				// answered in a later step: done, wherever it was held
				out[i].Calls[j].ResultStep = at
				if out[i].Calls[j].State == "held" {
					out[i].Calls[j].State = "done"
				}
			}
			out[i].Calls[j].Open = held[c.CallID]
			if out[i].Calls[j].Open {
				out[i].Calls[j].State = "held"
				// the row whose call is held says so, as the step that
				// staged the hold does
				if !hasHeldMark(out[i].Marks, c.CallID) {
					detail := asked[c.CallID]
					if detail == "" {
						detail = domain.OutboxCallWaiting // the hold's request is past the page
					}
					out[i].Marks = append(out[i].Marks, LedgerMark{Kind: "held", Detail: detail, Open: true, CallID: c.CallID})
				}
			}
		}
		out[i].Kind = rowKind(out[i])
	}
	return out
}

// ledgerEvent is what an event (or a held call's note) says on the row
// in hand: a call's state, a spawn, a mark.
func (r sessionRead) ledgerEvent(cur *LedgerRow, e domain.LedgerEntry, states map[string]string, held map[string]bool) {
	if st, ok := callStates[e.Kind]; ok {
		if id := callIDOf(e.Payload); id != "" {
			states[id] = st
		}
	}
	if cur == nil {
		return
	}
	if e.Kind == domain.LedgerEventSpawn {
		var p struct {
			Child string `json:"child"`
		}
		_ = json.Unmarshal(e.Payload, &p)
		// no preview: a spawn's payload is its child's id, the row's to_agent
		cur.Sent = append(cur.Sent, LedgerSent{Kind: e.Kind, Pos: e.Pos, ToAgent: p.Child, Spawn: true})
		cur.Marks = append(cur.Marks, LedgerMark{Kind: "spawn", Detail: e.Kind})
		return
	}
	if m := eventMark(e); m != "" {
		mark := LedgerMark{Kind: m, Detail: e.Kind, Open: r.markOpen(m, e, cur.Agent, held)}
		if m == "held" {
			mark.CallID = callIDOf(e.Payload)
			var p struct {
				Correlation string `json:"correlation"`
			}
			if json.Unmarshal(e.Payload, &p) == nil && p.Correlation != "" && r.byID[p.Correlation].ID != "" {
				mark.ServedBy = p.Correlation
			}
		}
		cur.Marks = append(cur.Marks, mark)
	}
}

// wokeOf is what woke a turn, read off the messages its first step
// consumed (nil for none): the first that says it, by the order a cause
// is told: the boot, a stop, an answer, a timer, else the first message.
func wokeOf(consumed []domain.LedgerEntry, tools map[string]string) *LedgerWoke {
	if len(consumed) == 0 {
		return nil
	}
	msg := func(e domain.LedgerEntry) domain.Message {
		return domain.Message{Kind: domain.MessageKind(e.Kind), Payload: e.Payload, FromAgent: e.FromAgent}
	}
	for _, e := range consumed {
		switch domain.MessageKind(e.Kind) {
		case domain.KindBoot:
			return &LedgerWoke{Kind: "boot"}
		case domain.KindTerminate:
			return &LedgerWoke{Kind: "stop", FromAgent: e.FromAgent}
		}
	}
	for _, e := range consumed {
		if a, ok := domain.IsCallAnswer(msg(e)); ok {
			return &LedgerWoke{Kind: "answer", CallID: a.CallID, Tool: tools[a.CallID]}
		}
	}
	for _, e := range consumed {
		if id, ok := domain.IsCallTimeout(msg(e)); ok {
			return &LedgerWoke{Kind: "timer", CallID: id, Tool: tools[id]}
		}
		if domain.MessageKind(e.Kind) == domain.KindWake {
			return &LedgerWoke{Kind: "timer"}
		}
	}
	return &LedgerWoke{Kind: "message", FromAgent: consumed[0].FromAgent}
}

// eventMark is an event's mark, a held call's request among them.
func eventMark(e domain.LedgerEntry) string {
	switch e.Kind {
	case domain.LedgerEventCallRequested, domain.LedgerEventApprovalRequested:
		return "held"
	}
	return activityMark(e)
}

// stepItems is a step's entries as the loop's items (none when they are
// not items: an actor's host entries).
func stepItems(st *domain.TurnStep) []domain.Item {
	var items []domain.Item
	_ = json.Unmarshal(st.Entries, &items)
	return items
}

// ledgerRow is the row of a step; shows says the caller reads its actor
// whole, so the row carries its content in short.
func (r sessionRead) ledgerRow(e domain.LedgerEntry, sessionStep int64, shows bool) *LedgerRow {
	st := e.Step
	row := &LedgerRow{SessionStep: sessionStep, Pos: e.Pos, At: e.At, Agent: st.AgentID, Actor: r.byID[st.AgentID].DisplayName(), Epoch: st.Epoch, Step: st.Step, Final: st.Final,
		Consumed: []LedgerConsumed{}, Calls: []LedgerCall{}, Results: []LedgerResult{}, Sent: []LedgerSent{}, Withdrawn: []LedgerWithdrawn{}, Marks: []LedgerMark{}, Notes: []string{}, CostMicros: st.Meter.Get(domain.CounterCostMicros),
		Bound: []domain.Bound{}, Remembered: []LedgerRemembered{}, ActedFor: append([]string{}, domain.ActedForOf(st.Entries)...)}
	if ch, ok := domain.StateChangeOf(st.Notes); ok {
		row.Changed = ch.Changed
	}
	if bs := domain.BoundOf(st.Notes); bs != nil {
		row.Bound = bs
	}
	if row.Actor == "" {
		row.Actor = st.AgentID
	}
	items := stepItems(st)
	results := map[string]bool{}
	for _, it := range items {
		if it.Type == domain.ItemFunctionCallResult {
			results[it.CallID] = true
			res := LedgerResult{CallID: it.CallID, Tool: it.Name}
			if shows {
				res.Preview, res.Error, res.DurationMS = resultOf(it)
			}
			row.Results = append(row.Results, res)
		}
	}
	for _, it := range items {
		if it.Type == domain.ItemFunctionCall {
			state := "done"
			if !results[it.CallID] {
				state = "held"
			}
			call := LedgerCall{Tool: it.Name, CallID: it.CallID, State: state}
			if shows {
				call.ArgsPreview = argsPreview(it.Arguments)
			}
			row.Calls = append(row.Calls, call)
		}
	}
	if shows {
		row.Model = modelOf(items)
		row.Summary = domain.SummaryOf(st.Notes)
	}
	for _, n := range st.Notes {
		if n.Type == domain.NoteActivity {
			continue // every step's own, which the row tells as its activity, not a fact of its own
		}
		row.Notes = append(row.Notes, n.Type)
	}
	return row
}

func hasHeldMark(marks []LedgerMark, callID string) bool {
	for _, m := range marks {
		if m.Kind == "held" && m.CallID == callID {
			return true
		}
	}
	return false
}

// markOpen says a mark still waits on a human: a held call still held, a
// park or a failure whose actor is still parked.
func (r sessionRead) markOpen(mark string, e domain.LedgerEntry, agent string, held map[string]bool) bool {
	switch mark {
	case "held":
		return held[callIDOf(e.Payload)]
	case "park", "failed":
		return r.byID[agent].Status == domain.AgentParked
	}
	return false
}

// via is a send's peer address (@root:<def>) when from's definition has a
// peer edge to to's root definition.
func (r sessionRead) via(from, to string) string {
	if !r.hasMan || to == "" {
		return ""
	}
	a, b := r.byID[from], r.byID[to]
	if b.ID == "" || b.ParentID != "" {
		return ""
	}
	for _, p := range r.manif.Peers {
		if p.From == a.Template() && p.To == b.Template() {
			return "@root:" + p.To
		}
	}
	return ""
}

// rowKind is a step in one word, the most telling first.
func rowKind(row LedgerRow) string {
	marks := map[string]bool{}
	for _, m := range row.Marks {
		marks[m.Kind] = true
	}
	switch {
	case marks["failed"]:
		return "failed"
	case marks["park"]:
		return "parked"
	case marks["refusal"]:
		return "refused"
	case marks["held"]:
		return "held"
	case marks["spawn"]:
		return "spawned"
	}
	for _, s := range row.Sent {
		if s.Outbox {
			return "replied"
		}
	}
	if len(row.Sent) > 0 {
		return "sent"
	}
	if len(row.Calls) > 0 {
		return "called"
	}
	return "consumed"
}

// lanes is every actor in tree order as a lane, with the steps that
// spawned and closed it when the page holds them.
func (r sessionRead) lanes(rows []domain.LedgerEntry, steps map[int64]int64) []LedgerActor {
	spawned := map[string]int64{}
	last := map[string]int64{}
	lastAt := map[string]time.Time{}
	cur := int64(0)
	for _, e := range rows {
		switch {
		case e.Entry == domain.EntryStep && e.Step != nil:
			cur = steps[e.Pos]
			last[e.Step.AgentID], lastAt[e.Step.AgentID] = cur, e.At
		case e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventSpawn && cur > 0:
			var p struct {
				Child string `json:"child"`
			}
			if json.Unmarshal(e.Payload, &p) == nil && p.Child != "" {
				spawned[p.Child] = cur
			}
		}
	}
	out := []LedgerActor{}
	for _, a := range r.actors(false) {
		ag := r.byID[a.ID]
		l := LedgerActor{ID: a.ID, Name: a.Name, Kind: a.Kind, Instanced: a.Instanced, ParentID: a.ParentID, CreatedAt: ag.CreatedAt, ClosedAt: ag.ClosedAt, SpawnedStep: spawned[a.ID]}
		if t, ok := lastAt[a.ID]; ok && ag.ClosedAt != nil && !ag.Status.Live() && !t.Before(*ag.ClosedAt) {
			l.ClosedStep = last[a.ID]
		}
		out = append(out, l)
	}
	return out
}

// LedgerServes is the hold a serving actor's turn serves: the held call
// and the session step of the asker's step that sent it.
type LedgerServes struct {
	CallID string `json:"call_id"`
	Step   int64  `json:"step,omitempty"`
}

// DefaultLedgerColdCap is the most ledger rows a cold view/ledger read
// loads (SessionViews.LedgerCap). A cold read assembles the whole ledger it
// loads: measured over 100,002 rows it took 2.7 s on memory, 3.8 s on
// Postgres and 18 s on SQLite (K-81, S3b), and over 10,002 rows 70 ms, 162
// ms and 218 ms. 10,000 rows keeps the worst store to a fraction of a
// second.
const DefaultLedgerColdCap = 10_000

// coldPastCap says a view/ledger read is cold (the books keep nothing of
// the session, or there are none) and the session's ledger is longer than
// the cap.
func (u SessionViews) coldPastCap(r sessionRead) bool {
	limit := int64(u.LedgerCap)
	if limit <= 0 {
		limit = DefaultLedgerColdCap
	}
	if r.get.Head <= limit {
		return false
	}
	if u.Books != nil {
		if e, fl := u.Books.peek(r.get.Session.ID, r.get.Session.CreatedAt); e != nil || fl != nil {
			return false // warm, or being assembled: the whole ledger is served
		}
	}
	return true
}

// ledgerWindow is the newest rows of a cold read's session (at most the
// cap, from the first write boundary after the cut) with their activities
// assembled by the reference. The window's steps are numbered from the
// session's step count (the meter's steps, CounterSteps, less the steps the
// window holds) when that can be trusted: not a fork (its ledger holds
// steps its meter did not count) and a meter at least the window's steps;
// else from 1, and the window says so (Relative). What lay before the
// window is not in the view: a consumed message's speaker, sender and a
// call's tool for the window's earliest rows, a lane's spawning step.
func (u SessionViews) ledgerWindow(ctx context.Context, c domain.Caller, r *sessionRead) ([]domain.LedgerEntry, *activityBook, *LedgerWindow, error) {
	limit := int64(u.LedgerCap)
	if limit <= 0 {
		limit = DefaultLedgerColdCap
	}
	rows, err := u.wholeLedger(ctx, c, max(r.get.Head-limit, 0))
	if err != nil {
		return nil, nil, nil, err
	}
	// (nit, documented: the window begins after the first write boundary past
	// the cut, so the cut's own write is dropped whole; the window holds at
	// most the cap and usually a little less)
	// begin at a write's start: after the first fork point, unless the
	// read holds no write end (one write longer than the window)
	for i, e := range rows {
		if e.ForkPoint && i < len(rows)-1 {
			rows = rows[i+1:]
			break
		}
	}
	r.print = r.bookPrint()
	b := r.assemble(rows, nil)
	b.served = ViewServed{By: ServedByReference}
	n := int64(len(b.rows))
	w := &LedgerWindow{Rows: len(rows), FromStep: 1}
	if len(rows) > 0 {
		w.FromPos = rows[0].Pos
	}
	if count := r.get.Session.Meter.Get(domain.CounterSteps); r.get.Session.ForkedFrom == nil && count >= n {
		w.FromStep = count - n + 1
	} else {
		w.Relative = true
	}
	return rows, b, w, nil
}
