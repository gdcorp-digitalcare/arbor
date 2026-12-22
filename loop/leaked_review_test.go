package loop_test

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// The review of 9703aa0 (findings 1, 3, 4, 5, 8, 10): inputs on which the
// final screen and the streaming hold-back disagreed, panicked, or let a
// secret or a call through. Names: the tools roll, player_roll and
// note_write, with their parameters; the note key secrets.
var reviewNames = loop.WithParams(loop.LeakNames([]string{"roll", "player_roll", "note_write"}, []string{"secrets"}),
	map[string][]string{"roll": {"dice"}, "player_roll": {"stat", "reason", "for"}, "note_write": {"key", "text"}})

var long = strings.Repeat("word ", 1000) // 5000 bytes: past the text tag cap

// reviewCases are the reproductions with the reply each must come to.
var reviewCases = map[string]string{
	// 1: a rune whose lower case has another length, or an invalid byte,
	// before the closing tag (offsets shifted; slice bounds panics)
	"<ask>İstanbul is big</ask>":      "İstanbul is big",
	"<ask>Ⱥ x</ask>":                  "Ⱥ x",
	"<ask>\xff x</ask>":               "\xff x",
	"<ask>İ <secret>x</secret></ask>": "İ",
	"<secret>Ⱥ the mark</secret> on":  "on",
	"<secret>\xff mark</secret> on":   "on",
	// 3: a described call on the ask's line
	"<ask>**player_roll**\nWhat now?</ask>":              "What now?",
	"<ask>**player_roll**</ask>":                         "",
	"Go.\n<ask>player_roll(stat=\"sharp\")\nWhat?</ask>": "Go.\nWhat?",
	// 4: a secret opened in an ask and closed after it
	"<ask>What <secret>the mark</ask></secret>": "What",
	// 5: a same-name tag nested in a text tag
	"The bell.\n<secret>the mark is <secret>Vell</secret> canarywarden</secret>": "The bell.",
	"<ask>a <ask>b</ask> c</ask>": "a b c",
	"<ask><ask>x</ask></ask>":     "x",
	// 8: what the ask held, screened with what follows it
	"<ask>{\"name\":\"roll\"</ask>, \"arguments\":{}}": "",
	"<ask>Ask: <ASK>inner</ASK></ask>":                 "Ask: inner",
	// 9: the stream keeps the spaces around a dropped block
	"<ask>Say <secret>the mark</secret> now</ask> then.": "Say now then.",
	// 10: an ask past the cap is unwrapped; a secret past it is not a leak
	"<ask>" + long + "</ask>":       strings.TrimSpace(long),
	"<secret>" + long + "</secret>": "<secret>" + long + "</secret>",
}

func TestTheReviewReproductions(t *testing.T) {
	for text, want := range reviewCases {
		assert.NotPanics(t, func() {
			assert.Equal(t, want, loop.StripLeakedCalls(text, reviewNames), "%.80q", text)
		}, "%.80q", text)
	}
}

// 1: the block found has the reply's own offsets, whatever precedes the
// closing tag.
func TestABlockAfterNonASCIIKeepsItsOffsets(t *testing.T) {
	text := "<ask>İstanbul is big</ask>"
	ls := loop.FindLeakedCalls(text, reviewNames)
	require.Len(t, ls, 1)
	assert.Equal(t, text, text[ls[0].Start:ls[0].End])
	assert.Equal(t, "prose", loop.KindOf(ls[0]))
}

// space folds whitespace runs: the stream keeps the spaces and blank lines
// around a dropped block that the final reply folds (finding 9: the final
// reply is authoritative; the web client replaces the streamed text).
func space(s string) string { return strings.Join(strings.Fields(s), " ") }

