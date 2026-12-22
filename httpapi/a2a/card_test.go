package a2a_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi/a2a"
)

func cardManifest(d *domain.Describe, ann map[string]json.RawMessage, typed bool) domain.Manifest {
	def := domain.AgentDef{Modules: map[string]json.RawMessage{}, Describe: d}
	if typed {
		def.Reply = &domain.ReplyDecl{Schema: json.RawMessage(`{"type":"object"}`)}
	}
	return domain.Manifest{App: "desk", Roots: []string{"front"},
		Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front", Annotations: ann}}},
		Agents:  map[string]domain.AgentDef{"front": def}}
}

func cardJSON(t *testing.T, c a2a.AgentCard) map[string]any {
	t.Helper()
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

// A root that says nothing of itself gets a card from its name: the
// interface under the root's path, streaming and pushes, text in and out,
// one skill named for the root and tagged with the app, a bearer token
// required.
func TestTheCardOfARootThatSaysNothing(t *testing.T) {
	c := a2a.Card(a2a.CardInput{Manifest: cardManifest(nil, nil, false), Ingress: "agents", Root: "front", Version: "1.4.0", BaseURL: "https://node.test/"})
	got := cardJSON(t, c)
	assert.Equal(t, "front", got["name"])
	assert.Equal(t, "front, an agent of desk", got["description"])
	assert.Equal(t, "1.4.0", got["version"])
	assert.Equal(t, []any{map[string]any{"url": "https://node.test/v1/apps/desk/ingress/agents/roots/front/a2a", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}}, got["supportedInterfaces"])
	assert.Equal(t, map[string]any{"streaming": true, "pushNotifications": true}, got["capabilities"])
	assert.Equal(t, []any{"text/plain"}, got["defaultInputModes"])
	assert.Equal(t, []any{"text/plain"}, got["defaultOutputModes"])
	assert.Equal(t, []any{map[string]any{"id": "front", "name": "front", "description": "front, an agent of desk", "tags": []any{"desk"}}}, got["skills"])
	assert.Equal(t, map[string]any{"bearer": map[string]any{"httpAuthSecurityScheme": map[string]any{"scheme": "Bearer", "bearerFormat": "JWT"}}}, got["securitySchemes"])
	assert.Equal(t, []any{map[string]any{"schemes": map[string]any{"bearer": map[string]any{"list": []any{}}}}}, got["securityRequirements"])
	for _, k := range []string{"provider", "documentationUrl", "iconUrl"} {
		assert.NotContains(t, got, k)
	}
}

// A root's describe names it, describes it and gives its skill's tags and
// examples; its own typed reply adds nothing to what the agent answers in
// (the task root's does: TestTheCardOfAComposition).
func TestTheCardReadsTheDescribe(t *testing.T) {
	d := &domain.Describe{Summary: "The front desk", Description: "Answers order questions.", Tags: []string{"support"}, Examples: []string{"Where is my order?"}}
	got := cardJSON(t, a2a.Card(a2a.CardInput{Manifest: cardManifest(d, nil, true), Ingress: "agents", Root: "front", Version: "2.0.0", BaseURL: "http://localhost:8080"}))
	assert.Equal(t, "The front desk", got["name"])
	assert.Equal(t, "Answers order questions.", got["description"])
	assert.Equal(t, []any{"text/plain"}, got["defaultOutputModes"])
	assert.Equal(t, []any{map[string]any{"id": "front", "name": "The front desk", "description": "Answers order questions.", "tags": []any{"support"}, "examples": []any{"Where is my order?"}}}, got["skills"])

	// a summary alone describes it too
	got = cardJSON(t, a2a.Card(a2a.CardInput{Manifest: cardManifest(&domain.Describe{Summary: "The desk"}, nil, false), Ingress: "agents", Root: "front", BaseURL: "http://x"}))
	assert.Equal(t, "The desk", got["description"])
}

// The a2a annotations replace the skills and give the provider, the
// documentation and the icon; another consumer's are not read.
func TestTheCardReadsTheA2AAnnotations(t *testing.T) {
	ann := map[string]json.RawMessage{
		"a2a.skills":           json.RawMessage(`[{"id":"refunds","name":"Refunds","description":"Issues refunds.","tags":["money"]}]`),
		"a2a.provider":         json.RawMessage(`{"organization":"Acme","url":"https://acme.test"}`),
		"a2a.documentationUrl": json.RawMessage(`"https://acme.test/docs"`),
		"a2a.iconUrl":          json.RawMessage(`"https://acme.test/icon.png"`),
		"ui.name":              json.RawMessage(`"not this"`),
	}
	got := cardJSON(t, a2a.Card(a2a.CardInput{Manifest: cardManifest(nil, ann, false), Ingress: "agents", Root: "front", BaseURL: "http://x"}))
	assert.Equal(t, []any{map[string]any{"id": "refunds", "name": "Refunds", "description": "Issues refunds.", "tags": []any{"money"}}}, got["skills"])
	assert.Equal(t, map[string]any{"organization": "Acme", "url": "https://acme.test"}, got["provider"])
	assert.Equal(t, "https://acme.test/docs", got["documentationUrl"])
	assert.Equal(t, "https://acme.test/icon.png", got["iconUrl"])
	assert.Equal(t, "front", got["name"])
}

// compositionManifest is an A2A agent as the SDK's a2a() builder writes it:
// the desk (context) and the ticket (task, by key) with a peer edge, the
// ticket spawning a described refunds agent and an undescribed helper,
// writing a text kind and a structured one.
func compositionManifest(taskDescribe *domain.Describe, typedTask bool) domain.Manifest {
	ann := func(kv ...string) map[string]json.RawMessage {
		out := map[string]json.RawMessage{}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i]], _ = json.Marshal(kv[i+1])
		}
		return out
	}
	ticket := domain.AgentDef{Instance: "key", Describe: taskDescribe, Modules: map[string]json.RawMessage{
		"subagents": json.RawMessage(`{"templates":[{"template":"refunds"},{"template":"helper"}]}`),
		"artifacts": json.RawMessage(`{"kinds":["note","sheet"],"write":["note","sheet"]}`),
	}}
	if typedTask {
		ticket.Reply = &domain.ReplyDecl{Schema: json.RawMessage(`{"type":"object"}`)}
	}
	return domain.Manifest{App: "desk", Roots: []string{"front", "ticket"},
		Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{
			{Root: "front", Annotations: ann("a2a.role", "context", "a2a.task", "ticket")},
			{Root: "ticket", Annotations: ann("a2a.role", "task")}}},
		Peers: []domain.PeerEdge{{From: "ticket", To: "front"}},
		Uses:  map[string]json.RawMessage{"artifacts": json.RawMessage(`{"kinds":{"note":{"mime":"text/plain"},"sheet":{"schema":{"type":"object"}}}}`)},
		Agents: map[string]domain.AgentDef{
			"front":   {Modules: map[string]json.RawMessage{}, Describe: &domain.Describe{Summary: "The desk"}},
			"ticket":  ticket,
			"refunds": {Modules: map[string]json.RawMessage{}, Describe: &domain.Describe{Summary: "Refunds", Tags: []string{"money"}}, Reply: &domain.ReplyDecl{Schema: json.RawMessage(`{"type":"object"}`)}},
			"helper":  {Modules: map[string]json.RawMessage{}},
		}}
}

