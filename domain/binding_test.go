package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An entry addressed to one participant reaches that participant's listener only; a
// journal reader reads everything but For none, which no listener sees.
func TestListenerAdmitsTheEntrysAudience(t *testing.T) {
	s := domain.Session{ID: "s1", Participants: []domain.Participant{
		{ID: "p1", Role: "gm", Subject: "gm-1"}, {ID: "p2", Role: "player", Subject: "ana"}, {ID: "p3", Role: "player", Subject: "bo"}}}
	ana := domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}
	bo := domain.Identity{Subject: "bo", Audience: domain.AudienceCustomer}
	gm := domain.Identity{Subject: "gm-1", Audience: domain.AudienceCustomer}
	stranger := domain.Identity{Subject: "x", Audience: domain.AudienceCustomer}
	ops := domain.Identity{Subject: "svc", Audience: domain.AudienceService}

	for _, id := range []domain.Identity{ana, bo, gm, stranger, ops} {
		assert.True(t, as(s, id).Admits(domain.ForAll), id.Subject)
		assert.False(t, as(s, id).Admits(domain.ForNone), "no listener sees For none: %s", id.Subject)
	}
	assert.True(t, as(s, ana).Admits(domain.ForParticipant("p2")))
	assert.False(t, as(s, bo).Admits(domain.ForParticipant("p2")), "a whisper reaches no other player")
	assert.False(t, as(s, gm).Admits(domain.ForParticipant("p2")))
	assert.False(t, as(s, stranger).Admits(domain.ForParticipant("p2")))
	assert.True(t, as(s, ops).Admits(domain.ForParticipant("p2")), "the journal reader reads it")
	assert.True(t, as(s, bo).Admits(domain.ForRole("player")))
	assert.False(t, as(s, gm).Admits(domain.ForRole("player")))

	for _, f := range []domain.EntryFor{domain.ForAll, domain.ForNone, domain.ForParticipant("p1"), domain.ForRole("gm")} {
		assert.True(t, f.Valid(), f)
	}
	for _, f := range []domain.EntryFor{"everyone", "participant:", "role:"} {
		assert.False(t, f.Valid(), f)
	}
	assert.Equal(t, domain.ForNone, domain.Send{To: domain.ToNoOne}.Audience(), "a published fact is For none")
}

func TestMatchBinding(t *testing.T) {
	root := domain.Agent{ID: "r", SessionID: "s", Path: "/r", DefinitionURN: "app:table:1"}
	child := domain.Agent{ID: "c", SessionID: "s", ParentID: "r", Path: "/r/c", DefinitionURN: "app:worker:1"}
	other := domain.Agent{ID: "o", SessionID: "s", Path: "/o", DefinitionURN: "app:watch:1"}
	reply := domain.BoundEntry{Pos: 9, Entry: domain.BoundOutbox, Type: "reply"}
	at := func(e domain.BoundEntry, src string) domain.BoundEntry { e.Source = src; return e }
	bind := func(src domain.BindingSource, types ...string) domain.Binding {
		return domain.Binding{ID: "b", Session: "s", Source: src, Types: types, Target: domain.BindingTarget{Actor: "o"}}
	}

	d, ok := domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindActor, Actor: "r", Descendants: true}, "reply"), at(reply, "c"), &child, &root)
	assert.True(t, ok)
	assert.Equal(t, 1, d)
	_, ok = domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindActor, Actor: "r"}, "reply"), at(reply, "c"), &child, &root)
	assert.False(t, ok, "a descendant needs Descendants")
	_, ok = domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindActor, Actor: "r"}, "status"), at(reply, "r"), &root, &root)
	assert.False(t, ok, "types")
	_, ok = domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindDefinition, Definition: "table"}), at(reply, "r"), &root, &root)
	assert.True(t, ok, "no types: every type")
	_, ok = domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindForest, Actor: "o", Descendants: true}), at(reply, "o"), &other, &other)
	assert.False(t, ok, "the forest leaves the target's own tree out")
	_, ok = domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindForest, Actor: "o", Descendants: true}), at(reply, "c"), &child, &root)
	assert.True(t, ok)
	_, ok = domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindSession}), domain.BoundEntry{Entry: domain.BoundEvent, Type: "participant_joined"}, nil, nil)
	assert.True(t, ok, "a session fact has no actor")
}

