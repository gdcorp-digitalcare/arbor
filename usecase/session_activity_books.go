package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"runtime/debug"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loaapp/arbor/domain"
)

// ActivityBooks keeps the activities assembled over a session's whole
// ledger (docs/2026-11-10-design-activity.md §8), once per session and ledger head:
// view/ledger and the step read stamp each row with its activity's link
// (RowActivity) and would otherwise read and assemble the whole ledger on
// every request. Built in the root and held by SessionViews; bounded by
// bytes (Budget, an estimate of what each book keeps, counted from what the walk keeps: bookCounts; the least
// recently read goes first); safe under concurrent reads (a book is never
// changed once assembled).
//
// An entry is keyed by the session's id and its creation; it holds the
// rows up to the head it was read at, and is used again only when the
// session's head is the same and nothing outside the rows that the
// assembly reads (the actors' status, epochs, leases and held calls, the
// participants, the parks and retries) moved. A head that grew reads only
// the rows past the entry's (a session's positions commit in the order
// they were allocated, so a reader past a position never misses a row
// below it). A purge forgets its session (Forget); a purged session's
// read fails before the books are asked.
//
// The book is the same for every caller who reaches it: every route that
// asks it reads the ledger whole (journal refuses anyone else), so the
// read filter is whole and no payload is redacted.
//
// The floor: a book whose assembly took at least Floor.Threshold is not
// assembled again before min(Floor.Max, max(Floor.Min, Floor.Factor x that
// duration)) has passed (BookFloor): a read of a view that may lag (view/ledger,
// view/activity) inside it is served the book in hand with the session
// read it was assembled from, so the view's as_of, head and steps say how
// old it is. The step read never lags, nor does a book whose session's
// status moved (a close, an archive). One reader assembles a session's book
// at a time: another that may lag and has a book in hand is served it, any
// other waits for that assembly.
//
// The bound: after a put the books' estimates sum to at most budget, and
// after a charge (a graded book cached on a kept book: charge) too. A put
// evicts the least recently read books (a read the books served, the
// floor's among them, counts as one) other than its own and those whose
// session's assembly is in flight, until the total fits; when it still
// does not, the new book is not kept. A book over the whole budget by
// itself is served to its readers and never kept (Oversized): every read
// of that session assembles, the single-flight the only thing between
// them and the node. An evicted book costs its session's next reader one
// assembly from position 0, and under the floor its hold is gone with it.
//
// The guard (docs/2026-11-13-design-activity-assembler.md §9, step 4): a session
// whose book with the walk's state kept (bookCounts.folded) would be over the
// whole budget is decided so before either fold is advanced, from what is
// known then (expected: the rows' counts, and what the session's last
// assembly counted a row at), and its book is the reference's walk over the
// Ledger's rows' fold, the walk's fold neither built nor kept (its state
// dropped if it had one): the book as it was before the walk was folded
// (step 3), kept by that book's own estimate (bookCounts.guarded), so its
// cost, its floor and its single flight are what they were then. Counted as
// Reference.Oversized at every such assembly. A book the guard let through
// that the count after the walk finds over the budget is served, its walk's
// state let go, and not kept; the session's next assembly is the guard's.
type ActivityBooks struct {
	budget  int64
	mu      sync.Mutex
	entries map[string]*bookEntry
	bytes   int64              // the kept entries' estimates
	flights map[string]*flight // a session's assembly in flight
	tick    uint64
	// Floor is how long a slow assembly holds its book (BookFloor).
	Floor BookFloor
	// hints is, by session, what its last assembly estimated a row at
	// (the walk's fold): the guard's reading of a session denser than the
	// rows alone say. Kept for the sessions near or over the budget only,
	// bookHintsMax of them at most (setHint), in memory: a restart forgets
	// them
	hints map[string]rowHint
	// Gate, when set, admits the assemblies the guard sends to the
	// reference's walk one at a time (AssemblyGate); nil: none is gated
	Gate AssemblyGate
	// assembled counts the books it assembled (Assembled); waiting the
	// readers that ever waited on another's assembly (the tests' seam);
	// folded the ledger rows the books' assemblies folded into the Ledger's
	// rows (a kept book folds only the rows past its fold's head)
	assembled atomic.Int64
	waiting   atomic.Int64
	folded    atomic.Int64
	// evictions counts the books a put evicted (or did not keep for want
	// of room), oversized the books over the whole budget, never kept
	evictions atomic.Int64
	oversized atomic.Int64
	// unkeyed counts the graded placements whose grades have no digest
	// (gradesKey: a grade that does not encode, a score that is not a
	// finite number): placed afresh at every read and never cached
	unkeyed atomic.Int64
	// restarts counts the kept books whose Ledger rows' fold could not go on
	// from where it was and folded again from the first row (restarted): a
	// whole re-fold the figures would otherwise hide. A cold book (none kept:
	// a first read, an eviction, an oversized book) is not one.
	restarts atomic.Int64
	// falls counts the activity walk's own fallbacks by cause: its fold
	// walked again from the first row, or a book of the reference's walk in
	// its place (walkFalls; Reflect's Rebuilds and Reference)
	falls walkFalls
	// walk, when set, is the walk a book is assembled with over the rows'
	// fold (nil: the walk's fold, assembledOver); the benchmarks' before
	// sets the reference's
	walk func(r sessionRead, rows []domain.LedgerEntry, v *foldView, lrows []LedgerRow) *activityBook
}

