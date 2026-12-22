package loop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
)

// Participants (model.md §4 "Participants"): a root admitting more than one
// role reads each user message with its speaker; every other agent reads
// them exactly as before.

// admits makes the harness's root (care:front:1) admit the roles.
func admits(roles ...string) func(*loop.Config) {
	return func(c *loop.Config) {
		defs := definitions{}
		for k, v := range c.Definitions.(definitions) {
			defs[k] = v
		}
		defs["care:front:1"] = domain.AgentDef{Instructions: "help", Participants: roles}
		c.Definitions = defs
	}
}

func withParticipants(h *harness) {
	h.ses.Participants = []domain.Participant{
		{ID: "p1", Role: "customer", Subject: "session:s1", Audience: domain.AudienceAnonymous, JoinedAt: t0},
		{ID: "p2", Role: "staff", Subject: "emp-7", Audience: domain.AudienceEmployee, Name: "Sam", JoinedAt: t0},
	}
}

const (
	byCustomer = `{"participant":"p1","role":"customer"}`
	byGuide    = `{"participant":"p2","role":"staff"}`
)

func said(text, speaker string) string {
	if speaker == "" {
		return `{"text":"` + text + `"}`
	}
	return `{"text":"` + text + `","speaker":` + speaker + `}`
}

// A multi-role root reads "[role name] text" (the name when the session
// has one), and "[operator] text" for a message nobody's participant
// posted; the journal keeps the text bare and the speaker typed.
func TestAMultiRoleRootReadsWhoSpoke(t *testing.T) {
	h := newHarness(t, admits("customer", "staff"))
	withParticipants(h)
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{
		h.msg(1, domain.KindUserMsg, said("my invoice is wrong", byCustomer)),
		h.msg(2, domain.KindUserMsg, said("checking it now", byGuide)),
		h.msg(3, domain.KindUserMsg, said("ops note", "")),
	})))
	req := h.gw.requests()[0]
	assert.Equal(t, []string{"[customer] my invoice is wrong", "[staff Sam] checking it now", "[operator] ops note"}, texts(req.Items[:3]))

	items := h.journaled()
	assert.Equal(t, "my invoice is wrong", items[0].Text(), "the journal keeps the text bare")
	require.NotNil(t, items[0].Arbor.Speaker)
	assert.Equal(t, domain.Speaker{Participant: "p1", Role: "customer"}, *items[0].Arbor.Speaker)
	assert.Equal(t, domain.Speaker{Participant: "p2", Role: "staff"}, *items[1].Arbor.Speaker)
	assert.Nil(t, items[2].Arbor.Speaker)
}

// The speaker-tag honesty check (§4 "Participants", found in a live run:
// a two-role root's model began its own reply "[dm] As you both enter…",
// mimicking the tag the platform stamps on): a multi-role root's tail
// carries the disclaimer; a single-role root's does not.
func TestSpeakerTagDisclaimerOnlyForMultiRoleRoots(t *testing.T) {
	multi := newHarness(t, admits("customer", "staff"))
	withParticipants(multi)
	multi.gw.plan = []reply{{text: "ok"}}
	multi.run(multi.request(multi.turn([]domain.Message{multi.msg(1, domain.KindUserMsg, said("hi", byCustomer))})))
	assert.True(t, containsText(multi.gw.requests()[0].Items, loop.SpeakerTagDisclaimer), "a two-role root's tail carries the disclaimer")

	single := newHarness(t)
	single.gw.plan = []reply{{text: "ok"}}
	single.run(single.request(single.turn([]domain.Message{single.msg(1, domain.KindUserMsg, said("hi", ""))})))
	assert.False(t, containsText(single.gw.requests()[0].Items, loop.SpeakerTagDisclaimer), "a single-role root's tail is unchanged")
}

func containsText(items []domain.Item, s string) bool {
	for _, it := range items {
		if strings.Contains(it.Text(), s) {
			return true
		}
	}
	return false
}

