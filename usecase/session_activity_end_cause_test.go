package usecase

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A child's end is told with its cause (docs/console-handoff/2026-11-21-activity-act-cause.md):
// the kernel's terminate of a descendant is written in the same write as the
// closing step of the actor that ended, so a terminate row from an actor to
// itself that follows another actor's step in its write is that actor's close
// reaching it; one in a write of its own is an operator's.

func endCauseRows(cascaded bool) (domain.Session, []domain.Agent, []domain.LedgerEntry) {
	s, agents, _ := activityFixture()
	t0 := s.CreatedAt
	term := json.RawMessage(`{"reason":"terminated"}`)
	reply, _ := json.Marshal([]domain.Item{domain.AssistantText("done")})
	rows := []domain.LedgerEntry{
		{Pos: 1, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(`{"text":"go"}`), At: t0, ForkPoint: true},
		{Pos: 2, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(`{"text":"go"}`), At: t0},
		{Pos: 3, Entry: "message", Kind: "boot", ToAgent: "back-1", Seq: 3, Payload: json.RawMessage(`{"task":"work"}`), At: t0, ForkPoint: true},
		{Pos: 4, Entry: "processed", Kind: "boot", ToAgent: "back-1", Seq: 3, Payload: json.RawMessage(`{"task":"work"}`), At: t0},
		{Pos: 5, Entry: domain.EntryStep, FromAgent: "back-1", At: t0, Step: &domain.TurnStep{AgentID: "back-1", Epoch: 1, Step: 1, Final: true, Entries: reply}, ForkPoint: true},
	}
	at := t0.Add(time.Minute)
	if cascaded {
		rows = append(rows,
			domain.LedgerEntry{Pos: 6, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 1, At: at},
			domain.LedgerEntry{Pos: 7, Entry: domain.EntryStep, FromAgent: "front-1", At: at, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 2, Step: 1, Final: true, Entries: reply}},
			domain.LedgerEntry{Pos: 8, Entry: "message", Kind: "terminate", FromAgent: "front-1", ToAgent: "front-1", Seq: 8, Payload: term, At: at},
			domain.LedgerEntry{Pos: 9, Entry: "message", Kind: "terminate", FromAgent: "back-1", ToAgent: "back-1", Seq: 9, Payload: term, At: at, ForkPoint: true},
		)
	} else {
		rows = append(rows, domain.LedgerEntry{Pos: 6, Entry: "message", Kind: "terminate", FromAgent: "back-1", ToAgent: "back-1", Seq: 6, Payload: term, At: at, ForkPoint: true})
	}
	n := rows[len(rows)-1].Pos
	rows = append(rows,
		domain.LedgerEntry{Pos: n + 1, Entry: "processed", Kind: "terminate", FromAgent: "back-1", ToAgent: "back-1", Seq: n, Payload: term, At: at},
		domain.LedgerEntry{Pos: n + 2, Entry: domain.EntryStep, FromAgent: "back-1", At: at, Step: &domain.TurnStep{AgentID: "back-1", Epoch: 1, Step: 2, Final: true}, ForkPoint: true})
	return s, agents, rows
}

func endAct(t *testing.T, cascaded bool) Act {
	t.Helper()
	s, agents, rows := endCauseRows(cascaded)
	ops := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)
	b := ops.assemble(rows, nil)
	var found *Act
	for _, ab := range b.activities().Slice() {
		pub := ab.public()
		for i, a := range pub.Acts {
			if pub.Actor == "back-1" && a.Type == string(domain.KindTerminate) {
				found = &pub.Acts[i]
			}
		}
	}
	require.NotNil(t, found, "the child's end act")
	return *found
}

func TestAChildEndedWithItsParentSaysSo(t *testing.T) {
	a := endAct(t, true)
	require.NotNil(t, a.EndCause)
	assert.Equal(t, "parent_closed", a.EndCause.Kind)
	assert.Equal(t, "front-1", a.EndCause.Parent)
	assert.Equal(t, int64(2), a.EndCause.Step, "the parent's closing session step")
	assert.Contains(t, plainClause(a.Lead), "Ended with its parent")
}

func TestAChildAnOperatorTerminatedSaysSo(t *testing.T) {
	a := endAct(t, false)
	require.NotNil(t, a.EndCause)
	assert.Equal(t, "terminated", a.EndCause.Kind)
	assert.Empty(t, a.EndCause.Parent)
	assert.Contains(t, plainClause(a.Lead), "terminated by an operator")
}
