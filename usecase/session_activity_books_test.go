package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// booksNode is SessionViews over sessions held in memory: Get answers a
// session's row, agents and head; ReadLedger pages its rows and counts the
// rows it handed out.
type booksNode struct {
	mu       sync.Mutex
	sessions map[string]*booksSession
	read     int     // rows handed out
	afters   []int64 // each read's AfterPos
	// clk, when set, is the views' clock, and every ledger read advances
	// it by cost: an assembly that takes cost (the floor's seam)
	clk  *drivenClock
	cost time.Duration
	// hold, when set, is waited on by the first ledger read
	hold chan struct{}
	// grades, when set, are every session's grades (the views' Grades)
	grades []LedgerGrade
	// lag is how many rows the session's snapshot head (Get's) is behind
	// its ledger: a commit between the session read and the ledger read
	lag int
	// meterSteps, when set, is the steps every session's meter counts, not the
	// ledger's
	meterSteps int64
}

// drivenClock is a clock the test moves.
type drivenClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *drivenClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *drivenClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type booksSession struct {
	s      domain.Session
	agents []domain.Agent
	rows   []domain.LedgerEntry
}

func (b *booksNode) views(books *ActivityBooks) SessionViews {
	var clock domain.Clock = fixedClock{time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)}
	if b.clk != nil {
		clock = b.clk
	}
	return SessionViews{Books: books, Clock: clock,
		Grades: func(context.Context, string, string) ([]LedgerGrade, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			return append([]LedgerGrade(nil), b.grades...), nil
		},
		Get: func(_ context.Context, c domain.Caller) (GetSessionResult, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			x := b.sessions[c.Session.ID]
			if x == nil {
				return GetSessionResult{}, domain.NotFound("session", c.Session.ID)
			}
			var head, steps int64
			if len(x.rows) > b.lag {
				head = x.rows[len(x.rows)-1-b.lag].Pos
			}
			for _, e := range x.rows {
				if e.Entry == domain.EntryStep {
					steps++
				}
			}
			if b.meterSteps > 0 {
				steps = b.meterSteps
			}
			x.s.Meter = domain.Meter{domain.CounterSteps: steps}
			return GetSessionResult{Session: x.s, Agents: append([]domain.Agent(nil), x.agents...), Head: head}, nil
		},
		ReadLedger: func(_ context.Context, c domain.Caller, q ReadLedgerQuery) (ReadLedgerResult, error) {
			b.mu.Lock()
			hold := b.hold
			b.hold = nil
			b.mu.Unlock()
			if hold != nil {
				<-hold
			}
			if b.clk != nil {
				b.clk.advance(b.cost)
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			x := b.sessions[c.Session.ID]
			if x == nil {
				return ReadLedgerResult{}, domain.NotFound("session", c.Session.ID)
			}
			out := ReadLedgerResult{Entries: []domain.LedgerEntry{}}
			for _, e := range x.rows {
				if e.Pos > q.AfterPos && len(out.Entries) < q.Limit {
					out.Entries = append(out.Entries, e)
				}
			}
			b.read += len(out.Entries)
			b.afters = append(b.afters, q.AfterPos)
			return out, nil
		}}
}

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

// add is the fixture's session under id, with its rows.
func (b *booksNode) add(id string) domain.Session {
	s, agents, rows := activityFixture()
	s.ID = id
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sessions == nil {
		b.sessions = map[string]*booksSession{}
	}
	b.sessions[id] = &booksSession{s: s, agents: agents, rows: rows}
	return s
}

// grow appends a turn of back's to the session: a message and its step.
func (b *booksNode) grow(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	x := b.sessions[id]
	pos := x.rows[len(x.rows)-1].Pos
	at := x.rows[0].At
	x.agents[1].Epoch++
	x.rows = append(x.rows,
		domain.LedgerEntry{Pos: pos + 1, Entry: "message", Kind: "handoff", FromAgent: "front-1", ToAgent: "back-1", Seq: pos + 1, Payload: json.RawMessage(`{"text":"more"}`), At: at},
		domain.LedgerEntry{Pos: pos + 2, Entry: "processed", Kind: "handoff", FromAgent: "front-1", ToAgent: "back-1", Seq: pos + 1, Payload: json.RawMessage(`{"text":"more"}`), At: at},
		domain.LedgerEntry{Pos: pos + 3, Entry: domain.EntryStep, FromAgent: "back-1", At: at, Step: &domain.TurnStep{AgentID: "back-1", Epoch: x.agents[1].Epoch, Step: 1, Final: true,
			Notes: []domain.Note{domain.SummaryNote(fmt.Sprintf("filed %d", pos))}}})
}

func (b *booksNode) purge(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.sessions, id)
}

func booksOps(s domain.Session) domain.Caller {
	return domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s)
}

// A session's activities are assembled once per head: reads at one head
// share one book and read no row again; a session that grew is assembled
// again over the rows past the kept head alone; the links it serves are
// the ones a fresh assembly serves.
func TestTheActivityBooksAssembleOncePerHead(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	first, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	read := node.read
	for i := 0; i < 5; i++ {
		again, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
		require.NoError(t, err)
		assert.Equal(t, first.Rows, again.Rows)
		_, err = u.Step(ctx, booksOps(s), 2)
		require.NoError(t, err)
	}
	assert.Equal(t, int64(1), books.Assembled(), "one head, one assembly")
	assert.Equal(t, read, node.read, "and no row read again")

	node.grow("eu.s1")
	grown, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, int64(2), books.Assembled(), "a head that grew assembles again")
	assert.Equal(t, read+3, node.read, "over the rows past the kept head alone")
	fresh, err := node.views(nil).Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, fresh.Rows, grown.Rows, "the kept book links as a fresh one does")
	assert.Equal(t, fresh.Turns, grown.Turns)
}

