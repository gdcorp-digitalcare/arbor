package usecase

import (
	"github.com/loaapp/arbor/domain"
)

// What a book is estimated at (docs/2026-11-13-design-activity-assembler.md §8, decision 8):
// summed from what the walk keeps, not from a table per row. A book retains
// the session's rows, the Ledger rows' fold over them, the walk's own state
// (its activities, acts, turns and the maps by position), and, for the walk's
// fold, the settled copy of every activity the book hands out. Each holder is
// counted by what drives it: the rows (their count, the step rows among them,
// and their variable bytes: payloads, step entries, notes, strings), the acts,
// the activities and the turns the walk made, and the bytes of the strings
// the acts and activities hold (walkFold.strs, kept as activities settle; the
// reference's walk counts them once). Each count has a fixed overhead, a
// named constant derived from the structs it stands for (estimate_test.go
// pins every one to unsafe.Sizeof of its struct, so a field added to an Act
// fails until the constant follows) and a measured part for what the structs
// point at (maps' entries, pointers, slices' spare room), fitted against a
// deterministic walk of the book's structures (sizer_test.go) over the long
// ledger and the shapes of estimate_test.go.

// bookCounts is what an estimate is summed from.
type bookCounts struct {
	rows, steps int64 // the ledger rows, the step rows among them
	actors      int64 // the session's actors
	raw         int64 // the rows' variable bytes (bookRaw)
	acts        int64
	activities  int64
	strs        int64 // the strings the acts and activities hold (actStrings, activityStrings)
}

// bookShape is the rows' variable bytes and the step rows among them.
func bookShape(rows []domain.LedgerEntry) (raw, steps int64) {
	for i := range rows {
		e := &rows[i]
		raw += int64(len(e.Payload) + len(e.Entry) + len(e.Kind) + len(e.FromAgent) + len(e.ToAgent) + len(e.TraceContext))
		if st := e.Step; st != nil {
			steps++
			raw += int64(len(st.AgentID) + len(st.Entries) + 8*len(st.Processed) + 16*len(st.Meter))
			for _, n := range st.Notes {
				raw += int64(len(n.Type) + len(n.Body))
			}
		}
	}
	return raw, steps
}

// bookRaw is the rows' variable bytes: payloads, step entries, notes,
// strings.
func bookRaw(rows []domain.LedgerEntry) int64 {
	raw, _ := bookShape(rows)
	return raw
}

// ---- the strings the acts and activities hold ------------------------------

func clauseStrings(c *Clause) int64 {
	n := len(c.Act) + len(c.Verb) + len(c.Tone)
	for i := range c.Parts {
		n += len(c.Parts[i].K) + len(c.Parts[i].V) + len(c.Parts[i].ID)
	}
	return int64(n)
}

func causeStrings(c *ActivityCause) int64 {
	return int64(len(c.Kind) + len(c.From) + len(c.Schedule) + len(c.Type) + len(c.Preview))
}

func needStrings(n *ActivityNeed) int64 {
	if n == nil {
		return 0
	}
	t := len(n.Kind) + len(n.CallID) + len(n.Tool) + len(n.Prompt) + len(n.PromptBy)
	if n.To != nil {
		t += len(n.To.Role) + len(n.To.Participant)
	}
	return int64(t)
}

func failureStrings(f *ActivityFailure) int64 {
	if f == nil {
		return 0
	}
	n := len(f.Code) + len(f.Reason)
	for _, d := range f.Details {
		n += len(d.Field) + len(d.Code) + len(d.Message) + len(d.Value)
	}
	return int64(n)
}

