package cli

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// untilNode is a node for `session follow --until reply`: the session read,
// the outbox stream (frames written in order, each after the signal named
// before it), the post's message (consumed at the position its reads
// answer), and the root's row. Anything else is the test's failure: the
// ledger is never read.
type untilNode struct {
	t        *testing.T
	messages map[string]func(reads int32) string // message id -> its body, by how many reads there were
	reads    map[string]*atomic.Int32
	root     string // the root's row body; "" is an open root
	ledger   atomic.Int32
	stream   func(w http.ResponseWriter, r *http.Request)
}

func (n *untilNode) serve() *httptest.Server {
	n.reads = map[string]*atomic.Int32{}
	for id := range n.messages {
		n.reads[id] = &atomic.Int32{}
	}
	mux := http.NewServeMux()
	jsonBody := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
	mux.HandleFunc("/v1/apps/care/sessions/s1", func(w http.ResponseWriter, r *http.Request) {
		jsonBody(w, `{"session":{"id":"s1","status":"open","entry_agent":"a1","roots":{"front":"a1"}}}`)
	})
	mux.HandleFunc("/v1/apps/care/sessions/s1/ledger", func(w http.ResponseWriter, r *http.Request) {
		n.ledger.Add(1)
		w.WriteHeader(http.StatusForbidden)
		jsonBody(w, `{"code":"auth.forbidden","reason":"no ledger.read","retryable":false}`)
	})
	mux.HandleFunc("/v1/apps/care/sessions/s1/roots/front", func(w http.ResponseWriter, r *http.Request) {
		if n.root == "" {
			jsonBody(w, `{"name":"front","instance":"singleton","agent":{"id":"a1","status":"running"}}`)
			return
		}
		jsonBody(w, n.root)
	})
	mux.HandleFunc("/v1/apps/care/sessions/s1/messages/", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Path[len("/v1/apps/care/sessions/s1/messages/"):]
		body, ok := n.messages[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			jsonBody(w, `{"code":"not_found.message","reason":"no such message","retryable":false}`)
			return
		}
		assert.Equal(n.t, "a1", r.URL.Query().Get("agent"), "the message is asked for as one sent to the entry root")
		got := body(n.reads[id].Add(1))
		if got == "forbidden" {
			w.WriteHeader(http.StatusForbidden)
			jsonBody(w, `{"code":"auth.forbidden","reason":"only the sender","retryable":false}`)
			return
		}
		jsonBody(w, got)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		n.stream(w, r)
	})
	return httptest.NewServer(mux)
}

func msgAt(id string, consumed string) string {
	if consumed == "" {
		return `{"message_id":"` + id + `","seq":3,"agent_id":"a1","kind":"user_msg"}`
	}
	return `{"message_id":"` + id + `","seq":3,"agent_id":"a1","kind":"user_msg","consumed_pos":` + consumed + `}`
}

func posted(pos int, id string) string {
	return "event: entry\nid: " + itoa(pos) + "\ndata: {\"pos\":" + itoa(pos) + ",\"entry\":\"posted\",\"agent\":\"a1\",\"kind\":\"user_msg\",\"message_id\":\"" + id + "\",\"payload\":{\"text\":\"hi\"},\"at\":\"2026-10-04T09:00:00Z\"}\n\n"
}

func reply(pos int, text string) string {
	return "event: entry\nid: " + itoa(pos) + "\ndata: {\"pos\":" + itoa(pos) + ",\"entry\":\"emitted\",\"agent\":\"a1\",\"kind\":\"reply\",\"payload\":{\"text\":\"" + text + "\"},\"at\":\"2026-10-04T09:00:01Z\"}\n\n"
}

func itoa(n int) string { return strconv.Itoa(n) }

// gate is a signal a stream waits on.
type gate struct {
	once sync.Once
	c    chan struct{}
}

func newGate() *gate  { return &gate{c: make(chan struct{})} }
func (g *gate) open() { g.once.Do(func() { close(g.c) }) }

func write(w http.ResponseWriter, frames ...string) {
	for _, f := range frames {
		_, _ = w.Write([]byte(f))
	}
	w.(http.Flusher).Flush()
}

func followUntil(t *testing.T, srv *httptest.Server) (string, error, time.Duration) {
	t.Helper()
	start := time.Now()
	out, _, err := runSession(t, &cliConfig{Server: srv.URL}, "follow", "--session", "s1", "--app", "care", "--until", "reply", "--for", "30s")
	return out, err, time.Since(start)
}

// `arbor session follow --until reply` ends at the entry root's first final
// reply past the position at which a turn consumed the last post (the
// message read's consumed_pos), not when --for runs out; a stream that
// stays open is let go then.
func TestSessionFollowUntilReply(t *testing.T) {
	n := &untilNode{t: t, messages: map[string]func(int32) string{
		"m1": func(reads int32) string {
			if reads <= 2 {
				return msgAt("m1", "")
			}
			return msgAt("m1", "5")
		},
	}}
	n.stream = func(w http.ResponseWriter, r *http.Request) {
		write(w, posted(3, "m1"), reply(6, "hello"))
		<-r.Context().Done() // the stream stays open
	}
	srv := n.serve()
	defer srv.Close()

	out, err, took := followUntil(t, srv)
	require.NoError(t, err)
	assert.Less(t, took, 15*time.Second, "ended by the reply, not --for")
	assert.Contains(t, out, "[-> front] user_msg: hi")
	assert.Contains(t, out, "[front] reply: hello")
	assert.GreaterOrEqual(t, n.reads["m1"].Load(), int32(3), "read the message until a turn had consumed it")
	assert.Zero(t, n.ledger.Load(), "the rule needs no ledger: a participant waits the same way")

	cfg := &cliConfig{Server: srv.URL}
	_, _, err = runSession(t, cfg, "follow", "--session", "s1", "--app", "care", "--until", "rest")
	assert.True(t, domain.HasCode(err, "req.invalid"), "--until takes reply: %v", err)
	_, _, err = runSession(t, cfg, "follow", "--session", "s1", "--app", "care", "--until", "reply", "--root", "front")
	assert.True(t, domain.HasCode(err, "req.invalid"), "--until reply follows the outbox: %v", err)
}