// walkFalls is the activity walk's fallbacks by cause (domain.NodeBooks'
// Rebuilds and Reference): each branch that walks the fold again from the
// first row (walkFold.ready) or serves the reference's walk in its place
// (walkFold.ready, ledgerBook, SessionViews.Activity) counts one.
type walkFalls struct {
	late, inconsistent                             atomic.Int64
	openWrite, olderHead, broken, filtered, grades atomic.Int64
	// gradesNoJudge and gradesNotPlaced are graded reads the reference's
	// walk served for a book of the fold's path that could not be placed
	// over (graded)
	gradesNoJudge, gradesNotPlaced atomic.Int64
	// oversized is the guard's: a book whose estimate with the walk's
	// state would be over the whole budget (ledgerBook)
	oversized atomic.Int64
	// walks is every whole-ledger walk of the reference's the guard and the
	// grades' fallback made (not a cause: a read's counts are the causes'); a
	// graded read of a session the guard walks makes one
	walks atomic.Int64
}

// BookFloor is the floor on a session's assembly: after an assembly that
// took d >= Threshold, its book is not assembled again for min(Max,
// max(Min, Factor x d)); below Threshold (or with Threshold 0, the zero
// value: off) there is none, and a new head assembles at once. Max caps
// what any measurement holds a book for (a clock stepped or a test's clock
// moved under an assembly, a suspended machine): a view is never older
// than Max because of the floor (0: no cap).
type BookFloor struct {
	Min       time.Duration
	Max       time.Duration
	Factor    int
	Threshold time.Duration
}

// DefaultBookFloor is the floor a node's books keep: 1 s, ten times the
// assembly, from an assembly of 10 ms, at most 10 s.
func DefaultBookFloor() BookFloor {
	return BookFloor{Min: time.Second, Max: 10 * time.Second, Factor: 10, Threshold: 10 * time.Millisecond}
}

// hold is how long an assembly that took d holds its book (0: none).
func (f BookFloor) hold(d time.Duration) time.Duration {
	if f.Threshold <= 0 || d < f.Threshold {
		return 0
	}
	h := time.Duration(math.MaxInt64) // Factor x d past what a Duration holds
	if f.Factor <= 0 || d <= time.Duration(math.MaxInt64)/time.Duration(f.Factor) {
		h = time.Duration(f.Factor) * d
	}
	h = max(f.Min, h)
	if f.Max > 0 {
		h = min(h, f.Max)
	}
	return h
}

type bookEntry struct {
	created time.Time
	at      int64 // the session's head as the read that made it saw it (GetSessionResult.Head)
	head    int64 // the position of its last row
	print   string
	rows    []domain.LedgerEntry
	log     *rowLog // the buffer rows is a prefix of, shared with the session's other books
	book    *activityBook
	used    uint64
	// the session read it was assembled from, and until when it holds
	// (the floor; zero: it does not)
	get   GetSessionResult
	asOf  time.Time
	until time.Time
	// bytes is its estimated size (bookCounts.folded, or guarded for a book of
	// the guard's), counted when it was assembled; raw its rows' variable
	// bytes (bookShape) and steps the step rows among them, which the next
	// book's count adds to
	bytes, raw, steps int64
	// fold is the Ledger's rows folded to its head's last write's end,
	// which the session's next book folds on from (nil: a book of the
	// reference's)
	fold *ledgerFold
}

