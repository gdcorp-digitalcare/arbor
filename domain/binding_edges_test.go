package domain_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The bindings' edges (docs/2026-11-15-report-mutation-triage-kernel-a.md,
// domain/binding.go): what makes a binding's shape invalid, what each kind
// of source matches and at what depth, what a delivery carries when the
// entry has no body, what a behavior may subscribe to, and who sees an
// entry of which audience.

func TestABindingsShapeIsRefusedWhereItIsWrong(t *testing.T) {
	ok := domain.Binding{ID: "b", Session: "s", Source: domain.BindingSource{Kind: domain.BindActor, Actor: "a"}, Target: domain.BindingTarget{Actor: "t"}}
	require.NoError(t, ok.Validate())
	refuse := func(why string, mut func(b *domain.Binding), wantInReason string) {
		t.Helper()
		b := domain.CloneBinding(ok)
		mut(&b)
		err := b.Validate()
		require.Error(t, err, why)
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), why)
		assert.Contains(t, err.Error(), wantInReason, why)
	}
	refuse("no id", func(b *domain.Binding) { b.ID = "" }, "needs an id")
	refuse("no target", func(b *domain.Binding) { b.Target = domain.BindingTarget{} }, "one actor or one stream")
	refuse("two targets", func(b *domain.Binding) { b.Target = domain.BindingTarget{Actor: "t", Stream: "s"} }, "one actor or one stream")
	refuse("an actor source with no actor", func(b *domain.Binding) { b.Source.Actor = "" }, "names an actor")
	refuse("a forest source with no actor", func(b *domain.Binding) { b.Source = domain.BindingSource{Kind: domain.BindForest} }, "names an actor")
	refuse("a definition source with no definition", func(b *domain.Binding) { b.Source = domain.BindingSource{Kind: domain.BindDefinition} }, "names the definition")
	refuse("an unknown source", func(b *domain.Binding) { b.Source.Kind = "weather" }, "unknown source kind")
	refuse("roles on an actor source", func(b *domain.Binding) { b.Source.Roles = []string{"x"} }, "only a session source names roles")
	refuse("an actor bound to itself", func(b *domain.Binding) { b.Target = domain.BindingTarget{Actor: "a"} }, "its own outbox to itself")

	own := domain.Binding{ID: "b", Session: "s", Source: domain.BindingSource{Kind: domain.BindActor, Actor: "a", Descendants: true}, Target: domain.BindingTarget{Actor: "a"}}
	assert.NoError(t, own.Validate(), "an actor may hear its own descendants")
	stream := domain.Binding{ID: "b", Session: "s", Source: domain.BindingSource{Kind: domain.BindActor, Actor: "a"}, Target: domain.BindingTarget{Stream: "a"}}
	assert.NoError(t, stream.Validate(), "its own outbox to its own stream is the definition's binding")
	assert.NoError(t, domain.Binding{ID: "b", Source: domain.BindingSource{Kind: domain.BindSession}, Target: domain.BindingTarget{Actor: "t"}}.Validate())
}

func TestATypeRuleMatchesAHeardEntryOnlyByItsMessageKind(t *testing.T) {
	heard := json.RawMessage(`{"type":"user_msg","body":{}}`)
	assert.True(t, domain.BindingTypeMatches(nil, "anything", nil), "no types: every type")
	assert.True(t, domain.BindingTypeMatches([]string{"reply"}, "reply", nil))
	assert.True(t, domain.BindingTypeMatches([]string{domain.HeardType("user_msg")}, domain.TypeHeard, heard))
	assert.False(t, domain.BindingTypeMatches([]string{domain.HeardType("peer_msg")}, domain.TypeHeard, heard))
	assert.False(t, domain.BindingTypeMatches([]string{domain.HeardType("user_msg")}, "reply", heard), "only a heard entry is read for the kind it heard")
	assert.False(t, domain.BindingTypeMatches([]string{domain.HeardType("")}, domain.TypeHeard, json.RawMessage(`{"type":""}`)), "a heard entry of no kind matches no kind")
	assert.False(t, domain.BindingTypeMatches([]string{domain.HeardType("user_msg")}, domain.TypeHeard, json.RawMessage(`not json`)))
}

