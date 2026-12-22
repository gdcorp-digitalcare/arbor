package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/telemetry"
)

// Mock tools (docs/2026-10-21-design-eval.md §5.6): a tool with an output schema and
// no handler (domain.LoopTool.Mock) is answered by the agent's model in
// JSON mode, given the tool's description, the arguments (before's, when
// the tool has a before hook), its output schema and a scenario note. The
// answer is a recorded model call like any other (an exchange, its cost
// metered, answered from the record on a replay), journaled as the call's
// result marked intercepted: generate (domain.InterceptGenerate), and held to the schema as a
// handler's result is (checkOutput). Whether a node runs a mock tool at
// all is the environment's (settings tools.mock, domain.MockToolDetails):
// a revision with one is refused where the model may not answer it, so the
// loop answers every mock call it is handed.
//
// The pieces are exported for the intercepts' generate mode, which answers
// a real tool's call the same way: MockRequest says what is asked,
// MockModelRequest is the model request, MockResult reads the reply.

// MockRequest is what a generated tool result is asked from.
type MockRequest struct {
	Tool        string          // the tool's name
	Description string          // what the tool does, as the model is told
	Arguments   json.RawMessage // the call's arguments
	Output      json.RawMessage // the result's JSON Schema
	// Scenario steers the answer ("the order shipped late"): a case's
	// note. Empty: a realistic answer, no more.
	Scenario string
}

// mockInstructions is the generator's system prompt.
const mockInstructions = "You stand in for a tool that is not built yet. Answer one call of it with the result the tool would return: " +
	"one JSON value that conforms to the output schema, realistic and consistent with the arguments and the scenario if one is given. " +
	"Reply with the JSON only: no prose, no code fence."

// MockModelRequest is the model request that asks for m's result: JSON
// mode, no tools, the tool and its call in one user item.
func MockModelRequest(m MockRequest) model.Request {
	var b strings.Builder
	fmt.Fprintf(&b, "Tool: %s\n", m.Tool)
	if d := strings.TrimSpace(m.Description); d != "" {
		fmt.Fprintf(&b, "Description: %s\n", d)
	}
	fmt.Fprintf(&b, "Arguments: %s\n", compactJSON(m.Arguments, "{}"))
	fmt.Fprintf(&b, "Output schema: %s\n", compactJSON(m.Output, "{}"))
	if s := strings.TrimSpace(m.Scenario); s != "" {
		fmt.Fprintf(&b, "Scenario: %s\n", s)
	}
	return model.Request{Instructions: mockInstructions, Items: []domain.Item{domain.UserText(strings.TrimSpace(b.String()))}, Format: model.FormatJSON}
}

// MockResult reads a generated reply as m's result: the first JSON value
// in it (a code fence around it tolerated), held to m's output schema. A
// reply that is no JSON, or breaks the schema, is CodeToolInvalidOutput.
func MockResult(m MockRequest, text string) (json.RawMessage, error) {
	s := strings.TrimSpace(text)
	if strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(s, "```")
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:] // the fence's language tag
		}
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "```"))
	}
	var v json.RawMessage
	if err := json.NewDecoder(strings.NewReader(s)).Decode(&v); err != nil || s == "" {
		return nil, domain.New(domain.CodeToolInvalidOutput, fmt.Sprintf("%s: the generated answer is not JSON", m.Tool)).WithRetryable(false)
	}
	if err := checkOutput(domain.LoopTool{Output: m.Output}, m.Tool, v); err != nil {
		return nil, err
	}
	return compactJSON(v, "null"), nil
}

// compactJSON is raw without insignificant whitespace; def when empty.
func compactJSON(raw json.RawMessage, def string) json.RawMessage {
	if len(bytes.TrimSpace(raw)) == 0 {
		return json.RawMessage(def)
	}
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return raw
	}
	return b.Bytes()
}

// mockTurn is what the turn's generated answers share: the model policy
// they run under (the agent's, settled by preparePolicy) and the lock that
// keeps them one at a time, since the calls of one response run together
// and a recorded model call is the turn's (r.call).
type mockTurn struct {
	mu     sync.Mutex
	policy domain.ModelPolicy
}

// CodeToolMockUnavailable is a mock tool's call the model could not answer
// (an outage, a refusal): a tool error the model reads, retryable.
const CodeToolMockUnavailable = "unavailable.tool_mock"

// GenerateResult answers m with the agent's model in JSON mode: the
// recorded model call (r.call: an exchange, metrics, a replay's record),
// its reply read by MockResult. It returns the result, the model's
// response (its usage and cost, which the caller meters; nil when the call
// failed) and the exchange's ref. A failed model call is
// CodeToolMockUnavailable; a cancelled turn, its context's error.
func (r *run) GenerateResult(ctx context.Context, m MockRequest) (json.RawMessage, *model.Response, string, error) {
	r.mock.mu.Lock()
	defer r.mock.mu.Unlock()
	resp, err := r.call(ctx, "arbor.loop.mock", r.mock.policy, MockModelRequest(m), telemetry.KeyToolName.String(m.Tool), attribute.String("tool.intercepted", domain.InterceptGenerate))
	exchange := r.gen.exchange
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, exchange, ctx.Err()
		}
		reason := err.Error()
		if de := domain.As(err); de != nil {
			reason = de.Reason
		}
		return nil, nil, exchange, domain.New(CodeToolMockUnavailable, fmt.Sprintf("%s: the model could not answer the mock tool: %s", m.Tool, reason)).WithRetryable(true).WithCause(err)
	}
	raw, err := MockResult(m, resp.Text())
	return raw, resp, exchange, err
}

// mockAnswer answers a mock tool's call c with the model (GenerateResult),
// as the handler's call would be (invoke): its handle, what it returned,
// how long it took, and the model call it was. The session's scenario
// steers it as it does an intercept's generate.
func (r *run) mockAnswer(ctx context.Context, tool domain.LoopTool, c domain.Item, args json.RawMessage, progress func(string)) invoked {
	h := r.newHandle(c, nil, progress)
	began := r.e.cfg.Clock.Now()
	var scenario string
	if r.icpt != nil {
		scenario = r.icpt.scenario
	}
	raw, resp, exchange, err := r.GenerateResult(ctx, MockRequest{Tool: tool.Name, Description: tool.Description, Arguments: args, Output: tool.Output, Scenario: scenario})
	return invoked{call: h, raw: raw, err: err, took: r.e.cfg.Clock.Now().Sub(began), model: resp, exchange: exchange, answered: domain.InterceptGenerate}
}