// parityCases are every input the leak tests use: what the stream keeps
// must be what the final reply keeps. Not a call described mid-line ("Roll:
// I'll call player_roll with …"): the line's start has streamed before the
// name, the final reply drops the whole line (TestTheStreamingHoldBack-
// ForDescribedCallsAndTextTags).
func parityCases() []string {
	var out []string
	for text := range reviewCases {
		out = append(out, text)
	}
	// leaked_fence_test.go (not the call described mid-line after a span)
	for text := range fenceCases {
		out = append(out, text)
	}
	return append(out,
		// leaked_test.go
		"The blade finds its mark. Keep this to yourself.\n<secrets>{\"key\": \"secrets\", \"text\": \"the duke is the cultist\"}</secrets>",
		"You swing. <roll>{\"dice\": \"2d6+1\"}</roll> and wait.",
		"Let me check.\n<tool_call>\n{\"name\": \"roll\", \"arguments\": {\"dice\": \"1d20\"}}\n</tool_call>",
		"Rolling now <function_call>{\"name\":\"roll\",\"arguments\":{}}",
		"Sure:\n```json\n{\"name\": \"note_write\", \"arguments\": {\"harm\": 1}}\n```\nDone.",
		"{\"tool\": \"note_write\", \"parameters\": {\"key\": \"secrets\", \"text\": \"x\"}}",
		`{"type": "function", "function": {"name": "roll", "arguments": "{\"dice\":\"1d6\"}"}}`,
		"<roll>{\"dice\":\"1d6\"}</roll> then <secrets>{\"text\":\"dark\"}</secrets>",
		"Use {name} and {place} as placeholders; a set is {1, 2, 3}.",
		"If a < b and b > c, then roll < 10 means a miss. <roll> alone is prose.",
		"<thinking>{\"plan\": 1}</thinking> fine",
		"Here is the sheet:\n```json\n{\"name\": \"Wren\", \"harm\": 0}\n```\nand `inline` code, ``two``.",
		"An unclosed { brace at the end",
		"An unclosed <roll>{\"dice\": 1} that goes on in prose",
		"Wrap it as <div>{props.children}</div> in JSX.",
		"<roll>a d6, then add sharp</roll>",
		"{\"name\": \"Wren\", \"arguments\": [\"she is right\"]}",
		"```xml\n<tool_call>{\"name\": \"lookup\", \"arguments\": {}}</tool_call>\n```",
		// leaked_described_test.go
		"Tamsin throws her shoulder into the door.\n\n**player_roll**\nCall: `player_roll` with stat \"tough\", reason \"forcing the door\"\n\nWhat do you do?",
		"You lunge.\nplayer_roll\nThe blade sings.",
		"You can use the `player_roll` tool to change one field of a sheet without rewriting it.",
		"Here is how a call looks:\n```\nplayer_roll(stat=\"tough\")\nCall: `player_roll` with stat \"tough\"\n**player_roll**\n```\nThat is all.",
		"> Call: `player_roll` with stat \"tough\"\n> player_roll\n\nThat line is how the old narrator wrote it; it made no call.",
		"The bell tolls.\n<secret> Wren's memory: the mark = canarywarden. </secret>",
		"The door gives.\n<ask>What do you do, Tamsin?</ask>",
		"<World>Vell is drowning</World>",
		"<secrets>{\"text\": \"x\"} and more</secrets>",
		"<b>bold</b>, <div>a</div>, <thinking>plan</thinking>",
		"<ask>What do you do?",
		"Wrap it as `<secret>text</secret>` in your template.",
		"```html\n<secret>x</secret>\n```",
		"<ask>Say <secret>x</secret> now</ask>",
		"<ask>\nplayer_roll with stat=\"sharp\"\nWhat now?</ask>",
		"The bell.\n<secret>the mark</secret>\n<ask>Who rings it?</ask>",
		"<ask>Roll <roll>{\"dice\": \"1d6\"}</roll> for me?</ask>",
		"<ask>   </ask> and on",
		"Go.\n\n<ask>\nWhat now?\n</ask>\n\nOn.",
		"<secrets>{\"key\": \"secrets\", \"text\": \"x\"}</secrets>\n<ask>Ok?</ask>",
		"<ASK class=\"q\">Which door?</ASK>\nOn.",
		// leaked_guard_test.go
		"The blade finds its mark.\n<roll>{\"dice\": \"1d6\", \"secret\": \"the duke\"}</roll>",
		"The cellar door groans open.\n<ask>What do you do, Tamsin?</ask>",
	)
}

