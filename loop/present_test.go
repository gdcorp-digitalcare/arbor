package loop

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// A delivery reaches the loop as the entry itself; the loop reads it as it
// read a message before bindings (docs/2026-10-04-design-agent.md 3d).
func TestTheLoopPresentsADelivery(t *testing.T) {
	tap := domain.Message{Seq: 4, FromAgent: "r", Kind: "reply", Payload: json.RawMessage(`{"text":"hi"}`),
		Via: &domain.Delivery{Binding: "b", Made: domain.MadeByDefinition, Entry: domain.BoundOutbox, Pos: 7, Depth: 1, SourceURN: "app:table:1"}}
	p := present(tap)
	assert.Equal(t, domain.KindWiretap, p.Kind)
	assert.Equal(t, int64(4), p.Seq)
	assert.JSONEq(t, `{"source":"r","source_urn":"app:table:1","depth":1,"direction":"out","kind":"reply","pos":7,"payload":{"text":"hi"}}`, string(p.Payload))
	assert.Equal(t, p, present(p), "presenting twice changes nothing")

	heard := domain.Message{FromAgent: "r", Kind: domain.TypeHeard, Payload: json.RawMessage(`{"type":"user_msg","from":"","body":{"text":"I open the door"}}`),
		Via: &domain.Delivery{Made: domain.MadeByDefinition, Entry: domain.BoundEvent, Pos: 9, SourceURN: "app:table:1"}}
	assert.JSONEq(t, `{"source":"r","source_urn":"app:table:1","depth":0,"direction":"in","kind":"user_msg","pos":9,"payload":{"text":"I open the door"}}`,
		string(present(heard).Payload), "what the source heard reads as a tap of what it received")

	park := domain.Message{FromAgent: "w", Kind: domain.LedgerEventPark, Payload: json.RawMessage(`{"reason":"crash"}`),
		Via: &domain.Delivery{Made: domain.MadeByDefinition, Entry: domain.BoundEvent, Pos: 3}}
	assert.Contains(t, string(present(park).Payload), `"direction":"event"`)

	report := domain.Message{FromAgent: "c", Kind: domain.KindChildReport, Payload: json.RawMessage(`{}`), Via: &domain.Delivery{Made: domain.MadeBySpawn}}
	assert.Equal(t, domain.KindChildReport, present(report).Kind)
	own := domain.Message{FromAgent: "c", Kind: "found", Payload: json.RawMessage(`{}`), Via: &domain.Delivery{Made: domain.MadeByBehavior}}
	assert.Equal(t, domain.MessageKind("found"), present(own).Kind, "a behavior's own subscription reads the delivery as it is")

	joined := domain.Message{Kind: domain.LedgerEventParticipantJoined, Payload: json.RawMessage(`{"participant":"p2"}`), Via: &domain.Delivery{Made: domain.MadeByDefinition, Entry: domain.BoundEvent}}
	j := present(joined)
	assert.Equal(t, domain.KindClientEvent, j.Kind)
	assert.JSONEq(t, `{"type":"participant_joined","participant":"p2"}`, string(j.Payload))

	plain := domain.Message{Kind: domain.KindUserMsg}
	assert.Equal(t, plain, present(plain))
}
