package arbortest

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/usecase"
)

// recorder is the harness's T whose Fatalf records the message and ends the
// goroutine, as a real one does, so a test can read what a failure says.
type recorder struct {
	testing.TB
	msg chan string
}

func (r *recorder) Fatalf(format string, args ...any) {
	r.msg <- fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func (r *recorder) Fatal(args ...any) { r.Fatalf("%s", fmt.Sprint(args...)) }

// dumpGuard bounds the wait for the harness's failure: a hang guard, never
// a pause.
const dumpGuard = 10 * time.Second

// failureOf is the message the harness failed rec with, failing the test
// when none came within the guard.
func failureOf(t *testing.T, rec *recorder) string {
	t.Helper()
	select {
	case msg := <-rec.msg:
		return msg
	case <-time.After(dumpGuard):
		t.Fatal("timed out waiting for the harness's wait to fail with its dump")
		return ""
	}
}

// A wait that runs out says why the node did nothing: the clock, each
// actor with its lease and pending messages, and the node's own events.
func TestATimedOutWaitDumpsTheNodeAndItsActors(t *testing.T) {
	n := New(t, WithResponder(func(model.Request) scripted.Reply { return scripted.Text("hello") }))
	app := n.PublishDir("../examples/seed/03-labels")
	n.PutSettingsFile("../examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	front := n.Say(ses.Session.ID, "front", "hi", cust)
	n.WaitQuiet(ses.Session.ID)

	// a message due in an hour: pending, and not due against the clock
	_, _, err := n.App.Stores.Coord.InsertMessage(n.Ctx, domain.Message{
		ID: "late", SessionID: ses.Session.ID, ToAgent: front, Kind: domain.KindWake, Payload: []byte(`{}`),
		DeliverAt: n.Clock.Now().Add(time.Hour), CreatedAt: n.Clock.Now(),
	}, n.Clock.Now())
	require.NoError(t, err)

	// an operator follows the ledger: the dump lists the follow
	followLedger(t, n, app, ses.Session.ID)

	// a condition that never holds: the deadline, not a pause, ends the wait
	n.timeout = 50 * time.Millisecond
	rec := &recorder{TB: t, msg: make(chan string, 1)}
	n.T = rec
	go n.WaitLedger(ses.Session.ID, func(usecase.ReadLedgerResult) bool { return false })
	msg := failureOf(t, rec)

	for _, want := range []string{
		"timed out waiting on the ledger of " + ses.Session.ID,
		"== clock: ",
		"== actors of " + ses.Session.ID,
		front,
		"pending seq=", "kind=wake", "(not due)",
		"status=", "turns=", "lease",
		"== node events of " + n.App.Cfg.NodeID + ": last ",
		"in the window, oldest first",
		"turn_final",
		"== residents of " + n.App.Cfg.NodeID,
		"lingering: ", "releasing: ",
		"== notices of " + n.App.Cfg.NodeID + ": last ",
	} {
		assert.Contains(t, msg, want)
	}
	// nothing waits to reach a stream; the root's stream holds its replies
	// up to the ledger's highest position for it, and the ledger follow is
	// listed with its cursor, never who follows
	assert.Contains(t, msg, "== backlog of "+n.App.Cfg.NodeID+": none\n")
	assert.Contains(t, msg, "== streams of "+ses.Session.ID+"\n")
	assert.Regexp(t, regexp.MustCompile(`(?m)^  `+regexp.QuoteMeta(front)+` first=\d+-0 last=\d+-0 length=\d+ position=\d+ delivered=\d+ backlog=0 ledger_highest=\d+ expires=\S+ \(in \S+\)$`), msg)
	assert.Regexp(t, regexp.MustCompile(`(?m)^  follower ledger cursor=\d+ reads=\d+ opened=\S+$`), msg)
	assert.NotContains(t, msg, "follower ledger actor=")
	// the resident's line names its phase in words, the notices' lines what
	// became of each
	assert.Regexp(t, regexp.MustCompile(`(?m)^  `+regexp.QuoteMeta(front)+` session=\S+ epoch=\d+ state=\w+ phase=(waiting_for_previous_host|in_turn|asking|idle_hold|held_by_policy|leaving|lost)\b`), msg)
	assert.Regexp(t, regexp.MustCompile(`(?m)^  \S+ notice +.*\boutcome=(resident|linger_started|linger_joined|deferred_full)\b`), msg)
	assert.Regexp(t, regexp.MustCompile(`(?m)^  \S+ notice +.*\bcount=\d+`), msg)
	assert.NotContains(t, msg, "== store wait of", "a memory store keeps no account of its queue")
	t.Log("\n" + msg)
}

// On a node booted WithSQLite, the dump also prints the store's queue: who
// holds its lock and for how long, the waiters, the methods that waited
// longest with their counts, waits and work, and the pool's waits for its
// one connection. The store measures by the wall clock (OpenSQLite), so
// only the lines' form is asserted, never a duration's value.
func TestATimedOutWaitOnSQLiteDumpsTheStoresQueue(t *testing.T) {
	n := New(t, WithSQLite(), WithResponder(func(model.Request) scripted.Reply { return scripted.Text("hello") }))
	app := n.PublishDir("../examples/seed/03-labels")
	n.PutSettingsFile("../examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	n.Say(ses.Session.ID, "front", "hi", cust)
	n.WaitQuiet(ses.Session.ID)

	n.timeout = 50 * time.Millisecond
	rec := &recorder{TB: t, msg: make(chan string, 1)}
	n.T = rec
	go n.WaitLedger(ses.Session.ID, func(usecase.ReadLedgerResult) bool { return false })
	msg := failureOf(t, rec)

	assert.Contains(t, msg, "== store wait of "+n.App.Cfg.NodeID+"\n")
	assert.Regexp(t, regexp.MustCompile(`(?m)^  holder: (none|\w+ for \S+)$`), msg)
	assert.Regexp(t, regexp.MustCompile(`(?m)^  waiters: \d+$`), msg)
	methods := regexp.MustCompile(`(?m)^  [A-Z]\w+ calls=\d+ wait=\S+ \(mutex \S+, connection \S+\) max_mutex=\S+ max_connection=\S+ work=\S+$`).FindAllString(msg, -1)
	assert.Len(t, methods, 5, "the five methods that waited longest")
	assert.Regexp(t, regexp.MustCompile(`(?m)^  pool: waits=\d+ wait=\S+$`), msg)
	t.Log("\n" + msg)
}

// A reply whose append to its stream failed waits in the backlog: the
// dump prints it with its age, the root's stream as behind its ledger, and
// the pump_failed event among the node's. A tail opened with a cursor on
// that empty stream is healed from the store (it is sent the reply the
// stream never got): the dump prints the tail_healed event and the tail
// among the session's followers, its cursor past the healed row. Both are
// there by construction once the healed frame has been read: the tail's
// reader records the heal (httpapi's tailHealed, which queues the event
// in the node's window) right after the read that healed, before it hands
// the page to the writer; the writer moves the follow's registry cursor
// (fl.sent) before it writes and flushes the page's frames; and the dump
// flushes the node's event queue (FlushEvents) before it reads the
// window.
func TestATimedOutWaitDumpsTheBacklogAndAStreamBehindItsLedger(t *testing.T) {
	n := New(t, WithResponder(func(model.Request) scripted.Reply { return scripted.Text("hello") }))
	app := n.PublishDir("../examples/seed/03-labels")
	n.PutSettingsFile("../examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	front := n.Roots(ses.Session.ID)["front"]
	eph, ok := n.App.Opened.Ephemeral.(*memory.EphemeralStore)
	require.True(t, ok)
	eph.FailWhen("AppendStream", func(k domain.Key) bool { return k == domain.OutboxStreamKey(ses.Session.ID, front) }, nil)
	n.Say(ses.Session.ID, "front", "hi", cust)
	n.WaitQuiet(ses.Session.ID)
	n.Clock.Advance(3 * time.Second)

	backlog, err := n.App.Stores.Coord.StreamBacklog(n.Ctx, domain.StreamQuery{Session: ses.Session.ID})
	require.NoError(t, err)
	require.Len(t, backlog, 1)
	reply := domain.StreamEntryID(backlog[0].Pos)
	cursor := domain.StreamEntryID(backlog[0].Pos - 1)
	frame := tailFrom(t, n, cust, app, ses.Session.ID, "front", cursor)
	assert.Contains(t, frame, "id: "+reply.String()+"\n", "the reply the stream never got, healed from the store")

	n.timeout = 50 * time.Millisecond
	rec := &recorder{TB: t, msg: make(chan string, 1)}
	n.T = rec
	go n.WaitLedger(ses.Session.ID, func(usecase.ReadLedgerResult) bool { return false })
	msg := failureOf(t, rec)

	assert.Regexp(t, regexp.MustCompile(`(?m)^== backlog of `+regexp.QuoteMeta(n.App.Cfg.NodeID)+`: rows=1 oldest=\S+ \(3s old\)$`), msg)
	assert.Regexp(t, regexp.MustCompile(`(?m)^  `+regexp.QuoteMeta(ses.Session.ID)+` rows=1 oldest=\S+ \(3s old\)$`), msg)
	assert.Regexp(t, regexp.MustCompile(`(?m)^  `+regexp.QuoteMeta(front)+` first=- last=- length=0 position=\d+ delivered=0 backlog=1 ledger_highest=\d+ behind$`), msg)
	assert.Regexp(t, regexp.MustCompile(`(?m)^  follower tail actor=`+regexp.QuoteMeta(front)+` cursor=`+regexp.QuoteMeta(reply.String())+` reads=\d+ opened=\S+$`), msg)
	assert.Regexp(t, regexp.MustCompile(`(?m)^  \S+ pump_failed .*\bcode=unavailable\b.*\bstage=append\b`), msg)
	assert.Regexp(t, regexp.MustCompile(`(?m)^  \S+ tail_healed agent\.id=`+regexp.QuoteMeta(front)+` cause=empty count=1 cursor=`+regexp.QuoteMeta(cursor.String())+` session\.id=`+regexp.QuoteMeta(ses.Session.ID)+`$`), msg)
	t.Log("\n" + msg)
}

// tailFrom opens as's tail of the root named root from cursor over HTTP
// and reads its first frame, so the tail is open (and registered) when the
// test goes on; the test's end closes it. The open and the read have a
// guard of their own (openFollow).
func tailFrom(t *testing.T, n *Node, as Caller, app, session, root string, cursor domain.StreamID) string {
	t.Helper()
	return openFollow(t, n, as, "/v1/apps/"+app+"/sessions/"+session+"/roots/"+root+"/events?cursor="+cursor.String(), "the tail's first frame", func(r *bufio.Reader) (string, error) {
		var frame strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return frame.String(), err
			}
			if line == "\n" && frame.Len() > 0 {
				return frame.String(), nil
			}
			if !strings.HasPrefix(line, ":") {
				frame.WriteString(line)
			}
		}
	})
}

// followLedger opens an operator's ledger follow of session over HTTP and
// reads its first line, so the follow is open (and registered) when the
// test goes on; the test's end closes it. The open and the read have a
// guard of their own (openFollow).
func followLedger(t *testing.T, n *Node, app, session string) {
	t.Helper()
	ops := n.Identity("ops", domain.AudienceEmployee)
	line := openFollow(t, n, ops, "/v1/apps/"+app+"/sessions/"+session+"/ledger?follow=true", "the ledger follow's first line", func(r *bufio.Reader) (string, error) {
		return r.ReadString('\n')
	})
	require.True(t, strings.HasPrefix(line, "event: "), line)
}

// openFollow opens a follow at path as as over HTTP and reads what read
// reads of it, the open and the read in a goroutine of their own under a
// guard like failureOf's (dumpGuard), so a follow that never sends fails
// the test saying what it waited for rather than blocking to the
// package's timeout. The test's end closes the follow.
func openFollow(t *testing.T, n *Node, as Caller, path, what string, read func(*bufio.Reader) (string, error)) string {
	t.Helper()
	type result struct {
		status int
		got    string
		err    error
	}
	// the follow lives until the test's end: cancelling its request closes
	// it, from here and never from the goroutine. The server is made first,
	// so its Close (a cleanup that waits for every handler) runs after the
	// cancel, cleanups running last first.
	srv := n.Server()
	ctx, cancel := context.WithCancel(n.Ctx)
	t.Cleanup(cancel)
	done := make(chan result, 1)
	go func() {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+path, nil)
		if err != nil {
			done <- result{err: err}
			return
		}
		req.Header.Set("Authorization", "Bearer "+as.Token)
		res, err := srv.Client().Do(req)
		if err != nil {
			done <- result{err: err}
			return
		}
		if res.StatusCode != http.StatusOK {
			done <- result{status: res.StatusCode}
			return
		}
		got, err := read(bufio.NewReader(res.Body))
		done <- result{status: res.StatusCode, got: got, err: err}
	}()
	select {
	case r := <-done:
		require.NoError(t, r.err)
		require.Equal(t, http.StatusOK, r.status)
		return r.got
	case <-time.After(dumpGuard):
		t.Fatalf("timed out waiting for %s", what)
		return ""
	}
}

// A dump taken while a store call holds the SQLite store still prints: the
// store's queue first (it reads no store) with the holder named, the
// sections whose reads go to other stores (the node's windows, on the
// memory ephemeral store), and "cannot read: deadline" for each section
// whose read waits behind the held lock, the dump going on past it. The
// lock is held as a module would hold it (docs/read-write.md W2): a
// transaction open on the store's one connection, and a kernel call that
// took the mutex and waits for the connection with no deadline (this test's
// own, or one of the node's that came first: its calls carry no deadline
// either).
func TestADumpWhileTheStoreIsHeldPrintsWhatItCan(t *testing.T) {
	n := New(t, WithSQLite(), WithResponder(func(model.Request) scripted.Reply { return scripted.Text("hello") }))
	app := n.PublishDir("../examples/seed/03-labels")
	n.PutSettingsFile("../examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	n.Say(ses.Session.ID, "front", "hi", cust)
	n.WaitQuiet(ses.Session.ID)

	store, ok := n.App.Stores.Coord.(*sqlite.Store)
	require.True(t, ok)
	tx, err := store.DB().BeginTx(n.Ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() }) // before the node stops: the held call and the abandoned reads finish
	go func() { _, _ = store.ListAgents(context.Background(), ses.Session.ID) }()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	guard := time.After(dumpGuard)
	// held: this test's call holds the lock, or waits behind a call that does
	for c := store.Contention(); c.Holder == nil || (c.Holder.Method != "ListAgents" && c.Waiters == 0); c = store.Contention() {
		select {
		case <-tick.C:
		case <-guard:
			t.Fatal("the call never took the store's lock")
		}
	}

	before := dumpDeadline
	dumpDeadline = 50 * time.Millisecond
	t.Cleanup(func() { dumpDeadline = before })
	// The gate is the transaction above, held until the dump has read. A node's call may hold the store's
	// mutex for now and let it go to the next waiter (this test's own call, which holds until the gate is
	// let go) as its context ends: a dump read in that hand-over sees waiters and no holder. The hand-over
	// ends by itself (a waiter takes the mutex), so the dump is taken again until it names a holder, bounded
	// by the guard, never by a measure of time.
	holderLine := regexp.MustCompile(`(?m)^  holder: \w+ for \S+$`)
	got := make(chan string, 1)
	var msg string
	for !holderLine.MatchString(msg) {
		go func() { got <- n.WaitDump(ses.Session.ID) }()
		select {
		case msg = <-got:
		case <-time.After(dumpGuard):
			t.Fatal("the dump hung behind the held store")
		}
	}

	store0 := strings.Index(msg, "== store wait of "+n.App.Cfg.NodeID)
	require.GreaterOrEqual(t, store0, 0, msg)
	assert.Less(t, store0, strings.Index(msg, "== actors of "), "the store's queue first")
	assert.Regexp(t, holderLine, msg)
	for _, section := range []string{"== actors of " + ses.Session.ID + "\n  cannot read: deadline\n",
		"== backlog of " + n.App.Cfg.NodeID + "\n  cannot read: deadline\n",
		"== streams of " + ses.Session.ID + "\n  cannot read: deadline\n"} {
		assert.Contains(t, msg, section)
	}
	// The sections on other stores are there, in order; what they hold is
	// not asserted under the short deadline: a healthy read is still real
	// work, and on a loaded runner it may take longer than 50 ms.
	assert.Contains(t, msg, "== residents of "+n.App.Cfg.NodeID)
	assert.Contains(t, msg, "== node events of "+n.App.Cfg.NodeID)
	assert.Contains(t, msg, "== notices of "+n.App.Cfg.NodeID)
	t.Log("\n" + msg)

	// With the store let go and the default deadline back, every section
	// reads in full.
	require.NoError(t, tx.Rollback())
	dumpDeadline = before
	go func() { got <- n.WaitDump(ses.Session.ID) }()
	select {
	case msg = <-got:
	case <-time.After(dumpGuard):
		t.Fatal("the dump hung after the store was let go")
	}
	assert.NotContains(t, msg, "cannot read: deadline")
	assert.Contains(t, msg, "== actors of "+ses.Session.ID)
	assert.Regexp(t, regexp.MustCompile(`== node events of `+regexp.QuoteMeta(n.App.Cfg.NodeID)+`: last \d+ of \d+ in the window`), msg)
	assert.Contains(t, msg, "== notices of "+n.App.Cfg.NodeID+": last ")
}

// The holder's time in the dump is the store's own measure of its hold,
// never a reading of another clock less the store's since.
func TestTheDumpPrintsTheHoldAsTheStoreMeasuredIt(t *testing.T) {
	var b strings.Builder
	dumpStoreWait(&b, domain.NodeReflection{ID: "n1", Seen: time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC), StoreWait: &domain.NodeStoreWait{
		Holder: &domain.NodeStoreHolder{Method: "SessionSnapshot", Since: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), HeldMS: 1500}, Waiters: 1,
	}})
	assert.Contains(t, b.String(), "  holder: SessionSnapshot for 1.5s\n")
}
