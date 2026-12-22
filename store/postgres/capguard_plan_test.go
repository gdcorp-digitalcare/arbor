//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/plantest"
)

// commit_step's guard over the caps (K-60 item 7) reads the ancestors' caps
// by their keys: the EXISTS over agent is a probe of agent_pkey by id (an
// index scan, or a bitmap of it with no statistics),
// never a scan of the session's or the table's agents, with no statistics
// (a fresh connection, then the plan the connection keeps after more than
// five calls) and analyzed, on a database of 200 chats beside the one
// committed.
func TestTheCapGuardProbesTheAncestorsByTheirKeys(t *testing.T) {
	ctx := context.Background()
	base := newPlanPool(t)
	h := newHeld(t, base)
	for i := 0; i < 200; i++ {
		require.NoError(t, plantest.OpenChat(ctx, h.s, plantest.NewChat(fmt.Sprintf("bg%03d", i), false)))
	}
	c := plantest.NewChat("guard", false)
	require.NoError(t, plantest.OpenChat(ctx, h.s, c))
	commit := func(h *held) {
		at := plantest.SeedTime()
		cl, ok, err := h.s.ClaimAgent(ctx, c.Children[0], "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, h.s.CommitStep(ctx, domain.StepCommit{AgentID: c.Children[0], Epoch: cl.Agent.Epoch, Step: 1, Node: "n",
			Out: domain.Step{Recorded: []byte(`[]`), State: []byte(`{}`), Meter: domain.Meter{domain.CounterCostMicros: 1}, Done: true}}, at))
	}
	check := func(state string, h *held) {
		plans, err := h.explain(t, func() error { commit(h); return nil })
		require.NoError(t, err)
		var guard []string
		for _, p := range plans {
			if p.fn == "commit_step" && strings.Contains(p.plan, "'[]'::jsonb") && strings.Contains(p.plan, "on agent x") && strings.Contains(p.plan, "caps") {
				guard = append(guard, p.plan)
			}
		}
		require.NotEmpty(t, guard, "%s: the guard's EXISTS explained", state)
		for _, p := range guard {
			t.Logf("%s:\n%s", state, p)
			// an index scan of agent_pkey, or a bitmap of it: a probe by key either way
			assert.Regexp(t, `Index Scan using agent_pkey on agent x|Bitmap Index Scan on agent_pkey`, p, "%s: the ancestors read by their keys", state)
			assert.Contains(t, p, "Index Cond: (id = ANY", "%s: by the ancestors' ids", state)
			assert.NotContains(t, p, "Seq Scan on agent", state)
		}
	}
	check("no statistics, first call", h)
	for i := 0; i < 6; i++ {
		commit(h)
	}
	check("no statistics, the plan kept", h)
	_, err := base.Exec(ctx, `ANALYZE agent`)
	require.NoError(t, err)
	check("analyzed, the plan kept", h)
	check("analyzed, a fresh connection", newHeld(t, base))
}
