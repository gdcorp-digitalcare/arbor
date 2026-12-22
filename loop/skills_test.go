package loop_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// Skills (model.md §6 "Skills"): a loaded skill's prompt is a labelled
// block of the dynamic tail and its tools join the offered set; unloading
// removes both; every change is a ledger event.

const (
	combatRules = "Initiative: everyone rolls a die, highest acts first."
	travelRules = "Each leg of a journey costs a day of supplies."
)

// skillTool answers with its own name and records that it ran.
func skillTool(name string, ran *[]string, mu *sync.Mutex) domain.LoopTool {
	return domain.LoopTool{Name: name, Description: "The " + name + " tool.", Parameters: json.RawMessage(`{"type":"object"}`),
		Annotations: domain.ToolAnnotations{ReadOnly: true},
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			mu.Lock()
			*ran = append(*ran, name)
			mu.Unlock()
			return json.RawMessage(`{"tool":"` + name + `"}`), nil
		}}
}

// skillsRequest is a request offering combat (attack) and travel (journey).
func (h *harness) skillsRequest(ran *[]string, mod ...func(*domain.LoopRequest)) domain.LoopRequest {
	var mu sync.Mutex
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"a goblin attacks"}`)}))
	req.Skills = []domain.LoopSkill{
		{Name: "combat", Description: "Resolving fights", Prompt: combatRules, Tools: []domain.LoopTool{skillTool("attack", ran, &mu)}},
		{Name: "travel", Description: "Journeys", Prompt: travelRules, Tools: []domain.LoopTool{skillTool("journey", ran, &mu)}},
	}
	for _, m := range mod {
		m(&req)
	}
	return req
}

func skillBlock(items []domain.Item) string {
	for _, it := range items {
		if it.Role == domain.RoleSystem && strings.HasPrefix(it.Text(), "[skill: ") {
			return it.Text()
		}
	}
	return ""
}

func TestSkillLoadAddsTheBlockAndTheToolsUnloadRemovesThem(t *testing.T) {
	var ran []string
	h := newHarness(t)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", loop.SkillList, `{}`)}},
		{calls: []domain.Item{call("c2", loop.SkillLoad, `{"name":"combat"}`)}},
		{calls: []domain.Item{call("c3", "attack", `{}`)}},
		{calls: []domain.Item{call("c4", loop.SkillUnload, `{"name":"combat"}`)}},
		{text: "the goblin falls"},
	}
	res := h.run(h.skillsRequest(&ran))
	assert.Equal(t, "the goblin falls", res.Reply)
	reqs := h.gw.requests()
	require.Len(t, reqs, 5)

	assert.JSONEq(t, `{"skills":[
	  {"name":"combat","description":"Resolving fights","loaded":false,"tools":["attack"]},
	  {"name":"travel","description":"Journeys","loaded":false,"tools":["journey"]}],"max_loaded":3}`, h.resultOf("c1"))
	assert.JSONEq(t, `{"skill":"combat","loaded":true,"already":false,"tools":["attack"]}`, h.resultOf("c2"))

	// before the load: the skill tools exist but are not offered, and no block
	for _, i := range []int{0, 1} {
		assert.NotContains(t, h.toolNames(i), "attack")
		assert.NotContains(t, h.toolNames(i), "journey")
		assert.Empty(t, skillBlock(reqs[i].Items))
	}
	assert.Contains(t, h.toolNames(0), loop.SkillList)
	assert.Contains(t, h.toolNames(0), loop.SkillLoad)
	assert.Contains(t, h.toolNames(0), loop.SkillUnload)

	// after it: the block is in the tail, the tool in the list, and it runs
	for _, i := range []int{2, 3} {
		assert.Equal(t, "[skill: combat]\n"+combatRules, skillBlock(reqs[i].Items))
		assert.Contains(t, h.toolNames(i), "attack")
		assert.NotContains(t, h.toolNames(i), "journey")
	}
	assert.Equal(t, []string{"attack"}, ran)
	// the tail, never the instructions: the prefix stays stable for caching
	for _, r := range reqs {
		assert.Equal(t, reqs[0].Instructions, r.Instructions)
		assert.NotContains(t, r.Instructions, combatRules)
	}
	last := reqs[2].Items[len(reqs[2].Items)-1]
	assert.Equal(t, domain.RoleSystem, last.Role, "the block sits after the conversation")

	// unloaded: both gone
	assert.JSONEq(t, `{"skill":"combat","unloaded":true}`, h.resultOf("c4"))
	assert.Empty(t, skillBlock(reqs[4].Items))
	assert.NotContains(t, h.toolNames(4), "attack")

	// the events commit with the calls that made them
	loaded, unloaded := h.events(domain.LedgerEventSkillLoaded), h.events(domain.LedgerEventSkillUnloaded)
	require.Len(t, loaded, 1)
	require.Len(t, unloaded, 1)
	assert.JSONEq(t, `{"agent_id":"a1","skill":"combat"}`, string(loaded[0].Payload))
	assert.JSONEq(t, `{"agent_id":"a1","skill":"combat"}`, string(unloaded[0].Payload))
	for _, c := range h.checkpoints {
		for _, e := range c.events {
			if e.Kind == domain.LedgerEventSkillLoaded {
				assert.Contains(t, string(c.entries), `"callId":"c2"`, "skill_loaded rides the skill_load result")
			}
		}
	}
	st, ok := domain.SkillsOf(res.State)
	require.True(t, ok, "the loaded set commits with the turn")
	assert.Empty(t, st.Loaded)
}

// The loaded set is state: the next activation reads it and shows the block
// from its first call.
func TestLoadedSkillsCarryToTheNextActivation(t *testing.T) {
	var ran []string
	h := newHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", loop.SkillLoad, `{"name":"travel"}`)}}, {text: "ok"}}
	res := h.run(h.skillsRequest(&ran))
	st, ok := domain.SkillsOf(res.State)
	require.True(t, ok)
	assert.Equal(t, []string{"travel"}, st.Loaded)

	h2 := newHarness(t)
	h2.agent.State = res.State
	h2.gw.plan = []reply{{text: "onward"}}
	res2 := h2.run(h2.skillsRequest(&ran))
	assert.Equal(t, "[skill: travel]\n"+travelRules, skillBlock(h2.gw.requests()[0].Items))
	assert.Contains(t, h2.toolNames(0), "journey")
	assert.Nil(t, res2.State, "nothing changed")
	assert.Empty(t, h2.events(domain.LedgerEventSkillLoaded))
}

// At most MaxSkills are loaded at once; past it the load is a tool error and
// nothing changes.
func TestSkillLoadIsCapped(t *testing.T) {
	var ran []string
	h := newHarness(t)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", loop.SkillLoad, `{"name":"combat"}`)}},
		{calls: []domain.Item{call("c2", loop.SkillLoad, `{"name":"travel"}`), call("c3", loop.SkillLoad, `{"name":"combat"}`), call("c4", loop.SkillLoad, `{"name":"dragons"}`)}},
		{text: "ok"},
	}
	res := h.run(h.skillsRequest(&ran, func(r *domain.LoopRequest) { r.MaxSkills = 1 }))
	assert.Contains(t, h.resultOf("c2"), "at most 1 skills are loaded at once (loaded: combat); skill_unload one first")
	assert.JSONEq(t, `{"skill":"combat","loaded":true,"already":true,"tools":["attack"]}`, h.resultOf("c3"))
	assert.Contains(t, h.resultOf("c4"), `no skill \"dragons\"`)
	assert.Len(t, h.events(domain.LedgerEventSkillLoaded), 1, "only the load that changed something")
	st, _ := domain.SkillsOf(res.State)
	assert.Equal(t, []string{"combat"}, st.Loaded)
}

