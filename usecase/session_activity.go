package usecase

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/loaapp/arbor/domain"
)

// view/activity (docs/2026-11-10-design-activity.md): the session's ledger read for
// people. An actor's busy period, from a wake when it was idle to idle
// again with no held call, reporting child or join outstanding, is an
// activity (a timer of its own pending holds none open: when it is
// delivered to the idle actor it begins an activity that follows the one
// that set it); what it did in it is its acts, in the order
// they happened to it. The assembly reads the whole ledger once, in commit
// order, and walks it with the rows view/ledger serves (ledgerRows: the
// same previews, the same redaction, the same read filter), pairing once
// what the rows hold apart: a call with its result, a hold with its answer
// and who served it, an approval with its decision, a spawn with its
// child, a join with its end. Nothing is stored and nothing is guessed: a
// fact the rows do not hold is left out (docs/2026-11-10-design-activity.md "Built").
//
// An actor whose definition never reports (domain.AgentDef.Reports: the
// workspace) only serves calls: its turns are told inline, under the act
// that asked it (Act.Served), and it has no activities of its own. Every
// other child has its own, and the act that started it names it.
//
// Every step of the session is told by exactly one act (Act.Steps) or one
// quiet run: a step that does several things is told by the first act
// that claims it, its lesser facts written as that act's rest clauses.

// Activity runs view/activity for the caller, resolved against the session:
// a ledger reader's, as view/ledger is.
func (u SessionViews) Activity(ctx context.Context, c domain.Caller, q ActivityViewQuery) (SessionActivityView, error) {
	if q.Limit < 0 || q.Limit > MaxActivityViewLimit {
		return SessionActivityView{}, domain.Invalid("limit out of range", domain.FieldDetail("limit", "range", "0.."+strconv.Itoa(MaxActivityViewLimit)))
	}
	if q.After != nil && *q.After < 0 {
		return SessionActivityView{}, domain.Invalid("after is a ledger position", domain.FieldDetail("after", "range", "0.."))
	}
	if q.After != nil && q.BeforeActivity != "" {
		return SessionActivityView{}, domain.Invalid("after and before_activity are two cursors: give one", domain.FieldDetail("after", "exclusive", "before_activity"))
	}
	if err := viewCursor(q.After, q.State, q.AtLeast); err != nil {
		return SessionActivityView{}, err
	}
	if q.Limit == 0 {
		q.Limit = DefaultActivityViewLimit
	}
	if u.Get == nil || u.ReadLedger == nil {
		return SessionActivityView{}, domain.New("unavailable.views", "this node serves no session views")
	}
	r, err := u.journal(ctx, c)
	if err != nil {
		return SessionActivityView{}, err
	}
	// the grades first: an assembly the guard walks, never kept, walks with
	// them once (ledgerBook) instead of twice
	var grades []LedgerGrade
	if u.Grades != nil {
		var err error
		if grades, err = u.Grades(ctx, r.get.Session.App, r.get.Session.ID); err != nil {
			return SessionActivityView{}, err
		}
	}
	rows, b, r, err := u.ledgerBook(ctx, c, r, true, atLeastOf(q.AtLeast), grades)
	if err != nil {
		return SessionActivityView{}, err
	}
	if len(grades) > 0 {
		// the judgements are acts of their own, placed over copies of the
		// book's activities they touch (an overlay, never the kept book's);
		// the reference's walk only where the fold cannot place them (counted)
		var falls *walkFalls
		if u.Books != nil {
			falls = &u.Books.falls
		}
		b = r.graded(rows, b, grades, falls)
	}
	out := SessionActivityView{AsOf: r.now, Head: r.head(), Labels: r.labels(), People: r.people(), Actors: b.actors, Activities: []Activity{}}
	var shown []*activityB
	for _, ab := range b.activities().Each() {
		if !b.reaches(ab.a.Actor) {
			continue
		}
		if q.Actor != "" && ab.a.Actor != q.Actor && ab.a.Name != q.Actor {
			continue
		}
		shown = append(shown, ab)
		// counted from the kept assembly, never a second walk (V13)
		out.Total.Activities++
		if ab.a.Mechanical {
			out.Total.Mechanical++
		}
	}
	state := viewState(r.print, grades)
	if q.After != nil {
		moved := movedFor(q.State, state, grades)
		fwd := activityForward(out, rows, b, shown, *q.After, q.Limit, r.seenTo(rows), state, b.overlaidActivities(r, moved, *q.After))
		fwd.Served = b.served // the path that made this read's book, set outside the view's content
		return fwd, nil
	}
	end := len(shown)
	if q.BeforeActivity == "" {
		// the newest page: the head as served, to read forward from
		out.Newer = &LedgerNewer{After: r.seenTo(rows), State: state}
	} else {
		end = -1
		for i, ab := range shown {
			if ab.a.ID == q.BeforeActivity {
				end = i
			}
		}
		if end < 0 {
			return SessionActivityView{}, domain.NotFound("activity", q.BeforeActivity)
		}
	}
	start := max(end-q.Limit, 0)
	for _, ab := range shown[start:end] {
		out.Activities = append(out.Activities, ab.public())
	}
	if start > 0 {
		out.Next = &ActivityNext{BeforeActivity: shown[start].a.ID}
	}
	out.Served = b.served
	return out, nil
}

// wholeLedger is the session's ledger past after (0: from its start),
// every row, read in pages as the step read reads it.
func (u SessionViews) wholeLedger(ctx context.Context, c domain.Caller, after int64) ([]domain.LedgerEntry, error) {
	var out []domain.LedgerEntry
	pos := after
	for {
		page, err := u.ReadLedger(ctx, c, ReadLedgerQuery{AfterPos: pos, Limit: stepScanPage})
		if err != nil {
			return nil, err
		}
		out = append(out, page.Entries...)
		if len(page.Entries) > 0 {
			pos = page.Entries[len(page.Entries)-1].Pos
		}
		if len(page.Entries) < stepScanPage {
			return out, nil
		}
	}
}

// countSteps is how many step rows rows hold.
func countSteps(rows []domain.LedgerEntry) int64 {
	var n int64
	for _, e := range rows {
		if e.Entry == domain.EntryStep && e.Step != nil {
			n++
		}
	}
	return n
}

// people is the session's participants as view/activity names them.
func (r sessionRead) people() []ActivityPerson {
	out := []ActivityPerson{}
	for _, p := range r.get.Session.Participants {
		out = append(out, ActivityPerson{ID: p.ID, Subject: p.Subject, Name: p.Name, Role: p.Role, Audience: p.Audience})
	}
	return out
}

// definitionOf is an actor's definition in the session's manifest (false:
// none, or no manifest).
func (r sessionRead) definitionOf(a domain.Agent) (domain.AgentDef, bool) {
	if !r.hasMan {
		return domain.AgentDef{}, false
	}
	def, ok := r.manif.Agents[a.Template()]
	return def, ok
}

// inlineActor says an actor is told inline: its definition's instances
// never report (domain.AgentDef.Reports), so they only serve calls.
func (r sessionRead) inlineActor(a domain.Agent) bool {
	def, ok := r.definitionOf(a)
	return ok && !def.Reports()
}

// activityKind is an actor's kind as view/activity says it: the views'
// kind, workspace for a definition whose instances never report.
func (r sessionRead) activityKind(a domain.Agent) string {
	if def, ok := r.definitionOf(a); ok && def.Workspace {
		return "workspace"
	}
	return r.kindOf(a)
}

// activityActors is every actor in tree order, as view/activity names them.
func (r sessionRead) activityActors() []ActivityActor {
	out := []ActivityActor{}
	for _, sa := range r.actors(false) {
		a := r.byID[sa.ID]
		aa := ActivityActor{ID: a.ID, Name: a.DisplayName(), Kind: r.activityKind(a), ParentID: a.ParentID, Inline: r.inlineActor(a)}
		if def, ok := r.definitionOf(a); ok && def.Describe != nil {
			if text := strings.TrimSpace(def.Describe.Summary); text != "" {
				aa.Description = clip(strings.Join(strings.Fields(text), " "), 240)
			} else if text := firstSentence(def.Describe.Description); text != "" {
				aa.Description = text
			}
		}
		out = append(out, aa)
	}
	return out
}

// ---- the assembly ---------------------------------------------------------

// activityBook is the session's activities, assembled once: every activity
// in the order it began, each step's link to the act that tells it, every
// turn's summary (the inline actors' among them).
type activityBook struct {
	// served is the path that made it (ViewServed): what every read the
	// book serves says, a held or kept book's among them
	served  ViewServed
	all     []*activityB
	actors  []ActivityActor
	link    map[int64]RowActivity // a session step -> its act
	turns   map[turnKey]*bookTurn // every actor's turns
	order   []turnKey             // the turns in the order they began
	reaches func(agent string) bool
	// serves is a serving actor's turn's first step: the hold it served
	// (S13, woke.serves); joinAnswers a child's report that answered a
	// pending join, by its message's seq: the join's call
	serves      map[int64]LedgerServes
	joinAnswers map[int64]string
	// rows is view/ledger's rows over the whole ledger the book was
	// assembled from (what the assembly walks), oldest first, never linked:
	// ledgerRows' (the reference's, fold nil), else each as its write made
	// it, the fold's (fold: servedRow is a row as it is served); byCall the
	// rows that name a call (a call or a held mark), marked an actor's rows
	// with a mark that may be open (held, park, failed): the forward read's
	// index (ledgerForward), the reference's (the fold's: callRows,
	// markedRows)
	rows   []LedgerRow
	fold   *foldView
	byCall map[string][]int
	marked map[string][]int
	// unresolved the rows naming a call no row resolves (a result
	// anywhere), parked the rows with a park or failed mark: the rows a
	// moved state print resends (overlaidRows)
	unresolved []int
	parked     []int
	// turnOf is each turn's activity, agentTurns an actor's turns with a
	// step in the order they began: what a forward read finds a turn's
	// claims and an actor's newest turn by
	turnOf     map[turnKey]*activityB
	agentTurns map[string][]turnKey
	orderAt    map[turnKey]int // a turn's index in order
	// judge is, on a book of the walk's fold, what places grades over its
	// copies (bookJudge.place; nil: a book of the reference's walk); graded the
	// last book with grades placed over this one, by the grades it was
	// placed for (gradedBook): dropped with the book
	judge  *bookJudge
	graded *gradedCache
	// pv, on a book of the walk's fold, is what the book holds in place of
	// all, link, turns, turnOf, agentTurns, orderAt, serves and joinAnswers
	// (nil: a book of the reference's walk, which holds them): read them
	// through activities, linkOf, turn, ... (session_activity_persist.go)
	pv *bookVersion
	// gradesKey, on a book the guard walked with the reader's grades (never
	// kept), is their digest: the grades are in it already (graded)
	gradesKey string
}

// indexTurns keeps the walk's turn to activity and each actor's turns.
func (b *activityBook) indexTurns(turnOf map[turnKey]*activityB) {
	b.turnOf, b.agentTurns, b.orderAt = turnOf, map[string][]turnKey{}, make(map[turnKey]int, len(b.order))
	for i, k := range b.order {
		b.orderAt[k] = i
	}
	for _, k := range b.order {
		if t := b.turns[k]; t != nil && len(t.steps) > 0 {
			b.agentTurns[k.agent] = append(b.agentTurns[k.agent], k)
		}
	}
}

// index fills the book's rows and their index.
func (b *activityBook) index(rows []LedgerRow) {
	b.rows, b.byCall, b.marked = rows, map[string][]int{}, map[string][]int{}
	// a row may be listed twice under one call: the read takes each once
	for i, row := range rows {
		for _, c := range row.Calls {
			b.byCall[c.CallID] = append(b.byCall[c.CallID], i)
		}
		marked := false
		for _, m := range row.Marks {
			if m.CallID != "" {
				b.byCall[m.CallID] = append(b.byCall[m.CallID], i)
			}
			switch m.Kind {
			case "held", "park", "failed":
				marked = true
			}
		}
		if marked {
			b.marked[row.Agent] = append(b.marked[row.Agent], i)
		}
	}
	b.unresolved, b.parked = nil, nil
	resolved := map[string]bool{}
	for _, row := range rows {
		for _, res := range row.Results {
			resolved[res.CallID] = true
		}
	}
	for i, row := range rows {
		open, parked := false, false
		for _, c := range row.Calls {
			if !resolved[c.CallID] {
				open = true
			}
		}
		for _, m := range row.Marks {
			if m.CallID != "" && !resolved[m.CallID] {
				open = true
			}
			if m.Kind == "park" || m.Kind == "failed" {
				parked = true
			}
		}
		if open {
			b.unresolved = append(b.unresolved, i)
		}
		if parked {
			b.parked = append(b.parked, i)
		}
	}
}

// servedRow is the book's row i as view/ledger serves it.
func (b *activityBook) servedRow(i int) LedgerRow {
	if b.fold == nil {
		return b.rows[i]
	}
	return b.fold.served(b.rows, i)
}

// callRows is the book's rows naming a call, markedRows an actor's rows
// with a mark that may be open (either may list a row twice).
func (b *activityBook) callRows(id string) []int {
	if b.fold == nil {
		return b.byCall[id]
	}
	return b.fold.callRows(id)
}

func (b *activityBook) markedRows(agent string) []int {
	if b.fold == nil {
		return b.marked[agent]
	}
	return b.fold.markedRows(agent)
}

// turnKey is one turn: its actor and its epoch.
type turnKey struct {
	agent string
	epoch int64
}

// bookTurn is a turn as the book keeps it, with the activity it belongs to
// ("" for an inline actor's).
type bookTurn struct {
	ActivityTurn
	agent    string
	activity string
	steps    []int64
}

// activityB is an activity while it is assembled.
type activityB struct {
	a        Activity
	acts     []*Act
	turns    []*bookTurn
	steps    []int64 // its actor's session steps, in order
	stepTurn map[int64]int64
	changed  map[int64]bool
	owner    map[int64]*Act // the walk's claims: the act that tells a step
	// settled is owner as settle completes it (a step no act claimed given
	// to its turn's neighbour), made fresh by every settle so the walk's
	// claims stay as the walk left them
	settled  map[int64]*Act
	ended    bool
	pending  *pendingText // the model's text waiting for the reply it may be
	replied  bool
	firstPos int64
	lastPos  int64
	crashes  int
	waiting  map[int64]bool // epochs that ended holding a call or a join
	// crashCauses are the seqs its causes were read from off a crashed
	// turn's batch: the retry that consumes them adds no second cause
	crashCauses map[int64]bool
	// from is, on a fold's settled copy, the walk's activity it was settled
	// from (an idle actor's: the overlay's): what a placement finds a judged
	// activity's copy in a book by. Compared, never dereferenced outside the
	// walk's mutex
	from *activityB
}

