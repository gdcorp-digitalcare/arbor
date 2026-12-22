package loop_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/loop"
)

// A tool call described in prose instead of made (live RPG rerun N1,
// session 852f742f pos 947, 1002, 1009, 1032: the narrator wrote
// "**player_roll**" on its own line and "Call: `player_roll` with stat
// "tough", reason …", and no roll was asked). A declared tool's name counts
// only when it is unmistakably an identifier (it holds _ or .) and stands
// where a call would: a line of its own (bare, in backticks or bold), at the
// head of a line followed by its arguments in parentheses, after "Call:",
// or followed by "call:" or "with" and arguments. The whole line is the
// leaked block.
func TestDescribedCallsAreFound(t *testing.T) {
	names := loop.LeakNames([]string{"player_roll", "artifact_patch", "billing.charge", "read", "search", "roll", "recall", "remember"}, nil)
	found := func(text string) []string {
		var out []string
		for _, l := range loop.FindLeakedCalls(text, names) {
			out = append(out, l.Name+":"+text[l.Start:l.End])
		}
		return out
	}
	cases := map[string]struct {
		text string
		want []string
	}{
		"the live narrator": {
			"Tamsin throws her shoulder into the door.\n\n**player_roll**\nCall: `player_roll` with stat \"tough\", reason \"forcing the door\"\n\nWhat do you do?",
			[]string{"player_roll:**player_roll**\n", "player_roll:Call: `player_roll` with stat \"tough\", reason \"forcing the door\"\n"}},
		"a bare identifier on its own line": {
			"You lunge.\nplayer_roll\nThe blade sings.",
			[]string{"player_roll:player_roll\n"}},
		"an identifier in backticks on its own line": {
			"You lunge.\n`artifact_patch`:\nThe sheet changes.",
			[]string{"artifact_patch:`artifact_patch`:\n"}},
		"a call with its arguments at the head of a line": {
			"Let me charge that.\nbilling.charge(amount=20, currency=\"EUR\")\nDone.",
			[]string{"billing.charge:billing.charge(amount=20, currency=\"EUR\")\n"}},
		"a JSON-argument call in backticks": {
			"`player_roll({\"stat\": \"sharp\"})`",
			[]string{"player_roll:`player_roll({\"stat\": \"sharp\"})`"}},
		"a call with arguments mid-sentence": {
			"Roll for it: I'll call player_roll with stat=\"cool\" now.",
			[]string{"player_roll:Roll for it: I'll call player_roll with stat=\"cool\" now."}},
		"bold Call: label": {
			"**Call:** `artifact_patch` on sheet/wren",
			[]string{"artifact_patch:**Call:** `artifact_patch` on sheet/wren"}},
		"followed by call:": {
			"player_roll call: stat tough",
			[]string{"player_roll:player_roll call: stat tough"}},

		// what must pass untouched
		"a coding answer naming the tool": {
			"You can use the `artifact_patch` tool to change one field of a sheet without rewriting it.", nil},
		"the tool named in a sentence": {
			"The player_roll tool asks a player to roll; the narrator never rolls for them.", nil},
		"call in prose, imperative": {
			"Call `artifact_patch` to apply the change, then read the sheet back.", nil},
		"with and no arguments": {
			"Use `artifact_patch` with a JSON merge patch when only one field changes.", nil},
		"a code fence": {
			"Here is how a call looks:\n```\nplayer_roll(stat=\"tough\")\nCall: `player_roll` with stat \"tough\"\n**player_roll**\n```\nThat is all.", nil},
		"a quoted user message": {
			"> Call: `player_roll` with stat \"tough\"\n> player_roll\n\nThat line is how the old narrator wrote it; it made no call.", nil},
		"a quote inside a sentence": {
			"You wrote \"Call: player_roll with stat=tough\", but only the narrator asks for rolls.", nil},
		"documentation: a heading, a list, a table": {
			"## `artifact_patch`\n\nPatches an artifact.\n\n- `artifact_patch`: patches an artifact\n- `player_roll`: asks a player to roll\n\n| tool | does |\n|---|---|\n| `billing.charge` | charges |", nil},
		"ordinary words that are tool names": {
			"Let me read the sheet and roll for you; I'll remember that, and recall it.\n**roll**\nread\nCall: `search` with query \"the duke\"", nil},
		"an undeclared identifier": {
			"**get_weather**\nCall: `get_weather` with city \"Oslo\"", nil},
		"an identifier inside a longer one": {
			"player_roll_v2\nmy.player_roll(stat=1)", nil},
		"empty parentheses in prose": {
			"`artifact_patch()` is idempotent.", nil},
	}
	for name, c := range cases {
		assert.Equal(t, c.want, found(c.text), name)
	}
}