// rowLog is the session's rows as an append-only buffer its books share: a
// book's rows are a prefix of it, so a book at a moved head holds the
// rows it was handed (a slice of the same array, longer) and copies none.
// n is how many rows of the buffer a book has claimed: the book that
// holds all n extends in place (only past every other book's end, so no
// reader sees a write); any other copies, into a buffer of its own.
type rowLog struct {
	mu sync.Mutex
	n  int
}

// extendRows is the rows of e's book with more after them (the rows
// themselves when e is nil: a cold book) and the log they are a prefix of.
func extendRows(e *bookEntry, more []domain.LedgerEntry) ([]domain.LedgerEntry, *rowLog) {
	var rows []domain.LedgerEntry
	if e != nil {
		rows = e.rows
		if l := e.log; l != nil {
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.n == len(rows) && cap(rows)-len(rows) >= len(more) {
				rows = append(rows, more...)
				l.n = len(rows)
				return rows, l
			}
		}
	}
	// room to grow by a quarter, so the next books extend in place
	all := make([]domain.LedgerEntry, 0, (len(rows)+len(more))*5/4+64)
	all = append(append(all, rows...), more...)
	return all, &rowLog{n: len(all)}
}

// DefaultBooksBudget is how many bytes of books a node keeps: 256 MB
// (docs/2026-11-13-design-activity-assembler.md §8, decision 8), about 75,000 ledger
// rows of the long ledger's kind since the walk's state is kept (step 4).
const DefaultBooksBudget int64 = 256 << 20

// NewActivityBooks is a cache of books bounded by budget bytes (0 or less:
// DefaultBooksBudget), with DefaultBookFloor.
func NewActivityBooks(budget int64) *ActivityBooks {
	if budget <= 0 {
		budget = DefaultBooksBudget
	}
	return &ActivityBooks{budget: budget, entries: map[string]*bookEntry{}, flights: map[string]*flight{}, hints: map[string]rowHint{}, Floor: DefaultBookFloor()}
}

// flight is a session's assembly in flight: one goroutine, on a context of its
// own that no reader's done context can cancel, and the readers waiting on it
// (refs). It ends by closing done, with res set; the last reader to leave
// before it ends cancels it (gone: a reader that comes after waits for it to
// unwind, and starts its own).
type flight struct {
	done   chan struct{}
	refs   int // the readers waiting on it (the books' lock)
	gone   bool
	cancel context.CancelFunc
	res    *flightResult // set before done is closed
	// panicked is the assembly's panic (set before done is closed; nil: none):
	// every reader that waited raises it again in its own goroutine
	panicked *flightPanic
}

// flightPanic is a panic of a flight's assembly, kept with the stack taken
// where it was recovered, as x/sync's singleflight keeps one: the assembly
// runs on the flight's goroutine, where a panic would take the node down, so
// it is recovered there and raised again in each reader that waited, where
// the edge's recover logs it and answers as it does for any handler.
type flightPanic struct {
	value any
	stack []byte
}

func (p *flightPanic) Error() string {
	return fmt.Sprintf("a book's assembly panicked: %v\n\n%s", p.value, p.stack)
}

// Unwrap is the panic's value when it was an error.
func (p *flightPanic) Unwrap() error {
	err, _ := p.value.(error)
	return err
}

// flightResult is what an assembly hands every reader that waited on it: the
// rows and the book, with the read it was assembled from.
type flightResult struct {
	rows  []domain.LedgerEntry
	book  *activityBook
	r     sessionRead // the read it was assembled for, its print set
	at    int64       // the session's head as that read saw it
	print string
	err   error
}

// peek is the session's entry and the assembly in flight for it (nil:
// none).
func (b *ActivityBooks) peek(id string, created time.Time) (*bookEntry, *flight) {
	e := b.get(id, created)
	b.mu.Lock()
	defer b.mu.Unlock()
	return e, b.flights[id]
}

