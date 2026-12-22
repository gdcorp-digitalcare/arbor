package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A peer edge between two roots (model.md §2.1): the sender's row holds the
// recipient's definition address (domain.RootAddress), both rows with no
// parent. Holds and CheckSends need nothing else: the edge's direction is
// accepted, the other refused. A spawn cannot cross it (a spawned child's
// parent is always the sender), and a terminate across it is a plain
// message: only a parent or a holder of @session closes an actor
// (domain.Terminates).
func TestPeerEdgeBetweenRoots(t *testing.T) {
	rows := map[string]domain.Agent{
		"front":     {ID: "front", SessionID: "s", DefinitionURN: "support:front:1", Name: "front"},
		"assistant": {ID: "assistant", SessionID: "s", DefinitionURN: "support:assistant:1", Name: "assistant", Granted: []domain.Address{domain.RootAddress("front")}},
		"kid":       {ID: "kid", SessionID: "s", ParentID: "front", DefinitionURN: "support:front:1"},
		"elsewhere": {ID: "elsewhere", SessionID: "s2"},
	}
	front, assistant := rows["front"], rows["assistant"]
	assert.True(t, domain.Holds(assistant, front), "the edge's direction")
	assert.False(t, domain.Holds(front, assistant), "not the other")
	assert.False(t, domain.Holds(assistant, rows["kid"]), "nor the recipient's children, even of its definition")

	steer := domain.Send{To: "front", Type: "steer", Body: json.RawMessage(`{"hint":"ask for the order id"}`)}
	require.NoError(t, domain.CheckSends(assistant, []domain.Send{steer}, lookupIn(rows)))
	back := domain.Send{To: "assistant", Type: "steer", Body: json.RawMessage(`{}`)}
	assert.True(t, domain.HasCode(domain.CheckSends(front, []domain.Send{back}, lookupIn(rows)), domain.CodeNotAddressable), "no edge back")

	// a spawn names the sender as the child's parent: the child lands in
	// the sender's own tree, never under the peer
	spawn := domain.SpawnSend(domain.Agent{ID: "new", DefinitionURN: "support:helper:1"}, domain.Message{ID: "boot", Kind: domain.KindBoot, Payload: json.RawMessage(`{}`)})
	require.NoError(t, domain.CheckSends(assistant, []domain.Send{spawn}, lookupIn(rows)))
	child := domain.Agent{ID: "new", SessionID: "s", ParentID: "assistant"}
	assert.False(t, domain.Holds(front, child), "the spawned child is the sender's, not the peer's")

	// a terminate across the edge commits as a message, never a close
	term := domain.Send{To: "front", Type: string(domain.KindTerminate), Body: json.RawMessage(`{}`)}
	require.NoError(t, domain.CheckSends(assistant, []domain.Send{term}, lookupIn(rows)))
	assert.False(t, domain.Terminates(assistant, front, term), "only a parent or a holder of @session closes an actor")
}

