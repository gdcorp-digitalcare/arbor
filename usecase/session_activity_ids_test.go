package usecase

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// idsFixture is a root, front, with an inline child, ws (a workspace: its
// instances never report), and a second root, back: a person's message
// to front, front's turn at epoch 1 replying; then ws's turn of its own
// while front is idle; then back parked before any step of its own (the
// park row written at epoch 1).
//
// The ledger is constructed to test the rule (a park before any step of
// the actor's own) and may not occur in a real session.
func idsFixture() (domain.Session, []domain.Agent, []domain.LedgerEntry) {
	t0 := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	manifest := domain.Manifest{App: "desk", Roots: []string{"front", "back"},
		Agents:  map[string]domain.AgentDef{"front": {}, "back": {}, "ws": {Kind: domain.DefinitionActor, Workspace: true}},
		Uses:    map[string]json.RawMessage{"coding": json.RawMessage(`{}`)},
		Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front"}}}}
	def, _ := json.Marshal(manifest)
	s := domain.Session{ID: "eu.s1", Definition: domain.Definition{App: "desk", Manifest: def}, Status: domain.SessionRunning, CreatedAt: t0,
		Participants: []domain.Participant{{ID: "p1", Subject: "ana", Role: "customer", Name: "Ana", Audience: domain.AudienceCustomer}}}
	agents := []domain.Agent{
		{ID: "front-1", SessionID: s.ID, DefinitionURN: "desk:front:1", Path: "/front-1", Status: domain.AgentRunning, Epoch: 1, FinalEpoch: 1, CreatedAt: t0},
		{ID: "ws-1", SessionID: s.ID, ParentID: "front-1", DefinitionURN: "desk:ws:1.0.0", Path: "/front-1/ws-1", Status: domain.AgentRunning, Epoch: 1, FinalEpoch: 1, CreatedAt: t0},
		{ID: "back-1", SessionID: s.ID, DefinitionURN: "desk:back:1", Path: "/back-1", Status: domain.AgentParked, Epoch: 1, CreatedAt: t0},
	}
	reply, _ := json.Marshal([]domain.Item{domain.AssistantText("noted")})
	rows := []domain.LedgerEntry{
		{Pos: 1, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(`{"text":"hello"}`), At: t0, Speaker: &domain.Speaker{Participant: "p1", Role: "customer"}, ForkPoint: true},
		{Pos: 2, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(`{"text":"hello"}`), At: t0},
		{Pos: 3, Entry: domain.EntryStep, FromAgent: "front-1", At: t0, Epoch: 1, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 1, Final: true, Entries: reply}},
		{Pos: 4, Entry: "outbox", Kind: "reply", FromAgent: "front-1", Payload: json.RawMessage(`{"text":"noted"}`), At: t0, ForkPoint: true},
		{Pos: 5, Entry: domain.EntryStep, FromAgent: "ws-1", At: t0.Add(time.Second), Epoch: 1, Step: &domain.TurnStep{AgentID: "ws-1", Epoch: 1, Step: 1, Final: true, Notes: []domain.Note{domain.SummaryNote("a process ended")}}, ForkPoint: true},
		{Pos: 6, Entry: domain.EntryEvent, Kind: domain.LedgerEventPark, FromAgent: "back-1", Epoch: 1, At: t0.Add(2 * time.Second), Payload: json.RawMessage(`{"reason":"crash","error":"boom","step":1}`), ForkPoint: true},
	}
	return s, agents, rows
}

func idsRead(s domain.Session, agents []domain.Agent, now time.Time) sessionRead {
	r := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)
	r.now = now
	return r
}

func activityIDs(b *activityBook) []string {
	ids := []string{}
	for _, ab := range b.activities().Each() {
		ids = append(ids, ab.a.ID)
	}
	return ids
}

// withAgent is agents with one changed by change.
func withAgent(agents []domain.Agent, id string, change func(*domain.Agent)) []domain.Agent {
	out := append([]domain.Agent{}, agents...)
	for i := range out {
		if out[i].ID == id {
			change(&out[i])
		}
	}
	return out
}

