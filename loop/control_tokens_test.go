package loop_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// A local Gemma replied `<channel|>` beside a call (backend's cast node):
// the token was journaled as the reply's text and went back to the model
// as its own words in the next request.
func controlRun(t *testing.T, first reply, rest ...reply) (*harness, domain.LoopResult) {
	t.Helper()
	h, _ := countedHarness(t)
	return h, h.countedRun(append([]reply{first}, rest...)...)
}

func assistantTexts(items []domain.Item) []string {
	var out []string
	for _, it := range items {
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleAssistant {
			out = append(out, it.Text())
		}
	}
	return out
}

func TestAControlTokenBesideACallNeverGoesBackToTheModel(t *testing.T) {
	h, res := controlRun(t,
		reply{text: "<channel|>", calls: []domain.Item{call("c1", "x.get", `{"key":"ana"}`)}},
		reply{text: "Ana has 2 hp."},
	)
	assert.Equal(t, "Ana has 2 hp.", res.Reply)
	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	for _, s := range assistantTexts(reqs[1].Items) {
		assert.NotContains(t, s, "<channel|>", "the next request carries the model's own token back")
	}
	for _, s := range assistantTexts(h.journaled()) {
		assert.NotContains(t, s, "<channel|>", "the journal keeps the token as the reply's text")
	}
}

func TestAPairedChannelIsTheThinkingNotTheReply(t *testing.T) {
	h, res := controlRun(t, reply{text: "<|channel>thinking about the file<channel|>Here is the fix."})
	assert.Equal(t, "Here is the fix.", res.Reply)
	var thoughts []string
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemReasoning {
			for _, p := range it.RawContent {
				thoughts = append(thoughts, p.Text)
			}
		}
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleAssistant {
			assert.NotContains(t, it.Text(), "thinking about the file")
		}
	}
	assert.Equal(t, []string{"thinking about the file"}, thoughts, "the thoughts are kept as reasoning")
}

func TestAReplyOfOnlyControlTokensIsAnEmptyCompletion(t *testing.T) {
	h, res := controlRun(t, reply{text: "<|im_end|>"}, reply{text: "Ana has 2 hp."})
	assert.Equal(t, "Ana has 2 hp.", res.Reply)
	assert.Len(t, h.gw.requests(), 2, "asked again, as an empty completion is")
	assert.Len(t, audits(t, res, "loop.empty_completion"), 1)
}

func TestControlTokenShapes(t *testing.T) {
	for _, tc := range []struct{ name, in, clean, thoughts string }{
		{"im_end", "Done.<|im_end|>", "Done.", ""},
		{"start", "<|start|>Hi", "Hi", ""},
		{"end_of_turn", "Hi<end_of_turn|>", "Hi", ""},
		{"both pipes", "a<|channel|>b", "ab", ""},
		{"lone closer", "<channel|>Hi", "Hi", ""},
		{"lone opener", "<|channel>Hi", "Hi", ""},
		{"paired", "<|channel>why<channel|>Because.", "Because.", "why"},
		{"name of 33", "x <|" + strings.Repeat("a", 33) + "|> y", "x <|" + strings.Repeat("a", 33) + "|> y", ""},
		{"name of 32", "x<|" + strings.Repeat("a", 32) + "|>y", "xy", ""},
		{"prose with pipes", "a <b | c> d and x|y", "a <b | c> d and x|y", ""},
		{"no pipe", "a <channel> b", "a <channel> b", ""},
		{"upper case", "a <|IM_END|> b", "a <|IM_END|> b", ""},
		{"code span", "write `<|im_end|>` to end", "write `<|im_end|>` to end", ""},
		{"fence", "see:\n```\n<|im_end|>\n<channel|>\n```\nok<|im_end|>", "see:\n```\n<|im_end|>\n<channel|>\n```\nok", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clean, thoughts := loop.StripControlTokens(tc.in)
			assert.Equal(t, tc.clean, clean)
			assert.Equal(t, tc.thoughts, thoughts)
		})
	}
}

func TestAControlTokenSplitAcrossDeltasIsNeverStreamedHalf(t *testing.T) {
	var f loop.ControlFilter
	var got []string
	for _, d := range []string{"Hel", "lo <|im", "_end", "|> there", " <|", "channel>why<chan", "nel|>fix."} {
		got = append(got, f.Push(d))
	}
	got = append(got, f.Flush())
	all := strings.Join(got, "")
	assert.Equal(t, "Hello  there fix.", all)
	for _, g := range got {
		assert.NotContains(t, g, "<")
		assert.NotContains(t, g, "|>")
	}
}

func TestStreamedControlTokensStayInCode(t *testing.T) {
	var f loop.ControlFilter
	var all string
	for _, d := range []string{"use `<|im", "_end|>` to ", "stop<|im_end|>"} {
		all += f.Push(d)
	}
	all += f.Flush()
	assert.Equal(t, "use `<|im_end|>` to stop", all)
}

func TestAStreamedControlTokenReachesNoDelta(t *testing.T) {
	h, _ := countedHarness(t)
	res := h.countedRun(reply{deltas: []string{"Ana has ", "2 hp.<|im", "_end|>"}})
	assert.Equal(t, "Ana has 2 hp.", res.Reply)
	assert.Equal(t, "Ana has 2 hp.", strings.Join(h.deltas, ""))
}