// What the assembly reads beside the rows moving (an actor's status at one
// head) assembles again: the kept book is the rows' and the actors' both.
func TestTheActivityBooksAssembleAgainWhenTheActorsMove(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	_, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	node.mu.Lock()
	node.sessions["eu.s1"].agents[1].Status = domain.AgentClosed
	node.mu.Unlock()
	_, err = u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, int64(2), books.Assembled())
}

// Concurrent reads of one session and of several are safe (-race) and
// serve what a fresh assembly serves.
func TestTheActivityBooksUnderConcurrentReads(t *testing.T) {
	node := &booksNode{}
	books := NewActivityBooks(2 * oneBook()) // two sessions' books at most
	u := node.views(books)
	ctx := context.Background()
	var ss []domain.Session
	for i := 0; i < 3; i++ {
		ss = append(ss, node.add(fmt.Sprintf("eu.s%d", i)))
	}
	want, err := node.views(nil).Ledger(ctx, booksOps(ss[0]), LedgerViewQuery{})
	require.NoError(t, err)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := ss[i%3]
			got, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
			if err != nil {
				errs <- err
				return
			}
			if s.ID == ss[0].ID && !assert.ObjectsAreEqual(want.Rows, got.Rows) {
				errs <- fmt.Errorf("read %d differs", i)
			}
			if _, err := u.Activity(ctx, booksOps(s), ActivityViewQuery{}); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// Never across a purge: a purge forgets the session's book, and a purged
// session's read is refused before the books are asked; a session made
// again under the same id (an import of its archive) is a new entry.
func TestTheActivityBooksNeverServeAcrossAPurge(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	_, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	require.Equal(t, 1, books.Len())

	node.purge("eu.s1")
	_, err = u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	assert.True(t, domain.HasCode(err, "not_found"), "a purged session is not read from the books: %v", err)
	books.Forget("eu.s1")
	assert.Zero(t, books.Len(), "a purge forgets it")

	// kept across a purge on another node (no Forget here): the session
	// made again is a new one by its creation, never the old book
	_, err = u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.Error(t, err)
	again := node.add("eu.s1")
	node.mu.Lock()
	node.sessions["eu.s1"].s.CreatedAt = again.CreatedAt.Add(time.Hour)
	node.sessions["eu.s1"].rows = node.sessions["eu.s1"].rows[:3]
	node.mu.Unlock()
	_, err = u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	before := books.Assembled()
	node.mu.Lock()
	node.sessions["eu.s1"].s.CreatedAt = again.CreatedAt.Add(2 * time.Hour)
	node.mu.Unlock()
	got, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, before+1, books.Assembled(), "another creation, another book")
	assert.Len(t, got.Rows, 1)
}

// The purge use case forgets what the books hold of the session.
func TestAPurgeForgetsTheSessionsBook(t *testing.T) {
	var forgot []string
	u := PurgeSession{Forget: func(id string) { forgot = append(forgot, id) }}
	u.forget("eu.s1")
	assert.Equal(t, []string{"eu.s1"}, forgot)
}

// The cost of a followed page (S17): a forward read on a cold book reads
// the ledger once from its start; at one head it reads nothing; on a head
// that grew it reads past the kept head alone, never from 0 again.
func TestAForwardReadOfTheLedgerReadsPastTheBooksHead(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	books := NewActivityBooks(0)
	u := node.views(books)
	ctx := context.Background()
	first, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{})
	require.NoError(t, err)
	require.NotNil(t, first.Newer)
	assert.Equal(t, []int64{0}, node.afters, "a cold book: one read from the start")
	head := first.Newer.After

	node.afters = nil
	at := head
	again, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{After: &at})
	require.NoError(t, err)
	assert.Empty(t, again.Rows)
	assert.Empty(t, node.afters, "at one head: no read")

	node.grow("eu.s1")
	node.afters = nil
	grown, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{After: &at})
	require.NoError(t, err)
	assert.Equal(t, []int64{head}, node.afters, "past the kept head alone, never 0")
	require.Len(t, grown.Rows, 1)
	assert.Equal(t, head+3, grown.Newer.After)
}

// A forward read on a node whose books hold nothing of the session (a
// cold book: a restart, the session evicted) pays one whole read, then
// reads past its head.
func TestAForwardReadOnAColdBookReadsOnceFromTheStart(t *testing.T) {
	node := &booksNode{}
	s := node.add("eu.s1")
	u := node.views(NewActivityBooks(0))
	ctx := context.Background()
	at := int64(3)
	_, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{After: &at})
	require.NoError(t, err)
	assert.Equal(t, []int64{0}, node.afters, "the book is the whole ledger")
	head := node.sessions["eu.s1"].rows[len(node.sessions["eu.s1"].rows)-1].Pos
	node.grow("eu.s1")
	node.afters = nil
	_, err = u.Ledger(ctx, booksOps(s), LedgerViewQuery{After: &at})
	require.NoError(t, err)
	assert.Equal(t, []int64{head}, node.afters)
}
