// Package storetest is the outbound module's Store contract: one suite,
// run against the in-memory store and the SQLite and Postgres ones. A
// behavior difference between them is a bug in the contract.
package storetest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/outbound"
)

// T0 is the scenarios' clock.
var T0 = time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)

// Run runs every scenario on a fresh store from open.
func Run(t *testing.T, open func(t *testing.T) outbound.Store) {
	for name, fn := range map[string]func(*testing.T, outbound.Store){
		"Open":          testOpen,
		"Advance":       testAdvance,
		"Fail":          testFail,
		"DeadLetter":    testDeadLetter,
		"DeadLetters":   testDeadLetters,
		"Claim":         testClaim,
		"CloseFinish":   testCloseFinish,
		"Attempts":      testAttempts,
		"DeleteSession": testDeleteSession,
		"SessionsAfter": testSessionsAfter,
		"Runtime":       testRuntime,
		"Remove":        testRemove,
		"NotFound":      testNotFound,
		"Cancelled":     testCancelled,
		"Concurrent":    testConcurrent,

		"InstantsReadBackToTheMicrosecond": testInstantsReadBackToTheMicrosecond,
		"BoundsAreCutLikeStoredTimes":      testBoundsAreCutLikeStoredTimes,
	} {
		t.Run(name, func(t *testing.T) { fn(t, open(t)) })
	}
}

// Cursor is a fresh cursor for (session, ingress) at T0.
func Cursor(session, ingress string) outbound.Cursor {
	ten := domain.Duration(10 * time.Second)
	return outbound.Cursor{Session: session, Ingress: ingress, App: "support", Agent: "front", Actor: "a-" + ingress,
		Target: domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://hooks.example/" + ingress, Credential: "secret:hook",
			Headers: map[string]string{"X-Tenant": "acme"}, Types: []string{"reply"}, Timeout: &ten},
		CreatedAt: T0, UpdatedAt: T0}
}

func open(t *testing.T, s outbound.Store, c outbound.Cursor) {
	t.Helper()
	require.NoError(t, s.Open(context.Background(), c))
}

func one(t *testing.T, s outbound.Store, session, ingress string) outbound.Cursor {
	t.Helper()
	cs, err := s.Cursors(context.Background(), outbound.CursorQuery{Session: session})
	require.NoError(t, err)
	for _, c := range cs {
		if c.Ingress == ingress {
			return c
		}
	}
	t.Fatalf("no cursor %s/%s", session, ingress)
	return outbound.Cursor{}
}

