package stress_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest/stress"
)

func viewOf(entries []domain.LedgerEntry, agents []domain.Agent, session domain.Session, head int64) *stress.Snapshot {
	return &stress.Snapshot{Sessions: map[string]*stress.SessionView{"s1": {Session: session, Agents: agents, Ledger: entries, Head: head}}}
}

// The consistency invariant is the domain's checks (positions, counters)
// over every observed session, and a run fails on an error finding. It is
// not in Invariants(): Check runs it only when Facts.Consistency is set,
// which nothing sets in the nightly (ruling 4 of the checker's design).
func TestTheConsistencyInvariantFailsARunOnAnErrorFinding(t *testing.T) {
	step := &domain.TurnStep{AgentID: "a1", Pos: 2, SessionStep: 1, Final: true, Processed: []int64{1}, Meter: domain.Meter{domain.CounterSteps: 1}}
	entries := []domain.LedgerEntry{{Pos: 1, Entry: "message", Seq: 1}, {Pos: 2, Entry: domain.EntryStep, Step: step}}
	session := domain.Session{ID: "s1", Status: domain.SessionClosed, Meter: domain.Meter{domain.CounterSteps: 1}}
	good := []domain.Agent{{ID: "a1", SessionID: "s1", TurnCount: 1, LastSessionStep: 1, Meter: domain.Meter{domain.CounterSteps: 1}}}
	bad := []domain.Agent{{ID: "a1", SessionID: "s1", TurnCount: 2, LastSessionStep: 1, Meter: domain.Meter{domain.CounterSteps: 1}}}

	inv := stress.ConsistencyInvariant()
	assert.Empty(t, inv.Check(viewOf(entries, good, session, 2), stress.Facts{}))
	got := inv.Check(viewOf(entries, bad, session, 2), stress.Facts{})
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "counter.turns")

	for _, v := range stress.Check(viewOf(entries, bad, session, 2), stress.Facts{}) {
		assert.NotEqual(t, inv.Name, v.Invariant, "off unless asked for")
	}
	var named []string
	for _, v := range stress.Check(viewOf(entries, bad, session, 2), stress.Facts{Consistency: true}) {
		named = append(named, v.Invariant)
	}
	assert.Contains(t, named, inv.Name)
}
