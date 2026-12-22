package runtime

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A turn's steps run with the turn's identity in their context: what a
// tool, a module's call or a use case a step reaches reads
// (domain.IdentityFrom), the same identity the behavior is given. A turn
// no posted message woke runs as the session's creator.
func TestAStepRunsAsTheTurnsIdentity(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()

	h.beh.script(f.root.ID, reply("hello"))
	h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	id := domain.IdentityFrom(call.Ctx)
	assert.Equal(t, tc.Identity, id)
	assert.Equal(t, "cust-1", id.Subject)
	recv(t, h.turnEnds, "turn end")
}

// joinOperator adds a present participant with subject, audience and the
// scopes its identity carried.
func (h *harness) joinOperator(f forest, subject string, audience domain.Audience, scopes ...string) domain.Participant {
	h.t.Helper()
	p, err := h.coord.JoinParticipant(context.Background(), f.session.ID,
		domain.Participant{Role: "operator", Subject: subject, Audience: audience, Scopes: scopes, JoinedAt: h.clock.Now()}, 0)
	require.NoError(h.t, err)
	return p
}

// postAs posts a user message as the platform stamps it for a participant:
// the speaker on the message's field, and its copy in the payload.
func (h *harness) postAs(f forest, p domain.Participant, text string) {
	h.t.Helper()
	sp := domain.Speaker{Participant: p.ID, Role: p.Role}
	payload, err := json.Marshal(map[string]any{"text": text, "speaker": sp})
	require.NoError(h.t, err)
	_, _, err = h.coord.InsertMessage(context.Background(), domain.Message{
		ID: id("msg"), SessionID: f.session.ID, ToAgent: f.root.ID, Kind: domain.KindUserMsg,
		Payload: payload, DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now(), Speaker: &sp,
	}, h.clock.Now())
	require.NoError(h.t, err)
}

// A turn runs as the speaker who woke it: two operators in one session,
// each posting in turn, are two identities, neither the creator's, each
// with the scopes its participant row keeps (what the person's identity
// carried, not what the runtime decides).
func TestATurnRunsAsTheSpeakerWhoWokeIt(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	alice := h.joinOperator(f, "alice", "employee", domain.ScopeSettingsWrite, domain.ScopeAdminRead)
	bob := h.joinOperator(f, "bob", "contractor")
	h.start()

	for _, who := range []domain.Participant{alice, bob} {
		h.beh.script(f.root.ID, reply("ok"))
		h.postAs(f, who, "stage this")
		tc := recv(t, h.beh.started, "Receive")
		call := recv(t, h.beh.steps, "step 1")
		want := domain.Identity{Subject: who.Subject, Audience: who.Audience, Scopes: who.Scopes}
		assert.Equal(t, want, tc.Identity, who.Subject)
		assert.Equal(t, want, domain.IdentityFrom(call.Ctx), who.Subject)
		recv(t, h.turnEnds, "turn end")
	}
	assert.Equal(t, []string{domain.ScopeAdminRead, domain.ScopeSettingsWrite}, alice.Scopes, "the row keeps them normalized")
}