// begin starts the session's assembly (work, on a context of its own that
// carries the caller's values and none of its cancel) with the caller as its
// first reader; nil when another began first. The flight leaves the books
// when work returns, after the book was put.
func (b *ActivityBooks) begin(parent context.Context, id string, work func(ctx context.Context) *flightResult) *flight {
	b.mu.Lock()
	if b.flights[id] != nil {
		b.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	fl := &flight{done: make(chan struct{}), refs: 1, cancel: cancel}
	b.flights[id] = fl
	b.mu.Unlock()
	go func() {
		var res *flightResult
		defer func() {
			if p := recover(); p != nil {
				fl.panicked = &flightPanic{value: p, stack: debug.Stack()}
			}
			fl.res = res
			b.mu.Lock()
			if b.flights[id] == fl {
				delete(b.flights, id)
			}
			b.mu.Unlock()
			cancel()
			close(fl.done)
		}()
		res = work(ctx)
	}()
	return fl
}

// join makes the caller a reader of fl; false when fl has no reader left
// (it was cancelled and is unwinding).
func (b *ActivityBooks) join(fl *flight) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if fl.gone {
		return false
	}
	fl.refs++
	return true
}

// leave takes a reader off fl before it ended: the last one cancels it.
func (b *ActivityBooks) leave(fl *flight) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if fl.refs--; fl.refs <= 0 && !fl.gone {
		fl.gone = true
		fl.cancel()
	}
}

// flying says an assembly of the session is in flight.
func (b *ActivityBooks) flying(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.flights[id] != nil
}

// Forget drops a session's book (a purge).
func (b *ActivityBooks) Forget(sessionID string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if e := b.entries[sessionID]; e != nil {
		b.bytes -= e.bytes
		delete(b.entries, sessionID)
	}
	delete(b.hints, sessionID)
}

// rowHint is what a session's last assembly estimated a row at.
type rowHint struct {
	created time.Time
	perRow  int64
}

// hint is the session's bytes a row (0: none known).
func (b *ActivityBooks) hint(id string, created time.Time) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if h, ok := b.hints[id]; ok && h.created.Equal(created) {
		return h.perRow
	}
	return 0
}

// bookHintsMax bounds the notes: one for each session whose book the count
// put near or over the budget, at most this many.
const bookHintsMax = 1 << 16

// setHint notes what the session's assembly counted a row at, when the
// walk's fold of it (folded bytes) is near or over the budget: over half of
// it. A smaller session's note would decide nothing, so it leaves none (and
// loses one it had). At the bound another session's note makes room, so
// the session just counted always has its own: a dense session is let
// through once and guarded from its next head, however many sessions the
// node has seen; the session whose note was dropped is let through once
// more, if it is dense and assembled again.
func (b *ActivityBooks) setHint(id string, created time.Time, perRow, folded int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if folded <= b.budget/2 {
		delete(b.hints, id)
		return
	}
	if _, ok := b.hints[id]; !ok && len(b.hints) >= bookHintsMax {
		for other := range b.hints {
			delete(b.hints, other)
			break
		}
	}
	b.hints[id] = rowHint{created, perRow}
}

// Assembled is how many books it has assembled since it was made.
func (b *ActivityBooks) Assembled() int64 { return b.assembled.Load() }

// Reflect is the books as a node reflects them (NodeReflection.Books): how
// many it holds and their estimated bytes now, the evictions, the books too
// large to keep, the folds restarted and the walk's fallbacks by cause since
// it was made, and its budget.
func (b *ActivityBooks) Reflect() *domain.NodeBooks {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	f := &b.falls
	var waiting, waits int64
	if b.Gate != nil {
		waiting, waits = b.Gate.Waiting(), b.Gate.Waits()
	}
	return &domain.NodeBooks{Held: len(b.entries), Bytes: b.bytes, Evictions: b.evictions.Load(), Oversized: b.oversized.Load(), Budget: b.budget,
		Restarts: b.restarts.Load(),
		Rebuilds: domain.NodeBookRebuilds{Late: f.late.Load(), Inconsistent: f.inconsistent.Load()},
		Reference: domain.NodeBookReference{OpenWrite: f.openWrite.Load(), OlderHead: f.olderHead.Load(), Broken: f.broken.Load(),
			Filtered: f.filtered.Load(), Grades: f.grades.Load(), GradesNoJudge: f.gradesNoJudge.Load(), GradesNotPlaced: f.gradesNotPlaced.Load(),
			Oversized: f.oversized.Load()},
		Waiting: waiting, Waits: waits}
}

// Len is how many sessions' books it holds.
func (b *ActivityBooks) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.entries)
}

func (b *ActivityBooks) get(id string, created time.Time) *bookEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entries[id]
	if e == nil || !e.created.Equal(created) {
		return nil
	}
	b.tick++
	e.used = b.tick
	return e
}

