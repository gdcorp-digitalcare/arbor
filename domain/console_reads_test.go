package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The facts the console's session views read (docs/2026-11-08-design-console-views.md §5,
// the handoff of 2026-11-09 item 2), each from the record it lives in.

// A closed session's outcome is its ledger's last outcome entry: the
// close writes it last; an open session has none.
func TestOutcomeOf_TheLastOutcomeEntry(t *testing.T) {
	rows := []domain.LedgerEntry{
		{Pos: 1, Entry: "message", Kind: "user_msg"},
		{Pos: 2, Entry: "outbox", Kind: domain.KindOutcome, Payload: json.RawMessage(`{"status":"failed","end_reason":"crashed"}`)},
		{Pos: 3, Entry: "outbox", Kind: "reply"},
		{Pos: 4, Entry: "outbox", Kind: domain.KindOutcome, Payload: json.RawMessage(`{"status":"succeeded","end_reason":"resolved","summary":"renewed"}`)},
		{Pos: 5, Entry: domain.EntryEvent, Kind: domain.KindOutcome, Payload: json.RawMessage(`{"status":"cancelled"}`)},
	}
	o, ok := domain.OutcomeOf(rows)
	require.True(t, ok)
	assert.Equal(t, domain.Outcome{Status: domain.OutcomeSucceeded, EndReason: domain.EndReasonResolved, Summary: "renewed"}, o, "an outbox entry, the last one")
	_, ok = domain.OutcomeOf(rows[:1])
	assert.False(t, ok, "none written")
	_, ok = domain.OutcomeOf([]domain.LedgerEntry{{Entry: "outbox", Kind: domain.KindOutcome, Payload: json.RawMessage(`[]`)}})
	assert.False(t, ok, "a payload that is no outcome")
}

// A park that spent the retry wakes keeps the attempt that found none
// left; a plain park carries no attempt.
func TestParkFromEvent_AnExhaustedParkKeepsItsAttempt(t *testing.T) {
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	ev := func(body string) domain.LedgerEntry {
		return domain.LedgerEntry{Entry: domain.EntryEvent, Kind: domain.LedgerEventPark, FromAgent: "a1", Payload: json.RawMessage(body), At: at}
	}
	p, ok := domain.ParkFromEvent(ev(`{"reason":"model_unavailable","error":"429","step":1,"retry_attempt":6,"retry_exhausted":true}`))
	require.True(t, ok)
	assert.Equal(t, domain.Park{Reason: "model_unavailable", Error: "429", Step: 1, At: at, RetryAttempt: 6, RetryExhausted: true}, p)
	assert.True(t, p.Final())
	p, _ = domain.ParkFromEvent(ev(`{"reason":"crash","error":"boom","step":2,"retry_attempt":3}`))
	assert.Zero(t, p.RetryAttempt, "no wake staged and none spent: no attempt")
}

// The projection carries the pending join, so a read says which children
// an agent waits on without its state.
func TestProjectAgent_CarriesTheJoin(t *testing.T) {
	deadline := time.Date(2026, 11, 9, 12, 5, 0, 0, time.UTC)
	state := domain.WithJoin(nil, &domain.JoinState{ID: "j1", Children: []string{"c1", "c2"}, Deadline: deadline})
	p := domain.AgentProjectionOf(domain.ProjectAgent(state))
	require.NotNil(t, p.Join)
	assert.Equal(t, []string{"c1", "c2"}, p.Join.Children)
	assert.Equal(t, deadline, p.Join.Deadline)
	assert.Nil(t, domain.AgentProjectionOf(domain.ProjectAgent(nil)).Join, "no join: none shown")
}

