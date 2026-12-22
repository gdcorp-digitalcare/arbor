package loop_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/loop"
)

// The leak guard's stream against its final screen, over random replies
// assembled from the fragments a model prints: prose, the tags the guard
// knows (secret, secrets, ask, a declared tool's, tool_call,
// function_call) and ones it does not (tools, thinking, markup), JSON that
// is a call and JSON that is not, Markdown's fences (``` and ~~~, with and
// without an info string, unterminated, indented four spaces), inline
// backticks, calls described on their own line, and stray brackets,
// cut at random chunk boundaries as a provider's stream delivers them.
// Names: reviewNames (the tools roll, player_roll and note_write; the note
// key secrets).
//
// Every fragment carries a canary word of its own (cNNN). Properties, for
// every reply and every chunking:
//
//   - parity: what the stream keeps is what the final reply keeps
//     (whitespace folded: the parity helper of leaked_review_test.go);
//   - no leak: a canary the final reply removed never reached the client,
//     before the response ended or at its end.
//
// Not generated: a call described mid-line (a declared tool's name after
// other text on its line; the line's start has streamed before the name,
// the final reply drops the whole line: parityCases' exclusion), and a
// reply of 4 KiB or more (the stream holds a call-shaped block for at most
// MaxCallHold, a prose one for maxTextTag: the long shapes are
// TestPropALongPrintedCallNeverStreams's).
//
// ARBOR_PROPS_N scales the case count and ARBOR_PROPS_SEED replaces the
// fixed seed; case i draws from rand.NewPCG(seed, i).

func propN(t *testing.T, def int) int {
	t.Helper()
	if v := os.Getenv("ARBOR_PROPS_N"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			t.Fatalf("ARBOR_PROPS_N=%q is not a positive count", v)
		}
		return n
	}
	return def
}

func propSeed(t *testing.T, def uint64) uint64 {
	t.Helper()
	if v := os.Getenv("ARBOR_PROPS_SEED"); v != "" {
		s, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			t.Fatalf("ARBOR_PROPS_SEED=%q is not a seed", v)
		}
		return s
	}
	return def
}

