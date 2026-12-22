//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
)

// The binder's two texts, side by side (docs/tasks.md K-61): deliverOld is
// _deliver as it was before K-61 (its entries read through every actor of
// the session, once per binding), kept here under another name and made by
// this test alone; the real _deliver reads its entries once (MATERIALIZED). For sessions generated from named seeds, both run on the
// same rows (the session's deliveries cleared, or half of them kept), each
// in a transaction rolled back, and must deliver the same messages (ids,
// targets, via, bodies, in seq order), move the same binding positions
// and notify the same targets in the same order.
const deliverOld = `
CREATE OR REPLACE FUNCTION _deliver_old(p_session text, p_after bigint, p_node text, p_only text DEFAULT NULL)
RETURNS void LANGUAGE plpgsql
SET enable_seqscan = off
AS $$
DECLARE
    v_done jsonb;
    v_b    jsonb;
BEGIN
    WITH e AS (
        SELECT o.pos, o.agent_id AS source, 'outbox'::text AS entry, o.kind AS type, o.payload AS body,
               o.trace_context AS trace, o.created_at AS at, o.speaker
          FROM outbox_read o JOIN agent a ON a.id = o.agent_id
         WHERE a.session_id = p_session AND o.pos > p_after
        UNION ALL
        SELECT v.pos, nullif(v.agent_id, ''), 'event', v.kind, v.payload, '', v.created_at, NULL::jsonb
          FROM ledger_event v
         WHERE v.session_id = p_session AND v.pos > p_after
    ), q AS (
        SELECT b.id AS binding, b.made, b.target_actor, e.*, src.definition_urn AS source_urn,
               _binding_depth(b, src) AS depth
          FROM e
          JOIN binding b ON b.session_id = p_session AND b.target_actor <> '' AND (p_only IS NULL OR b.id = p_only)
                        AND e.pos > b.start_pos AND _binding_types(b, e.entry, e.type, e.body) AND _binding_roles(b, e.body)
          JOIN agent t ON t.id = b.target_actor AND t.status <> 'closed'
          LEFT JOIN agent src ON src.id = e.source
    ), ins AS (
        INSERT INTO message (seq, message_id, session_id, to_agent, from_agent, kind, payload, deliver_at,
                             trace_context, created_at, via, speaker)
        SELECT nextval('ledger_pos'), 'bind:' || r.binding || ':' || r.pos, p_session, r.target_actor, r.source, r.type,
               coalesce(r.body, 'null'::jsonb), r.at, coalesce(r.trace, ''), r.at,
               jsonb_strip_nulls(jsonb_build_object('binding', r.binding, 'made', r.made, 'entry', r.entry, 'pos', r.pos,
                                                    'depth', nullif(r.depth, 0), 'source_urn', nullif(r.source_urn, ''))),
               r.speaker
          FROM (SELECT q.* FROM q
                 WHERE q.depth IS NOT NULL
                   AND NOT EXISTS (SELECT 1 FROM message x WHERE x.message_id = 'bind:' || q.binding || ':' || q.pos AND x.via IS NOT NULL)
                 ORDER BY q.pos, q.binding) r
        ON CONFLICT (message_id) WHERE via IS NOT NULL DO NOTHING
        RETURNING seq, to_agent, via ->> 'binding' AS binding, (via ->> 'pos')::bigint AS pos
    )
    SELECT jsonb_build_object(
               'bindings', coalesce((SELECT jsonb_agg(jsonb_build_object('id', i.binding, 'pos', i.pos) ORDER BY i.binding)
                                       FROM (SELECT ins.binding, max(ins.pos) AS pos FROM ins GROUP BY ins.binding) i), '[]'::jsonb),
               'targets', coalesce((SELECT jsonb_agg(jsonb_build_object('id', t.to_agent, 'seq', t.seq) ORDER BY t.to_agent)
                                      FROM (SELECT ins.to_agent, min(ins.seq) AS seq FROM ins GROUP BY ins.to_agent) t), '[]'::jsonb))
      INTO v_done;
    FOR v_b IN SELECT value FROM jsonb_array_elements(v_done -> 'bindings') LOOP
        UPDATE binding x SET position = greatest(x.position, (v_b ->> 'pos')::bigint) WHERE x.id = v_b ->> 'id';
    END LOOP;
    FOR v_b IN SELECT value FROM jsonb_array_elements(v_done -> 'targets') LOOP
        PERFORM _notify_work(v_b ->> 'id', p_session, p_node, (v_b ->> 'seq')::bigint);
    END LOOP;
END;
$$;
`