// A root admitting one role (declared, or the default: the principal alone)
// sends the model the same request, byte for byte, whether or not its
// messages carry a speaker: every session and exchange from before
// participants reads as it did.
func TestASingleRoleRootIsUnchangedByteForByte(t *testing.T) {
	record := func(mod func(*loop.Config), speaker string) json.RawMessage {
		rec := &exchanges{}
		mods := []func(*loop.Config){func(c *loop.Config) { c.Exchanges = rec }}
		if mod != nil {
			mods = append(mods, mod)
		}
		h := newHarness(t, mods...)
		withParticipants(h)
		h.commit(`[{"type":"message","role":"user","content":"earlier","arbor":{"kind":"user_msg","seq":1,"speaker":`+byCustomer+`}},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"noted"}]}]`, true)
		h.gw.plan = []reply{{text: "ok"}}
		h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, said("hello", speaker))})))
		require.Len(t, rec.got, 1)
		return rec.got[0].Request
	}
	bare := record(nil, "")
	assert.Contains(t, string(bare), `"hello"`)
	assert.NotContains(t, string(bare), "[customer]")
	assert.Equal(t, string(bare), string(record(nil, byCustomer)), "the default (no declared roles)")
	assert.Equal(t, string(bare), string(record(admits("customer"), byCustomer)), "one declared role")
	assert.NotEqual(t, string(bare), string(record(admits("customer", "staff"), byCustomer)), "two roles name the speaker")
}

// spokenRow is one journaled turn: a participant's message and an answer.
func spokenRow(i int, speaker string) string {
	return fmt.Sprintf(`[{"type":"message","role":"user","content":"q%d","arbor":{"kind":"user_msg","seq":%d,"speaker":%s}},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a%d"}]}]`, i, i, speaker, i)
}

// The speaker survives a fold: the summary prompt reads the prefixed turns,
// and a folded turn recalled by its position comes back with its speaker.
func TestTheSpeakerSurvivesTheFoldAndRecall(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, admits("customer", "staff"), func(c *loop.Config) { c.Window = 4; c.Artifacts = arts })
	withParticipants(h)
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4,"maintenance":"cheap-model"}`)
	for i := 1; i <= 5; i++ {
		speaker := byCustomer
		if i%2 == 0 {
			speaker = byGuide
		}
		h.commit(spokenRow(i, speaker), true) // epochs 4..8
	}
	// 10 items > window 4 + slack 4: the oldest 5 (q1 a1 q2 a2 q3) are folded
	h.gw.plan = []reply{{text: "The customer asked q1 and q3; Sam, the staff member, asked q2."}, {text: "answer"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(11, domain.KindUserMsg, said("q6", byGuide))})))
	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, []string{"[customer] q1", "a1", "[staff Sam] q2", "a2", "[customer] q3"}, texts(reqs[0].Items[:5]), "the summary prompt reads who spoke")
	assert.Equal(t, "[staff Sam] q6", reqs[1].Items[len(reqs[1].Items)-3].Text())
	assert.Contains(t, reqs[1].Items[len(reqs[1].Items)-1].Text(), loop.SpeakerTagDisclaimer, "a multi-role root's tail names the platform as the tagger")

	var all []json.RawMessage
	for _, c := range h.checkpoints {
		var raws []json.RawMessage
		require.NoError(t, json.Unmarshal(c.entries, &raws))
		all = append(all, raws...)
	}
	h.commit(string(mustJSONT(t, all)), true)
	h.checkpoints = nil
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "recall", `{"key":"span:e4-e6#2"}`)}}, {text: "Sam asked q2"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(12, domain.KindUserMsg, said("who asked second?", byCustomer))})))
	reqs = h.gw.requests()
	require.Len(t, reqs, 4)
	assert.Equal(t, "[staff Sam] q2", outputOf(reqs[3].Items, "c1"), "a recalled turn keeps its speaker")
}

// With no store to hold the span, the folded turns ride verbatim after the
// summary, each with its speaker.
func TestVerbatimFoldedTurnsKeepTheSpeaker(t *testing.T) {
	h := newHarness(t, admits("customer", "staff"), func(c *loop.Config) { c.Window = 4 })
	withParticipants(h)
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"compact_after":4}`)
	for i := 1; i <= 5; i++ {
		h.commit(spokenRow(i, byGuide), true)
	}
	h.gw.plan = []reply{{text: "summary"}, {text: "answer"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(11, domain.KindUserMsg, said("q6", byCustomer))})))
	main := h.gw.requests()[1]
	carried := ""
	for _, it := range main.Items {
		if strings.HasPrefix(it.Text(), "[the user's own words") {
			carried = it.Text()
		}
	}
	assert.Contains(t, carried, "- [staff Sam] q1")
	assert.Contains(t, carried, "- [staff Sam] q3")
}

