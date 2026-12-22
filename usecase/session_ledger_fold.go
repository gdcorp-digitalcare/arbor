package usecase

import (
	"encoding/json"
	"sort"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// The Ledger's rows as a fold (docs/2026-11-13-design-activity-assembler.md §4.2, step
// 3): view/ledger's rows over the whole ledger, built write by write and
// kept between a session's books, so a book at a head that moved folds the
// new writes instead of building every row again. ledgerRows stays the
// reference: the filtered caller's path, and the specification the
// every-prefix test holds the fold to.
//
// What the fold keeps is what ledgerRows' pass carries forward (a message's
// sending step and speaker, a call's tool, the processed rows waiting for
// their step) and each row as its own write made it, never changed after.
// What a later row changes of an earlier one (ledgerRows' fix-up: a call's
// result, its result step, its state from later events, a held call's
// request) is kept as facts by call, each with its row's position, and read
// at a book's head when a row is served (served): a book sees exactly the
// facts at or before its head, so an older book shares the fold with a
// newer one. What the rows read of the session's current state (a call held
// now, an actor parked, closed, the names) is an overlay of the read the
// book was made for, applied to the rows a view serves.
//
// The head's rows past the last write's end (decision 2) are folded into a
// layer the book alone holds, read through to the kept fold and never
// merged into it; the next book folds the write again once it has ended.
//
// The fold is for a reader of the whole ledger: every preview shown.

// ledgerFold is a session's rows folded to a write's end, shared by its
// books: written under mu by the one assembly in flight, read under it by
// the books it served.
type ledgerFold struct {
	mu    sync.RWMutex
	d     *foldData
	head  int64 // the last row folded, a write's end (0: none)
	steps int64 // the session steps folded
	// walk is the activity walk folded over these rows (step 4), shared by
	// the same books
	walk walkFold
}

// foldData is the fold's state: its rows, what the pass carries forward,
// the facts by call, the index. A layer (the head's open write) has one of
// its own, its row indexes past the fold's.
type foldData struct {
	rows  []LedgerRow
	spans []int64 // a row's last position in its write (the close's overlay)
	// stale is the rows whose fold missed an actor or a participant the
	// read did not hold (a snapshot read before its ledger): their names,
	// peer sends and servers are read again at serving
	stale    []int
	sentBy   map[int64]int64
	speakers map[int64]*domain.Speaker
	tools    map[string]string
	pending  []domain.LedgerEntry
	// the facts by call, in position order: its state from events, its
	// hold's request, its result by actor
	states, asked map[string][]posText
	results       map[string][]posResult
	resolved      map[string]bool // a result anywhere
	open          map[string]bool // named by a row, no result yet
	byCall        map[string][]int
	marked        map[string][]int
	parked        []int
}

type posText struct {
	pos  int64
	text string
}

type posResult struct {
	pos, step    int64
	preview, err string
	ms           *int64
}

func (p posText) at() int64   { return p.pos }
func (p posResult) at() int64 { return p.pos }

func newFoldData() *foldData {
	return &foldData{sentBy: map[int64]int64{}, speakers: map[int64]*domain.Speaker{}, tools: map[string]string{},
		states: map[string][]posText{}, asked: map[string][]posText{}, results: map[string][]posResult{},
		resolved: map[string]bool{}, open: map[string]bool{}, byCall: map[string][]int{}, marked: map[string][]int{}}
}

func newLedgerFold() *ledgerFold { return &ledgerFold{d: newFoldData()} }

// folder folds rows into d, reading what the pass carried through d and
// then base (a layer's; nil when d is the fold's own).
type folder struct {
	r        sessionRead
	base, d  *foldData
	off      int // the book's index of d.rows[0]
	steps    int64
	pending  []domain.LedgerEntry
	cur      *LedgerRow
	span     int64
	curStale bool
}

func (f *folder) sentBy(pos int64) int64 {
	if v, ok := f.d.sentBy[pos]; ok || f.base == nil {
		return v
	}
	return f.base.sentBy[pos]
}

func (f *folder) speaker(pos int64) *domain.Speaker {
	if v, ok := f.d.speakers[pos]; ok || f.base == nil {
		return v
	}
	return f.base.speakers[pos]
}

func (f *folder) tool(call string) string {
	if v, ok := f.d.tools[call]; ok || f.base == nil {
		return v
	}
	return f.base.tools[call]
}

func (f *folder) resolved(call string) bool {
	return f.d.resolved[call] || f.base != nil && f.base.resolved[call]
}

// entry folds one row as ledgerRows' pass does.
func (f *folder) entry(e domain.LedgerEntry) {
	d, r := f.d, f.r
	if e.Entry == "message" && e.Speaker != nil {
		d.speakers[e.Pos] = e.Speaker
	}
	cur := f.cur
	switch {
	case e.Entry == domain.EntryStep && e.Step != nil:
		f.flush()
		f.steps++
		cur = r.ledgerRow(e, f.steps, true)
		f.cur, f.curStale = cur, r.byID[e.Step.AgentID].ID == ""
		for _, it := range stepItems(e.Step) {
			if it.Type == domain.ItemFunctionCallResult {
				k := e.Step.AgentID + " " + it.CallID
				p, er, ms := resultOf(it)
				d.results[k] = append(d.results[k], posResult{e.Pos, f.steps, p, er, ms})
				d.resolved[it.CallID] = true
				delete(d.open, it.CallID)
			}
		}
		people := r.get.Session.Participants
		for _, p := range f.pending {
			sp := p.Speaker
			if sp == nil {
				sp = f.speaker(p.Seq)
			}
			if sp != nil && !hasParticipant(people, sp.Participant) {
				f.curStale = true
			}
			c := LedgerConsumed{Kind: p.Kind, Seq: p.Seq, FromAgent: p.FromAgent, Speaker: speakerOf(sp, people), FromStep: f.sentBy(p.Seq),
				Preview: PayloadPreview(shownPayload(r.c, p))}
			if a, ok := domain.IsCallAnswer(domain.Message{Kind: domain.MessageKind(p.Kind), Payload: p.Payload}); ok {
				c.Answers = a.CallID
			}
			cur.Consumed = append(cur.Consumed, c)
		}
		if e.Step.Step == 1 {
			if cur.Woke = wokeOf(f.pending, nil); cur.Woke != nil && cur.Woke.CallID != "" {
				cur.Woke.Tool = f.tool(cur.Woke.CallID)
			}
		}
		for _, c := range cur.Calls {
			d.tools[c.CallID] = c.Tool
		}
		f.pending = nil
	case e.Entry == "processed":
		f.pending = append(f.pending, e)
	case cur != nil && e.Entry == domain.EntryWithdrawn && e.FromAgent == cur.Agent:
		cur.Withdrawn = append(cur.Withdrawn, LedgerWithdrawn{Kind: e.Kind, Seq: e.Seq, Pos: e.Pos, FromStep: f.sentBy(e.Seq), Preview: PayloadPreview(shownPayload(r.c, e))})
	case cur != nil && e.Entry == "message" && e.FromAgent == cur.Agent:
		d.sentBy[e.Pos] = cur.SessionStep
		if r.hasMan && e.ToAgent != "" && r.byID[e.ToAgent].ID == "" {
			f.curStale = true
		}
		cur.Sent = append(cur.Sent, LedgerSent{Kind: e.Kind, Pos: e.Pos, ToAgent: e.ToAgent, Via: r.via(cur.Agent, e.ToAgent), DeliverAt: e.DeliverAt,
			Preview: PayloadPreview(shownPayload(r.c, e))})
	case cur != nil && e.Entry != domain.EntryEvent && activityMark(e) == "cap":
		cur.Marks = append(cur.Marks, LedgerMark{Kind: "cap", Detail: e.Kind})
	case cur != nil && e.Entry == "outbox":
		cur.Sent = append(cur.Sent, LedgerSent{Kind: e.Kind, Pos: e.Pos, Outbox: true, Preview: PayloadPreview(shownPayload(r.c, e))})
	case cur != nil && e.Entry == domain.EntryEvent && e.Kind == memoryNoteFact && e.FromAgent == cur.Agent:
		var m LedgerRemembered
		if json.Unmarshal(e.Payload, &m) == nil && m.Key != "" {
			cur.Remembered = append(cur.Remembered, m)
		}
	case e.Entry == domain.EntryEvent:
		f.event(e)
	}
	for _, ev := range heldFacts(e) {
		if ev.Kind == domain.LedgerEventCallRequested || ev.Kind == domain.LedgerEventApprovalRequested {
			id := callIDOf(ev.Payload)
			d.asked[id] = append(d.asked[id], posText{e.Pos, ev.Kind})
		}
		f.event(ev)
	}
	if f.cur != nil {
		f.span = e.Pos
		if e.ForkPoint {
			f.cur.ForkPoint, f.cur.ForkAt = true, e.Pos
			f.flush()
		}
	}
}

// event is ledgerEvent's fold: a call's state as a fact, a spawn or a mark
// on the row in hand, its open left to the overlay.
func (f *folder) event(e domain.LedgerEntry) {
	if st, ok := callStates[e.Kind]; ok {
		if id := callIDOf(e.Payload); id != "" {
			f.d.states[id] = append(f.d.states[id], posText{e.Pos, st})
		}
	}
	cur := f.cur
	if cur == nil {
		return
	}
	if e.Kind == domain.LedgerEventSpawn {
		var p struct {
			Child string `json:"child"`
		}
		_ = json.Unmarshal(e.Payload, &p)
		cur.Sent = append(cur.Sent, LedgerSent{Kind: e.Kind, Pos: e.Pos, ToAgent: p.Child, Spawn: true})
		cur.Marks = append(cur.Marks, LedgerMark{Kind: "spawn", Detail: e.Kind})
		return
	}
	if m := eventMark(e); m != "" {
		mark := LedgerMark{Kind: m, Detail: e.Kind}
		if m == "held" {
			mark.CallID = callIDOf(e.Payload)
			var p struct {
				Correlation string `json:"correlation"`
			}
			if json.Unmarshal(e.Payload, &p) == nil && p.Correlation != "" {
				// kept as named; the overlay drops it while no such actor is read
				mark.ServedBy = p.Correlation
				if f.r.byID[p.Correlation].ID == "" {
					f.curStale = true
				}
			}
		}
		cur.Marks = append(cur.Marks, mark)
	}
}

// flush ends the row in hand: kept, and indexed by the calls it names and
// the marks that may be open.
func (f *folder) flush() {
	cur, d := f.cur, f.d
	if cur == nil {
		return
	}
	f.cur = nil
	cur.Kind = rowKind(*cur)
	i := f.off + len(d.rows)
	d.rows, d.spans = append(d.rows, *cur), append(d.spans, f.span)
	if f.curStale {
		d.stale = append(d.stale, i)
	}
	name := func(id string) {
		d.byCall[id] = append(d.byCall[id], i)
		if !f.resolved(id) {
			d.open[id] = true
		}
	}
	for _, c := range cur.Calls {
		name(c.CallID)
	}
	marked := false
	for _, m := range cur.Marks {
		if m.CallID != "" {
			name(m.CallID)
		}
		switch m.Kind {
		case "held":
			marked = true
		case "park", "failed":
			marked = true
			if len(d.parked) == 0 || d.parked[len(d.parked)-1] != i {
				d.parked = append(d.parked, i)
			}
		}
	}
	if marked {
		d.marked[cur.Agent] = append(d.marked[cur.Agent], i)
	}
}

func hasParticipant(people []domain.Participant, id string) bool {
	for _, p := range people {
		if p.ID == id {
			return true
		}
	}
	return false
}

// foldView is a book's rows from the fold: the fold's first n rows (to its
// head then), the layer of the head's open write, and the read the book was
// made for, whose state the served rows are overlaid with.
type foldView struct {
	f     *ledgerFold
	n     int
	head  int64
	spans []int64
	stale []int
	layer *foldData
	r     sessionRead
	held  map[string]bool
	extra map[string][]int // the rows whose call is held now with no held mark: marked by the mark the overlay adds
}

// advance folds rows (the session's whole ledger) into f past its head to
// the last write's end, the rest into a layer, and is the view of a book at
// rows' head with the book's rows (each as its write made it: served gives
// them overlaid). folded is how many rows it folded.
func (f *ledgerFold) advance(r sessionRead, rows []domain.LedgerEntry) (v *foldView, book []LedgerRow, folded int) {
	from := sort.Search(len(rows), func(i int) bool { return rows[i].Pos > f.head })
	end := len(rows)
	for end > from && !rows[end-1].ForkPoint {
		end--
	}
	f.mu.Lock()
	if end > from {
		fd := &folder{r: r, d: f.d, steps: f.steps, pending: f.d.pending}
		for _, e := range rows[from:end] {
			fd.entry(e)
		}
		fd.flush() // nothing: a write's end ends its row
		f.d.pending, f.steps, f.head = fd.pending, fd.steps, rows[end-1].Pos
	}
	n := len(f.d.rows)
	v = &foldView{f: f, n: n, head: f.head, spans: f.d.spans[:n:n], stale: f.d.stale[:len(f.d.stale):len(f.d.stale)], r: r, held: map[string]bool{}}
	book = f.d.rows[:n:n]
	if end < len(rows) {
		ly := &folder{r: r, base: f.d, d: newFoldData(), off: n, steps: f.steps, pending: append([]domain.LedgerEntry(nil), f.d.pending...)}
		for _, e := range rows[end:] {
			ly.entry(e)
		}
		ly.flush()
		v.layer = ly.d
		book = append(book, ly.d.rows...)
	}
	f.mu.Unlock()
	for _, a := range r.get.Agents {
		for _, h := range domain.Shown(a).Held {
			v.held[h.CallID] = true
		}
	}
	return v, book, len(rows) - from
}

// within says f folded a prefix of rows that ends at a write's end: rows
// hold its head as a write's end (or it folded none).
func (f *ledgerFold) within(rows []domain.LedgerEntry) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.head == 0 {
		return true
	}
	i := sort.Search(len(rows), func(i int) bool { return rows[i].Pos >= f.head })
	return i < len(rows) && rows[i].Pos == f.head && rows[i].ForkPoint
}

