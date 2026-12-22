package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Two sessions' documents compare equal when only their ids, timestamps and
// dropped keys differ; the pattern the ids make still counts.
func TestCanonicalIgnoresIdsTimestampsAndDroppedKeys(t *testing.T) {
	render := func(doc string) string {
		return domain.NewCanonical([]string{"stream", "at"}, []string{"callId"}).JSON(json.RawMessage(doc))
	}
	a := render(`{"stream":true,"items":[{"callId":"c-1","text":"hi 11111111-2222-4333-8444-555555555555 at 2026-10-11T10:00:00Z"},{"callId":"c-1"}],"at":"x"}`)
	b := render(`{"items":[{"callId":"call_9","text":"hi aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee at 2026-10-12T11:30:00.5Z"},{"callId":"call_9"}],"stream":false}`)
	assert.Equal(t, a, b)
	c := render(`{"items":[{"callId":"call_9","text":"hi aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee at 2026-10-12T11:30:00Z"},{"callId":"call_8"}]}`)
	assert.NotEqual(t, a, c, "two calls are not one")
	assert.Equal(t, render(`{"args":"{\"b\":1, \"a\":2}"}`), render(`{"args":"{\"a\":2,\"b\":1}"}`), "a JSON document in a string compares as JSON")
	assert.NotEqual(t, render(`{"text":"one"}`), render(`{"text":"two"}`))
}

func TestStateHashIsOfTheCanonicalState(t *testing.T) {
	assert.Equal(t, domain.StateHash(json.RawMessage(`{"a":1,"b":[2]}`)), domain.StateHash(json.RawMessage(`{ "b":[2], "a":1 }`)))
	assert.NotEqual(t, domain.StateHash(json.RawMessage(`{"a":1}`)), domain.StateHash(json.RawMessage(`{"a":2}`)))
	n := domain.StateNote(json.RawMessage(`{"a":1}`))
	assert.Equal(t, domain.NoteState, n.Type)
	assert.Equal(t, domain.StateHash(json.RawMessage(`{"a":1}`)), domain.StateHashOf([]domain.Note{{Type: "loop.x"}, n}))
	assert.Empty(t, domain.StateHashOf(nil), "a step that left the state unchanged has none")
}

func TestMatchesKind(t *testing.T) {
	replay := domain.Session{Kind: domain.SessionReplay}
	live := domain.Session{Kind: domain.SessionLive}
	assert.False(t, domain.SessionFilter{}.MatchesKind(replay), "a listing leaves replays out unless asked")
	assert.True(t, domain.SessionFilter{}.MatchesKind(live))
	assert.True(t, domain.SessionFilter{Kind: domain.SessionLive}.MatchesKind(live))
	assert.False(t, domain.SessionFilter{Kind: domain.SessionLive}.MatchesKind(replay))
	assert.True(t, domain.SessionFilter{Kind: domain.SessionReplay}.MatchesKind(replay))
	assert.False(t, domain.SessionFilter{Kind: domain.SessionReplay}.MatchesKind(live))
	assert.True(t, domain.SessionFilter{Kind: domain.SessionKindAny}.MatchesKind(replay))
	assert.True(t, domain.SessionFilter{Kind: domain.SessionKindAny}.MatchesKind(live))
}

func TestSessionKindParse(t *testing.T) {
	for _, raw := range []string{"live", "replay"} {
		k, err := domain.ParseSessionKind(raw)
		require.NoError(t, err)
		assert.Equal(t, domain.SessionKind(raw), k)
	}
	_, err := domain.ParseSessionKind("trial")
	assert.True(t, domain.HasCode(err, "req.invalid"))
	assert.Equal(t, domain.SessionLive, domain.SessionKind("").OrLive())
}

func TestReplayBranchOfReadsTheFactAndItsStep(t *testing.T) {
	payload, err := json.Marshal(domain.ReplayBranch{Agent: "a1", Definition: "table", Epoch: 2, Call: 1, Exchange: "art_x", Diff: []string{domain.ReplayPartInstructions}, Item: -1})
	require.NoError(t, err)
	entries := []domain.LedgerEntry{
		{Pos: 3, Entry: domain.EntryStep, Step: &domain.TurnStep{AgentID: "a1", Epoch: 1, Step: 1}},
		{Pos: 7, Entry: domain.EntryStep, Step: &domain.TurnStep{AgentID: "a2", Epoch: 2, Step: 9}},
		{Pos: 8, Entry: domain.EntryStep, Step: &domain.TurnStep{AgentID: "a1", Epoch: 2, Step: 4}},
		{Pos: 9, Entry: domain.EntryEvent, Kind: domain.LedgerEventReplayBranched, Payload: payload},
	}
	b := domain.ReplayBranchOf(entries)
	require.NotNil(t, b)
	assert.Equal(t, int64(9), b.Pos)
	assert.Equal(t, 4, b.Step, "the step its write committed")
	assert.Equal(t, "art_x", b.Exchange)
	assert.Nil(t, domain.ReplayBranchOf(entries[:3]))
}

func TestReplayBranchedOutcomeFails(t *testing.T) {
	o, err := domain.EndSessionOutcome([]byte(`{"end_reason":"replay_branched"}`))
	require.NoError(t, err)
	assert.Equal(t, domain.OutcomeFailed, o.Status, "a strict replay that branched did not finish")
}