// A turn woken by no posted message (a timer's wake) runs as the creator.
func TestATimerWokenTurnRunsAsTheCreator(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.joinOperator(f, "alice", "employee")
	h.start()

	h.beh.script(f.root.ID, reply("tick"))
	_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{
		ID: id("wake"), SessionID: f.session.ID, ToAgent: f.root.ID, FromAgent: f.root.ID, Kind: domain.KindWake,
		Payload: raw(`{"kind":"checkup"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now(),
	}, h.clock.Now())
	require.NoError(t, err)
	tc := recv(t, h.beh.started, "Receive")
	assert.Equal(t, domain.Identity{Subject: "cust-1", Audience: domain.AudienceAnonymous}, tc.Identity)
	recv(t, h.turnEnds, "turn end")
}

func TestTurnIdentity(t *testing.T) {
	left := time.Unix(10, 0)
	ses := domain.Session{
		ID: "s1",
		Grants: []domain.Grant{
			{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "creator"}},
			{Principal: domain.Principal{Kind: domain.PrincipalAudience, Value: "employee"}},
		},
		Participants: []domain.Participant{
			{ID: "p1", Role: "operator", Subject: "alice", Audience: "employee"},
			{ID: "p2", Role: "operator", Subject: "bob", Audience: "contractor", Scopes: []string{"settings:write"}},
			{ID: "p3", Role: "operator", Subject: "carol", Audience: "employee", LeftAt: &left},
		},
	}
	creator := domain.Identity{Subject: "creator", Audience: "employee"}
	bob := domain.Identity{Subject: "bob", Audience: "contractor", Scopes: []string{"settings:write"}}
	by := func(p string) *domain.Speaker { return &domain.Speaker{Participant: p, Role: "operator"} }
	user := func(payload string, sp *domain.Speaker) domain.Message {
		return domain.Message{Kind: domain.KindUserMsg, Payload: raw(payload), Speaker: sp}
	}
	of := func(k domain.MessageKind, sp *domain.Speaker) domain.Message {
		return domain.Message{Kind: k, Payload: raw(`{}`), Speaker: sp}
	}
	for _, tc := range []struct {
		name  string
		batch []domain.Message
		want  domain.Identity
	}{
		{"no message", nil, creator},
		{"a speaker, with the row's scopes", []domain.Message{user(`{"text":"a"}`, by("p2"))}, bob},
		{"the last user message's speaker",
			[]domain.Message{user(`{"text":"a"}`, by("p1")), user(`{"text":"b"}`, by("p2")), of(domain.KindWake, nil)}, bob},
		{"a user message naming nobody does not hide an earlier speaker",
			[]domain.Message{user(`{"text":"a"}`, by("p1")), user(`{"text":"b"}`, nil)},
			domain.Identity{Subject: "alice", Audience: "employee"}},
		{"a user message's speaker before a later report's: it is who the agent answers",
			[]domain.Message{user(`{"text":"a"}`, by("p1")), of(domain.KindChildReport, by("p2"))},
			domain.Identity{Subject: "alice", Audience: "employee"}},
		{"a speaker who left", []domain.Message{user(`{"text":"a"}`, by("p3"))}, creator},
		{"a stale participant id", []domain.Message{user(`{"text":"a"}`, by("p9"))}, creator},
		{"only the field names a speaker: the payload's decides nothing",
			[]domain.Message{user(`{"text":"a","speaker":{"participant":"p2","role":"operator"}}`, nil)}, creator},
		{"posted for, no speaker", []domain.Message{user(`{"text":"a","posted_by":"svc-1"}`, nil)},
			domain.Identity{Subject: "svc-1", Audience: "employee"}},
		{"a child's report naming nobody", []domain.Message{of(domain.KindChildReport, nil)}, creator},
		{"a child's report carries who woke the child", []domain.Message{of(domain.KindChildReport, by("p2"))}, bob},
		{"a timer carries who set it", []domain.Message{of(domain.KindWake, by("p2"))}, bob},
		{"with no user message naming one, the last message of any kind that does",
			[]domain.Message{of(domain.KindPeerMsg, by("p1")), of(domain.KindChildReport, by("p2")), of(domain.KindWake, nil), user(`{"text":"b"}`, nil)}, bob},
		{"a report whose speaker left", []domain.Message{of(domain.KindChildReport, by("p3"))}, creator},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, turnIdentity(ses, tc.batch))
		})
	}
	assert.Equal(t, domain.Identity{Subject: domain.SessionTokenSubject("s2"), Audience: domain.AudienceAnonymous},
		turnIdentity(domain.Session{ID: "s2"}, nil), "no grants: the session token's subject, anonymous")
}

// The fallback is the principal (docs/model.md §4 "Participants"): a
// present participant in the principal role the pinned definition
// declares, with its row's subject, audience and scopes; else the creator
// from the session's grants. Never a seat chosen by its id.
func TestTurnIdentityFallsBackToThePrincipal(t *testing.T) {
	left := time.Unix(10, 0)
	fact := []domain.Message{{Kind: domain.KindClientEvent, Payload: raw(`{"subtype":"participant_joined","participant":"p2"}`)}}
	// opened through an ingress: no audience grant, its access its seats
	ses := domain.Session{ID: "s3",
		Definition: domain.Definition{Manifest: raw(`{"app":"care","roots":["root"], "session": {"roles": {"host":{"max":1},"guest":{"max":2,"principal":true}}, "exposed": ["root"]},"agents":{"root":{"modules":{}}}}`)},
		Participants: []domain.Participant{
			{ID: "p1", Role: "host", Subject: "alice", Audience: "employee", Scopes: []string{"admin:read"}},
			{ID: "p2", Role: "guest", Subject: "gina", Audience: "customer", Scopes: []string{"sessions:write"}},
			{ID: "p3", Role: "guest", Subject: "gus", Audience: "customer"},
		}}
	gina := domain.Identity{Subject: "gina", Audience: "customer", Scopes: []string{"sessions:write"}}
	assert.Equal(t, gina, turnIdentity(ses, fact), "the principal role's first present participant, not seat p1")
	assert.Equal(t, gina, turnIdentity(ses, nil))
	assert.Equal(t, gina, turnIdentity(ses, []domain.Message{{Kind: domain.KindChildReport, Payload: raw(`{}`),
		Speaker: &domain.Speaker{Participant: "p9", Role: "guest"}}}), "a speaker who is unknown")

	ses.Participants[1].LeftAt = &left
	assert.Equal(t, domain.Identity{Subject: "gus", Audience: "customer"}, turnIdentity(ses, fact), "the next present one")
	ses.Participants[2].LeftAt = &left
	assert.Equal(t, domain.Identity{Subject: domain.SessionTokenSubject("s3"), Audience: domain.AudienceAnonymous}, turnIdentity(ses, fact),
		"no principal present: the creator from the grants (none), never p1's seat")
	ses.Grants = []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "alice"}}}
	assert.Equal(t, domain.Identity{Subject: "alice", Audience: domain.AudienceAnonymous}, turnIdentity(ses, fact),
		"the creator's subject grant, without the seat's scopes")

	// an app that declares no roles has the implicit principal "user"
	implicit := domain.Session{ID: "s4", Definition: domain.Definition{Manifest: raw(`{"app":"care","roots":["root"], "session": {"exposed": ["root"]},"agents":{"root":{"modules":{}}}}`)},
		Participants: []domain.Participant{
			{ID: "p1", Role: "operator", Subject: "olga", Audience: "employee", Scopes: []string{"admin:read"}},
			{ID: "p2", Role: domain.ImplicitParticipantRole, Subject: "una", Audience: "customer"},
		}}
	assert.Equal(t, domain.Identity{Subject: "una", Audience: "customer"}, turnIdentity(implicit, nil))
}

// Every message a turn sends carries the turn's speaker on its field
// (stampSends), whatever its kind and wherever it goes inside the session:
// a forwarded user message, a spawn's boot, a report on its outbox, a timer
// to itself, a message to another root. A published fact (to no one) is
// no message and carries none. A user message's payload carries no speaker
// (defect pass P5: the field is the one place), whatever the code wrote.
func TestEverySendCarriesTheTurnsSpeaker(t *testing.T) {
	bob := &domain.Speaker{Participant: "p2", Role: "operator"}
	tr := &turnRun{agent: domain.Agent{ID: "root", SessionID: "s1"}, speaker: bob}
	child := domain.Agent{ID: "kid"}
	sends := tr.stampSends([]domain.Send{
		{To: "peer-root", Type: string(domain.KindUserMsg), Body: raw(`{"text":"hi","speaker":{"participant":"p1","role":"operator"}}`)},
		domain.SpawnSend(child, domain.Message{Kind: domain.KindBoot, Payload: raw(`{}`)}),
		domain.ReportSend(raw(`{"text":"done"}`)),
		{To: "root", Type: string(domain.KindWake), Body: raw(`{}`), At: time.Unix(99, 0)},
		{To: "peer-root", Type: string(domain.KindPeerMsg), Body: raw(`{}`), Speaker: &domain.Speaker{Participant: "p1", Role: "operator"}},
		domain.EventSend(domain.LedgerEventInput{Kind: "x.fact", Payload: raw(`{}`)}),
	}, "", false)
	for i, s := range sends[:5] {
		assert.Equal(t, bob, s.Speaker, "send %d (%s) carries the turn's speaker, never the code's", i, s.Type)
	}
	assert.Nil(t, sends[5].Speaker, "a published fact is no message")
	assert.JSONEq(t, `{"text":"hi"}`, string(sends[0].Body))

	none := (&turnRun{agent: domain.Agent{ID: "root"}}).stampSends([]domain.Send{
		{To: "kid", Type: string(domain.KindPeerMsg), Body: raw(`{}`), Speaker: bob},
		{To: "kid", Type: string(domain.KindUserMsg), Body: raw(`{"text":"hi","speaker":{"participant":"p2","role":"operator"}}`)},
	}, "", false)
	assert.Nil(t, none[0].Speaker, "a turn nobody present woke sends with no speaker, whatever the code set")
	assert.Nil(t, none[1].Speaker)
	assert.JSONEq(t, `{"text":"hi"}`, string(none[1].Body))
}

// A user message an actor forwards carries the speaker of the turn that
// forwards it, set by the platform: an actor cannot hand a message on as
// someone who did not wake it, and a turn nobody in particular woke forwards
// with no speaker at all.
func TestAForwardedUserMessageSpeaksAsWhoWokeTheTurn(t *testing.T) {
	left := time.Unix(10, 0)
	ses := domain.Session{ID: "s1", Participants: []domain.Participant{
		{ID: "p1", Role: "operator", Subject: "alice", Audience: "employee"},
		{ID: "p2", Role: "operator", Subject: "bob", Audience: "employee"},
		{ID: "p3", Role: "operator", Subject: "carol", Audience: "employee", LeftAt: &left},
	}}
	user := func(sp *domain.Speaker) domain.Message {
		return domain.Message{Kind: domain.KindUserMsg, Payload: raw(`{"text":"a"}`), Speaker: sp}
	}
	alice := &domain.Speaker{Participant: "p1", Role: "operator"}

	assert.Equal(t, alice, turnSpeaker(ses, []domain.Message{user(alice)}))
	assert.Nil(t, turnSpeaker(ses, []domain.Message{user(&domain.Speaker{Participant: "p3", Role: "operator"})}), "a speaker who left")
	assert.Nil(t, turnSpeaker(ses, []domain.Message{{Kind: domain.KindWake, Payload: raw(`{}`)}}), "a timer nobody set")
	assert.Equal(t, alice, turnSpeaker(ses, []domain.Message{{Kind: domain.KindWake, Payload: raw(`{}`), Speaker: alice}}), "a timer alice's turn set")
	assert.Nil(t, turnSpeaker(ses, []domain.Message{{Kind: domain.KindUserMsg, Payload: raw(`{"text":"a","speaker":{"participant":"p1","role":"operator"}}`)}}),
		"the payload's copy names no one")

	// forwarded as bob by the actor's code: the payload keeps no speaker, the
	// field is the turn's (stampSends)
	assert.JSONEq(t, `{"text":"hi"}`,
		string(stampSpeaker(raw(`{"text":"hi","speaker":{"participant":"p2","role":"operator"},"posted_by":"bob"}`), alice)))
	// a body naming nobody is left as it is
	assert.JSONEq(t, `{"text":"hi"}`, string(stampSpeaker(raw(`{"text":"hi"}`), alice)))
	// a turn with no speaker forwards with none, whatever the code wrote
	assert.JSONEq(t, `{"text":"hi"}`, string(stampSpeaker(raw(`{"text":"hi","speaker":{"participant":"p2","role":"operator"}}`), nil)))
	// not an object: left alone
	assert.Equal(t, `"hi"`, string(stampSpeaker(raw(`"hi"`), alice)))
}

// A bound actor's own outbox entries commit for its principal unless they
// name an audience (docs/2026-11-10-design-connections.md §1); an explicit everyone
// commits as every participant; an app-principal actor's are unchanged.
func TestABoundActorsOutboxIsForItsPrincipal(t *testing.T) {
	bound := &turnRun{agent: domain.Agent{ID: "root", SessionID: "s1", Principal: domain.ParticipantPrincipal("p2")}}
	sends := bound.stampSends([]domain.Send{
		{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"yours"}`)},
		{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"all"}`), For: domain.ForEveryone},
		{To: domain.OutsideOf("root"), Type: "note", Body: raw(`{}`)},
		{To: domain.ToOutside, Type: "note", Body: raw(`{}`), For: domain.ForRole("staff")},
		{To: domain.ToOutside, Type: domain.OutboxCallWaiting, Body: raw(`{}`)},
	}, "", false)
	assert.Equal(t, domain.ForParticipant("p2"), sends[0].For)
	assert.Equal(t, domain.ForAll, sends[1].For, "everyone is committed as every participant")
	assert.Equal(t, domain.ForParticipant("p2"), sends[2].For, "its own outbox by its id")
	assert.Equal(t, domain.ForRole("staff"), sends[3].For)
	assert.Equal(t, domain.ForAll, sends[4].For, "a hold's signal keeps its own addressing")

	app := (&turnRun{agent: domain.Agent{ID: "root"}}).stampSends([]domain.Send{
		{To: domain.ToOutside, Type: "reply", Body: raw(`{}`)},
		{To: domain.ToOutside, Type: "reply", Body: raw(`{}`), For: domain.ForEveryone},
	}, "", false)
	assert.Equal(t, domain.ForAll, app[0].For)
	assert.Equal(t, domain.ForAll, app[1].For)
}
