package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeAgentServer serves /v1/apps/care/sessions/{id} (entry_agent), posts messages,
// and a scripted SSE events stream that only starts emitting the given
// frames once a message has been posted — modeling a real node where the
// reply only streams after the client sends the task. It round-trips as
// many times as frames are scripted.
type fakeAgentServer struct {
	t      *testing.T
	entry  string
	posted chan string // text of each posted message, in order
	frames [][]string  // one slice of SSE lines per round, sent after that round's post
	round  int
	fired  chan struct{}
	key    string // the Idempotency-Key of the last post, set before posted is sent
}

func newFakeAgentServer(t *testing.T, entry string, frames ...[]string) *httptest.Server {
	srv, _ := newFakeAgent(t, entry, frames...)
	return srv
}

func newFakeAgent(t *testing.T, entry string, frames ...[]string) (*httptest.Server, *fakeAgentServer) {
	t.Helper()
	fs := &fakeAgentServer{t: t, entry: entry, posted: make(chan string, 8), frames: frames, fired: make(chan struct{}, 8)}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/apps/care/sessions/s1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fmt.Sprintf(`{"session":{"id":"s1","entry_agent":%q,"status":"running"},"agents":[]}`, fs.entry)))
	})
	mux.HandleFunc("/v1/apps/care/sessions/s1/agents/"+entry+"/messages", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Payload struct {
				Text string `json:"text"`
			} `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		fs.key = r.Header.Get("Idempotency-Key")
		fs.posted <- body.Payload.Text
		fs.fired <- struct{}{}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message_id":"m1","seq":1}`))
	})
	// the post's message: consumed at position 1, so a reply at a later
	// position answers it (the one rule, replyRule)
	mux.HandleFunc("/v1/apps/care/sessions/s1/messages/m1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message_id":"m1","seq":1,"agent_id":"` + entry + `","kind":"user_msg","consumed_pos":1}`))
	})
	mux.HandleFunc("/v1/apps/care/sessions/s1/agents/"+entry+"/events", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for {
			select {
			case <-fs.fired:
				if fs.round >= len(fs.frames) {
					return
				}
				for _, line := range fs.frames[fs.round] {
					_, _ = w.Write([]byte(line))
					if flusher != nil {
						flusher.Flush()
					}
				}
				fs.round++
			case <-r.Context().Done():
				// the client hung up (its reply landed), or the server closed
				return
			}
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, fs
}

func sse(event, data string) string {
	if event == "reply" {
		return "event: reply\nid: 9-0\ndata: " + data + "\n\n" // an outbox entry's id is its position
	}
	return "event: " + event + "\ndata: " + data + "\n\n"
}

// `arbor session chat --session --agent --text` posts the message and tails
// the agent's own event stream (the agent's events route) until
// the reply lands, printing streamed deltas as they arrive and the final
// line once, not twice.
func TestChatOneShotSendsAndTailsUntilReply(t *testing.T) {
	srv := newFakeAgentServer(t, "a1", []string{
		sse("delta", `{"text":"Hello"}`),
		sse("delta", `{"text":" there"}`),
		sse("reply", `{"text":"Hello there"}`),
	})
	cfg := &cliConfig{Server: srv.URL}

	var out bytes.Buffer
	c := newChatCmd(cfg)
	c.SetOut(&out)
	c.SetArgs([]string{"--session", "s1", "--app", "care", "--agent", "a1", "--text", "hi", "--timeout", "5s"})
	require.NoError(t, c.ExecuteContext(context.Background()))

	assert.Equal(t, "Hello there\n", out.String(), "deltas print inline; the reply closes the line without repeating it")
}

// Each message the chat posts goes under an Idempotency-Key of its own.
func TestChatSendsAnIdempotencyKeyWithEachMessage(t *testing.T) {
	srv, fs := newFakeAgent(t, "a1", []string{sse("reply", `{"text":"ok"}`)})
	c := newChatCmd(&cliConfig{Server: srv.URL})
	c.SetOut(&bytes.Buffer{})
	c.SetArgs([]string{"--session", "s1", "--app", "care", "--agent", "a1", "--text", "hi", "--timeout", "5s"})
	require.NoError(t, c.ExecuteContext(context.Background()))
	<-fs.posted
	assert.NotEmpty(t, fs.key)
}

// Found by the soak: a later epoch's deltas are not always a textual
// prefix of the reply that eventually closes the turn (a redirect, a
// retry), so dedup cannot match on the text. Once anything streamed for
// this reply, the reply only closes the line; it is never printed again,
// whatever its own text says.
func TestChatDoesNotRepeatTheReplyWhenDeltasDoNotPrefixIt(t *testing.T) {
	srv := newFakeAgentServer(t, "a1", []string{
		sse("delta", `{"text":"Checking the forecast"}`),
		sse("reply", `{"text":"It will rain tomorrow"}`),
	})
	cfg := &cliConfig{Server: srv.URL}

	var out bytes.Buffer
	c := newChatCmd(cfg)
	c.SetOut(&out)
	c.SetArgs([]string{"--session", "s1", "--app", "care", "--agent", "a1", "--text", "weather?", "--timeout", "5s"})
	require.NoError(t, c.ExecuteContext(context.Background()))

	assert.Equal(t, "Checking the forecast\n", out.String(), "the reply closes the streamed line; it is not reprinted")
	assert.NotContains(t, out.String(), "It will rain tomorrow")
}

// --agent defaults to the session's entry root (GET /v1/apps/care/sessions/{id}).
func TestChatDefaultsAgentToEntryRoot(t *testing.T) {
	srv := newFakeAgentServer(t, "front", []string{
		sse("reply", `{"text":"hi back"}`),
	})
	cfg := &cliConfig{Server: srv.URL}

	var out bytes.Buffer
	c := newChatCmd(cfg)
	c.SetOut(&out)
	c.SetArgs([]string{"--session", "s1", "--app", "care", "--text", "hi", "--timeout", "5s"})
	require.NoError(t, c.ExecuteContext(context.Background()))
	assert.Equal(t, "hi back\n", out.String())
}

// --json prints the events as NDJSON instead of rendered text.
func TestChatJSONPrintsNDJSON(t *testing.T) {
	srv := newFakeAgentServer(t, "a1", []string{
		sse("reply", `{"text":"hi back"}`),
	})
	cfg := &cliConfig{Server: srv.URL}

	var out bytes.Buffer
	c := newChatCmd(cfg)
	c.SetOut(&out)
	c.SetArgs([]string{"--session", "s1", "--app", "care", "--agent", "a1", "--text", "hi", "--json", "--timeout", "5s"})
	require.NoError(t, c.ExecuteContext(context.Background()))

	var rec map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &rec))
	assert.Equal(t, "reply", rec["event"])
	assert.Equal(t, map[string]any{"text": "hi back"}, rec["data"])
}

// Without --text, chat opens a REPL: read a line, send, tail until the
// reply, repeat, until EOF.
func TestChatREPLSendsEachLineAndStopsAtEOF(t *testing.T) {
	srv := newFakeAgentServer(t, "a1",
		[]string{sse("reply", `{"text":"one"}`)},
		[]string{sse("reply", `{"text":"two"}`)},
	)
	cfg := &cliConfig{Server: srv.URL}

	var out, stderr bytes.Buffer
	c := newChatCmd(cfg)
	c.SetOut(&out)
	c.SetErr(&stderr)
	c.SetIn(bufio.NewReader(bytes.NewBufferString("hello\nworld\n")))
	c.SetArgs([]string{"--session", "s1", "--app", "care", "--agent", "a1", "--timeout", "5s"})
	require.NoError(t, c.ExecuteContext(context.Background()))

	assert.Equal(t, "one\ntwo\n", out.String())
}

// --session is required.
func TestChatRequiresSessionFlag(t *testing.T) {
	cfg := &cliConfig{Server: "http://unused"}
	c := newChatCmd(cfg)
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&out)
	c.SetArgs([]string{"--text", "hi"})
	assert.Error(t, c.ExecuteContext(context.Background()))
}

// `--until closed` waits past the agent's replies for the session to close,
// and reads the session's status where the session read puts it
// ({"session": {"status"}}).
func TestChatUntilClosedWaitsForTheSessionToClose(t *testing.T) {
	var status atomic.Value
	status.Store("running")
	posted := make(chan struct{}, 1)
	// polled is sent to by each read of the session made after the reply
	// was printed: the chat is still waiting
	var replied atomic.Bool
	polled := make(chan struct{}, 64)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/apps/care/sessions/s1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"session":{"id":"s1","entry_agent":"a1","status":%q},"agents":[]}`, status.Load())
		if replied.Load() {
			select {
			case polled <- struct{}{}:
			default:
			}
		}
	})
	mux.HandleFunc("/v1/apps/care/sessions/s1/agents/a1/messages", func(w http.ResponseWriter, r *http.Request) {
		posted <- struct{}{}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message_id":"m1","seq":1}`))
	})
	mux.HandleFunc("/v1/apps/care/sessions/s1/agents/a1/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-posted:
			_, _ = w.Write([]byte(sse("reply", `{"text":"done"}`)))
			w.(http.Flusher).Flush()
		case <-r.Context().Done():
			return
		}
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	out := &lineSignal{n: 1, full: make(chan struct{})}
	c := newChatCmd(&cliConfig{Server: srv.URL})
	c.SetOut(out)
	c.SetArgs([]string{"--session", "s1", "--app", "care", "--agent", "a1", "--text", "hi", "--until", "closed", "--timeout", "30s"})
	done := make(chan error, 1)
	go func() { done <- c.ExecuteContext(context.Background()) }()

	select {
	case <-out.full:
	case err := <-done:
		t.Fatalf("the chat ended before the reply was printed: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the reply was not printed within the hang guard")
	}
	replied.Store(true)
	select {
	case <-polled:
	case err := <-done:
		t.Fatalf("the chat ended at the reply, the session still running: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the chat did not read the session's status within the hang guard")
	}
	status.Store("closed")
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the chat did not end within the hang guard of the session closing")
	}
	assert.Equal(t, "done\n", out.String())
}