// actStrings is the bytes of the strings an act holds (every string field,
// the clauses' parts, the lists of strings): what its struct points at beside
// its own size (TestActStringsCountEveryStringOfAnAct holds it to every
// string of the struct).
func actStrings(a *Act) int64 {
	n := int64(len(a.Key) + len(a.Kind) + len(a.Text) + len(a.Tool) + len(a.CallID) + len(a.ArgsPreview) + len(a.ResultPreview) + len(a.Error) +
		len(a.To) + len(a.From) + len(a.Type) + len(a.Preview) + len(a.AnsweredBy) + len(a.Answer) + len(a.Ended) + len(a.Activity) +
		len(a.Role) + len(a.Reason) + len(a.Event) + len(a.EndReason) + len(a.Limit) + len(a.Model) + len(a.Provider) + len(a.Eval) +
		len(a.detail) + len(a.exit))
	for _, l := range [][]string{a.Output, a.Children, a.Missing, a.Calls} {
		for _, s := range l {
			n += int64(len(s))
		}
	}
	n += clauseStrings(&a.Lead)
	for i := range a.Rest {
		n += clauseStrings(&a.Rest[i])
	}
	for i := range a.extras {
		x := &a.extras[i]
		n += int64(len(x.kind) + len(x.to) + len(x.typ) + len(x.preview) + len(x.via) + len(x.key) + len(x.op) + len(x.scope))
		if sp := x.speaker; sp != nil {
			n += int64(len(sp.Participant) + len(sp.Role) + len(sp.Name))
		}
		if c := x.copy; c != nil {
			n += int64(len(c.Kind) + len(c.Type) + len(c.From) + len(c.FromKind))
		}
		if i := x.inbox; i != nil {
			n += int64(len(i.Reason) + len(i.Message))
			for _, s := range i.Refuse {
				n += int64(len(s))
			}
		}
	}
	if to := a.to; to != nil {
		n += int64(len(to.Role) + len(to.Participant))
	}
	for i := range a.Batch {
		n += causeStrings(&a.Batch[i])
	}
	if w := a.Workspace; w != nil {
		n += int64(len(w.Repo) + len(w.Branch) + len(w.Base) + len(w.Head))
	}
	if s := a.Served; s != nil {
		n += int64(len(s.Actor) + len(s.Name))
	}
	if c := a.Copy; c != nil {
		n += int64(len(c.Kind) + len(c.Type) + len(c.From) + len(c.FromKind))
	}
	if i := a.Inbox; i != nil {
		n += int64(len(i.Reason) + len(i.Message))
		for _, s := range i.Refuse {
			n += int64(len(s))
		}
	}
	if e := a.EndCause; e != nil {
		n += int64(len(e.Kind) + len(e.Parent) + len(e.By))
	}
	if o := a.Outcome; o != nil {
		n += int64(len(o.Status) + len(o.EndReason) + len(o.Summary))
	}
	if g := a.Grade; g != nil {
		n += int64(len(g.ID))
		if g.Source != nil {
			n += int64(len(g.Source.Kind) + len(g.Source.Run) + len(g.Source.RunKind) + len(g.Source.Probe) + len(g.Source.Monitor))
		}
	}
	if w := a.Window; w != nil {
		n += int64(len(w.Actor))
	}
	if r := a.Refs; r != nil {
		n += int64(len(r.Exchange) + len(r.CallID) + len(r.Grade))
		for _, s := range r.HTTP {
			n += int64(len(s))
		}
	}
	return n + needStrings(a.Needs) + failureStrings(a.Failure)
}

// activityStrings is the bytes of the strings an activity holds with its
// acts: its own (id, names, causes, quiet runs' leads, who it expects, its
// need and failure) and each act's.
func activityStrings(ab *activityB) int64 {
	a := &ab.a
	n := int64(len(a.ID) + len(a.Actor) + len(a.Name) + len(a.Outcome))
	for i := range a.Causes {
		n += causeStrings(&a.Causes[i])
	}
	for i := range a.Quiet {
		n += int64(len(a.Quiet[i].Kind)) + clauseStrings(&a.Quiet[i].Lead)
	}
	for _, x := range a.Expecting {
		n += int64(len(x.Actor) + len(x.Name))
	}
	if f := a.Follows; f != nil {
		n += int64(len(f.Activity))
	}
	n += needStrings(a.Needs) + failureStrings(a.Failure)
	for _, act := range ab.acts {
		n += actStrings(act)
	}
	return n
}

// ---- the estimate ---------------------------------------------------------

// The sizes of the structs the estimate is built on, pinned to unsafe.Sizeof
// by TestTheEstimateConstantsFollowTheStructs: a field added to one of them
// fails that test until the figure follows, and the estimate grows with it.
const (
	sizeLedgerEntry = 216 // domain.LedgerEntry: a row
	sizeLedgerRow   = 432 // LedgerRow: the Ledger fold's row
	sizeTurnStep    = 184 // domain.TurnStep: a step row's step
	sizeAct         = 1048
	sizeActivityB   = 496 // the walk's activity, and its settled copy
)