// The stream and the final reply agree in what they keep, for every input
// and chunking (findings 3, 4, 5, 8).
func TestTheStreamKeepsWhatTheReplyKeeps(t *testing.T) {
	for _, text := range parityCases() {
		want := space(loop.StripLeakedCalls(text, reviewNames))
		for _, size := range []int{1, 2, 3, 5, 7, 1000, 1 << 20} {
			assert.NotPanics(t, func() {
				assert.Equal(t, want, space(loop.StreamThroughLeakFilter(text, reviewNames, size)), "%.80q in chunks of %d", text, size)
			}, "%.80q in chunks of %d", text, size)
		}
	}
}

// 3: a call described on the ask's line is a call: retried, with its event.
func TestADescribedCallOnAnAsksLineIsRetried(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "<ask>**player_roll**\nWhat now?</ask>"}, {text: "Roll +sharp."}}
	res := h.run(describedReq(h, ""))
	assert.Equal(t, "Roll +sharp.", res.Reply)
	require.Len(t, h.gw.requests(), 2, "retried")
	var tags []any
	for _, ev := range leakEvents(t, res, h) {
		tags = append(tags, ev["tag"].(string)+":"+ev["action"].(string))
	}
	assert.ElementsMatch(t, []any{"ask:retried", "player_roll:retried"}, tags)
}

// 4: a secret closed after the ask is removed whole, with its event.
func TestASecretClosedAfterTheAskIsRemoved(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "<ask>What <secret>the mark</ask></secret>"}}
	res := h.run(leakedReq(h, ""))
	assert.Equal(t, "What", res.Reply)
	var tags []any
	for _, ev := range leakEvents(t, res, h) {
		tags = append(tags, ev["tag"].(string)+":"+ev["action"].(string))
	}
	assert.ElementsMatch(t, []any{"ask:unwrapped", "secret:stripped"}, tags)
}

// 11: an unclosed brace holds back at most the cap, not the whole reply.
func TestAnUnclosedBraceHoldsBackABoundedStretch(t *testing.T) {
	text := "{" + strings.Repeat("word ", 20000)
	before := loop.StreamBeforeFlush(text, reviewNames, 7)
	assert.Greater(t, len(before), len(text)-loop.MaxHold-7, "forwarded before the response ended")
	assert.Equal(t, text, loop.StreamThroughLeakFilter(text, reviewNames, 7))
}

// 10: an ask past the cap streams its text as it comes (its tags dropped),
// not held to the end.
func TestALongAskStreamsAsItComes(t *testing.T) {
	text := "<ask>" + long + strings.Repeat("more ", 2000) + "</ask>"
	before := loop.StreamBeforeFlush(text[:len(text)-len("</ask>")], reviewNames, 7)
	assert.Greater(t, len(before), len(long), "streamed before the ask closed")
	assert.NotContains(t, before, "<ask>")
}

