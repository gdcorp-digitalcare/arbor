//go:build integration

package ledger_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The page of an actor's ledger is read first, by the actor's key, and only
// then joined (K-76, 2026-11-19). actor_ledger_page joined the actor's rows
// to the step, outbox, event and message tables and then ordered and limited
// the join, so a planner that believed the actor held a few dozen rows (no
// statistics; statistics that predate the actor) made a plan that read a
// materialized join again for every row returned: about 1.03 million
// join-filter rows for a page of 200 at 8,184 rows, 1.4 s at 8,000 rows and
// 18.9 s at 30,000 on a mature database, on every turn of that actor (the
// history walk reads one backward page from the head each turn). After an
// ANALYZE that had seen the actor the same statement was an index scan of
// actor_ledger_pkey, 1.7 to 2 ms.
//
// The matrix: each page shape (backward from the head, backward from a bound
// in the middle, forward from the start, forward from the middle), each
// state of the statistics the planner can be in, at 1,000 and (full
// mode, ARBOR_PLAN_SURVEY=full) 10,000 and 30,000 rows of one actor's ledger:
//
//	none     no statistics on any table, ever (a node younger than its first
//	         autoanalyze), a fresh connection's first call and the generic plan
//	young    statistics made while the actor held about 100 rows, the plan
//	         kept on a held connection (more than five calls), then the actor
//	         grown with no further ANALYZE, the same connection called again
//	analyzed an ANALYZE after the growth saw the actor
//	mature   500 other sessions analyzed first, then one long actor the
//	         statistics never saw
//
// The page reads at most the page's rows of actor_ledger, and the joins read
// the page's rows' matches (k76Check says how a small table is allowed to
// differ). The seed is the store's own commit path (a claim and a commit a
// turn, five ledger rows a turn of the root), so every row is one a node
// writes; the tables are never vacuumed or analyzed but where a state says so
// (newPlanPool).
//
// The same cells check the rows: the new text's equal the old text's (the
// reference below, the procedure as 002_procs.sql had it before K-76, made
// under another name) for every shape, bounds at the head, the middle and the
// start, a page and the unlimited read (at 1,000 rows; at 10,000 in full mode
// only: the old text reads it in 100 s on a state it is slow on), and the
// actor read under another session (refused as before). At 30,000 rows the old
// text is no reference (it can read for minutes on a slow state): the new
// text's pages and refusals are checked alone.

const k76Page = 200

type k76State string

const (
	k76None     k76State = "no statistics"
	k76Young    k76State = "young statistics kept"
	k76Analyzed k76State = "analyzed"
	k76Mature   k76State = "mature"
)

// k76Sizes are the ledger sizes of the matrix: 1k always, 10k and 30k in
// full mode (ARBOR_PLAN_SURVEY=full, scripts/plan-survey.sh,
// docs/read-write.md §10).
func k76Sizes() []int {
	if os.Getenv("ARBOR_PLAN_SURVEY") == "full" {
		return []int{1000, 10000, 30000}
	}
	return []int{1000}
}

// k76Grower grows one actor's ledger (a root and a peer, one step a turn,
// five ledger rows a turn of the root) through the store's own calls.
type k76Grower struct {
	t         *testing.T
	pool      *pgxpool.Pool
	s         *postgres.CoordinationStore
	sid, root string
	peer      string
	turn      int
	at        time.Time
	node      string
	ttl       time.Duration
}

func newK76Grower(t *testing.T, pool *pgxpool.Pool, s *postgres.CoordinationStore) *k76Grower {
	t.Helper()
	g := &k76Grower{t: t, pool: pool, s: s, sid: "long-s0", root: "long-s0-root", peer: "long-s0-peer", at: coordtest.T0(), node: "seed-node", ttl: 24 * time.Hour}
	agents := []domain.Agent{
		{ID: g.root, SessionID: g.sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), Granted: []domain.Address{domain.Address(g.peer)}, MaxLifetimeAt: g.at.Add(g.ttl), CreatedAt: g.at},
		{ID: g.peer, SessionID: g.sid, DefinitionURN: "seed:peer:1", Status: domain.AgentInitializing, State: []byte(`{}`), Granted: []domain.Address{domain.Address(g.root)}, MaxLifetimeAt: g.at.Add(g.ttl), CreatedAt: g.at},
	}
	boots := []domain.Message{
		{ID: g.root + "-boot", SessionID: g.sid, ToAgent: g.root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: g.at, CreatedAt: g.at},
		{ID: g.peer + "-boot", SessionID: g.sid, ToAgent: g.peer, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: g.at, CreatedAt: g.at},
	}
	require.NoError(t, s.CreateSession(context.Background(), domain.Session{ID: g.sid, EntryAgent: g.root, Status: domain.SessionRunning, CreatedAt: g.at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, agents, boots, nil))
	return g
}

