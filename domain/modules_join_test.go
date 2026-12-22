package domain

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJoinOfReadsStateJoin(t *testing.T) {
	_, ok := JoinOf(nil)
	assert.False(t, ok)
	_, ok = JoinOf(json.RawMessage(`{"n":1}`))
	assert.False(t, ok)
	_, ok = JoinOf(json.RawMessage(`{"arbor":{"join":{"children":[]}}}`))
	assert.False(t, ok, "a join with no children is no join")
	_, ok = JoinOf(json.RawMessage(`[1,2]`))
	assert.False(t, ok, "non-object state")

	j, ok := JoinOf(json.RawMessage(`{"n":1,"arbor":{"join":{"id":"j1","children":["a","b"],"deadline":"2026-09-16T12:00:00Z"}}}`))
	require.True(t, ok)
	assert.Equal(t, JoinState{ID: "j1", Children: []string{"a", "b"}, Deadline: time.Date(2026, 9, 16, 12, 0, 0, 0, time.UTC)}, j)
}

func TestWithJoinSetsAndClears(t *testing.T) {
	deadline := time.Date(2026, 9, 16, 12, 0, 0, 0, time.UTC)
	set := WithJoin(json.RawMessage(`{"n":1}`), &JoinState{ID: "j1", Children: []string{"a"}, Deadline: deadline})
	assert.JSONEq(t, `{"n":1,"arbor":{"join":{"id":"j1","children":["a"],"deadline":"2026-09-16T12:00:00Z"}}}`, string(set))
	assert.JSONEq(t, `{"n":1}`, string(WithJoin(set, nil)))
	assert.JSONEq(t, `{"arbor":{"join":{"children":["a"],"deadline":"2026-09-16T12:00:00Z"}}}`, string(WithJoin(nil, &JoinState{Children: []string{"a"}, Deadline: deadline})), "nil state is {}")
	assert.JSONEq(t, `{}`, string(WithJoin(json.RawMessage(` null `), nil)))
}

func TestIsJoinTimeout(t *testing.T) {
	assert.True(t, IsJoinTimeout(Message{Kind: KindWake, Payload: json.RawMessage(`{"kind":"join-timeout","join":"j1"}`)}))
	assert.False(t, IsJoinTimeout(Message{Kind: KindWake, Payload: json.RawMessage(`{"kind":"other"}`)}))
	assert.False(t, IsJoinTimeout(Message{Kind: KindChildReport, Payload: json.RawMessage(`{"kind":"join-timeout"}`)}))
}

func TestSubagentsOf(t *testing.T) {
	_, ok, err := SubagentsOf(Agent{})
	require.NoError(t, err)
	assert.False(t, ok)
	cfg, ok, err := SubagentsOf(Agent{Modules: map[string]json.RawMessage{ModuleSubagents: json.RawMessage(`{"templates":[{"template":"researcher"}]}`)}})
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, cfg.Allows("researcher"))
	assert.False(t, cfg.Allows("front"))
}

// A pending join is read off the inbox: the children its unprocessed
// deadline wakes name; a report or an event from one of them wakes the join
// (field report 2026-10-28, finding 11).
func TestJoinedChildrenAreReadOffTheDeadlineWakes(t *testing.T) {
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	wake := func(join string, children ...string) Message {
		b, err := json.Marshal(JoinWakePayload{Kind: WakeJoinTimeout, Join: join, Children: children})
		require.NoError(t, err)
		return Message{Kind: KindWake, Payload: b, DeliverAt: now.Add(time.Minute)}
	}
	assert.Nil(t, JoinedChildren(nil))
	old := wake("j0", "k0")
	old.ProcessedAt = &now
	other := Message{Kind: KindWake, Payload: json.RawMessage(`{"kind":"checkup","children":["k5"]}`)}
	joined := JoinedChildren([]Message{old, other, wake("j1", "k1"), wake("j2", "k2", "k1")})
	assert.Equal(t, map[string]bool{"k1": true, "k2": true}, joined, "unprocessed join wakes only")

	assert.True(t, WakesJoin(Message{Kind: KindChildReport, FromAgent: "k1"}, joined))
	assert.True(t, WakesJoin(Message{Kind: KindChildEvent, FromAgent: "k2"}, joined))
	assert.False(t, WakesJoin(Message{Kind: KindChildReport, FromAgent: "k0"}, joined), "a consumed join's child")
	assert.False(t, WakesJoin(Message{Kind: KindUserMsg, FromAgent: "k1"}, joined), "only a report or an event")
	assert.False(t, WakesJoin(Message{Kind: KindChildReport}, joined))
}