// pendingText is a model step's text with no call: it is the final reply's
// when one follows in the turn, else what the model said.
type pendingText struct {
	step int64
	at   time.Time
	turn int64
	text string
	exch string
	told *Act // the model call's act that wrote it (V1): no said act of its own
	// key is the key of the act that tells the text, made at its step's
	// row: the said act it is flushed as, or the reply that takes it
	key string
}

// actorFacts is what an actor has outstanding as the walk passes its rows:
// what keeps its activity open.
type actorFacts struct {
	cur *activityB
	// st is its activity and what keeps it open, by the busy rule
	// (domain.ActivityState): the calls it holds, the children that owe it
	// a report, a crash, a park, an open turn, its own close pending
	st     domain.ActivityState
	timers map[int64]bool // messages it sent itself, not consumed or withdrawn: counted at a close, never holding an activity open
}

// open says the actor's activity is not over (domain.ActivityState.Open):
// a call, a child or a join outstanding (a join holds its children), a
// crash not yet retried, a park, a turn with no final step. Its own timers
// do not count.
func (f *actorFacts) open() bool { return f.st.Open() }

// callRef is a call the walk met: the act that tells it, the activity it
// is in, its tool and arguments, the act asking a person to approve it,
// when it was held and by whom it is served.
type callRef struct {
	act       *Act
	ab        *activityB
	agent     string
	tool      string
	args      map[string]json.RawMessage
	approval  *Act
	heldAt    time.Time
	calledAt  time.Time
	servedBy  string
	resultSet bool
	result    map[string]json.RawMessage
}

// joinRef is a join's deadline wake: the waited act, its children, who
// reported while it waited.
type joinRef struct {
	act      *Act
	call     string
	children []string
	reported map[string]bool
}

// assembler is the walk's state.
type assembler struct {
	r         sessionRead
	shows     func(agent string) bool
	steps     map[int64]int64 // a step row's pos -> its session step
	stepPos   map[int64]int64 // a session step -> its row's pos
	lrows     map[int64]*LedgerRow
	processed map[int64]domain.LedgerEntry // a message's seq -> the row that consumed it
	sentRows  map[int64]domain.LedgerEntry // a sent row's pos -> the row
	facts     map[string]*actorFacts
	turnOf    map[turnKey]*activityB
	calls     map[string]*callRef
	started   map[string]*Act // a child -> the act that started it
	joins     map[int64]*joinRef
	inlineAct map[turnKey]*Act // an inline actor's turn -> the act it is folded under
	book      *activityBook
	exchanges map[int64]string     // a session step -> its model exchange
	http      map[int64][]string   // a session step -> its HTTP exchanges
	stepOf    map[int64]*activityB // a session step -> the activity that holds it
	// fired is a schedule's firing by the seq of the message it posted
	// (domain.LedgerEventScheduleFired): the schedule's name
	fired map[int64]string
	// origin is a fork's copied row's position by its origin's (OriginPos)
	origin map[int64]int64
	// waiting is an inline actor's acts of its own whose parent was idle
	// when they happened: the parent's next activity takes them
	waiting map[string][]*Act
	// stepAt is a session step by its actor, epoch and step in the turn;
	// lastStep an actor's newest session step as the walk passes
	stepAt   map[actStepKey]int64
	lastStep map[string]int64
	// resumed holds the crash records a commit carries that apply before
	// its step (domain.CrashBeforeStep), by the turn of that commit, until
	// its first step row applies them; early is their rows, passed over
	// where they stand
	resumed map[turnKey][]domain.LedgerEntry
	early   map[int64]bool
	// lastEpoch is an actor's newest turn epoch the ledger names as the
	// walk passes (its steps, its crashed turns, its parks): what an id
	// derives from where no turn of its own names one, never the actor's
	// current epoch, so an activity's id depends on the ledger alone
	lastEpoch map[string]int64
	prevAt    map[turnKey]time.Time // a turn's newest step's commit time as the walk passes
	// due is a message's due time by its seq (its arrival, or its later
	// delivery time) and lastAt an actor's newest step's commit time as the
	// walk passes: what a turn's start is read from (workStart)
	due    map[int64]time.Time
	lastAt map[string]time.Time
	// stepRows is the step rows' positions, in order
	stepRows []int64
	// copies is the copies of other messages a step sent (V17), by the
	// position of the message: what the receiver reads
	copies map[int64]sentCopyOf
	// door is an actor's refusals at the door its next step counts
	door map[string][]*Act
	// at is the position of the row the walk is on, made how many acts
	// (and pending texts) it has made at each row: an act's key
	at   int64
	made map[int64]int
	// curStep is the newest step row's session step the index passed (an
	// HTTP exchange's event is its); count is how many activities each actor
	// has begun; agentTurns each actor's turns in the order they began
	curStep int64
	// writeStep is the actor and session step of the newest step row of the
	// write the index is in (none once a row ends the write); cascaded is the
	// kernel's terminates of an actor to itself that same write held after a
	// step of another actor, by position: that actor's close reaching it
	writeStep  cascadeSource
	cascaded   map[int64]cascadeSource
	agentTurns map[string][]turnKey
	// track is a fold's record of what the walk touched (walkFold; nil in
	// the reference's walk)
	track *walkTrack
	// judging is, on the assembler a placement of grades over a fold's book
	// settles its judged copies with (bookJudge.place), what that book
	// captured of the walk when it was settled: the step rows and each
	// actor's open facts, read in place of the walk's state, which it has
	// none of (nil: a walk's own)
	judging *bookJudge
	// keysOf and turnBy, on the assembler a placement settles with, are the
	// book's turns read by key in place of agentTurns and book.turns
	keysOf func(agent string) []turnKey
	turnBy func(turnKey) *bookTurn
}

// actStepKey is one step: its actor, its turn's epoch, its number in the turn.
type actStepKey struct {
	agent string
	epoch int64
	step  int
}

// assemble is the book of the session's whole ledger (rows, from its first
// row) for the caller, with grades as the quality module keeps them.
func (r sessionRead) assemble(rows []domain.LedgerEntry, grades []LedgerGrade) *activityBook {
	return r.assembled(rows, grades).book
}

// assembled is the walk's state once the book is assembled: over the
// Ledger's rows folded from the first row for a reader of the whole ledger,
// else over the reference's (ledgerRows, with what the read filter hides).
// The walk is the reference's, from the first row (walkOver).
func (r sessionRead) assembled(rows []domain.LedgerEntry, grades []LedgerGrade) *assembler {
	if r.c.ReadFilter(r.get.Agents).Whole() {
		v, lrows, _ := newLedgerFold().advance(r, rows)
		return r.walkOver(rows, grades, v, lrows)
	}
	return r.walkOver(rows, grades, nil, nil)
}

// assembledOver is the book over rows with the Ledger's rows of a fold (v
// and its book's rows): the walk folded on from the fold's own (walkFold,
// docs/2026-11-13-design-activity-assembler.md step 4) where it can serve the book,
// else the reference's walk from the first row; with no v the reference's
// over the reference's rows. With no grades: a read of view/activity places
// them over the book it is handed (graded).
func (r sessionRead) assembledOver(rows []domain.LedgerEntry, v *foldView, lrows []LedgerRow) *assembler {
	if v != nil && v.f != nil {
		b, served := v.f.walk.book(r, rows, v, lrows)
		if b != nil {
			b.served = served
			return &assembler{r: r, book: b}
		}
		m := r.walkOver(rows, nil, v, lrows)
		m.book.served = served
		return m
	}
	m := r.walkOver(rows, nil, v, lrows)
	m.book.served = ViewServed{By: ServedByReference} // no fold to serve it: no caller of the node's
	return m
}

// newAssembler is a walk's state before its first row.
func (r sessionRead) newAssembler() *assembler {
	f := r.c.ReadFilter(r.get.Agents)
	return &assembler{r: r, shows: func(agent string) bool { return f.Whole() && f.Reaches(agent) },
		lrows: map[int64]*LedgerRow{}, processed: map[int64]domain.LedgerEntry{}, sentRows: map[int64]domain.LedgerEntry{}, cascaded: map[int64]cascadeSource{},
		facts: map[string]*actorFacts{}, turnOf: map[turnKey]*activityB{}, calls: map[string]*callRef{},
		started: map[string]*Act{}, joins: map[int64]*joinRef{}, inlineAct: map[turnKey]*Act{}, exchanges: map[int64]string{}, http: map[int64][]string{}, stepOf: map[int64]*activityB{}, fired: map[int64]string{}, origin: map[int64]int64{}, waiting: map[string][]*Act{}, stepAt: map[actStepKey]int64{}, lastStep: map[string]int64{}, resumed: map[turnKey][]domain.LedgerEntry{}, early: map[int64]bool{}, lastEpoch: map[string]int64{}, prevAt: map[turnKey]time.Time{}, due: map[int64]time.Time{}, lastAt: map[string]time.Time{}, copies: map[int64]sentCopyOf{}, door: map[string][]*Act{}, made: map[int64]int{},
		agentTurns: map[string][]turnKey{},
		book: &activityBook{link: map[int64]RowActivity{}, turns: map[turnKey]*bookTurn{}, reaches: f.Reaches,
			serves: map[int64]LedgerServes{}, joinAnswers: map[int64]string{}}}
}

// walkOver is the reference's walk: every row of rows from the first, with
// the Ledger's rows of a fold (v and its book's rows), or with no v the
// reference's (ledgerRows), then finish.
func (r sessionRead) walkOver(rows []domain.LedgerEntry, grades []LedgerGrade, v *foldView, lrows []LedgerRow) *assembler {
	m := r.newAssembler()
	m.steps = numberSteps(rows, countSteps(rows))
	m.stepPos = make(map[int64]int64, len(m.steps))
	for pos, n := range m.steps {
		m.stepPos[n] = pos
	}
	m.book.actors = r.activityActors()
	if v == nil {
		lrows = r.ledgerRows(rows, m.steps)
		m.book.index(lrows)
	} else {
		m.book.rows, m.book.fold = lrows, v
		v.index(m.book)
	}
	for i := range lrows {
		m.lrows[lrows[i].Pos] = &lrows[i]
	}
	if v != nil {
		// the rows whose fields the walk reads come from the overlay
		for _, i := range v.walked(lrows) {
			row := v.served(lrows, i)
			m.lrows[row.Pos] = &row
		}
	}
	m.indexRows(rows)
	m.walkRows(rows)
	m.finish(grades)
	m.book.indexTurns(m.turnOf)
	return m
}

// indexRows is the walk's index of rows (phase 3): a fork's origins, a
// schedule's firings, the rows that consumed each message, the sent rows,
// the step rows in order, each step's model and HTTP exchanges. The walk
// reads it for the rows after a step in its own write, so a write is
// indexed whole before it is walked.
func (m *assembler) indexRows(rows []domain.LedgerEntry) {
	// a fork's copied rows name the origin's positions in their payloads
	for _, e := range rows {
		if e.OriginPos != 0 {
			m.origin[e.OriginPos] = e.Pos
		}
	}
	for _, e := range rows {
		if e.Entry == "message" && e.Seq > 0 {
			m.due[e.Seq] = cmp.Or(derefTime(e.DeliverAt), e.At)
		}
		switch {
		case e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventScheduleFired:
			var p domain.ScheduleFiredPayload
			if json.Unmarshal(e.Payload, &p) == nil && p.Seq > 0 {
				seq := p.Seq
				if e.OriginPos != 0 {
					seq = m.origin[p.Seq]
				}
				if m.track != nil && m.track.consumed(m, seq) {
					// the firing's row after its message was read: what the
					// walk read of it is named now (walkTrack.fire)
					m.track.fire(seq, p.Schedule)
				}
				m.fired[seq] = p.Schedule
			}
		case e.Entry == "processed":
			m.processed[e.Seq] = e
		case e.Entry == "message" || e.Entry == "outbox" || e.Entry == domain.EntryWithdrawn:
			m.sentRows[e.Pos] = e
			// the kernel ends a closing actor's subtree in the closing
			// step's own write: a terminate from an actor to itself after
			// another actor's step row is that step's doing (an operator's
			// is a write of its own, no step row before it)
			if e.Entry == "message" && e.Kind == string(domain.KindTerminate) && e.FromAgent != "" && e.FromAgent == e.ToAgent &&
				m.writeStep.actor != "" && m.writeStep.actor != e.FromAgent {
				m.cascaded[e.Pos] = m.writeStep
			}
		case e.Entry == domain.EntryStep && e.Step != nil:
			m.curStep = m.steps[e.Pos]
			m.writeStep = cascadeSource{actor: e.Step.AgentID, step: m.curStep}
			m.stepRows = append(m.stepRows, e.Pos)
			for _, mc := range domain.StepCallsOf(e.Step.Entries, e.Step.Notes) {
				if mc.Kind == domain.CostKindLLM && mc.Exchange != "" && m.exchanges[m.curStep] == "" {
					m.exchanges[m.curStep] = mc.Exchange
				}
			}
			for _, h := range httpCallsOf(e.Step.Entries) {
				if h.Ref != "" {
					m.http[m.curStep] = append(m.http[m.curStep], h.Ref)
				}
			}
			if m.track != nil {
				m.track.stepped = true
			}
		}
		if e.ForkPoint {
			m.writeStep = cascadeSource{}
		}
		if h, ok := httpEventCall(e); ok && h.Ref != "" && m.curStep > 0 {
			if m.track != nil && !m.track.stepped {
				m.track.late = true // an exchange of a step an earlier write walked
			}
			m.http[m.curStep] = append(m.http[m.curStep], h.Ref)
		}
	}
}

// cascadeSource is the step whose write held a cascaded terminate.
type cascadeSource struct {
	actor string
	step  int64
}

// walkRows walks rows in position order (phase 4).
func (m *assembler) walkRows(rows []domain.LedgerEntry) {
	// a resuming turn's crash records follow its first step's row but
	// apply before it (domain.CrashBeforeStep): held for that step
	for _, e := range rows {
		if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventTurnCrashed && e.FromAgent != "" &&
			domain.CrashBeforeStep(domain.ActivityEventOf(e.Kind, e.Payload)) {
			k := turnKey{e.FromAgent, e.Epoch}
			m.resumed[k] = append(m.resumed[k], e)
		}
	}
	for _, e := range rows {
		m.at = e.Pos
		if m.early[e.Pos] {
			continue // applied before its commit's step
		}
		switch {
		case e.Entry == domain.EntryStep && e.Step != nil:
			if lr := m.lrows[e.Pos]; lr != nil {
				m.step(e, lr)
			}
		case e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventTurnCrashed && e.FromAgent != "":
			m.crash(e)
		case e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventPark && e.FromAgent != "":
			m.park(e)
		case e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventUnpark && e.FromAgent != "":
			m.factsOf(e.FromAgent).st.Parked = false
		case e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventInbox && e.FromAgent != "":
			m.inboxChanged(e)
		case e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventRefusedAtDoor && e.FromAgent != "":
			m.refusedAtDoor(e)
		}
	}
}

