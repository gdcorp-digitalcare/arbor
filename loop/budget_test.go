package loop_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// Budget modes drive the platform's levers before the model's behavior
// (model.md §10.2), and the model is never told a number (§10.3).

func budgetHarness(t *testing.T, budget, spent int64, template string) *harness {
	h := newHarness(t)
	h.setBudget(budget, spent, domain.BudgetConfig{})
	h.agent.Modules[domain.ModuleSubagents] = json.RawMessage(`{"templates":[` + template + `]}`)
	return h
}

// setBudget makes the harness's session one created with a pool under
// policy (its pool pinned with the policy, the policy's caps on
// cost_micros the session's) that has spent spent (its meter), as session
// creation and the commits would (docs/2026-10-04-design-kernel.md §7).
func (h *harness) setBudget(pool, spent int64, policy domain.BudgetConfig) {
	policy.SessionMicros = pool
	raw, err := json.Marshal(map[string]any{"vars": map[string]any{}, "budget": policy})
	require.NoError(h.t, err)
	h.ses.Params, h.ses.Caps = raw, policy.Caps(pool)
	h.ses.Meter = domain.Meter{domain.CounterCostMicros: spent}
}

func TestBudgetModesDriveTheLevers(t *testing.T) {
	spawnThenAnswer := []reply{{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"dig"}`)}}, {text: "ok"}}

	t.Run("normal: the template's cap rides on the child", func(t *testing.T) {
		h := budgetHarness(t, 1000, 100, `{"template":"researcher","cap_micros":500}`)
		h.gw.plan = spawnThenAnswer
		res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
		require.Len(t, spawnsOf(res.Send), 1)
		assert.EqualValues(t, 500, domain.Allowance(spawnsOf(res.Send)[0].Agent), "an allowance: a subtree cap on cost_micros")
		assert.Equal(t, []domain.Cap{domain.AllowanceCap(500)}, spawnsOf(res.Send)[0].Agent.Caps)
		assert.Empty(t, res.Audit)
		assert.Empty(t, systemTexts(h.gw.requests()[0].Items), "no directive, no number")
	})

	t.Run("conserve: spawns shrink to a quarter of the headroom", func(t *testing.T) {
		h := budgetHarness(t, 1000, 850, `{"template":"researcher"}`)
		h.gw.plan = spawnThenAnswer
		res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
		require.Len(t, spawnsOf(res.Send), 1)
		assert.EqualValues(t, 37, domain.Allowance(spawnsOf(res.Send)[0].Agent), "(1000-850) × 0.25 (BudgetConfig.ConserveChildFraction's default)")
		assert.Empty(t, systemTexts(h.gw.requests()[0].Items), "conserve reaches the platform, not the model")
	})

	t.Run("wrap_up: spawns are denied and the model is steered to conclude", func(t *testing.T) {
		h := budgetHarness(t, 1000, 960, `{"template":"researcher"}`)
		h.gw.plan = spawnThenAnswer
		res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
		assert.Empty(t, spawnsOf(res.Send))
		items := h.journaled()
		assert.Contains(t, items[2].OutputText(), "conserving", "the denial is a result the model sees")
		require.NotEmpty(t, res.Audit)
		assert.Contains(t, string(res.Audit[0]), `"budget.denied"`)
		assert.Contains(t, string(res.Audit[0]), `"wrap_up"`)
		tail := strings.Join(systemTexts(h.gw.requests()[0].Items), "\n")
		assert.Contains(t, tail, loop.ConserveDirective)
		assert.NotContains(t, tail, "960", "a mode, never a meter")
		assert.NotContains(t, tail, "1000")
	})

	t.Run("a spent allowance refuses the agent's model calls whatever the pool says", func(t *testing.T) {
		// the allowance is a refuse threshold (docs/2026-10-04-design-kernel.md §7): a
		// call declaring cost_micros is refused before it runs, so the turn
		// ends at once, with no spawn, saying it has run out
		h := budgetHarness(t, 1000, 100, `{"template":"researcher"}`)
		h.agent.Caps, h.agent.Subtree = []domain.Cap{domain.AllowanceCap(50)}, domain.Meter{domain.CounterCostMicros: 50}
		h.gw.plan = spawnThenAnswer
		res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
		assert.Empty(t, h.gw.requests(), "no model call")
		assert.Empty(t, spawnsOf(res.Send))
		assert.Equal(t, domain.ExitCapRefused, res.Exit)
		require.NotEmpty(t, res.Audit)
		assert.Contains(t, string(res.Audit[0]), `"budget.denied"`)
		assert.Contains(t, string(res.Audit[0]), `"model_call"`)
	})

	t.Run("an allowance spent mid-turn refuses the calls after it", func(t *testing.T) {
		// the model call that took the agent past its allowance stands (its
		// spend happened); the spawn it asked for is a tool call declaring
		// cost_micros, refused before it runs (a result the model would
		// see), and the next model call is refused: the turn ends
		h := budgetHarness(t, 1000, 100, `{"template":"researcher"}`)
		h.agent.Caps, h.agent.Subtree = []domain.Cap{domain.AllowanceCap(50)}, domain.Meter{domain.CounterCostMicros: 40}
		h.gw.plan = []reply{{calls: []domain.Item{call("c1", "spawn", `{"template":"researcher","task":"dig"}`)}, cost: domain.Cost{Priced: true, Total: 20}}, {text: "ok"}}
		res := h.runAll(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
		assert.Len(t, h.gw.requests(), 1, "one model call")
		assert.Empty(t, spawnsOf(res.Send))
		assert.Contains(t, h.resultOf("c1"), "budget for it is spent", "the refusal is a result")
		assert.Equal(t, domain.ExitCapRefused, res.Exit)
		require.Len(t, res.Audit, 2)
		assert.Contains(t, string(res.Audit[0]), `"tool_call"`)
		assert.Contains(t, string(res.Audit[1]), `"model_call"`)
	})

	t.Run("exhausted: the turn finishes, maintenance does not run", func(t *testing.T) {
		h := newHarness(t, func(c *loop.Config) { c.Window = 4 })
		h.setBudget(1000, 1000, domain.BudgetConfig{})
		for i := 1; i <= 4; i++ {
			h.commit(turnRow(i), true)
		}
		h.gw.plan = []reply{{text: "done"}}
		res := h.run(h.request(h.turn([]domain.Message{h.msg(9, domain.KindUserMsg, `{"text":"q5"}`)})))
		assert.Equal(t, "done", res.Reply, "a customer-facing turn is never truncated")
		require.Len(t, h.gw.requests(), 1, "no compaction call: the window stands")
		assert.Contains(t, strings.Join(systemTexts(h.gw.requests()[0].Items), "\n"), loop.ConserveDirective)
	})
}

// onExhausted: refuse is a refuse threshold at the pool (BudgetConfig.Caps):
// once the session's spend reaches it, the loop's next model call is
// refused before it runs, the client hears budget_exhausted once, and the
// turn ends with exit cap_refused. Under finish the same spend leaves the
// turn its one last call (TestExhaustedTurnMakesOneModelCall).
func TestOnExhaustedRefuseRefusesTheModelCall(t *testing.T) {
	h := newHarness(t)
	h.setBudget(1000, 1000, domain.BudgetConfig{OnExhausted: domain.OnExhaustedRefuse})
	h.gw.plan = []reply{{text: "never asked"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Empty(t, h.gw.requests(), "no model call")
	assert.Equal(t, domain.ExitCapRefused, res.Exit)
	assert.Empty(t, res.Reply)
	var errs int
	for _, o := range domain.SentOutbox(res.Send) {
		if o.Kind == "error" {
			errs++
			assert.Contains(t, string(o.Payload), `"code":"budget_exhausted"`)
			assert.NotContains(t, string(o.Payload), "1000", "never a number")
		}
	}
	assert.Equal(t, 1, errs)
}