// put keeps e as the session's book when it fits the budget (see
// ActivityBooks), evicting the least recently read others to make room.
func (b *ActivityBooks) put(id string, e *bookEntry) {
	b.mu.Lock()
	defer b.mu.Unlock()
	old := b.entries[id]
	if old != nil && old.created.Equal(e.created) && old.head > e.head {
		return // a concurrent read stored a newer one
	}
	if old != nil {
		b.bytes -= old.bytes
		delete(b.entries, id)
	}
	if e.bytes > b.budget {
		b.oversized.Add(1)
		return
	}
	// the books whose session's assembly is in flight stay (that assembly
	// puts its own): when the rest cannot make room, nothing is evicted and
	// e is not kept
	var pinned int64
	for k, x := range b.entries {
		if b.flights[k] != nil {
			pinned += x.bytes
		}
	}
	if pinned+e.bytes > b.budget {
		b.evictions.Add(1)
		return
	}
	for b.bytes+e.bytes > b.budget {
		var oldest string
		var at uint64
		for k, x := range b.entries {
			if b.flights[k] == nil && (oldest == "" || x.used < at) {
				oldest, at = k, x.used
			}
		}
		b.bytes -= b.entries[oldest].bytes
		delete(b.entries, oldest)
		b.evictions.Add(1)
	}
	b.tick++
	e.used = b.tick
	b.entries[id] = e
	b.bytes += e.bytes
}

// Unkeyed is how many graded placements had grades with no digest
// (gradesKey), placed afresh and never cached.
func (b *ActivityBooks) Unkeyed() int64 { return b.unkeyed.Load() }

// charge adds delta bytes to e's estimate and the books' total, for the
// graded book cached on e's book (gradedCache): the bound holds with it, by
// evicting the least recently read other books as a put does; false when e
// with it cannot fit (it is over the whole budget, or the books in flight
// leave no room), and then nothing is charged and nothing evicted. A book
// no longer kept (replaced, evicted, forgotten) is charged nothing: its
// cache lives as long as its readers hold it, as the book does. The lock
// order: the cache's own (gradedCache.mu) is held by its caller and taken
// first, the books' (b.mu) second; nothing holding b.mu takes a cache's
// lock (put, evict and Forget never touch a book's cache).
func (b *ActivityBooks) charge(id string, e *bookEntry, delta int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.entries[id] != e {
		return true
	}
	if e.bytes+delta > b.budget {
		return false
	}
	var pinned int64
	for k, x := range b.entries {
		if k == id || b.flights[k] != nil {
			pinned += x.bytes
		}
	}
	if pinned+delta > b.budget {
		return false
	}
	e.bytes += delta
	b.bytes += delta
	for b.bytes > b.budget {
		var oldest string
		var at uint64
		for k, x := range b.entries {
			if k != id && b.flights[k] == nil && (oldest == "" || x.used < at) {
				oldest, at = k, x.used
			}
		}
		b.bytes -= b.entries[oldest].bytes
		delete(b.entries, oldest)
		b.evictions.Add(1)
	}
	return true
}