func TestAFactMatchesARoleOnlyByItsOwn(t *testing.T) {
	assert.False(t, domain.FactRoleMatches([]string{""}, json.RawMessage(`{"participant":"p"}`)), "no role is no role, whatever the list holds")
	assert.False(t, domain.FactRoleMatches([]string{""}, json.RawMessage(`not json`)))
	assert.True(t, domain.FactRoleMatches([]string{"staff", "observer"}, json.RawMessage(`{"role":"observer"}`)))
	assert.True(t, domain.FactRoleMatches(nil, json.RawMessage(`not json`)), "no roles: every fact")
}

func TestWhatASourceMatchesAndAtWhatDepth(t *testing.T) {
	root := domain.Agent{ID: "r", SessionID: "s", Path: "/r", DefinitionURN: "app:table:1"}
	child := domain.Agent{ID: "c", SessionID: "s", ParentID: "r", Path: "/r/c", DefinitionURN: "app:worker:1"}
	grand := domain.Agent{ID: "g", SessionID: "s", ParentID: "c", Path: "/r/c/g", DefinitionURN: "app:worker:1"}
	foreign := domain.Agent{ID: "f", SessionID: "other", Path: "/f", DefinitionURN: "app:table:1"}
	reply := domain.BoundEntry{Pos: 9, Entry: domain.BoundOutbox, Type: "reply"}
	bind := func(src domain.BindingSource, target domain.BindingTarget) domain.Binding {
		return domain.Binding{ID: "b", Session: "s", Source: src, Target: target}
	}
	toO := domain.BindingTarget{Actor: "o"}

	// a session source hears facts, never an actor's entry
	sess := bind(domain.BindingSource{Kind: domain.BindSession}, toO)
	_, ok := domain.MatchBinding(sess, reply, &root, &root)
	assert.False(t, ok, "an actor's entry is no session fact")
	// an entry of another session is no one's of this
	_, ok = domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindDefinition, Definition: "table"}, toO), reply, &foreign, &foreign)
	assert.False(t, ok, "another session's actor")
	_, ok = domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindActor, Actor: "f"}, toO), reply, &foreign, &foreign)
	assert.False(t, ok)
	// an actor target never hears its own entries
	_, ok = domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindActor, Actor: "r", Descendants: true}, domain.BindingTarget{Actor: "c"}), reply, &child, &root)
	assert.False(t, ok, "the target is the entry's own actor")

	// a path that was never set reads as the actor alone
	bare := domain.Agent{ID: "bare", SessionID: "s", DefinitionURN: "app:table:1"}
	d, ok := domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindActor, Actor: "bare"}, toO), reply, &bare, &bare)
	assert.True(t, ok, "an actor with no path is its own path")
	assert.Equal(t, 0, d)

	// a definition source: the root of the entry's tree is of that definition, and is a root
	def := bind(domain.BindingSource{Kind: domain.BindDefinition, Definition: "table", Descendants: true}, toO)
	d, ok = domain.MatchBinding(def, reply, &root, &root)
	assert.True(t, ok)
	assert.Equal(t, 0, d)
	d, ok = domain.MatchBinding(def, reply, &child, &root)
	assert.True(t, ok)
	assert.Equal(t, 1, d, "a child is one below the definition's root")
	d, ok = domain.MatchBinding(def, reply, &grand, &root)
	assert.True(t, ok)
	assert.Equal(t, 2, d)
	_, ok = domain.MatchBinding(def, reply, &root, nil)
	assert.False(t, ok, "no root to read the definition from")
	_, ok = domain.MatchBinding(def, reply, &grand, &child)
	assert.False(t, ok, "the root of the tree is the one that has no parent")
	notRoot := domain.Agent{ID: "n", SessionID: "s", ParentID: "r", Path: "/r/n", DefinitionURN: "app:table:1"}
	_, ok = domain.MatchBinding(def, reply, &notRoot, &notRoot)
	assert.False(t, ok, "a row of the definition that has a parent is no root of it")
	_, ok = domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindDefinition, Definition: "desk"}, toO), reply, &root, &root)
	assert.False(t, ok, "another definition")
	_, ok = domain.MatchBinding(bind(domain.BindingSource{Kind: domain.BindDefinition, Definition: "table"}, toO), reply, &child, &root)
	assert.False(t, ok, "a descendant needs Descendants")

	// a source of a kind nobody knows matches nothing
	_, ok = domain.MatchBinding(bind(domain.BindingSource{Kind: "weather", Actor: "r"}, toO), reply, &root, &root)
	assert.False(t, ok)
}