func testOpen(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	want := Cursor("s1", "sms")
	open(t, s, want)
	got := one(t, s, "s1", "sms")
	assert.Equal(t, want, got, "every field round-trips")

	// opening again keeps what is there
	require.NoError(t, s.Advance(ctx, "s1", "sms", 3, 1, T0.Add(time.Second)))
	again := Cursor("s1", "sms")
	again.Target.URL = "https://elsewhere.example"
	open(t, s, again)
	got = one(t, s, "s1", "sms")
	assert.Equal(t, int64(3), got.Position)
	assert.Equal(t, "https://hooks.example/sms", got.Target.URL)

	// a target with no headers, types or timeout round-trips as such
	bare := outbound.Cursor{Session: "s1", Ingress: "bare", App: "support", Agent: "front", Actor: "a1",
		Target: domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example"}, CreatedAt: T0, UpdatedAt: T0}
	open(t, s, bare)
	assert.Equal(t, bare, one(t, s, "s1", "bare"))

	// ordered by (session, ingress); the pending listing spans sessions
	open(t, s, Cursor("s0", "web"))
	all, err := s.Cursors(ctx, outbound.CursorQuery{})
	require.NoError(t, err)
	var keys []string
	for _, c := range all {
		keys = append(keys, c.Session+"/"+c.Ingress)
	}
	assert.Equal(t, []string{"s0/web", "s1/bare", "s1/sms"}, keys)
	none, err := s.Cursors(ctx, outbound.CursorQuery{Session: "nope"})
	require.NoError(t, err)
	assert.Empty(t, none)
}

func testAdvance(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	open(t, s, Cursor("s1", "sms"))
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 1, At: T0, Status: 503, Error: "busy"}, T0.Add(time.Second)))
	at := T0.Add(2 * time.Second)
	require.NoError(t, s.Advance(ctx, "s1", "sms", 1, 1, at))
	c := one(t, s, "s1", "sms")
	assert.Equal(t, int64(1), c.Position)
	assert.Equal(t, int64(1), c.Delivered)
	assert.Zero(t, c.Attempts)
	assert.Empty(t, c.LastError)
	assert.True(t, c.NextAt.IsZero())
	assert.Equal(t, T0, c.LastAttemptAt, "the last failure's time stays")
	assert.Equal(t, at, c.UpdatedAt)

	// entries the target does not want move it without counting
	require.NoError(t, s.Advance(ctx, "s1", "sms", 4, 0, at))
	c = one(t, s, "s1", "sms")
	assert.Equal(t, int64(4), c.Position)
	assert.Equal(t, int64(1), c.Delivered)

	// a delivery made again changes nothing
	require.NoError(t, s.Advance(ctx, "s1", "sms", 2, 1, at.Add(time.Second)))
	c = one(t, s, "s1", "sms")
	assert.Equal(t, int64(4), c.Position)
	assert.Equal(t, int64(1), c.Delivered)
	assert.Equal(t, at, c.UpdatedAt)
}

func testFail(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	open(t, s, Cursor("s1", "sms"))
	next := T0.Add(time.Second)
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 1, At: T0, Status: 503, Error: "busy"}, next))
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 1, At: next, Error: "connection refused"}, T0.Add(3*time.Second)))
	c := one(t, s, "s1", "sms")
	assert.Equal(t, int64(0), c.Position)
	assert.Equal(t, 2, c.Attempts)
	assert.Equal(t, "connection refused", c.LastError)
	assert.Equal(t, next, c.LastAttemptAt)
	assert.Equal(t, T0.Add(3*time.Second), c.NextAt)
	assert.Zero(t, c.DeadLetters)

	// an attempt at or below the position is logged, the cursor untouched
	require.NoError(t, s.Advance(ctx, "s1", "sms", 1, 1, next))
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 1, At: next, Status: 500, Error: "late"}, T0.Add(time.Hour)))
	c = one(t, s, "s1", "sms")
	assert.Zero(t, c.Attempts)
	assert.Empty(t, c.LastError)
	assert.True(t, c.NextAt.IsZero())
	log, err := s.Attempts(ctx, "s1", 0)
	require.NoError(t, err)
	assert.Len(t, log, 3)
}

func testDeadLetter(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	open(t, s, Cursor("s1", "sms"))
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 2, At: T0, Status: 503, Error: "busy"}, T0.Add(time.Second)))
	at := T0.Add(time.Second)
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 2, At: at, Status: 400, Error: "bad request", Dead: true}, time.Time{}))
	c := one(t, s, "s1", "sms")
	assert.Equal(t, int64(2), c.Position, "past the entry")
	assert.Equal(t, int64(1), c.DeadLetters)
	assert.Zero(t, c.Attempts)
	assert.Equal(t, "bad request", c.LastError, "the error stays to be read")
	assert.Equal(t, at, c.LastAttemptAt)
	assert.True(t, c.NextAt.IsZero())
	assert.Zero(t, c.Delivered)
	log, err := s.Attempts(ctx, "s1", 0)
	require.NoError(t, err)
	require.Len(t, log, 2)
	assert.Equal(t, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 2, At: at, Status: 400, Error: "bad request", Dead: true}, log[1])
}