// The definition address (model.md §2.1 "Peer edges"): @root:<def> stands
// for every root row of that definition in the holder's session, the
// singleton's or each instance's, whatever its key; never a child of that
// definition, a row of another definition, or a row of another session.
func TestRootAddress_ReachesEveryRootRowOfItsDefinition(t *testing.T) {
	assert.Equal(t, domain.Address("@root:bot"), domain.RootAddress("bot"))
	def, ok := domain.RootAddress("assistant").RootDefinition()
	assert.True(t, ok)
	assert.Equal(t, "assistant", def)
	for _, a := range []domain.Address{"bot", domain.PeersAddress("g"), domain.AddressSession, domain.ToOutside} {
		_, ok := a.RootDefinition()
		assert.False(t, ok, "%s is not a definition address", a)
	}
	assert.False(t, domain.RootAddress("bot").IsActor(), "a definition address is not an actor's")

	bot := domain.Agent{ID: "r-bot", SessionID: "s", DefinitionURN: "support:bot:1", Name: "bot", Granted: []domain.Address{domain.RootAddress("assistant")}}
	p1 := domain.Agent{ID: "r-a1", SessionID: "s", DefinitionURN: "support:assistant:1", Name: domain.InstanceName("assistant", "p1"), InstanceKey: "p1", Granted: []domain.Address{domain.RootAddress("bot")}}
	p2 := domain.Agent{ID: "r-a2", SessionID: "s", DefinitionURN: "support:assistant:1", Name: domain.InstanceName("assistant", "p2"), InstanceKey: "p2", Granted: []domain.Address{domain.RootAddress("bot")}}
	other := domain.Agent{ID: "r-desk", SessionID: "s", DefinitionURN: "support:desk:1", Name: "desk"}
	child := domain.Agent{ID: "c-1", SessionID: "s", ParentID: "r-desk", DefinitionURN: "support:assistant:1"}
	elsewhere := domain.Agent{ID: "r-a9", SessionID: "s2", DefinitionURN: "support:assistant:1", Name: domain.InstanceName("assistant", "p1"), InstanceKey: "p1"}
	singletonElsewhere := domain.Agent{ID: "r-bot2", SessionID: "s2", DefinitionURN: "support:bot:1", Name: "bot"}

	assert.True(t, domain.Holds(p1, bot), "an instance to the singleton")
	assert.True(t, domain.Holds(p2, bot), "every instance holds it")
	assert.True(t, domain.Holds(bot, p1), "the singleton to an instance")
	assert.True(t, domain.Holds(bot, p2), "any key")
	assert.False(t, domain.Holds(bot, other), "a row of another definition")
	assert.False(t, domain.Holds(bot, child), "a child of that definition is no root")
	assert.False(t, domain.Holds(bot, elsewhere), "an instance of another session")
	assert.False(t, domain.Holds(p1, singletonElsewhere), "a singleton of another session")
	assert.False(t, domain.Holds(p1, p2), "no edge between the instances")

	rows := map[string]domain.Agent{"r-bot": bot, "r-a1": p1, "r-a2": p2, "r-desk": other}
	require.NoError(t, domain.CheckSends(bot, []domain.Send{{To: "r-a1", Type: "steer"}, {To: "r-a2", Type: "steer"}}, lookupIn(rows)))
	assert.True(t, domain.HasCode(domain.CheckSends(bot, []domain.Send{{To: "r-desk", Type: "steer"}}, lookupIn(rows)), domain.CodeNotAddressable))
}

// A definition address is held, never sent to, and never handed on: a
// send's Grant refuses it as it refuses an outbox (req.invalid), and the
// edge stays the bundle's to declare.
func TestRootAddress_IsNeverSentToNorHandedOn(t *testing.T) {
	assert.True(t, domain.HasCode(domain.CheckSendShape(domain.Send{To: domain.RootAddress("bot"), Type: "steer"}), "req.invalid"))
	err := domain.CheckSendShape(domain.Send{To: "r-a1", Type: "steer", Grant: []domain.Address{domain.RootAddress("bot")}})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	spawn := domain.SpawnSend(domain.Agent{ID: "new", DefinitionURN: "support:helper:1"}, domain.Message{ID: "boot", Kind: domain.KindBoot, Payload: json.RawMessage(`{}`)})
	spawn.Grant = []domain.Address{domain.RootAddress("bot")}
	assert.True(t, domain.HasCode(domain.CheckSendShape(spawn), "req.invalid"), "a parent does not hand its edge to a child")
}

