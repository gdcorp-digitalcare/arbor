package loop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/loaapp/arbor/domain/coordtest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/model"
)

// crashAfter commits the run's first n checkpoints as the runtime would (a
// non-final epoch: entries and the effects each one carried), as if the node
// died right after the nth, and claims the agent again: the Activation of
// the turn that resumes it.
func (h *harness) crashAfter(n int) domain.Activation {
	h.t.Helper()
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0)
	require.NoError(h.t, err)
	require.True(h.t, ok)
	for i, cp := range h.checkpoints[:n] {
		require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: i + 1, Node: "n", Out: domain.Step{Recorded: cp.entries, Send: cp.sends, Labels: cp.labels, State: cp.state}}, t0))
	}
	// the lease runs out; the next claim resumes the epoch
	c, ok, err = h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0.Add(2*time.Minute))
	require.NoError(h.t, err)
	require.True(h.t, ok)
	require.NotEmpty(h.t, c.Resume)
	h.agent = c.Agent
	h.checkpoints = nil
	return h.turn(nil, func(tc *domain.Activation) { tc.Agent = c.Agent })
}

// #5: a spawn's child and boot (and its first checkup) commit with the
// checkpoint that journals the spawn's result, not with the final step: a
// kill after that row leaves the child.
func TestSpawnCommitsWithItsResult(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher","checkup":"30s"}]}`)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"alpha"}`), call("c2", "echo", `{"text":"x"}`)}},
		{calls: []domain.Item{call("c3", "join", `{"child_ids":["id-1"],"timeout_seconds":30}`)}},
	}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Empty(t, spawnsOf(res.Send), "nothing is left for the final step")

	require.GreaterOrEqual(t, len(h.checkpoints), 3)
	assert.True(t, h.checkpoints[0].model, "the response with the calls")
	assert.Empty(t, h.checkpoints[0].spawns)
	spawnRow := h.checkpoints[1]
	var items []domain.Item
	require.NoError(t, json.Unmarshal(spawnRow.entries, &items))
	require.Len(t, items, 1)
	assert.Equal(t, "c1", items[0].CallID, "the spawn's result row")
	require.Len(t, spawnRow.spawns, 1, "carries the child")
	assert.Equal(t, "id-1", spawnRow.spawns[0].Agent.ID)
	assert.Contains(t, items[0].OutputText(), "id-1")
	require.Len(t, spawnRow.messages, 1, "and its first checkup")
	_, isCheckup := domain.IsCheckup(spawnRow.messages[0])
	assert.True(t, isCheckup)
	assert.Empty(t, h.checkpoints[2].spawns, "echo's row carries nothing")

	// The join's deadline wake is the turn's: it stays for the final step.
	require.Len(t, messagesOf(res.Send), 1)
	assert.True(t, domain.IsJoinTimeout(messagesOf(res.Send)[0]))
}

// #5: killed after the spawn's row committed, the resume finds the child
// (its spawn event is on the ledger) and spawns nothing again.
func TestResumeAfterACommittedSpawnDoesNotSpawnAgain(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"alpha"}`)}},
		{text: "spawned"},
	}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, h.checkpoints[1].spawns, 1)
	child := h.checkpoints[1].spawns[0].Agent.ID

	tc := h.crashAfter(2) // the response and the spawn's result
	got, err := h.coord.GetAgent(context.Background(), child)
	require.NoError(t, err, "the child committed with the spawn's row")
	assert.Equal(t, "a1", got.ParentID)

	h.gw.plan = []reply{{text: "resumed"}}
	res := h.runAll(h.request(tc))
	assert.Equal(t, "resumed", res.Reply)
	assert.Empty(t, spawnsOf(res.Send), "the resume does not spawn it again")
	for _, a := range res.Audit {
		assert.NotContains(t, string(a), "spawn.recovered")
	}
}

// #6a: a turn spawns at most max_spawns_per_turn children; past it the
// spawn is refused with a result the model sees.
func TestSpawnsPerTurnAreCapped(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}],"max_spawns_per_turn":2}`)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"one"}`), call("c2", "spawn", `{"template":"researcher","task":"two"}`)}},
		{calls: []domain.Item{call("c3", "spawn", `{"template":"researcher","task":"three"}`)}},
		{text: "done"},
	}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Len(t, spawnsOf(res.Send), 2)
	assert.Contains(t, h.resultOf("c3"), "spawn limit for this turn reached (2); join the children you have")
}

func TestSpawnsPerTurnDefault(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	var calls []domain.Item
	for i := 1; i <= domain.DefaultMaxSpawnsPerTurn+1; i++ {
		calls = append(calls, call(fmt.Sprintf("c%d", i), "spawn", fmt.Sprintf(`{"template":"researcher","task":"task %d"}`, i)))
	}
	h.gw.plan = []reply{{calls: calls}, {text: "done"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Len(t, spawnsOf(res.Send), 8)
	refused := 0
	for i := 1; i <= 9; i++ {
		if strings.Contains(h.resultOf(fmt.Sprintf("c%d", i)), "spawn limit for this turn reached (8)") {
			refused++ // the calls run together: which one is refused is a race
		}
	}
	assert.Equal(t, 1, refused)
}

// #6b: the same template and task (case and spacing aside) as a child of
// this turn answers with that child; no new agent.
func TestADuplicateSpawnReturnsTheExistingChild(t *testing.T) {
	h := newHarness(t)
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"Find the DNS records"}`)}},
		{calls: []domain.Item{call("c2", "spawn", `{"template":"researcher","task":"  find the dns   records "}`), call("c3", "spawn", `{"template":"researcher","task":"find the MX records"}`)}},
		{calls: []domain.Item{call("c4", "spawn", `{"template":"researcher","task":"find the mx records"}`), call("c5", "spawn", `{"template":"researcher","task":"find the mx records"}`)}},
		{text: "done"},
	}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 2, "one child per task")
	dns, mx := spawnsOf(res.Send)[0].Agent.ID, spawnsOf(res.Send)[1].Agent.ID
	assert.JSONEq(t, fmt.Sprintf(`{"child_id":%q,"name":"researcher-1","template":"researcher","existing":true}`, dns), h.resultOf("c2"))
	assert.NotContains(t, h.resultOf("c3"), "existing", "another task")
	assert.JSONEq(t, fmt.Sprintf(`{"child_id":%q,"name":"researcher-2","template":"researcher","existing":true}`, mx), h.resultOf("c4"))
	assert.JSONEq(t, fmt.Sprintf(`{"child_id":%q,"name":"researcher-2","template":"researcher","existing":true}`, mx), h.resultOf("c5"))
}