func testClaim(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	open(t, s, Cursor("s1", "sms"))
	lease := 30 * time.Second
	ok, err := s.Claim(ctx, "s1", "sms", "n1", T0.Add(lease), T0)
	require.NoError(t, err)
	assert.True(t, ok, "nobody held it")
	ok, err = s.Claim(ctx, "s1", "sms", "n2", T0.Add(time.Second+lease), T0.Add(time.Second))
	require.NoError(t, err)
	assert.False(t, ok, "n1's lease runs")
	ok, err = s.Claim(ctx, "s1", "sms", "n1", T0.Add(2*time.Second+lease), T0.Add(2*time.Second))
	require.NoError(t, err)
	assert.True(t, ok, "the owner renews")
	c := one(t, s, "s1", "sms")
	assert.Equal(t, "n1", c.Owner)
	assert.Equal(t, T0.Add(2*time.Second+lease), c.LeaseUntil)
	later := T0.Add(time.Minute)
	ok, err = s.Claim(ctx, "s1", "sms", "n2", later.Add(lease), later)
	require.NoError(t, err)
	assert.True(t, ok, "the lease ran out: n2 takes it over")
	assert.Equal(t, "n2", one(t, s, "s1", "sms").Owner)
}

func testCloseFinish(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	open(t, s, Cursor("s1", "sms"))
	open(t, s, Cursor("s1", "web"))
	open(t, s, Cursor("s2", "sms"))
	at := T0.Add(time.Minute)
	require.NoError(t, s.Close(ctx, "s1", at))
	require.NoError(t, s.Close(ctx, "s1", at), "closing again")
	assert.True(t, one(t, s, "s1", "sms").Closing)
	assert.True(t, one(t, s, "s1", "web").Closing)
	assert.False(t, one(t, s, "s2", "sms").Closing)
	assert.NoError(t, s.Close(ctx, "unknown", at), "a session it never saw")

	require.NoError(t, s.Finish(ctx, "s1", "sms", at))
	assert.True(t, one(t, s, "s1", "sms").Done)
	pending, err := s.Cursors(ctx, outbound.CursorQuery{})
	require.NoError(t, err)
	var keys []string
	for _, c := range pending {
		keys = append(keys, c.Session+"/"+c.Ingress)
	}
	assert.Equal(t, []string{"s1/web", "s2/sms"}, keys, "a done cursor is not pending")
	all, err := s.Cursors(ctx, outbound.CursorQuery{Session: "s1"})
	require.NoError(t, err)
	assert.Len(t, all, 2, "a session's listing keeps its done cursors")
}

func testAttempts(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	open(t, s, Cursor("s1", "sms"))
	open(t, s, Cursor("s2", "sms"))
	for i := range 5 {
		require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 1, At: T0.Add(time.Duration(i) * time.Second), Status: 500 + i, Error: "e"}, T0))
	}
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s2", Ingress: "sms", Pos: 1, At: T0, Status: 503}, T0))
	log, err := s.Attempts(ctx, "s1", 0)
	require.NoError(t, err)
	require.Len(t, log, 5)
	assert.Equal(t, 500, log[0].Status, "oldest first")
	last, err := s.Attempts(ctx, "s1", 2)
	require.NoError(t, err)
	require.Len(t, last, 2)
	assert.Equal(t, []int{503, 504}, []int{last[0].Status, last[1].Status}, "the last two, oldest first")
	none, err := s.Attempts(ctx, "s3", 0)
	require.NoError(t, err)
	assert.Empty(t, none)
}

func testDeleteSession(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	open(t, s, Cursor("s1", "sms"))
	open(t, s, Cursor("s2", "sms"))
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 1, At: T0, Status: 503}, T0))
	require.NoError(t, s.DeleteSession(ctx, "s1"))
	require.NoError(t, s.DeleteSession(ctx, "s1"), "deleting again")
	cs, err := s.Cursors(ctx, outbound.CursorQuery{Session: "s1"})
	require.NoError(t, err)
	assert.Empty(t, cs)
	log, err := s.Attempts(ctx, "s1", 0)
	require.NoError(t, err)
	assert.Empty(t, log)
	assert.Len(t, func() []outbound.Cursor { c, _ := s.Cursors(ctx, outbound.CursorQuery{Session: "s2"}); return c }(), 1)
}

