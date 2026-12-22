// Package scripted is a model.Provider for tests that answers from a
// script instead of a network: a Responder looks at each request and says
// what the model replies (text, function calls, or both). It runs under the
// real gateway (register it in a providers.Registry under its own API
// name), so retries, pricing, exchanges and wire names are exercised as in
// production; only the far end is fake.
//
// A Responder decides from the request alone (the instructions say which
// agent is asking, the last items what just happened), so concurrent agents
// in one process get their own answers without a global order. Every
// request is kept and can be read back.
package scripted

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// Call is one function call the model makes. Args is marshaled to JSON (a
// string or json.RawMessage is taken as the JSON document itself).
type Call struct {
	Name string
	Args any
}

// Reply is what the model answers to one request: text, calls, or both
// (an empty Reply answers the empty string). Err fails the call instead.
type Reply struct {
	Text  string
	Calls []Call
	// Usage overrides the reported usage; zero reports Input as an estimate
	// of the request (a token per four characters) and Output as a token per
	// four characters of the reply.
	Usage domain.Usage
	Err   error
	// Thinking, when set, is a reasoning item ahead of the reply, as a
	// reasoning model's thinking is; Finish is the stop reason the response
	// reports (FinishStop when empty): Thinking with FinishLength and no
	// text is a model the output limit cut while it thought.
	Thinking string
	Finish   model.Finish
}

// Text is a Reply with only text.
func Text(s string) Reply { return Reply{Text: s} }

// Calls is a Reply with only function calls.
func Calls(calls ...Call) Reply { return Reply{Calls: calls} }

// Responder decides the reply to a request.
type Responder func(req model.Request) Reply

// Provider is the scripted model.Provider.
type Provider struct {
	name string

	mu      sync.Mutex
	respond Responder
	seen    []model.Request
	nextID  int
	latency time.Duration
}

// New returns a provider speaking as api name (what Name reports) that
// answers with respond; a nil respond answers "ok" to everything.
func New(name string, respond Responder) *Provider {
	return &Provider{name: name, respond: respond}
}

// SetResponder replaces the script; requests already answered are kept.
func (p *Provider) SetResponder(r Responder) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.respond = r
}

// SetLatency holds every answer d before it is given (0, the default,
// answers at once): a fixed model latency for a load test, so the node's
// own cost shows apart from the model's. A call whose context ends while
// it waits ends with the context's error.
func (p *Provider) SetLatency(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.latency = d
}

// Latency is what SetLatency set.
func (p *Provider) Latency() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.latency
}

// Requests returns a copy of every request so far, in arrival order.
func (p *Provider) Requests() []model.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]model.Request(nil), p.seen...)
}

// Name implements model.Provider.
func (p *Provider) Name() string { return p.name }

// Capabilities implements model.Provider: tools and streaming.
func (p *Provider) Capabilities() model.Capabilities {
	return model.Capabilities{Tools: true, Streaming: true}
}

