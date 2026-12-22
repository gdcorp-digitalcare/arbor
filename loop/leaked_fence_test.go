package loop_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/loop"
)

// A code fence is Markdown's (CommonMark fenced code blocks): it opens only
// on a line that, after at most three spaces, begins with three or more
// backticks or tildes (a backtick fence's info string holds no backtick), and
// closes only on a line of at least as many of the same character and
// nothing else but trailing spaces. Backticks elsewhere in a line are inline
// code spans. Before, a ``` anywhere in a line opened a fence that ran to the
// end of the reply, so a secret or a printed call after an inline
// ```x``` span passed unscreened in the reply and the stream. Names:
// reviewNames (the tools roll, player_roll and note_write; the note key
// secrets). "the mark", "1d6" and "tough" are what must never go out; "a
// sample" is what a sample keeps.
var fenceCases = map[string]string{
	// the reproductions: an inline ```x``` span, then a leak on its line or
	// the next
	"Use ```x``` then <secret>the mark</secret>":                                "Use ```x``` then",
	"Use ```x```\n<secret>the mark</secret>":                                    "Use ```x```",
	"Use ```x``` then <roll>{\"dice\": \"1d6\"}</roll>":                         "Use ```x``` then",
	"Use ```x```\n<roll>{\"dice\": \"1d6\"}</roll>":                             "Use ```x```",
	"Use ```x``` then {\"name\": \"roll\", \"arguments\": {\"dice\": \"1d6\"}}": "Use ```x``` then",
	"Use ```x```\n{\"name\": \"roll\", \"arguments\": {\"dice\": \"1d6\"}}":     "Use ```x```",
	"Use ```x```\nCall: `player_roll` with stat \"tough\"":                      "Use ```x```",
	"Use ```x```\nCall: `player_roll` with stat \"tough\"\nOn.":                 "Use ```x```\nOn.",
	// a line opening with an inline span is no fence either
	"```x```\n<secret>the mark</secret>":   "```x```",
	"```x``` <secret>the mark</secret> on": "```x``` on",
	// an unclosed run in a line is literal text, not a span
	"Use ``` then <secret>the mark</secret>": "Use ``` then",
	"Use ` then <secret>the mark</secret>":   "Use ` then",
	// inline triple-backtick spans before and after a real leak
	"Run ```go test``` first. <secret>the mark</secret> Then ```go vet```.":                         "Run ```go test``` first. Then ```go vet```.",
	"Run ```go test```, <roll>{\"dice\": \"1d6\"}</roll>, then ```go vet```.":                       "Run ```go test```, , then ```go vet```.",
	"Run ```a```\n<secret>the mark</secret>\nThen ```b```\nCall: `player_roll` with stat \"tough\"": "Run ```a```\n\nThen ```b```",
	// a span of exactly as many backticks closes it: a tag inside is code
	"Write ```<secret>a sample</secret>``` in the template.": "Write ```<secret>a sample</secret>``` in the template.",
	"Write ``a`b <secret>a sample</secret>`` there.":         "Write ``a`b <secret>a sample</secret>`` there.",
	// a real fence at a line's start still protects its content
	"Here:\n```html\n<secret>a sample</secret>\n```\nDone.":                                               "Here:\n```html\n<secret>a sample</secret>\n```\nDone.",
	"Here:\n   ```\n<secret>a sample</secret>\nCall: `player_roll` with stat \"a sample\"\n   ```\nDone.": "Here:\n   ```\n<secret>a sample</secret>\nCall: `player_roll` with stat \"a sample\"\n   ```\nDone.",
	"Here:\n```\nUse ```x``` then <secret>a sample</secret>\n```\nDone.":                                  "Here:\n```\nUse ```x``` then <secret>a sample</secret>\n```\nDone.",
	// and one whose whole content is a call naming a declared tool is a leak
	"Ok:\n```json\n{\"name\": \"roll\", \"arguments\": {\"dice\": \"1d6\"}}\n```\nOn.": "Ok:\n\nOn.",
	// a fence indented by four spaces is no fence
	"Here:\n    ```\n<secret>the mark</secret>\n    ```\nDone.":               "Here:\n    ```\n\n    ```\nDone.",
	"Here:\n    ```\nCall: `player_roll` with stat \"tough\"\n    ```\nDone.": "Here:\n    ```\n    ```\nDone.",
	// a tilde fence
	"Here:\n~~~\n<secret>a sample</secret>\n~~~\nDone.":                       "Here:\n~~~\n<secret>a sample</secret>\n~~~\nDone.",
	"Here:\n~~~ `md`\nCall: `player_roll` with stat \"a sample\"\n~~~\nDone.": "Here:\n~~~ `md`\nCall: `player_roll` with stat \"a sample\"\n~~~\nDone.",
	"~~~json\n{\"name\": \"roll\", \"arguments\": {\"dice\": \"1d6\"}}\n~~~":  "",
	"~~~\n```\na sample\n```\n~~~\n<secret>the mark</secret>":                 "~~~\n```\na sample\n```\n~~~",
	"~~ not a fence\n<secret>the mark</secret>":                               "~~ not a fence",
	// a longer closing run closes it; a shorter one does not
	"````\n<secret>a sample</secret>\n```\nstill a sample\n`````\n<secret>the mark</secret>": "````\n<secret>a sample</secret>\n```\nstill a sample\n`````",
	// a closing line holds nothing but the run and trailing spaces
	"```\na sample\n``` not closed\n<secret>a sample too</secret>":  "```\na sample\n``` not closed\n<secret>a sample too</secret>",
	"```\na sample\n```  \n<secret>the mark</secret>":               "```\na sample\n```",
	"```\na sample\n  ```\nCall: `player_roll` with stat \"tough\"": "```\na sample\n  ```",
	// cutting a leaked block never makes a fence: the ``` after it was
	// mid-line when the reply was read
	"<roll>{\"dice\": \"1d6\"}</roll>```\nCall: `player_roll` with stat \"tough\"":     "```",
	"   <roll>{\"dice\": \"1d6\"}</roll> ```\nCall: `player_roll` with stat \"tough\"": "```",
	"<secret>the mark</secret>~~~\nCall: `player_roll` with stat \"tough\"\n~~~":       "~~~\n~~~",
	// backticks either side of an ask's tag are two runs, as the stream
	// reads them before the tag is known to go
	"```x```<ask>q</ask>a b<secret>the mark</secret>```x```": "```x```qa b```x```",
	"Say `<ask>``</ask> <secret>the mark</secret> ```":       "Say ``` ```",
	"``<ask>`</ask>\n<secret>the mark</secret>\n```":         "```\n\n```",
	// an unclosed fence still runs to the end: a sample
	"Here:\n```\n<secret>a sample</secret>": "Here:\n```\n<secret>a sample</secret>",
}

