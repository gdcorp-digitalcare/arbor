package anthropic_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/model"
)

func askModel(id string) model.Request {
	req := ask()
	req.Model = id
	return req
}

// The API requires max_tokens. A low default truncates output mid-thought,
// so the default is generous: 16000 for a blocking call (which stays under
// HTTP timeouts) and 64000 for a stream.
func TestMaxTokensDefaults(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	generate(t, s.provider(), ask())
	assert.Equal(t, "16000", s.field(0, "max_tokens"))
	assert.False(t, s.has(0, "stream"))
	assert.False(t, s.has(0, "thinking"), "no reasoning asked for: the model's own default stands")
	assert.False(t, s.has(0, "output_config"))
	assert.False(t, s.has(0, "system"))

	s = serve(t, "text/event-stream", sse(started, ended, stopped))
	generate(t, s.provider(), streamed())
	assert.Equal(t, "64000", s.field(0, "max_tokens"))
	assert.Equal(t, "true", s.field(0, "stream"))

	s = serve(t, "application/json", text("ok"))
	req := ask()
	req.MaxTokens = 64
	generate(t, s.provider(), req)
	assert.Equal(t, "64", s.field(0, "max_tokens"), "what was asked for is sent")

	s = serve(t, "application/json", text("ok"))
	generate(t, s.provider(), askModel("claude-3-haiku-20240307"))
	assert.Equal(t, "4096", s.field(0, "max_tokens"), "the oldest generation cannot produce more")
}

// Reasoning is one neutral setting; what it becomes on the wire depends on
// the model. Current models take adaptive thinking with an effort and
// reject budget_tokens and sampling parameters with a 400; the 4.5
// generation takes a token budget and no effort.
func TestReasoningByModelFamily(t *testing.T) {
	temp, topP := 0.2, 0.9
	for _, tc := range []struct {
		model     string
		reasoning string
		thinking  string // "" = the field is absent
		effort    string // "" = no output_config
		sampling  bool   // temperature and top_p are sent
	}{
		// current generation: adaptive + effort, no sampling
		{"claude-opus-5", "high", `{"type":"adaptive","display":"summarized"}`, "high", false},
		{"claude-opus-5", "xhigh", `{"type":"adaptive","display":"summarized"}`, "xhigh", false},
		{"claude-sonnet-5", "low", `{"type":"adaptive","display":"summarized"}`, "low", false},
		{"claude-opus-4-8", "max", `{"type":"adaptive","display":"summarized"}`, "max", false},
		{"claude-opus-4-7", "medium", `{"type":"adaptive","display":"summarized"}`, "medium", false},
		{"claude-sonnet-5", "none", `{"type":"disabled"}`, "", false},
		// Sonnet 5.5 refuses thinking disabled and takes between_tools (RAN
		// 2026-11-23, TestLiveReasoningNoneIsAnsweredOnEveryModel)
		{"claude-sonnet-5-5", "none", `{"type":"between_tools"}`, "", false},
		{"anthropic/claude-sonnet-5-5", "none", `{"type":"between_tools"}`, "", false},
		{"claude-haiku-5-5", "none", `{"type":"disabled"}`, "", false},
		{"claude-sonnet-5", "", "", "", false},
		// Haiku 5.5 is a Claude 5 model: adaptive + effort, not a budget
		{"claude-haiku-5-5", "high", `{"type":"adaptive","display":"summarized"}`, "high", false},
		// thinking cannot be turned off: none becomes low effort
		{"claude-fable-5-1", "none", "", "low", false},
		{"claude-fable-5", "high", `{"type":"adaptive","display":"summarized"}`, "high", false},
		{"claude-mythos-5-1", "none", "", "low", false},
		{"claude-opus-5-5", "none", "", "low", false},
		{"claude-opus-5-5", "medium", `{"type":"adaptive","display":"summarized"}`, "medium", false},
		// Opus 5 accepts disabled but then writes tool calls as text: low effort instead
		{"claude-opus-5", "none", "", "low", false},
		// 4.6: adaptive, sampling still allowed without thinking, no xhigh
		{"claude-sonnet-4-6", "", "", "", true},
		{"claude-sonnet-4-6", "none", `{"type":"disabled"}`, "", true},
		{"claude-opus-4-6", "high", `{"type":"adaptive","display":"summarized"}`, "high", false},
		{"claude-opus-4-6", "xhigh", `{"type":"adaptive","display":"summarized"}`, "high", false},
		// 4.5 generation: a budget, no effort
		{"claude-haiku-4-5", "", "", "", true},
		{"claude-haiku-4-5", "none", "", "", true},
		{"claude-haiku-4-5", "low", `{"type":"enabled","budget_tokens":1024}`, "", false},
		{"claude-haiku-4-5", "medium", `{"type":"enabled","budget_tokens":4096}`, "", false},
		{"claude-haiku-4-5", "high", `{"type":"enabled","budget_tokens":16384}`, "", false},
		{"claude-haiku-4-5", "max", `{"type":"enabled","budget_tokens":32768}`, "", false},
		// the id is found inside a platform's or a gateway's spelling
		{"anthropic.claude-opus-5", "high", `{"type":"adaptive","display":"summarized"}`, "high", false},
		{"us.anthropic.claude-haiku-4-5-20251001-v1:0", "low", `{"type":"enabled","budget_tokens":1024}`, "", false},
		{"claude-opus-4-5@20251101", "low", `{"type":"enabled","budget_tokens":1024}`, "", false},
		// a model this package does not know: what was asked, the current way
		{"some-future-model", "", "", "", true},
		{"some-future-model", "high", `{"type":"adaptive","display":"summarized"}`, "high", false},
		{"some-future-model", "none", `{"type":"disabled"}`, "", true},
	} {
		name := tc.model + "/" + tc.reasoning
		s := serve(t, "application/json", text("ok"))
		req := askModel(tc.model)
		req.Reasoning = tc.reasoning
		req.Temperature, req.TopP = &temp, &topP
		generate(t, s.provider(), req)

		if tc.thinking == "" {
			assert.False(t, s.has(0, "thinking"), name)
		} else {
			assert.JSONEq(t, tc.thinking, s.field(0, "thinking"), name)
		}
		if tc.effort == "" {
			assert.False(t, s.has(0, "output_config"), name)
		} else {
			assert.JSONEq(t, `{"effort":"`+tc.effort+`"}`, s.field(0, "output_config"), name)
		}
		assert.Equal(t, tc.sampling, s.has(0, "temperature"), "%s: temperature", name)
		assert.Equal(t, tc.sampling, s.has(0, "top_p"), "%s: top_p", name)
	}
}