// index is the book's index of rows, the fold's to its head with the
// layer's and the overlay's: the rows naming a call no row resolves, the
// rows with a park or failed mark, the rows a held call now marks.
func (v *foldView) index(b *activityBook) {
	v.f.mu.RLock()
	calls := map[string]bool{}
	for c := range v.f.d.open {
		if v.layer == nil || !v.layer.resolved[c] {
			calls[c] = true
		}
	}
	parked := v.f.d.parked
	v.f.mu.RUnlock()
	b.parked = parked[:len(parked):len(parked)]
	if v.layer != nil {
		for c := range v.layer.open {
			calls[c] = true
		}
		b.parked = append(b.parked, v.layer.parked...)
	}
	pick := map[int]bool{}
	for c := range calls {
		for _, i := range v.callRows(c) {
			pick[i] = true
		}
	}
	b.unresolved = pickedIndexes(pick)
	v.extra = map[string][]int{}
	for c := range v.held {
		for _, i := range v.callRows(c) {
			row := b.rows[i]
			for _, call := range row.Calls {
				if call.CallID == c && !hasHeldMark(row.Marks, c) {
					v.extra[row.Agent] = append(v.extra[row.Agent], i)
					break
				}
			}
		}
	}
}

// callRows is the book's rows naming a call (a call or a held mark).
func (v *foldView) callRows(id string) []int {
	v.f.mu.RLock()
	out := below(v.f.d.byCall[id], v.n)
	v.f.mu.RUnlock()
	if v.layer != nil {
		out = append(out, v.layer.byCall[id]...)
	}
	return out
}

