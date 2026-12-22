package loop_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// The live RPG third run, N7 (docs/2026-10-05-report-live-rpg-kernel-third.md, session
// 63b984e8 pos 1364; defect pass D3): a call described as a bold heading
// over its arguments reached both players, with no guard event.
const liveArgsHeading = "The ledger's glow flares.\n\n**player_roll** for Wren:\n- **stat**: sharp\n- **reason**: *to snatch the ledger from the creature before it drags it into the water*\n- **for**: Wren\n\nWhat now?"

// A call described with its arguments (described.go: argHeading, argLine):
// a heading naming a declared identifier tool, or the YAML shapes, over
// lines naming the tool's parameters, is a leak, the heading and its
// argument lines removed; a heading over no argument, an argument line on
// its own, a heading naming no tool and a fenced sample are prose. The
// stream drops what the reply drops, at any chunking, and streams nothing
// of it.
func TestACallDescribedWithItsArgumentsIsFound(t *testing.T) {
	cases := map[string]string{
		liveArgsHeading: "The ledger's glow flares.\n\nWhat now?",
		"Rolling.\nplayer_roll:\n  stat: sharp\n  reason: the door\nThen it gives.": "Rolling.\nThen it gives.",
		"Rolling.\n`player_roll`:\n  - stat: sharp\n\nThen it gives.":               "Rolling.\n\nThen it gives.",
		"tool: player_roll\narguments:\n  stat: sharp\n  reason: the door\n":        "",
		"Rolling.\nname: player_roll\nparameters:\n  stat: \"sharp\"\nDone.":        "Rolling.\nDone.",
		"**player_roll:** for Wren\n- **stat:** sharp\nDone.":                       "**player_roll:** for Wren\n- **stat:** sharp\nDone.", // no colon at the heading's end: prose
		"**player_roll** for Wren:\n- **stat:** sharp\nDone.":                       "Done.",
		"**player_roll** for Wren:\nThe dice fall.":                                 "**player_roll** for Wren:\nThe dice fall.",
		"Your stats:\n- **stat**: sharp":                                            "Your stats:\n- **stat**: sharp",
		"**Wren** for the ledger:\n- **stat**: sharp":                               "**Wren** for the ledger:\n- **stat**: sharp",
		"**player_roll** for Wren:\n- **mood**: grim":                               "**player_roll** for Wren:\n- **mood**: grim", // not one of its parameters
		"tool: hammer\narguments:\n  stat: sharp":                                   "tool: hammer\narguments:\n  stat: sharp",
		"```\nplayer_roll:\n  stat: sharp\n```":                                     "```\nplayer_roll:\n  stat: sharp\n```",
		"**player_roll** for Wren:\n```\nstat: sharp\n```":                          "**player_roll** for Wren:\n```\nstat: sharp\n```",
		"**player_roll**\n- **stat**: sharp\n- **reason**: the door\n\nThen.":       "Then.", // a described call takes its arguments with it
		"> **player_roll** for Wren:\n> - **stat**: sharp":                          "> **player_roll** for Wren:\n> - **stat**: sharp",
	}
	for text, want := range cases {
		got := loop.StripLeakedCalls(text, reviewNames)
		assert.Equal(t, want, got, "%q", text)
		for _, size := range []int{1, 3, 7, 64, len(text) + 1} {
			before, all := loop.StreamChunksThroughLeakFilter(loop.Chunks(text, size), reviewNames)
			assert.Equal(t, space(want), space(all), "%q in chunks of %d: the stream keeps what the reply keeps", text, size)
			if want != text {
				for _, gone := range []string{"stat", "snatch"} {
					if strings.Contains(text, gone) && !strings.Contains(want, gone) {
						assert.NotContains(t, before, gone, "%q in chunks of %d: streamed", text, size)
					}
				}
			}
		}
	}
}