// An agent others listen to emits what it heard (docs/2026-10-04-design-agent.md 3d):
// what it emits is its own heard declaration plus the inbound kinds of every
// wiretap that covers it.
func TestHeardKinds(t *testing.T) {
	m := domain.Manifest{App: "rpg", Roots: []string{"table", "chronicler", "supervisor"}, Agents: map[string]domain.AgentDef{
		"table":      {Modules: map[string]json.RawMessage{domain.ModuleHeard: json.RawMessage(`{"kinds":["client_event"]}`)}},
		"chronicler": {Modules: map[string]json.RawMessage{domain.ModuleWiretap: json.RawMessage(`{"source":"table","inbound":["user_msg"]}`)}},
		"supervisor": {Modules: map[string]json.RawMessage{domain.ModuleWiretap: json.RawMessage(`{"source":"*","descendants":true,"events":["park"]}`)}},
		"npc":        {},
	}}
	assert.Equal(t, []string{"client_event", "user_msg"}, m.HeardKinds("table"))
	assert.Nil(t, m.HeardKinds("chronicler"), "an events tap asks for no inbound kinds")
	assert.Nil(t, m.HeardKinds("npc"))

	m.Agents["chronicler"] = domain.AgentDef{Modules: map[string]json.RawMessage{domain.ModuleWiretap: json.RawMessage(`{"source":"*","descendants":true}`)}}
	assert.Equal(t, []string{"child_report", "peer_msg", "user_msg"}, m.HeardKinds("supervisor"), "the forest: every other root, with the default inbound kinds (a subtree's)")
	assert.Nil(t, m.HeardKinds("chronicler"), "not itself")
	assert.Equal(t, []string{"child_report", "peer_msg", "user_msg"}, m.HeardKinds("npc"), "descendants: a definition that is no root")
}

// A wake config's On reads a delivery as the loop presents it: a listener's
// delivery is a wiretap, a session fact a client_event.
func TestWakeKindMatches(t *testing.T) {
	tap := domain.Message{Kind: "reply", FromAgent: "r", Via: &domain.Delivery{Made: domain.MadeByDefinition}}
	assert.True(t, domain.WakeKindMatches(tap, domain.KindWiretap))
	assert.True(t, domain.WakeKindMatches(tap, "reply"))
	report := domain.Message{Kind: domain.KindChildReport, FromAgent: "c", Via: &domain.Delivery{Made: domain.MadeBySpawn}}
	assert.False(t, domain.WakeKindMatches(report, domain.KindWiretap))
	fact := domain.Message{Kind: domain.LedgerEventParticipantJoined, Via: &domain.Delivery{Made: domain.MadeByDefinition}}
	assert.True(t, domain.WakeKindMatches(fact, domain.KindClientEvent))
	assert.False(t, domain.WakeKindMatches(domain.Message{Kind: domain.KindUserMsg}, domain.KindWiretap))
}