// The participant_joined, participant_left, and participant_identified
// client_event subtypes (domain.ParticipantEventPayload, delivered by
// notifyRoots) render as one plain sentence naming only the role and name:
// the subject (identity data) and audience never reach the model. Any other
// client_event subtype keeps its current "[client event] ..." rendering
// (TestDrainedMessagesReachTheNextCall).
func TestParticipantClientEventsRenderAsPlainSentences(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "ok"}}
	joined := `{"type":"participant_joined","participant":"p2","role":"staff","subject":"richard","audience":"employee","name":"Richard"}`
	left := `{"type":"participant_left","participant":"p2","role":"staff","subject":"richard","audience":"employee","name":"Richard"}`
	identified := `{"type":"participant_identified","participant":"p1","role":"customer","subject":"cust-1","audience":"customer"}`
	h.run(h.request(h.turn([]domain.Message{
		h.msg(1, domain.KindClientEvent, joined),
		h.msg(2, domain.KindClientEvent, left),
		h.msg(3, domain.KindClientEvent, identified),
	})))
	req := h.gw.requests()[0]
	got := texts(req.Items[len(req.Items)-3:])
	assert.Equal(t, []string{"staff Richard joined", "staff Richard left", "customer signed in"}, got)
	for _, s := range got {
		assert.NotContains(t, s, "richard")
		assert.NotContains(t, s, "employee")
	}
}

// The agent path guard (a rule the node keeps: no participant's subject or
// audience reaches any model): each of the three facts, delivered to the root
// by the session binding as the message of its kind, reaches the model's
// request as its sentence, with no subject or audience. This passes on the
// code as it stood; it pins the rule.
func TestParticipantFactsFromTheSessionBindingReachTheModelAsSentences(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "ok"}}
	via := &domain.Delivery{Made: domain.MadeByDefinition, Entry: domain.BoundEvent}
	fact := func(seq int64, kind, payload string) domain.Message {
		m := h.msg(seq, domain.MessageKind(kind), payload)
		m.Via = via
		return m
	}
	h.run(h.request(h.turn([]domain.Message{
		fact(1, domain.LedgerEventParticipantJoined, `{"participant":"p2","role":"staff","subject":"richard","audience":"employee","name":"Richard"}`),
		fact(2, domain.LedgerEventParticipantLeft, `{"participant":"p2","role":"staff","subject":"richard","audience":"employee","name":"Richard"}`),
		fact(3, domain.LedgerEventParticipantIdentified, `{"participant":"p1","role":"customer","subject":"cust-1","audience":"customer"}`),
	})))
	req := h.gw.requests()[0]
	got := texts(req.Items[len(req.Items)-3:])
	assert.Equal(t, []string{"staff Richard joined", "staff Richard left", "customer signed in"}, got)
	for _, it := range req.Items {
		for _, secret := range []string{"richard\"", "employee", "cust-1", "customer\""} {
			assert.NotContains(t, it.Text(), secret)
		}
	}
}

// The loop's span carries the waking speaker's role as participant.role.
func TestTheLoopSpanCarriesTheSpeakersRole(t *testing.T) {
	spans := telemetry.NewStore(100)
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	h := newHarness(t, func(c *loop.Config) { c.Tracer = tp.Tracer("test") })
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, said("hi", byGuide))})))
	got := spans.Spans(telemetry.Query{NamePrefix: "arbor.loop.run", Facet: telemetry.KeyParticipantRole, Value: "staff"})
	assert.Len(t, got, 1)
}

// A message's speaker is its field (domain.Message.Speaker, defect pass P5):
// the payload's copy is gone, so the loop reads the field, and a payload
// that names a speaker names nobody.
func TestTheSpeakerIsTheMessagesField(t *testing.T) {
	h := newHarness(t, admits("customer", "staff"))
	withParticipants(h)
	h.gw.plan = []reply{{text: "ok"}}
	byField := h.msg(1, domain.KindUserMsg, `{"text":"my invoice is wrong"}`)
	byField.Speaker = &domain.Speaker{Participant: "p2", Role: "staff"}
	inPayload := domain.Message{ID: "m2", SessionID: "s1", ToAgent: "a1", Kind: domain.KindUserMsg, Seq: 2,
		Payload: json.RawMessage(said("a copy says customer", byCustomer)), DeliverAt: t0, CreatedAt: t0}
	h.run(h.request(h.turn([]domain.Message{byField, inPayload})))
	req := h.gw.requests()[0]
	assert.Equal(t, []string{"[staff Sam] my invoice is wrong", "[operator] a copy says customer"}, texts(req.Items[:2]))
	items := h.journaled()
	require.NotNil(t, items[0].Arbor.Speaker)
	assert.Equal(t, domain.Speaker{Participant: "p2", Role: "staff"}, *items[0].Arbor.Speaker)
	assert.Nil(t, items[1].Arbor.Speaker)
}
