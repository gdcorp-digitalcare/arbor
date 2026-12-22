package usecase

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// activityFixture is two roots, front (exposed) and back (internal): a
// person's message to front, front's reply and its send to back; back's
// turn on it.
func activityFixture() (domain.Session, []domain.Agent, []domain.LedgerEntry) {
	t0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	manifest := domain.Manifest{App: "desk", Roots: []string{"front", "back"}, Agents: map[string]domain.AgentDef{"front": {}, "back": {Kind: domain.DefinitionActor}},
		Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front"}}}}
	def, _ := json.Marshal(manifest)
	s := domain.Session{ID: "eu.s1", Definition: domain.Definition{App: "desk", Manifest: def}, Status: domain.SessionRunning, CreatedAt: t0,
		Participants: []domain.Participant{{ID: "p1", Subject: "ana", Role: "customer", Name: "Ana", Audience: domain.AudienceCustomer}},
		// the gate of front, as an open makes it: the customers' post and tail on it
		Grants: []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "customer"}, Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: "front-1"}}}
	agents := []domain.Agent{
		{ID: "front-1", SessionID: s.ID, DefinitionURN: "desk:front:1", Path: "/front-1", Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, Status: domain.AgentRunning, Epoch: 1, CreatedAt: t0},
		{ID: "back-1", SessionID: s.ID, DefinitionURN: "desk:back:1", Path: "/back-1", Status: domain.AgentRunning, Epoch: 1, CreatedAt: t0},
	}
	reply := func(text string) json.RawMessage {
		b, _ := json.Marshal([]domain.Item{domain.AssistantText(text)})
		return b
	}
	p1 := &domain.Speaker{Participant: "p1", Role: "customer"}
	rows := []domain.LedgerEntry{
		{Pos: 1, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(`{"text":"my card is 4111"}`), At: t0, Speaker: p1, ForkPoint: true},
		{Pos: 2, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(`{"text":"my card is 4111"}`), At: t0},
		{Pos: 3, Entry: domain.EntryStep, FromAgent: "front-1", At: t0, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 1, Final: true, Entries: reply("noted")}},
		{Pos: 4, Entry: "outbox", Kind: "reply", FromAgent: "front-1", Payload: json.RawMessage(`{"text":"noted"}`), At: t0},
		{Pos: 5, Entry: "message", Kind: "handoff", FromAgent: "front-1", ToAgent: "back-1", Seq: 5, Payload: json.RawMessage(`{"text":"card 4111"}`), At: t0, ForkPoint: true},
		{Pos: 6, Entry: "processed", Kind: "handoff", FromAgent: "front-1", ToAgent: "back-1", Seq: 5, Payload: json.RawMessage(`{"text":"card 4111"}`), At: t0},
		{Pos: 7, Entry: domain.EntryStep, FromAgent: "back-1", At: t0, Step: &domain.TurnStep{AgentID: "back-1", Epoch: 1, Step: 1, Final: true, Notes: []domain.Note{domain.SummaryNote("filed it")}}, ForkPoint: true},
	}
	return s, agents, rows
}

func activityRead(c domain.Caller, s domain.Session, agents []domain.Agent) sessionRead {
	r := sessionRead{c: c, get: GetSessionResult{Session: s, Agents: agents}, byID: map[string]domain.Agent{}}
	for _, a := range agents {
		r.byID[a.ID] = a
	}
	r.manif, _ = domain.ManifestOf(s)
	r.hasMan = true
	return r
}

// The read filter: a caller who may not read an actor's ledger gets none
// of its activities and no preview in the acts it is shown. The journal
// refuses such a caller before it reads (view/activity is a ledger
// reader's), so this is the assembly's own rule, as it is the rows'.
func TestTheActivitiesTheReadFilterDoesNotReach(t *testing.T) {
	s, agents, rows := activityFixture()
	ops := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)
	whole := ops.assemble(rows, nil)
	require.Len(t, whole.activities().Slice(), 2)
	assert.True(t, whole.reaches("back-1"))
	front := whole.all[0].public()
	assert.Equal(t, "my card is 4111", front.Acts[0].Preview)
	assert.Equal(t, "Read a message from Ana: “my card is 4111”", plainClause(front.Acts[0].Lead))
	sent := front.Acts[len(front.Acts)-1]
	assert.Equal(t, ActSent, sent.Kind)
	assert.Equal(t, "card 4111", sent.Preview)

	ana := activityRead(domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, s), s, agents)
	part := ana.assemble(rows, nil)
	assert.False(t, part.reaches("back-1"), "an internal root is not the outside's to see")
	assert.True(t, part.reaches("front-1"))
	raw, _ := json.Marshal(part.all[0].public())
	assert.NotContains(t, string(raw), "4111", "a caller who does not read the ledger whole gets no preview")
}