// markedRows is the book's rows of an actor with a mark that may be open.
func (v *foldView) markedRows(agent string) []int {
	v.f.mu.RLock()
	out := below(v.f.d.marked[agent], v.n)
	v.f.mu.RUnlock()
	if v.layer != nil {
		out = append(out, v.layer.marked[agent]...)
	}
	return append(out, v.extra[agent]...)
}

// below is the indexes of an ascending list below n, copied.
func below(is []int, n int) []int {
	k := sort.SearchInts(is, n)
	return append([]int(nil), is[:k]...)
}

// lastAt is the last of xs (in position order) at or before head.
func lastAt[T interface{ at() int64 }](xs []T, head int64) (T, bool) {
	for i := len(xs) - 1; i >= 0; i-- {
		if xs[i].at() <= head {
			return xs[i], true
		}
	}
	var zero T
	return zero, false
}

// fact is a call's newest fact the book holds: the layer's, else the fold's
// at or before the book's head. The caller holds mu.
func fact[T interface{ at() int64 }](v *foldView, of func(*foldData) []T) (T, bool) {
	if v.layer != nil {
		if xs := of(v.layer); len(xs) > 0 {
			return xs[len(xs)-1], true
		}
	}
	return lastAt(of(v.f.d), v.head)
}

// served is the book's row i as view/ledger serves it: the facts by call at
// the book's head (ledgerRows' fix-up), then the overlay of the book's read
// (a call held now, a mark open, the close, the names a missed lookup left).
// Its calls and marks are its own.
func (v *foldView) served(rows []LedgerRow, i int) LedgerRow {
	row, r := rows[i], v.r
	row.Calls = append(make([]LedgerCall, 0, len(row.Calls)), row.Calls...)
	row.Marks = append(make([]LedgerMark, 0, len(row.Marks)), row.Marks...)
	parked := r.byID[row.Agent].Status == domain.AgentParked
	for k, m := range row.Marks {
		switch m.Kind {
		case "held":
			row.Marks[k].Open = v.held[m.CallID]
		case "park", "failed":
			row.Marks[k].Open = parked
		}
	}
	v.f.mu.RLock()
	for j := range row.Calls {
		c := &row.Calls[j]
		res, ok := fact(v, func(d *foldData) []posResult { return d.results[row.Agent+" "+c.CallID] })
		if ok {
			c.ResultPreview, c.Error, c.DurationMS = res.preview, res.err, res.ms
		}
		if st, ok := fact(v, func(d *foldData) []posText { return d.states[c.CallID] }); ok {
			c.State = st.text
		}
		if ok && res.step != row.SessionStep {
			c.ResultStep = res.step
			if c.State == "held" {
				c.State = "done"
			}
		}
		if c.Open = v.held[c.CallID]; c.Open {
			c.State = "held"
			if !hasHeldMark(row.Marks, c.CallID) {
				detail := domain.OutboxCallWaiting // the hold's request is past the ledger
				if a, ok := fact(v, func(d *foldData) []posText { return d.asked[c.CallID] }); ok && a.text != "" {
					detail = a.text
				}
				row.Marks = append(row.Marks, LedgerMark{Kind: "held", Detail: detail, Open: true, CallID: c.CallID})
			}
		}
	}
	v.f.mu.RUnlock()
	if v.isStale(i) {
		v.rename(&row)
	}
	if p := r.byID[row.Agent].ClosedPos; p > 0 {
		row.Closed = row.Pos <= p && p <= v.span(i)
	}
	row.Kind = rowKind(row)
	return row
}