// A root's name as a send's to (model.md §2.1 "Naming the recipient"):
// the singleton's row by its name; an instance by <definition>[<key>],
// the open one of that key; every open instance by <definition>[*], in
// creation order (zero is no error). Anything else is not a root's name.
func TestResolveRootName(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(`{
	  "app": "support", "roots": ["bot", "assistant"], "session": {"exposed": ["bot", "assistant"]},
	  "agents": {"bot": {"modules": {}}, "assistant": {"modules": {}, "instance": "participant"}},
	  "peers": [{"from": "assistant", "to": "bot"}, {"from": "bot", "to": "assistant"}]
	}`))
	require.NoError(t, err)
	t0 := time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC)
	inst := func(id, key string, at time.Duration, status domain.AgentStatus) domain.Agent {
		return domain.Agent{ID: id, SessionID: "s", DefinitionURN: "support:assistant:1", Name: domain.InstanceName("assistant", key), InstanceKey: key, Status: status, CreatedAt: t0.Add(at)}
	}
	bot := domain.Agent{ID: "r-bot", SessionID: "s", DefinitionURN: "support:bot:1", Name: "bot", Status: domain.AgentRunning, CreatedAt: t0}
	rows := []domain.Agent{bot, inst("r-p2", "p2", 2*time.Second, domain.AgentRunning), inst("r-p1-old", "p1", time.Second, domain.AgentClosed), inst("r-p1", "p1", 3*time.Second, domain.AgentRunning)}

	resolve := func(to string) ([]string, bool, error) { return domain.ResolveRootName(m, bot, rows, to) }

	ids, named, err := resolve("bot")
	require.NoError(t, err)
	assert.True(t, named)
	assert.Equal(t, []string{"r-bot"}, ids)

	ids, named, err = resolve("assistant[p1]")
	require.NoError(t, err)
	assert.True(t, named)
	assert.Equal(t, []string{"r-p1"}, ids, "the open instance of the key, never a closed one")

	_, named, err = resolve("assistant[p3]")
	assert.True(t, named)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "no open instance: a send never makes one (%v)", err)

	ids, named, err = resolve("assistant[*]")
	require.NoError(t, err)
	assert.True(t, named)
	assert.Equal(t, []string{"r-p2", "r-p1"}, ids, "every open instance, in creation order")

	ids, named, err = domain.ResolveRootName(m, bot, rows[:1], "assistant[*]")
	require.NoError(t, err)
	assert.True(t, named)
	assert.Empty(t, ids, "no instances: no sends, no error")

	for _, given := range []string{"r-bot", "parent", "helper", "assistant", "bot[p1]", "nobody[*]", "assistant[]", "assistant[p1"} {
		ids, named, err := resolve(given)
		require.NoError(t, err, given)
		assert.False(t, named, "%s is taken as given", given)
		assert.Nil(t, ids)
	}

	ids, named, err = domain.ResolveRootName(m, bot, nil, "bot")
	assert.True(t, named)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "a singleton with no row (%v)", err)
	assert.Nil(t, ids)

	assert.Equal(t, []domain.Agent{rows[1], rows[3]}, domain.OpenInstances(rows, "assistant"))
	assert.Empty(t, domain.OpenInstances(rows, "bot"), "a singleton has no instances")
}

// The same names over what the sender holds instead of a manifest (the
// loop's send tool): only a definition it holds an edge to is a name, and
// HeldRootNames spells them for a tool's description.
func TestResolveHeldRootName(t *testing.T) {
	t0 := time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC)
	bot := domain.Agent{ID: "r-bot", SessionID: "s", DefinitionURN: "support:bot:1", Name: "bot", Granted: []domain.Address{domain.RootAddress("desk"), domain.RootAddress("assistant")}}
	desk := domain.Agent{ID: "r-desk", SessionID: "s", DefinitionURN: "support:desk:1", Name: "desk"}
	p1 := domain.Agent{ID: "r-p1", SessionID: "s", DefinitionURN: "support:assistant:1", Name: "assistant[p1]", InstanceKey: "p1", Status: domain.AgentRunning, CreatedAt: t0}
	rows := []domain.Agent{bot, desk, p1}

	ids, named, err := domain.ResolveHeldRootName(bot, rows, "desk")
	require.NoError(t, err)
	assert.True(t, named)
	assert.Equal(t, []string{"r-desk"}, ids)
	ids, named, err = domain.ResolveHeldRootName(bot, rows, "assistant[*]")
	require.NoError(t, err)
	assert.True(t, named)
	assert.Equal(t, []string{"r-p1"}, ids)
	_, named, err = domain.ResolveHeldRootName(bot, rows, "assistant[p2]")
	assert.True(t, named)
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable))
	_, named, err = domain.ResolveHeldRootName(p1, rows, "bot")
	require.NoError(t, err)
	assert.False(t, named, "no edge, no name: taken as given")

	assert.Equal(t, []string{"desk", "assistant[<key>]", "assistant[*]"}, domain.HeldRootNames(bot, rows))
	assert.Empty(t, domain.HeldRootNames(p1, rows))
}

func TestParseRootName(t *testing.T) {
	type parsed struct {
		def, key string
		ok       bool
	}
	for in, want := range map[string]parsed{
		"bot":           {"bot", "", true},
		"assistant[p2]": {"assistant", "p2", true},
		"assistant[*]":  {"assistant", "*", true},
		"a[b[c]":        {},
		"assistant[]":   {},
		"[p2]":          {},
		"assistant[p2":  {},
		"assistant]":    {},
		"":              {},
	} {
		def, key, ok := domain.ParseRootName(in)
		assert.Equal(t, want, parsed{def, key, ok}, in)
	}
	def, key, ok := domain.ParseRootName(domain.InstanceName("assistant", "p2"))
	assert.Equal(t, parsed{"assistant", "p2", true}, parsed{def, key, ok}, "the inverse of InstanceName")
}
