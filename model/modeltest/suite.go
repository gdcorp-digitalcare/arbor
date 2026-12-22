// Package modeltest is the conformance suite every model.Provider passes
// before it is wired: the same scenarios, described in provider-neutral
// terms, run against a fake server that speaks the provider's own wire
// format. A behavior difference between providers is a bug in one of them.
package modeltest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// Factory builds the provider under test against an endpoint.
type Factory func(ep model.Endpoint) (model.Provider, error)

// Wire speaks one provider's API for the fake server.
type Wire interface {
	// Decode reads what the provider sent into the neutral view.
	Decode(t *testing.T, r *http.Request, body []byte) Seen
	// Render writes reply the way the API would, streamed or not.
	Render(w http.ResponseWriter, reply Reply, stream bool)
	// Authorized reports whether the request carries key the way the API
	// expects it.
	Authorized(h http.Header, key string) bool
	// ErrorBody is the body the API sends for a kind of failure:
	// "context_length", "content_filter", or "" for a generic error.
	ErrorBody(kind string) string
	// Expressible is the part of a usage the API can report (an API
	// without cache writes reports none).
	Expressible(u domain.Usage) domain.Usage
}

// Accepter is a Wire that knows what its API refuses: the hosted API's own
// rules, and for an API local servers speak, what a strict chat template
// refuses (tasks 28a, 30b). A Wire that implements it runs RequestShapes.
type Accepter interface {
	// Accepts returns why the API would refuse the request seen, or nil.
	Accepts(seen Seen) error
}

// Reply is what the fake server answers, in neutral terms.
type Reply struct {
	Status     int               // 0 means 200
	Header     map[string]string // extra response headers
	ErrorKind  string            // with a non-2xx Status: the Wire's ErrorBody kind
	ID, Model  string
	Reasoning  []string // chunks
	Text       []string // chunks
	Calls      []Call
	Usage      domain.Usage
	Finish     string // stop | tool_calls | length | content_filter; "" is stop, or tool_calls when Calls is set
	Drop       bool   // close the connection without answering
	Hang       bool   // hold the request until the caller gives up
	Unreadable bool   // answer 200 with a body that is not the API's
}

// Call is a function call in a Reply; Args are the fragments of its JSON
// arguments in the order a stream would deliver them.
type Call struct {
	ID, Name string
	Args     []string
}

// Seen is what the provider sent, in neutral terms.
type Seen struct {
	Header       http.Header
	Model        string
	Instructions string
	Stream       bool
	Turns        []Turn
	Tools        []string
	MaxTokens    int
	Temperature  *float64
	Body         map[string]json.RawMessage
}

// Turn is one message of the conversation as the API received it.
type Turn struct {
	Role   string // user | assistant | tool
	Text   string
	Calls  []SeenCall // assistant
	CallID string     // tool
	Output string     // tool
}

// SeenCall is a function call the provider sent back as history.
type SeenCall struct{ ID, Name, Arguments string }

// server is a fake API: it answers the scripted replies in order and
// records what it saw.
type server struct {
	t       *testing.T
	wire    Wire
	srv     *httptest.Server
	mu      sync.Mutex
	replies []Reply
	seen    []Seen
	arrived chan struct{}
}

