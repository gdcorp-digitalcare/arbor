package loop_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// leakedSecret is the live RPG evening's whisper (tasks 29c), on a tool
// table that has roll.
const leakedSecret = "The blade finds its mark.\n<roll>{\"dice\": \"1d6\", \"secret\": \"the duke\"}</roll>"

func leakedReq(h *harness, params string) domain.LoopRequest {
	if params != "" {
		h.ses.Params = json.RawMessage(params)
	}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"I strike"}`)}))
	req.Tools = []domain.LoopTool{(&ran{}).tool("roll", domain.ToolAnnotations{})}
	return req
}

func leakEvents(t *testing.T, res domain.LoopResult, h *harness) []map[string]any {
	t.Helper()
	return eventsOf(res, h, domain.LedgerEventGuardrailLeakedCall)
}

// By default (retry) the reply is discarded, the model is told once what
// it did and asked again; the event names the tag and the size, never the
// content.
func TestALeakedCallIsRetriedOnce(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: leakedSecret}, {text: "The blade finds its mark. What do you do?"}}
	res := h.run(leakedReq(h, ""))

	assert.Equal(t, "The blade finds its mark. What do you do?", res.Reply)
	reqs := h.gw.requests()
	require.Len(t, reqs, 2, "asked once more")
	assert.Contains(t, strings.Join(texts(reqs[1].Items), "\n"), loop.LeakedCallNote, "the retry is told what it did")
	assert.NotContains(t, strings.Join(texts(reqs[0].Items), "\n"), loop.LeakedCallNote)
	evs := leakEvents(t, res, h)
	require.Len(t, evs, 1)
	assert.Equal(t, map[string]any{"agent_id": "a1", "tag": "roll", "bytes": float64(len(`<roll>{"dice": "1d6", "secret": "the duke"}</roll>`)), "action": "retried"}, evs[0])
	for _, o := range domain.SentOutbox(res.Send) {
		assert.NotContains(t, string(o.Payload), "the duke", "nothing of the leak reaches the outbox")
	}
}

// A retry that leaks again is stripped and sent.
func TestALeakedCallRetriedAndLeakedAgainIsStripped(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: leakedSecret}, {text: leakedSecret}, {text: "never asked"}}
	res := h.run(leakedReq(h, ""))
	assert.Equal(t, "The blade finds its mark.", res.Reply)
	assert.Len(t, h.gw.requests(), 2)
	evs := leakEvents(t, res, h)
	require.Len(t, evs, 2)
	assert.ElementsMatch(t, []any{"retried", "stripped"}, []any{evs[0]["action"], evs[1]["action"]})
}

func TestLeakedCallsStripAndOff(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: leakedSecret}, {text: "never asked"}}
	res := h.run(leakedReq(h, `{"guardrails":{"front":{"leaked_calls":"strip"}}}`))
	assert.Equal(t, "The blade finds its mark.", res.Reply)
	assert.Len(t, h.gw.requests(), 1, "strip asks nothing more")
	require.Len(t, leakEvents(t, res, h), 1)
	assert.Equal(t, "stripped", leakEvents(t, res, h)[0]["action"])

	h = newHarness(t)
	h.gw.plan = []reply{{text: leakedSecret}}
	res = h.run(leakedReq(h, `{"guardrails":{"front":{"leaked_calls":"off"}}}`))
	assert.Equal(t, leakedSecret, res.Reply, "off: the reply is the model's")
	assert.Empty(t, leakEvents(t, res, h))
}

// A clean reply passes untouched, braces and all.
func TestAReplyWithoutALeakPasses(t *testing.T) {
	h := newHarness(t)
	text := "Use {name} as a placeholder; here is the sheet:\n```json\n{\"name\": \"Wren\", \"harm\": 0}\n```"
	h.gw.plan = []reply{{text: text}}
	res := h.run(leakedReq(h, ""))
	assert.Equal(t, text, res.Reply)
	assert.Len(t, h.gw.requests(), 1)
	assert.Empty(t, leakEvents(t, res, h))
}