// agentOf is an actor as the read names it (the zero Agent: none); a fold
// records the ones it did not find, whose rows a later read may tell
// otherwise (walkFold).
func (m *assembler) agentOf(id string) domain.Agent {
	a, ok := m.r.byID[id]
	if !ok && m.track != nil {
		m.track.missActor(id)
	}
	return a
}

// isInline says an actor is told inline (sessionRead.inlineActor); one the
// read does not name is not.
func (m *assembler) isInline(id string) bool {
	a, ok := m.r.byID[id]
	if !ok {
		if m.track != nil {
			m.track.missActor(id)
		}
		return false
	}
	return m.r.inlineActor(a)
}

// participant is a participant as the read names it (false: none).
func (m *assembler) participant(id string) (domain.Participant, bool) {
	for _, p := range m.r.get.Session.Participants {
		if p.ID == id {
			return p, true
		}
	}
	if m.track != nil {
		m.track.missPerson(id)
	}
	return domain.Participant{}, false
}

// mark says the walk made or changed an act (or an activity): the activity
// holding it is to be settled again (a fold's; nothing in the reference's).
func (m *assembler) mark(a *Act) {
	if m.track != nil && a != nil {
		m.track.markAct(a)
	}
}

func (m *assembler) markAB(ab *activityB) {
	if m.track != nil && ab != nil {
		m.track.dirty[ab] = true
	}
}

// place records that act a is in activity ab (a fold's).
func (m *assembler) place(ab *activityB, a *Act) {
	if m.track != nil {
		m.track.placeAct(ab, a)
	}
}

func (m *assembler) factsOf(agent string) *actorFacts {
	f := m.facts[agent]
	if f == nil {
		f = &actorFacts{timers: map[int64]bool{}}
		m.facts[agent] = f
	}
	return f
}

// begin starts agent's next activity at its turn epoch.
func (m *assembler) begin(agent string, epoch int64, at time.Time, pos int64) *activityB {
	f := m.factsOf(agent)
	f.st.Begin(agent, epoch, pos)
	ab := m.newActivity(agent, epoch, at, pos, f.st.N)
	if m.track != nil && ab.a.N == 1 {
		m.track.first[agent] = ab
	}
	m.book.all = append(m.book.all, ab)
	f.cur = ab
	// what its inline children did while it was idle happened before this
	ab.acts = append(ab.acts, m.waiting[agent]...)
	for _, x := range m.waiting[agent] {
		m.place(ab, x)
	}
	delete(m.waiting, agent)
	m.markAB(ab)
	return ab
}

// newActivity is agent's n-th activity, begun at its turn epoch, at and
// pos, holding nothing yet.
func (m *assembler) newActivity(agent string, epoch int64, at time.Time, pos int64, n int) *activityB {
	a := m.agentOf(agent)
	ab := &activityB{a: Activity{ID: domain.ActivityID(agent, epoch), Actor: agent, Name: a.DisplayName(), N: n, StartedAt: at,
		Causes: []ActivityCause{}, Turns: []ActivityTurn{}, Acts: []Act{}, Quiet: []QuietRun{}},
		stepTurn: map[int64]int64{}, changed: map[int64]bool{}, owner: map[int64]*Act{}, firstPos: pos, waiting: map[int64]bool{}, crashCauses: map[int64]bool{}}
	if ab.a.Name == "" {
		ab.a.Name = agent
	}
	return ab
}

// idleStart is where finish begins an idle actor's activity of its
// waiting acts: its epoch (the one after the newest the ledger names of
// it), its first act's time, and its first act's row (an inline child's
// step, or a door's refusal, which has no step until the actor's next
// counts it, so its own event row).
func (m *assembler) idleStart(agent string) (epoch int64, at time.Time, pos int64) {
	acts := m.waiting[agent]
	pos = m.posOfStep(acts[0].SessionStep)
	if acts[0].SessionStep == 0 {
		pos = acts[0].rowPos
	}
	return m.lastEpoch[agent] + 1, acts[0].At, pos
}

// newAct adds an act to ab at the step (0: none) and returns it.
func (m *assembler) newAct(ab *activityB, kind string, at time.Time, turn, step int64) *Act {
	a := &Act{Key: m.nextKey(), Kind: kind, At: at, Turn: turn, SessionStep: step, Rest: []Clause{}, Steps: []StepSpan{}}
	ab.acts = append(ab.acts, a)
	m.place(ab, a)
	return a
}

// nextKey is the key of the next act the row the walk is on makes (Act.Key):
// its position, and its ordinal among that row's acts past the first. The
// walk makes a row's acts in the same order at every ledger that holds the
// row's whole write, so the key does not move as the ledger grows.
func (m *assembler) nextKey() string {
	n := m.made[m.at]
	m.made[m.at] = n + 1
	if n == 0 {
		return strconv.FormatInt(m.at, 10)
	}
	return strconv.FormatInt(m.at, 10) + "." + strconv.Itoa(n)
}

// stepClaims is the acts that claim the step being walked, in the order
// they claimed it: the first tells it.
type stepClaims []*Act

func (c *stepClaims) add(a *Act) {
	if a != nil {
		*c = append(*c, a)
	}
}

func (c stepClaims) owner() *Act {
	if len(c) == 0 {
		return nil
	}
	return c[0]
}

