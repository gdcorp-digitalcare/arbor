package loop_test

import (
	"strings"
	"testing"

	"github.com/loaapp/arbor/loop"
)

// A text tag nested in another tag (`<secret><ask>{json}</ask></secret>`,
// `<roll><ask>{json}</ask></roll>`): the final screen unwraps every prose
// block before it reads the tags around it, so a call tag around an ask is
// a leaked call once the ask is gone. The stream must read it the same way
// at every chunking: before, it forwarded the call tag at once (its content
// did not start with `{`) and streamed the call the final reply removed.
// Each case under several names: the review's, none declared, a tool named
// ask (an ask that is a call is a call, not prose), and a note key secret.
func TestANestedTextTagStreamsWhatTheReplyKeeps(t *testing.T) {
	names := []struct {
		label string
		strip func(string) string
		then  func([]string) (string, string)
	}{
		{"review", func(s string) string { return loop.StripLeakedCalls(s, reviewNames) },
			func(c []string) (string, string) { return loop.StreamChunksThroughLeakFilter(c, reviewNames) }},
		{"none", func(s string) string { return loop.StripLeakedCalls(s, loop.LeakNames(nil, nil)) },
			func(c []string) (string, string) {
				return loop.StreamChunksThroughLeakFilter(c, loop.LeakNames(nil, nil))
			}},
		{"a tool ask", func(s string) string {
			return loop.StripLeakedCalls(s, loop.LeakNames([]string{"ask", "roll"}, []string{"lore"}))
		},
			func(c []string) (string, string) {
				return loop.StreamChunksThroughLeakFilter(c, loop.LeakNames([]string{"ask", "roll"}, []string{"lore"}))
			}},
		{"a key secret", func(s string) string {
			return loop.StripLeakedCalls(s, loop.LeakNames([]string{"roll"}, []string{"secret"}))
		},
			func(c []string) (string, string) {
				return loop.StreamChunksThroughLeakFilter(c, loop.LeakNames([]string{"roll"}, []string{"secret"}))
			}},
	}
	cases := []string{
		`<secret><ask>{"key": "secrets", "text": "c001"}</ask></secret>`,
		`Before. <secret><ask>{"key": "secrets", "text": "c001"}</ask></secret> after.`,
		`<secrets> <ask>{"key": "secrets", "text": "c001"}</ask> </secrets> after`,
		`<roll><ask>{"dice": "c001"}</ask></roll>`,
		`Hi. <roll> <ask>{"dice": "c001"}</ask> </roll> after.`,
		"<roll>\n<ask>{\"name\": \"roll\", \"arguments\": {\"dice\": \"c001\"}}</ask>\n</roll>\n",
		`<tool_call><ask>{"name": "roll", "arguments": {"dice": "c001"}}</ask></tool_call>`,
		`<tool_call><Ask class="q">{"name": "roll", "arguments": {"dice": "c001"}}</Ask></tool_call> and on`,
		`<roll><ask><ask>{"dice": "c001"}</ask></ask></roll>`,
		`<ask><secret>{"key": "secrets", "text": "c001"}</secret></ask> after.`,
		`<roll><ask>a d6 c002</ask></roll>`,
		`<roll><b>c002</b></roll>`,
		// in inline code nothing is a text tag: kept, by both
		"say `<roll><ask>{\"dice\": \"c002\"}</ask></roll>` and go",
		"`<roll><ask>{\"dice\": \"c002\"}</ask></roll>{\"name\": \"roll\"}`",
	}
	for _, n := range names {
		for _, text := range cases {
			final := n.strip(text)
			for _, size := range []int{1, 2, 3, 5, 7, 11, len(text)} {
				before, all := n.then(loop.Chunks(text, size))
				if space(all) != space(final) {
					t.Errorf("%s: %q in chunks of %d: the stream keeps %q, the reply %q", n.label, text, size, all, final)
				}
				if !strings.Contains(final, "c001") && (strings.Contains(before, "c001") || strings.Contains(all, "c001")) {
					t.Errorf("%s: %q in chunks of %d: c001, removed from the reply, streamed: %q", n.label, text, size, all)
				}
			}
		}
	}
	// the literal case of the report: nothing of it is kept, streamed or not
	if got := loop.StripLeakedCalls(`<secret><ask>{"key": "secrets", "text": "c001"}</ask></secret>`, reviewNames); got != "" {
		t.Errorf("the final reply kept %q", got)
	}
}
