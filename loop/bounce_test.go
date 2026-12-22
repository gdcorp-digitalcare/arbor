package loop_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// A bounce (domain.KindUndeliverable) reads as one plain sentence naming
// who did not get the message and that it is closed for good, then the
// message as sent. A reason the loop does not know is named as it is
// (reasons are an open set).
func TestABounceReadsAsWhoDidNotGetTheMessage(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "noted"}, {text: "noted"}}
	bounce := domain.BounceOf(domain.Message{ID: "a1:1:1:0", SessionID: "s1", FromAgent: "a1", ToAgent: "id-1", Kind: domain.KindPeerMsg,
		Payload: json.RawMessage(`{"text":"focus on DNS"}`)}, domain.Agent{ID: "id-1", DefinitionURN: "care:researcher:1"}, domain.UndeliverableClosed, t0)
	bounce.Seq = 9
	h.run(h.request(h.turn([]domain.Message{bounce})))
	req := h.gw.requests()[len(h.gw.requests())-1]
	assert.Equal(t, "[undeliverable] Your message to researcher id-1 was not delivered: it has closed and will not come back, so it will never read it. The message (peer_msg) was: focus on DNS",
		req.Items[len(req.Items)-1].Text())

	other, _ := json.Marshal(domain.Undeliverable{Reason: "full", To: domain.UndeliverableTo{ID: "id-2"}, ID: "m", Kind: "note", Payload: json.RawMessage(`{"n":1}`)})
	h.run(h.request(h.turn([]domain.Message{{ID: "u2", SessionID: "s1", ToAgent: "a1", FromAgent: "id-2", Kind: domain.KindUndeliverable, Seq: 10,
		Payload: other, DeliverAt: t0, CreatedAt: t0}})))
	req = h.gw.requests()[len(h.gw.requests())-1]
	assert.Equal(t, `[undeliverable] Your message to id-2 was not delivered: it did not take it (full). The message (note) was: {"n":1}`,
		req.Items[len(req.Items)-1].Text())
}
