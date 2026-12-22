package echo

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func step(t *testing.T, agent domain.Agent, due ...domain.Message) domain.Step {
	t.Helper()
	turn, err := Behavior{}.Receive(context.Background(), domain.Activation{Agent: agent, Batch: due})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	return out
}

func entries(t *testing.T, out domain.Step) []map[string]any {
	t.Helper()
	var es []map[string]any
	require.NoError(t, json.Unmarshal(out.Recorded, &es))
	return es
}

// An exposed agent with a parent would reply to anything; a listener's
// delivery (the entry itself, docs/2026-10-04-design-agent.md 3d) is the exception: it
// is journaled as an observation and never answered.
func TestWiretapIsJournaledNeverAnswered(t *testing.T) {
	agent := domain.Agent{
		ID: "obs", SessionID: "s", ParentID: "parent", DefinitionURN: "care:observer:1", Status: domain.AgentRunning,
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{"path":"/obs","admits":["customer"]}`)},
	}
	tap := domain.Message{Kind: "reply", FromAgent: "src-1", SessionID: "s", Payload: json.RawMessage(`{"text":"hello"}`),
		Via: &domain.Delivery{Made: domain.MadeByDefinition, Entry: domain.BoundOutbox, Pos: 7, Depth: 1, SourceURN: "care:front:1"}}
	heard := domain.Message{Kind: domain.TypeHeard, FromAgent: "src-1", SessionID: "s", Payload: json.RawMessage(`{"type":"user_msg","body":{"text":"hi"}}`),
		Via: &domain.Delivery{Made: domain.MadeByDefinition, Entry: domain.BoundEvent, Pos: 6, Depth: 1, SourceURN: "care:front:1"}}

	out := step(t, agent, heard, tap)

	assert.True(t, out.Done)
	assert.Empty(t, out.Send, "an observer never echoes")
	assert.Empty(t, out.Status)
	assert.Equal(t, []map[string]any{
		{"role": "observer", "source": "src-1", "direction": "in", "kind": "user_msg", "text": "hi"},
		{"role": "observer", "source": "src-1", "direction": "out", "kind": "reply", "text": "hello"},
	}, entries(t, out))
}

func TestUserMessageStillEchoes(t *testing.T) {
	agent := domain.Agent{
		ID: "front", SessionID: "s", DefinitionURN: "care:front:1", Status: domain.AgentRunning,
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{"path":"/chat","admits":["customer"]}`)},
	}
	out := step(t, agent, domain.Message{Seq: 3, Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"hi"}`)})

	require.Len(t, out.Send, 1)
	assert.Equal(t, domain.ToOutside, out.Send[0].To)
	assert.Equal(t, "reply", out.Send[0].Type)
	assert.JSONEq(t, `{"text":"echo: hi"}`, string(out.Send[0].Body))
	assert.Equal(t, []map[string]any{
		{"role": "user", "kind": "user_msg", "text": "hi"},
		{"role": "assistant", "text": "echo: hi"},
	}, entries(t, out))
}