// An activity's id is the ledger's: a parked activity's comes from its park
// row, the activity of an inline child's acts while its parent is idle
// from the parent's newest turn in the ledger, so the same ledger read
// while the actors' epochs have moved (and they are receiving or not) gives
// the same ids.
func TestAnActivitysIDDoesNotDependOnTheActorsCurrentEpoch(t *testing.T) {
	s, agents, rows := idsFixture()
	now := rows[0].At.Add(time.Minute)
	want := []string{"front-1:1", "front-1:2", "back-1:1"}
	assert.Equal(t, want, activityIDs(idsRead(s, agents, now).assemble(rows, nil)), "the park row's epoch; the parent's newest turn's epoch + 1")

	lease := now.Add(time.Minute)
	moved := withAgent(agents, "front-1", func(a *domain.Agent) { a.Epoch, a.FinalEpoch = 4, 3 })
	moved = withAgent(moved, "back-1", func(a *domain.Agent) { a.Epoch, a.Status = 3, domain.AgentRunning })
	assert.Equal(t, want, activityIDs(idsRead(s, moved, now).assemble(rows, nil)), "the epochs moved, nobody receiving")

	receiving := withAgent(moved, "front-1", func(a *domain.Agent) { a.LeaseHolder, a.LeaseExpiresAt = "node-a", &lease })
	receiving = withAgent(receiving, "back-1", func(a *domain.Agent) { a.LeaseHolder, a.LeaseExpiresAt = "node-a", &lease })
	assert.Equal(t, want, activityIDs(idsRead(s, receiving, now).assemble(rows, nil)), "the epochs moved, both receiving")
}

// The same activity keeps its id as the ledger grows: the parked one when
// its actor, unparked, runs a turn of its own at a later epoch (a new
// activity beside it, never its id), the inline child's when its parent
// wakes at the epoch after its last turn (the activity that takes the
// child's acts is the one the shorter ledger named). Each earlier
// activity's acts are a prefix of the same activity's at the longer
// ledger.
func TestAnActivityKeepsItsIDAsTheLedgerGrows(t *testing.T) {
	s, agents, rows := idsFixture()
	t0 := rows[0].At
	now := t0.Add(time.Minute)
	short := idsRead(s, agents, now).assemble(rows, nil)

	said := func(text string) json.RawMessage {
		b, _ := json.Marshal([]domain.Item{domain.AssistantText(text)})
		return b
	}
	grown := append(append([]domain.LedgerEntry{}, rows...),
		domain.LedgerEntry{Pos: 7, Entry: domain.EntryEvent, Kind: domain.LedgerEventUnpark, FromAgent: "back-1", Epoch: 1, At: t0.Add(3 * time.Second), Payload: json.RawMessage(`{}`), ForkPoint: true},
		domain.LedgerEntry{Pos: 8, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: 8, Payload: json.RawMessage(`{"text":"again"}`), At: t0.Add(4 * time.Second), Speaker: &domain.Speaker{Participant: "p1", Role: "customer"}, ForkPoint: true},
		domain.LedgerEntry{Pos: 9, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 8, Payload: json.RawMessage(`{"text":"again"}`), At: t0.Add(4 * time.Second)},
		domain.LedgerEntry{Pos: 10, Entry: domain.EntryStep, FromAgent: "front-1", At: t0.Add(4 * time.Second), Epoch: 2, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 2, Step: 1, Final: true, Entries: said("again noted")}},
		domain.LedgerEntry{Pos: 11, Entry: "outbox", Kind: "reply", FromAgent: "front-1", Payload: json.RawMessage(`{"text":"again noted"}`), At: t0.Add(4 * time.Second), ForkPoint: true},
		domain.LedgerEntry{Pos: 12, Entry: domain.EntryStep, FromAgent: "back-1", At: t0.Add(5 * time.Second), Epoch: 2, Step: &domain.TurnStep{AgentID: "back-1", Epoch: 2, Step: 1, Final: true, Notes: []domain.Note{domain.SummaryNote("resumed")}}, ForkPoint: true},
	)
	later := withAgent(agents, "front-1", func(a *domain.Agent) { a.Epoch, a.FinalEpoch = 2, 2 })
	later = withAgent(later, "back-1", func(a *domain.Agent) { a.Epoch, a.FinalEpoch, a.Status = 2, 2, domain.AgentRunning })
	long := idsRead(s, later, now).assemble(grown, nil)
	// the order is by first position: the parent's activity starts at its
	// own first step once it wakes, past back's park (its start moves; its
	// id does not)
	assert.Equal(t, []string{"front-1:1", "back-1:1", "front-1:2", "back-1:2"}, activityIDs(long))

	byID := map[string]*activityB{}
	for _, ab := range long.activities().Each() {
		byID[ab.a.ID] = ab
	}
	for _, ab := range short.activities().Each() {
		at := byID[ab.a.ID]
		require.NotNil(t, at, "%s is still there", ab.a.ID)
		require.GreaterOrEqual(t, len(at.acts), len(ab.acts))
		for i, a := range ab.acts {
			assert.Equal(t, a.Kind, at.acts[i].Kind, "%s act %d", ab.a.ID, i)
			assert.Equal(t, a.SessionStep, at.acts[i].SessionStep, "%s act %d", ab.a.ID, i)
		}
	}
	assert.Equal(t, ActNoted, byID["front-1:2"].acts[0].Kind, "the child's act, first in the activity its parent woke to")
}