// The loop's notes (docs/2026-10-04-design-agent.md decision 3): its own kinds are
// notes of type loop.<kind>; what something outside must hear is emitted as
// well; anything else is emitted as before.
func TestLoopEntries(t *testing.T) {
	notes, sends := domain.LoopEntries([]domain.LedgerEventInput{
		{Kind: domain.LedgerEventCompacted, Payload: json.RawMessage(`{"n":1}`)},
		{Kind: domain.LedgerEventModelFailure, Payload: json.RawMessage(`{"n":2}`)},
		{Kind: "tldr.toolset_loaded", Payload: json.RawMessage(`{"n":3}`)},
	})
	assert.Equal(t, []domain.Note{
		{Type: "loop.context_compacted", Body: json.RawMessage(`{"n":1}`)},
		{Type: "loop.model_failure", Body: json.RawMessage(`{"n":2}`)},
	}, notes)
	require.Len(t, sends, 2)
	assert.Equal(t, domain.Send{To: domain.ToNoOne, Type: domain.LedgerEventModelFailure, Body: json.RawMessage(`{"n":2}`)}, sends[0], "a model failure is also emitted: a parent binds to it")
	assert.Equal(t, "tldr.toolset_loaded", sends[1].Type, "an extension's own kind is emitted as before")
	kind, ok := domain.LoopNoteKind("loop.context_compacted")
	assert.True(t, ok)
	assert.Equal(t, domain.LedgerEventCompacted, kind)
	_, ok = domain.LoopNoteKind("app.x")
	assert.False(t, ok)
}

// A session source that names roles matches only the facts of those roles
// (field report 2026-10-28, finding 9); only a session source names roles.
func TestSessionBindingMatchesItsRoles(t *testing.T) {
	b := domain.Binding{ID: "b", Session: "s1", Source: domain.BindingSource{Kind: domain.BindSession, Roles: []string{"staff"}},
		Types: domain.SessionFactTypes(), Target: domain.BindingTarget{Actor: "r1"}}
	require.NoError(t, b.Validate())
	fact := func(role string) domain.BoundEntry {
		return domain.BoundEntry{Type: domain.LedgerEventParticipantJoined, Entry: domain.BoundEvent, Body: json.RawMessage(`{"participant":"p2","role":"` + role + `"}`)}
	}
	_, ok := domain.MatchBinding(b, fact("staff"), nil, nil)
	assert.True(t, ok, "a staff member's join")
	_, ok = domain.MatchBinding(b, fact("observer"), nil, nil)
	assert.False(t, ok, "an observer's join is not the binding's")
	b.Source.Roles = nil
	_, ok = domain.MatchBinding(b, fact("observer"), nil, nil)
	assert.True(t, ok, "no roles: every fact")
	assert.False(t, domain.FactRoleMatches([]string{"staff"}, json.RawMessage(`{"participant":"p2"}`)), "a fact without a role matches no named role")

	actor := domain.Binding{ID: "b2", Session: "s1", Source: domain.BindingSource{Kind: domain.BindActor, Actor: "a1", Roles: []string{"staff"}},
		Target: domain.BindingTarget{Actor: "r1"}}
	assert.True(t, domain.HasCode(actor.Validate(), domain.CodeInvalidParams), "only a session source names roles")
}

// A stream entry's fields always carry its stream's previous row (prev,
// decimal; "0" for the stream's first), so a reader tells a first row from
// one whose previous row it was not told; fields with no prev, or a
// malformed one, are "not known", never "no hole".
func TestStreamFieldsCarryThePreviousRow(t *testing.T) {
	f := domain.StreamFields(domain.StreamEntry{Pos: 9, Kind: "reply", Payload: json.RawMessage(`{}`), Prev: 7})
	assert.Equal(t, "7", f[domain.StreamFieldPrev])
	prev, ok := domain.StreamPrev(f)
	assert.True(t, ok)
	assert.Equal(t, int64(7), prev)

	first := domain.StreamFields(domain.StreamEntry{Pos: 3, Kind: "reply"})
	prev, ok = domain.StreamPrev(first)
	assert.True(t, ok, "a first row says so")
	assert.Zero(t, prev)

	for _, fields := range []map[string]string{{domain.StreamFieldKind: "reply"}, {domain.StreamFieldPrev: "x"}, {domain.StreamFieldPrev: "-1"}} {
		_, ok := domain.StreamPrev(fields)
		assert.False(t, ok, "%v is not known", fields)
	}
}