// Generate implements model.Provider.
func (p *Provider) Generate(ctx context.Context, req model.Request) iter.Seq2[model.Event, error] {
	return func(yield func(model.Event, error) bool) {
		p.mu.Lock()
		p.seen = append(p.seen, req)
		respond, latency := p.respond, p.latency
		p.mu.Unlock()
		if latency > 0 {
			wait := time.NewTimer(latency)
			select {
			case <-ctx.Done():
				wait.Stop()
				yield(model.Event{}, ctx.Err())
				return
			case <-wait.C:
			}
		}

		reply := Reply{Text: "ok"}
		if respond != nil {
			reply = respond(req)
		}
		// Numbered when answered, not when the request arrived: a
		// responder that holds one request until a fact holds (another
		// agent's turn committed) orders the ids with it, however the
		// requests raced in.
		p.mu.Lock()
		p.nextID++
		n := p.nextID
		p.mu.Unlock()
		if err := ctx.Err(); err != nil {
			yield(model.Event{}, err)
			return
		}
		if reply.Err != nil {
			yield(model.Event{}, reply.Err)
			return
		}
		var out []domain.Item
		if reply.Thinking != "" {
			out = append(out, domain.Reasoning(reply.Thinking))
		}
		if reply.Text != "" {
			out = append(out, domain.AssistantText(reply.Text))
		}
		for i, c := range reply.Calls {
			args, err := argsJSON(c.Args)
			if err != nil {
				yield(model.Event{}, model.Invalid(p.name, fmt.Sprintf("scripted call %s: %v", c.Name, err)))
				return
			}
			out = append(out, domain.FunctionCall(fmt.Sprintf("call-%d-%d", n, i+1), c.Name, args))
		}
		usage := reply.Usage
		if usage.IsZero() {
			usage = domain.Usage{Input: int64(RequestChars(req)/4 + 1), Output: int64(len(reply.Text)/4 + 1)}
		}
		if !yield(model.Event{Type: model.EventStarted}, nil) {
			return
		}
		if reply.Text != "" && req.Stream {
			for _, w := range strings.SplitAfter(reply.Text, " ") {
				if !yield(model.Event{Type: model.EventTextDelta, Delta: w}, nil) {
					return
				}
			}
		}
		finish := reply.Finish
		if finish == "" {
			finish = model.FinishStop
		}
		yield(model.Event{Type: model.EventDone, Response: &model.Response{
			ID: fmt.Sprintf("scripted-%d", n), Model: req.Model, Output: out, Usage: usage, Finish: finish,
		}}, nil)
	}
}

func argsJSON(v any) (string, error) {
	switch a := v.(type) {
	case nil:
		return "{}", nil
	case string:
		if !json.Valid([]byte(a)) {
			return "", fmt.Errorf("arguments are not JSON: %s", a)
		}
		return a, nil
	case json.RawMessage:
		if !json.Valid(a) {
			return "", fmt.Errorf("arguments are not JSON: %s", a)
		}
		return string(a), nil
	}
	raw, err := json.Marshal(v)
	return string(raw), err
}

// ---- reading a request -------------------------------------------------------

// RequestChars is the request's size in characters: instructions, items
// and tool definitions.
func RequestChars(req model.Request) int {
	n := len(req.Instructions)
	for _, it := range req.Items {
		raw, _ := json.Marshal(it)
		n += len(raw)
	}
	for _, t := range req.Tools {
		n += len(t.Name) + len(t.Description) + len(t.Parameters)
	}
	return n
}

// Last is the request's newest item, or the zero item.
func Last(req model.Request) domain.Item {
	if len(req.Items) == 0 {
		return domain.Item{}
	}
	return req.Items[len(req.Items)-1]
}

// LastOutput is the output of the newest tool result, "" when there is
// none: what a responder reads back when the loop's dynamic tail (a
// system message naming the agent's children) may follow it.
func LastOutput(req model.Request) string {
	for i := len(req.Items) - 1; i >= 0; i-- {
		if it := req.Items[i]; it.Kind() == domain.ItemFunctionCallResult {
			return it.OutputText()
		}
	}
	return ""
}

// LastUserText is the text of the newest user message.
//
// Anything another actor sends an agent reaches its model as a user message
// (a child's report, a peer's message, a child's event, a wake), and the loop
// drains the inbox before every model call after the first. So for an agent
// that has started something that will message it, the newest user message
// may be that message and not what the person asked: decide from the whole
// request instead (docs/flakes.md). A held call's answer comes back as the
// call's result and does not count.
func LastUserText(req model.Request) string {
	for i := len(req.Items) - 1; i >= 0; i-- {
		if it := req.Items[i]; it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser {
			return it.Text()
		}
	}
	return ""
}

// CalledSinceUser reports whether the model called the tool after the
// newest user message. A report that lands after the call is a newer user
// message, so this forgets the call: see LastUserText.
func CalledSinceUser(req model.Request, tool string) bool {
	for i := len(req.Items) - 1; i >= 0; i-- {
		it := req.Items[i]
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser {
			return false
		}
		if it.Kind() == domain.ItemFunctionCall && it.Name == tool {
			return true
		}
	}
	return false
}

// Offers reports whether the request offers the tool.
func Offers(req model.Request, tool string) bool {
	for _, t := range req.Tools {
		if t.Name == tool {
			return true
		}
	}
	return false
}