func testNotFound(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	assert.True(t, domain.HasCode(s.Advance(ctx, "s1", "sms", 1, 1, T0), outbound.CodeCursorNotFound))
	assert.True(t, domain.HasCode(s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 1, At: T0}, T0), outbound.CodeCursorNotFound))
	assert.True(t, domain.HasCode(s.Finish(ctx, "s1", "sms", T0), outbound.CodeCursorNotFound))
	_, err := s.Claim(ctx, "s1", "sms", "n1", T0, T0)
	assert.True(t, domain.HasCode(err, outbound.CodeCursorNotFound))
}

func testCancelled(t *testing.T, s outbound.Store) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.True(t, domain.HasCode(s.Open(ctx, Cursor("s1", "sms")), "unavailable"))
	_, err := s.Cursors(ctx, outbound.CursorQuery{})
	assert.True(t, domain.HasCode(err, "unavailable"))
	assert.True(t, domain.HasCode(s.Advance(ctx, "s1", "sms", 1, 1, T0), "unavailable"))
}

// Concurrent advances of one cursor leave it at the highest position,
// each delivery counted once at most.
func testConcurrent(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	open(t, s, Cursor("s1", "sms"))
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.Advance(ctx, "s1", "sms", int64(i+1), 1, T0)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	c := one(t, s, "s1", "sms")
	assert.Equal(t, int64(8), c.Position)
	assert.LessOrEqual(t, c.Delivered, int64(8))
	assert.GreaterOrEqual(t, c.Delivered, int64(1))
}

// A run-time target (an edge's, registered while the session runs) is a
// cursor like the others, its Runtime and Format kept.
func testRuntime(t *testing.T, s outbound.Store) {
	c := Cursor("s1", "agents#t1#cfg")
	c.Runtime, c.Format, c.Position = true, "a2a", 7
	c.Target.Credential, c.Target.Types = "", nil
	open(t, s, c)
	got := one(t, s, "s1", "agents#t1#cfg")
	assert.True(t, got.Runtime)
	assert.Equal(t, "a2a", got.Format)
	assert.Equal(t, int64(7), got.Position, "it starts where its registrar said")
	open(t, s, Cursor("s1", "web"))
	got = one(t, s, "s1", "web")
	assert.False(t, got.Runtime)
	assert.Equal(t, "", got.Format)
}

// Remove deletes one cursor and its log, leaving the session's others.
func testRemove(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	open(t, s, Cursor("s1", "a"))
	open(t, s, Cursor("s1", "b"))
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "a", Pos: 1, At: T0, Error: "x"}, T0.Add(time.Second)))
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "b", Pos: 1, At: T0, Error: "y"}, T0.Add(time.Second)))
	removed, err := s.Remove(ctx, "s1", "a")
	require.NoError(t, err)
	assert.True(t, removed)
	cs, err := s.Cursors(ctx, outbound.CursorQuery{Session: "s1"})
	require.NoError(t, err)
	require.Len(t, cs, 1)
	assert.Equal(t, "b", cs[0].Ingress)
	log, err := s.Attempts(ctx, "s1", 0)
	require.NoError(t, err)
	require.Len(t, log, 1)
	assert.Equal(t, "b", log[0].Ingress)
	removed, err = s.Remove(ctx, "s1", "a")
	require.NoError(t, err)
	assert.False(t, removed, "a second remove finds nothing")
}