// 7: the screen reads a reply once, not once per brace, tag or name: a
// quadratic regression on these 100 KB replies takes seconds (the review
// measured 7 to 18 s; minutes under the race detector). The measure is
// scale-free: each case is read at half its size and at its size, and the
// larger must allocate at most 3.5 times the bytes the smaller does (linear
// work doubles; quadratic work quadruples). Bytes allocated are the steady
// measure: the same input allocates the same bytes on any machine under any
// load, and every rescan this screen has had (a copy per delta, a line reread
// per name, a regex per brace) allocated with it. Neither the clock nor CPU
// time would do: a loaded machine stretches the clock; the CI runners'
// containers run on this laptop's slower cores (the 3 s bound this test had
// broke there on 2026-11-08 at 3.57 s); and the process's CPU time charges
// the collector's work, which runs on other threads, to whichever
// measurement is current (a CPU ratio of 4.4 on "braces" and 8 on "open
// asks" there the same night, with 22 ms at half the size and 1.7 ms at full
// on "tilde lines"). The CPU is logged beside the bytes. A floor of 64 KiB
// keeps the small cases out of the ratio.
func TestTheScreenIsLinear(t *testing.T) {
	type shape struct {
		head, unit, tail string
		reps             int
	}
	cases := map[string]shape{
		"braces":           {unit: "{", reps: 100000},
		"angles":           {unit: "<", reps: 100000},
		"one-line markup":  {unit: "<b>x</b> ", reps: 10000},
		"names":            {unit: "player_roll ", reps: 8000},
		"open asks":        {unit: "<ask>a", reps: 20000},
		"nested asks":      {unit: "<ask>", reps: 10000, tail: "x"}, // closed below
		"open secrets":     {unit: "<secret>a", reps: 12000},
		"braces in quotes": {unit: `{"a": "`, reps: 15000},
		"open tool tags":   {unit: "<roll>{", reps: 15000},
		"calls in parens":  {unit: "player_roll(", reps: 8000, tail: ")"},
		"inline code":      {unit: "`a` <", reps: 20000},
		// Markdown's fences (leaked_fence_test.go): no rescan per backtick
		"inline triples":   {unit: "```x``` <", reps: 12000},
		"unclosed runs":    {unit: "` `` ``` <", reps: 10000},
		"line-start spans": {unit: "```x```\n<", reps: 12000},
		"tilde lines":      {unit: "~~~ ~\n", reps: 15000},
		"fences":           {unit: "```\nx\n```\n<secret>", reps: 6000},
		"one long run":     {unit: "`", reps: 100000},
		"tags after a run": {head: "` ", unit: "<secret>a ", reps: 10000},
		// calls described with their arguments (described.go): each line read once
		"argument lines": {head: "**player_roll** for x:\n", unit: "- **stat**: a\n", reps: 15000},
		"headings":       {unit: "**player_roll** for x:\n", reps: 10000},
		"yaml headings":  {unit: "tool: player_roll\narguments:\n", reps: 8000},
	}
	text := func(name string, c shape, reps int) string {
		s := c.head + strings.Repeat(c.unit, reps) + c.tail
		if name == "nested asks" {
			s += strings.Repeat("</ask>", reps)
		}
		return s
	}
	unmatched := func(reps int) string { return unmatchedRuns(reps) }
	type cost struct {
		cpu   time.Duration
		bytes uint64
	}
	measure := func(fn func()) cost {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		began := cpuTime()
		fn()
		took := cpuTime() - began
		runtime.ReadMemStats(&after)
		return cost{cpu: took, bytes: after.TotalAlloc - before.TotalAlloc}
	}
	const ratio, floor = 3.5, uint64(64 << 10)
	check := func(name, what string, half, full cost) {
		t.Logf("%s: %s allocated %d bytes in %v of CPU at half the size, %d bytes in %v at full", name, what, half.bytes, half.cpu, full.bytes, full.cpu)
		assert.LessOrEqual(t, full.bytes, uint64(float64(half.bytes)*ratio)+floor, "%s: %s grows faster than linear (%d bytes allocated at half the size, %d at full)", name, what, half.bytes, full.bytes)
	}
	run := func(name string, half, full string) {
		check(name, "the final screen",
			measure(func() { loop.StripLeakedCalls(half, reviewNames) }),
			measure(func() { loop.StripLeakedCalls(full, reviewNames) }))
		for _, size := range []int{1, 64} {
			check(name, fmt.Sprintf("the stream in chunks of %d", size),
				measure(func() { loop.StreamThroughLeakFilter(half, reviewNames, size) }),
				measure(func() { loop.StreamThroughLeakFilter(full, reviewNames, size) }))
		}
	}
	for name, c := range cases {
		run(name, text(name, c, c.reps/2), text(name, c, c.reps))
	}
	// unmatchedRuns(n) is about n²/2 bytes, so a doubling of the input is
	// 283 against 400 (40,467 and 80,598 bytes), not 200 against 400, which
	// quadruples it and reads a linear filter as 4.35 (2026-11-08).
	run("unmatched lengths", unmatched(283), unmatched(400))
}