// step walks one step row of the session.
func (m *assembler) step(e domain.LedgerEntry, lr *LedgerRow) {
	agent, n := lr.Agent, lr.SessionStep
	key := turnKey{agent, lr.Epoch}
	m.stepAt[actStepKey{agent, lr.Epoch, e.Step.Step}] = n
	m.lastStep[agent] = n
	m.lastEpoch[agent] = max(m.lastEpoch[agent], lr.Epoch)
	start := m.workStart(lr)
	m.lastAt[agent] = lr.At
	m.turnSummary(key, lr, start, "")
	if m.isInline(agent) {
		m.inlineStep(e, lr, key)
		return
	}
	if held := m.resumed[key]; len(held) > 0 {
		// the commit's crash records of the turn this step resumes, before
		// the step (domain.CrashBeforeStep), each told at its own row
		delete(m.resumed, key)
		at := m.at
		for _, c := range held {
			m.at = c.Pos
			m.crash(c)
			m.early[c.Pos] = true
		}
		m.at = at
	}
	f := m.factsOf(agent)
	ab, seen := m.turnOf[key]
	first := false
	if !seen {
		if f.cur == nil || !f.open() {
			ab = m.begin(agent, lr.Epoch, start, e.Pos)
			first = true
		} else {
			ab = f.cur
		}
		m.turnOf[key] = ab
		t := m.book.turns[key]
		t.activity = ab.a.ID
		ab.turns = append(ab.turns, t)
	}
	m.book.turns[key].activity = ab.a.ID
	ab.steps = append(ab.steps, n)
	m.stepOf[n] = ab
	for _, a := range m.door[agent] {
		// the step that counts the refusals before it names them
		a.touched, a.Turn = append(a.touched, n), lr.Epoch
		if a.SessionStep == 0 {
			a.SessionStep = n
		}
		m.mark(a)
	}
	delete(m.door, agent)
	ab.stepTurn[n] = lr.Epoch
	ab.changed[n] = lr.Changed
	ab.lastPos = e.Pos
	f.st.Stepped(lr.Final)
	shows := m.shows(agent)
	items := stepItems(e.Step)

	var claims stepClaims
	var fresh []*Act // the acts this step makes, in order
	add := func(a *Act) *Act { fresh = append(fresh, a); return a }

	// what it consumed: a cause, an answer, a timer, a report, a bounce
	for _, c := range lr.Consumed {
		p := m.processed[c.Seq]
		msg := domain.Message{Kind: domain.MessageKind(c.Kind), Payload: p.Payload, FromAgent: c.FromAgent}
		if !first {
			if ans, ok := domain.IsCallAnswer(msg); ok {
				if ref := m.calls[ans.CallID]; ref != nil && ref.agent == agent {
					if ref.approval != nil && ref.approval.Answer == "" {
						claims.add(ref.approval)
					} else {
						claims.add(ref.act)
					}
					continue
				}
			}
			if id, ok := domain.IsCallTimeout(msg); ok && c.FromAgent == agent {
				delete(f.timers, c.Seq)
				if ref := m.calls[id]; ref != nil {
					a := ref.act
					if ref.approval != nil {
						a = ref.approval
					}
					a.Answer = domain.CallSettledTimedOut
					claims.add(a)
				}
				continue
			}
			if domain.IsJoinTimeout(msg) && c.FromAgent == agent {
				delete(f.timers, c.Seq)
				if j := m.joins[c.Seq]; j != nil {
					j.act.Ended = "timed_out"
					j.act.Missing = []string{}
					for _, ch := range j.children {
						if !j.reported[ch] {
							j.act.Missing = append(j.act.Missing, ch)
						}
					}
					t := lr.At.Sub(j.act.At).Milliseconds()
					j.act.WaitedMS = &t
					claims.add(j.act)
				}
				continue
			}
		}
		if c.FromAgent == agent {
			delete(f.timers, c.Seq)
		}
		if (msg.Kind == domain.KindChildReport || msg.Kind == domain.KindChildEvent) && c.FromAgent != "" && !domain.IsChildHeld(msg) {
			f.st.Reported(c.FromAgent)
			for seq, j := range m.joins {
				if j.act.Ended != "" || !contains(j.children, c.FromAgent) {
					continue
				}
				j.reported[c.FromAgent] = true
				m.book.joinAnswers[c.Seq] = j.call
				if m.track != nil {
					m.track.joins[c.Seq] = j.call
				}
				_ = seq
			}
		}
		a := add(m.heard(ab, lr, c, p, shows, first))
		if ab.crashCauses[c.Seq] {
			// a crashed turn's batch, its causes already: the retry read it
			a.Cause = true
		} else if first || len(ab.a.Causes) == 0 && ab.crashes > 0 && len(lr.Consumed) > 0 && m.causeTurn(ab, lr.Epoch) {
			cause := causeOf(c, agent, m.causePreview(a, ab), m.scheduled)
			if cause.Kind == "schedule" {
				cause.Schedule = m.fired[c.Seq]
				m.unfired(c.Seq, firedSite{ab: ab, cause: len(ab.a.Causes), batch: -1})
			}
			ab.a.Causes = append(ab.a.Causes, cause)
			a.Cause = true
			if from := m.stepOf[c.FromStep]; c.FromAgent == agent && c.FromStep > 0 && from != nil && from != ab && ab.a.Follows == nil {
				// its own timer, delivered to it idle: the activity that set it
				ab.a.Follows = &ActivityFollows{Activity: from.a.ID, Step: c.FromStep}
			}
		}
	}

	// what the model said and called
	text := assistantText(items)
	var calls, results []domain.Item
	for _, it := range items {
		switch it.Type {
		case domain.ItemFunctionCall:
			calls = append(calls, it)
		case domain.ItemFunctionCallResult:
			results = append(results, it)
		}
	}
	var said *Act
	var attributed int64 // the costs the step's acts carry
	if rsps := modelResponses(items); len(rsps) > 0 {
		// a model call is an act every time (V1): what served it, its
		// tokens, cost and time, what it wrote and which tools it chose;
		// the calls and the reply that follow from it are acts of their own
		m.flushPending(ab)
		for _, rsp := range rsps {
			a := add(m.newAct(ab, ActSaid, lr.At, lr.Epoch, n))
			a.Model, a.Provider, a.Calls = rsp.model, rsp.provider, rsp.calls
			a.TokensIn, a.TokensOut, a.TokensCached = rsp.usage.Input+rsp.usage.CacheRead+rsp.usage.CacheWrite, rsp.usage.Output, rsp.usage.CacheRead
			a.CostMicros = rsp.cost
			attributed += rsp.cost
			if shows && rsp.text != "" {
				a.Text = previewText(rsp.text)
			}
			a.Refs = &ActRefs{Exchange: rsp.exchange}
			if a.Refs.Exchange == "" {
				a.Refs = m.refsOf(n, "")
			}
			if prev, ok := m.prevAt[key]; ok && len(rsps) == 1 {
				// the time from the turn's step before to the step that
				// recorded the response
				d := lr.At.Sub(prev).Milliseconds()
				a.DurationMS = &d
			}
			said = a
		}
		if text != "" && len(calls) == 0 {
			ab.pending = &pendingText{step: n, at: lr.At, turn: lr.Epoch, text: text, exch: m.exchanges[n], told: said, key: m.nextKey()}
		}
	} else {
		if text != "" && len(calls) > 0 {
			said = add(m.newAct(ab, ActSaid, lr.At, lr.Epoch, n))
			if shows {
				said.Text = previewText(text)
			}
			said.Refs = m.refsOf(n, "")
		}
		if text != "" && len(calls) == 0 {
			m.flushPending(ab)
			ab.pending = &pendingText{step: n, at: lr.At, turn: lr.Epoch, text: text, exch: m.exchanges[n], key: m.nextKey()}
		}
		if len(calls) > 0 {
			m.flushPending(ab)
		}
	}
	for _, it := range calls {
		add(m.call(ab, lr, it, shows))
	}

	// results, wherever the call was made
	for _, it := range results {
		ref := m.calls[it.CallID]
		if ref == nil || ref.agent != agent {
			continue
		}
		m.result(ref, it, lr, shows)
		attributed += ref.act.resultCost
		claims.add(ref.act)
	}

	// a fold made without the model is told in its own words: a real fold is
	// a model call (said, with its model, tokens and cost), and this has none
	for _, note := range e.Step.Notes {
		if k, ok := domain.LoopNoteKind(note.Type); ok && k == domain.LedgerEventCompacted {
			var body struct {
				Model        string `json:"model"`
				Cause        string `json:"cause"`
				FromEpoch    int64  `json:"from_epoch"`
				ThroughEpoch int64  `json:"through_epoch"`
			}
			if json.Unmarshal(note.Body, &body) == nil && body.Model == "none" {
				a := add(m.newAct(ab, ActNoted, lr.At, lr.Epoch, n))
				a.Text = "Folded turns " + strconv.FormatInt(body.FromEpoch, 10) + "–" + strconv.FormatInt(body.ThroughEpoch, 10) + " without the model: it returned no summary (" + body.Cause + ")"
			}
		}
	}

	// the held calls the step met
	for _, ev := range heldFacts(e) {
		id := callIDOf(ev.Payload)
		ref := m.calls[id]
		if ref == nil {
			continue
		}
		var body struct {
			Reason      string                `json:"reason"`
			Correlation string                `json:"correlation"`
			Prompt      string                `json:"prompt"`
			By          string                `json:"by"`
			Kind        string                `json:"kind"`
			To          *domain.CallAddressee `json:"to"`
			Connection  string                `json:"connection"`
		}
		_ = json.Unmarshal(ev.Payload, &body)
		switch ev.Kind {
		case domain.LedgerEventCallRequested:
			f.st.Hold(id)
			ab.waiting[lr.Epoch] = true
			ref.heldAt = lr.At
			switch {
			case body.Correlation != "" && m.agentOf(body.Correlation).ID != "":
				ref.act.Kind, ref.act.To, ref.servedBy = ActAsked, body.Correlation, body.Correlation
				if shows {
					ref.act.detail = callDetail(ref.args)
				}
				if m.isInline(body.Correlation) {
					ref.act.Served = &ActServed{Actor: body.Correlation, Name: m.agentOf(body.Correlation).DisplayName()}
				}
			case body.Reason == string(domain.HoldClient):
				ref.act.Kind, ref.act.to = ActAskedPerson, body.To
			default:
				ref.act.Kind = ActAsked
			}
			claims.add(ref.act)
		case domain.LedgerEventApprovalRequested:
			f.st.Hold(id)
			ab.waiting[lr.Epoch] = true
			ref.heldAt = lr.At
			// the call waits on a person's approval: one act, the call's
			// own, while it waits and once it is answered (V15)
			ap := ref.act
			ap.Kind, ap.Type, ap.to = ActAskedPerson, "approval", body.To
			if shows {
				ap.Text = previewText(body.Prompt)
			}
			ref.approval = ap
			claims.add(ap)
		case domain.LedgerEventApprovalGranted, domain.LedgerEventApprovalDenied, domain.LedgerEventApprovalTimedOut:
			f.st.Settle(id)
			if ap := ref.approval; ap != nil {
				ap.AnsweredBy, ap.Answer = body.By, domain.CallSettlement(ev.Kind)
				if !ref.heldAt.IsZero() {
					w := lr.At.Sub(ref.heldAt).Milliseconds()
					ap.WaitedMS = &w
				}
				claims.add(ap)
			}
		case domain.LedgerEventCallAnswered, domain.LedgerEventCallTimedOut:
			f.st.Settle(id)
			ref.act.AnsweredBy, ref.act.Answer = body.By, domain.CallSettlement(ev.Kind)
			if ref.act.Kind == ActAskedPerson && !ref.heldAt.IsZero() {
				w := lr.At.Sub(ref.heldAt).Milliseconds()
				ref.act.WaitedMS = &w
			}
			claims.add(ref.act)
		}
	}

	// the step's own summary leads an actor's step
	if lr.Summary != "" {
		a := m.newAct(ab, ActNoted, lr.At, lr.Epoch, n)
		a.Text = lr.Summary
		fresh = append([]*Act{a}, fresh...)
	}

	owner := claims.owner()
	if owner == nil && len(fresh) > 0 {
		owner = fresh[0]
	}
	// what it sent, and the rest of what its commit wrote
	var minor []actExtra
	var timersSet []time.Time
	var outcome *ActOutcome
	reported := false
	for _, s := range lr.Sent {
		if s.Outbox && s.Kind == string(domain.KindChildReport) {
			reported = true
		}
	}
	for _, s := range lr.Sent {
		raw := m.sentRows[s.Pos]
		switch {
		case s.Outbox:
			switch s.Kind {
			case "reply", string(domain.KindChildReport):
				var p struct {
					Text    string `json:"text"`
					Interim bool   `json:"interim"`
				}
				_ = json.Unmarshal(shownPayload(m.r.c, raw), &p)
				if p.Interim {
					if said == nil {
						said = add(m.newAct(ab, ActSaid, lr.At, lr.Epoch, n))
						if shows {
							said.Text = previewText(p.Text)
						}
						if owner == nil {
							owner = said
						}
					}
					continue
				}
				a := m.reply(ab, lr, s, p.Text, shows)
				add(a)
				if owner == nil {
					owner = a
				}
			case domain.OutboxCallWaiting, domain.OutboxCallSettled, "error":
				// a hold's echo to the outside, a failure's: told by the acts that hold them
			case string(domain.LedgerEventStatus):
				if !owner.toldBy("set_status") {
					minor = append(minor, actExtra{kind: extraStatus, preview: s.Preview, mechanical: true})
				}
			case domain.KindOutcome:
				var o ActOutcome
				_ = json.Unmarshal(shownPayload(m.r.c, raw), &o)
				if !shows {
					o.Summary = ""
				}
				outcome = &o
				minor = append(minor, actExtra{kind: extraOutcome, typ: o.Status, op: o.EndReason, preview: previewText(o.Summary), lifecycle: true})
			default:
				minor = append(minor, actExtra{kind: extraPosted, typ: s.Kind, preview: s.Preview})
			}
		case s.Spawn:
			child := s.ToAgent
			if def, ok := m.r.definitionOf(m.agentOf(child)); !ok || def.Reports() {
				f.st.Spawned(child)
			}
			if m.started[child] != nil {
				continue
			}
			a := m.newAct(ab, ActStarted, lr.At, lr.Epoch, n)
			a.To, a.Type = child, m.agentOf(child).Template()
			m.started[child] = a
			add(a)
			if owner == nil {
				owner = a
			}
		case s.ToAgent == agent && s.Kind == string(domain.KindTerminate):
			// it closes itself (its work done, a close on its report): the
			// activity lasts until the close
			f.st.Closing = true
		case s.ToAgent == agent:
			// a message to itself: a timer, a held call's timeout, a join's deadline
			f.timers[s.Pos] = true
			var p struct {
				Kind     string   `json:"kind"`
				Children []string `json:"children"`
			}
			_ = json.Unmarshal(raw.Payload, &p)
			switch {
			case p.Kind == domain.WakeJoinTimeout:
				if j := m.pendingJoin(ab); j != nil {
					j.children = p.Children
					m.joins[s.Pos] = j
				}
			case p.Kind == domain.WakeCallTimeout || p.Kind == domain.WakeApprovalTimeout:
			default:
				minor = append(minor, actExtra{kind: extraTimer, at: s.DeliverAt})
				if s.DeliverAt != nil {
					timersSet = append(timersSet, *s.DeliverAt)
				}
			}
		case s.Kind == string(domain.KindChildEvent) && s.ToAgent == m.agentOf(agent).ParentID:
			// its own lifecycle, told to its parent
			var ev domain.ChildEvent
			_ = json.Unmarshal(shownPayload(m.r.c, raw), &ev)
			told := actExtra{kind: extraTold, to: s.ToAgent, typ: ev.Event, count: int(ev.SpentMicros), lifecycle: true}
			if ev.Event == domain.ChildEventHeld && ev.Hold != nil {
				told.preview = ev.Hold.Tool
			}
			minor = append(minor, told)
		case s.Kind == string(domain.KindBoot) && m.started[s.ToAgent] != nil:
			// a spawn's first message: its task
			st := m.started[s.ToAgent]
			var p struct {
				Task string `json:"task"`
			}
			if json.Unmarshal(raw.Payload, &p) == nil && p.Task != "" && shows {
				st.Preview = previewText(p.Task)
				m.mark(st)
			}
		case m.servedSend(raw.Payload):
			// a held call's send to the actor that serves it: the asked act's,
			// its kind the operation asked for
			m.calls[heldCallOfSend(raw.Payload)].act.Type = s.Kind
			m.mark(m.calls[heldCallOfSend(raw.Payload)].act)
		case s.Kind == string(domain.KindChildReport) && reported:
			// the report's copy to the parent: the replied act's
		default:
			x := actExtra{kind: extraSent, to: s.ToAgent, typ: s.Kind, preview: s.Preview, via: s.Via}
			if cp, text, ok := m.sentCopy(lr, s, raw); ok {
				// a copy of a message, told in words (V17)
				x.copy, x.preview = cp, ""
				if shows {
					x.preview = text
				}
			}
			if owner.toldBy("send", "close") {
				continue // the framework tool's act says it (V7)
			}
			if owner != nil && owner.Kind == ActCalled {
				minor = append(minor, x)
				continue
			}
			a := m.newAct(ab, ActSent, lr.At, lr.Epoch, n)
			a.To, a.Type, a.Preview, a.Copy = s.ToAgent, s.Kind, x.preview, x.copy
			add(a)
			if owner == nil {
				owner = a
			}
		}
	}
	for _, w := range lr.Withdrawn {
		delete(f.timers, w.Seq)
		if j := m.joins[w.Seq]; j != nil && j.act.Ended == "" {
			// a join met: the step that took its last report withdrew its deadline
			j.act.Ended = "reported"
			j.act.touched = append(j.act.touched, n)
			m.mark(j.act)
			t := lr.At.Sub(j.act.At).Milliseconds()
			j.act.WaitedMS = &t
		}
		minor = append(minor, actExtra{kind: extraWithdrew, typ: w.Kind, preview: withdrawnWhat(m.sentRows[w.Pos].Payload, m.calls), mechanical: true})
	}
	for _, rm := range lr.Remembered {
		if owner.toldBy("remember", "forget") {
			continue // the framework tool's act says it (V7)
		}
		minor = append(minor, actExtra{kind: extraRemembered, key: rm.Key, op: rm.Op, scope: rm.Scope})
	}
	for _, b := range lr.Bound {
		minor = append(minor, actExtra{kind: extraBound, key: b.Address, mechanical: owner != nil && owner.Kind == ActStarted})
	}
	for _, mk := range lr.Marks {
		switch mk.Kind {
		case "refusal":
			a := m.newAct(ab, ActRefused, lr.At, lr.Epoch, n)
			a.Type = mk.Detail
			add(a)
			if owner == nil {
				owner = a
			}
		case "cap":
			minor = append(minor, actExtra{kind: extraCap, typ: mk.Detail})
		}
	}
	if lr.Changed && m.r.activityKind(m.agentOf(agent)) != domain.DefinitionAgent && owner == nil && len(minor) == 0 && !lr.Closed {
		owner = add(m.newAct(ab, ActChanged, lr.At, lr.Epoch, n))
	}
	if lr.Closed {
		x := actExtra{kind: extraClosed, count: len(f.timers), lifecycle: len(f.timers) == 0}
		if owner == nil {
			a := add(m.newAct(ab, ActClosed, lr.At, lr.Epoch, n))
			a.Pending = len(f.timers)
			a.lifecycle = len(f.timers) == 0 // timers left pending are worth a look
			owner = a
		} else {
			minor = append(minor, x)
		}
		// a closed actor's own messages will never come due
		f.timers = map[int64]bool{}
		f.st.Closed()
	}
	if owner == nil && len(minor) > 0 {
		// a step whose only facts are lesser ones is told by the first
		x := minor[0]
		minor = minor[1:]
		a := m.newAct(ab, x.actKind(), lr.At, lr.Epoch, n)
		a.extras = append(a.extras, x)
		a.Mechanical = x.mechanical
		a.lifecycle = x.lifecycle
		x.fill(a)
		add(a)
		owner = a
	}
	// every act this step made or touched names it
	for _, a := range append(append([]*Act{}, claims...), fresh...) {
		a.touched = append(a.touched, n)
		m.mark(a)
	}
	m.markAB(ab)
	if rest := lr.CostMicros - attributed; rest != 0 && owner != nil {
		// what else the step cost (an extension's report, a call a signal
		// cut): its owner's, so an activity's cost is its acts'
		owner.CostMicros += rest
	}
	m.prevAt[key] = lr.At
	if owner != nil {
		owner.touched = append(owner.touched, n)
		owner.extras = append(owner.extras, minor...)
		owner.Timers = append(owner.Timers, timersSet...)
		if outcome != nil {
			owner.Outcome = outcome
		}
		if ab.owner[n] == nil {
			ab.owner[n] = owner
		}
	}
	if lr.Final {
		m.flushPending(ab)
	}
}

// heard is the act of a message the step consumed: a cause of the
// activity, a message that arrived while it was busy, a report, a timer, a
// bounce.
func (m *assembler) heard(ab *activityB, lr *LedgerRow, c LedgerConsumed, p domain.LedgerEntry, shows bool, first bool) *Act {
	kind := ActHeard
	if c.Kind == string(domain.KindUndeliverable) {
		kind = ActBounced
	}
	a := m.newAct(ab, kind, lr.At, lr.Epoch, lr.SessionStep)
	a.From, a.Type = c.FromAgent, c.Kind
	if c.FromAgent == "" && c.Speaker != nil {
		a.From = c.Speaker.Participant
	}
	if shows {
		a.Preview = c.Preview
		switch domain.MessageKind(c.Kind) {
		case domain.KindBoot:
			var b struct {
				Task string `json:"task"`
			}
			if json.Unmarshal(shownPayload(m.r.c, p), &b) == nil {
				a.Preview = previewText(b.Task)
			}
		case domain.KindUndeliverable:
			if u, err := domain.ParseUndeliverable(p.Payload); err == nil {
				a.To, a.Type = u.To.ID, string(u.Kind)
				a.Preview = PayloadPreview(u.Payload)
				a.Error = u.Reason
			}
		}
	}
	if cp, text, ok := m.heardCopy(c, p); ok {
		// a copy of another message (V17): what it says, never its JSON;
		// an activity that only read copies is bookkeeping
		a.Copy, a.Preview, a.lifecycle = cp, "", true
		if shows {
			a.Preview = text
		}
	}
	switch domain.MessageKind(c.Kind) {
	case domain.KindInbox:
		// an operator's inbox control, applied in this step: in words
		var set domain.InboxSet
		_ = json.Unmarshal(shownPayload(m.r.c, p), &set)
		a.Inbox = &ActInbox{Refuse: append([]string{}, set.Refuse...)}
		if shows {
			a.Inbox.Reason, a.Inbox.Message = set.Reason, set.Message
		}
		a.Preview = ""
	case domain.KindInboxRefused:
		// the door's record of a refusal, counted by this step: bookkeeping
		// (the refusal itself is the refused act)
		var r domain.InboxRefusedPayload
		_ = json.Unmarshal(p.Payload, &r)
		a.Role, a.Preview, a.Mechanical, a.lifecycle = r.Role, "", true, true
	case domain.KindBoot, domain.KindUnpark:
		a.lifecycle = true
	case domain.KindChildEvent:
		a.lifecycle = true
		var ev domain.ChildEvent
		if json.Unmarshal(shownPayload(m.r.c, p), &ev) == nil {
			a.Event, a.SpentMicros = ev.Event, ev.SpentMicros
			if ev.Event == domain.ChildEventHeld && ev.Hold != nil {
				a.Preview = ev.Hold.Tool // the tool it asked its parent to approve
			}
			if shows && ev.Error != "" {
				a.Error = previewText(ev.Error)
			}
		}
	case domain.KindWake:
		// the framework's own wakes: a parent's checkup on a child, a
		// retry of a turn the model held off (a held call's timeout and a
		// join's deadline are told by the acts they settle)
		var w struct {
			Kind  string `json:"kind"`
			Child string `json:"child"`
		}
		if json.Unmarshal(p.Payload, &w) == nil && (w.Kind == domain.WakeCheckup || w.Kind == domain.WakeRetry) {
			a.Event, a.To = w.Kind, w.Child
			a.lifecycle = w.Kind == domain.WakeRetry
		}
		// any other wake of the framework's is its own timer: its words,
		// never its JSON
		var t struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(p.Payload, &t)
		a.Preview = ""
		if shows {
			a.Preview = previewText(t.Text)
		}
	case domain.KindTerminate:
		a.lifecycle = true
		var t struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(shownPayload(m.r.c, p), &t) == nil {
			a.EndReason = t.Reason
		}
		// the limit a sweeper's stop reached (V8): the actor's own
		if src, ok := m.cascaded[c.Seq]; ok {
			a.EndCause = &ActEndCause{Kind: EndCauseParentClosed, Parent: src.actor, Step: src.step}
		} else if a.EndReason == domain.EndReasonTerminated && c.FromAgent == lr.Agent && c.FromStep == 0 {
			a.EndCause = &ActEndCause{Kind: EndCauseTerminated}
			if c.Speaker != nil {
				a.EndCause.By = c.Speaker.Participant
			}
		}
		me := m.agentOf(lr.Agent)
		switch a.EndReason {
		case domain.EndReasonIdle:
			if d := me.Idle.D(); d > 0 {
				a.Limit = Elapsed(d.Milliseconds())
			}
		case domain.EndReasonMaxLifetime:
			if !me.MaxLifetimeAt.IsZero() && me.MaxLifetimeAt.After(me.CreatedAt) {
				a.Limit = Elapsed(me.MaxLifetimeAt.Sub(me.CreatedAt).Milliseconds())
			}
		}
	}
	x := actExtra{kind: extraHeard, speaker: c.Speaker, self: c.FromAgent == lr.Agent, own: c.FromAgent == lr.Agent && c.FromStep > 0, schedule: c.Speaker != nil && m.scheduled(c.Speaker.Participant)}
	if x.schedule {
		x.key = m.fired[c.Seq]
		m.unfired(c.Seq, firedSite{act: a, cause: -1, batch: -1, heard: true})
	}
	switch c.Kind {
	case domain.LedgerEventParticipantJoined, domain.LedgerEventParticipantLeft, domain.LedgerEventParticipantIdentified:
		// the session's own news of who is in it: bookkeeping
		var j struct {
			Participant string `json:"participant"`
			Role        string `json:"role"`
			Name        string `json:"name"`
		}
		_ = json.Unmarshal(p.Payload, &j)
		x.key, x.typ, x.to = j.Name, j.Role, j.Participant
		a.Mechanical = true
	}
	a.extras = append(a.extras, x)
	return a
}