func newServer(t *testing.T, w Wire, replies ...Reply) *server {
	t.Helper()
	s := &server{t: t, wire: w, replies: replies, arrived: make(chan struct{}, 16)}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *server) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	seen := s.wire.Decode(s.t, r, body)
	seen.Header = r.Header.Clone()
	s.mu.Lock()
	s.seen = append(s.seen, seen)
	var reply Reply
	if len(s.replies) > 0 {
		reply, s.replies = s.replies[0], s.replies[1:]
	}
	s.mu.Unlock()
	s.arrived <- struct{}{}

	switch {
	case reply.Drop:
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				conn.Close()
			}
		}
		return
	case reply.Hang:
		<-r.Context().Done()
		return
	case reply.Unreadable:
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"this is": not the api`)
		return
	}
	for k, v := range reply.Header {
		w.Header().Set(k, v)
	}
	if reply.Status != 0 && reply.Status != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(reply.Status)
		io.WriteString(w, s.wire.ErrorBody(reply.ErrorKind))
		return
	}
	s.wire.Render(w, reply, seen.Stream)
}

func (s *server) requests() []Seen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Seen(nil), s.seen...)
}

func (s *server) only() Seen {
	s.t.Helper()
	reqs := s.requests()
	require.Len(s.t, reqs, 1, "requests sent")
	return reqs[0]
}

const waitFor = 10 * time.Second // a guard on channel receives; never used to pass time

// Run executes the suite.
func Run(t *testing.T, f Factory, w Wire) {
	t.Helper()
	provider := func(t *testing.T, s *server, mod ...func(*model.Endpoint)) model.Provider {
		t.Helper()
		ep := model.Endpoint{BaseURL: s.srv.URL, HTTPClient: s.srv.Client()}
		for _, m := range mod {
			m(&ep)
		}
		p, err := f(ep)
		require.NoError(t, err)
		return p
	}
	user := func(text string) model.Request {
		return model.Request{Model: "test-model", Items: []domain.Item{domain.UserText(text)}}
	}
	lookup := model.Tool{Name: "lookup", Description: "Look something up.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}`)}

	t.Run("Identity", func(t *testing.T) {
		p := provider(t, newServer(t, w))
		assert.NotEmpty(t, p.Name())
		caps := p.Capabilities()
		assert.True(t, caps.Tools, "every provider calls functions")
		assert.True(t, caps.Streaming, "every provider streams")
	})

	t.Run("Text", func(t *testing.T) {
		s := newServer(t, w, Reply{ID: "resp-1", Model: "served-model", Text: []string{"Hello there"}, Usage: domain.Usage{Input: 11, Output: 3}})
		deltas, resp, err := model.Collect(provider(t, s).Generate(context.Background(), user("hi")))
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Empty(t, deltas, "a blocking call has no deltas")
		assert.Equal(t, "Hello there", resp.Text())
		assert.Equal(t, model.FinishStop, resp.Finish)
		assert.Equal(t, "resp-1", resp.ID)
		assert.Equal(t, "served-model", resp.Model, "the model that answered, as the provider reports it")
		assert.Equal(t, domain.Usage{Input: 11, Output: 3}, resp.Usage)
		require.Len(t, resp.Output, 1)
		msg := resp.Output[0]
		assert.Equal(t, domain.RoleAssistant, msg.Role)
		assert.Equal(t, domain.StatusCompleted, msg.Status)
		assert.NoError(t, msg.Check())

		seen := s.only()
		assert.Equal(t, "test-model", seen.Model)
		assert.False(t, seen.Stream)
		assert.Equal(t, []Turn{{Role: "user", Text: "hi"}}, seen.Turns)
	})

	t.Run("TextStreamed", func(t *testing.T) {
		s := newServer(t, w, Reply{ID: "resp-2", Model: "served-model", Text: []string{"Hel", "lo ", "there"}, Usage: domain.Usage{Input: 11, Output: 3}})
		req := user("hi")
		req.Stream = true
		var types []model.EventType
		var text strings.Builder
		var resp *model.Response
		for ev, err := range provider(t, s).Generate(context.Background(), req) {
			require.NoError(t, err)
			types = append(types, ev.Type)
			if ev.Type == model.EventTextDelta {
				text.WriteString(ev.Delta)
			}
			if ev.Type == model.EventDone {
				resp = ev.Response
			}
		}
		require.NotNil(t, resp)
		assert.Equal(t, "Hello there", text.String(), "the deltas are the text")
		assert.Equal(t, "Hello there", resp.Text(), "the response carries the whole text")
		assert.Equal(t, domain.Usage{Input: 11, Output: 3}, resp.Usage)
		assert.Equal(t, model.EventDone, types[len(types)-1], "done is last")
		done := 0
		for _, ty := range types {
			if ty == model.EventDone {
				done++
			}
		}
		assert.Equal(t, 1, done, "exactly one done")
		assert.True(t, s.only().Stream)
	})

	for _, stream := range []bool{false, true} {
		name := "ToolCalls"
		if stream {
			name = "ToolCallsStreamedInFragments"
		}
		t.Run(name, func(t *testing.T) {
			s := newServer(t, w, Reply{
				Text: []string{"Let me ", "check."},
				Calls: []Call{
					{ID: "call-a", Name: "lookup", Args: []string{`{"q":`, `"alpha`, `"}`}},
					{ID: "call-b", Name: "lookup", Args: []string{`{"q":"beta"}`}},
				},
				Usage: domain.Usage{Input: 20, Output: 9},
			})
			req := user("look up alpha and beta")
			req.Tools = []model.Tool{lookup}
			req.Stream = stream
			_, resp, err := model.Collect(provider(t, s).Generate(context.Background(), req))
			require.NoError(t, err)
			require.NotNil(t, resp)
			assert.Equal(t, model.FinishStop, resp.Finish, "a turn that calls tools is a clean stop")
			assert.Equal(t, "Let me check.", resp.Text(), "text alongside tool calls is kept")
			calls := resp.Calls()
			require.Len(t, calls, 2)
			assert.Equal(t, "call-a", calls[0].CallID)
			assert.Equal(t, "lookup", calls[0].Name)
			assert.JSONEq(t, `{"q":"alpha"}`, calls[0].Arguments)
			assert.Equal(t, "call-b", calls[1].CallID)
			assert.JSONEq(t, `{"q":"beta"}`, calls[1].Arguments)
			for _, it := range resp.Output {
				assert.NoError(t, it.Check())
			}
			last := resp.Output[len(resp.Output)-1]
			assert.Equal(t, domain.ItemFunctionCall, last.Kind(), "calls follow the message")
			assert.Equal(t, []string{"lookup"}, s.only().Tools)
		})
	}

	t.Run("ConversationMapping", func(t *testing.T) {
		s := newServer(t, w, Reply{Text: []string{"ok"}})
		req := model.Request{
			Model:        "test-model",
			Instructions: "Be brief.",
			Tools:        []model.Tool{lookup, {Name: "other"}},
			Items: []domain.Item{
				domain.UserText("hi"),
				domain.AssistantText("checking"),
				domain.FunctionCall("c1", "lookup", `{"q":"x"}`),
				domain.FunctionResult("c1", "lookup", "found"),
				domain.UserText("thanks"),
			},
		}
		_, _, err := model.Collect(provider(t, s).Generate(context.Background(), req))
		require.NoError(t, err)
		seen := s.only()
		assert.Equal(t, "Be brief.", seen.Instructions)
		assert.Equal(t, []string{"lookup", "other"}, seen.Tools)
		require.Len(t, seen.Turns, 4, "the assistant's text and its call are one turn")
		assert.Equal(t, Turn{Role: "user", Text: "hi"}, seen.Turns[0])
		assert.Equal(t, "assistant", seen.Turns[1].Role)
		assert.Equal(t, "checking", seen.Turns[1].Text)
		require.Len(t, seen.Turns[1].Calls, 1)
		assert.Equal(t, "c1", seen.Turns[1].Calls[0].ID)
		assert.Equal(t, "lookup", seen.Turns[1].Calls[0].Name)
		assert.JSONEq(t, `{"q":"x"}`, seen.Turns[1].Calls[0].Arguments)
		assert.Equal(t, Turn{Role: "tool", CallID: "c1", Output: "found"}, seen.Turns[2])
		assert.Equal(t, Turn{Role: "user", Text: "thanks"}, seen.Turns[3])
	})

	// Arbor's dotted tool names (model.md §6) never reach the wire: the
	// provider sends the wire name and hands back the Arbor one.
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "DottedToolNames", true: "DottedToolNamesStreamed"}[stream], func(t *testing.T) {
			s := newServer(t, w, Reply{Calls: []Call{{ID: "call-r", Name: "supervisor__inspect", Args: []string{`{"id":`, `"a1"}`}}}})
			req := model.Request{
				Model:  "test-model",
				Stream: stream,
				Tools:  []model.Tool{{Name: "supervisor.inspect", Description: "Inspect an agent."}, lookup, {Name: "github.list issues"}},
				Items: []domain.Item{
					domain.UserText("inspect a1"),
					domain.FunctionCall("c1", "supervisor.inspect", `{"id":"a0"}`),
					domain.FunctionResult("c1", "supervisor.inspect", "idle"),
				},
			}
			_, resp, err := model.Collect(provider(t, s).Generate(context.Background(), req))
			require.NoError(t, err)
			require.NotNil(t, resp)
			calls := resp.Calls()
			require.Len(t, calls, 1)
			assert.Equal(t, "supervisor.inspect", calls[0].Name, "a call under the wire name comes back under the Arbor name")
			assert.Equal(t, "call-r", calls[0].CallID)
			assert.JSONEq(t, `{"id":"a1"}`, calls[0].Arguments)

			seen := s.only()
			assert.Equal(t, []string{"supervisor__inspect", "lookup", "github__list_20issues"}, seen.Tools, "the provider sees wire names")
			for _, name := range seen.Tools {
				assert.Regexp(t, `^[a-zA-Z0-9_-]{1,64}$`, name, "every provider accepts it")
			}
			require.Len(t, seen.Turns, 3)
			require.Len(t, seen.Turns[1].Calls, 1)
			assert.Equal(t, "supervisor__inspect", seen.Turns[1].Calls[0].Name, "a call in history goes out under the wire name")
			assert.Equal(t, Turn{Role: "tool", CallID: "c1", Output: "idle"}, seen.Turns[2], "its result goes with it, by call id")
			assert.Equal(t, "supervisor.inspect", req.Tools[0].Name, "the caller's request keeps Arbor's names")
			assert.Equal(t, "supervisor.inspect", req.Items[1].Name)
		})
	}

	t.Run("ToolNamesThatCollideOnTheWireAreInvalidAndNeverSent", func(t *testing.T) {
		s := newServer(t, w)
		req := user("hi")
		req.Tools = []model.Tool{{Name: "x.count"}, {Name: "x__count"}}
		_, _, err := model.Collect(provider(t, s).Generate(context.Background(), req))
		require.Error(t, err)
		assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
		assert.Contains(t, err.Error(), `"x.count"`)
		assert.Contains(t, err.Error(), `"x__count"`)
		assert.Empty(t, s.requests())
	})

	t.Run("Reasoning", func(t *testing.T) {
		s := newServer(t, w, Reply{Reasoning: []string{"The user ", "greets."}, Text: []string{"Hello"}})
		p := provider(t, s)
		if !p.Capabilities().Reasoning {
			t.Skip("the provider reports no reasoning")
		}
		_, resp, err := model.Collect(p.Generate(context.Background(), user("hi")))
		require.NoError(t, err)
		require.Len(t, resp.Output, 2)
		r := resp.Output[0]
		assert.Equal(t, domain.ItemReasoning, r.Kind(), "reasoning precedes the message")
		assert.NoError(t, r.Check())
		got := r.Text()
		if got == "" && len(r.RawContent) > 0 {
			got = r.RawContent[0].Text
		}
		assert.Equal(t, "The user greets.", got)
		assert.Equal(t, "Hello", resp.Text(), "reasoning never leaks into the text")
	})

	t.Run("UsageIsNormalized", func(t *testing.T) {
		full := domain.Usage{Input: 100, Output: 40, CacheRead: 60, CacheWrite: 25, Reasoning: 12}
		s := newServer(t, w, Reply{Text: []string{"ok"}, Usage: full})
		_, resp, err := model.Collect(provider(t, s).Generate(context.Background(), user("hi")))
		require.NoError(t, err)
		assert.Equal(t, w.Expressible(full), resp.Usage,
			"input excludes cache reads and writes; output includes reasoning; every bucket the API reports is kept")
	})

	t.Run("Options", func(t *testing.T) {
		s := newServer(t, w, Reply{Text: []string{"ok"}})
		req := user("hi")
		temp := 0.2
		req.Temperature = &temp
		req.MaxTokens = 64
		_, _, err := model.Collect(provider(t, s).Generate(context.Background(), req))
		require.NoError(t, err)
		seen := s.only()
		assert.Equal(t, 64, seen.MaxTokens)
		require.NotNil(t, seen.Temperature)
		assert.InDelta(t, 0.2, *seen.Temperature, 1e-9)
	})

	t.Run("CredentialsAndHeaders", func(t *testing.T) {
		s := newServer(t, w, Reply{Text: []string{"ok"}})
		p := provider(t, s, func(ep *model.Endpoint) {
			ep.APIKey = "k-123"
			ep.Headers = map[string]string{"X-Gateway-Auth": "gw-456"}
		})
		_, _, err := model.Collect(p.Generate(context.Background(), user("hi")))
		require.NoError(t, err)
		seen := s.only()
		assert.True(t, w.Authorized(seen.Header, "k-123"), "the key travels the way the API expects")
		assert.Equal(t, "gw-456", seen.Header.Get("X-Gateway-Auth"), "endpoint headers are sent: gateways authenticate with them")
	})

	t.Run("ErrorsAreClassified", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			reply  Reply
			class  model.Class
			retry  time.Duration
			status int
		}{
			{"rate limit with retry-after", Reply{Status: 429, Header: map[string]string{"Retry-After": "7"}}, model.ClassRateLimited, 7 * time.Second, 429},
			{"rate limit without", Reply{Status: 429}, model.ClassRateLimited, 0, 429},
			{"server error", Reply{Status: 500}, model.ClassTransient, 0, 500},
			{"unavailable", Reply{Status: 503}, model.ClassTransient, 0, 503},
			{"request timeout", Reply{Status: 408}, model.ClassTransient, 0, 408},
			{"bad request", Reply{Status: 400}, model.ClassInvalid, 0, 400},
			{"not found", Reply{Status: 404}, model.ClassInvalid, 0, 404},
			{"unauthorized", Reply{Status: 401}, model.ClassAuth, 0, 401},
			{"forbidden", Reply{Status: 403}, model.ClassAuth, 0, 403},
			{"context length", Reply{Status: 400, ErrorKind: "context_length"}, model.ClassContextLength, 0, 400},
			{"content filter", Reply{Status: 400, ErrorKind: "content_filter"}, model.ClassContentFilter, 0, 400},
		} {
			for _, stream := range []bool{false, true} {
				s := newServer(t, w, tc.reply)
				req := user("hi")
				req.Stream = stream
				deltas, resp, err := model.Collect(provider(t, s).Generate(context.Background(), req))
				require.Error(t, err, tc.name)
				assert.Nil(t, resp, tc.name)
				assert.Empty(t, deltas, tc.name)
				var me *model.Error
				require.True(t, errors.As(err, &me), "%s: a *model.Error, got %T %v", tc.name, err, err)
				assert.Equal(t, tc.class, me.Class, tc.name)
				assert.Equal(t, tc.status, me.Status, tc.name)
				assert.Equal(t, tc.retry, me.RetryAfter, tc.name)
				assert.Len(t, s.requests(), 1, "%s: a provider never retries", tc.name)
			}
		}
	})

	t.Run("TransportFailureIsTransient", func(t *testing.T) {
		s := newServer(t, w, Reply{Drop: true})
		_, _, err := model.Collect(provider(t, s).Generate(context.Background(), user("hi")))
		require.Error(t, err)
		assert.Equal(t, model.ClassTransient, model.ClassOf(err))
	})

	t.Run("CancelledContextIsNotAProviderFailure", func(t *testing.T) {
		for _, stream := range []bool{false, true} {
			s := newServer(t, w, Reply{Hang: true})
			ctx, cancel := context.WithCancel(context.Background())
			req := user("hi")
			req.Stream = stream
			done := make(chan error, 1)
			go func() {
				_, _, err := model.Collect(provider(t, s).Generate(ctx, req))
				done <- err
			}()
			select {
			case <-s.arrived:
			case <-time.After(waitFor):
				t.Fatal("the request never arrived")
			}
			cancel()
			select {
			case err := <-done:
				require.Error(t, err)
				assert.ErrorIs(t, err, context.Canceled)
				assert.Equal(t, model.Class(""), model.ClassOf(err), "the caller gave up; the provider did not fail")
			case <-time.After(waitFor):
				t.Fatal("Generate did not return after the context was cancelled")
			}
		}
	})

	t.Run("UnreadableReplyIsMalformed", func(t *testing.T) {
		s := newServer(t, w, Reply{Unreadable: true})
		_, _, err := model.Collect(provider(t, s).Generate(context.Background(), user("hi")))
		require.Error(t, err)
		assert.Equal(t, model.ClassMalformed, model.ClassOf(err))
	})

	t.Run("UnparsableToolArgumentsAreMalformed", func(t *testing.T) {
		for _, stream := range []bool{false, true} {
			s := newServer(t, w, Reply{Calls: []Call{{ID: "c", Name: "lookup", Args: []string{`{not json`}}}})
			req := user("hi")
			req.Tools = []model.Tool{lookup}
			req.Stream = stream
			_, resp, err := model.Collect(provider(t, s).Generate(context.Background(), req))
			require.Error(t, err)
			assert.Nil(t, resp)
			assert.Equal(t, model.ClassMalformed, model.ClassOf(err))
		}
	})

	t.Run("LengthFinish", func(t *testing.T) {
		s := newServer(t, w, Reply{Text: []string{"cut sh"}, Finish: "length"})
		_, resp, err := model.Collect(provider(t, s).Generate(context.Background(), user("hi")))
		require.NoError(t, err)
		assert.Equal(t, model.FinishLength, resp.Finish)
		assert.Equal(t, "cut sh", resp.Text(), "what arrived is kept")
	})

	t.Run("EmptyRequestIsInvalidAndNeverSent", func(t *testing.T) {
		s := newServer(t, w)
		_, _, err := model.Collect(provider(t, s).Generate(context.Background(), model.Request{Model: "test-model"}))
		require.Error(t, err)
		assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
		assert.Empty(t, s.requests())
	})

	if a, ok := w.(Accepter); ok {
		t.Run("RequestShapes", func(t *testing.T) { runShapes(t, provider, a, lookup) })
	}

	t.Run("RequestWithoutModelIsInvalid", func(t *testing.T) {
		s := newServer(t, w)
		_, _, err := model.Collect(provider(t, s).Generate(context.Background(), model.Request{Items: []domain.Item{domain.UserText("hi")}}))
		require.Error(t, err)
		assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
		assert.Empty(t, s.requests())
	})
}

