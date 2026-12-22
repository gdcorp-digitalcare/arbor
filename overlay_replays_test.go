package arbor_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// Two replays forked from one build with different tool overlays each offer
// the model their own tool (model.md §2.12 "An overlay"): the description
// and the parameters' schema the overlay gives, never the other replay's,
// even after the other ran (the pinned-definition cache is keyed by the
// build, the overlay is the pin's); the handler is the build's (its result
// reaches the model) and nothing blocks the overlaid tool.
func TestTwoReplaysOfOneBuildEachRunTheirOwnToolOverlay(t *testing.T) {
	l := &lookupThenSay{}
	n, _, sid, at := variantsNode(t, l)
	svc := arbortest.Caller{Identity: arbortest.Service}
	front := ""
	for _, e := range n.Ledger(sid).Entries {
		if e.Entry == "outbox" && e.Kind == "reply" {
			front = e.FromAgent
		}
	}
	require.NotEmpty(t, front)
	jsonString := func(s string) json.RawMessage {
		raw, err := json.Marshal(s)
		require.NoError(t, err)
		return raw
	}
	paramsA := json.RawMessage(`{"type":"object","properties":{"order":{"type":"string","description":"an order number"}}}`)
	paramsB := json.RawMessage(`{"type":"object","properties":{"order":{"type":"string","description":"a product's sku"}}}`)
	fork := func(marker, desc string, params json.RawMessage) usecase.ForkSessionResult {
		t.Helper()
		var schema struct {
			Properties struct {
				Order struct {
					Description string `json:"description"`
				} `json:"order"`
			} `json:"properties"`
		}
		require.NoError(t, json.Unmarshal(params, &schema))
		res, err := arbortest.CallAs(svc.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at, Replay: true,
			Overlay: domain.Overlay{"prompt.style": domain.InlinePrompt(marker).Raw(), "tool.lookup.description": jsonString(desc),
				"tool.lookup.params.order.description": jsonString(schema.Properties.Order.Description)}})
		require.NoError(t, err)
		return res
	}
	a := fork("Variant A.", "Looks an order up, A.", paramsA)
	b := fork("Variant B.", "Finds a product, B.", paramsB)
	talk := func(f usecase.ForkSessionResult, replies int) usecase.ReadLedgerResult {
		t.Helper()
		agent := f.Agents[front]
		n.Say(f.Session.ID, "front", "again", svc)
		return n.WaitLedger(f.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, agent)) == replies })
	}
	ra := talk(a, 2)
	rb := talk(b, 2)
	ra2 := talk(a, 3)

	check := func(marker, desc string, params json.RawMessage, r usecase.ReadLedgerResult) {
		t.Helper()
		reqs := l.of(marker)
		require.NotEmpty(t, reqs, marker)
		for _, req := range reqs {
			tl := toolOf(t, req, "lookup")
			assert.Equal(t, desc, tl.Description, "%s: its own description", marker)
			assert.JSONEq(t, string(params), string(tl.Parameters), "%s: its own parameters", marker)
		}
		answered := false
		for _, req := range reqs {
			if scripted.CalledSinceUser(req, "lookup") {
				items, _ := json.Marshal(req.Items)
				answered = answered || strings.Contains(string(items), `ok`)
			}
		}
		assert.True(t, answered, "%s: the build's handler answered the overlaid tool", marker)
		for _, e := range r.Entries {
			assert.NotEqual(t, domain.LedgerEventGuardrailBlock, e.Kind, "%s: nothing blocks the overlaid tool:\n%s", marker, arbortest.Dump(r))
		}
	}
	check("Variant A.", "Looks an order up, A.", paramsA, ra)
	check("Variant B.", "Finds a product, B.", paramsB, rb)
	check("Variant A.", "Looks an order up, A.", paramsA, ra2)
	for _, req := range l.of("Be warm.") {
		assert.Equal(t, "Looks an order up.", toolOf(t, req, "lookup").Description, "the origin keeps the build's tool")
	}
}
