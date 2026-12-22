package usecase

import (
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// No reader of a book takes the walk's lock to place grades over it (step
// 6): a placement reads the book alone, so it never waits on a fold and
// never finds the walk moved.

// Several readers place grades over books at different heads of one moving
// graded session while one assembly folds the walk on, under -race: each
// reader's graded view is the reference's with the grades at its own head,
// every time. And none takes the walk's mutex: with it held by the test
// (the folding assembly stopped at it before its next book), every reader
// places the grades over every book it has, each afresh (a cold cache), to
// the end; only then is the mutex let go.
func TestReadersPlaceGradesOverTheirBooksWhileTheWalkFolds(t *testing.T) {
	in := builtGradeCases(t)
	ends := writeEnds(in.rows)
	r := in.opsRead(in.agents, in.stuck, in.now)
	type head struct {
		rows   []domain.LedgerEntry
		grades []LedgerGrade
		want   string
		book   *activityBook
	}
	heads := make([]*head, 0, len(ends))
	for _, e := range ends {
		rows := in.rows[:e+1]
		grades := gradesTo(in.grades, rows[e].Pos)
		if len(grades) == 0 {
			continue
		}
		heads = append(heads, &head{rows: rows, grades: grades, want: jsonOfAny(shownActivities(r.walkOver(rows, grades, nil, nil).book))})
	}
	require.Greater(t, len(heads), 4, "heads with grades to read at")
	// place is h's book with its grades placed afresh (a cold cache of the
	// reader's own: every call places), from the book alone
	place := func(h *head) error {
		b := *h.book
		b.graded = &gradedCache{}
		g, _ := b.withGrades(h.grades)
		if g == nil {
			return fmt.Errorf("the book at pos %d was not placed over", h.rows[len(h.rows)-1].Pos)
		}
		if got := jsonOfAny(shownActivities(g)); got != h.want {
			return fmt.Errorf("the graded book at pos %d is not the reference's", h.rows[len(h.rows)-1].Pos)
		}
		return nil
	}
	fold := testFold()
	mid := len(heads) / 2
	reached, locked := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	published := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i, h := range heads {
			if i == mid {
				// the books before it published: the test takes the walk's
				// mutex, and this book waits on it
				reached <- struct{}{}
				<-locked
			}
			v, lrows, _ := fold.advance(r, h.rows)
			b, _ := fold.walk.book(r, h.rows, v, lrows)
			mu.Lock()
			heads[i].book, published = b, i+1
			mu.Unlock()
		}
	}()
	pass := func() error {
		mu.Lock()
		n := published
		mu.Unlock()
		for _, h := range heads[:n] {
			if err := place(h); err != nil {
				return err
			}
		}
		return nil
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	stop := make(chan struct{})
	for k := 0; k < 4; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if err := pass(); err != nil {
					errs <- err
					return
				}
				select {
				case <-stop:
					return
				default:
				}
			}
		}()
	}
	select {
	case <-reached:
	case <-time.After(30 * time.Second):
		t.Fatal("the fold never reached the hold")
	}
	fold.walk.mu.Lock()
	close(locked)
	// the walk's mutex is held, the fold stopped at it: every book published
	// is placed over to the end
	passed := make(chan error, 1)
	go func() { passed <- pass() }()
	select {
	case err := <-passed:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("a placement waited on the walk's mutex")
	}
	fold.walk.mu.Unlock()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the fold never finished")
	}
	close(stop)
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.NoError(t, pass(), "every head, the fold done")
}

// The construction behind it: what a placement reads (a book's bookJudge,
// and the place method's every parameter) reaches no walk's fold, rows'
// fold, fold view, assembler or mutex, so no placement can take the walk's
// lock or read its working state.
func TestAPlacementHoldsNoWayToTheWalk(t *testing.T) {
	banned := map[reflect.Type]string{
		reflect.TypeOf(walkFold{}):     "the walk's fold",
		reflect.TypeOf(ledgerFold{}):   "the rows' fold",
		reflect.TypeOf(foldView{}):     "a fold's view",
		reflect.TypeOf(assembler{}):    "the walk's state",
		reflect.TypeOf(activityBook{}): "a book (its fold view)",
		reflect.TypeOf(sync.Mutex{}):   "a mutex",
		reflect.TypeOf(sync.RWMutex{}): "a mutex",
	}
	// the opaque fields allowed, by path, with why: none holds the walk
	opaque := map[string]string{
		"place's parameter 0[].r.c.Identity.Ext[].Data": "an identity's extension data, the authenticator's (the read's caller)",
	}
	seen := map[reflect.Type]bool{}
	var reach func(t reflect.Type, path string) []string
	reach = func(ty reflect.Type, path string) []string {
		if seen[ty] {
			return nil
		}
		seen[ty] = true
		if what, ok := banned[ty]; ok {
			return []string{path + " is " + what}
		}
		var out []string
		switch ty.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			out = append(out, reach(ty.Elem(), path+"[]")...)
		case reflect.Map:
			out = append(out, reach(ty.Key(), path+"{key}")...)
			out = append(out, reach(ty.Elem(), path+"{}")...)
		case reflect.Struct:
			for i := 0; i < ty.NumField(); i++ {
				f := ty.Field(i)
				out = append(out, reach(f.Type, path+"."+f.Name)...)
			}
		case reflect.Func, reflect.Interface, reflect.Chan:
			if opaque[path] != "" {
				return nil
			}
			out = append(out, path+" is a "+ty.Kind().String()+", which a placement could reach anything through")
		}
		return out
	}
	m := reflect.TypeOf((*bookJudge).place)
	var found []string
	for i := 0; i < m.NumIn(); i++ {
		found = append(found, reach(m.In(i), fmt.Sprintf("place's parameter %d", i))...)
	}
	require.Empty(t, found)
}