// ledgerBook is the session's whole ledger and its activities assembled
// without grades: from the books when they hold the session at its head,
// else read (past the books' rows when they hold an older head) and
// assembled, and kept. With lag, a view that says how old it is (as_of),
// a book the floor still holds is served as it is, with the session read
// it was assembled from (the returned sessionRead; else r). atLeast (0:
// none) is a ledger position the caller expects to see (its own write's):
// a held book whose head is behind it, when the session's head as read
// (GetSessionResult.Head, read before any of this) has reached it, is not
// served, and the book is assembled at once; a position past the head is
// no reason to assemble. The returned read's print is the print of the
// book served: the held one's under the floor.
func (u SessionViews) ledgerBook(ctx context.Context, c domain.Caller, r sessionRead, lag bool, atLeast int64, grades []LedgerGrade) ([]domain.LedgerEntry, *activityBook, sessionRead, error) {
	f := r.c.ReadFilter(r.get.Agents)
	// A caller whose reach is not the whole ledger never gets the cached
	// book (it holds every row, unredacted): its own is assembled, counted
	// (TestAFilteredCallerIsCountedAsTheReference). Every route that
	// reaches here admits only whole-ledger readers (journal refuses anyone
	// else), so no filtered caller arrives today: the counter says if one
	// does.
	if u.Books == nil || !f.Whole() {
		// no books (the tests' reference): every read assembles, by no cause
		served := ViewServed{By: ServedByReference}
		if !f.Whole() {
			var falls *walkFalls
			if u.Books != nil {
				falls = &u.Books.falls
			}
			served = falls.count(bookFiltered) // decision 5's path, counted (§4.6)
		}
		r.print = r.bookPrint()
		rows, err := u.wholeLedger(ctx, c, 0)
		if err != nil {
			return nil, nil, r, err
		}
		b := r.assemble(rows, nil)
		b.served = served
		return rows, b, r, nil
	}
	s := r.get.Session
	print := r.bookPrint()
	r.print = print
	// the grades the reader will place over the book, by their digest: an
	// assembly that is the guard's walk (never kept) walks with them once
	// (assemble); "" for a read with none, or none that has a digest
	var gkey string
	if len(grades) > 0 {
		if k, ok := gradesKey(grades); ok {
			gkey = k
		}
	}
	for {
		e, fl := u.Books.peek(s.ID, s.CreatedAt)
		if e != nil && e.at == r.get.Head && e.print == print {
			return e.rows, e.book, r, nil
		}
		// the caller's own write is in the session and not in the book
		behind := e != nil && atLeast > e.head && atLeast <= r.get.Head
		held := lag && e != nil && e.get.Session.Status == s.Status && !behind
		if held && (r.now.Before(e.until) || fl != nil) {
			h := r.asOf(e.get, e.asOf)
			h.print = e.print
			return e.rows, e.book, h, nil // the floor's, or another reader is assembling it
		}
		started := false
		switch {
		case fl == nil:
			fl = u.Books.begin(ctx, s.ID, func(actx context.Context) *flightResult {
				return u.assemble(actx, c, r, e, grades, gkey)
			})
			if fl == nil {
				continue // another reader began between the look and the start
			}
			started = true
		case u.Books.join(fl):
			u.Books.waiting.Add(1)
		default:
			// the assembly in flight has no reader left and is unwinding: wait
			// for it, then look again (and begin a new one)
			select {
			case <-fl.done:
			case <-ctx.Done():
				return nil, nil, r, domain.Unavailable("the session's book was being assembled", ctx.Err())
			}
			continue
		}
		select {
		case <-fl.done:
		case <-ctx.Done():
			// this reader leaves; the assembly goes on while any other is left,
			// and is cancelled (the gate given back) with the last
			u.Books.leave(fl)
			return nil, nil, r, domain.Unavailable("the session's book was being assembled", ctx.Err())
		}
		if fl.panicked != nil {
			panic(fl.panicked)
		}
		res := fl.res
		switch {
		case started:
			// the assembly was made for this read: its result is its own
			return res.rows, res.book, r, res.err
		case res.err == nil && res.at == r.get.Head && res.print == print && (res.book.gradesKey == "" || res.book.gradesKey == gkey):
			// handed the book of the assembly this reader waited on, made for
			// the same head and state (and, where it was walked with grades,
			// for the same grades: another reader's grades look again)
			return res.rows, res.book, r, nil
		}
		// an assembly that failed, or at another head: look again (the book
		// it put, if it was kept, or a new assembly)
	}
}