// sentCopy is a message a step sent as a copy of another (V17): a heard
// entry or a relay's re-emission (copyOf), else one of its own outbox
// entries delivered through a binding (a listener's wiretap of its
// replies: the same kind and body as an entry of the same step). The
// receiver's heard act reads it back (heardCopy).
func (m *assembler) sentCopy(lr *LedgerRow, s LedgerSent, raw domain.LedgerEntry) (*ActCopy, string, bool) {
	payload := shownPayload(m.r.c, raw)
	if cp, text, ok := m.copyOf(s.Kind, lr.Agent, payload); ok {
		m.copies[s.Pos] = sentCopyOf{cp, text}
		return cp, text, true
	}
	for _, o := range lr.Sent {
		if o.Outbox && o.Kind == s.Kind && bytes.Equal(m.sentRows[o.Pos].Payload, raw.Payload) {
			cp := &ActCopy{Kind: CopyOutbox, Type: s.Kind, From: lr.Agent, FromKind: "actor"}
			m.copies[s.Pos] = sentCopyOf{cp, PayloadPreview(payload)}
			return cp, PayloadPreview(payload), true
		}
	}
	return nil, "", false
}

// heardCopy is a consumed message as a copy of another (V17): the copy its
// sender's step sent, else one copyOf reads from its body.
func (m *assembler) heardCopy(c LedgerConsumed, p domain.LedgerEntry) (*ActCopy, string, bool) {
	if x, ok := m.copies[c.Seq]; ok {
		return x.copy, x.text, true
	}
	return m.copyOf(c.Kind, c.FromAgent, shownPayload(m.r.c, p))
}

// sentCopyOf is a copy a step sent, by the position of its message.
type sentCopyOf struct {
	copy *ActCopy
	text string
}

// copyOf reads a message of kind from an actor as a copy of another
// message (V17), and its text in short: an agent's heard entry
// (domain.TypeHeard, domain.HeardBody) or a relay's re-emission (a message
// from a relay whose body carries from and message_id, the relay's own
// shape, sdk/src/relay.ts). false: it is no copy.
func (m *assembler) copyOf(kind, from string, payload json.RawMessage) (*ActCopy, string, bool) {
	if from == "" {
		return nil, "", false
	}
	if kind == domain.TypeHeard {
		var h domain.HeardBody
		if json.Unmarshal(payload, &h) != nil || h.Type == "" {
			return nil, "", false
		}
		var sender struct {
			Participant string `json:"participant"`
			Actor       string `json:"actor"`
		}
		_ = json.Unmarshal(h.Sender, &sender)
		cp := &ActCopy{Kind: CopyHeard, Type: h.Type, FromKind: "outside"}
		switch {
		case sender.Participant != "":
			cp.From, cp.FromKind = sender.Participant, "person"
		case sender.Actor != "" || h.From != "":
			cp.From, cp.FromKind = cmp.Or(sender.Actor, h.From), "actor"
		}
		return cp, PayloadPreview(h.Body), true
	}
	if m.r.kindOf(m.agentOf(from)) != "relay" {
		return nil, "", false
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(payload, &body) != nil {
		return nil, "", false
	}
	if _, ok := body["message_id"]; !ok {
		return nil, "", false
	}
	var who struct {
		Participant string `json:"participant"`
		Actor       string `json:"actor"`
	}
	if json.Unmarshal(body["from"], &who) != nil {
		return nil, "", false
	}
	cp := &ActCopy{Kind: CopyRelay, Type: kind, FromKind: "outside"}
	switch {
	case who.Participant != "":
		cp.From, cp.FromKind = who.Participant, "person"
	case who.Actor != "":
		cp.From, cp.FromKind = who.Actor, "actor"
	}
	for _, k := range []string{"from", "message_id", "message_pos"} {
		delete(body, k)
	}
	rest, _ := json.Marshal(body)
	return cp, PayloadPreview(rest), true
}

// lifecyclePreview is a heard act's preview as its cause says it: the
// framework's lifecycle messages in words (a child's event, a stop's
// reason), never their JSON; any other its preview.
func lifecyclePreview(a *Act) string {
	switch {
	case a.Type == string(domain.KindChildEvent) && a.Event != "":
		return plainParts(eventParts(a.Event, a.SpentMicros, a.Error, a.Preview))
	case a.Type == string(domain.KindTerminate):
		return endReasonWords(a.EndReason)
	case a.Type == string(domain.KindInbox) && a.Inbox != nil:
		return plainParts(inboxParts(a.Inbox, Part{K: "text", V: "set it"}))
	}
	return a.Preview
}

// causePreview is a heard act's preview as its cause says it: a kind the
// framework tells in words (heardKinds) by those words, never its JSON.
func (m *assembler) causePreview(a *Act, ab *activityB) string {
	p := lifecyclePreview(a)
	if heardKinds[a.Type] != kindWords || p != a.Preview || a.Copy != nil {
		return p
	}
	c := heardWords(a, ab, m.namer())
	if text := strings.TrimSpace(plainParts(c.Parts)); text != "" {
		return text
	}
	return c.Verb
}

// plainParts is parts as plain text.
func plainParts(parts []Part) string {
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.V)
	}
	return b.String()
}

// causeOf is a consumed message as the activity's cause; scheduled says a
// participant is the app's own identity a schedule posts as.
func causeOf(c LedgerConsumed, agent, preview string, scheduled func(participant string) bool) ActivityCause {
	out := ActivityCause{Type: c.Kind, Preview: preview}
	switch {
	case c.Kind == string(domain.KindBoot) && c.FromAgent == "":
		out.Kind = "start"
	case c.Kind == string(domain.KindTerminate) && c.FromAgent == agent && c.FromStep == 0:
		// a stop posted in its name from outside (a session's close, an
		// operator's): no step of its own sent it
		out.Kind = "service"
	case c.FromAgent == agent:
		out.Kind, out.From = "timer", agent
	case c.FromAgent != "":
		out.Kind, out.From = "actor", c.FromAgent
	case c.Speaker != nil && scheduled(c.Speaker.Participant):
		out.Kind, out.From = "schedule", c.Speaker.Participant
	case c.Speaker != nil && c.Speaker.Participant != "":
		out.Kind, out.From = "person", c.Speaker.Participant
	default:
		out.Kind = "service"
	}
	return out
}

// call is the act of a call the model made: a spawn starts a child, a join
// waits, any other is a call it ran (its kind changes when the call is
// held: asked of an actor, asked of a person).
func (m *assembler) call(ab *activityB, lr *LedgerRow, it domain.Item, shows bool) *Act {
	ref := &callRef{ab: ab, agent: lr.Agent, tool: it.Name, calledAt: lr.At}
	_ = json.Unmarshal([]byte(it.Arguments), &ref.args)
	kind := ActCalled
	switch it.Name {
	case "spawn":
		kind = ActStarted
	case "join":
		kind = ActWaited
	}
	a := m.newAct(ab, kind, lr.At, lr.Epoch, lr.SessionStep)
	a.Tool, a.CallID = it.Name, it.CallID
	if shows {
		a.ArgsPreview = argsPreview(it.Arguments)
	}
	a.Refs = m.refsOf(lr.SessionStep, it.CallID)
	switch kind {
	case ActStarted:
		if shows {
			a.Preview = previewText(stringArg(ref.args, "task"))
		}
		a.Type = stringArg(ref.args, "template")
		a.To = stringArg(ref.args, "name")
	case ActWaited:
		a.Children = stringsArg(ref.args, "child_ids")
	}
	if detail, ok := frameworkTools[it.Name]; ok {
		// a framework tool, told by what it did (V7): what it is about
		a.detail = stringArg(ref.args, detail)
		if it.Name == "close" {
			a.Children = stringsArg(ref.args, "child_ids")
		}
		if it.Name == "set_status" {
			a.Mechanical = true // a status is bookkeeping, at every depth
		}
	}
	ref.act = a
	m.calls[it.CallID] = ref
	return a
}

// frameworkTools are the framework's own tools whose result is
// bookkeeping (V7), each told by what it did, its JSON result a mechanical
// clause, the same at every depth; by name, the argument that says what
// it was about. spawn and join are acts of their own (started, waited).
var frameworkTools = map[string]string{
	"set_status": "text", "remember": "key", "recall": "key", "forget": "key", "send": "to", "close": "", "end_session": "summary",
}

// toldBy says the act is a call of one of the named framework tools.
func (a *Act) toldBy(tools ...string) bool {
	return a != nil && a.Kind == ActCalled && contains(tools, a.Tool)
}

// result is a call's result, recorded by a later step of its actor (or the
// same one): what it returned, its error, how long it took; a spawn's
// child, a join's children.
func (m *assembler) result(ref *callRef, it domain.Item, lr *LedgerRow, shows bool) {
	a := ref.act
	ref.resultSet = true
	text := it.OutputText()
	_ = json.Unmarshal([]byte(strings.TrimSpace(text)), &ref.result)
	preview, errText, dur := resultOf(it)
	a.DurationMS = dur
	if it.Arbor != nil && it.Arbor.Cost != nil {
		a.resultCost = it.Arbor.Cost.Total
		a.CostMicros += a.resultCost
	}
	if shows {
		a.ResultPreview, a.Error = preview, errText
	}
	if a.DurationMS == nil && !ref.calledAt.IsZero() {
		d := lr.At.Sub(ref.calledAt).Milliseconds()
		a.DurationMS = &d
	}
	if a.Served != nil && errText != "" {
		a.Served.Failed = true
	}
	if raw, ok := ref.result["found"]; ok && a.Tool == "recall" {
		var found bool
		if json.Unmarshal(raw, &found) == nil {
			a.found = &found
		}
	}
	if raw, ok := ref.result["exit"]; ok {
		var exit json.Number
		if json.Unmarshal(raw, &exit) == nil {
			a.exit = exit.String()
		}
	}
	switch a.Kind {
	case ActStarted:
		if id := stringArg(ref.result, "child_id"); id != "" {
			a.To = id
			if old := m.started[id]; old != nil && old != a {
				m.mark(old) // it no longer names the child's first activity
			}
			m.started[id] = a
			if t := stringArg(ref.result, "template"); t != "" {
				a.Type = t
			}
		}
	case ActWaited:
		if w := stringsArg(ref.result, "waiting"); len(w) > 0 {
			a.Children = w
		}
		if note := stringArg(ref.result, "note"); note != "" && shows {
			a.ResultPreview = previewText(note)
		}
	}
	if shows {
		if out := stringArg(ref.result, "output"); out != "" && a.Kind == ActAsked {
			lines := nonEmptyLines(out)
			a.Output = lines[:min(len(lines), OutputLines)]
			a.OutputMore = len(lines) - len(a.Output)
		}
	}
}

// reply is a final reply's act: its text whole, cut past ReplyTextMax; to
// whoever asked (a child's report, its parent). The model's text before it
// is its.
func (m *assembler) reply(ab *activityB, lr *LedgerRow, s LedgerSent, text string, shows bool) *Act {
	a := m.newAct(ab, ActReplied, lr.At, lr.Epoch, lr.SessionStep)
	a.Type = s.Kind
	if s.Kind == string(domain.KindChildReport) {
		a.To = m.agentOf(lr.Agent).ParentID
	}
	if shows {
		a.Text = strings.TrimSpace(text)
		if len(a.Text) > ReplyTextMax {
			cut := ReplyTextMax
			for cut > 0 && !utf8.RuneStart(a.Text[cut]) {
				cut--
			}
			a.Text, a.TextCut = a.Text[:cut], true
		}
		a.Preview = previewText(text)
	}
	if p := ab.pending; p != nil {
		if ab.owner[p.step] == nil {
			ab.owner[p.step] = a
		}
		if p.told != nil {
			// the model call's text is the reply (part c): the model act
			// says it replied, the reply carries the text, never twice
			p.told.replied, p.told.Text = true, ""
		}
		a.SessionStep, a.At = p.step, p.at
		a.Refs = m.refsOf(p.step, "")
		if p.told == nil {
			// the said act a shorter ledger told the text as is this reply
			// now: it keeps that act's key
			a.Key = p.key
		}
		ab.pending = nil
	}
	ab.replied = true
	return a
}

