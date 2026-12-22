//go:build integration

package plans_test

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The lifetime sweep (sweep(p_now), every 10 s on every node: docs/tasks.md
// K-20, docs/read-write.md §4.6) is two reads of the live actors, those
// past their lifetime and those idle past their limit, and each reads what
// it can. Its lifetime half reads the actors past their lifetime by
// agent_live_lifetime_idx (the partial index of the live actors by
// max_lifetime_at): the index rows it reads are the rows it returns, none
// when none is due, whatever the number of live actors. Written as one
// test with an OR (until 2026-11-16) the planner read every live actor
// through that index (a bitmap of the status, no index condition on the
// lifetime) and removed all but the due ones by a filter. Its idle half
// has no indexed expiry (nothing indexes the last turn and the idle
// limit): it reads the live actors, every one, and nothing else: no closed
// actor, and no Seq Scan of the table.
//
// The database is written through the store: 300 sessions of 5 live
// actors with nothing due, 150 sessions of one actor, closed (a kill), and
// seven actors due at the call's time, in two sessions: two past their
// lifetime, one past both, four idle past their limit. It is read in the
// first call, which closes the seven (planned for its arguments), in the
// kept plan (the eleventh call, nothing due), and in the generic plan,
// with no statistics and after ANALYZE, for the two statements that hold
// the tests: the one that takes the sessions' rows and the walk.
const (
	sweepPlanLive      = 1500
	sweepPlanClosed    = 150
	sweepPlanByLife    = 3 // two past their lifetime alone, one past both
	sweepPlanByIdleToo = 4
)

func TestTheLifetimeSweepReadsTheActorsPastTheirLifetimeByTheIndex(t *testing.T) {
	for _, way := range []string{"no statistics", "analyzed"} {
		t.Run(way, func(t *testing.T) {
			pool := sweepPlanSeed(t)
			state := plantest.NeverAnalyzed
			if way == "analyzed" {
				_, err := pool.Exec(context.Background(), `ANALYZE`)
				require.NoError(t, err)
				state = plantest.AnalyzedByTheTest
			}
			state(t, pool)
			now := coordtest.T0().Add(2 * time.Hour)
			plans := plantest.ProcedurePlans(t, pool, `SELECT sweep($1)`, now)
			state(t, pool)
			for _, st := range []struct{ name, marker string }{
				{"the session rows it takes", "WHERE s.id IN (SELECT x.session_id"},
				{"the walk", "ORDER BY x.created_at, x.id"},
			} {
				first, kept, generic := plans.Of(t, st.marker)
				for _, p := range []struct {
					which, plan string
					due         int // the rows the lifetime half returns
				}{{"the first call", first, sweepPlanByLife}, {"the kept plan", kept, 0}, {"the generic plan", generic, 0}} {
					name := way + ", " + st.name + ", " + p.which
					nodes := planNodes(p.plan)
					t.Logf("%s: the agent table read: %s", name, agentReads(nodes))

					// the lifetime half: its rows by the lifetime's index
					var idx []planNode
					for _, n := range nodes {
						if strings.Contains(n.line, "agent_live_lifetime_idx") && regexp.MustCompile(`Index Cond: \(max_lifetime_at <= `).MatchString(n.body) {
							idx = append(idx, n)
						}
					}
					if assert.NotEmpty(t, idx, "%s: a read of agent_live_lifetime_idx whose index condition is the lifetime", name) {
						for _, n := range idx {
							if p.due > 0 {
								assert.Equal(t, p.due, n.rows(), "%s: the lifetime's index returns the actors past their lifetime and no other: %s", name, n.line)
							} else {
								// the three the first call closed are in the index until a vacuum
								assert.LessOrEqual(t, n.rows(), sweepPlanByLife, "%s: with none due, the index returns no more than the entries of those just closed: %s", name, n.line)
							}
						}
					}
					assert.NotRegexp(t, `Filter: .*max_lifetime_at <= .* OR `, p.plan, "%s: the lifetime's test is not one side of an OR in a filter", name)

					// the idle half: the live actors, never a closed one, never a scan of the table
					assert.NotContains(t, p.plan, "Seq Scan on agent", "%s: the table scanned", name)
					read := 0
					for _, n := range nodes {
						if n.onAgent() {
							read += n.reads()
						}
					}
					assert.LessOrEqual(t, read, sweepPlanLive+sweepPlanByLife+sweepPlanByIdleToo+p.due,
						"%s: the agent rows read are the live actors' (and the lifetime half's own), not the %d closed ones too", name, sweepPlanClosed)
				}
			}
		})
	}
}

// sweepPlanSeed is the database of the doc above.
func sweepPlanSeed(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	at := coordtest.T0()
	session := func(id string) domain.Session {
		return domain.Session{ID: id, Status: domain.SessionRunning, CreatedAt: at, Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}
	}
	agent := func(sid string, i int, life time.Time, idle time.Duration) domain.Agent {
		return domain.Agent{ID: fmt.Sprintf("%s-a%d", sid, i), SessionID: sid, DefinitionURN: "seed:one:1", Status: domain.AgentInitializing,
			State: []byte(`{}`), MaxLifetimeAt: life, CreatedAt: at.Add(time.Duration(i) * time.Millisecond), Idle: domain.Duration(idle)}
	}
	far := at.Add(30 * 24 * time.Hour)
	for i := range sweepPlanLive / 5 {
		sid := fmt.Sprintf("live-%03d", i)
		var ags []domain.Agent
		for j := range 5 {
			ags = append(ags, agent(sid, j, far, 0))
		}
		ses := session(sid)
		ses.EntryAgent = ags[0].ID
		require.NoError(t, s.CreateSession(ctx, ses, ags, nil, nil))
	}
	for i := range sweepPlanClosed {
		sid := fmt.Sprintf("gone-%03d", i)
		a := agent(sid, 0, far, 0)
		ses := session(sid)
		ses.EntryAgent = a.ID
		require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{a}, nil, nil))
		n, err := s.KillSubtree(ctx, a.ID, at)
		require.NoError(t, err)
		require.Equal(t, 1, n)
	}
	soon := at.Add(time.Hour)
	ses := session("due-life")
	ags := []domain.Agent{agent("due-life", 0, soon, 0), agent("due-life", 1, soon, 0), agent("due-life", 2, soon, time.Minute)}
	ses.EntryAgent = ags[0].ID
	require.NoError(t, s.CreateSession(ctx, ses, ags, nil, nil))
	ses = session("due-idle")
	ags = nil
	for j := range sweepPlanByIdleToo {
		ags = append(ags, agent("due-idle", j, far, time.Minute))
	}
	ses.EntryAgent = ags[0].ID
	require.NoError(t, s.CreateSession(ctx, ses, ags, nil, nil))
	return pool
}