func TestStrippingADescribedCallRemovesItsLines(t *testing.T) {
	names := loop.LeakNames([]string{"player_roll"}, nil)
	text := "Tamsin throws her shoulder into the door.\n\n**player_roll**\nCall: `player_roll` with stat \"tough\", reason \"forcing the door\"\n\nWhat do you do?"
	assert.Equal(t, "Tamsin throws her shoulder into the door.\n\nWhat do you do?", loop.StripLeakedCalls(text, names))
}

// Tags wrapping text (the live runs: `<secret>…</secret>`, `<ask>…</ask>`):
// a tag named for a declared note key (or its singular or plural) or the
// generic ask, secret and secrets is a leaked block wrapping prose as well
// as JSON, when it is closed. Ordinary markup stays.
func TestTextTagsAreFound(t *testing.T) {
	names := loop.LeakNames([]string{"roll"}, []string{"secrets", "world", "title"})
	found := func(text string) []string {
		var out []string
		for _, l := range loop.FindLeakedCalls(text, names) {
			out = append(out, l.Name+":"+text[l.Start:l.End])
		}
		return out
	}
	cases := map[string]struct {
		text string
		want []string
	}{
		"the live whisper":          {"The bell tolls.\n<secret> Wren's memory: the mark = canarywarden. </secret>", []string{"secret:<secret> Wren's memory: the mark = canarywarden. </secret>"}},
		"the live ask":              {"The door gives.\n<ask>What do you do, Tamsin?</ask>", []string{"ask:<ask>What do you do, Tamsin?</ask>"}},
		"secrets, generic":          {"<secrets>the duke</secrets> and on", []string{"secrets:<secrets>the duke</secrets>"}},
		"a key's plural":            {"<worlds>Vell</worlds>", []string{"worlds:<worlds>Vell</worlds>"}},
		"a key, any case":           {"<World>Vell is drowning</World>", []string{"World:<World>Vell is drowning</World>"}},
		"a key wrapping JSON+prose": {"<secrets>{\"text\": \"x\"} and more</secrets>", []string{"secrets:<secrets>{\"text\": \"x\"} and more</secrets>"}},

		"ordinary markup":             {"<b>bold</b>, <div>a</div>, <thinking>plan</thinking>", nil},
		"a key that is an html tag":   {"<title>My page</title>", nil},
		"unclosed":                    {"<ask>What do you do?", nil},
		"a tag in inline code":        {"Wrap it as `<secret>text</secret>` in your template.", nil},
		"a tag in a fence":            {"```html\n<secret>x</secret>\n```", nil},
		"a tag naming nothing":        {"<aside>a note</aside>", nil},
		"an undeclared key's variant": {"<scene>The tavern</scene>", nil},
	}
	for name, c := range cases {
		assert.Equal(t, c.want, found(c.text), name)
	}
}

// Each leaked block is of one kind, which decides what the guard does with
// it (live RPG third run N7): a call the model should have made (a tag or
// object carrying a tool's arguments, a described call) is retried, then
// stripped; a tag wrapping prose that is not secret (ask) is unwrapped, its
// text kept; a tag marking narrator-only material (secret, secrets, a
// declared note key, its singular or plural) is removed whole.
func TestLeakKinds(t *testing.T) {
	names := loop.LeakNames([]string{"roll", "player_roll"}, []string{"secrets", "world"})
	kinds := func(text string) []string {
		var out []string
		for _, l := range loop.FindLeakedCalls(text, names) {
			out = append(out, l.Name+":"+loop.KindOf(l))
		}
		return out
	}
	cases := map[string]struct {
		text string
		want []string
	}{
		"a tool's tag wrapping JSON":  {"<roll>{\"dice\": \"1d6\"}</roll>", []string{"roll:call"}},
		"a key's tag wrapping JSON":   {"<secrets>{\"key\": \"secrets\", \"text\": \"x\"}</secrets>", []string{"secrets:call"}},
		"a bare named call":           {"{\"name\": \"roll\", \"arguments\": {}}", []string{"roll:call"}},
		"a described call":            {"Call: `player_roll` with stat \"tough\"", []string{"player_roll:call"}},
		"ask":                         {"<ask>What do you do?</ask>", []string{"ask:prose"}},
		"ask, any case":               {"<Ask>What do you do?</Ask>", []string{"Ask:prose"}},
		"secret":                      {"<secret>the mark</secret>", []string{"secret:secret"}},
		"secrets wrapping prose":      {"<secrets>the duke</secrets>", []string{"secrets:secret"}},
		"a declared key":              {"<world>Vell drowns</world>", []string{"world:secret"}},
		"a declared key's plural":     {"<worlds>Vell drowns</worlds>", []string{"worlds:secret"}},
		"a key wrapping JSON + prose": {"<world>{\"a\": 1} and more</world>", []string{"world:secret"}},
		"a secret inside an ask":      {"<ask>Say <secret>x</secret> now</ask>", []string{"ask:prose", "secret:secret"}},
		"a described call inside an ask": {
			"<ask>\nplayer_roll with stat=\"sharp\"\nWhat now?</ask>", []string{"ask:prose", "player_roll:call"}},
	}
	for name, c := range cases {
		assert.Equal(t, c.want, kinds(c.text), name)
	}
}

