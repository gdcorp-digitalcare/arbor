package domain

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBouncesOnlyAnActorsSendToAnother: what bounces is a message one
// actor sent another; never a bounce, a terminate, a boot, a wake, an
// unpark, a message to oneself, a binding's delivery or a post from
// outside.
func TestBouncesOnlyAnActorsSendToAnother(t *testing.T) {
	peer := Message{ID: "m1", SessionID: "s1", FromAgent: "a", ToAgent: "b", Kind: KindPeerMsg}
	assert.True(t, Bounces(peer))
	for _, k := range []MessageKind{KindChildReport, KindNote, "custom"} {
		m := peer
		m.Kind = k
		assert.True(t, Bounces(m), "%s from an actor bounces", k)
	}
	for _, k := range []MessageKind{KindUndeliverable, KindTerminate, KindWake, KindUnpark} {
		m := peer
		m.Kind = k
		assert.False(t, Bounces(m), "%s never bounces", k)
	}
	// a spawn's first message is known by its place, whatever its kind
	for _, k := range []MessageKind{KindBoot, "task"} {
		m := peer
		m.ID, m.Kind = SpawnMessageID("b"), k
		assert.False(t, Bounces(m), "a spawn's first message (%s) never bounces", k)
	}
	boot := peer
	boot.Kind = KindBoot
	assert.True(t, Bounces(boot), "a boot sent as any other message does")
	self := peer
	self.ToAgent = "a"
	assert.False(t, Bounces(self), "to oneself")
	outside := peer
	outside.FromAgent, outside.Kind = "", KindUserMsg
	assert.False(t, Bounces(outside), "from outside")
	delivered := peer
	delivered.Via = &Delivery{Binding: "b1", Entry: BoundOutbox, Pos: 4}
	assert.False(t, Bounces(delivered), "a delivery is not a send")

	live := &Agent{ID: "a", SessionID: "s1", Status: AgentRunning}
	assert.True(t, BouncesTo(peer, live))
	closing := &Agent{ID: "a", SessionID: "s1", Status: AgentClosing}
	assert.True(t, BouncesTo(peer, closing), "a closing sender is still told")
	assert.False(t, BouncesTo(peer, &Agent{ID: "a", SessionID: "s1", Status: AgentClosed}), "a closed sender is not")
	assert.False(t, BouncesTo(peer, nil), "nor a sender that is no actor")
	assert.False(t, BouncesTo(peer, &Agent{ID: "a", SessionID: "s2", Status: AgentRunning}), "nor one of another session")
}

// TestBounceOfIsTheOriginalComingBack: to the sender, from the addressee,
// due now, with the original's speaker and trace and the payload's shape.
func TestBounceOfIsTheOriginalComingBack(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	bob := &Speaker{Participant: "p1", Role: "member"}
	m := Message{ID: "a:1:1:0", SessionID: "s1", FromAgent: "a", ToAgent: "b", Kind: KindPeerMsg,
		Payload: json.RawMessage(`{"text": "hi"}`), DeliverAt: now.Add(time.Hour), TraceContext: "00-t-01", Speaker: bob}
	b := BounceOf(m, Agent{ID: "b", DefinitionURN: "care:researcher:1"}, UndeliverableClosed, now)
	assert.Equal(t, "undeliverable:a:1:1:0", b.ID)
	assert.Equal(t, KindUndeliverable, b.Kind)
	assert.Equal(t, "a", b.ToAgent)
	assert.Equal(t, "b", b.FromAgent)
	assert.Equal(t, "s1", b.SessionID)
	assert.Equal(t, now, b.DeliverAt, "due at once")
	assert.Equal(t, "00-t-01", b.TraceContext)
	assert.Equal(t, bob, b.Speaker)
	assert.NotSame(t, bob, b.Speaker, "a copy")
	assert.JSONEq(t, `{"reason":"closed","to":{"id":"b","definition":"researcher"},"id":"a:1:1:0","kind":"peer_msg","payload":{"text":"hi"}}`, string(b.Payload))
	u, err := ParseUndeliverable(b.Payload)
	require.NoError(t, err)
	assert.Equal(t, Undeliverable{Reason: "closed", To: UndeliverableTo{ID: "b", Definition: "researcher"}, ID: "a:1:1:0", Kind: KindPeerMsg,
		Payload: json.RawMessage(`{"text":"hi"}`)}, u)

	m.Payload = nil
	assert.JSONEq(t, `{"reason":"closed","to":{"id":"b","definition":""},"id":"a:1:1:0","kind":"peer_msg","payload":null}`,
		string(UndeliverablePayload(m, Agent{ID: "b", DefinitionURN: "malformed"}, UndeliverableClosed)))
}

// TestAnActorDoesNotSendAnUndeliverable: the kind is the kernel's.
func TestAnActorDoesNotSendAnUndeliverable(t *testing.T) {
	err := CheckSendShape(Send{To: Address("b"), Type: string(KindUndeliverable), Body: json.RawMessage(`{}`)})
	assert.True(t, HasCode(err, "req.invalid"), "%v", err)
	assert.NoError(t, CheckSendShape(Send{To: ToOutside, Type: string(KindUndeliverable)}), "an outbox kind is the app's")
}