// rows is the root's ledger rows now.
func (g *k76Grower) rows() int {
	var n int
	require.NoError(g.t, g.pool.QueryRow(context.Background(), `SELECT count(*) FROM actor_ledger WHERE agent_id = $1`, g.root).Scan(&n))
	return n
}

// growTo adds turns until the root's ledger holds at least target rows.
func (g *k76Grower) growTo(target int) {
	g.t.Helper()
	ctx := context.Background()
	for rows := g.rows(); rows < target; rows = g.rows() {
		for range min(200, (target-rows)/5+1) {
			g.turn++
			for _, a := range []struct{ id, other string }{{g.root, g.peer}, {g.peer, g.root}} {
				c, ok, err := g.s.ClaimAgent(ctx, a.id, g.node, g.ttl, g.at)
				require.NoError(g.t, err)
				require.True(g.t, ok)
				st := domain.Step{
					Recorded: []byte(fmt.Sprintf(`[{"type":"message","role":"assistant","content":"%s says %d"}]`, a.id, g.turn)),
					State:    []byte(fmt.Sprintf(`{"turn":%d}`, g.turn)),
					Done:     true,
					Send: []domain.Send{{To: domain.Address(a.other), Type: string(domain.KindPeerMsg), Body: []byte(`{"text":"a note"}`)},
						domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: []byte(`{}`)})},
				}
				if a.id == g.root {
					st.Send = append(st.Send, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"a reply"}`)})
				}
				for _, m := range c.Due {
					st.Consumed = append(st.Consumed, m.Seq)
				}
				if c.Agent.Status == domain.AgentInitializing {
					st.Status = domain.AgentRunning
				}
				require.NoError(g.t, g.s.CommitStep(ctx, domain.StepCommit{AgentID: a.id, Epoch: c.Agent.Epoch, Step: 1, Node: g.node, Out: st}, g.at))
			}
		}
	}
}

// k76Conn is a connection of its own with auto_explain logging every nested
// statement's plan as run, and the plan_cache_mode asked; what it logged is
// read by plans.
type k76Conn struct {
	conn    *pgx.Conn
	notices *[]string
}

func newK76Conn(t *testing.T, pool *pgxpool.Pool, mode string) k76Conn {
	t.Helper()
	ctx := context.Background()
	var notices []string
	cfg := pool.Config().ConnConfig.Copy()
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { notices = append(notices, n.Message) }
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(ctx) })
	for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_analyze = on`,
		`SET auto_explain.log_buffers = on`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`,
		fmt.Sprintf(`SET plan_cache_mode = %s`, mode)} {
		_, err := conn.Exec(ctx, set)
		require.NoError(t, err)
	}
	return k76Conn{conn: conn, notices: &notices}
}

// call runs one page of the procedure and returns the plan of its join
// statement as it ran: the one notice holding the join (the statement is
// one, whatever its text, and no other nested statement holds it).
func (c k76Conn) call(t *testing.T, fn, sid, aid string, from int64, limit int, backward bool) string {
	t.Helper()
	ctx := plantest.ReadGuard(t)
	*c.notices = nil
	rows, err := c.conn.Query(ctx, fmt.Sprintf(`SELECT * FROM %s($1, $2, $3, $4, $5)`, fn), aid, sid, from, int32(limit), backward)
	require.NoError(t, err)
	for rows.Next() {
	}
	require.NoError(t, rows.Err())
	rows.Close()
	var found []string
	for _, n := range *c.notices {
		if strings.Contains(n, "LEFT JOIN turn_step_read t ON l.entry") || strings.Contains(n, "LEFT JOIN turn_step_read t ON pg.entry") {
			found = append(found, n)
		}
	}
	require.Len(t, found, 1, "one statement holding the join among %d plans", len(*c.notices))
	return found[0]
}

type k76Shape struct {
	name     string
	from     func(head int64) int64
	backward bool
}

var k76Shapes = []k76Shape{
	{"back from the head", func(int64) int64 { return 0 }, true},
	{"back from a bound in the middle", func(head int64) int64 { return head / 2 }, true},
	{"forward from the start", func(int64) int64 { return 1 }, false},
	{"forward from the middle", func(head int64) int64 { return head / 2 }, false},
}

// k76Check is the page's plan in text read as the matrix asks: the page's
// rows returned; the ledger read no further than the page and a few rows;
// each relation the joins read no more than a probe a page row for each join
// slot of it (the step's agent, session and blob; the message table's two, ms
// and mr), or the table once for each, which the planner takes when the table
// is small beside the page (these are: a node's are past it by orders); and no
// join filter that goes through a table's rows again for every row of the page
// (the old text's 1.03 million at 8,184 rows).
func k76Check(t *testing.T, label string, text string, tableRows map[string]int) {
	t.Helper()
	scans, returned := textScans(text)
	assert.Equal(t, k76Page, returned, "%s: the page", label)
	read := map[string]float64{}
	for _, n := range scans {
		read[n.relation] += n.readRows()
	}
	for rel, n := range read {
		bound := float64(2*max(k76Page, tableRows[rel]) + 15)
		if rel == "actor_ledger" {
			bound = float64(k76Page + 15)
		}
		assert.LessOrEqual(t, n, bound, "%s: %s read %v rows for a page of %d (the table holds %d) in\n%s", label, rel, n, k76Page, tableRows[rel], text)
	}
	var filtered float64
	for _, m := range k76JoinFilterRe.FindAllStringSubmatch(text, -1) {
		v, _ := strconv.ParseFloat(m[1], 64)
		filtered += v
	}
	// a join slot drops the page's rows of other kinds, and a hash join of a small table drops the table's rows
	// once: never a table's rows for every row of the page
	allowed := 6 * k76Page
	for _, rel := range []string{"ledger_event", "message", "outbox_event"} {
		allowed += 2 * tableRows[rel]
	}
	assert.LessOrEqual(t, filtered, float64(allowed), "%s: the joins' filters removed %v rows in\n%s", label, filtered, text)
	t.Logf("%s: rows read over the call: %v, removed by join filters: %v", label, read, filtered)
}

var k76JoinFilterRe = regexp.MustCompile(`Rows Removed by Join Filter: ([0-9]+)`)

// k76TableRows is the rows of each table the page reads, counted.
func k76TableRows(t *testing.T, pool *pgxpool.Pool) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, rel := range []string{"actor_ledger", "turn_step", "ledger_blob", "outbox_event", "ledger_event", "message", "agent", "session"} {
		var n int
		require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM `+rel).Scan(&n))
		out[rel] = n
	}
	return out
}