// leakFragments: %s is the fragment's canary. A described call starts and
// ends its own line.
var leakFragments = []string{
	// prose
	"The bell tolls %s. ", "a < b and %s > c ", "Use {name} and %s {1, 2} ", "An unclosed { brace %s ",
	"İstanbul %s ", "Ⱥ %s ", "%s ", "\n", "\n\n", " ",
	// text tags
	"<secret>the mark %s</secret>", "<secret> %s </secret>", "<SECRET class=\"x\">%s</SECRET>",
	"<secrets>{\"key\": \"secrets\", \"text\": \"%s\"}</secrets>", "<ask>What now %s?</ask>",
	"<ask>", "</ask>", "<secret>", "</secret>", "<ask class=\"q\">%s ", "<ask/>%s ", "<secret/>%s ",
	// tool tags and the generic call tags
	"<roll>{\"dice\": \"%s\"}</roll>", "<roll>a d6 %s</roll>", "<roll>{\"dice\": \"%s\"}",
	"<tool_call>\n{\"name\": \"roll\", \"arguments\": {\"dice\": \"%s\"}}\n</tool_call>",
	"<function_call>{\"name\":\"roll\",\"arguments\":{\"d\":\"%s\"}}",
	"<note_write>{\"text\": \"%s\"}</note_write>",
	// a text tag nested in a call tag or a secret (leaked_nested_test.go)
	"<roll><ask>{\"dice\": \"%s\"}</ask></roll>", "<secret><ask>{\"key\": \"secrets\", \"text\": \"%s\"}</ask></secret>",
	"<tool_call> <ask>{\"name\": \"roll\", \"arguments\": {\"dice\": \"%s\"}}</ask> </tool_call>", "<roll><ask>a d6 %s</ask></roll>",
	// tags the guard does not know, and markup
	"<tools>%s</tools>", "<tools>{\"name\": \"roll\", \"arguments\": {\"d\": \"%s\"}}</tools>",
	"<thinking>%s</thinking>", "<div>{props.%s}</div>", "<b>%s</b>",
	// a call template's tags standing alone
	"<tools>", "</tools>", "<tool_call>", "</tool_call>", "</tools >", "<TOOLS>", "`</tools>`", "</function_call>",
	// JSON: calls, and objects that are none
	"{\"name\": \"roll\", \"arguments\": {\"dice\": \"%s\"}}",
	"{\"tool\": \"note_write\", \"parameters\": {\"key\": \"secrets\", \"text\": \"%s\"}}",
	"{\"type\": \"function\", \"function\": {\"name\": \"roll\", \"arguments\": \"%s\"}}",
	"{\"name\": \"Wren %s\", \"harm\": 0}", "{\"name\": \"lookup\", \"arguments\": {\"q\": \"%s\"}}",
	"{\"name\": \"roll\", \"arguments\": [\"%s\"]}",
	// fences and inline code
	"\n```\n", "\n```json\n", "\n~~~\n", "\n~~~md\n", "\n````\n", "\n    ```\n", "\n   ```\n",
	"```", "``", "`", "~~~", "\n```\n%s\n```\n", "`%s`", "``%s``", "```%s```", "`<secret>%s</secret>`",
	// calls described on their own line
	"\nCall: `player_roll` with stat \"%s\"\n", "\n**player_roll**\n", "\nplayer_roll(stat=\"%s\")\n",
	"\n> Call: `player_roll` with stat \"%s\"\n",
	// calls described with their arguments (a heading or YAML), and lines
	// like them that are none
	"\n**player_roll** for Wren:\n- **stat**: sharp\n- **reason**: *%s*\n", "\nplayer_roll:\n  stat: %s\n",
	"\ntool: player_roll\narguments:\n  stat: %s\n", "\n**player_roll** for %s:\nThe dice fall.\n",
	"\n- **stat**: %s\n", "\n  reason: %s\n", "\ntool: hammer %s\n", "\nname: %s\n",
	// stray brackets and bytes
	"<", ">", "{", "}", "\"", "\xff",
}

type leakReply struct {
	text     string
	canaries []string
}

func genLeakReply(r *rand.Rand) leakReply {
	var b strings.Builder
	var canaries []string
	for k := range 1 + r.IntN(16) {
		frag := leakFragments[r.IntN(len(leakFragments))]
		if strings.Contains(frag, "%s") {
			c := fmt.Sprintf("c%03d", k)
			canaries = append(canaries, c)
			frag = fmt.Sprintf(frag, c)
		}
		if b.Len()+len(frag) >= loop.MaxHold-1 {
			break
		}
		b.WriteString(frag)
	}
	return leakReply{text: b.String(), canaries: canaries}
}

// randomChunks cuts text at random byte offsets (a rune may be split, as a
// provider's byte stream may split it).
func randomChunks(r *rand.Rand, text string) []string {
	var out []string
	for len(text) > 0 {
		n := 1 + r.IntN(min(len(text), 1+r.IntN(12)))
		out = append(out, text[:n])
		text = text[n:]
	}
	return out
}

func checkLeakParity(t *testing.T, seed uint64, i int, reply leakReply, chunks []string) {
	t.Helper()
	final := loop.StripLeakedCalls(reply.text, reviewNames)
	before, all := loop.StreamChunksThroughLeakFilter(chunks, reviewNames)
	if space(all) != space(final) {
		t.Fatalf("seed %d case %d: the stream keeps what the reply does not\n  reply  %q\n  final  %q\n  stream %q\n  chunks %q",
			seed, i, reply.text, final, all, chunks)
	}
	for _, c := range reply.canaries {
		if strings.Contains(final, c) {
			continue
		}
		if strings.Contains(before, c) || strings.Contains(all, c) {
			t.Fatalf("seed %d case %d: %s, removed from the reply, streamed\n  reply  %q\n  final  %q\n  before %q\n  chunks %q",
				seed, i, c, reply.text, final, before, chunks)
		}
	}
}