// A budget is spent from max_tokens, so max_tokens is raised above it.
func TestBudgetRaisesMaxTokens(t *testing.T) {
	for _, tc := range []struct {
		effort    string
		requested int
		want      string
	}{
		{"low", 512, "1536"},
		{"low", 1024, "2048"},
		{"high", 32000, "32000"},
		{"high", 0, ""},
	} {
		s := serve(t, "application/json", text("ok"))
		req := askModel("claude-haiku-4-5")
		req.Reasoning = tc.effort
		req.MaxTokens = tc.requested
		generate(t, s.provider(), req)
		got := s.field(0, "max_tokens")
		if tc.requested == 0 {
			assert.Equal(t, "32384", got, "the default (16000) is not above a 16384 budget, so the budget is added")
			continue
		}
		assert.Equal(t, tc.want, got, "%s with %d requested", tc.effort, tc.requested)
	}
}

func TestUnknownReasoningIsInvalid(t *testing.T) {
	s := serve(t, "application/json", text("ok"))
	req := ask()
	req.Reasoning = "enormous"
	invalid(t, s, req)
}

// What the provider changed to make a request acceptable is reported, so
// the record shows the model did not run with the settings that were asked
// for: an absence is decision-relevant.
func TestAdjustmentsAreReported(t *testing.T) {
	temp := 0.2
	s := serve(t, "application/json", text("ok"))
	req := askModel("claude-fable-5-1")
	req.Reasoning = "none"
	req.Temperature = &temp
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), req))
	require.NoError(t, err)
	require.Len(t, resp.Adjusted, 2)
	assert.Contains(t, resp.Adjusted[0], "temperature")
	assert.Contains(t, resp.Adjusted[1], "reasoning")

	s = serve(t, "text/event-stream", sse(started, ended, stopped))
	sreq := streamed()
	sreq.Model = "claude-opus-4-6"
	sreq.Reasoning = "xhigh"
	_, resp, err = model.Collect(s.provider().Generate(context.Background(), sreq))
	require.NoError(t, err)
	require.Len(t, resp.Adjusted, 1, "a stream reports them too")
	assert.Contains(t, resp.Adjusted[0], "xhigh")

	s = serve(t, "application/json", text("ok"))
	_, resp, err = model.Collect(s.provider().Generate(context.Background(), askModel("claude-opus-5")))
	require.NoError(t, err)
	assert.Empty(t, resp.Adjusted, "nothing was changed")
}

// A thinking block is bound to the model that produced it; the stamp says
// which, so an eval can tell and a later policy can decide.
func TestReasoningIsStampedWithItsModel(t *testing.T) {
	s := serve(t, "application/json", `{"id":"msg_1","model":"claude-opus-5","role":"assistant","content":[
		{"type":"thinking","thinking":"hm","signature":"sig"},{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	_, resp, err := model.Collect(s.provider().Generate(context.Background(), askModel("claude-opus-5")))
	require.NoError(t, err)
	require.Len(t, resp.Output, 2)
	assert.JSONEq(t, `{"provider":"anthropic","model":"claude-opus-5","type":"thinking","signature":"sig"}`, string(resp.Output[0].ProviderData))
}