// Stripping unwraps a prose tag (its text stays), removes a secret block
// and a call whole.
func TestStrippingUnwrapsAProseTag(t *testing.T) {
	names := loop.LeakNames([]string{"roll"}, []string{"secrets"})
	cases := map[string]string{
		"The door gives.\n<ask>What do you do, Tamsin?</ask>":                        "The door gives.\nWhat do you do, Tamsin?",
		"The door gives. <ask>What do you do?</ask> Quick.":                          "The door gives. What do you do? Quick.",
		"The bell.\n<secret>the mark</secret>\n<ask>Who rings it?</ask>":             "The bell.\n\nWho rings it?",
		"<ask>Say <secret>the mark</secret> now</ask>":                               "Say now",
		"<ask>Roll <roll>{\"dice\": \"1d6\"}</roll> for me?</ask>":                   "Roll for me?",
		"<ask>   </ask> and on":                                                      "<ask>   </ask> and on",
		"Go.\n\n<ask>\nWhat now?\n</ask>\n\nOn.":                                     "Go.\n\nWhat now?\n\nOn.",
		"<secrets>{\"key\": \"secrets\", \"text\": \"x\"}</secrets>\n<ask>Ok?</ask>": "Ok?",
	}
	for text, want := range cases {
		assert.Equal(t, want, loop.StripLeakedCalls(text, names), text)
	}
}

// The hold-back keeps described calls and text tags off the stream too,
// whatever the chunking, and forwards every byte of a clean reply.
func TestTheStreamingHoldBackForDescribedCallsAndTextTags(t *testing.T) {
	names := loop.LeakNames([]string{"player_roll", "artifact_patch", "read"}, []string{"secrets"})
	clean := []string{
		"You can use the `artifact_patch` tool to change one field.",
		"The player_roll tool asks a player to roll. play on, players.",
		"**Bold** opening and `code` and a * bullet\n* item\nCall `artifact_patch` to apply it.",
		"```\nplayer_roll(stat=\"tough\")\n```\nafter the fence",
		"> Call: `player_roll` with stat \"tough\"\nquoted",
		"Wrap it as `<secret>text</secret>` here, <b>bold</b>.",
		"<ask>unclosed at the end",
		"ends with player_roll",
		"read it",
	}
	for _, text := range clean {
		for _, size := range []int{1, 2, 3, 7, 1000} {
			assert.Equal(t, text, loop.StreamThroughLeakFilter(text, names, size), "%q in chunks of %d", text, size)
		}
	}
	// contract change (live RPG third run N7): an ask block is unwrapped,
	// its text streamed, not dropped. The stream keeps the spaces and blank
	// lines around a dropped block ("Say  now then.") that the final reply
	// folds ("Say now then."): the final reply is authoritative and the
	// client replaces the streamed text with it (model.md §Streaming), so
	// only what is kept must agree (TestTheStreamKeepsWhatTheReplyKeeps).
	leaky := map[string]string{
		"The door.\n\n**player_roll**\nCall: `player_roll` with stat \"tough\"\n\nWhat do you do?": "The door.\n\n\nWhat do you do?",
		"The bell.\n<secret>the mark</secret>\nOn.":                                                "The bell.\n\nOn.",
		"Go.\n<ask>What now?</ask>":                                                                "Go.\nWhat now?",
		"Roll: I'll call player_roll with stat=\"cool\" now.\nNext.":                               "Roll: I'll call \nNext.",
		"<ask>Say <secret>the mark</secret> now</ask> then.":                                       "Say  now then.",
		"<ASK class=\"q\">Which door?</ASK>\nOn.":                                                  "Which door?\nOn.",
		"Go.\n<ask>\nplayer_roll with stat=\"sharp\"\nWhat now?</ask>":                             "Go.\n\nWhat now?",
	}
	for text, want := range leaky {
		for _, size := range []int{1, 2, 5, 1000} {
			got := loop.StreamThroughLeakFilter(text, names, size)
			assert.Equal(t, want, got, "%q in chunks of %d", text, size)
		}
	}
}