// #6b: a child of an earlier turn with the same task that still runs is
// answered too; a closed one is not.
func TestADuplicateOfARunningChildReturnsIt(t *testing.T) {
	status := domain.AgentRunning
	h := newHarness(t, func(c *loop.Config) {
		c.Agents = agentsFn(func(id string) (domain.Agent, error) {
			if id == "old-1" {
				return domain.Agent{ID: "old-1", SessionID: "s1", ParentID: "a1", Status: status}, nil
			}
			return domain.Agent{}, domain.NotFound("agent", id)
		})
	})
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[{"template":"researcher"}]}`)
	h.commit(`[{"type":"message","role":"user","content":"research"},`+
		`{"type":"function_call","callId":"k1","name":"spawn","status":"completed","arguments":"{\"template\":\"researcher\",\"task\":\"dig\"}"},`+
		`{"type":"function_call_result","callId":"k1","name":"spawn","status":"completed","output":"{\"child_id\":\"old-1\",\"template\":\"researcher\"}"},`+
		`{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"spawned"}]}]`, true)

	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"Dig"}`)}}, {text: "ok"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"again"}`)})))
	assert.Empty(t, spawnsOf(res.Send))
	assert.JSONEq(t, `{"child_id":"old-1","template":"researcher","existing":true}`, h.resultOf("c1"))

	status = domain.AgentClosed
	h.checkpoints = nil
	h.gw.plan = []reply{{calls: []domain.Item{call("c2", "spawn", `{"template":"researcher","task":"dig"}`)}}, {text: "ok"}}
	res = h.runAll(h.request(h.turn([]domain.Message{h.msg(3, domain.KindUserMsg, `{"text":"once more"}`)})))
	assert.Len(t, spawnsOf(res.Send), 1, "the old child closed: a new one")
}

// exhausted is a harness whose session has spent its budget.
func exhaustedHarness(t *testing.T, budget, spent int64, policy string) *harness {
	h := newHarness(t)
	var cfg domain.BudgetConfig
	if policy != "" {
		require.NoError(t, json.Unmarshal([]byte(policy), &cfg))
	}
	h.setBudget(budget, spent, cfg)
	return h
}

func priced(micros int64) domain.Cost {
	return domain.Cost{Priced: true, Total: micros, Source: domain.CostFromSheet, SheetVersion: "v"}
}

// #8 onExhausted: finish: an exhausted session's turn makes one model call,
// told to answer now; a response that still calls tools ends the turn after
// them, without a second call.
func TestExhaustedTurnMakesOneModelCall(t *testing.T) {
	h := exhaustedHarness(t, 1000, 1000, "")
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}}, {text: "never asked"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, h.gw.requests(), 1, "one call, not two")
	tail := strings.Join(systemTexts(h.gw.requests()[0].Items), "\n")
	assert.Contains(t, tail, loop.ConserveDirective)
	assert.Contains(t, tail, loop.ExhaustedDirective)
	assert.NotEmpty(t, h.resultOf("c1"), "the calls it made are answered")
	assert.Equal(t, domain.ExitCompleted, res.Exit)
	found := false
	for _, a := range res.Audit {
		found = found || strings.Contains(string(a), `"budget.capped"`)
	}
	assert.True(t, found, "the cap is on the record")
}

// §7c (found by the soak): the exhausted call sets tool_choice: none so the
// "answer now" directive cannot be undermined by a tool call (a provider
// rejects tool history without tool definitions, so Tools stays offered).
// A compliant response then carries no calls, and the turn ends with it.
func TestExhaustedCallSetsToolChoiceNoneAndEndsWithTheReply(t *testing.T) {
	h := exhaustedHarness(t, 1000, 1000, "")
	h.gw.plan = []reply{{text: "here is what I have"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, h.gw.requests(), 1)
	assert.Equal(t, model.ToolChoiceNone, h.gw.requests()[0].ToolChoice)
	assert.NotEmpty(t, h.gw.requests()[0].Tools, "tools stay offered: a provider rejects tool history without tool definitions")
	assert.Equal(t, "here is what I have", res.Reply)
	assert.Equal(t, domain.ExitCompleted, res.Exit)
}

// A turn that exhausts the budget mid-way gets one more call, told to
// answer now.
func TestTurnThatExhaustsTheBudgetGetsOneMoreCall(t *testing.T) {
	h := exhaustedHarness(t, 1000, 900, "")
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}, cost: priced(150)},
		{calls: []domain.Item{call("c2", "echo", `{"text":"y"}`)}, cost: priced(10)},
		{text: "never asked"},
	}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	assert.NotContains(t, strings.Join(systemTexts(reqs[0].Items), "\n"), loop.ExhaustedDirective)
	assert.Contains(t, strings.Join(systemTexts(reqs[1].Items), "\n"), loop.ExhaustedDirective)
}

// #8: the breach (spend past budget × (1 + overage)) is the kernel's fact:
// a notify threshold on the session's cost cap, so the commit that crosses
// it publishes cap_reached (domain.BudgetConfig.Caps; the coordtest cap
// scenarios). The loop tells an exposed client once: one `error` outbox
// event {code: budget_exhausted} with the call that crossed; a turn that
// starts past the line says nothing more.
func TestBudgetBreachIsRecordedOnce(t *testing.T) {
	h := exhaustedHarness(t, 1000, 900, "")
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "echo", `{"text":"x"}`)}, cost: priced(250)}, // 1150 > 1100
		{text: "done", cost: priced(10)},
	}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Empty(t, committedEvents(h.checkpoints, "budget_exceeded"), "no loop event: the breach is the kernel's cap_reached")
	assert.Contains(t, h.ses.Caps[0].Thresholds, domain.Threshold{At: 1101, Action: domain.CapNotify}, "the breach line, one past the limit")
	var errs int
	for _, o := range domain.SentOutbox(res.Send) {
		if o.Kind == "error" {
			errs++
			assert.Contains(t, string(o.Payload), `"code":"budget_exhausted"`)
		}
	}
	assert.Equal(t, 1, errs)

	// the next turn starts past the line: nothing more is said
	h2 := exhaustedHarness(t, 1000, 1160, "")
	h2.gw.plan = []reply{{text: "done", cost: priced(10)}}
	res = h2.run(h2.request(h2.turn([]domain.Message{h2.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Empty(t, domain.SentOutbox(res.Send))
}

// The overage allowance is the session's pinned policy.
func TestBudgetBreachHonorsThePinnedOverage(t *testing.T) {
	h := exhaustedHarness(t, 1000, 900, `{"overage_pct":50}`)
	h.gw.plan = []reply{{text: "done", cost: priced(300)}} // 1200 < 1500
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Empty(t, domain.SentOutbox(res.Send), "within the pinned allowance: no error")
	assert.Contains(t, h.ses.Caps[0].Thresholds, domain.Threshold{At: 1501, Action: domain.CapNotify})
}

// #9: in conserve a template's own cap shrinks to the share of the
// headroom, and the share is the session's pinned policy.
func TestConserveShrinksTemplateCapsToTheShare(t *testing.T) {
	h := budgetHarness(t, 1000, 800, `{"template":"researcher","cap_micros":150}`)
	h.setBudget(1000, 800, domain.BudgetConfig{ConserveChildFraction: 0.5})
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"dig"}`)}}, {text: "ok"}}
	res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	require.Len(t, spawnsOf(res.Send), 1)
	assert.EqualValues(t, 100, domain.Allowance(spawnsOf(res.Send)[0].Agent), "min(150, (1000-800) × 0.5)")
}