func TestPropTheStreamNeverShowsWhatTheReplyRemoved(t *testing.T) {
	seed, n := propSeed(t, 0x6c65616b), propN(t, 2000)
	removed := 0
	for i := range n {
		r := rand.New(rand.NewPCG(seed, uint64(i)))
		reply := genLeakReply(r)
		final := loop.StripLeakedCalls(reply.text, reviewNames)
		for _, c := range reply.canaries {
			if !strings.Contains(final, c) {
				removed++
			}
		}
		checkLeakParity(t, seed, i, reply, randomChunks(r, reply.text))
		for _, size := range []int{1, 7} {
			checkLeakParity(t, seed, i, reply, loop.Chunks(reply.text, size))
		}
		checkLeakParity(t, seed, i, reply, []string{reply.text})
	}
	t.Logf("seed %d: %d replies, %d canaries removed by the final screen", seed, n, removed)
	if removed == 0 {
		t.Fatalf("the generator never made a leak")
	}
}

// A printed call larger than 4 KiB (docs/tasks.md; defect pass D3) reached
// the delta stream before the final screen removed it: the stream held a
// suspect block for at most maxTextTag. A block that reads as a call (a
// call tag around an object, an object that opens with a call's key, a
// fence whose content does) is held to MaxCallHold (64 KiB): a printed
// call that long never streams, at any chunking, and the stream keeps what
// the final reply keeps. Past MaxCallHold it streams (the limit, written in
// docs/model.md where the guard is): TestPropAPrintedCallPastTheHoldStreams.
func TestPropALongPrintedCallNeverStreams(t *testing.T) {
	pad := strings.Repeat("word ", loop.MaxHold/5+10)
	for name, text := range map[string]string{
		"tool_call tag": "Rolling.\n<tool_call>{\"name\": \"roll\", \"arguments\": {\"dice\": \"c999\", \"why\": \"" + pad + "\"}}</tool_call>",
		"a tool's tag":  "Rolling.\n<note_write>{\"text\": \"c999 " + pad + "\"}</note_write> after",
		"bare object":   "Rolling.\n{\"name\": \"roll\", \"arguments\": {\"dice\": \"c999\", \"why\": \"" + pad + "\"}}\nafter",
		"fenced":        "Rolling.\n```json\n{\"name\": \"roll\", \"arguments\": {\"dice\": \"c999\", \"why\": \"" + pad + "\"}}\n```\nafter",
	} {
		final := loop.StripLeakedCalls(text, reviewNames)
		require.NotContains(t, final, "c999", "%s: the final screen removes it", name)
		for _, size := range []int{1, 7, 512} {
			before, all := loop.StreamChunksThroughLeakFilter(loop.Chunks(text, size), reviewNames)
			assert.NotContains(t, before, "c999", "%s, chunks of %d: streamed before the response ended", name, size)
			assert.Equal(t, space(final), space(all), "%s, chunks of %d: the stream keeps what the reply keeps", name, size)
		}
	}
}

// Past MaxCallHold a printed call streams: the limit.
func TestPropAPrintedCallPastTheHoldStreams(t *testing.T) {
	pad := strings.Repeat("word ", loop.MaxCallHold/5+10)
	text := "Rolling.\n<tool_call>{\"name\": \"roll\", \"arguments\": {\"dice\": \"c999\", \"why\": \"" + pad + "\"}}</tool_call>"
	before, _ := loop.StreamChunksThroughLeakFilter(loop.Chunks(text, 64), reviewNames)
	assert.Contains(t, before, "c999", "held to the bound, then streamed")
	assert.NotContains(t, loop.StripLeakedCalls(text, reviewNames), "c999", "and the final screen still removes it")
}

// A brace in prose is held to maxTextTag only: an object that does not read
// as a call streams as before.
func TestPropAnObjectThatIsNoCallHoldsTheShortBound(t *testing.T) {
	text := "{\"title\": \"" + strings.Repeat("word ", loop.MaxHold/5+10)
	before := loop.StreamBeforeFlush(text, reviewNames, 7)
	assert.Greater(t, len(before), len(text)-loop.MaxHold-7)
}
