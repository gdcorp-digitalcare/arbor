package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestManifestDeclaresModulesAndGrantsActions(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(`{
		"app": "abc", "roots": ["r"], "session": {"roles": {
			"player": {"max": 4, "principal": true, "may": ["memory.read", "counter.*"]},
			"gm": {"max": 1, "may": ["memory.*"]},
			"watcher": {"max": 9}
		}, "exposed": ["r"]}, "agents": {"r": {"modules": {}}},
		"uses": {"memory": {"scopes": ["actor"]}, "counter": null}
	}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"counter", "memory"}, m.UsedModules())
	assert.JSONEq(t, `{"scopes":["actor"]}`, string(m.Uses["memory"]))
	assert.Equal(t, map[string][]string{"player": {"memory.read", "counter.*"}, "gm": {"memory.*"}}, m.ModuleGrants(),
		"a role that grants nothing is absent")
}

func TestManifestRefusesMalformedModuleNamesAndGrants(t *testing.T) {
	_, err := domain.ParseManifest(json.RawMessage(`{
		"app": "abc", "roots": ["r"], "session": {"roles": {"player": {"max": 1, "principal": true, "may": ["memory", "memory.Read", "*", "memory.read", "artifacts.read:sheet", "artifacts.read:", "artifacts.*:sheet"]}}, "exposed": ["r"]}, "agents": {"r": {"modules": {}}},
		"uses": {"Memory": {}}
	}`))
	require.Error(t, err)
	var fields []string
	for _, d := range domain.As(err).Details {
		fields = append(fields, d.Field+":"+d.Code)
	}
	assert.ElementsMatch(t, []string{
		"uses.Memory:format.module",
		"session.roles.player.may[0]:format.action",
		"session.roles.player.may[1]:format.action",
		"session.roles.player.may[2]:format.action",
		"session.roles.player.may[5]:format.action",
		"session.roles.player.may[6]:format.action",
	}, fields)
}

func TestGrantsAllow(t *testing.T) {
	assert.True(t, domain.GrantsAllow([]string{"memory.read"}, "memory.read"))
	assert.True(t, domain.GrantsAllow([]string{"memory.*"}, "memory.write"))
	assert.False(t, domain.GrantsAllow([]string{"memory.*"}, "memorybank.write"), "a wildcard is one module's")
	assert.False(t, domain.GrantsAllow([]string{"memory.read"}, "memory.write"))
	assert.False(t, domain.GrantsAllow(nil, "memory.read"), "no grant: closed")

	// an action narrowed to one item (an artifact kind)
	assert.True(t, domain.GrantsAllow([]string{"artifacts.read:sheet"}, "artifacts.read:sheet"))
	assert.False(t, domain.GrantsAllow([]string{"artifacts.read:sheet"}, "artifacts.read:gm_lore"), "another item")
	assert.True(t, domain.GrantsAllow([]string{"artifacts.read"}, "artifacts.read:gm_lore"), "the plain action is every item")
	assert.True(t, domain.GrantsAllow([]string{"artifacts.*"}, "artifacts.write:sheet"))
	assert.True(t, domain.GrantsAllow([]string{"artifacts.read:sheet"}, "artifacts.read"), "a route's plain check: the caller may read some item")
	assert.False(t, domain.GrantsAllow([]string{"artifacts.read:sheet"}, "artifacts.write"))
	assert.False(t, domain.GrantsAllow([]string{"artifacts.read:sheet"}, "artifacts.write:sheet"))
	assert.Equal(t, "artifacts.write:sheet", domain.QualifiedAction("artifacts.write", "sheet"))

	participant := &domain.Participant{ID: "p1", Role: "player"}
	assert.True(t, domain.Caller{Kind: domain.CallerOperator}.May("memory.write"), "an operator may do every action")
	assert.True(t, domain.Caller{Kind: domain.CallerService}.May("memory.write"), "so may a service")
	assert.False(t, domain.Caller{Grants: []string{"memory.*"}}.May("memory.read"), "grants without a standing are nothing")
	assert.True(t, domain.Caller{Participant: participant, Grants: []string{"memory.*"}}.May("memory.read"))
	assert.False(t, domain.Caller{Participant: participant}.May("memory.read"))
}

func TestSessionParamsCarryUsesAndGrants(t *testing.T) {
	s := domain.Session{Definition: domain.Definition{Params: json.RawMessage(`{"vars":{},"uses":{"counter":{"start":1}},"may":{"player":["counter.read"]}}`)}}
	p := domain.ParamsOf(s)
	assert.JSONEq(t, `{"start":1}`, string(p.Uses["counter"]))
	assert.Equal(t, []string{"counter.read"}, p.May["player"])
	assert.Empty(t, domain.ParamsOf(domain.Session{}).Uses)
}
