package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A parked agent (status parked) is claimed only to close: a due terminate
// lets the claim through; anything else is held by the park. Nothing in the
// state says it: an agent of any other status is never held here.
func TestParkHoldsAParkedAgentUntilATerminate(t *testing.T) {
	parked := domain.Agent{Status: domain.AgentParked, State: json.RawMessage(`{"n":0}`)}
	healthy := domain.Agent{Status: domain.AgentRunning, State: json.RawMessage(`{"park":{"reason":"crash"}}`)}
	user := []domain.Message{{Kind: domain.KindUserMsg}}
	withTerminate := []domain.Message{{Kind: domain.KindUserMsg}, {Kind: domain.KindTerminate}}

	assert.False(t, domain.ParkHolds(healthy, user), "a running agent is not held, whatever its state says")
	assert.True(t, domain.ParkHolds(parked, user), "a user message does not claim a parked agent")
	assert.True(t, domain.ParkHolds(parked, []domain.Message{{Kind: domain.KindChildEvent}, {Kind: domain.KindWake}}), "nor a child event or a wake")
	assert.True(t, domain.ParkHolds(parked, nil), "nor nothing at all")
	assert.False(t, domain.ParkHolds(parked, withTerminate), "a terminate claims it, to close")
	closing := parked
	closing.Status = domain.AgentClosing
	assert.False(t, domain.ParkHolds(closing, user), "a closing agent is on its way out")
}

// parked sits beside running: a park reaches it from initializing or
// running; a close leaves it, and so does an unpark (contract change, tasks
// 28c: parked -> running, the unpark turn's commit).
func TestAgentTransitionsIncludeParked(t *testing.T) {
	ok := [][2]domain.AgentStatus{
		{domain.AgentInitializing, domain.AgentRunning},
		{domain.AgentInitializing, domain.AgentParked},
		{domain.AgentRunning, domain.AgentParked},
		{domain.AgentRunning, domain.AgentClosing},
		{domain.AgentParked, domain.AgentClosing},
		{domain.AgentParked, domain.AgentRunning},
		{domain.AgentClosing, domain.AgentClosed},
	}
	for _, tr := range ok {
		assert.True(t, domain.ValidAgentTransition(tr[0], tr[1]), "%s -> %s", tr[0], tr[1])
	}
	bad := [][2]domain.AgentStatus{
		{domain.AgentParked, domain.AgentClosed},
		{domain.AgentClosing, domain.AgentParked},
		{domain.AgentClosed, domain.AgentParked},
		{domain.AgentInitializing, domain.AgentClosed},
	}
	for _, tr := range bad {
		assert.False(t, domain.ValidAgentTransition(tr[0], tr[1]), "%s -> %s", tr[0], tr[1])
	}
	for _, s := range []domain.AgentStatus{domain.AgentInitializing, domain.AgentRunning, domain.AgentParked} {
		assert.True(t, s.Live(), "%s is live: a terminate or the sweep reaches it", s)
	}
	for _, s := range []domain.AgentStatus{domain.AgentClosing, domain.AgentClosed} {
		assert.False(t, s.Live(), s)
	}
}

// The park facts live on the park ledger event: a park that staged a retry
// wake (retry_at) did not park the agent; LastParks keeps each agent's
// latest park event.
func TestParkFactsComeFromTheParkEvent(t *testing.T) {
	at := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	final := domain.LedgerEntry{Pos: 9, Entry: domain.EntryEvent, Kind: domain.LedgerEventPark, FromAgent: "a1", At: at,
		Payload: json.RawMessage(`{"error":"crashed 3 times","reason":"max_retries","step":2}`)}
	p, ok := domain.ParkFromEvent(final)
	require.True(t, ok)
	assert.Equal(t, domain.Park{Reason: "max_retries", Error: "crashed 3 times", Step: 2, At: at}, p)
	assert.True(t, p.Final())

	retry := domain.LedgerEntry{Pos: 5, Entry: domain.EntryEvent, Kind: domain.LedgerEventPark, FromAgent: "a2", At: at,
		Payload: json.RawMessage(`{"error":"503","reason":"crash","step":1,"retry_attempt":2,"retry_at":"2026-09-30T12:02:00Z"}`)}
	p, ok = domain.ParkFromEvent(retry)
	require.True(t, ok)
	assert.False(t, p.Final(), "a retry park is between attempts")
	assert.Equal(t, 2, p.RetryAttempt)
	assert.True(t, at.Add(2*time.Minute).Equal(p.RetryAt))

	_, ok = domain.ParkFromEvent(domain.LedgerEntry{Entry: domain.EntryEvent, Kind: domain.LedgerEventBudgetDenied, FromAgent: "a1", Payload: final.Payload})
	assert.False(t, ok, "another kind")
	_, ok = domain.ParkFromEvent(domain.LedgerEntry{Entry: domain.EntryEvent, Kind: domain.LedgerEventPark, FromAgent: "a1", Payload: json.RawMessage(`nope`)})
	assert.False(t, ok, "a payload that is not an object")

	earlier := final
	earlier.Pos, earlier.Payload = 3, json.RawMessage(`{"error":"older","reason":"crash","step":1}`)
	last := domain.LastParks([]domain.LedgerEntry{earlier, retry, final})
	require.Len(t, last, 2)
	assert.Equal(t, "crashed 3 times", last["a1"].Error, "the latest park of a1")
	assert.False(t, last["a2"].Final())
}

// An unpark message claims a parked agent, as a terminate does: it is the
// operator's (or a provider-parked agent's next message's) way back.
func TestAnUnparkClaimsAParkedAgent(t *testing.T) {
	parked := domain.Agent{Status: domain.AgentParked}
	assert.False(t, domain.ParkHolds(parked, []domain.Message{{Kind: domain.KindUserMsg}, {Kind: domain.KindUnpark}}))
}

// An unpark ledger event after an agent's last park clears it from the
// park read model: the agent is not parked any more.
func TestAnUnparkEventClearsThePark(t *testing.T) {
	park := domain.LedgerEntry{Pos: 5, Entry: domain.EntryEvent, Kind: domain.LedgerEventPark, FromAgent: "a",
		Payload: json.RawMessage(`{"reason":"max_retries","error":"429","step":1,"retry_attempt":6,"retry_exhausted":true}`)}
	unpark := domain.LedgerEntry{Pos: 9, Entry: domain.EntryEvent, Kind: domain.LedgerEventUnpark, FromAgent: "a", Payload: json.RawMessage(`{}`)}
	p, ok := domain.ParkFromEvent(park)
	require.True(t, ok)
	assert.True(t, p.RetryExhausted, "a provider park past its retry wakes says so")
	assert.Contains(t, domain.LastParks([]domain.LedgerEntry{park}), "a")
	assert.NotContains(t, domain.LastParks([]domain.LedgerEntry{unpark, park}), "a", "any order: the later unpark wins")
	later := park
	later.Pos = 12
	assert.Contains(t, domain.LastParks([]domain.LedgerEntry{park, unpark, later}), "a", "a park after the unpark parks it again")
}
