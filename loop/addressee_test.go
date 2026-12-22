package loop_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A client tool addressed per call (model.md §7.3c, to: {arg}): the named
// argument carries a participant id or display name, resolved against the
// session's present participants when the call is held.

func rollTool() domain.LoopTool {
	return domain.LoopTool{Name: "player_roll", Description: "ask a player to roll",
		Parameters:   json.RawMessage(`{"type":"object","properties":{"expr":{"type":"string"},"for":{"type":"string"}}}`),
		RunsOnClient: true, Client: domain.ClientTool{To: domain.ClientToolTo{Arg: "for"}, Timeout: domain.Duration(5 * time.Minute)}}
}

func TestAClientCallIsAddressedByItsArgument(t *testing.T) {
	h := newHarness(t)
	withParticipants(h) // p1 customer (no name), p2 staff Sam
	req := func(tc domain.Activation) domain.LoopRequest {
		q := h.request(tc)
		q.Tools = []domain.LoopTool{rollTool()}
		return q
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "player_roll", `{"expr":"2d6","for":"sam"}`)}}, {text: "never asked"}}
	res := h.run(req(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, said("roll", byCustomer))})))
	assert.Len(t, h.gw.requests(), 1, "the turn ends on the hold")
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 1)
	c := hs.Calls[0]
	assert.Equal(t, domain.HoldClient, c.Reason)
	assert.Equal(t, &domain.CallAddressee{Participant: "p2"}, c.To, "the argument names Sam, case-insensitively; not the speaker")
	assert.False(t, c.Dynamic)
	assert.True(t, t0.Add(5*time.Minute).Equal(c.ExpiresAt), "the tool's own timeout")
	out := outboxOf(res, domain.OutboxCallWaiting)
	require.Len(t, out, 1)
	assert.JSONEq(t, `{"call_id":"c1","tool":"player_roll","reason":"client","arguments":{"expr":"2d6","for":"sam"},"to":{"participant":"p2"},"params":{"type":"object","properties":{"expr":{"type":"string"},"for":{"type":"string"}}},"agent_id":"a1","expires_at":"2026-09-30T12:05:00Z"}`, string(out[0].Payload))
	h.settle(res)

	h.gw.plan = []reply{{text: "Sam rolled a 9."}}
	res = h.run(req(h.turn([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"total":9},"by":"emp-7","posted_by":"house"}`)})))
	assert.JSONEq(t, `{"total":9}`, resultsOf(h.journaled())["c1"])
	answered := eventsOf(res, h, domain.LedgerEventCallAnswered)
	require.Len(t, answered, 1)
	assert.Equal(t, "house", answered[0]["posted_by"])
	assert.Equal(t, "Sam rolled a 9.", res.Reply)

	// by id, too
	h2 := newHarness(t)
	withParticipants(h2)
	h2.gw.plan = []reply{{calls: []domain.Item{call("c1", "player_roll", `{"expr":"2d6","for":"p1"}`)}}}
	q := h2.request(h2.turn([]domain.Message{h2.msg(1, domain.KindUserMsg, said("roll", byGuide))}))
	q.Tools = []domain.LoopTool{rollTool()}
	assert.Equal(t, &domain.CallAddressee{Participant: "p1"}, heldOf(t, h2.run(q)).Calls[0].To)
}

// A name that resolves to nobody, or to more than one participant, fails
// the call: the model reads an error naming who may be asked and goes on
// in the same turn; nothing is held.
func TestAnUnknownOrAmbiguousAddresseeFailsTheCall(t *testing.T) {
	for name, tc := range map[string]struct {
		forName string
		want    string
	}{
		"unknown":   {"Wren", `player_roll: for names who answers: \"Wren\" names no participant present; name one of: p1 (customer); Sam (p2, staff)`},
		"ambiguous": {"sam", `player_roll: for names who answers: \"sam\" names more than one participant; use the id`},
		"missing":   {"", `player_roll: for names who answers: no participant named`},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			withParticipants(h)
			if name == "ambiguous" {
				h.ses.Participants = append(h.ses.Participants, domain.Participant{ID: "p3", Role: "staff", Subject: "emp-8", Name: "SAM", JoinedAt: t0})
			}
			args := `{"expr":"2d6"}`
			if tc.forName != "" {
				args = `{"expr":"2d6","for":"` + tc.forName + `"}`
			}
			h.gw.plan = []reply{{calls: []domain.Item{call("c1", "player_roll", args)}}, {text: "Who should roll?"}}
			q := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, said("roll", byCustomer))}))
			q.Tools = []domain.LoopTool{rollTool()}
			res := h.run(q)
			_, held := domain.HeldOf(res.State)
			assert.False(t, held, "nothing is held")
			assert.Empty(t, outboxOf(res, domain.OutboxCallWaiting))
			assert.Contains(t, resultsOf(h.journaled())["c1"], tc.want)
			assert.Len(t, h.gw.requests(), 2, "the model reads the error in the same turn")
			assert.Equal(t, "Who should roll?", res.Reply)
		})
	}
}

// A lost hold of a per-call-addressed call is asked again on resume, with
// the addressee resolved again.
func TestResumingALostPerCallHoldAsksAgain(t *testing.T) {
	h := newHarness(t)
	withParticipants(h)
	tc := h.crashed(`[{"type":"message","role":"user","content":"roll"},{"type":"function_call","callId":"c1","name":"player_roll","status":"completed","arguments":"{\"expr\":\"2d6\",\"for\":\"Sam\"}"}]`)
	h.gw.plan = []reply{{text: "never asked"}}
	q := h.request(tc)
	q.Tools = []domain.LoopTool{rollTool()}
	res := h.run(q)
	assert.Empty(t, h.gw.requests(), "no model call")
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 1)
	assert.Equal(t, &domain.CallAddressee{Participant: "p2"}, hs.Calls[0].To)
	assert.Len(t, outboxOf(res, domain.OutboxCallWaiting), 1)
}

// A client event a participant posted reads, on a multi-role root, with its
// speaker as a user message does; a single-role root reads it unchanged.
func TestAClientEventReadsWithItsSpeakerOnAMultiRoleRoot(t *testing.T) {
	ev := `{"subtype":"rpg.roll","text":"Sam rolled 9.","speaker":` + byGuide + `}`
	multi := newHarness(t, admits("customer", "staff"))
	withParticipants(multi)
	multi.gw.plan = []reply{{text: "ok"}}
	multi.run(multi.request(multi.turn([]domain.Message{multi.msg(1, domain.KindClientEvent, ev)})))
	assert.Contains(t, texts(multi.gw.requests()[0].Items), "[client event] [staff Sam] Sam rolled 9.")
	items := multi.journaled()
	require.NotNil(t, items[0].Arbor.Speaker, "the journal keeps the speaker typed")
	assert.Equal(t, domain.Speaker{Participant: "p2", Role: "staff"}, *items[0].Arbor.Speaker)

	single := newHarness(t)
	withParticipants(single)
	single.gw.plan = []reply{{text: "ok"}}
	single.run(single.request(single.turn([]domain.Message{single.msg(1, domain.KindClientEvent, ev)})))
	assert.Contains(t, texts(single.gw.requests()[0].Items), "[client event] Sam rolled 9.")
}