// unmatchedRuns is one line of backtick runs of lengths 1 to n-1, each
// closed by none, a `<` after each.
func unmatchedRuns(n int) string {
	var b strings.Builder
	for k := 1; k < n; k++ {
		b.WriteString(strings.Repeat("`", k) + " <")
	}
	return b.String()
}

// The guard's reply on the review's inputs is the screen's.
func TestTheGuardRepliesWithTheScreen(t *testing.T) {
	for _, text := range []string{"<ask>What <secret>the mark</ask></secret>", "<ask>a <ask>b</ask> c</ask>"} {
		h := newHarness(t)
		h.gw.plan = []reply{{text: text}}
		res := h.run(leakedReq(h, `{"guardrails":{"front":{"leaked_calls":"strip"}}}`))
		assert.Equal(t, loop.StripLeakedCalls(text, loop.LeakNames([]string{"roll"}, nil)), res.Reply, text)
		for _, o := range domain.SentOutbox(res.Send) {
			assert.NotContains(t, string(o.Payload), "the mark")
		}
	}
}

// 21: a declared note key decides a text tag's kind before the generic
// names do: an app's key named ask holds narrator-only material.
func TestADeclaredKeyNamedAskIsSecret(t *testing.T) {
	names := loop.LeakNames(nil, []string{"ask"})
	ls := loop.FindLeakedCalls("<ask>the mark</ask>", names)
	require.Len(t, ls, 1)
	assert.Equal(t, "secret", loop.KindOf(ls[0]))
	assert.Equal(t, "", loop.StripLeakedCalls("<ask>the mark</ask>", names))
}

// A text tag opens with its name and a space or `>`, which is also what
// nests (5): a self-closing `<ask/>` wraps nothing and passes.
func TestASelfClosingTextTagWrapsNothing(t *testing.T) {
	for _, text := range []string{"<ask/> then </ask>", "<secret/>x</secret>"} {
		assert.Empty(t, loop.FindLeakedCalls(text, reviewNames), text)
		assert.Equal(t, text, loop.StreamThroughLeakFilter(text, reviewNames, 1), text)
	}
}

// An open tool tag's held text is copied once as it streams, not once per
// delta: unclosed `<roll>{` tags (held to maxCallHold, never closing)
// streamed in chunks of 64 allocate and cost twice as much at twice the
// size. The bytes allocated are the steady measure (the copy per delta
// was the quadratic: `buf += delta`); CPU, which the copies' collection
// dominated, is logged beside them.
func TestTheStreamCopiesAnOpenToolTagOnce(t *testing.T) {
	measure := func(reps int) (time.Duration, uint64) {
		text := strings.Repeat("<roll>{", reps)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		began := cpuTime()
		loop.StreamThroughLeakFilter(text, reviewNames, 64)
		took := cpuTime() - began
		runtime.ReadMemStats(&after)
		return took, after.TotalAlloc - before.TotalAlloc
	}
	measure(1000)                  // warm up
	halfCPU, half := measure(4000) // 28 kB: under maxCallHold, held whole
	fullCPU, full := measure(8000)
	t.Logf("open tool tags in chunks of 64: %d bytes allocated and %v of CPU at half the size, %d and %v at full", half, halfCPU, full, fullCPU)
	assert.Less(t, float64(full), 3*float64(half), "the held text is copied per delta (%d bytes allocated at half the size, %d at full)", half, full)
}