// Shapes are the histories the loop really sends that a strict API may
// refuse (tasks 28a, 30b): each must become a request the API accepts,
// with every text of the history still in it.
func Shapes() map[string][]domain.Item {
	tail := []domain.Item{
		domain.SystemText("[skill: combat]\nRoll before you strike."),
		domain.SystemText("Notes:\n- the door is locked"),
	}
	with := func(items ...domain.Item) []domain.Item { return append(items, tail...) }
	return map[string][]domain.Item{
		// a boot hook's reply before anyone has spoken
		"AssistantFirst": with(domain.AssistantText("Previously: the inn burned."), domain.UserText("We open the door.")),
		// the same, woken before any participant speaks
		"AssistantOnly": with(domain.AssistantText("Previously: the inn burned.")),
		"ConsecutiveSameRole": with(domain.UserText("one"), domain.UserText("two"),
			domain.AssistantText("three"), domain.AssistantText("four"), domain.UserText("five")),
		// the window cut at a call: the history opens on the assistant's call
		// and its result
		"ToolResultFirstAfterFold": with(domain.FunctionCall("c0", "lookup", `{"q":"inn"}`),
			domain.FunctionResult("c0", "lookup", "burned"), domain.UserText("And now?")),
		// the tail after a tool result, mid tool loop
		"DynamicTail": with(domain.UserText("hi"), domain.AssistantText("hello"), domain.UserText("look it up"),
			domain.FunctionCall("c1", "lookup", `{"q":"x"}`), domain.FunctionResult("c1", "lookup", "found")),
		// nothing said yet: only the tail
		"OnlySystemText": with(),
	}
}

func runShapes(t *testing.T, provider func(*testing.T, *server, ...func(*model.Endpoint)) model.Provider, a Accepter, lookup model.Tool) {
	for name, items := range Shapes() {
		for _, stream := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "", true: "Streamed"}[stream], func(t *testing.T) {
				s := newServer(t, a.(Wire), Reply{Text: []string{"ok"}})
				req := model.Request{Model: "test-model", Instructions: "You are the narrator.", Items: items,
					Tools: []model.Tool{lookup}, Stream: stream}
				_, resp, err := model.Collect(provider(t, s).Generate(context.Background(), req))
				require.NoError(t, err, "the adapter builds a request for this history")
				require.NotNil(t, resp)
				seen := s.only()
				assert.NoError(t, a.Accepts(seen), "the API accepts the request")
				raw, _ := json.Marshal(seen.Body)
				for _, it := range items {
					text := it.Text()
					if it.Kind() == domain.ItemFunctionCallResult {
						text = it.OutputText()
					}
					if text == "" {
						continue
					}
					want, _ := json.Marshal(text)
					assert.Contains(t, string(raw), strings.Trim(string(want), `"`), "nothing of the history is lost")
				}
			})
		}
	}
}