// settle derives what it writes from the walk's state alone: settling an
// activity again gives the same activity, for a closed one, a running one
// and one waiting on a call, and the same links.
func TestSettlingTwiceGivesTheSameActivity(t *testing.T) {
	s, agents, rows := idsFixture()
	t0 := rows[0].At
	now := t0.Add(time.Minute)
	lease := now.Add(time.Minute)
	call, _ := json.Marshal([]domain.Item{domain.AssistantText("checking"), domain.FunctionCall("c1", "lookup", `{"q":"x"}`)})
	thinking, _ := json.Marshal([]domain.Item{domain.AssistantText("thinking")})
	rows = append(rows[:4],
		domain.LedgerEntry{Pos: 5, Entry: "message", Kind: "handoff", FromAgent: "front-1", ToAgent: "back-1", Seq: 5, Payload: json.RawMessage(`{"text":"look"}`), At: t0, ForkPoint: true},
		domain.LedgerEntry{Pos: 6, Entry: "processed", Kind: "handoff", FromAgent: "front-1", ToAgent: "back-1", Seq: 5, Payload: json.RawMessage(`{"text":"look"}`), At: t0},
		domain.LedgerEntry{Pos: 7, Entry: domain.EntryStep, FromAgent: "back-1", At: t0.Add(time.Second), Epoch: 1, Step: &domain.TurnStep{AgentID: "back-1", Epoch: 1, Step: 1, Final: true, Entries: call}, ForkPoint: true},
		domain.LedgerEntry{Pos: 8, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: 8, Payload: json.RawMessage(`{"text":"again"}`), At: t0.Add(2 * time.Second), ForkPoint: true},
		domain.LedgerEntry{Pos: 9, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 8, Payload: json.RawMessage(`{"text":"again"}`), At: t0.Add(2 * time.Second)},
		domain.LedgerEntry{Pos: 10, Entry: domain.EntryStep, FromAgent: "front-1", At: t0.Add(2 * time.Second), Epoch: 2, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 2, Step: 1, Entries: thinking}},
		domain.LedgerEntry{Pos: 11, Entry: domain.EntryStep, FromAgent: "front-1", At: t0.Add(3 * time.Second), Epoch: 2, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 2, Step: 2}, ForkPoint: true},
	)
	agents = withAgent(agents, "front-1", func(a *domain.Agent) { a.Epoch, a.FinalEpoch, a.LeaseHolder, a.LeaseExpiresAt = 2, 1, "node-a", &lease })
	agents = withAgent(agents, "back-1", func(a *domain.Agent) {
		a.Status = domain.AgentRunning
		held, _ := json.Marshal(domain.AgentProjection{Held: []domain.HeldCall{{CallID: "c1", Tool: "lookup", RequestedAt: t0.Add(time.Second)}}})
		a.Projection = held
	})
	m := idsRead(s, agents, now).assembled(rows, nil)
	outcomes := map[string]string{}
	for _, ab := range m.book.all {
		outcomes[ab.a.ID] = ab.a.Outcome
	}
	assert.Equal(t, map[string]string{"front-1:1": OutcomeReplied, "front-1:2": OutcomeRunning, "back-1:1": OutcomeWaitingOnPerson}, outcomes)

	last := map[string]*activityB{}
	for _, ab := range m.book.all {
		last[ab.a.Actor] = ab
	}
	for _, ab := range m.book.all {
		once := ab.public()
		turns := map[*bookTurn]string{}
		for _, bt := range ab.turns {
			turns[bt] = bt.Outcome
		}
		m.settle(ab, last[ab.a.Actor] == ab)
		assert.Equal(t, once, ab.public(), "%s settled twice", ab.a.ID)
		for _, bt := range ab.turns {
			assert.Equal(t, turns[bt], bt.Outcome, "%s's turn %d", ab.a.ID, bt.Epoch)
		}
	}
}