// The guard retries the live reply, naming the tool, and strips it under
// strip: the heading and every argument line, with a guardrail_leaked_call
// event for the block. The tool's parameters are read from its schema.
func TestTheGuardCatchesACallDescribedWithItsArguments(t *testing.T) {
	roll := domain.LoopTool{Name: "player_roll", Parameters: json.RawMessage(`{"type":"object","properties":{"stat":{"type":"string"},"reason":{"type":"string"},"for":{"type":"string"}}}`),
		Call: func(_ context.Context, _ domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{}`), nil
		}}

	h := newHarness(t)
	h.gw.plan = []reply{{text: liveArgsHeading}, {text: "Wren lunges. Roll +sharp."}}
	req := leakedReq(h, "")
	req.Tools = []domain.LoopTool{roll}
	res := h.run(req)
	assert.Equal(t, "Wren lunges. Roll +sharp.", res.Reply)
	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	assert.Contains(t, strings.Join(texts(reqs[1].Items), "\n"), "You described a call to player_roll in text; make the call.")
	evs := leakEvents(t, res, h)
	require.NotEmpty(t, evs)
	assert.Equal(t, "player_roll", evs[0]["tag"])
	assert.Equal(t, "retried", evs[0]["action"])

	h = newHarness(t)
	h.gw.plan = []reply{{text: liveArgsHeading}}
	req = leakedReq(h, `{"guardrails":{"front":{"leaked_calls":"strip"}}}`)
	req.Tools = []domain.LoopTool{roll}
	res = h.run(req)
	assert.Equal(t, "The ledger's glow flares.\n\nWhat now?", res.Reply)
}

// N7 (c): an interim reply ended in a stray `<tools>` tag. A call
// template's tag standing alone (`<tools>`, `</tool_call>`, wrapping no
// call) is removed, never retried; `<tools>` around a call is the call; in
// inline code it is text.
func TestAStrayCallTemplateTagIsRemoved(t *testing.T) {
	cases := map[string]string{
		"Wren's sheet isn't pinned.\n<tools>":                           "Wren's sheet isn't pinned.",
		"The door opens.</tool_call>":                                   "The door opens.",
		"<tools>The door opens.</tools >":                               "The door opens.",
		"A <TOOLS> tag":                                                 "A tag",
		"Write `<tools>` in the template.":                              "Write `<tools>` in the template.",
		`<tools>{"name": "roll", "arguments": {"dice": "1d6"}}</tools>`: "",
		"a <toolset> and </tool> are no template's":                     "a <toolset> and </tool> are no template's",
	}
	for text, want := range cases {
		assert.Equal(t, want, loop.StripLeakedCalls(text, reviewNames), "%q", text)
		for _, size := range []int{1, 3, 64} {
			_, all := loop.StreamChunksThroughLeakFilter(loop.Chunks(text, size), reviewNames)
			assert.Equal(t, space(want), space(all), "%q in chunks of %d", text, size)
		}
	}

	h := newHarness(t)
	h.gw.plan = []reply{{text: "The door opens.\n<tools>"}}
	res := h.run(leakedReq(h, ""))
	assert.Equal(t, "The door opens.", res.Reply)
	assert.Len(t, h.gw.requests(), 1, "a stray tag is never worth a retry")
	evs := leakEvents(t, res, h)
	require.Len(t, evs, 1)
	assert.Equal(t, map[string]any{"agent_id": "a1", "tag": "tools", "bytes": float64(len("<tools>")), "action": "stripped"}, evs[0])

	h = newHarness(t)
	h.gw.plan = []reply{{text: "Wren's sheet isn't pinned.\n<tools>", calls: []domain.Item{call("c1", "roll", `{}`)}}, {text: "Rolled."}}
	res = h.run(leakedReq(h, ""))
	assert.Equal(t, []map[string]any{{"text": "Wren's sheet isn't pinned.", "interim": true}}, h.replies(res), "the interim reply loses it too")
}