func TestACodeFenceIsMarkdowns(t *testing.T) {
	for text, want := range fenceCases {
		assert.NotPanics(t, func() {
			assert.Equal(t, want, loop.StripLeakedCalls(text, reviewNames), "%q", text)
		}, "%q", text)
	}
}

// The stream screens the same fences, at every chunking: nothing marked
// never goes out, and it keeps what the reply keeps.
func TestTheStreamFollowsMarkdownsFences(t *testing.T) {
	never := []string{"the mark", "1d6", "tough"}
	for text, want := range fenceCases {
		for _, size := range []int{1, 2, 3, 7, 1000} {
			got := loop.StreamThroughLeakFilter(text, reviewNames, size)
			for _, s := range never {
				assert.NotContains(t, got, s, "%q in chunks of %d", text, size)
			}
			assert.Equal(t, space(want), space(got), "%q in chunks of %d", text, size)
		}
	}
}

// A call described mid-line after an inline span: the final reply drops
// the line, the stream drops it from the tool's name (its start has
// streamed; TestTheStreamingHoldBackForDescribedCallsAndTextTags).
func TestADescribedCallAfterAnInlineSpanIsScreened(t *testing.T) {
	text := "Use ```x``` then Call: `player_roll` with stat \"tough\""
	assert.Equal(t, "", loop.StripLeakedCalls(text, reviewNames))
	for _, size := range []int{1, 2, 3, 7, 1000} {
		got := loop.StreamThroughLeakFilter(text, reviewNames, size)
		assert.NotContains(t, got, "player_roll", "chunks of %d", size)
		assert.NotContains(t, got, "tough", "chunks of %d", size)
	}
}