// A skill's tool called while the skill is not loaded is not run: the model
// is told which skill to load.
func TestCallingAnUnloadedSkillToolAsksToLoadTheSkill(t *testing.T) {
	var ran []string
	h := newHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "attack", `{}`)}}, {text: "ok"}}
	h.run(h.skillsRequest(&ran))
	assert.Empty(t, ran)
	assert.Contains(t, h.resultOf("c1"), `attack comes with the skill combat, which is not loaded: call skill_load with name \"combat\" first`)
}

// A skill loaded at start is in the first request, and the first activation
// records it in the ledger and the state, once.
func TestASkillLoadedAtStartIsRecordedOnce(t *testing.T) {
	var ran []string
	h := newHarness(t)
	h.gw.plan = []reply{{text: "ok"}}
	initial := func(r *domain.LoopRequest) { r.Skills[1].Loaded = true }
	res := h.run(h.skillsRequest(&ran, initial))
	assert.Equal(t, "[skill: travel]\n"+travelRules, skillBlock(h.gw.requests()[0].Items))
	loaded := h.events(domain.LedgerEventSkillLoaded)
	require.Len(t, loaded, 1)
	assert.JSONEq(t, `{"agent_id":"a1","skill":"travel","initial":true}`, string(loaded[0].Payload))
	st, ok := domain.SkillsOf(res.State)
	require.True(t, ok)
	assert.Equal(t, []string{"travel"}, st.Loaded)

	// unloading it sticks: the state, not the definition, says what is loaded
	h2 := newHarness(t)
	h2.agent.State = domain.WithSkills(json.RawMessage(`{}`), &domain.SkillsState{})
	h2.gw.plan = []reply{{text: "ok"}}
	h2.run(h2.skillsRequest(&ran, initial))
	assert.Empty(t, skillBlock(h2.gw.requests()[0].Items))
	assert.Empty(t, h2.events(domain.LedgerEventSkillLoaded))
}

// A tool a skill names that the agent also has as a base tool is the base
// tool: always offered, never hidden.
func TestASkillToolInTheBaseListStaysOffered(t *testing.T) {
	var ran []string
	var mu sync.Mutex
	h := newHarness(t)
	h.gw.plan = []reply{{text: "ok"}}
	req := h.skillsRequest(&ran)
	req.Tools = []domain.LoopTool{skillTool("attack", &ran, &mu)}
	h.run(req)
	assert.Contains(t, h.toolNames(0), "attack")
	assert.NotContains(t, h.toolNames(0), "journey")
}