// The skills of a composition (owner, 2026-11-07): the task root's own
// describe, then each described definition it may spawn (JSON out for a
// typed one); with neither, the context root's one skill. The output modes
// are the task's: JSON for a typed task, the kinds it writes.
func TestTheCardOfAComposition(t *testing.T) {
	m := compositionManifest(&domain.Describe{Summary: "Tickets", Description: "Works a ticket."}, true)
	got := cardJSON(t, a2a.Card(a2a.CardInput{Manifest: m, Ingress: "agents", Root: "front", BaseURL: "http://x"}))
	assert.Equal(t, "The desk", got["name"])
	assert.Equal(t, []any{
		map[string]any{"id": "ticket", "name": "Tickets", "description": "Works a ticket.", "tags": []any{"desk"}, "outputModes": []any{"text/plain", "application/json"}},
		map[string]any{"id": "refunds", "name": "Refunds", "description": "Refunds", "tags": []any{"money"}, "outputModes": []any{"text/plain", "application/json"}},
	}, got["skills"])
	assert.Equal(t, []any{"text/plain", "application/json"}, got["defaultOutputModes"], "a typed task, and the structured kind")

	m = compositionManifest(nil, false)
	m.Agents["refunds"] = domain.AgentDef{Modules: map[string]json.RawMessage{}}
	got = cardJSON(t, a2a.Card(a2a.CardInput{Manifest: m, Ingress: "agents", Root: "front", BaseURL: "http://x"}))
	assert.Equal(t, []any{map[string]any{"id": "front", "name": "The desk", "description": "The desk", "tags": []any{"desk"}}}, got["skills"], "nothing described below: the context's skill")
	assert.Equal(t, []any{"text/plain", "application/json"}, got["defaultOutputModes"], "text/plain from the note kind, JSON from the sheet")
}

// The a2a kind admits a manifest with at least one A2A agent: a context
// root naming a task root instanced by a key, with a peer edge from it;
// anything short of that is refused with the one detail.
func TestTheA2AAdmission(t *testing.T) {
	m := compositionManifest(nil, false)
	assert.Equal(t, []a2a.Agent{{Context: "front", Task: "ticket"}}, a2a.Agents(m))
	assert.Empty(t, a2a.Admits(m, "ingresses.agents.kind"))
	breaks := map[string]func(m *domain.Manifest){
		"no annotations":   func(m *domain.Manifest) { m.Session.Exposed = []domain.ExposedRoot{{Root: "front"}, {Root: "ticket"}} },
		"no peer edge":     func(m *domain.Manifest) { m.Peers = nil },
		"a task by role":   func(m *domain.Manifest) { d := m.Agents["ticket"]; d.Instance = "role"; m.Agents["ticket"] = d },
		"task not exposed": func(m *domain.Manifest) { m.Session.Exposed = m.Session.Exposed[:1] },
	}
	for name, br := range breaks {
		m := compositionManifest(nil, false)
		br(&m)
		assert.Equal(t, []domain.Detail{domain.FieldDetail("ingresses.agents.kind", "no_a2a_agents", a2a.NoAgents)}, a2a.Admits(m, "ingresses.agents.kind"), name)
	}
	_, ok := a2a.AgentAt(compositionManifest(nil, false), "ticket")
	assert.False(t, ok, "a task root is no agent of its own")
}