func TestAStreamHearsADescendantOnlyWhenItIsExposed(t *testing.T) {
	root := domain.Agent{ID: "r", SessionID: "s", Path: "/r", DefinitionURN: "app:table:1", Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}}
	hidden := domain.Agent{ID: "c", SessionID: "s", ParentID: "r", Path: "/r/c", DefinitionURN: "app:worker:1"}
	shown := domain.Agent{ID: "e", SessionID: "s", ParentID: "r", Path: "/r/e", DefinitionURN: "app:worker:1", Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}}
	b := domain.StreamBinding(root)
	reply := domain.BoundEntry{Pos: 1, Entry: domain.BoundOutbox, Type: "reply"}
	_, ok := domain.MatchBinding(b, reply, &root, &root)
	assert.True(t, ok)
	_, ok = domain.MatchBinding(b, reply, &hidden, &root)
	assert.False(t, ok, "an unexposed child's outbox is its parent's business")
	d, ok := domain.MatchBinding(b, reply, &shown, &root)
	assert.True(t, ok)
	assert.Equal(t, 1, d)
}

func TestADeliveryOfAnEntryWithNoBodyCarriesNull(t *testing.T) {
	b := domain.Binding{ID: "b", Session: "s", Made: domain.MadeBySpawn, Target: domain.BindingTarget{Actor: "t"}}
	at := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	src := domain.Agent{ID: "a", DefinitionURN: "app:worker:1"}
	m := domain.DeliveryMessage(b, domain.BoundEntry{Pos: 4, Source: "a", Entry: domain.BoundOutbox, Type: "reply", At: at}, &src, 1)
	assert.JSONEq(t, `null`, string(m.Payload))
	assert.Equal(t, domain.DeliveryID("b", 4), m.ID)
	assert.Equal(t, "app:worker:1", m.Via.SourceURN)
	assert.Equal(t, 1, m.Via.Depth)
	m = domain.DeliveryMessage(b, domain.BoundEntry{Pos: 5, Source: "a", Type: "reply", Body: json.RawMessage(`1`), At: at}, nil, 0)
	assert.Equal(t, `1`, string(m.Payload), "a one-byte body is a body")
	assert.Empty(t, m.Via.SourceURN)
	m = domain.DeliveryMessage(b, domain.BoundEntry{Pos: 6, Type: "reply", Body: json.RawMessage(`{"x":1}`), At: at}, nil, 0)
	assert.JSONEq(t, `{"x":1}`, string(m.Payload))
}

func TestWhatABehaviorMaySubscribeTo(t *testing.T) {
	from := domain.Agent{ID: "me", SessionID: "s", ParentID: "boss"}
	kid := domain.Agent{ID: "kid", SessionID: "s", ParentID: "me"}
	stranger := domain.Agent{ID: "str", SessionID: "s"}
	lookup := func(id string) (*domain.Agent, error) {
		switch id {
		case "kid":
			return &kid, nil
		case "str":
			return &stranger, nil
		case "down":
			return nil, errors.New("store down")
		}
		return nil, nil
	}
	own := func(src domain.BindingSource) domain.Binding {
		return domain.Binding{ID: "b", Session: "s", Source: src, Target: domain.BindingTarget{Actor: "me"}}
	}

	assert.NoError(t, domain.CheckSubscribe(from, own(domain.BindingSource{Kind: domain.BindActor, Actor: "kid"}), lookup), "a child's address is held")
	err := domain.CheckSubscribe(from, domain.Binding{ID: "", Source: domain.BindingSource{Kind: domain.BindActor, Actor: "kid"}, Target: domain.BindingTarget{Actor: "me"}}, lookup)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "the shape is checked first: %v", err)
	err = domain.CheckSubscribe(from, domain.Binding{ID: "b", Source: domain.BindingSource{Kind: domain.BindActor, Actor: "kid"}, Target: domain.BindingTarget{Actor: "other"}}, lookup)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a behavior subscribes itself")
	err = domain.CheckSubscribe(from, own(domain.BindingSource{Kind: domain.BindActor, Actor: "str"}), lookup)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "an address it does not hold")
	err = domain.CheckSubscribe(from, own(domain.BindingSource{Kind: domain.BindActor, Actor: "ghost"}), lookup)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "no such row")
	err = domain.CheckSubscribe(from, own(domain.BindingSource{Kind: domain.BindActor, Actor: "down"}), lookup)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "store down", "the lookup's own failure is the answer")

	session := own(domain.BindingSource{Kind: domain.BindSession})
	err = domain.CheckSubscribe(from, session, lookup)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "only the definition makes a session source")
	supervisor := from
	supervisor.Granted = []domain.Address{domain.AddressSession}
	assert.NoError(t, domain.CheckSubscribe(supervisor, session, lookup), "the holder of @session may")
}

