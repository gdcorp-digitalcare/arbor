package usecase

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// S18: every act carries the position of the newest ledger row it is told
// from (its newest step row), every activity the position of its newest
// row: an open activity's moves when a step of its lands, a closed one's
// does not.
func TestActivitiesAndActsCarryTheirPositions(t *testing.T) {
	s, agents, rows := activityFixture()
	t0 := rows[0].At
	ops := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)

	// the fixture: front's one step at 3, back's at 7
	b := ops.assemble(rows, nil)
	require.Len(t, b.activities().Slice(), 2)
	front, back := b.activities().At(0).public(), b.activities().At(1).public()
	assert.Equal(t, int64(3), front.Pos, "a closed activity: its newest step row")
	assert.Equal(t, int64(7), back.Pos)
	for _, a := range front.Acts {
		assert.Equal(t, int64(3), a.Pos, "%s: told from the step row at 3", a.Kind)
	}
	for _, a := range back.Acts {
		assert.Equal(t, int64(7), a.Pos, "%s: told from the step row at 7", a.Kind)
	}

	// front calls a tool: its activity is open while the call is out
	call := domain.FunctionCall("c1", "lookup", `{"q":"x"}`)
	resp := domain.AssistantText("checking")
	one, _ := json.Marshal([]domain.Item{resp, call})
	two, _ := json.Marshal([]domain.Item{domain.FunctionResult("c1", "lookup", `{"ok":true}`)})
	open := append(append([]domain.LedgerEntry{}, rows...),
		domain.LedgerEntry{Pos: 8, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: 8, Payload: json.RawMessage(`{"text":"and?"}`), At: t0.Add(time.Minute)},
		domain.LedgerEntry{Pos: 9, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 8, Payload: json.RawMessage(`{"text":"and?"}`), At: t0.Add(time.Minute)},
		domain.LedgerEntry{Pos: 10, Entry: domain.EntryStep, FromAgent: "front-1", At: t0.Add(time.Minute), Step: &domain.TurnStep{AgentID: "front-1", Epoch: 2, Step: 1, Entries: one}})
	b = ops.assemble(open, nil)
	require.Len(t, b.activities().Slice(), 3)
	first, second := b.activities().At(0).public(), b.activities().At(2).public()
	require.Equal(t, "front-1", second.Actor)
	assert.Equal(t, int64(3), first.Pos, "a closed activity's position does not move")
	assert.Equal(t, int64(10), second.Pos)
	var called Act
	for _, a := range second.Acts {
		if a.Kind == ActCalled {
			called = a
		}
	}
	require.Equal(t, ActCalled, called.Kind)
	assert.Equal(t, int64(10), called.Pos)

	// the call's result lands: the open activity's position moves with it,
	// and the act told from both steps takes the newer
	grown := append(open, domain.LedgerEntry{Pos: 11, Entry: domain.EntryStep, FromAgent: "front-1", At: t0.Add(2 * time.Minute),
		Step: &domain.TurnStep{AgentID: "front-1", Epoch: 2, Step: 2, Final: true, Entries: two}})
	b = ops.assemble(grown, nil)
	require.Len(t, b.activities().Slice(), 3)
	first, second = b.activities().At(0).public(), b.activities().At(2).public()
	assert.Equal(t, int64(3), first.Pos, "a closed activity's position does not move")
	assert.Equal(t, int64(11), second.Pos, "an open activity's position moves when its step lands")
	for _, a := range second.Acts {
		if a.Kind == ActCalled {
			assert.Equal(t, int64(11), a.Pos, "a call told from its call's step and its result's: the newer")
			assert.Equal(t, []StepSpan{{From: 3, To: 4}}, a.Steps)
		}
		assert.NotZero(t, a.Pos, "%s carries a position", a.Kind)
	}
}

// An act told from an event row (a crash) carries that row's position when
// it is newer than its step's.
func TestACrashedActCarriesItsRowsPosition(t *testing.T) {
	s, agents, rows := activityFixture()
	t0 := rows[0].At
	ops := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)
	crashed, _ := json.Marshal(domain.TurnCrashedPayload{Epoch: 2, Reason: "internal.behavior", Error: "boom"})
	rows = append(rows,
		domain.LedgerEntry{Pos: 8, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: 8, Payload: json.RawMessage(`{"text":"and?"}`), At: t0.Add(time.Minute)},
		domain.LedgerEntry{Pos: 9, Entry: domain.EntryEvent, Kind: domain.LedgerEventTurnCrashed, FromAgent: "front-1", Payload: crashed, At: t0.Add(time.Minute)})
	b := ops.assemble(rows, nil)
	var crash *Act
	var in Activity
	for _, ab := range b.activities().Each() {
		for _, a := range ab.public().Acts {
			if a.Kind == ActCrashed {
				crash, in = &a, ab.public()
			}
		}
	}
	require.NotNil(t, crash)
	assert.Equal(t, int64(9), crash.Pos)
	assert.Equal(t, int64(9), in.Pos)
}