// The door's refusals are counted on the control that refused them: the
// count, the last role and time; a control that no longer stands counts
// nothing, and a change of a standing control keeps its tally.
func TestRecordRefusals_CountsOnTheStandingControl(t *testing.T) {
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	declared := []string{"customer", "vendor"}
	s, err := domain.ApplyInbox(nil, domain.InboxChange{Op: domain.InboxRefuse, Roles: []string{"customer"}}, declared, domain.InboxBySelf, at)
	require.NoError(t, err)
	counted := domain.RecordRefusals(s, []domain.InboxRefusedPayload{{Role: "customer", At: at.Add(time.Second)}, {Role: "customer", At: at.Add(2 * time.Second)}})
	assert.Equal(t, &domain.InboxRefusals{Count: 2, Role: "customer", At: at.Add(2 * time.Second)}, counted.Refused)
	assert.Nil(t, s.Refused, "the control it was given is not changed")
	assert.False(t, domain.InboxChanged(s, counted), "a count is no change of the control")
	again := domain.RecordRefusals(counted, []domain.InboxRefusedPayload{{Role: "vendor", At: at.Add(time.Minute)}})
	assert.Equal(t, &domain.InboxRefusals{Count: 3, Role: "vendor", At: at.Add(time.Minute)}, again.Refused)
	assert.Nil(t, domain.RecordRefusals(nil, []domain.InboxRefusedPayload{{Role: "customer", At: at}}), "no control: nothing to count on")

	more, err := domain.ApplyInbox(again, domain.InboxChange{Op: domain.InboxRefuse, Roles: []string{"vendor"}}, declared, domain.InboxBySelf, at.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, again.Refused, more.Refused, "the tally stays with a control that still stands")
	open, err := domain.ApplyInbox(again, domain.InboxChange{Op: domain.InboxAccept, All: true}, declared, domain.InboxBySelf, at.Add(time.Hour))
	require.NoError(t, err)
	assert.Nil(t, open, "accepting everyone ends the control and its tally")

	agent := domain.Agent{ID: "a1", SessionID: "s1", State: domain.UpdateAgentState(nil, func(st *domain.AgentState) { st.Inbox = s })}
	m := domain.InboxRefusalMessage(agent, "customer", at)
	assert.Equal(t, domain.KindInboxRefused, m.Kind)
	assert.Equal(t, m.ID, domain.InboxRefusalMessage(agent, "vendor", at.Add(time.Minute)).ID, "pending: the same record again")
	agent.State = domain.UpdateAgentState(nil, func(st *domain.AgentState) { st.Inbox = counted })
	assert.NotEqual(t, m.ID, domain.InboxRefusalMessage(agent, "customer", at).ID, "counted: the next record is a new one")
	agent.State = domain.UpdateAgentState(nil, func(st *domain.AgentState) { st.Inbox = more })
	assert.NotEqual(t, domain.InboxRefusalMessage(domain.Agent{ID: "a1", State: domain.UpdateAgentState(nil, func(st *domain.AgentState) { st.Inbox = again })}, "customer", at).ID,
		domain.InboxRefusalMessage(agent, "customer", at).ID, "a control set anew: a new record")
	assert.True(t, domain.AlwaysWakes(m) && domain.TakenAtStepStart(m))
	assert.JSONEq(t, `{"role":"customer","at":"2026-11-09T12:00:00Z"}`, string(m.Payload))
}

// The caps read as lines: the budget's money cap with its pool as the
// hard line and its conserve and wrap-up lines named; the steps cap's tell
// as its soft line before the stop; an actor's and a subtree's allowance
// against its own sums and its subtree's.
func TestCapLinesOf_NamesTheLines(t *testing.T) {
	budget := domain.BudgetConfig{SessionMicros: 1_000_000, SoftPct: 80, WrapPct: 95}
	params, _ := json.Marshal(map[string]any{"budget": budget})
	caps := append(budget.Caps(budget.Pool()), domain.StepsConfig{Cap: 500, Grace: 50}.Caps()...)
	s := domain.Session{Params: params, Caps: caps, Meter: domain.Meter{domain.CounterCostMicros: 400_000, domain.CounterSteps: 120}}
	child := domain.Agent{ID: "c1", Caps: []domain.Cap{domain.AllowanceCap(200_000), {Counter: domain.CounterSteps, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 10, Action: domain.CapNotify}, {At: 40, Action: domain.CapStop}}}},
		Meter: domain.Meter{domain.CounterSteps: 12}, Subtree: domain.Meter{domain.CounterCostMicros: 50_000}}
	lines := domain.CapLinesOf(s, []domain.Agent{{ID: "root"}, child})
	require.Len(t, lines, 4)
	assert.Equal(t, domain.CapLine{Kind: domain.CapLineMoney, Counter: domain.CounterCostMicros, Limit: 1_000_000, Used: 400_000, Soft: 800_000, WrapUp: 950_000, Thresholds: caps[0].Thresholds}, lines[0])
	assert.Equal(t, domain.CapLine{Kind: domain.CapLineSteps, Counter: domain.CounterSteps, Limit: 550, Used: 120, Soft: 500, Thresholds: caps[1].Thresholds}, lines[1], "the stop is the hard line, the tell before it the soft")
	assert.Equal(t, domain.CapLine{Kind: domain.CapLineSubtree, Counter: domain.CounterCostMicros, Scope: "c1", Limit: 200_000, Used: 50_000, Thresholds: child.Caps[0].Thresholds}, lines[2])
	assert.Equal(t, domain.CapLine{Kind: domain.CapLineActor, Counter: domain.CounterSteps, Scope: "c1", Limit: 40, Used: 12, Soft: 10, Thresholds: child.Caps[1].Thresholds}, lines[3])
	assert.Equal(t, []domain.CapLine{}, domain.CapLinesOf(domain.Session{}, nil), "no caps: an empty list")
}
