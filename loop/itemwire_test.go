package loop_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// The turn marshals the request's items once for the digest and the exchange
// record and reuses the bytes on its later calls (itemWire); what is recorded
// is what marshalling every item for each of them records: the exchange
// bytes equal the reference request view of the request the gateway was
// handed, and the digest's context hash the reference hash, over a turn of
// several calls with tool results, a fold before them and a batch of two
// user messages.
func TestTheMemoOfItemsJSONRecordsWhatMarshallingEachTimeDoes(t *testing.T) {
	sink := &exchanges{}
	h := newHarness(t, func(c *loop.Config) {
		c.Window = 4
		c.Artifacts = memory.NewArtifactStore()
		c.Exchanges = sink
	})
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	for i := 1; i <= 5; i++ {
		h.commit(turnRow(i), true)
	}
	h.gw.plan = []reply{{text: "Earlier: five questions."}, {calls: []domain.Item{call("c1", "echo", `{"text":"one"}`)}},
		{calls: []domain.Item{call("c2", "echo", `{"text":"two"}`), call("c3", "echo", `{"text":"three"}`)}}, {text: "done"}}
	h.run(h.request(h.turn([]domain.Message{
		h.msg(9, domain.KindUserMsg, `{"text":"q6"}`),
		h.msg(10, domain.KindUserMsg, `{"text":"and q7"}`),
	})))
	require.NotNil(t, h.lastCompaction(), "the fold ran")

	reqs := h.gw.requests()
	require.Len(t, sink.got, len(reqs))
	require.GreaterOrEqual(t, len(reqs), 4)
	for i, x := range sink.got {
		assert.Equal(t, string(loop.RequestView(reqs[i], 0)), string(x.Request), "exchange %d", i)
	}
	var hashes, want []string
	for _, c := range h.checkpoints {
		if c.digest != nil && c.digest.ContextHash != "" {
			hashes = append(hashes, c.digest.ContextHash)
		}
	}
	for _, rq := range reqs {
		want = append(want, loop.ContextHashOf(rq))
	}
	assert.Equal(t, want, hashes)
	assert.GreaterOrEqual(t, len(hashes), 4)
}

// Nothing carries from one call to the next: each call marshals its own
// items, whatever changed in them (an item moved, one changed in place at any
// depth), and only the slice it was given is looked up.
func TestTheMemoServesOnlyTheRequestItWasMadeFor(t *testing.T) {
	var w loop.ItemWire
	a, b := domain.UserText("a"), domain.UserText("b")
	parts := domain.Item{Type: domain.ItemMessage, Role: domain.RoleUser,
		Content: domain.Content{Parts: []domain.Part{{Type: domain.PartInputText, Text: "one"}}}}
	extra := domain.Item{Type: "future", Extra: map[string]json.RawMessage{"k": json.RawMessage(`1`)}}
	meta := domain.UserText("m")
	meta.Arbor = &domain.ItemMeta{Kind: "user_msg", Seq: 1}
	items := []domain.Item{a, b, parts, extra, meta}
	same := func(items []domain.Item) {
		t.Helper()
		raws := w.Marshal(items)
		require.Len(t, raws, len(items))
		for i := range items {
			assert.Equal(t, string(mustJSONT(t, items[i])), string(raws[i]), "item %d", i)
		}
	}
	same(items)
	assert.NotNil(t, w.Lookup(items), "the slice it was given")
	assert.Nil(t, w.Lookup(append([]domain.Item(nil), items...)), "another slice with the same items is marshalled by the caller")
	assert.Nil(t, w.Lookup(items[:2]), "and a shorter one")
	items[2].Content.Parts[0].Text = "two" // changed in place, at depth, between two calls
	items[3].Extra["k"] = json.RawMessage(`2`)
	items[4].Arbor.Seq = 2
	items[0], items[1] = items[1], items[0]
	same(items)
	same(items[:1])
	same(nil)
	assert.Nil(t, w.Lookup(nil))
}