// planNode is one node of a plan: its line (cost and rows) and the lines
// under it up to the next node.
type planNode struct{ line, body string }

func planNodes(plan string) []planNode {
	var out []planNode
	for _, l := range strings.Split(plan, "\n") {
		if plantest.PlanLineRe.MatchString(l) {
			out = append(out, planNode{line: strings.TrimSpace(l)})
		} else if len(out) > 0 {
			out[len(out)-1].body += strings.TrimSpace(l) + "\n"
		}
	}
	return out
}

var (
	nodeRemovedRe = regexp.MustCompile(`Rows Removed by (?:Filter|Index Recheck): ([0-9]+)`)
	onAgentRe     = regexp.MustCompile(`^(?:->\s+)?(Seq Scan|Index Scan|Index Only Scan|Bitmap Heap Scan)\b.* on agent \w+ `)
)

// rows is the rows the node returned over all its loops.
func (n planNode) rows() int {
	m := plantest.PlanRowsRe.FindStringSubmatch(n.line)
	if m == nil {
		return 0
	}
	r, _ := strconv.Atoi(m[1])
	l, _ := strconv.Atoi(m[2])
	return r * l
}

func (n planNode) loops() int {
	m := plantest.PlanRowsRe.FindStringSubmatch(n.line)
	if m == nil {
		return 0
	}
	l, _ := strconv.Atoi(m[2])
	return l
}

func (n planNode) onAgent() bool { return onAgentRe.MatchString(n.line) }

// reads is the rows the node read: those it returned and those its filter
// or recheck removed, over all its loops.
func (n planNode) reads() int {
	removed := 0
	for _, m := range nodeRemovedRe.FindAllStringSubmatch(n.body, -1) {
		v, _ := strconv.Atoi(m[1])
		removed += v
	}
	return n.rows() + removed*n.loops()
}

func agentReads(nodes []planNode) string {
	var parts []string
	for _, n := range nodes {
		if n.onAgent() {
			parts = append(parts, fmt.Sprintf("%s: %d read, %d returned", strings.SplitN(n.line, "  (", 2)[0], n.reads(), n.rows()))
		}
		if strings.Contains(n.line, "agent_live_lifetime_idx") {
			parts = append(parts, fmt.Sprintf("%s: %d returned", strings.SplitN(n.line, "  (", 2)[0], n.rows()))
		}
	}
	return strings.Join(parts, "; ")
}