// assemble is a session's book assembled for the read r (the first of the
// readers waiting on it) from the kept entry e (nil: none): on the assembly's
// own context (ActivityBooks.begin), through the gate when the book will be
// over the budget, and put when it fits.
func (u SessionViews) assemble(ctx context.Context, c domain.Caller, r sessionRead, e *bookEntry, grades []LedgerGrade, gkey string) *flightResult {
	s, print := r.get.Session, r.print
	actors := int64(len(r.get.Agents))
	fail := func(err error) *flightResult { return &flightResult{err: err} }
	// the gate: the assembly of a book over the budget with the walk's state is
	// the reference's walk over every row, which no other of the node's does at
	// the same time. It is decided from the rows' count and bytes, which are
	// known only when they are read: before reading, from the session's head
	// (never fewer than its rows) and the kept entry's bytes, so a session
	// that is plainly over reads none of its rows before its turn; after, from
	// the rows (a session whose payloads are large for its rows enters here,
	// its rows already read). A book the fold will serve, whatever the first
	// said, gives the place back before it is walked.
	var leave func()
	enter := func() error {
		if u.Books.Gate == nil || leave != nil {
			return nil
		}
		l, err := u.Books.Gate.Enter(ctx)
		if err != nil {
			return err
		}
		leave = l
		return nil
	}
	defer func() {
		if leave != nil {
			leave()
		}
	}()
	var after, raw, steps int64
	hint := u.Books.hint(s.ID, s.CreatedAt)
	est := r.get.Head
	if e != nil {
		after, raw, steps = e.head, e.raw, e.steps
		est = int64(len(e.rows)) + max(r.get.Head-e.head, 0)
	}
	if expected(actors, est, steps, raw, hint) > u.Books.budget {
		if err := enter(); err != nil {
			return fail(err)
		}
	}
	start := u.Clock.Now()
	// a book that holds every row the session read names (its head moved
	// by no write: the state alone did, the print) reads none again: the
	// fold it holds is the book's, and only the overlay is read anew
	var more []domain.LedgerEntry
	if e == nil || e.head < r.get.Head {
		var err error
		if more, err = u.wholeLedger(ctx, c, after); err != nil {
			return fail(err)
		}
	}
	moreRaw, moreSteps := bookShape(more)
	raw, steps = raw+moreRaw, steps+moreSteps
	all, log := extendRows(e, more)
	head := after
	if len(all) > 0 {
		head = all[len(all)-1].Pos
	}
	// the guard, decided before either fold is advanced: the estimate put
	// compares for a book with the walk's state, from the rows' count and
	// their variable bytes (the kept book's plus the new rows'), the same
	// figure the book would be kept by, so it never says fits for a book
	// put then finds over the budget. Over it, the walk's fold is not
	// built (its state, a kept fold's, dropped here, so it is freed with
	// the books that still hold its copies) and the book is the
	// reference's walk over the Ledger's rows: the cost before step 4
	oversized := expected(actors, int64(len(all)), steps, raw, hint) > u.Books.budget
	if oversized {
		if err := enter(); err != nil {
			return fail(err)
		}
	} else if leave != nil {
		leave() // the estimate by the head was over; the rows say the fold serves it
		leave = nil
	}
	if err := ctx.Err(); err != nil {
		// every reader left while the rows were read or the gate waited for
		return fail(domain.Unavailable("the session's book was being assembled", err))
	}
	// the Ledger's rows folded on from the kept book's, when its fold is at
	// a write's end of these rows; else from the first row
	fold := newLedgerFold()
	if restarted(e, all) {
		u.Books.restarts.Add(1)
	} else if e != nil {
		fold = e.fold
	}
	fold.walk.countTo(&u.Books.falls)
	v, lrows, folded := fold.advance(r, all)
	var book *activityBook
	switch {
	case oversized:
		fold.walk.drop()
		served := u.Books.falls.count(bookOversized)
		u.Books.falls.walks.Add(1)
		if gkey != "" {
			// the reader will place grades over this book and the book is
			// not kept (when it is over the budget, below): the one walk is
			// the reference's with them, never a second walk to place them
			book = r.walkOver(all, grades, v, lrows).book
			book.gradesKey = gkey
		} else {
			book = r.walkOver(all, nil, v, lrows).book
		}
		book.served = served
	case u.Books.walk != nil:
		book = u.Books.walk(r, all, v, lrows)
	default:
		book = r.assembledOver(all, v, lrows).book
	}
	// the estimate is counted from what the walk kept: the walk's fold when
	// it holds its state, else the reference's book (the guard's, or a book
	// the fold left to the reference's walk with no state of its own)
	rows := int64(len(all))
	counts, walked := fold.walk.counts(actors, rows, steps, raw)
	var bytes int64
	if walked {
		bytes = counts.folded()
	} else {
		counts = referenceCounts(book, actors, rows, steps, raw)
		bytes = counts.guarded()
	}
	var graded *activityBook
	if book.gradesKey != "" && bytes <= u.Books.budget {
		// the count says it fits and it is kept: the kept book is the
		// ungraded walk's (as before), the graded one is this read's alone
		graded = book
		u.Books.falls.walks.Add(1)
		book = r.walkOver(all, nil, v, lrows).book
		book.served = graded.served
		counts = referenceCounts(book, actors, rows, steps, raw)
		bytes = counts.guarded()
	}
	if rows > 0 {
		// what the walk's fold would keep a row at: the guard's walk made the same acts
		u.Books.setHint(s.ID, s.CreatedAt, counts.folded()/rows, counts.folded())
	}
	if walked && bytes > u.Books.budget {
		// the guard let it through (the rows alone said it fits) and the count
		// says it does not: its walk's state is let go, the book is served and,
		// being over the budget by itself, not kept; the next assembly of the
		// session is the guard's (the hint)
		fold.walk.drop()
	}
	u.Books.assembled.Add(1)
	u.Books.folded.Add(int64(folded))
	end := u.Clock.Now()
	var until time.Time
	if h := u.Books.Floor.hold(end.Sub(start)); h > 0 {
		until = end.Add(h)
	}
	entry := &bookEntry{created: s.CreatedAt, at: r.get.Head, head: head, print: print, rows: all, log: log, book: book, get: r.get, asOf: r.now, until: until,
		bytes: bytes, raw: raw, steps: steps, fold: fold}
	if c := book.graded; c != nil {
		// the graded copies a read places over this book are charged to it
		// while it is kept (gradedCache); a placement whose grades have no
		// digest is counted
		c.mu.Lock()
		c.charge = func(delta int64) bool { return u.Books.charge(s.ID, entry, delta) }
		c.unkeyed = &u.Books.unkeyed
		c.mu.Unlock()
	}
	u.Books.put(s.ID, entry)
	if graded != nil {
		book = graded // the entry keeps the ungraded; the reader is handed its own
	}
	return &flightResult{rows: all, book: book, r: r, at: r.get.Head, print: print}
}

