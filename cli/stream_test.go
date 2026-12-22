package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The CLI's stream reader treats every end of a stream as a cut, as
// @arbor/client's follow does (client/src/follow.ts): the node never ends a
// tail, an outbox follow or a ledger follow on purpose, so a clean end is an
// edge or a restart in between. It opens the stream again from the last
// position it was given, backing off, and gives up only after its attempts
// in a row delivered nothing.

// streamScript is a node whose stream answers each request in turn with a
// scripted body, then holds the last open until the test ends.
type streamScript struct {
	t       *testing.T
	mu      sync.Mutex
	queries []url.Values
	serve   []func(w http.ResponseWriter, r *http.Request)
	hold    chan struct{}
	// hit is sent to on every request, for a test waiting on one
	hit chan struct{}
}

func (s *streamScript) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	n := len(s.queries)
	s.queries = append(s.queries, r.URL.Query())
	s.mu.Unlock()
	select {
	case s.hit <- struct{}{}:
	default:
	}
	if n < len(s.serve) {
		s.serve[n](w, r)
		return
	}
	sseHead(w)
	select {
	case <-s.hold:
	case <-r.Context().Done():
	}
}

func (s *streamScript) asked() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]url.Values(nil), s.queries...)
}

func sseHead(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	w.(http.Flusher).Flush()
}

// frames answers a request with the frames given and ends the response
// cleanly.
func frames(body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		sseHead(w)
		_, _ = w.Write([]byte(body))
	}
}