type binderOutcome struct {
	Messages  []string
	Positions []string
	Notices   []string
}

// binderRun runs fn (_deliver or _deliver_old, by name) over the session in
// a transaction it rolls back, with _notify_work replaced in pg_temp by a
// function that writes the notice to a temporary table.
func binderRun(ctx context.Context, t *testing.T, pool *pgxpool.Pool, fn, session string, after int64, only *string) binderOutcome {
	t.Helper()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx) //nolint:errcheck
	var path string
	require.NoError(t, tx.QueryRow(ctx, `SELECT current_setting('search_path')`).Scan(&path))
	for _, q := range []string{
		`CREATE TEMP TABLE binder_notices (n serial, agent text, seq bigint)`,
		`CREATE FUNCTION pg_temp._notify_work(p_agent text, p_session text, p_hint text, p_seq bigint) RETURNS void LANGUAGE sql AS $f$ INSERT INTO pg_temp.binder_notices (agent, seq) VALUES (p_agent, p_seq) $f$`,
		`SET LOCAL search_path = pg_temp, ` + path,
	} {
		_, err := tx.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	_, err = tx.Exec(ctx, `SELECT `+fn+`($1, $2, NULL, $3)`, session, after, only)
	require.NoError(t, err)
	var out binderOutcome
	rows, err := tx.Query(ctx, `SELECT message_id, to_agent, coalesce(from_agent, ''), kind, payload::text, via::text, seq, speaker::text
		FROM message WHERE session_id = $1 AND via IS NOT NULL ORDER BY seq`, session)
	require.NoError(t, err)
	rank := map[int64]int{}
	for rows.Next() {
		var id, to, from, kind, payload, via string
		var speaker *string
		var seq int64
		require.NoError(t, rows.Scan(&id, &to, &from, &kind, &payload, &via, &seq, &speaker))
		s := "-"
		if speaker != nil {
			s = *speaker
		}
		rank[seq] = len(out.Messages)
		out.Messages = append(out.Messages, fmt.Sprintf("%s>%s<%s %s %s %s %s", id, to, from, kind, payload, via, s))
	}
	require.NoError(t, rows.Err())
	rows.Close()
	rows, err = tx.Query(ctx, `SELECT id, position FROM binding WHERE session_id = $1 ORDER BY id`, session)
	require.NoError(t, err)
	for rows.Next() {
		var id string
		var pos int64
		require.NoError(t, rows.Scan(&id, &pos))
		out.Positions = append(out.Positions, fmt.Sprintf("%s=%d", id, pos))
	}
	require.NoError(t, rows.Err())
	rows.Close()
	rows, err = tx.Query(ctx, `SELECT agent, seq FROM pg_temp.binder_notices ORDER BY n`)
	require.NoError(t, err)
	for rows.Next() {
		var a string
		var seq int64
		require.NoError(t, rows.Scan(&a, &seq))
		// a notice names the first message it is for: its rank among them
		out.Notices = append(out.Notices, fmt.Sprintf("%s#%d", a, rank[seq]))
	}
	require.NoError(t, rows.Err())
	rows.Close()
	return out
}