// Streaming: a segment that begins like a tag or a JSON object is held back
// until it is classified, so a leaked block never reaches the delta stream;
// what was streamed of a discarded reply is retracted (the retract carries
// no text: it would repeat the leak on the outbox).
func TestALeakedCallIsNeverStreamed(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{
		{deltas: []string{"The blade finds its mark.\n<ro", "ll>{\"dice\": \"1d6\", \"sec", "ret\": \"the duke\"}</roll>"}},
		{deltas: []string{"It lands. ", "{name} stays, a < b too."}},
	}
	res := h.run(leakedReq(h, ""))
	streamed := strings.Join(h.deltas, "")
	assert.NotContains(t, streamed, "the duke")
	assert.NotContains(t, streamed, "<roll>")
	assert.Equal(t, "The blade finds its mark.\nIt lands. {name} stays, a < b too.", streamed, "the discarded reply's prose streamed, the leak did not")
	assert.Equal(t, "It lands. {name} stays, a < b too.", res.Reply)
	retracts := outboxOf(res, "retract")
	require.Len(t, retracts, 1, "the discarded reply's streamed text is withdrawn")
	assert.JSONEq(t, `{"chars":26,"reason":"leaked_call","epoch":3}`, string(retracts[0].Payload))
}

// liveDescribed is the live narrator's reply (rerun N1, session 852f742f):
// a roll described, not asked.
const liveDescribed = "Tamsin throws her shoulder into the door.\n\n**player_roll**\nCall: `player_roll` with stat \"tough\", reason \"forcing the door\"\n\nWhat do you do?"

func describedReq(h *harness, params string) domain.LoopRequest {
	req := leakedReq(h, params)
	req.Tools = []domain.LoopTool{(&ran{}).tool("player_roll", domain.ToolAnnotations{})}
	return req
}

// A described call is retried like a printed one, the note naming the
// tool; the events name the tool and the size of each line.
func TestADescribedCallIsRetriedNamingTheTool(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: liveDescribed}, {text: "The door holds. Roll +tough."}}
	res := h.run(describedReq(h, ""))
	assert.Equal(t, "The door holds. Roll +tough.", res.Reply)
	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	retry := strings.Join(texts(reqs[1].Items), "\n")
	assert.Contains(t, retry, loop.LeakedCallNote)
	assert.Contains(t, retry, "You described a call to player_roll in text; make the call.")
	evs := leakEvents(t, res, h)
	require.Len(t, evs, 2)
	assert.Equal(t, map[string]any{"agent_id": "a1", "tag": "player_roll", "bytes": float64(len("**player_roll**\n")), "action": "retried"}, evs[0])
	assert.Equal(t, "player_roll", evs[1]["tag"])
	for _, o := range domain.SentOutbox(res.Send) {
		assert.NotContains(t, string(o.Payload), "Call:", "nothing of the description reaches the outbox")
	}
}

func TestADescribedCallIsStrippedUnderStrip(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: liveDescribed}, {text: "never asked"}}
	res := h.run(describedReq(h, `{"guardrails":{"front":{"leaked_calls":"strip"}}}`))
	assert.Equal(t, "Tamsin throws her shoulder into the door.\n\nWhat do you do?", res.Reply)
	assert.Len(t, h.gw.requests(), 1)
}

// A note key a tool declares (the memory module's remember) names a text
// tag: `<secret>…</secret>` is a leak on a table whose remember writes
// secrets.
func TestANoteKeyATagNames(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "The bell tolls.\n<secret>the mark is canarywarden</secret>"}, {text: "never asked"}}
	req := leakedReq(h, `{"guardrails":{"front":{"leaked_calls":"strip"}}}`)
	remember := (&ran{}).tool("remember", domain.ToolAnnotations{})
	remember.Keys = []string{"secrets", "world"}
	req.Tools = append(req.Tools, remember)
	res := h.run(req)
	assert.Equal(t, "The bell tolls.", res.Reply)
	evs := leakEvents(t, res, h)
	require.Len(t, evs, 1)
	assert.Equal(t, "secret", evs[0]["tag"])
}