// An agent without skills gets no skill tools.
func TestNoSkillsNoSkillTools(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.NotContains(t, h.toolNames(0), loop.SkillList)
	assert.NotContains(t, h.toolNames(0), "search")
	assert.NotContains(t, h.toolNames(0), "read")
}

// skill_load's change of the loaded set commits with its result (the
// agent's own state, docs/2026-10-04-design-agent.md 3b): a node that claims the agent
// after a crash reads the set from the row, with nothing folded or replayed.
func TestLoadedSkillsSurviveAClaimByAnotherNode(t *testing.T) {
	var ran []string
	h := newHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", loop.SkillLoad, `{"name":"combat"}`)}}, {text: "never committed"}}
	h.run(h.skillsRequest(&ran))
	require.GreaterOrEqual(t, len(h.checkpoints), 2)
	result := h.checkpoints[1]
	st, ok := domain.SkillsOf(result.state)
	require.True(t, ok, "the result's checkpoint carries the state")
	assert.Equal(t, []string{"combat"}, st.Loaded)

	tc := h.crashAfter(2) // the response and the result; the final step is lost
	row, err := h.coord.GetAgent(context.Background(), "a1")
	require.NoError(t, err)
	got, ok := domain.SkillsOf(row.State)
	require.True(t, ok, "the row has the loaded set: no fold")
	assert.Equal(t, []string{"combat"}, got.Loaded)

	req := h.skillsRequest(&ran)
	req.Turn = tc
	h.gw.plan = []reply{{text: "ok"}}
	n := len(h.gw.requests())
	res := h.run(req)
	assert.Equal(t, "[skill: combat]\n"+combatRules, skillBlock(h.gw.requests()[n].Items))
	assert.Empty(t, res.State, "nothing changed since the claim")
}

// The oracle (model.md §20) with skills: the loaded set is read from the
// agent's committed state alone into a fresh agent state (no fold of
// events), the same activation runs again, and the request it sends, skill
// block and tools included, is byte for byte the recorded one.
func TestLedgerRebuildsTheSkillBlockExactly(t *testing.T) {
	var ran []string
	rec := &exchanges{}
	h := newHarness(t, func(c *loop.Config) { c.Exchanges = rec; c.Window = 4 })
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"no_compaction":true}`)
	initial := func(r *domain.LoopRequest) { r.Skills[1].Loaded = true }
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", loop.SkillLoad, `{"name":"combat"}`)}}, {text: "ready"}}
	res := h.runAndCommit(h.skillsRequest(&ran, initial))
	h.agent.State = res.State
	h.gw.plan = []reply{{calls: []domain.Item{call("c2", loop.SkillUnload, `{"name":"travel"}`)}}, {calls: []domain.Item{call("c3", "attack", `{}`)}}, {text: "hit"}}
	res = h.runAndCommit(h.skillsRequest(&ran, initial))
	h.agent.State = res.State

	// the activation under test, recorded
	inbox := []domain.Message{h.msg(4, domain.KindUserMsg, `{"text":"again"}`)}
	h.gw.plan = []reply{{text: "again"}}
	rec.got = nil
	req := h.skillsRequest(&ran, initial)
	req.Turn = h.turn(inbox)
	h.run(req)
	require.Len(t, rec.got, 1)
	recorded := rec.got[0].Request
	require.Contains(t, string(recorded), "[skill: combat]")
	require.NotContains(t, string(recorded), "[skill: travel]")
	require.Contains(t, string(recorded), `"attack"`)

	// the loaded set from the agent's committed state alone: nothing is
	// folded from events (docs/2026-10-04-design-agent.md 3b)
	sk, ok := domain.SkillsOf(h.agent.State)
	require.True(t, ok)
	assert.Equal(t, []string{"combat"}, sk.Loaded)
	h.agent.State = domain.WithSkills(json.RawMessage(`{}`), &sk)
	fresh := memory.NewEphemeralStore()
	replay, err := loop.New(loop.Config{Generator: h.gw, Steps: h.coord, ActorLedgers: h.coord, Ledger: h.coord, ContextCache: fresh, Clock: h.clock,
		IDs: memory.NewIDGen("id"), Timers: timers{}, CallTimers: heldTimers{}, Exchanges: rec, Window: 4, DemoTools: true,
		Base: domain.ModelConfig{Model: "base-model", API: "chat", BaseURL: "http://base/v1"}})
	require.NoError(t, err)
	h.gw.plan = []reply{{text: "again"}}
	rec.got = nil
	req = h.skillsRequest(&ran, initial)
	req.Turn = h.turn(inbox)
	_, err = replay.Run(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, rec.got, 1)
	assert.Equal(t, string(recorded), string(rec.got[0].Request), "the ledger rebuilds the request exactly")
}