// flushPending tells the model's waiting text as what it said: no reply
// followed it.
func (m *assembler) flushPending(ab *activityB) {
	p := ab.pending
	if p == nil {
		return
	}
	ab.pending = nil
	if p.told != nil {
		return // its model call's act tells it
	}
	a := &Act{Key: p.key, Kind: ActSaid, At: p.at, Turn: p.turn, SessionStep: p.step, Rest: []Clause{}, Steps: []StepSpan{}}
	if m.shows(ab.a.Actor) {
		a.Text = previewText(p.text)
	}
	a.Refs = m.refsOf(p.step, "")
	// in the order it happened: before the acts of the steps after it
	idx := len(ab.acts)
	for i, x := range ab.acts {
		if x.SessionStep > p.step {
			idx = i
			break
		}
	}
	ab.acts = append(ab.acts[:idx], append([]*Act{a}, ab.acts[idx:]...)...)
	m.place(ab, a)
	m.markAB(ab)
	if ab.owner[p.step] == nil {
		ab.owner[p.step] = a
	}
}

// pendingJoin is ab's newest waited act with no deadline wake yet.
func (m *assembler) pendingJoin(ab *activityB) *joinRef {
	for i := len(ab.acts) - 1; i >= 0; i-- {
		a := ab.acts[i]
		if a.Kind != ActWaited {
			continue
		}
		for _, j := range m.joins {
			if j.act == a {
				return nil
			}
		}
		return &joinRef{act: a, call: a.CallID, reported: map[string]bool{}}
	}
	return nil
}

// servedSend says a message is a held call's send to the actor serving it
// (its payload names the call: {call: {id}}).
func (m *assembler) servedSend(payload json.RawMessage) bool {
	id := heldCallOfSend(payload)
	return id != "" && m.calls[id] != nil
}