// binderSession builds a session of the seed's shape through the store, and
// a second session beside it whose entries fall in the same position range.
func binderSession(ctx context.Context, t *testing.T, s *postgres.CoordinationStore, seed int64) string {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	at := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	raw := func(v string) json.RawMessage { return json.RawMessage(v) }
	defs := []string{"a", "b", "c"}
	session := fmt.Sprintf("k61s%d", seed)
	other := session + "x"
	mk := func(ses, id, parent, def string) domain.Agent {
		return domain.Agent{ID: id, SessionID: ses, ParentID: parent, DefinitionURN: "seed:" + def + ":1", Status: domain.AgentInitializing,
			State: raw(`{}`), Granted: []domain.Address{domain.AddressSession}, MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	}
	open := func(ses string, roots int) []string {
		var agents []domain.Agent
		var ids []string
		for r := 0; r < roots; r++ {
			id := fmt.Sprintf("%s-r%d", ses, r)
			ids = append(ids, id)
			agents = append(agents, mk(ses, id, "", defs[r%len(defs)]))
		}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: ses, EntryAgent: ids[0], Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, agents, nil, nil))
		return ids
	}
	roots := open(session, 3+rng.Intn(3))
	oroots := open(other, 2)
	live := map[string][]string{session: append([]string{}, roots...), other: append([]string{}, oroots...)}
	n := 0
	turn := func(ses, id string, sends []domain.Send, sub []domain.Binding) {
		n++
		_, _, err := s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("m%d-%d", seed, n), SessionID: ses, ToAgent: id, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: at, CreatedAt: at}, at)
		require.NoError(t, err)
		cl, ok, err := s.ClaimAgent(ctx, id, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok, "claim %s", id)
		st := domain.Step{Recorded: raw(`[]`), Send: sends, Subscribe: sub, Done: true, Status: domain.AgentRunning}
		for _, m := range cl.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: cl.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
		require.NoError(t, s.ReleaseLease(ctx, id, cl.Agent.Epoch))
	}
	types := []string{"line", "note", "heard", "reply"}
	line := func() domain.Send {
		return domain.Send{To: domain.ToOutside, Type: types[rng.Intn(len(types))], Body: raw(fmt.Sprintf(`{"n":%d,"type":"t%d"}`, rng.Intn(1000), rng.Intn(2)))}
	}
	nb := 0
	// a behavior subscribes itself, to an actor of its own subtree (itself
	// and the children it spawned) or to any other kind of source
	binding := func(ses, self string) domain.Binding {
		nb++
		pool := live[ses]
		var mine []string
		for _, id := range pool {
			if id != self && strings.HasPrefix(id, self) {
				mine = append(mine, id)
			}
		}
		b := domain.Binding{ID: fmt.Sprintf("%s-b%d", ses, nb), Session: ses, Made: domain.MadeByBehavior, StartNow: rng.Intn(3) == 0,
			Target: domain.BindingTarget{Actor: self}}
		kind := rng.Intn(4)
		if kind == 0 && len(mine) == 0 {
			kind = 3
		}
		switch kind {
		case 0:
			b.Source = domain.BindingSource{Kind: domain.BindActor, Actor: mine[rng.Intn(len(mine))], Descendants: rng.Intn(2) == 0}
		case 1:
			b.Source = domain.BindingSource{Kind: domain.BindDefinition, Definition: defs[rng.Intn(len(defs))], Descendants: rng.Intn(2) == 0}
		case 2:
			b.Source = domain.BindingSource{Kind: domain.BindForest, Actor: pool[0], Descendants: rng.Intn(2) == 0}
		default:
			b.Source = domain.BindingSource{Kind: domain.BindSession}
			if rng.Intn(2) == 0 {
				b.Source.Roles = []string{"guest"}
			}
		}
		if rng.Intn(2) == 0 {
			b.Types = []string{types[rng.Intn(len(types))]}
		}
		return b
	}
	// children first, then rounds of lines, subscriptions, facts and closes
	for _, r := range roots {
		var sends []domain.Send
		for k := 0; k < 1+rng.Intn(3); k++ {
			c := fmt.Sprintf("%s-c%d", r, k)
			var sb []domain.Binding
			if rng.Intn(2) == 0 { // the child hears its parent (and its subtree)
				sb = append(sb, domain.Binding{ID: "sp-" + c, Session: session, Made: domain.MadeBySpawn, Source: domain.BindingSource{Kind: domain.BindActor, Actor: r, Descendants: rng.Intn(2) == 0},
					Target: domain.BindingTarget{Actor: c}})
			}
			sp := domain.SpawnSend(mk(session, c, r, "kid"), domain.Message{ID: "boot-" + c, SessionID: session, ToAgent: c, FromAgent: r, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: at, CreatedAt: at}, sb...)
			sp.Grant = []domain.Address{domain.AddressSession}
			sends = append(sends, sp)
			live[session] = append(live[session], c)
		}
		turn(session, r, sends, nil)
	}
	closed := map[string]bool{}
	for round := 0; round < 40; round++ {
		ses := session
		if rng.Intn(3) == 0 {
			ses = other
		}
		var cand []string
		for _, id := range live[ses] {
			if !closed[id] {
				cand = append(cand, id)
			}
		}
		id := cand[rng.Intn(len(cand))]
		var sends []domain.Send
		for k := rng.Intn(3); k > 0; k-- {
			sends = append(sends, line())
		}
		var sub []domain.Binding
		if rng.Intn(3) == 0 {
			sub = append(sub, binding(ses, id))
		}
		turn(ses, id, sends, sub)
		switch rng.Intn(8) {
		case 0:
			role := []string{"guest", "host"}[rng.Intn(2)]
			require.NoError(t, s.AppendEvents(ctx, ses, []domain.LedgerEvent{{Kind: "participant_joined", Payload: raw(`{"role":"` + role + `"}`)}}, at))
		case 1:
			if ses == session && len(live[ses]) > len(roots) {
				victim := live[ses][len(live[ses])-1]
				if !closed[victim] {
					_, err := s.TerminateSubtree(ctx, victim, at)
					require.NoError(t, err)
					closed[victim] = true
				}
			}
		}
	}
	return session
}