// The graded cache is counted in the books' bound (gradedCache.charge): a
// graded book cached on a kept book adds its estimate to that book's entry
// and to the books' total, more judged copies a larger estimate; the bound
// holds with it, a charge evicting the least recently read other book as a
// put does; and a cache that cannot fit beside its book is not kept (the
// graded read served all the same, uncounted, and placed again next read).
func TestTheGradedCacheIsCountedInTheBooksBound(t *testing.T) {
	in := builtGradeCases(t)
	node := &booksNode{sessions: map[string]*booksSession{in.s.ID: {s: in.s, agents: in.agents, rows: in.rows}}}
	other := node.add("eu.other")
	ctx := t.Context()
	measure := func(budget int64, grades []LedgerGrade) (*ActivityBooks, *bookEntry, int64) {
		t.Helper()
		node.mu.Lock()
		node.grades = grades
		node.mu.Unlock()
		books := NewActivityBooks(budget)
		books.Floor = BookFloor{}
		u := node.views(books)
		_, err := u.Ledger(ctx, booksOps(other), LedgerViewQuery{})
		require.NoError(t, err)
		_, err = u.Ledger(ctx, booksOps(in.s), LedgerViewQuery{})
		require.NoError(t, err)
		e := books.get(in.s.ID, in.s.CreatedAt)
		require.NotNil(t, e)
		before := e.bytes
		_, err = u.Activity(ctx, booksOps(in.s), ActivityViewQuery{})
		require.NoError(t, err)
		return books, e, before
	}
	// room for everything: the cache's estimate on its entry and the total
	books, e, before := measure(0, in.grades[:1])
	one := e.book.graded.bytes
	require.Positive(t, one)
	require.NotNil(t, e.book.graded.book, "cached")
	require.Equal(t, before+one, e.bytes, "charged to its entry")
	f := books.Reflect()
	require.Equal(t, books.get("eu.other", other.CreatedAt).bytes+e.bytes, f.Bytes, "and to the books' total")
	_, e, _ = measure(0, in.grades)
	all := e.book.graded.bytes
	require.Greater(t, all, one, "more judged copies, a larger estimate")
	// room for both books and not the cache: the other book, read least
	// recently, is evicted for it, and the bound holds
	ob := books.get("eu.other", other.CreatedAt).bytes
	books, e, before = measure(before+max(ob, all), in.grades) // both books fit, and not both with the cache
	require.NotNil(t, e.book.graded.book, "cached")
	f = books.Reflect()
	require.LessOrEqual(t, f.Bytes, f.Budget, "the bound holds")
	require.Equal(t, 1, f.Held, "the other book evicted for the cache")
	require.EqualValues(t, 1, f.Evictions)
	require.Equal(t, before+all, f.Bytes)
	// room for the book alone: the cache is not kept, nothing evicted for it,
	// and the read is served all the same (the fold's)
	books, e, before = measure(before, in.grades)
	require.Nil(t, e.book.graded.book, "not cached: it cannot fit beside its book")
	f = books.Reflect()
	require.Equal(t, before, e.bytes)
	require.LessOrEqual(t, f.Bytes, f.Budget)
	u := node.views(books)
	got, err := u.Activity(ctx, booksOps(in.s), ActivityViewQuery{Limit: MaxActivityViewLimit})
	require.NoError(t, err)
	require.Equal(t, foldServed, got.Served)
	require.Empty(t, activityDiff(shownActivities(r0(in).walkOver(in.rows, in.grades, nil, nil).book), got.Activities))
}

// r0 is in's read as the books' views read it (their clock).
func r0(in *ledgerInput) sessionRead {
	return in.opsRead(in.agents, Stuck{}, time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC))
}