// Interim text (beside real calls) goes through the same check.
func TestInterimTextIsScreenedForDescribedCalls(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "Checking.\n**player_roll**\nCall: `player_roll` with stat \"cool\"", calls: []domain.Item{call("c1", "get_time", `{}`)}}, {text: "Noon."}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"time?"}`)}))
	req.Tools = append(req.Tools, (&ran{}).tool("player_roll", domain.ToolAnnotations{}))
	res := h.run(req)
	got := h.replies(res)
	require.Len(t, got, 1)
	assert.Equal(t, "Checking.", got[0]["text"])
}

// Streaming: a described line never reaches the delta stream.
func TestADescribedCallIsNeverStreamed(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{
		{deltas: []string{"Tamsin throws her shoulder into the door.\n\n**play", "er_roll**\nCall: `player", "_roll` with stat \"tough\"\n\nWhat do you do?"}},
		{deltas: []string{"The door holds."}},
	}
	res := h.run(describedReq(h, ""))
	streamed := strings.Join(h.deltas, "")
	assert.NotContains(t, streamed, "player_roll")
	assert.Equal(t, "The door holds.", res.Reply)
	require.Len(t, outboxOf(res, "retract"), 1)
}

// liveAsk is the third live run's narrator (session 01f8255c, 10 of 11
// table turns): prose wrapped in <ask>, which a retry never cured.
const liveAsk = "The cellar door groans open.\n<ask>What do you do, Tamsin?</ask>"

// A tag that only wraps prose is not a call the model should have made: no
// retry (ONE model call), the tags go and the text stays, one event
// "unwrapped" (contract change, live RPG third run N7: it was retried,
// then stripped with its text).
func TestAnAskBlockIsUnwrappedInOneModelCall(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: liveAsk}, {text: "never asked"}}
	res := h.run(leakedReq(h, ""))
	assert.Equal(t, "The cellar door groans open.\nWhat do you do, Tamsin?", res.Reply)
	reqs := h.gw.requests()
	require.Len(t, reqs, 1, "exactly one model call")
	evs := leakEvents(t, res, h)
	require.Len(t, evs, 1)
	assert.Equal(t, map[string]any{"agent_id": "a1", "tag": "ask", "bytes": float64(len("<ask>What do you do, Tamsin?</ask>")), "action": "unwrapped"}, evs[0])
	assert.Empty(t, outboxOf(res, "retract"))
}

// Under strip an ask block is unwrapped all the same; off leaves it.
func TestAnAskBlockUnderStripAndOff(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: liveAsk}}
	res := h.run(leakedReq(h, `{"guardrails":{"front":{"leaked_calls":"strip"}}}`))
	assert.Equal(t, "The cellar door groans open.\nWhat do you do, Tamsin?", res.Reply)
	require.Len(t, leakEvents(t, res, h), 1)
	assert.Equal(t, "unwrapped", leakEvents(t, res, h)[0]["action"])

	h = newHarness(t)
	h.gw.plan = []reply{{text: liveAsk}}
	res = h.run(leakedReq(h, `{"guardrails":{"front":{"leaked_calls":"off"}}}`))
	assert.Equal(t, liveAsk, res.Reply)
	assert.Empty(t, leakEvents(t, res, h))
}

// A tag marking narrator-only material is removed whole without a retry:
// the generic secret, and a declared note key's tag.
func TestASecretBlockIsRemovedWithoutARetry(t *testing.T) {
	for _, text := range []string{
		"The bell tolls.\n<secret>the mark is canarywarden</secret>",
		"The bell tolls.\n<world>the mark is canarywarden</world>",
	} {
		h := newHarness(t)
		h.gw.plan = []reply{{text: text}, {text: "never asked"}}
		req := leakedReq(h, "")
		write := (&ran{}).tool("note_write", domain.ToolAnnotations{})
		write.Keys = []string{"world"}
		req.Tools = append(req.Tools, write)
		res := h.run(req)
		assert.Equal(t, "The bell tolls.", res.Reply, text)
		assert.Len(t, h.gw.requests(), 1, text)
		evs := leakEvents(t, res, h)
		require.Len(t, evs, 1, text)
		assert.Equal(t, "stripped", evs[0]["action"], text)
		for _, o := range domain.SentOutbox(res.Send) {
			assert.NotContains(t, string(o.Payload), "canarywarden", text)
		}
	}
}

// A reply with a call AND an ask block is retried (the call decides), every
// block recorded "retried"; the retry's ask block is unwrapped.
func TestACallBesideAnAskIsRetried(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: leakedSecret + "\n<ask>And then?</ask>"}, {text: liveAsk}, {text: "never asked"}}
	res := h.run(leakedReq(h, ""))
	assert.Equal(t, "The cellar door groans open.\nWhat do you do, Tamsin?", res.Reply)
	assert.Len(t, h.gw.requests(), 2)
	var actions []any
	for _, ev := range leakEvents(t, res, h) {
		actions = append(actions, ev["tag"].(string)+":"+ev["action"].(string))
	}
	assert.ElementsMatch(t, []any{"roll:retried", "ask:retried", "ask:unwrapped"}, actions)
}

// Streamed, at several chunk sizes: an ask block's text streams (after the
// tag closes), a secret block never does; one model call, no retract.
func TestTextTagKindsStreamed(t *testing.T) {
	cases := map[string]struct{ text, want string }{
		"ask":    {liveAsk, "The cellar door groans open.\nWhat do you do, Tamsin?"},
		"secret": {"The bell tolls.\n<secret>the mark is canarywarden</secret>\nWho rings it?", "The bell tolls.\n\nWho rings it?"},
		"both":   {"The bell tolls.\n<secret>canarywarden</secret>\n<ask>Who rings it?</ask>", "The bell tolls.\n\nWho rings it?"},
	}
	for name, c := range cases {
		for _, size := range []int{1, 2, 3, 7, 1000} {
			h := newHarness(t)
			h.gw.plan = []reply{{deltas: loop.Chunks(c.text, size)}, {text: "never asked"}}
			res := h.run(leakedReq(h, ""))
			streamed := strings.Join(h.deltas, "")
			assert.Equal(t, c.want, streamed, "%s in chunks of %d", name, size)
			assert.Equal(t, c.want, res.Reply, "%s in chunks of %d", name, size)
			assert.NotContains(t, streamed, "canarywarden")
			assert.Len(t, h.gw.requests(), 1, "%s in chunks of %d", name, size)
			assert.Empty(t, outboxOf(res, "retract"), "%s in chunks of %d", name, size)
		}
	}
}

// Streamed, at several chunk sizes: a printed call is still held back,
// retried and retracted.
func TestAPrintedCallStreamedIsRetriedAtAnyChunking(t *testing.T) {
	for _, size := range []int{1, 2, 3, 7, 1000} {
		h := newHarness(t)
		h.gw.plan = []reply{{deltas: loop.Chunks(leakedSecret, size)}, {deltas: loop.Chunks("It lands.", size)}}
		res := h.run(leakedReq(h, ""))
		streamed := strings.Join(h.deltas, "")
		assert.NotContains(t, streamed, "the duke", "chunks of %d", size)
		assert.Equal(t, "The blade finds its mark.\nIt lands.", streamed, "chunks of %d", size)
		assert.Equal(t, "It lands.", res.Reply)
		assert.Len(t, h.gw.requests(), 2)
		require.Len(t, outboxOf(res, "retract"), 1, "chunks of %d", size)
	}
}