// heldCallOfSend is the call a held call's send names ({call: {id}}).
func heldCallOfSend(payload json.RawMessage) string {
	var p struct {
		Call struct {
			ID string `json:"id"`
		} `json:"call"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return ""
	}
	return p.Call.ID
}

// inlineStep folds an inline actor's step under the act it serves: the
// call its turn took (the asked act), the spawn that started it, or else
// an act of its parent's of its own.
func (m *assembler) inlineStep(e domain.LedgerEntry, lr *LedgerRow, key turnKey) {
	n := lr.SessionStep
	fold := m.inlineAct[key]
	if fold == nil {
		for _, c := range lr.Consumed {
			p := m.processed[c.Seq]
			if id := heldCallOfSend(p.Payload); id != "" && m.calls[id] != nil {
				fold = m.calls[id].act
				m.book.serves[n] = LedgerServes{CallID: id, Step: c.FromStep}
				if m.track != nil {
					m.track.serves[n] = m.book.serves[n]
				}
				break
			}
			if c.Kind == string(domain.KindBoot) && m.started[lr.Agent] != nil {
				fold = m.started[lr.Agent]
				break
			}
		}
		if fold == nil {
			// a turn of its own (its close, a watcher's notice): an act of
			// its parent's, in the activity it happened in. When the
			// parent's activity is over, it waits for the parent's next
			// one (which, mostly, reads what the turn sent it), else it is
			// a bookkeeping activity of its own at the end (finish).
			parent := m.agentOf(lr.Agent).ParentID
			pf := m.factsOf(parent)
			fold = &Act{Key: m.nextKey(), Kind: ActNoted, At: lr.At, Turn: lr.Epoch, SessionStep: n, Rest: []Clause{}, Steps: []StepSpan{}, From: lr.Agent, Mechanical: true}
			if pf.cur != nil && pf.open() {
				pf.cur.acts = append(pf.cur.acts, fold)
				m.place(pf.cur, fold)
			} else {
				m.waiting[parent] = append(m.waiting[parent], fold)
			}
		}
		m.inlineAct[key] = fold
	}
	for _, s := range lr.Sent {
		if s.Outbox && s.Kind == WorkspaceOpenFact && fold.Kind == ActStarted {
			// a workspace's open, told as what it is (V6)
			var w ActWorkspace
			if json.Unmarshal(shownPayload(m.r.c, m.sentRows[s.Pos]), &w) == nil && w.Repo != "" {
				fold.Workspace = &w
				fold.Preview = ""
			}
		}
	}
	if lr.Summary != "" && fold.Kind == ActNoted && fold.From == lr.Agent {
		fold.Text = lr.Summary
		fold.Mechanical = false
	}
	if lr.Closed && fold.Kind == ActNoted && fold.From == lr.Agent {
		fold.lifecycle = true // its close: bookkeeping, told in its own words
	}
	if fold.Served == nil {
		fold.Served = &ActServed{Actor: lr.Agent, Name: m.agentOf(lr.Agent).DisplayName()}
	}
	m.mark(fold)
	s := fold.Served
	if s.Actor != lr.Agent {
		return
	}
	s.Steps++
	if s.FromStep == 0 {
		s.FromStep = n
	}
	s.ToStep = n
}

// crash is a turn_crashed row: a failure on the actor's activity in
// progress (a turn that crashed before its first step begins one).
func (m *assembler) crash(e domain.LedgerEntry) {
	var p domain.TurnCrashedPayload
	_ = json.Unmarshal(e.Payload, &p)
	m.lastEpoch[e.FromAgent] = max(m.lastEpoch[e.FromAgent], p.Epoch)
	if m.isInline(e.FromAgent) {
		return
	}
	f := m.factsOf(e.FromAgent)
	ab := f.cur
	if ab == nil || !f.open() {
		ab = m.begin(e.FromAgent, p.Epoch, e.At, e.Pos)
	}
	f.st.CrashedTurn()
	m.markAB(ab)
	ab.crashes++
	a := m.newAct(ab, ActCrashed, e.At, p.Epoch, 0)
	// the step that recorded it: the marker the row names, else the newest
	// step of the actor's before it (a record the resuming turn wrote)
	if n, ok := m.stepAt[actStepKey{e.FromAgent, p.Epoch, p.Step}]; ok {
		a.SessionStep = n
	} else {
		a.SessionStep = m.lastStep[e.FromAgent]
	}
	a.touched = append(a.touched, a.SessionStep)
	a.Failure = &ActivityFailure{Code: p.Reason, Reason: p.Error, Attempt: ab.crashes}
	if !m.shows(e.FromAgent) {
		a.Failure.Reason = ""
	}
	// what the turn held: the batch it was claimed with, from its
	// messages' rows (a fork's copied row names the origin's positions)
	shows := m.shows(e.FromAgent)
	take := len(ab.a.Causes) == 0 // no consumption has caused it yet: the batch is its cause
	for _, seq := range p.Batch {
		if e.OriginPos != 0 {
			seq = m.origin[seq]
		}
		row, ok := m.sentRows[seq]
		if !ok || row.Entry != "message" {
			continue
		}
		if row.Speaker != nil {
			m.participant(row.Speaker.Participant) // what the speaker is named, recorded when it is not found
		}
		c := LedgerConsumed{Kind: row.Kind, Seq: seq, FromAgent: row.FromAgent, Speaker: speakerOf(row.Speaker, m.r.get.Session.Participants)}
		if shows {
			c.Preview = PayloadPreview(shownPayload(m.r.c, row))
		}
		cause := causeOf(c, e.FromAgent, c.Preview, m.scheduled)
		if cause.Kind == "schedule" {
			cause.Schedule = m.fired[seq]
			m.unfired(seq, firedSite{act: a, cause: -1, batch: len(a.Batch)})
			if take {
				m.unfired(seq, firedSite{ab: ab, cause: len(ab.a.Causes), batch: -1})
			}
		}
		a.Batch = append(a.Batch, cause)
		if take {
			ab.a.Causes = append(ab.a.Causes, cause)
			ab.crashCauses[seq] = true
		}
	}
	a.BatchMore = p.BatchMore
	a.rowPos = e.Pos
	ab.lastPos = e.Pos
}

// inboxChanged is an inbox entry (domain.InboxPayload), which the step
// that changed the control wrote beside it: a clause of the act that owns
// that step, in words; an operator's write is the heard act's to tell, so
// beside it the entry is bookkeeping.
func (m *assembler) inboxChanged(e domain.LedgerEntry) {
	n := m.lastStep[e.FromAgent]
	ab := m.stepOf[n]
	if ab == nil || ab.owner[n] == nil {
		return
	}
	var ip domain.InboxPayload
	_ = json.Unmarshal(shownPayload(m.r.c, e), &ip)
	x := actExtra{kind: extraInbox, inbox: &ActInbox{Refuse: append([]string{}, ip.Refuse...)}, mechanical: ip.By == domain.InboxByOperator}
	if m.shows(e.FromAgent) {
		x.inbox.Reason, x.inbox.Message = ip.Reason, ip.Message
	}
	ab.owner[n].extras = append(ab.owner[n].extras, x)
	m.markAB(ab)
}

// refusedAtDoor is a refused_at_door event (part b): a user message the
// door turned away, an act refused on the actor's activity in progress,
// else on its next one (mostly the one that counts the refusal's record),
// else on an activity of bookkeeping of its own; the actor's next step,
// which counts it, is its step. It is bookkeeping: an activity holding
// only it and that count is mechanical.
func (m *assembler) refusedAtDoor(e domain.LedgerEntry) {
	if m.isInline(e.FromAgent) {
		return
	}
	var p domain.RefusedAtDoorPayload
	_ = json.Unmarshal(e.Payload, &p)
	a := &Act{Key: m.nextKey(), Kind: ActRefused, At: e.At, Rest: []Clause{}, Steps: []StepSpan{}, Type: "inbox", From: p.Participant, Role: p.Role, lifecycle: true, rowPos: e.Pos}
	if m.shows(e.FromAgent) {
		a.Reason = cmp.Or(p.Reason, p.Message)
	}
	f := m.factsOf(e.FromAgent)
	if f.cur != nil && f.open() {
		f.cur.acts = append(f.cur.acts, a)
		m.place(f.cur, a)
		m.markAB(f.cur)
	} else {
		m.waiting[e.FromAgent] = append(m.waiting[e.FromAgent], a)
	}
	m.door[e.FromAgent] = append(m.door[e.FromAgent], a)
}

// park is a park row: the actor parked; it waits on a person to unpark it.
//
// An activity it begins (the actor has none yet) takes its id from the park
// row's epoch, the turn that wrote it, else the actor's newest the ledger
// names: never the actor's current epoch, which moves once it is unparked.
func (m *assembler) park(e domain.LedgerEntry) {
	m.lastEpoch[e.FromAgent] = max(m.lastEpoch[e.FromAgent], e.Epoch)
	if m.isInline(e.FromAgent) {
		return
	}
	p, _ := domain.ParkFromEvent(e)
	f := m.factsOf(e.FromAgent)
	ab := f.cur
	if ab == nil {
		ab = m.begin(e.FromAgent, cmp.Or(e.Epoch, m.lastEpoch[e.FromAgent]), e.At, e.Pos)
	}
	f.st.Parked = true
	m.markAB(ab)
	a := m.newAct(ab, ActParked, e.At, 0, m.lastStep[e.FromAgent])
	a.touched = append(a.touched, a.SessionStep)
	a.rowPos = e.Pos
	a.Failure = &ActivityFailure{Code: p.Reason, Reason: p.Error}
	if p.Code != "" {
		// a limit at the edge: its code, and the words the person was told
		a.Failure = &ActivityFailure{Code: p.Code, Reason: p.Message, Details: p.Details}
	}
	if !m.shows(e.FromAgent) {
		a.Failure.Reason, a.Failure.Details = "", nil
	}
	ab.lastPos = e.Pos
}

// posOfStep is the position of a session step's row.
func (m *assembler) posOfStep(step int64) int64 {
	if m.judging != nil {
		return m.judging.posOf(step)
	}
	return m.stepPos[step]
}

// openFacts is what settle reads of an actor's outstanding facts: whether
// its activity is not over (actorFacts.open) and who it waits on
// (expecting); from what a book captured on a placement's assembler.
func (m *assembler) openFacts(agent string) (open bool, expecting []ActivityExpected, others bool) {
	if m.judging != nil {
		f := m.judging.facts[agent]
		return f.open, f.expecting, f.others
	}
	f := m.factsOf(agent)
	expecting, others = m.expecting(f)
	return f.open(), expecting, others
}

// changedAt says ab's step s changed the actor's state (a quiet run's
// kind); from the steps a book captured on a placement's assembler.
func (m *assembler) changedAt(ab *activityB, s int64) bool {
	if m.judging != nil {
		return m.judging.changedAt(ab.from, s)
	}
	return ab.changed[s]
}

// workStart is when the work of a step began, read for a turn's first step:
// a step commits after its work (a model call that took ten seconds is in
// no row of its own), so a turn begins when the messages that woke it were
// due, no earlier than its actor's previous step's commit (the wait behind
// its own work is not the work) and no later than the commit. A step that
// consumed nothing, or whose messages the read does not hold, begins at its
// commit.
func (m *assembler) workStart(lr *LedgerRow) time.Time {
	var due time.Time
	for _, c := range lr.Consumed {
		if d, ok := m.due[c.Seq]; ok && d.After(due) {
			due = d
		}
	}
	if due.IsZero() || !due.Before(lr.At) {
		return lr.At
	}
	if prev, ok := m.lastAt[lr.Agent]; ok && due.Before(prev) {
		due = prev
	}
	return due
}

// turnSummary adds a step to its turn's summary.
func (m *assembler) turnSummary(key turnKey, lr *LedgerRow, start time.Time, activity string) {
	t := m.book.turns[key]
	if t == nil {
		t = &bookTurn{ActivityTurn: ActivityTurn{Epoch: lr.Epoch, Woke: lr.Woke, FirstStep: lr.SessionStep, StartedAt: start}, agent: lr.Agent, activity: activity}
		m.book.turns[key] = t
		m.book.order = append(m.book.order, key)
		if m.track != nil {
			m.track.turns[key] = true
		}
		m.agentTurns[key.agent] = append(m.agentTurns[key.agent], key)
	}
	if m.track != nil {
		m.track.turns[key] = true
	}
	t.Steps++
	t.LastStep = lr.SessionStep
	t.CostMicros += lr.CostMicros
	t.steps = append(t.steps, lr.SessionStep)
	if lr.Final {
		at := lr.At
		t.EndedAt = &at
	}
}

// refsOf is an act's references: the model exchange and the HTTP exchanges
// of its step, its call.
func (m *assembler) refsOf(step int64, callID string) *ActRefs {
	r := &ActRefs{Exchange: m.exchanges[step], HTTP: m.http[step], CallID: callID}
	if r.Exchange == "" && len(r.HTTP) == 0 && r.CallID == "" {
		return nil
	}
	return r
}

// finish settles what the walk left open: the steps no act claimed, the
// quiet runs, each act's steps, what waits on a person, the outcomes, the
// judgements, the links, the words.
func (m *assembler) finish(grades []LedgerGrade) {
	r := m.r
	// an inline child's acts (or a refusal at its door) its idle parent
	// never woke after: an activity of bookkeeping of the parent's own, where
	// its next would begin, at the epoch after the newest the ledger names of
	// it (the one its next turn mostly takes, which then keeps the id). It
	// starts at its first act's row: an inline child's step, or a door's
	// refusal, which has no step until the actor's next counts it, so its
	// own event row (rowPos)
	for _, parent := range sortedKeys(m.waiting) {
		epoch, at, pos := m.idleStart(parent)
		m.begin(parent, epoch, at, pos)
	}
	sort.SliceStable(m.book.all, func(i, j int) bool { return m.book.all[i].firstPos < m.book.all[j].firstPos })
	for _, ab := range m.book.all {
		m.flushPending(ab)
	}
	// what waits on a person now: the actors' held calls
	for _, n := range m.needs() {
		n.act.Needs = n.need
		if n.ab.a.Needs == nil {
			n.ab.a.Needs = n.need
		}
	}
	// a started child's own first activity
	firstOf := map[string]string{}
	for _, ab := range m.book.all {
		if _, ok := firstOf[ab.a.Actor]; !ok {
			firstOf[ab.a.Actor] = ab.a.ID
		}
	}
	for child, a := range m.started {
		if !m.isInline(child) {
			a.Activity = firstOf[child]
		}
	}
	m.judge(grades, m, func() []*activityB { return m.book.all }, func(ab *activityB) *activityB { return ab })
	last := map[string]*activityB{}
	for _, ab := range m.book.all {
		last[ab.a.Actor] = ab
	}
	for _, ab := range m.book.all {
		m.settle(ab, last[ab.a.Actor] == ab)
	}
	linkActivities(m.book, m.book.all)
	turnOutcomes(m.book, r)
}

// actNeed is what an act and its activity wait on a person for now.
type actNeed struct {
	act  *Act
	ab   *activityB
	need *ActivityNeed
}

// needs is what waits on a person now, from the actors' held calls, in
// the order the read names them (an activity's need is its first).
func (m *assembler) needs() []actNeed {
	var out []actNeed
	r := m.r
	for _, a := range r.get.Agents {
		for _, h := range domain.Shown(a).Held {
			ref := m.calls[h.CallID]
			if ref == nil {
				continue
			}
			act := ref.act
			if h.Reason == domain.HoldApproval && ref.approval != nil {
				act = ref.approval
			}
			need := &ActivityNeed{Kind: "answer", CallID: h.CallID, Tool: h.Tool, To: needAddressee(h.To)}
			switch {
			case h.Connection != "":
				need.Kind = "connection"
			case h.Reason == domain.HoldApproval:
				need.Kind = "approval"
			}
			if m.shows(a.ID) {
				need.Prompt, need.PromptBy = h.Prompt, "app"
			}
			if need.Prompt == "" {
				// the hold as declared (needsApproval on the tool, a
				// guardrail's approve rule, a client tool) gave no reason:
				// the node says what it waits for
				need.Prompt, need.PromptBy = needWords(need.Kind, h.Tool), "node"
			}
			if !h.RequestedAt.IsZero() {
				at := h.RequestedAt
				need.Since = &at
			}
			if ref.servedBy != "" && h.Reason != domain.HoldApproval {
				continue // an actor serves it, not a person
			}
			out = append(out, actNeed{act, ref.ab, need})
		}
	}
	return out
}

// linkActivities is the links of all's settled activities (in order): a
// step's activity and act, an inline actor's steps by the act they are
// told under (the first that tells them) and its turns' activity, a quiet
// run's steps by their activity.
func linkActivities(b *activityBook, all []*activityB) {
	for _, ab := range all {
		for _, a := range ab.acts {
			for _, s := range ab.steps {
				if ab.settled[s] == a {
					b.link[s] = RowActivity{ID: ab.a.ID, Key: a.Key}
				}
			}
			if s := a.Served; s != nil && s.Steps > 0 {
				for _, t := range b.order {
					if t.agent != s.Actor {
						continue
					}
					for _, st := range b.turns[t].steps {
						if st >= s.FromStep && st <= s.ToStep {
							if _, ok := b.link[st]; !ok {
								b.link[st] = RowActivity{ID: ab.a.ID, Key: a.Key}
							}
						}
					}
				}
				for _, t := range b.order {
					if t.agent == s.Actor {
						if bt := b.turns[t]; bt.activity == "" && bt.FirstStep >= s.FromStep && bt.FirstStep <= s.ToStep {
							bt.activity = ab.a.ID
						}
					}
				}
			}
		}
		for _, q := range ab.a.Quiet {
			for _, s := range ab.steps {
				if s >= q.Steps.From && s <= q.Steps.To && ab.settled[s] == nil {
					b.link[s] = RowActivity{ID: ab.a.ID}
				}
			}
		}
	}
}

// turnOutcomes is every turn settle left without an outcome (an inline
// actor's): done, or running while its actor receives in it now.
func turnOutcomes(b *activityBook, r sessionRead) {
	for _, key := range b.order {
		t := b.turns[key]
		if t.Outcome == "" {
			t.Outcome = OutcomeDone
			if t.EndedAt == nil && domain.Receiving(r.byID[t.agent], r.now) && r.byID[t.agent].Epoch == t.Epoch {
				t.Outcome = OutcomeRunning
			}
		}
	}
}

// settle completes one activity: the steps no act claimed, its quiet runs,
// each act's steps, its totals, its outcome, its words. It reads the walk's
// state and writes only what it derives, each from nothing, so settling the
// same activity again gives the same activity.
func (m *assembler) settle(ab *activityB, last bool) {
	r := m.r
	agent := r.byID[ab.a.Actor]
	factsOpen, expecting, others := m.openFacts(ab.a.Actor)
	ab.a.Quiet, ab.a.Turns = []QuietRun{}, []ActivityTurn{}
	ab.a.Steps, ab.a.CostMicros, ab.a.TokensIn, ab.a.TokensOut, ab.a.ModelCalls, ab.a.ToolCalls = 0, 0, 0, 0, 0, 0
	ab.a.Outcome, ab.a.Expecting, ab.a.Failure, ab.a.EndedAt, ab.a.DurationMS = "", nil, nil, nil, nil
	ab.settled = maps.Clone(ab.owner)
	// a step no act claimed is its turn's neighbour's: the act before it in
	// the turn, else the one after; a turn that told nothing is quiet
	var quiet []*bookTurn
	flushQuiet := func() {
		if len(quiet) == 0 {
			return
		}
		run := QuietRun{Kind: "settled", Count: 0}
		for i, t := range quiet {
			for _, s := range t.steps {
				if m.changedAt(ab, s) {
					run.Kind = "state_only"
				}
			}
			if i == 0 {
				run.Steps.From = t.steps[0]
			}
			run.Steps.To = t.steps[len(t.steps)-1]
			run.Count++
		}
		run.Lead = quietClause(run)
		ab.a.Quiet = append(ab.a.Quiet, run)
		quiet = nil
	}
	for _, t := range ab.turns {
		var prev *Act
		for _, s := range t.steps {
			if o := ab.settled[s]; o != nil {
				prev = o
			} else if prev != nil {
				ab.settled[s] = prev
			}
		}
		var next *Act
		for i := len(t.steps) - 1; i >= 0; i-- {
			s := t.steps[i]
			if o := ab.settled[s]; o != nil {
				next = o
			} else if next != nil {
				ab.settled[s] = next
			}
		}
		if prev == nil {
			quiet = append(quiet, t)
			continue
		}
		flushQuiet()
	}
	flushQuiet()
	// each act's runs of its actor's consecutive steps: the steps it owns
	// (the link's) and every step that recorded something of it, so a step
	// shared by several acts is in each
	named := map[*Act]map[int64]bool{}
	name := func(a *Act, s int64) {
		if named[a] == nil {
			named[a] = map[int64]bool{}
		}
		named[a][s] = true
	}
	mine := map[int64]bool{}
	for _, s := range ab.steps {
		mine[s] = true
		if o := ab.settled[s]; o != nil {
			name(o, s)
		}
	}
	for _, a := range ab.acts {
		for _, s := range a.touched {
			if mine[s] {
				name(a, s)
			}
		}
		if mine[a.SessionStep] {
			name(a, a.SessionStep)
		}
	}
	for _, a := range ab.acts {
		var own []int64
		for _, s := range ab.steps {
			if named[a][s] {
				own = append(own, s)
			}
		}
		a.Steps = stepRuns(own)
		if len(a.Steps) == 0 && a.Served != nil && a.Served.Steps > 0 && a.Kind == ActNoted {
			// an inline child's turn of its own: the steps it is told by
			a.Steps = stepRuns(m.stepsOf(a.Served.Actor, a.Served.FromStep, a.Served.ToStep))
		}
	}
	// the totals and the turns
	for _, t := range ab.turns {
		ab.a.Steps += t.Steps
		ab.a.CostMicros += t.CostMicros
		switch {
		case m.turnReplied(ab, t.Epoch):
			t.Outcome = OutcomeReplied
		case m.turnCrashed(ab, t.Epoch):
			t.Outcome = OutcomeFailed
		case t.EndedAt == nil && domain.Receiving(agent, r.now) && agent.Epoch == t.Epoch:
			t.Outcome = OutcomeRunning
		case t.EndedAt == nil:
			t.Outcome = OutcomeFailed
		case ab.waiting[t.Epoch]:
			t.Outcome = OutcomeWaiting
		case m.turnHanded(ab, t.Epoch):
			t.Outcome = OutcomeHanded
		default:
			t.Outcome = OutcomeDone
		}
		ab.a.Turns = append(ab.a.Turns, t.ActivityTurn)
	}
	// a crash retried when a turn of the actor followed it, or a retry is
	// pending; not when the actor parked after it
	for i, a := range ab.acts {
		if a.Kind != ActCrashed {
			continue
		}
		after := false
		for _, t := range ab.turns {
			if t.Epoch > a.Turn {
				after = true
			}
		}
		for _, b := range ab.acts[i+1:] {
			if b.Kind == ActCrashed {
				after = true
				break
			}
			if b.Kind == ActParked {
				// the turn after it parked the actor: it was not retried
				after = false
				break
			}
		}
		if _, ok := r.get.Retries[ab.a.Actor]; ok && last {
			after = true
		}
		a.Failure.Retrying = after
	}
	open := last && factsOpen
	// a reply is a reply: open only on someone else's work (a child's
	// report, a call another actor serves), it reads replied, expecting them
	yields := open && ab.replied && others
	switch {
	case last && agent.Status == domain.AgentParked && r.get.Parks[agent.ID].Resumable():
		ab.a.Outcome = OutcomeFailed
	case last && agent.Status == domain.AgentParked:
		ab.a.Outcome = OutcomeParked
	case last && domain.Receiving(agent, r.now):
		ab.a.Outcome = OutcomeRunning
	case ab.a.Needs != nil:
		ab.a.Outcome = OutcomeWaitingOnPerson
	case open && !yields:
		ab.a.Outcome = OutcomeWaiting
	case ab.replied:
		ab.a.Outcome = OutcomeReplied
		if yields {
			ab.a.Expecting = expecting
		}
	case m.lastFailed(ab):
		ab.a.Outcome = OutcomeFailed
	default:
		ab.a.Outcome = OutcomeDone
	}
	if ab.a.Outcome == OutcomeFailed || ab.a.Outcome == OutcomeParked {
		for i := len(ab.acts) - 1; i >= 0; i-- {
			if ab.acts[i].Failure != nil {
				ab.a.Failure = ab.acts[i].Failure
				break
			}
		}
	}
	if !open && ab.a.Outcome != OutcomeRunning {
		var end time.Time
		for _, t := range ab.turns {
			if t.EndedAt != nil && t.EndedAt.After(end) {
				end = *t.EndedAt
			}
		}
		for _, a := range ab.acts {
			if (a.Kind == ActCrashed || a.Kind == ActParked) && a.At.After(end) {
				end = a.At
			}
		}
		if end.IsZero() && len(ab.turns) == 0 && len(ab.acts) > 0 {
			// an activity of an inline child's acts alone: over when they are
			end = ab.acts[len(ab.acts)-1].At
		}
		if !end.IsZero() {
			ab.a.EndedAt = &end
		}
	}
	ab.a.Mechanical = bookkeeping(ab.acts)
	// the positions (S18): an act's newest row, the activity's
	ab.a.Pos = ab.lastPos
	for _, a := range ab.acts {
		a.Pos = m.actPos(a)
		ab.a.Pos = max(ab.a.Pos, a.Pos)
	}
	for _, a := range ab.acts {
		ab.a.TokensIn += a.TokensIn
		ab.a.TokensOut += a.TokensOut
		if a.Kind == ActSaid && a.Model != "" {
			ab.a.ModelCalls++
		}
		if a.Tool != "" && a.CallID != "" {
			ab.a.ToolCalls++
		}
	}
	if ab.a.EndedAt != nil {
		d := ab.a.EndedAt.Sub(ab.a.StartedAt).Milliseconds()
		ab.a.DurationMS = &d
	}
	names := m.namer()
	for _, a := range ab.acts {
		a.Rest = []Clause{}
		writeAct(a, ab, names)
	}
}

// actPos is the position of the newest ledger row an act is told from:
// the step rows of its runs and of what it recorded (its call, result,
// answer), a served actor's steps it tells, an event row of its own; a
// judgement with no step of its activity's in its window, its window's end.
func (m *assembler) actPos(a *Act) int64 {
	pos := a.rowPos
	at := func(step int64) {
		if step > 0 {
			pos = max(pos, m.posOfStep(step))
		}
	}
	for _, r := range a.Steps {
		at(r.To)
	}
	if len(a.Steps) == 0 {
		at(a.SessionStep)
		for _, s := range a.touched {
			at(s)
		}
	}
	if s := a.Served; s != nil && s.Steps > 0 {
		at(s.ToStep)
	}
	if pos == 0 && a.Grade != nil {
		pos = a.Grade.ToPos
	}
	return pos
}

// stepRuns is session steps (in order) as runs of consecutive session
// steps (V11): a run names every session step from its first to its last,
// so one actor's steps with another actor's between are two runs.
func stepRuns(steps []int64) []StepSpan {
	out := []StepSpan{}
	for _, s := range steps {
		if n := len(out); n > 0 && out[n-1].To+1 == s {
			out[n-1].To = s
			continue
		}
		out = append(out, StepSpan{From: s, To: s})
	}
	return out
}

// stepsOf is an actor's session steps from from to to, in order.
func (m *assembler) stepsOf(agent string, from, to int64) []int64 {
	var out []int64
	keys, turn := m.agentTurns[agent], func(k turnKey) *bookTurn { return m.book.turns[k] }
	if m.keysOf != nil { // a placement's, over a book's
		keys, turn = m.keysOf(agent), m.turnBy
	}
	for _, k := range keys {
		for _, s := range turn(k).steps {
			if s >= from && s <= to {
				out = append(out, s)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// bookkeeping says an activity's acts are all bookkeeping: each mechanical,
// or of the framework's lifecycle with nothing in its step but more of it
// or the mechanical (a start with the session and nothing else, a stop and
// its close, a child's close read). A start that then sends, spawns or
// replies is not.
func bookkeeping(acts []*Act) bool {
	if len(acts) == 0 {
		return false
	}
	for _, a := range acts {
		if a.Mechanical {
			continue
		}
		if !a.lifecycle {
			return false
		}
		for _, x := range a.extras {
			if !x.mechanical && !x.lifecycle && x.kind != extraHeard {
				return false
			}
		}
	}
	return true
}

// expecting is who the actor's open facts wait on, in tree order: the
// children that owe it a report and the actors serving the calls it holds;
// others says that is all that holds it open. A crash not yet retried, a
// park, a turn not ended or a call no actor serves (a person's, the
// outside's) is its own or a person's to settle, and does not yield to a
// reply.
func (m *assembler) expecting(f *actorFacts) ([]ActivityExpected, bool) {
	if f.st.Crashed || f.st.Parked || f.st.TurnOpen {
		return nil, false
	}
	want := map[string]bool{}
	for _, child := range f.st.OwedBy() {
		want[child] = true
	}
	for _, id := range f.st.Held() {
		ref := m.calls[id]
		if ref == nil || ref.servedBy == "" || ref.approval != nil {
			return nil, false
		}
		want[ref.servedBy] = true
	}
	if len(want) == 0 {
		return nil, false
	}
	var out []ActivityExpected
	for _, a := range m.r.get.Agents {
		if want[a.ID] {
			name := a.DisplayName()
			if name == "" {
				name = a.ID
			}
			out = append(out, ActivityExpected{Actor: a.ID, Name: name})
		}
	}
	return out, true
}

// causeTurn says an activity begun by crashed turns, which consumed
// nothing, takes its causes from the turn epoch: the first that consumed a
// batch.
func (m *assembler) causeTurn(ab *activityB, epoch int64) bool {
	for _, a := range ab.acts {
		if a.Kind == ActHeard && a.Turn != epoch {
			return false
		}
	}
	return true
}

func (m *assembler) turnReplied(ab *activityB, epoch int64) bool {
	for _, a := range ab.acts {
		if a.Kind == ActReplied && a.Turn == epoch {
			return true
		}
	}
	return false
}

func (m *assembler) turnCrashed(ab *activityB, epoch int64) bool {
	for _, a := range ab.acts {
		if a.Kind == ActCrashed && a.Turn == epoch {
			return true
		}
	}
	return false
}

func (m *assembler) turnHanded(ab *activityB, epoch int64) bool {
	for _, a := range ab.acts {
		if a.Turn == epoch && (a.Kind == ActStarted || a.Kind == ActSent) {
			return true
		}
	}
	return false
}

// lastFailed says the activity's last act is a crash it did not retry.
func (m *assembler) lastFailed(ab *activityB) bool {
	for i := len(ab.acts) - 1; i >= 0; i-- {
		a := ab.acts[i]
		if a.Kind == ActCrashed {
			return !a.Failure.Retrying
		}
		if len(a.Steps) > 0 {
			return false
		}
	}
	return false
}

// judge puts each grade on the activity it judged (V16): the activity
// holding the last step of its window's actor (the matcher's, the slice's
// first) in the window, as an act telling the window's steps of that actor
// in that turn; a grade of the whole session (no actor) on the activity
// holding the window's last step. A window with no step of an actor of its
// own (an inline actor's alone, or none read) goes on that actor's last
// activity before the window's end, else the session's last.
//
// src is what it reads of the walk's steps (the reference's walk its own
// state; a placement over a fold's book what the book captured: bookSteps),
// and the activity it reads for the one holding a step (holder: the walk's
// own, or the book's copy of it). all is the activities in order, asked for
// only by a grade whose window holds no step of an activity's; with none,
// no grade is placed. edit gives the activity whose acts a judged act is
// put in (the activity itself in the reference's walk, a copy of the
// book's in a placement, whose kept acts are never changed by a grade).
func (m *assembler) judge(grades []LedgerGrade, src gradeSteps, all func() []*activityB, edit func(*activityB) *activityB) {
	keys := map[string]int{}
	for _, g := range grades {
		actor := ""
		if len(g.Actors) > 0 {
			actor = m.actorID(g.Actors[0])
		}
		// the window's steps: its actor's, or every actor's for the whole
		// session; the activity holding each (compared, never read), and the
		// last step held by one
		var win, turns []int64
		var owners []*activityB
		var held judgeStep
		src.window(g.FromPos, g.ToPos, func(s judgeStep) {
			if actor != "" && s.agent != actor {
				return
			}
			win, owners = append(win, s.step), append(owners, s.owner)
			if actor != "" && !containsInt(turns, s.epoch) {
				turns = append(turns, s.epoch)
			}
			if s.owner != nil {
				held = s
			}
		})
		last, lastAt := held.step, held.at
		// key is what a window step's holder is compared with: the walk's
		// activity holding the last step, else the activity it falls back to
		var into, key *activityB
		if held.owner != nil {
			into, key = src.holder(held), held.owner
		}
		if into == nil {
			// a step's activity is among all, so with no activity there is
			// none, and no grade is placed (the first grade comes here)
			all := all()
			if len(all) == 0 {
				return
			}
			for _, ab := range all {
				if len(g.Actors) > 0 && !contains(g.Actors, ab.a.Actor) && !contains(g.Actors, ab.a.Name) {
					continue
				}
				if ab.firstPos <= g.ToPos {
					into = ab
				}
			}
			if into == nil {
				into = all[len(all)-1]
			}
			key, last = into, 0
		}
		dst := edit(into)
		a := &Act{Key: gradeKey(g, keys), Kind: ActJudged, At: into.a.StartedAt, Rest: []Clause{}, Steps: []StepSpan{}, Eval: g.Eval, Version: g.Version, Score: g.Value, Threshold: g.Threshold}
		if g.Value != nil && g.Threshold != nil {
			p := *g.Value >= *g.Threshold
			a.Passed = &p
		}
		a.Grade = &ActGrade{ID: g.ID, Source: g.Source, FromPos: g.FromPos, ToPos: g.ToPos}
		if !g.At.IsZero() {
			at := g.At
			a.Grade.At = &at
		}
		if g.ID != "" {
			a.Refs = &ActRefs{Grade: g.ID}
		}
		a.Window = &ActWindow{Actor: actor, Turns: append([]int64{}, turns...), Whole: len(g.Actors) == 0}
		if len(win) > 0 {
			a.Window.FromStep, a.Window.ToStep = win[0], win[len(win)-1]
		}
		for i, n := range win {
			if owners[i] == key {
				a.touched = append(a.touched, n) // its steps: the window's, of its activity's actor
			}
		}
		if last > 0 {
			// told beside the step it judged last, at the time the grade
			// was made
			a.SessionStep, a.Turn, a.At = last, into.stepTurn[last], lastAt
			if !g.At.IsZero() {
				a.At = g.At
			}
			idx := len(dst.acts)
			for i, x := range dst.acts {
				if x.SessionStep > last {
					idx = i
					break
				}
			}
			dst.acts = append(dst.acts[:idx], append([]*Act{a}, dst.acts[idx:]...)...)
			continue
		}
		for _, t := range into.turns {
			if t.EndedAt != nil {
				a.At = *t.EndedAt
			}
		}
		dst.acts = append(dst.acts, a)
	}
}

// judgeStep is a step row as judge reads it: its position, its session
// step, its actor and turn, its commit time, and the activity holding it
// (owner, the walk's; nil: none, an inline actor's step) with that
// activity's first position (what finds its copy in a book) and whether
// the step changed the actor's state there (a quiet run's kind). owner is
// compared, never dereferenced outside the walk's mutex.
type judgeStep struct {
	pos, step, epoch int64
	agent            string
	at               time.Time
	owner            *activityB
	first            int64
	changed          bool
}

// gradeSteps is what judge reads of a walk's steps.
type gradeSteps interface {
	// window calls f with each step row whose position is in [from, to],
	// in order
	window(from, to int64, f func(judgeStep))
	// holder is the activity judge reads for the one holding s (nil: none
	// found)
	holder(s judgeStep) *activityB
}

// window is the reference's: the walk's step rows and the activity
// holding each.
func (m *assembler) window(from, to int64, f func(judgeStep)) {
	i := sort.Search(len(m.stepRows), func(i int) bool { return m.stepRows[i] >= from })
	for _, pos := range m.stepRows[i:] {
		if pos > to {
			break
		}
		lr := m.lrows[pos]
		if lr == nil {
			continue
		}
		f(judgeStep{pos: pos, step: lr.SessionStep, epoch: lr.Epoch, agent: lr.Agent, at: lr.At, owner: m.stepOf[lr.SessionStep]})
	}
}

// holder is the reference's: the walk's own activity.
func (m *assembler) holder(s judgeStep) *activityB { return s.owner }

// actorID is an actor's id by its id or its name ("" none).
func (m *assembler) actorID(idOrName string) string {
	if a, ok := m.r.byID[idOrName]; ok {
		return a.ID
	}
	for _, a := range m.r.get.Agents {
		if a.DisplayName() == idOrName {
			return a.ID
		}
	}
	return ""
}

func containsInt(xs []int64, x int64) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// scheduled says a participant is the app's own identity, the one a
// schedule's firing posts as (domain.ScheduleIdentity): its message is a
// tick.
func (m *assembler) scheduled(participant string) bool {
	want := domain.ScheduleIdentity(m.r.get.Session.App).Subject
	p, ok := m.participant(participant)
	return ok && p.Subject == want
}

// namer names an actor by its id, a participant by its id.
func (m *assembler) namer() actNames {
	return actNames{actor: func(id string) string {
		if a := m.agentOf(id); a.ID != "" {
			return a.DisplayName()
		}
		return id
	}, person: func(id string) string {
		if p, ok := m.participant(id); ok {
			switch {
			case p.Name != "":
				return p.Name
			case p.Role != "":
				return Article(p.Role) + " " + p.Role
			}
		}
		return "a person"
	}, byName: func(name string) string {
		if a, ok := m.r.byID[name]; ok {
			return a.ID
		}
		for _, a := range m.r.get.Agents {
			if a.DisplayName() == name {
				return a.ID
			}
		}
		return ""
	}}
}

// public is the activity as served: its acts in order.
func (ab *activityB) public() Activity {
	out := ab.a
	out.Acts = make([]Act, 0, len(ab.acts))
	for _, a := range ab.acts {
		out.Acts = append(out.Acts, *a)
	}
	if out.Turns == nil {
		out.Turns = []ActivityTurn{}
	}
	return out
}

// ---- reading the rows' values ----------------------------------------------

// modelResponse is one model call a step recorded: its response's first
// item names what served it (ItemMeta.Served), its usage and cost, and its
// exchange; the items after it, to the next response, are its text and
// the calls it chose.
type modelResponse struct {
	model, provider, exchange, text string
	usage                           domain.Usage
	cost                            int64
	calls                           []string
}

// modelResponses is the model calls among a step's items.
func modelResponses(items []domain.Item) []modelResponse {
	var out []modelResponse
	var text []string
	flush := func() {
		if len(out) > 0 {
			out[len(out)-1].text = strings.Join(text, " ")
		}
		text = nil
	}
	for _, it := range items {
		if it.Arbor != nil && it.Arbor.Served != nil {
			flush()
			r := modelResponse{model: it.Arbor.Served.Model, provider: it.Arbor.Served.Provider, exchange: it.Arbor.Exchange}
			if it.Arbor.Usage != nil {
				r.usage = *it.Arbor.Usage
			}
			if it.Arbor.Cost != nil {
				r.cost = it.Arbor.Cost.Total
			}
			out = append(out, r)
		}
		if len(out) == 0 {
			continue
		}
		switch {
		case it.Type == domain.ItemFunctionCall:
			out[len(out)-1].calls = append(out[len(out)-1].calls, it.Name)
		case it.Kind() == domain.ItemMessage && it.Role == domain.RoleAssistant:
			if t := strings.TrimSpace(it.Text()); t != "" {
				text = append(text, t)
			}
		}
	}
	flush()
	return out
}

// assistantText is the model's text in a step's items.
func assistantText(items []domain.Item) string {
	var text []string
	for _, it := range items {
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleAssistant {
			if t := strings.TrimSpace(it.Text()); t != "" {
				text = append(text, t)
			}
		}
	}
	return strings.Join(text, " ")
}

func stringArg(args map[string]json.RawMessage, name string) string {
	var s string
	if raw, ok := args[name]; ok && json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

func stringsArg(args map[string]json.RawMessage, name string) []string {
	var s []string
	if raw, ok := args[name]; ok && json.Unmarshal(raw, &s) == nil {
		return s
	}
	return nil
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimRight(l, " \t\r"); strings.TrimSpace(l) != "" {
			out = append(out, previewText(l))
		}
	}
	return out
}

// withdrawnWhat is what a withdrawn message was, in short: a held call's
// timeout names its tool.
func withdrawnWhat(payload json.RawMessage, calls map[string]*callRef) string {
	var p struct {
		Kind   string `json:"kind"`
		CallID string `json:"call_id"`
	}
	_ = json.Unmarshal(payload, &p)
	switch p.Kind {
	case domain.WakeCallTimeout, domain.WakeApprovalTimeout:
		if ref := calls[p.CallID]; ref != nil {
			return ref.tool + "'s timeout"
		}
		return "a call's timeout"
	case domain.WakeJoinTimeout:
		return "the join's deadline"
	}
	return "a timer"
}

// gradeKey is a judged act's key: "grade:" and its grade's id; a grade
// with none (a test's, a module that names none) by its eval, version and
// window, with its ordinal among grades of the same past the first. seen
// counts the forms given so far.
func gradeKey(g LedgerGrade, seen map[string]int) string {
	k := "grade:" + g.ID
	if g.ID == "" {
		k = "grade:" + g.Eval + "@" + strconv.Itoa(g.Version) + ":" + strconv.FormatInt(g.FromPos, 10) + "-" + strconv.FormatInt(g.ToPos, 10)
	}
	n := seen[k]
	seen[k] = n + 1
	if n > 0 {
		k += "." + strconv.Itoa(n)
	}
	return k
}

func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