// refuse answers a request with an error envelope.
func refuse(status int, code string, retryable bool) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"code":%q,"reason":"refused","details":[],"retryable":%t}`, code, retryable)
	}
}

type streamRun struct {
	script *streamScript
	cl     *client
	mu     sync.Mutex
	slept  []time.Duration
	got    chan string
	done   chan error
	cancel context.CancelFunc
}

// follow starts a stream of path against a node serving the script, with
// the backoff's waits recorded and never slept.
func followScript(t *testing.T, path string, serve ...func(http.ResponseWriter, *http.Request)) *streamRun {
	t.Helper()
	script := &streamScript{t: t, serve: serve, hold: make(chan struct{}), hit: make(chan struct{}, 64)}
	srv := httptest.NewServer(script)
	run := &streamRun{script: script, got: make(chan string, 64), done: make(chan error, 1)}
	run.cl = &client{server: srv.URL, http: srv.Client()}
	run.cl.sleep = func(ctx context.Context, d time.Duration) {
		run.mu.Lock()
		run.slept = append(run.slept, d)
		run.mu.Unlock()
	}
	ctx, cancel := context.WithCancel(context.Background())
	run.cancel = cancel
	t.Cleanup(func() {
		cancel()
		close(script.hold)
		srv.Close()
	})
	go func() {
		run.done <- run.cl.stream(ctx, path, func(event, id, data string) { run.got <- event + " " + id + " " + data })
	}()
	return run
}

func (r *streamRun) next(t *testing.T) string {
	t.Helper()
	select {
	case f := <-r.got:
		return f
	case err := <-r.done:
		// The stream hands its frames over before it returns, so a frame
		// and the return can both be ready: the frame comes first, and the
		// error is kept for end.
		select {
		case f := <-r.got:
			r.done <- err
			return f
		default:
		}
		t.Fatalf("the stream returned before the frame: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("no frame within the hang guard")
	}
	return ""
}

func (r *streamRun) end(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the stream did not return within the hang guard")
	}
	return nil
}

func (r *streamRun) waits() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.slept...)
}

// waitAsked waits until the node was asked n times.
func (r *streamRun) waitAsked(t *testing.T, n int) []url.Values {
	t.Helper()
	guard := time.After(10 * time.Second)
	for {
		if q := r.script.asked(); len(q) >= n {
			return q
		}
		select {
		case <-r.script.hit:
		case err := <-r.done:
			t.Fatalf("the stream returned before request %d: %v", n, err)
		case <-guard:
			t.Fatalf("the node was not asked %d times within the hang guard", n)
		}
	}
}

// A tail cut cleanly is opened again from the last id it delivered, and
// every frame is delivered once.
func TestATailCutCleanlyIsReopenedFromItsCursor(t *testing.T) {
	run := followScript(t, "/v1/apps/care/sessions/s1/roots/main/events",
		frames("event: delta\nid: 7-0\ndata: {\"n\":1}\n\nevent: reply\nid: 8-0\ndata: {\"n\":2}\n\n"),
		frames("event: delta\nid: 9-0\ndata: {\"n\":3}\n\n"),
	)
	assert.Equal(t, `delta 7-0 {"n":1}`, run.next(t))
	assert.Equal(t, `reply 8-0 {"n":2}`, run.next(t))
	assert.Equal(t, `delta 9-0 {"n":3}`, run.next(t))
	asked := run.waitAsked(t, 3)
	assert.Empty(t, asked[0].Get("cursor"), "the first request names no cursor")
	assert.Equal(t, "8-0", asked[1].Get("cursor"), "the second resumes past the last frame")
	assert.Equal(t, "9-0", asked[2].Get("cursor"))
	run.cancel()
	require.NoError(t, run.end(t), "a caller that stops the stream has no error")
}

// A caller's own cursor is kept until a frame moves it, and an agent's
// events are a tail like a root's.
func TestATailKeepsTheCallersCursorUntilAFrameMovesIt(t *testing.T) {
	run := followScript(t, "/v1/apps/care/sessions/s1/agents/a1/events?cursor=3-0",
		frames(": ping\n\n"),
		frames("event: delta\nid: 4-0\ndata: {}\n\n"),
	)
	assert.Equal(t, `delta 4-0 {}`, run.next(t))
	asked := run.waitAsked(t, 3)
	assert.Equal(t, "3-0", asked[0].Get("cursor"))
	assert.Equal(t, "3-0", asked[1].Get("cursor"), "nothing moved it")
	assert.Equal(t, "4-0", asked[2].Get("cursor"))
}

// An outbox follow resumes by after, the position of its last entry; a
// delta, which has no id, moves nothing, and the follow's own parameters
// are kept.
func TestAnOutboxFollowResumesAfterItsLastEntry(t *testing.T) {
	run := followScript(t, "/v1/apps/care/sessions/s1/outbox?follow=true&after=0",
		frames("event: entry\nid: 12\ndata: {\"pos\":12}\n\nevent: delta\ndata: {\"text\":\"h\"}\n\n"),
		frames("event: entry\nid: 13\ndata: {\"pos\":13}\n\n"),
	)
	assert.Equal(t, `entry 12 {"pos":12}`, run.next(t))
	assert.Equal(t, `delta  {"text":"h"}`, run.next(t))
	assert.Equal(t, `entry 13 {"pos":13}`, run.next(t))
	asked := run.waitAsked(t, 3)
	assert.Equal(t, "0", asked[0].Get("after"))
	assert.Equal(t, "12", asked[1].Get("after"))
	assert.Equal(t, "13", asked[2].Get("after"))
	for _, q := range asked {
		assert.Equal(t, "true", q.Get("follow"))
	}
}

// A ledger follow resumes by its one cursor: after, the position of the
// last ledger row it was sent. It sends rows alone, a step the `step` field
// of its row (docs/read-write.md W8), so nothing is delivered twice, and it sends no
// after_step, which the node refuses.
func TestALedgerFollowResumesAfterItsLastRow(t *testing.T) {
	run := followScript(t, "/v1/apps/care/sessions/s1/ledger?follow=true&poll=250ms",
		frames("event: session\ndata: {\"status\":\"running\"}\n\n"+
			"event: ledger\nid: 5\ndata: {\"pos\":5}\n\n"),
	)
	for i := 0; i < 2; i++ {
		run.next(t)
	}
	asked := run.waitAsked(t, 2)
	assert.Empty(t, asked[0].Get("after"))
	assert.False(t, asked[0].Has("after_step"))
	assert.Equal(t, "5", asked[1].Get("after"))
	assert.False(t, asked[1].Has("after_step"), "the ledger read has one cursor")
	assert.Equal(t, "250ms", asked[1].Get("poll"))
}

// A stream that keeps ending having delivered nothing is backed off, 250 ms
// doubling to 8 s, and after eight such ends in a row the reader gives up
// with a retryable failure.
func TestAStreamThatDeliversNothingIsBackedOffAndGivenUp(t *testing.T) {
	empty := frames("")
	serve := []func(http.ResponseWriter, *http.Request){frames("event: delta\nid: 1-0\ndata: {}\n\n")}
	for i := 0; i < 20; i++ {
		serve = append(serve, empty)
	}
	run := followScript(t, "/v1/apps/care/sessions/s1/roots/main/events", serve...)
	run.next(t)
	err := run.end(t)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	assert.Equal(t, []time.Duration{ms(250), ms(500), ms(1000), ms(2000), ms(4000), ms(8000), ms(8000), ms(8000)}, run.waits())
	assert.Len(t, run.script.asked(), 9, "the open that delivered, then eight in a row that did not")
}

// The node's keep-alive counts as delivery: a stream that is cut again and
// again but was live each time is never given up.
func TestAKeepAliveCountsAsDelivery(t *testing.T) {
	var serve []func(http.ResponseWriter, *http.Request)
	for i := 0; i < 20; i++ {
		serve = append(serve, frames(": ping\n\n"))
	}
	serve = append(serve, frames("event: delta\nid: 2-0\ndata: {}\n\n"))
	run := followScript(t, "/v1/apps/care/sessions/s1/roots/main/events", serve...)
	assert.Equal(t, `delta 2-0 {}`, run.next(t))
	for _, d := range run.waits() {
		assert.Equal(t, 250*time.Millisecond, d, "each cut followed a live stream: the backoff never grows")
	}
}

// A refusal on the way back in (the session is gone, the caller may not
// read it) is not retried.
func TestARefusalOnReconnectEndsTheStream(t *testing.T) {
	run := followScript(t, "/v1/apps/care/sessions/s1/roots/main/events",
		frames("event: delta\nid: 1-0\ndata: {}\n\n"),
		refuse(http.StatusNotFound, "not_found.session", false),
	)
	run.next(t)
	err := run.end(t)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	assert.Len(t, run.script.asked(), 2)
}

// A retryable failure on the way back in (the node restarting behind its
// edge) is tried again.
func TestAnUnavailableNodeOnReconnectIsTriedAgain(t *testing.T) {
	run := followScript(t, "/v1/apps/care/sessions/s1/roots/main/events",
		frames("event: delta\nid: 1-0\ndata: {}\n\n"),
		refuse(http.StatusServiceUnavailable, "unavailable.store", true),
		frames("event: delta\nid: 2-0\ndata: {}\n\n"),
	)
	run.next(t)
	assert.Equal(t, `delta 2-0 {}`, run.next(t))
	assert.Equal(t, "1-0", run.script.asked()[2].Get("cursor"))
}

// The first open's failure is the command's answer at once: a stream is
// reopened only once it has been open.
func TestTheFirstOpensFailureIsNotRetried(t *testing.T) {
	run := followScript(t, "/v1/apps/care/sessions/s1/roots/main/events",
		refuse(http.StatusServiceUnavailable, "unavailable.store", true),
	)
	err := run.end(t)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable.store"), "%v", err)
	assert.Len(t, run.script.asked(), 1)
	assert.Empty(t, run.waits())
}

// opened is told of every open: the first and each one after a cut.
func TestOpenedIsToldOfEveryOpen(t *testing.T) {
	script := &streamScript{t: t, hold: make(chan struct{}), hit: make(chan struct{}, 64), serve: []func(http.ResponseWriter, *http.Request){frames(": ping\n\n")}}
	srv := httptest.NewServer(script)
	cl := &client{server: srv.URL, http: srv.Client(), sleep: func(context.Context, time.Duration) {}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); close(script.hold); srv.Close() })
	opens := make(chan struct{}, 8)
	done := make(chan error, 1)
	go func() {
		done <- cl.streamOpened(ctx, "/v1/apps/care/sessions/s1/roots/main/events", func() { opens <- struct{}{} }, func(string, string, string) {})
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-opens:
		case <-time.After(10 * time.Second):
			t.Fatal("the stream was not opened twice within the hang guard")
		}
	}
	cancel()
	require.NoError(t, <-done)
}