// restarted says a kept book's fold cannot be folded on over all and the
// rows fold again from the first: the book has no fold (a book of the
// reference's), or its fold's head is not a write's end in all. Neither is
// reached by the books' own path today: every kept book is put with its
// fold (ledgerBook), its rows are the next read's prefix as they were
// folded (a position's row never changes once read, and none commits below
// a position read), and a fold advances only under its session's single
// flight before the book that holds it is replaced. No book kept (e nil) is
// a cold book, not a restart.
func restarted(e *bookEntry, all []domain.LedgerEntry) bool {
	return e != nil && (e.fold == nil || !e.fold.within(all))
}

// asOf is r as of an earlier read of the session: its row, actors and
// head as get holds them, at now (the caller stays r's).
func (r sessionRead) asOf(get GetSessionResult, now time.Time) sessionRead {
	r.get, r.now = get, now
	r.byID = make(map[string]domain.Agent, len(get.Agents))
	for _, a := range get.Agents {
		r.byID[a.ID] = a
	}
	return r
}

// bookPrint is a digest of what the assembly reads beside the rows: the
// actors as they stand (status, epochs, whether a turn is receiving now,
// held calls, names, place in the tree, close), the participants, the
// parks and the pending retries. Two reads at one head with one print
// assemble the same book.
func (r sessionRead) bookPrint() string {
	type held struct {
		Call, Reason, Connection, Tool, Prompt string
		To                                     *domain.CallAddressee
		At                                     time.Time
	}
	type actor struct {
		ID, Parent, Path, Def, Name, Instance string
		Status                                domain.AgentStatus
		Epoch, Final                          int64
		Receiving                             bool
		Closed                                *time.Time
		Held                                  []held
	}
	var actors []actor
	for _, a := range r.get.Agents {
		x := actor{ID: a.ID, Parent: a.ParentID, Path: a.Path, Def: a.DefinitionURN, Name: a.DisplayName(), Instance: a.InstanceKey,
			Status: a.Status, Epoch: a.Epoch, Final: a.FinalEpoch, Receiving: domain.Receiving(a, r.now), Closed: a.ClosedAt}
		for _, h := range domain.Shown(a).Held {
			x.Held = append(x.Held, held{Call: h.CallID, Reason: string(h.Reason), Connection: h.Connection, Tool: h.Tool, Prompt: h.Prompt, To: h.To, At: h.RequestedAt})
		}
		actors = append(actors, x)
	}
	var retries []string
	for id := range r.get.Retries {
		retries = append(retries, id)
	}
	sort.Strings(retries)
	raw, _ := json.Marshal(struct {
		Actors       []actor
		Participants []domain.Participant
		Parks        map[string]domain.Park
		Retries      []string
		Status       domain.SessionStatus
	}{actors, r.get.Session.Participants, r.get.Parks, retries, r.get.Session.Status})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