// A grade is a judged act on the activity it judged (V16): the one holding
// the last step of its window's actor, telling the window's steps of that
// actor and naming its turn and the window in words; a session-wide one on
// the activity holding the window's last step. It names its grade (V14).
func TestAGradeIsAJudgedAct(t *testing.T) {
	s, agents, rows := activityFixture()
	ops := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)
	v, th := 0.4, 0.7
	at := rows[0].At.Add(time.Minute)
	src := &LedgerGradeSource{Kind: "monitor", Monitor: "m1"}
	b := ops.assemble(rows, []LedgerGrade{{Eval: "tone", Version: 2, Actors: []string{"front-1"}, FromPos: 1, ToPos: 4, Value: &v, Threshold: &th, ID: "eu.s1/2/1/monitor:m1", Source: src, At: at},
		{Eval: "overall", Version: 1, FromPos: 1, ToPos: 7, Value: &th}})
	front := b.activities().At(0).public()
	var judged Act
	for _, a := range front.Acts {
		if a.Kind == ActJudged {
			judged = a
		}
	}
	assert.Equal(t, ActJudged, judged.Kind)
	assert.Equal(t, "tone", judged.Eval)
	require.NotNil(t, judged.Passed)
	assert.False(t, *judged.Passed)
	assert.Equal(t, "Judged by `tone` v2 over its first turn (step 1): `0.40` against `0.70`, failed", plainClause(judged.Lead))
	assert.Equal(t, []StepSpan{{From: 1, To: 1}}, judged.Steps, "the window's steps of its actor")
	assert.Equal(t, int64(1), judged.Turn)
	assert.Equal(t, at, judged.At, "when the grade was made")
	assert.Equal(t, &ActWindow{Actor: "front-1", Turns: []int64{1}, FromStep: 1, ToStep: 1}, judged.Window)
	require.NotNil(t, judged.Grade)
	assert.Equal(t, "eu.s1/2/1/monitor:m1", judged.Grade.ID)
	assert.Equal(t, src, judged.Grade.Source)
	assert.Equal(t, &ActRefs{Grade: "eu.s1/2/1/monitor:m1"}, judged.Refs)
	assert.False(t, front.Mechanical, "a judgement is not bookkeeping")
	back := b.activities().At(1).public()
	overall := back.Acts[len(back.Acts)-1]
	assert.Equal(t, "overall", overall.Eval, "a session-wide grade on the activity holding its window's last step")
	assert.True(t, overall.Window.Whole)
	assert.Equal(t, "Judged by `overall` v1 over the whole session (steps 1 to 2): `0.70`", plainClause(overall.Lead))
	assert.Equal(t, []StepSpan{{From: 2, To: 2}}, overall.Steps)
}

// plainClause is a clause in words, the way the terminal prints it.
func plainClause(c Clause) string {
	var b strings.Builder
	for _, p := range c.Parts {
		switch p.K {
		case "quote":
			b.WriteString("“" + p.V + "”")
		case "code":
			b.WriteString("`" + p.V + "`")
		default:
			b.WriteString(p.V)
		}
	}
	parts := b.String()
	if parts == "" || strings.HasPrefix(parts, ":") || strings.HasPrefix(parts, ",") {
		return c.Verb + parts
	}
	return strings.TrimSpace(c.Verb + " " + parts)
}

