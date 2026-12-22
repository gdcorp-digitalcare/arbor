//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// A fork's and an import's out_pos (docs/read-write.md 4.6): each new
// actor's last row with an audience is read from ONE row of
// outbox_pos_idx, the actor's last row of any kind (its position when the
// row has an audience, else its prev_pos, which every row carries as the
// actor's last row with an audience before it; 0 for an actor with no
// row), never a walk backward under a filter on the audience, which for an
// actor with no row, or whose last rows have none, went on into lower
// actor ids, other sessions' rows, until any row with an audience.
//
// The origin is three actors: one with no outbox row, one whose last rows
// (three) have no audience after one that has, one whose last row has an
// audience after one that has none; 100 other sessions' actors, at ids
// below the fork's and the import's, each wrote ten rows with no audience.
// The ids put the copy of the actor with no row lowest, so a walk from it
// reads every one of those 1,000 rows.

const outPosActors = 3

func TestAForksAndAnImportsOutPosReadsOneRowPerActor(t *testing.T) {
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	requirePrevInvariantAfter(t, pool)
	at := coordtest.T0()

	open := func(sid, entry string, ids ...string) {
		var agents []domain.Agent
		var boots []domain.Message
		for _, id := range ids {
			agents = append(agents, domain.Agent{ID: id, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing,
				State: []byte(`{}`), MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at})
			if id == entry { // exposed: its stream is the session's exchange with the outside
				agents[len(agents)-1].Modules = map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
			}
			boots = append(boots, domain.Message{ID: id + "-boot", SessionID: sid, ToAgent: id, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at})
		}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: entry, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, agents, boots, nil))
	}
	step := 0
	commit := func(agent string, _ int, sends ...domain.Send) {
		c, ok, err := s.ClaimAgent(ctx, agent, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok, "claim %s", agent)
		st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
		for _, m := range c.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		if c.Agent.Status == domain.AgentInitializing {
			st.Status = domain.AgentRunning
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
		require.NoError(t, s.ReleaseLease(ctx, agent, c.Agent.Epoch))
		step++
	}
	line := func(for_ domain.EntryFor) domain.Send {
		return domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(fmt.Sprintf(`{"n":%d}`, step)), For: for_}
	}
	for i := range 100 {
		id := fmt.Sprintf("m-%03d-root", i)
		open(id, id, id)
		var sends []domain.Send
		for range 10 {
			sends = append(sends, line(domain.ForNone))
		}
		commit(id, 1, sends...)
	}
	// two origins of the same three actors (ids below the others'), whose
	// entry actor differs: an archive carries an audience only for the
	// entry's rows (the session's exchange with the outside), so an import
	// of the first has the audience one's rows, of the second the trailing
	// one's
	type origin struct{ id, noRow, trail, aud string }
	makeOrigin := func(id, entry string) origin {
		o := origin{id: id, noRow: id + "-0-norow", trail: id + "-1-trail", aud: id + "-2-aud"}
		open(id, map[string]string{"aud": o.aud, "trail": o.trail}[entry], o.noRow, o.trail, o.aud)
		commit(o.trail, 1, line(domain.ForAll), line(domain.ForNone))
		commit(o.trail, 2, line(domain.ForNone), line(domain.ForNone))
		commit(o.aud, 1, line(domain.ForNone), line(domain.ForAll))
		commit(o.aud, 2, line(domain.ForNone), line(domain.ForAll))
		return o
	}
	byAud, byTrail := makeOrigin("a-orig-aud", "aud"), makeOrigin("a-orig-trail", "trail")
	_, err = pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)

	archive := func(o origin) domain.Archive {
		snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{o.id}, Ledger: true, Outside: true, Bindings: true})
		require.NoError(t, err)
		arc := domain.Archive{Session: snap.Session, Head: snap.Head, Actors: snap.Agents, Bindings: snap.Bindings, Entries: snap.Entries, Outside: snap.Outside}
		for _, ag := range snap.Agents {
			own, err := s.ActorLedger(ctx, o.id, ag.ID, 0, 0, false)
			require.NoError(t, err)
			arc.Index = append(arc.Index, domain.IndexRowsOf(ag.ID, own)...)
		}
		return arc
	}
	// the copies' ids: the copy of the actor with no row sorts lowest
	copies := func(o origin, prefix string, k int) (id string, agents map[string]string) {
		return fmt.Sprintf("%s-session-%02d", prefix, k), map[string]string{
			o.noRow: fmt.Sprintf("%s-0-norow-%02d", prefix, k), o.trail: fmt.Sprintf("%s-1-trail-%02d", prefix, k), o.aud: fmt.Sprintf("%s-2-aud-%02d", prefix, k)}
	}
	forkCall := func(k int) (string, []any) {
		var end int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT max(pos) FROM write_end WHERE session_id = $1`, byAud.id).Scan(&end))
		id, agents := copies(byAud, "z", k)
		return postgres.ForkCall(domain.ForkCmd{From: byAud.id, At: end, NewID: id, AgentIDs: agents, BindingIDs: map[string]string{}, By: "op"}, at)
	}
	arcAud, arcTrail := archive(byAud), archive(byTrail)
	importCall := func(o origin, arc domain.Archive, prefix string) func(int) (string, []any) {
		return func(k int) (string, []any) {
			id, agents := copies(o, prefix, k)
			q, args, err := postgres.ImportCall(ctx, pool, domain.ImportCmd{Archive: arc, NewID: id, AgentIDs: agents, BindingIDs: map[string]string{}, By: "op"}, at)
			require.NoError(t, err)
			return q, args
		}
	}

	for _, c := range []struct {
		name string
		call func(int) (string, []any)
	}{{"fork_session", forkCall}, {"import_session", importCall(byAud, arcAud, "y")}} {
		// the first call, the connection's kept plan (the eleventh), and a
		// first call on another connection forced to the generic plan
		first := plantest.ExplainedCallsEach(t, pool, "auto", plantest.KeptCalls, c.call)
		generic := plantest.ExplainedCallsEach(t, pool, "force_generic_plan", 1, func(int) (string, []any) { return c.call(plantest.KeptCalls) })
		for _, p := range []struct {
			which string
			plans []string
		}{{"first call", first[0]}, {"kept plan", first[plantest.KeptCalls-1]}, {"generic plan", generic[0]}} {
			plan := outPosStatement(t, p.plans, "UPDATE agent x SET out_pos")
			read, removed := outboxReads(plan)
			t.Logf("%s, %s: outbox rows read %d, removed by a filter %d\n%s", c.name, p.which, read, removed, plan)
			assert.Zero(t, removed, "%s, %s: no row of the outbox read and dropped by a filter", c.name, p.which)
			assert.LessOrEqual(t, read, outPosActors, "%s, %s: one outbox row per new actor", c.name, p.which)
			assert.NotContains(t, plan, "Seq Scan on outbox_event", "%s, %s", c.name, p.which)
		}
	}
	// the other archive's import (its trailing actor has the audience row)
	importTrail := importCall(byTrail, arcTrail, "x")
	for k := range 3 {
		q, args := importTrail(k)
		_, err := pool.Exec(ctx, q, args...)
		require.NoError(t, err)
	}

	// out_pos exact for each shape in every copy: the position of the
	// actor's last row with an audience, 0 for none; and the shapes seen
	shapes := map[string]map[string]int{"fork": {}, "import": {}}
	check := func(kind, id string) {
		var rows, aud int
		var last, lastAud, out int64
		var lastHasAudience bool
		require.NoError(t, pool.QueryRow(ctx, `SELECT out_pos FROM agent WHERE id = $1`, id).Scan(&out))
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE for_whom <> '@none'), coalesce(max(pos), 0),
			coalesce(max(pos) FILTER (WHERE for_whom <> '@none'), 0) FROM outbox_event WHERE agent_id = $1`, id).Scan(&rows, &aud, &last, &lastAud))
		lastHasAudience = rows > 0 && last == lastAud
		shape := "only rows with no audience"
		switch {
		case rows == 0:
			shape = "no row"
		case lastHasAudience:
			shape = "last row has an audience"
		case aud > 0:
			shape = "last rows have none, after one that has"
		}
		shapes[kind][shape]++
		assert.Equal(t, lastAud, out, "%s %s (%s): out_pos is the last row with an audience", kind, id, shape)
	}
	for k := 0; k <= plantest.KeptCalls; k++ {
		_, agents := copies(byAud, "z", k)
		for _, id := range agents {
			check("fork", id)
		}
		_, agents = copies(byAud, "y", k)
		for _, id := range agents {
			check("import", id)
		}
	}
	for k := range 3 {
		_, agents := copies(byTrail, "x", k)
		for _, id := range agents {
			check("import", id)
		}
	}
	t.Logf("shapes of the copies' actors: %v", shapes)
	for _, kind := range []string{"fork", "import"} {
		assert.Positive(t, shapes[kind]["no row"], "%s: an actor with no row", kind)
		assert.Positive(t, shapes[kind]["last row has an audience"], "%s: an actor whose last row has an audience", kind)
	}
	assert.Positive(t, shapes["fork"]["last rows have none, after one that has"], "fork: an actor whose last rows have no audience")
	assert.Positive(t, shapes["import"]["last rows have none, after one that has"], "import: an actor whose last rows have no audience")
	wrongRows, wrongActors, rows, err := prevInvariant(ctx, pool)
	require.NoError(t, err)
	t.Logf("the invariant over %d rows: %d rows wrong, %d actors wrong", rows, wrongRows, wrongActors)
	assert.Zero(t, wrongRows+wrongActors)
}

// outPosStatement is the plan among plans of the one statement holding marker.
func outPosStatement(t *testing.T, plans []string, marker string) string {
	t.Helper()
	var found []string
	for _, p := range plans {
		if plantest.QueryText(p) != "?" && regexp.MustCompile(regexp.QuoteMeta(marker)).MatchString(plantest.QueryText(p)) {
			found = append(found, p)
		}
	}
	require.Len(t, found, 1, "one statement holding %q among %d plans", marker, len(plans))
	return found[0]
}

var outPosRemovedRe = regexp.MustCompile(`Rows Removed by Filter: ([0-9]+)`)

// outboxReads is how many rows the plan's nodes on outbox_event returned
// and how many a filter removed, each times its loops.
func outboxReads(plan string) (read, removed int) {
	for _, n := range plantest.OutboxNodes(plan) {
		loops := 1
		if m := plantest.PlanRowsRe.FindStringSubmatch(n); m != nil {
			r, _ := strconv.Atoi(m[1])
			loops, _ = strconv.Atoi(m[2])
			read += r * loops
		}
		if m := outPosRemovedRe.FindStringSubmatch(n); m != nil {
			r, _ := strconv.Atoi(m[1])
			removed += r * loops
		}
	}
	return
}