// testDeadLetters is the dead letters across sessions grouped by app and
// ingress (Store.DeadLetters): the count, how many sessions, the first
// and the last since the bound, the last one's error and status; retries
// that were not given up on count nothing, and a dead letter before the
// bound is left out. Groups come by app, then ingress.
func testDeadLetters(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	other := Cursor("s3", "sms")
	other.App = "billing"
	for _, c := range []outbound.Cursor{Cursor("s1", "sms"), Cursor("s2", "sms"), Cursor("s1", "a2a"), other} {
		open(t, s, c)
	}
	dead := func(session, ingress string, pos int64, at time.Time, status int, msg string) {
		require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: session, Ingress: ingress, Pos: pos, At: at, Status: status, Error: msg, Dead: true}, time.Time{}))
	}
	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 1, At: T0, Status: 503, Error: "busy"}, T0.Add(time.Second)))
	dead("s1", "sms", 1, T0.Add(time.Minute), 400, "bad request")
	dead("s2", "sms", 1, T0.Add(2*time.Minute), 404, "no such hook")
	dead("s1", "sms", 2, T0.Add(3*time.Minute), 410, "gone")
	dead("s3", "sms", 1, T0.Add(-time.Hour), 400, "old")
	dead("s1", "a2a", 1, T0.Add(4*time.Minute), 0, "refused")

	got, err := s.DeadLetters(ctx, T0)
	require.NoError(t, err)
	assert.Equal(t, []outbound.DeadLetterGroup{
		{App: "support", Ingress: "a2a", Count: 1, Sessions: 1, FirstAt: T0.Add(4 * time.Minute), LastAt: T0.Add(4 * time.Minute), LastError: "refused"},
		{App: "support", Ingress: "sms", Count: 3, Sessions: 2, FirstAt: T0.Add(time.Minute), LastAt: T0.Add(3 * time.Minute), LastError: "gone", LastStatus: 410},
	}, got, "the retry counts nothing; the old one is before the bound")
	all, err := s.DeadLetters(ctx, time.Time{})
	require.NoError(t, err)
	require.Len(t, all, 3, "no bound: every dead letter")
	assert.Equal(t, outbound.DeadLetterGroup{App: "billing", Ingress: "sms", Count: 1, Sessions: 1, FirstAt: T0.Add(-time.Hour), LastAt: T0.Add(-time.Hour), LastError: "old", LastStatus: 400}, all[0])
	require.NoError(t, s.DeleteSession(ctx, "s1"))
	after, err := s.DeadLetters(ctx, T0)
	require.NoError(t, err)
	assert.Equal(t, []outbound.DeadLetterGroup{{App: "support", Ingress: "sms", Count: 1, Sessions: 1, FirstAt: T0.Add(2 * time.Minute), LastAt: T0.Add(2 * time.Minute), LastError: "no such hook", LastStatus: 404}}, after, "a deleted session's log goes with it")
}

// RunDown runs the scenario of a store that cannot be reached, on every
// store: open gives a fresh store and what takes it down (the memory
// store's Unavailable, a closed database, a closed pool). A store that is
// down answers every call unavailable and retryable, never internal: the
// caller may try again, and the edge answers 503, not 500.
func RunDown(t *testing.T, open func(t *testing.T) (s outbound.Store, down func())) {
	t.Run("DownIsUnavailable", func(t *testing.T) {
		s, down := open(t)
		ctx := context.Background()
		require.NoError(t, s.Open(ctx, Cursor("s1", "sms")))
		down()
		unavailable := func(op string, err error) {
			t.Helper()
			assert.True(t, domain.HasCode(err, "unavailable"), "%s: %v", op, err)
			assert.True(t, domain.IsRetryable(err), "%s is retryable: %v", op, err)
		}
		unavailable("Open", s.Open(ctx, Cursor("s2", "sms")))
		_, err := s.Cursors(ctx, outbound.CursorQuery{})
		unavailable("Cursors", err)
		_, err = s.Claim(ctx, "s1", "sms", "n1", T0, T0)
		unavailable("Claim", err)
		unavailable("Advance", s.Advance(ctx, "s1", "sms", 1, 1, T0))
		unavailable("Fail", s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 1, At: T0, Status: 503, Error: "busy"}, T0))
		unavailable("Close", s.Close(ctx, "s1", T0))
		unavailable("Finish", s.Finish(ctx, "s1", "sms", T0))
		_, err = s.Attempts(ctx, "s1", 0)
		unavailable("Attempts", err)
		_, err = s.Remove(ctx, "s1", "sms")
		unavailable("Remove", err)
		unavailable("DeleteSession", s.DeleteSession(ctx, "s1"))
		_, err = s.SessionsAfter(ctx, "", 10)
		unavailable("SessionsAfter", err)
		_, err = s.DeadLetters(ctx, T0)
		unavailable("DeadLetters", err)
	})
}