// The estimate's figures. estX is what the walk's fold keeps, gX what the
// guard's book keeps (the reference's walk over the Ledger rows' fold: no
// walk state, one copy of each activity). Each is the structs it stands for
// (copies of them: the walk's and the settled copy's) and a measured part
// for what they point at (the parts of the clauses, the maps' entries, the
// pointers and spare room of slices): session_activity_estimate_test.go
// holds every one to a deterministic walk of the structures.
const (
	estFixed, gFixed = 28 << 10, 16 << 10 // the session's read, the walk's maps, the indexes, whatever the session holds
	estActor         = 2000               // an actor of the session: its row, the lanes and indexes made from it
	estRow, gRow     = sizeLedgerEntry + sizeLedgerRow, sizeLedgerEntry + sizeLedgerRow
	estStep          = sizeTurnStep + 1748 // the step row's step, its Ledger row's fields, the walk's maps by step, the judge's capture
	gStep            = sizeTurnStep + 1048
	estAct           = 2*sizeAct + 820 // the walk's act and its settled copy, the parts of its clauses, the maps naming it
	gAct             = sizeAct + 260
	estActivity      = 2 * sizeActivityB // the walk's activity and its settled copy, their maps
	gActivity        = sizeActivityB
)

// estimateRaw is what the rows' variable bytes are counted at: the row's own
// and what the Ledger rows' previews and the walk's maps take of them
// (numerator over denominator).
const (
	estRawNum, estRawDen = 17, 10
	gRawNum, gRawDen     = 6, 5
)

// folded estimates a book of the walk's fold from what it counts.
func (c bookCounts) folded() int64 {
	return estFixed + c.actors*estActor + c.rows*estRow + c.steps*estStep + c.raw*estRawNum/estRawDen + c.acts*estAct + c.activities*estActivity + c.strs
}

// guarded estimates a book of the guard's from what it counts.
func (c bookCounts) guarded() int64 {
	return gFixed + c.actors*estActor + c.rows*gRow + c.steps*gStep + c.raw*gRawNum/gRawDen + c.acts*gAct + c.activities*gActivity + c.strs
}

// counts is what the walk's fold keeps at its head, for the rows the entry
// holds (rows, steps and raw are the entry's).
func (w *walkFold) counts(actors, rows, steps, raw int64) (c bookCounts, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m == nil || w.t == nil {
		return bookCounts{}, false
	}
	return bookCounts{actors: actors, rows: rows, steps: steps, raw: raw, acts: int64(len(w.t.actAB)), activities: int64(len(w.m.book.all)), strs: w.strs}, true
}

// referenceCounts is what a book of the reference's walk keeps, counted over
// its activities once (the walk costs far more than this pass).
func referenceCounts(b *activityBook, actors, rows, steps, raw int64) bookCounts {
	c := bookCounts{actors: actors, rows: rows, steps: steps, raw: raw}
	for _, ab := range b.activities().Each() {
		c.activities++
		c.acts += int64(len(ab.acts))
		c.strs += activityStrings(ab)
		if b.gradesKey != "" {
			// a book walked with grades is counted as it would be without
			// them (what the kept book is counted by): its judged acts out
			for _, act := range ab.acts {
				if act.Kind == ActJudged {
					c.acts--
					c.strs -= actStrings(act)
				}
			}
		}
	}
	return c
}

// expected is what a book of rows rows (steps of them step rows, raw
// variable bytes) will be estimated at by the walk's fold, known before the
// walk, which is what the guard decides from. What the walk keeps is known
// only after it (the acts it makes, the activities, the strings they hold);
// before it: the rows' own counts, exactly, which are a lower bound of the
// estimate (every other count is not below zero), and for a session whose last
// assembly counted what it kept, that count a row (hint, the books' note of it).
// The decision is checked by the count after the walk: a book the guard let
// through that the count finds over the budget is handled (assemble), so a
// session the rows alone do not show to be dense costs one walk of the fold
// the first time, and the note decides every time after.
func expected(actors, rows, steps, raw int64, hint int64) int64 {
	if hint > 0 {
		return actors*estActor + hint*rows
	}
	return bookCounts{actors: actors, rows: rows, steps: steps, raw: raw}.folded()
}