// V1: a priced model call and a priced tool: each act carries its own
// cost, the step's rest goes to the act that owns the step, and the
// activity's cost is its acts'.
func TestAnActivitysCostIsItsActs(t *testing.T) {
	s, agents, rows := activityFixture()
	t0 := rows[0].At
	call := domain.FunctionCall("c1", "lookup", `{"q":"x"}`)
	resp := domain.AssistantText("checking")
	resp.Arbor = &domain.ItemMeta{Served: &domain.Served{Provider: "anthropic", Model: "m-1"}, Usage: &domain.Usage{Input: 100, CacheRead: 20, Output: 7}, Cost: &domain.Cost{Priced: true, Total: 300}}
	result := domain.FunctionResult("c1", "lookup", `{"ok":true}`)
	result.Arbor = &domain.ItemMeta{Cost: &domain.Cost{Priced: true, Total: 50}}
	one, _ := json.Marshal([]domain.Item{resp, call})
	two, _ := json.Marshal([]domain.Item{result})
	rows = append(rows[:2],
		domain.LedgerEntry{Pos: 3, Entry: domain.EntryStep, FromAgent: "front-1", At: t0, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 1, Entries: one, Meter: domain.Meter{domain.CounterCostMicros: 320}}},
		domain.LedgerEntry{Pos: 4, Entry: domain.EntryStep, FromAgent: "front-1", At: t0.Add(2 * time.Second), Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 2, Final: true, Entries: two, Meter: domain.Meter{domain.CounterCostMicros: 50}}})
	ops := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)
	a := ops.assemble(rows, nil).all[0].public()
	require.Equal(t, int64(370), a.CostMicros)
	var sum int64
	var model, ran *Act
	for i := range a.Acts {
		sum += a.Acts[i].CostMicros
		switch a.Acts[i].Kind {
		case ActSaid:
			model = &a.Acts[i]
		case ActCalled:
			ran = &a.Acts[i]
		}
	}
	assert.Equal(t, a.CostMicros, sum, "the activity's cost is its acts'")
	require.NotNil(t, model)
	require.NotNil(t, ran)
	assert.Equal(t, int64(50), ran.CostMicros, "the tool's result's cost")
	assert.Equal(t, "m-1", model.Model)
	assert.Equal(t, int64(120), model.TokensIn, "in counts the cached")
	assert.Equal(t, int64(20), model.TokensCached)
	assert.Equal(t, []string{"lookup"}, model.Calls)
	assert.Equal(t, "Asked the model → “checking”, then called lookup", plainClause(model.Lead))
	assert.Equal(t, 1, a.ModelCalls)
	assert.Equal(t, 1, a.ToolCalls)
	assert.Equal(t, int64(120), a.TokensIn)
}

// V7: remember and recall told by what they did, the JSON result behind
// mechanics; a recall that found nothing says so.
func TestMemoryToolsAreToldByWhatTheyDid(t *testing.T) {
	s, agents, rows := activityFixture()
	t0 := rows[0].At
	resp := domain.AssistantText("")
	resp.Arbor = &domain.ItemMeta{Served: &domain.Served{Provider: "p", Model: "m"}}
	one, _ := json.Marshal([]domain.Item{resp, domain.FunctionCall("c1", "remember", `{"key":"pet","text":"a cat"}`), domain.FunctionCall("c2", "recall", `{"key":"pet"}`),
		domain.FunctionResult("c1", "remember", `{"remembered":true,"key":"pet","version":1}`), domain.FunctionResult("c2", "recall", `{"key":"pet","found":false,"keys":[]}`)})
	rows = append(rows[:2], domain.LedgerEntry{Pos: 3, Entry: domain.EntryStep, FromAgent: "front-1", At: t0, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 1, Final: true, Entries: one}})
	ops := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)
	a := ops.assemble(rows, nil).all[0].public()
	var leads []string
	for _, act := range a.Acts {
		if act.Kind == ActCalled {
			leads = append(leads, plainClause(act.Lead))
			require.NotEmpty(t, act.Rest)
			assert.True(t, act.Rest[len(act.Rest)-1].Mechanical, "the JSON result is behind mechanics")
		}
	}
	assert.Equal(t, []string{"Remembered `pet`", "Recalled `pet`: not found"}, leads)
}