// An instant with a sub-microsecond part is read back to the microsecond,
// the finest time Postgres keeps, by every store. The part is below half a
// microsecond, so cutting and rounding agree.
func testInstantsReadBackToTheMicrosecond(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	fine := T0.Add(1234*time.Microsecond + 400*time.Nanosecond)
	cut := T0.Add(1234 * time.Microsecond)
	c := Cursor("s1", "sms")
	c.CreatedAt, c.UpdatedAt = fine, fine
	open(t, s, c)
	got := one(t, s, "s1", "sms")
	assert.Equal(t, cut, got.CreatedAt, "created_at")
	assert.Equal(t, cut, got.UpdatedAt, "updated_at")

	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 1, At: fine.Add(time.Second), Status: 503, Error: "busy"}, fine.Add(2*time.Second)))
	got = one(t, s, "s1", "sms")
	assert.Equal(t, cut.Add(time.Second), got.LastAttemptAt, "last_attempt_at")
	assert.Equal(t, cut.Add(2*time.Second), got.NextAt, "next_at")
}

// A time a read is bounded by is cut the way a stored time is: a value
// written at an instant X with a sub-microsecond part is found by a bound
// equal to X uncut, as the contract's inclusive or exclusive answer says.
func testBoundsAreCutLikeStoredTimes(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	x := T0.Add(time.Hour + 400*time.Nanosecond)
	open(t, s, Cursor("s1", "sms"))
	ok, err := s.Claim(ctx, "s1", "sms", "n1", x, T0)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = s.Claim(ctx, "s1", "sms", "n2", x.Add(time.Minute), x.Add(-time.Microsecond))
	require.NoError(t, err)
	assert.False(t, ok, "n1's lease to X holds a microsecond before it")
	ok, err = s.Claim(ctx, "s1", "sms", "n2", x.Add(time.Minute), x)
	require.NoError(t, err)
	assert.True(t, ok, "and is over at X")

	require.NoError(t, s.Fail(ctx, outbound.Attempt{Session: "s1", Ingress: "sms", Pos: 1, At: x, Status: 400, Error: "bad", Dead: true}, time.Time{}))
	groups, err := s.DeadLetters(ctx, x)
	require.NoError(t, err)
	assert.Len(t, groups, 1, "a dead letter at X is since X")
}

// SessionsAfter is the consistency checker's sweep: the distinct sessions
// that hold a cursor, in session order, a page past a cursor.
func testSessionsAfter(t *testing.T, s outbound.Store) {
	ctx := context.Background()
	for _, c := range []outbound.Cursor{Cursor("s2", "sms"), Cursor("s2", "mail"), Cursor("s1", "sms"), Cursor("s3", "sms")} {
		open(t, s, c)
	}
	page := func(after string, n int) []string {
		t.Helper()
		got, err := s.SessionsAfter(ctx, after, n)
		require.NoError(t, err)
		return got
	}
	assert.Equal(t, []string{"s1", "s2"}, page("", 2), "a session once, whatever its cursors")
	assert.Equal(t, []string{"s3"}, page("s2", 2))
	assert.Empty(t, page("s3", 2))
	assert.Equal(t, []string{"s1", "s2", "s3"}, page("", 10))
	require.NoError(t, s.DeleteSession(ctx, "s2"))
	assert.Equal(t, []string{"s1", "s3"}, page("", 10), "a deleted session's cursors are not swept")
}
