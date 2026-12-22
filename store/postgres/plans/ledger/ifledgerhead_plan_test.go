//go:build integration

package ledger_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// insert_message's precondition (Message.IfLedgerHead, docs/held-calls.md
// H5) reads the target's ledger_head: one probe of agent's primary key, under
// the session lock the procedure already holds. With 200 other conversations
// in the database, analyzed, the statement that reads it seeks agent_pkey in
// the first call's plan, the kept plan and the forced generic one, and scans
// no agent.
func TestInsertMessagesHeadCheckSeeksTheAgentKey(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	coordtest.SeedConversations(t, s, "before", 100, 3)
	coordtest.SeedConversations(t, s, "mine", 1, 3)
	coordtest.SeedConversations(t, s, "after", 100, 3)
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	analyzedByTheTest(t, pool)
	sid, aid := "mine-s0", "mine-s0-root"
	a, err := s.GetAgent(ctx, aid)
	require.NoError(t, err)

	n := 0
	each := func(int) (string, []any) {
		n++
		doc := fmt.Sprintf(`{"message_id":"plan-%d","session_id":%q,"to_agent":%q,"from_agent":"","kind":"user_msg","payload":{},"if_ledger_head":%d}`, n, sid, aid, a.LedgerHead)
		return `SELECT seq, stored FROM insert_message($1::jsonb, $2)`, []any{doc, coordtest.T0()}
	}
	auto := plantest.ExplainedCallsEach(t, pool, "auto", plantest.KeptCalls, each)
	generic := plantest.ExplainedCallsEach(t, pool, "force_generic_plan", 1, each)
	for which, plans := range map[string][]string{"first call": auto[0], "kept plan": auto[len(auto)-1], "generic plan": generic[0]} {
		var found []string
		for _, p := range plans {
			if strings.Contains(p, "SELECT x.ledger_head FROM agent x") { // the check's own statement, not the call that holds the document
				found = append(found, p)
			}
		}
		require.NotEmpty(t, found, "%s: the head check's statement is among the plans", which)
		for _, p := range found {
			t.Logf("%s:\n%s", which, p)
			assert.Contains(t, p, "agent_pkey", "%s: seeks the agent's key", which)
			assert.NotContains(t, p, "Seq Scan on agent", "%s: scans no agent", which)
		}
	}
}
