//go:build integration

package plans_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// outsideSeed is a session, "big", with n turns of replies to the outside
// (n outbox rows carried by the stream binding), n posts from the outside
// (user_msg) and n/5 participant facts: a session whose exchange with the
// outside is a few thousand rows.
func outsideSeed(t *testing.T, s *postgres.CoordinationStore, n int) {
	t.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	plantest.ChattySession(t, s, "big", n, 0)
	for i := range n {
		_, _, err := s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("big-post-%d", i), SessionID: "big", ToAgent: "big-root",
			Kind: domain.KindUserMsg, Payload: []byte(`{"text":"hi"}`), DeliverAt: at, CreatedAt: at}, at)
		require.NoError(t, err)
		if i%500 == 499 { // the inbox holds 1,000 at most: the root takes what is due
			c, ok, err := s.ClaimAgent(ctx, "big-root", "n", time.Hour, at)
			require.NoError(t, err)
			require.True(t, ok)
			st := domain.Step{Recorded: []byte(`[]`), Done: true}
			for _, m := range c.Due {
				st.Consumed = append(st.Consumed, m.Seq)
			}
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: "big-root", Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
			require.NoError(t, s.ReleaseLease(ctx, "big-root", c.Agent.Epoch))
		}
	}
	for i := range n / 10 {
		p, err := s.JoinParticipant(ctx, "big", domain.Participant{Role: "staff", Subject: fmt.Sprintf("s-%d", i), Audience: domain.AudienceEmployee, JoinedAt: at}, 0)
		require.NoError(t, err)
		_, err = s.LeaveParticipant(ctx, "big", p.ID, at)
		require.NoError(t, err)
	}
}

// tableRowsRead is the rows the plan's scans of table read: the rows each node
// returned and the rows its filter removed, times its loops.
func tableRowsRead(plan, table string) int {
	lines := strings.Split(plan, "\n")
	total := 0
	for i, l := range lines {
		if !strings.Contains(l, " on "+table+" ") || !strings.Contains(l, "Scan") {
			continue
		}
		m := planRowsRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		var rows, loops, removed int
		fmt.Sscan(m[1], &rows)
		fmt.Sscan(m[2], &loops)
		for _, n := range lines[i+1 : min(i+8, len(lines))] {
			if strings.Contains(n, "->") {
				break
			}
			if r := plantest.RemovedByFilter.FindStringSubmatch(strings.TrimSpace(n)); r != nil {
				fmt.Sscan(r[1], &removed)
			}
		}
		total += rows*loops + removed*loops
	}
	return total
}

// TestOutsideSincePageReadsAPageOfRows holds outside_since to a page: the
// rows each of its three branches (the outbox, the posts, the facts) read
// for a page of limit rows is bounded by the limit, whatever the session's
// history and wherever the page starts, in the plan the first call, the
// kept plan and the generic plan make, with no statistics and analyzed. It
// read every row past p_after of each branch before it cut its page
// (LIMIT applied to the union): 1,500 of each from position 0 here.
func TestOutsideSincePageReadsAPageOfRows(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	const n, limit = 1500, 10
	outsideSeed(t, s, n)
	var mid int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT pos FROM outbox_event o WHERE o.agent_id = 'big-root' ORDER BY pos OFFSET $1 LIMIT 1`, n/2).Scan(&mid))
	calls := []struct {
		name  string
		after int64
	}{{"from 0", 0}, {"from the middle", mid}}
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		for _, c := range calls {
			first, kept, generic := plantest.ProcedurePlans(t, pool, `SELECT * FROM outside_since('big', $1, $2)`, c.after, limit).Of(t, "'emitted'")
			for _, p := range []struct{ which, plan string }{{"the first call", first}, {"the kept plan", kept}, {"the generic plan", generic}} {
				name := fmt.Sprintf("%s, %s, %s", way, c.name, p.which)
				t.Logf("%s:\n%s", name, p.plan)
				for _, table := range []string{"outbox_event", "message", "ledger_event"} {
					got := tableRowsRead(p.plan, table)
					t.Logf("%s: %s read %d rows", name, table, got)
					assert.LessOrEqual(t, got, 3*limit, "%s: a page of %d reads about %d rows of %s, not the session's", name, limit, limit, table)
				}
			}
		}
	})
}