// The seeds are named: each is one session's shape (its roots, children,
// bindings by actor, definition, forest and session source with and without
// descendants, types and roles, started now or at the beginning, closed
// targets, facts, and a second session writing into the same positions).
func TestTheBinderDeliversWhatTheOldBinderDelivered(t *testing.T) {
	ctx := context.Background()
	for _, seed := range []int64{1, 2, 3, 7, 11, 42, 101, 2026} {
		seed := seed
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			pool := newPool(t)
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, deliverOld)
			require.NoError(t, err)
			ses := binderSession(ctx, t, s, seed)
			var hi int64
			require.NoError(t, pool.QueryRow(ctx, `SELECT greatest((SELECT coalesce(max(pos), 0) FROM outbox_event), (SELECT coalesce(max(pos), 0) FROM ledger_event))`).Scan(&hi))
			require.Greater(t, hi, int64(20))
			var bs []string
			rows, err := pool.Query(ctx, `SELECT id FROM binding WHERE session_id = $1 AND target_actor <> '' ORDER BY id`, ses)
			require.NoError(t, err)
			for rows.Next() {
				var id string
				require.NoError(t, rows.Scan(&id))
				bs = append(bs, id)
			}
			rows.Close()
			var made int
			require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM message WHERE session_id = $1 AND via IS NOT NULL`, ses).Scan(&made))
			t.Logf("seed %d: %d entries, %d actor bindings, %d deliveries made by the commits", seed, hi, len(bs), made)

			// the state to deliver from: every delivery cleared, or the lower
			// half of them kept (some of the pairs already delivered)
			for _, keep := range []string{"none", "half"} {
				_, err = pool.Exec(ctx, `UPDATE binding SET position = start_pos WHERE session_id = $1`, ses)
				require.NoError(t, err)
				if keep == "none" {
					_, err = pool.Exec(ctx, `DELETE FROM message WHERE session_id = $1 AND via IS NOT NULL`, ses)
				} else {
					_, err = pool.Exec(ctx, `DELETE FROM message WHERE session_id = $1 AND via IS NOT NULL AND (via ->> 'pos')::bigint > $2`, ses, hi/2)
				}
				require.NoError(t, err)
				// p_after: the beginning, a range whose low end holds other
				// transactions' (and the other session's) entries, the middle,
				// the end; and each binding alone from the beginning
				type call struct {
					after int64
					only  *string
				}
				calls := []call{{0, nil}, {1, nil}, {hi / 4, nil}, {hi / 2, nil}, {hi - 1, nil}, {hi, nil}}
				for i := range bs {
					calls = append(calls, call{0, &bs[i]})
				}
				delivered := 0
				for _, c := range calls {
					old := binderRun(ctx, t, pool, "_deliver_old", ses, c.after, c.only)
					cur := binderRun(ctx, t, pool, "_deliver", ses, c.after, c.only)
					only := "-"
					if c.only != nil {
						only = *c.only
					}
					assert.Equal(t, old.Messages, cur.Messages, "messages (kept %s, after %d, only %s)", keep, c.after, only)
					assert.Equal(t, old.Positions, cur.Positions, "binding positions (kept %s, after %d, only %s)", keep, c.after, only)
					assert.Equal(t, old.Notices, cur.Notices, "notices (kept %s, after %d, only %s)", keep, c.after, only)
					delivered += len(cur.Messages)
				}
				assert.Greater(t, delivered, 0, "the shape delivers something (kept %s)", keep)
			}
		})
	}
}

// A commit's binder reads the session's actors once, not once per binding
// (docs/tasks.md K-61): on a session of 300 actors, 100 of them children
// of one parent (100 actor-target bindings), an unrelated actor's commit
// reads about the session's size in agent rows (before: bindings times
// actors, 30,000 and more), the parent's the same plus its spawn. A pool of
// one connection, the statistics flushed before each reading.
func TestABindersCommitReadsTheSessionsActorsOnceNotOncePerBinding(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	cfg := pool.Config()
	cfg.MaxConns = 1
	one, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(one.Close)
	s, err := postgres.NewCoordinationStore(ctx, one)
	require.NoError(t, err)
	raw := func(v string) json.RawMessage { return json.RawMessage(v) }
	at := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	const size, kids = 300, 100
	mk := func(id, parent string) domain.Agent {
		return domain.Agent{ID: id, SessionID: "rows", ParentID: parent, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	}
	agents := []domain.Agent{mk("rows-t", "")}
	for f := 0; f < size-1-kids; f++ {
		agents = append(agents, mk(fmt.Sprintf("rows-f%d", f), ""))
	}
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: "rows", EntryAgent: "rows-t", Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, agents, nil, nil))
	var sends []domain.Send
	for k := 0; k < kids; k++ {
		c := fmt.Sprintf("rows-d%d", k)
		sends = append(sends, domain.SpawnSend(mk(c, "rows-t"), domain.Message{ID: "boot-" + c, SessionID: "rows", ToAgent: c, FromAgent: "rows-t", Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: at, CreatedAt: at}))
	}
	read := func() int {
		_, _ = one.Exec(ctx, `SELECT pg_stat_force_next_flush()`)
		_, _ = one.Exec(ctx, `SELECT 1`)
		var n int64
		require.NoError(t, one.QueryRow(ctx, `SELECT coalesce(seq_tup_read, 0) + coalesce(idx_tup_fetch, 0) FROM pg_stat_user_tables WHERE relname = 'agent'`).Scan(&n))
		return int(n)
	}
	commit := func(id string, out domain.Step) int {
		cl, ok, err := s.ClaimAgent(ctx, id, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		out.Recorded = raw(`[]`)
		for _, m := range cl.Due {
			out.Consumed = append(out.Consumed, m.Seq)
		}
		before := read()
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: cl.Agent.Epoch, Step: 1, Node: "n", Out: out}, at))
		n := read() - before
		require.NoError(t, s.ReleaseLease(ctx, id, cl.Agent.Epoch))
		return n
	}
	commit("rows-t", domain.Step{Status: domain.AgentRunning, Done: true, Send: sends})
	commit("rows-f0", domain.Step{Status: domain.AgentRunning, Done: true})
	var bindings int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM binding WHERE session_id = 'rows' AND target_actor <> ''`).Scan(&bindings))
	t.Logf("%d actor bindings", bindings)
	_, err = one.Exec(ctx, `INSERT INTO message (seq, message_id, session_id, to_agent, kind, payload, deliver_at, created_at) VALUES (nextval('ledger_pos'), 'again', 'rows', 'rows-f0', 'boot', '{}', $1, $1)`, at)
	require.NoError(t, err)
	other := commit("rows-f0", domain.Step{Status: domain.AgentRunning, Done: true})
	t.Logf("an unrelated actor's commit read %d agent rows", other)
	assert.Less(t, other, 3*size, "the session's actors are read about once, not once per binding")
}