// A reply of a turn that was already running when the message was sent is
// not its answer: the chat reads the message's consumed position and takes
// the first reply past it. Here the earlier turn's reply (position 4) lands
// first, the message is consumed at 6, and the answer is at 8; the chat
// prints both lines it saw but ends only at 8.
func TestChatIgnoresAReplyOfATurnRunningAtTheSend(t *testing.T) {
	var asked atomic.Int32
	consumed, sent := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/apps/care/sessions/s1/agents/a1/messages", func(w http.ResponseWriter, r *http.Request) {
		close(sent)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message_id":"m1","seq":3}`))
	})
	mux.HandleFunc("/v1/apps/care/sessions/s1/messages/m1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if asked.Add(1) < 3 {
			_, _ = w.Write([]byte(`{"message_id":"m1","seq":3,"agent_id":"a1","kind":"user_msg"}`)) // not consumed yet
			return
		}
		_, _ = w.Write([]byte(`{"message_id":"m1","seq":3,"agent_id":"a1","kind":"user_msg","consumed_pos":6}`))
		if once.CompareAndSwap(false, true) {
			close(consumed)
		}
	})
	mux.HandleFunc("/v1/apps/care/sessions/s1/agents/a1/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		fl.Flush()
		select {
		case <-sent: // the earlier turn ends after the post landed
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte("event: reply\nid: 4-0\ndata: {\"text\":\"the earlier turn\"}\n\n"))
		fl.Flush()
		select {
		case <-consumed:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte("event: reply\nid: 8-0\ndata: {\"text\":\"the answer\"}\n\n"))
		fl.Flush()
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	var out bytes.Buffer
	c := newChatCmd(&cliConfig{Server: srv.URL})
	c.SetOut(&out)
	c.SetArgs([]string{"--session", "s1", "--app", "care", "--agent", "a1", "--text", "hi", "--timeout", "30s"})
	require.NoError(t, c.ExecuteContext(context.Background()))
	assert.Contains(t, out.String(), "the answer", "ended at the reply past the consuming step")
	assert.GreaterOrEqual(t, asked.Load(), int32(3), "read the message until it was consumed")
}