// A turn that was running when the post landed (the one a participant's
// joining woke) ends after the post, and its reply lands first: it is not
// the answer. The post is consumed at position 6, by a later turn, whose
// reply is at 8; the follow waits for that one. The second reply is held
// back until the follow has read the consumed position, so ending at the
// first would be the follow's own doing (PR 601's case, for a caller who
// may not read the ledger too).
func TestSessionFollowUntilReplyIgnoresATurnRunningAtThePost(t *testing.T) {
	known := newGate()
	n := &untilNode{t: t, messages: map[string]func(int32) string{
		"m1": func(reads int32) string {
			if reads < 3 {
				return msgAt("m1", "")
			}
			known.open()
			return msgAt("m1", "6")
		},
	}}
	n.stream = func(w http.ResponseWriter, r *http.Request) {
		write(w, posted(3, "m1"), reply(4, "the earlier turn"))
		select {
		case <-known.c:
		case <-r.Context().Done():
			return
		}
		write(w, reply(8, "the answer"))
		<-r.Context().Done()
	}
	srv := n.serve()
	defer srv.Close()

	out, err, _ := followUntil(t, srv)
	require.NoError(t, err)
	assert.Contains(t, out, "the earlier turn")
	assert.Contains(t, out, "[front] reply: the answer", "the follow went on to the reply past the consuming step")
}

// A reply that lands before the post's consumed position is known (here the
// answer is on the stream before the first read of the message) is kept, and
// ends the wait once the position shows.
func TestSessionFollowUntilReplyKeepsAReplyThatCameFirst(t *testing.T) {
	n := &untilNode{t: t, messages: map[string]func(int32) string{
		"m1": func(reads int32) string { return msgAt("m1", "5") },
	}}
	n.stream = func(w http.ResponseWriter, r *http.Request) {
		write(w, posted(3, "m1"), reply(4, "the earlier turn"), reply(7, "the answer"))
		<-r.Context().Done()
	}
	srv := n.serve()
	defer srv.Close()
	_, err, took := followUntil(t, srv)
	require.NoError(t, err)
	assert.Less(t, took, 15*time.Second)
}

// A timer a turn consumed after the post landed, and before the post's own
// step, does not answer it: the timer's turn replies at 6, the post is
// consumed at 8, and its answer is at 10.
func TestSessionFollowUntilReplyIgnoresATurnOfATimerBeforeThePostIsConsumed(t *testing.T) {
	known := newGate()
	n := &untilNode{t: t, messages: map[string]func(int32) string{
		"m1": func(reads int32) string {
			if reads < 3 {
				return msgAt("m1", "")
			}
			known.open()
			return msgAt("m1", "8")
		},
	}}
	n.stream = func(w http.ResponseWriter, r *http.Request) {
		write(w, posted(3, "m1"), reply(6, "the timer's turn"))
		select {
		case <-known.c:
		case <-r.Context().Done():
			return
		}
		write(w, reply(10, "the answer"))
		<-r.Context().Done()
	}
	srv := n.serve()
	defer srv.Close()
	out, err, _ := followUntil(t, srv)
	require.NoError(t, err)
	assert.Contains(t, out, "[front] reply: the answer")
}

// A closed root ends the wait: no turn consumed the post, none will.
func TestSessionFollowUntilReplyEndsWhenTheRootCloses(t *testing.T) {
	n := &untilNode{t: t, messages: map[string]func(int32) string{
		"m1": func(reads int32) string { return msgAt("m1", "") },
	}, root: `{"name":"front","instance":"singleton","agent":{"id":"a1","status":"closed"}}`}
	n.stream = func(w http.ResponseWriter, r *http.Request) {
		write(w, posted(3, "m1"))
		<-r.Context().Done()
	}
	srv := n.serve()
	defer srv.Close()
	_, err, took := followUntil(t, srv)
	require.NoError(t, err)
	assert.Less(t, took, 15*time.Second, "ended by the closed root, not --for")
}

// A post another participant made is not the caller's to wait for (the node
// refuses it the message): the follow waits for the caller's own, here the
// second post.
func TestSessionFollowUntilReplyWaitsForItsOwnPost(t *testing.T) {
	n := &untilNode{t: t, messages: map[string]func(int32) string{
		"theirs": func(int32) string { return "forbidden" },
		"mine":   func(int32) string { return msgAt("mine", "6") },
	}}
	n.stream = func(w http.ResponseWriter, r *http.Request) {
		write(w, posted(3, "mine"), reply(4, "stale"), posted(5, "theirs"), reply(8, "the answer"))
		<-r.Context().Done()
	}
	srv := n.serve()
	defer srv.Close()
	out, err, took := followUntil(t, srv)
	require.NoError(t, err)
	assert.Less(t, took, 15*time.Second)
	assert.Contains(t, out, "the answer")
}