func TestASpawnedChildIsTheSpawnersToAddressInTheSameStep(t *testing.T) {
	from := domain.Agent{ID: "me", SessionID: "s"}
	spawn := domain.Send{To: "kid", Type: "boot", Grant: []domain.Address{domain.PeersAddress("crew")}, Spawn: &domain.ChildSpec{Agent: domain.Agent{ID: "ignored", SessionID: "x", ParentID: "y"}}}
	var asked []string
	lookup := domain.WithSpawned(from, []domain.Send{{To: "note", Type: "m"}, spawn}, func(id string) (*domain.Agent, error) {
		asked = append(asked, id)
		return nil, nil
	})
	got, err := lookup("kid")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "kid", got.ID, "the send's addressee names the row")
	assert.Equal(t, "s", got.SessionID)
	assert.Equal(t, "me", got.ParentID)
	assert.Equal(t, []domain.Address{domain.PeersAddress("crew")}, got.Granted)
	assert.Empty(t, asked, "a row the step creates is not read from the store")
	got, err = lookup("other")
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.Equal(t, []string{"other"}, asked)
}

func TestWhoSeesAnEntryOfWhichAudience(t *testing.T) {
	p2 := &domain.Participant{ID: "p2", Role: "player"}
	// no one sees what is for no one, the journal reader included
	assert.False(t, domain.ForNone.Admits(nil, true))
	assert.False(t, domain.ForNone.Admits(p2, true))
	assert.False(t, domain.ForNone.Admits(p2, false))
	// everyone sees what is for everyone, with or without being a participant
	assert.True(t, domain.ForAll.Admits(nil, false))
	assert.True(t, domain.ForEveryone.Admits(nil, false))
	assert.True(t, domain.ForEveryone.Admits(p2, false))
	// a whisper or a role's line is for its own, or the journal
	assert.False(t, domain.ForParticipant("p2").Admits(nil, false))
	assert.True(t, domain.ForParticipant("p2").Admits(nil, true))
	assert.True(t, domain.ForParticipant("p2").Admits(p2, false))
	assert.False(t, domain.ForParticipant("p3").Admits(p2, false))
	assert.True(t, domain.ForRole("player").Admits(p2, false))
	assert.False(t, domain.ForRole("gm").Admits(p2, false))
	assert.False(t, domain.EntryFor("junk").Admits(p2, false))
}

func TestAStreamEntrysFieldsCarryItsAudienceAndTheTimeItWasWritten(t *testing.T) {
	at := time.Date(2026, 11, 15, 12, 30, 0, 123, time.FixedZone("x", 3600))
	f := domain.StreamFields(domain.StreamEntry{Kind: "reply", Payload: json.RawMessage(`{}`), For: domain.ForParticipant("p2"), CreatedAt: at, Prev: 3})
	assert.Equal(t, "participant:p2", f[domain.StreamFieldFor])
	assert.Equal(t, "2026-11-15T11:30:00.000000123Z", f[domain.StreamFieldAt], "in UTC, to the nanosecond")
	assert.Equal(t, "3", f[domain.StreamFieldPrev])
	plain := domain.StreamFields(domain.StreamEntry{Kind: "reply", Payload: json.RawMessage(`{}`)})
	assert.NotContains(t, plain, domain.StreamFieldFor, "for all: no audience field")
	assert.NotContains(t, plain, domain.StreamFieldAt, "never written: no time")
	none := domain.StreamFields(domain.StreamEntry{Kind: "fact", For: domain.ForNone})
	assert.Equal(t, "@none", none[domain.StreamFieldFor])
}