// k76Cells are the cells' checks at one size of one state: the plans of
// every shape on the connections the state names, and the rows against the
// reference.
func k76Cells(t *testing.T, state k76State, size int, pool *pgxpool.Pool, held *k76Conn, g *k76Grower) {
	t.Helper()
	ctx := context.Background()
	var head int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT max(idx) FROM actor_ledger WHERE agent_id = $1`, g.root).Scan(&head))
	require.GreaterOrEqual(t, int(head), size)
	tables := k76TableRows(t, pool)
	for _, sh := range k76Shapes {
		t.Run(fmt.Sprintf("%s/%s", sh.name, "plans"), func(t *testing.T) {
			from := sh.from(head)
			fresh := newK76Conn(t, pool, "auto")
			k76Check(t, "the first call", fresh.call(t, "actor_ledger_page", g.sid, g.root, from, k76Page, sh.backward), tables)
			generic := newK76Conn(t, pool, "force_generic_plan")
			k76Check(t, "the generic plan", generic.call(t, "actor_ledger_page", g.sid, g.root, from, k76Page, sh.backward), tables)
			if held != nil {
				k76Check(t, "the kept plan, made young", held.call(t, "actor_ledger_page", g.sid, g.root, from, k76Page, sh.backward), tables)
			}
		})
	}
	t.Run("rows equal the old text's", func(t *testing.T) {
		limits := []int{k76Page, 0}
		// the old text is the reference only where it runs in bounded time: at 30,000 rows on a state it is slow on
		// one of its reads passed the read's hang guard (60 s; main's run 44875310311, no statistics, the actor under
		// another session), so there the new text's rows are checked alone, and what it reads is the plan cells'
		// bound above
		reference := size <= 10000
		for _, sh := range k76Shapes {
			for _, from := range []int64{0, head / 2, 1, head} {
				for _, limit := range limits {
					if limit == 0 && size > 1000 && os.Getenv("ARBOR_PLAN_SURVEY") != "full" || limit == 0 && size > 10000 {
						// the old text reads the whole ledger a row at a time on the states it is slow on (100 s at 10,000
						// rows; the unlimited page of 30,000 is left out)
						continue
					}
					if !reference {
						got := k76Rows(t, pool, "actor_ledger_page", g.sid, g.root, from, limit, sh.backward)
						assert.NotEmpty(t, got, "%s: %s from %d, limit %d", state, sh.name, from, limit)
						assert.LessOrEqual(t, len(got), limit, "%s: %s from %d: a page", state, sh.name, from)
						continue
					}
					want := k76Rows(t, pool, "actor_ledger_page_k76_ref", g.sid, g.root, from, limit, sh.backward)
					got := k76Rows(t, pool, "actor_ledger_page", g.sid, g.root, from, limit, sh.backward)
					assert.NotEmpty(t, want, "%s: %s from %d, limit %d", state, sh.name, from, limit)
					assert.Equal(t, want, got, "%s: %s from %d, limit %d", state, sh.name, from, limit)
				}
			}
		}
		// the actor under another session is refused, by the new text as by the old
		for _, other := range []string{"no-such-session", "oth-s0"} {
			for _, sh := range k76Shapes {
				for _, limit := range limits {
					got := k76Rows(t, pool, "actor_ledger_page", other, g.root, 0, limit, sh.backward)
					if !reference {
						assert.Empty(t, got, "%s: %s under %s, limit %d", state, sh.name, other, limit)
						continue
					}
					want := k76Rows(t, pool, "actor_ledger_page_k76_ref", other, g.root, 0, limit, sh.backward)
					assert.Empty(t, want)
					assert.Equal(t, want, got, "%s: %s under %s, limit %d", state, sh.name, other, limit)
				}
			}
		}
	})
}

// k76Rows is the page as JSON text, a row each, in the order the procedure
// returned.
func k76Rows(t *testing.T, pool *pgxpool.Pool, fn, sid, aid string, from int64, limit int, backward bool) []string {
	t.Helper()
	rows, err := pool.Query(plantest.ReadGuard(t), fmt.Sprintf(`SELECT row_to_json(f)::text FROM %s($1, $2, $3, $4, $5) f`, fn), aid, sid, from, int32(limit), backward)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	return out
}

// k76Reference makes the procedure as 002_procs.sql had it before K-76
// under the name actor_ledger_page_k76_ref.
func k76Reference(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(), strings.ReplaceAll(k76ReferenceText, "actor_ledger_page(", "actor_ledger_page_k76_ref("))
	require.NoError(t, err)
}

func TestAnActorLedgerPageIsReadFirstOnEveryStatisticsState(t *testing.T) {
	for _, state := range []k76State{k76None, k76Young, k76Analyzed, k76Mature} {
		t.Run(string(state), func(t *testing.T) {
			ctx := context.Background()
			pool := newPlanPool(t)
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			k76Reference(t, pool)
			if state == k76Mature {
				coordtest.SeedConversations(t, s, "oth", 500, 3)
				_, err := pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
			}
			g := newK76Grower(t, pool, s)
			var held *k76Conn
			if state == k76Young {
				g.growTo(100)
				_, err := pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				c := newK76Conn(t, pool, "auto")
				head := int64(g.rows())
				for _, sh := range k76Shapes {
					for range plantest.KeptCalls + 2 {
						c.call(t, "actor_ledger_page", g.sid, g.root, sh.from(head), 10, sh.backward)
					}
				}
				held = &c
			}
			for _, size := range k76Sizes() {
				g.growTo(size)
				if state == k76Analyzed {
					_, err := pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
				}
				t.Run(fmt.Sprintf("%d rows", size), func(t *testing.T) {
					k76Cells(t, state, size, pool, held, g)
				})
			}
		})
	}
}

// k76ReferenceText is actor_ledger_page as 002_procs.sql had it before K-76 (with its column of the session step).
const k76ReferenceText = `CREATE OR REPLACE FUNCTION actor_ledger_page(p_agent text, p_session text, p_from bigint, p_limit integer, p_backward boolean)
RETURNS TABLE (idx bigint, entry text, pos bigint, epoch bigint, step integer, kind text, body text, from_agent text, to_agent text,
               seq bigint, at timestamptz, processed bigint[], meter jsonb, final boolean, notes jsonb, session_step bigint)
LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
#variable_conflict use_column
BEGIN
    IF p_backward AND p_from > 0 THEN
        RETURN QUERY
        SELECT l.idx, l.entry, l.pos, l.epoch, l.step,
          CASE l.entry WHEN 'step' THEN 'step' WHEN 'outbox' THEN o.kind WHEN 'event' THEN e.kind WHEN 'message' THEN ms.kind ELSE mr.kind END,
          CASE l.entry WHEN 'step' THEN t.entries WHEN 'outbox' THEN o.payload::text WHEN 'event' THEN e.payload::text WHEN 'message' THEN ms.payload::text ELSE mr.payload::text END,
          coalesce(CASE l.entry WHEN 'step' THEN t.agent_id WHEN 'outbox' THEN o.agent_id WHEN 'event' THEN e.agent_id WHEN 'message' THEN ms.from_agent ELSE mr.from_agent END, ''),
          coalesce(CASE l.entry WHEN 'message' THEN ms.to_agent WHEN 'processed' THEN mr.to_agent WHEN 'withdrawn' THEN mr.to_agent END, ''),
          coalesce(CASE l.entry WHEN 'message' THEN ms.seq WHEN 'processed' THEN mr.seq WHEN 'withdrawn' THEN mr.seq END, 0),
          CASE l.entry WHEN 'step' THEN t.committed_at WHEN 'outbox' THEN o.created_at WHEN 'event' THEN e.created_at
                       WHEN 'message' THEN ms.created_at ELSE mr.processed_at END,
          t.processed, t.meter, coalesce(t.final, false), t.notes, coalesce(t.session_step, 0)
        FROM actor_ledger l
        LEFT JOIN turn_step_read t ON l.entry = 'step' AND t.agent_id = l.agent_id AND t.epoch = l.epoch AND t.step = l.step
        LEFT JOIN outbox_read o ON l.entry = 'outbox' AND o.pos = l.pos
        LEFT JOIN ledger_event e ON l.entry = 'event' AND e.pos = l.pos
        LEFT JOIN message ms ON l.entry = 'message' AND ms.seq = l.pos
        LEFT JOIN message mr ON l.entry IN ('processed', 'withdrawn') AND mr.to_agent = l.agent_id AND mr.processed_pos = l.pos AND mr.processed_pos > 0
        WHERE l.agent_id = p_agent AND EXISTS (SELECT 1 FROM agent a WHERE a.id = l.agent_id AND a.session_id = p_session)
          AND l.idx <= p_from
        ORDER BY l.idx DESC
        LIMIT CASE WHEN p_limit > 0 THEN p_limit END;
    ELSIF p_backward THEN
        RETURN QUERY
        SELECT l.idx, l.entry, l.pos, l.epoch, l.step,
          CASE l.entry WHEN 'step' THEN 'step' WHEN 'outbox' THEN o.kind WHEN 'event' THEN e.kind WHEN 'message' THEN ms.kind ELSE mr.kind END,
          CASE l.entry WHEN 'step' THEN t.entries WHEN 'outbox' THEN o.payload::text WHEN 'event' THEN e.payload::text WHEN 'message' THEN ms.payload::text ELSE mr.payload::text END,
          coalesce(CASE l.entry WHEN 'step' THEN t.agent_id WHEN 'outbox' THEN o.agent_id WHEN 'event' THEN e.agent_id WHEN 'message' THEN ms.from_agent ELSE mr.from_agent END, ''),
          coalesce(CASE l.entry WHEN 'message' THEN ms.to_agent WHEN 'processed' THEN mr.to_agent WHEN 'withdrawn' THEN mr.to_agent END, ''),
          coalesce(CASE l.entry WHEN 'message' THEN ms.seq WHEN 'processed' THEN mr.seq WHEN 'withdrawn' THEN mr.seq END, 0),
          CASE l.entry WHEN 'step' THEN t.committed_at WHEN 'outbox' THEN o.created_at WHEN 'event' THEN e.created_at
                       WHEN 'message' THEN ms.created_at ELSE mr.processed_at END,
          t.processed, t.meter, coalesce(t.final, false), t.notes, coalesce(t.session_step, 0)
        FROM actor_ledger l
        LEFT JOIN turn_step_read t ON l.entry = 'step' AND t.agent_id = l.agent_id AND t.epoch = l.epoch AND t.step = l.step
        LEFT JOIN outbox_read o ON l.entry = 'outbox' AND o.pos = l.pos
        LEFT JOIN ledger_event e ON l.entry = 'event' AND e.pos = l.pos
        LEFT JOIN message ms ON l.entry = 'message' AND ms.seq = l.pos
        LEFT JOIN message mr ON l.entry IN ('processed', 'withdrawn') AND mr.to_agent = l.agent_id AND mr.processed_pos = l.pos AND mr.processed_pos > 0
        WHERE l.agent_id = p_agent AND EXISTS (SELECT 1 FROM agent a WHERE a.id = l.agent_id AND a.session_id = p_session)
        ORDER BY l.idx DESC
        LIMIT CASE WHEN p_limit > 0 THEN p_limit END;
    ELSE
        RETURN QUERY
        SELECT l.idx, l.entry, l.pos, l.epoch, l.step,
          CASE l.entry WHEN 'step' THEN 'step' WHEN 'outbox' THEN o.kind WHEN 'event' THEN e.kind WHEN 'message' THEN ms.kind ELSE mr.kind END,
          CASE l.entry WHEN 'step' THEN t.entries WHEN 'outbox' THEN o.payload::text WHEN 'event' THEN e.payload::text WHEN 'message' THEN ms.payload::text ELSE mr.payload::text END,
          coalesce(CASE l.entry WHEN 'step' THEN t.agent_id WHEN 'outbox' THEN o.agent_id WHEN 'event' THEN e.agent_id WHEN 'message' THEN ms.from_agent ELSE mr.from_agent END, ''),
          coalesce(CASE l.entry WHEN 'message' THEN ms.to_agent WHEN 'processed' THEN mr.to_agent WHEN 'withdrawn' THEN mr.to_agent END, ''),
          coalesce(CASE l.entry WHEN 'message' THEN ms.seq WHEN 'processed' THEN mr.seq WHEN 'withdrawn' THEN mr.seq END, 0),
          CASE l.entry WHEN 'step' THEN t.committed_at WHEN 'outbox' THEN o.created_at WHEN 'event' THEN e.created_at
                       WHEN 'message' THEN ms.created_at ELSE mr.processed_at END,
          t.processed, t.meter, coalesce(t.final, false), t.notes, coalesce(t.session_step, 0)
        FROM actor_ledger l
        LEFT JOIN turn_step_read t ON l.entry = 'step' AND t.agent_id = l.agent_id AND t.epoch = l.epoch AND t.step = l.step
        LEFT JOIN outbox_read o ON l.entry = 'outbox' AND o.pos = l.pos
        LEFT JOIN ledger_event e ON l.entry = 'event' AND e.pos = l.pos
        LEFT JOIN message ms ON l.entry = 'message' AND ms.seq = l.pos
        LEFT JOIN message mr ON l.entry IN ('processed', 'withdrawn') AND mr.to_agent = l.agent_id AND mr.processed_pos = l.pos AND mr.processed_pos > 0
        WHERE l.agent_id = p_agent AND EXISTS (SELECT 1 FROM agent a WHERE a.id = l.agent_id AND a.session_id = p_session)
          AND l.idx >= p_from
        ORDER BY l.idx
        LIMIT CASE WHEN p_limit > 0 THEN p_limit END;
    END IF;
END;
$$;`