func (v *foldView) span(i int) int64 {
	if i < v.n {
		return v.spans[i]
	}
	return v.layer.spans[i-v.n]
}

func (v *foldView) isStale(i int) bool {
	list := v.stale
	if i >= v.n {
		list = v.layer.stale
	}
	k := sort.SearchInts(list, i)
	return k < len(list) && list[k] == i
}

// rename reads again what a row's fold read of the actors and participants
// it did not find: its actor's name, its speakers' names, its peer sends'
// address, the actor a held call is served by.
func (v *foldView) rename(row *LedgerRow) {
	r := v.r
	if row.Actor = r.byID[row.Agent].DisplayName(); row.Actor == "" {
		row.Actor = row.Agent
	}
	row.Consumed = append([]LedgerConsumed{}, row.Consumed...)
	for k, c := range row.Consumed {
		if c.Speaker != nil {
			row.Consumed[k].Speaker = speakerOf(&c.Speaker.Speaker, r.get.Session.Participants)
		}
	}
	row.Sent = append([]LedgerSent{}, row.Sent...)
	for k, s := range row.Sent {
		if !s.Outbox && !s.Spawn {
			row.Sent[k].Via = r.via(row.Agent, s.ToAgent)
		}
	}
	for k, m := range row.Marks {
		if m.ServedBy != "" && r.byID[m.ServedBy].ID == "" {
			row.Marks[k].ServedBy = ""
		}
	}
}

// walked is the rows the walk reads served, not as their write made them:
// those the overlay changes a field of that the walk reads (the close, the
// names a missed lookup left).
func (v *foldView) walked(rows []LedgerRow) []int {
	pick := map[int]bool{}
	for _, i := range v.stale {
		pick[i] = true
	}
	if v.layer != nil {
		for _, i := range v.layer.stale {
			pick[i] = true
		}
	}
	for _, a := range v.r.get.Agents {
		if p := a.ClosedPos; p > 0 {
			if i := sort.Search(len(rows), func(i int) bool { return rows[i].Pos > p }) - 1; i >= 0 && rows[i].Agent == a.ID {
				pick[i] = true
			}
		}
	}
	return pickedIndexes(pick)
}
