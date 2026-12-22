//go:build integration

package streams_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// pageShape is a database the pump's page is planned on: the subject
// ("mine", an exposed root and four children, the seeder's chat) with a
// delivered history of history replies and a backlog of a handful, among
// sessions other sessions of the same shape, each root writing perSession
// replies, every one delivered but the last of every hundredth session's root
// (the survey's seeder's); the subject's history spread over the others' rounds, so its rows
// lie among theirs as a long session's do among many short ones.
type pageShape struct {
	sessions, perSession, history int
}

func (p pageShape) String() string {
	return fmt.Sprintf("%d sessions of %d replies, the subject's root %d delivered", p.sessions, p.perSession, p.history)
}

// pageBacklog is the subject's rows not yet delivered: a handful.
const pageBacklog = 5

// pageSeedOptions are what a page seed does besides writing its shape:
// young, an ANALYZE of the young database (the subject and the template
// session alone) before it grows; vacuum, the test's own VACUUM of every
// table the pump's read reads (sweepProbeTables) halfway through the
// others' rows (vacuumAt).
type pageSeedOptions struct {
	young, vacuum bool
}

// pageSeed is the pump's page's database: the subject and a template
// session written through the store's own calls (the seeder's open: the
// root spawning its children, its first reply), the other sessions copied
// from the template by SQL (their session, agent and binding rows, ids
// rewritten), and the outbox rows of the history and of the others written
// by SQL, round by round in position order, each with its own body in
// ledger_blob, as commit_step writes them; the subject's backlog by the
// store's commit. The seed is SQL for its speed: the pump's read reads
// outbox_event, agent, session, binding and ledger_blob, which hold here
// the rows and sizes a node's writes give them (no message, ledger or step
// rows for the copies and the SQL-written rows: no table the read reads).
// It returns the store and the backlog's size.
func pageSeed(t *testing.T, shape pageShape, opt pageSeedOptions) (*pgxpool.Pool, *postgres.CoordinationStore, int) {
	t.Helper()
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	mine, tmpl := plantest.NewChat("mine", false), plantest.NewChat("tmpl", false)
	require.NoError(t, plantest.OpenChat(ctx, s, mine))
	require.NoError(t, plantest.OpenChat(ctx, s, tmpl))
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, q, args...)
		require.NoError(t, err, q)
	}
	if opt.young {
		exec(`ANALYZE`)
		analyzedByTheTest(t, pool)
	}
	// the others, copies of the template: o00001 … for tmpl
	for _, tb := range []string{"session", "agent", "binding"} {
		var cols string
		require.NoError(t, pool.QueryRow(ctx, `SELECT string_agg(quote_ident(attname), ', ' ORDER BY attnum) FROM pg_attribute
			 WHERE attrelid = $1::regclass AND attnum > 0 AND NOT attisdropped AND attgenerated = ''`, tb).Scan(&cols))
		key := map[string]string{"session": "id", "agent": "session_id", "binding": "session_id"}[tb]
		name := pgx.Identifier{tb}.Sanitize()
		exec(fmt.Sprintf(`INSERT INTO %[1]s (%[2]s)
			SELECT %[2]s FROM (SELECT (jsonb_populate_record(NULL::%[1]s, replace(to_jsonb(x)::text, 'tmpl', 'o' || lpad(i::text, 5, '0'))::jsonb)).*
			                     FROM %[1]s x, generate_series(1, $1::int) i WHERE x.%[3]s = 'tmpl' ORDER BY i) y`, name, cols, key), shape.sessions)
	}
	// the outbox rows, round by round: each other root's reply of the round,
	// and the subject's share of its history
	rounds := max(shape.perSession, 1)
	write := func(from, to int) {
		t.Helper()
		const rows = `
			SELECT r AS rnd, j AS ord, 'o' || lpad(j::text, 5, '0') || '-root' AS agent, r AS n
			  FROM generate_series($1::int, $2::int) r, generate_series(1, $3::int) j WHERE r <= $4::int
			UNION ALL
			SELECT greatest(1, ceil(i::numeric * $5::int / $6::int))::int, 0, 'mine-root', i + 1
			  FROM generate_series(1, $6::int) i
			 WHERE greatest(1, ceil(i::numeric * $5::int / $6::int))::int BETWEEN $1::int AND $2::int`
		args := []any{from, to, shape.sessions, shape.perSession, rounds, max(shape.history-1, 0)}
		if shape.history <= 1 {
			args[5] = 1 // the open's reply is the whole history; no share to write
		}
		exec(`INSERT INTO ledger_blob (sha, body)
			SELECT encode(sha256(convert_to(b, 'UTF8')), 'hex'), b
			  FROM (SELECT format('{"text":"%s reply %s: %s"}', agent, n, md5(agent || '/' || n)) AS b FROM (`+rows+`) x
			         WHERE agent <> 'mine-root' OR $7::bool) y
			ON CONFLICT DO NOTHING`, append(args, shape.history > 1)...)
		exec(`INSERT INTO outbox_event (pos, agent_id, session_id, epoch, idx, kind, payload_ref, trace_context, created_at, pumped_at, for_whom)
			SELECT nextval('ledger_pos'), agent, (SELECT a.session_id FROM agent a WHERE a.id = agent), 1, 0, 'reply', encode(sha256(convert_to(b, 'UTF8')), 'hex'), '', $8, NULL, ''
			  FROM (SELECT agent, format('{"text":"%s reply %s: %s"}', agent, n, md5(agent || '/' || n)) AS b
			          FROM (`+rows+`) x WHERE agent <> 'mine-root' OR $7::bool ORDER BY rnd, ord, n) y`, append(args, shape.history > 1, plantest.SeedTime())...)
	}
	half := (rounds + 1) / 2
	write(1, half)
	if opt.vacuum {
		vacuumAt(t, pool, fmt.Sprintf("round %d of %d of the others' rows", half, rounds), sweepProbeTables...)
	}
	write(half+1, rounds)
	// delivered after they were written, as the pump marks them, so every row
	// passed through the indexes of the rows not yet delivered as a node's
	// rows do (each holds an entry of every row until a vacuum)
	// every reply delivered but the last of every hundredth other root
	exec(`UPDATE outbox_event o SET pumped_at = o.created_at WHERE o.pumped_at IS NULL AND o.for_whom <> '@none'`)
	exec(`UPDATE outbox_event o SET pumped_at = NULL
		 WHERE o.agent_id IN (SELECT 'o' || lpad(j::text, 5, '0') || '-root' FROM generate_series(1, $1::int, 100) j)
		   AND o.pos > coalesce((SELECT x.pos FROM outbox_event x WHERE x.agent_id = o.agent_id ORDER BY x.pos DESC OFFSET 1 LIMIT 1), 0)`,
		shape.sessions)
	var sends []domain.Send
	for i := 1; i <= pageBacklog; i++ {
		sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(fmt.Sprintf(`{"n":%d}`, i))})
	}
	require.NoError(t, plantest.CommitTurn(ctx, s, mine.Root, 2, sends...))
	var delivered int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event WHERE agent_id = 'mine-root' AND pumped_at IS NOT NULL`).Scan(&delivered))
	require.Equal(t, shape.history, delivered, "the subject's delivered history")
	return pool, s, pageBacklog
}

// pageRowsBound is the most outbox rows the pump's page step may read for
// the subject: its actors' rows a stream has yet to be given.
func pageRowsBound(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM outbox_event o JOIN agent a ON a.id = o.agent_id
		 WHERE a.session_id = 'mine' AND o.pumped_at IS NULL AND o.for_whom <> '@none'`).Scan(&n))
	return n
}

// pumpPageRed is the pump's page in a long session among many short ones,
// as it reads today, a recorded red (docs/tasks.md, the P1 row *The pump's
// page reads the subject's delivered history*; docs/read-write.md §4.6,
// *The pump's page and its plan test*): "state | plan" to the verdict of
// the page step's read of the outbox (TestThePumpsPageOnAnSQLWrittenSeedReadsAsRecorded),
// then its reason. In pageSeed's long shape (the subject's root 1,200 replies
// delivered and 5 not, among 1,000 sessions of 20) the page step reads the
// backlog alone, by outbox_unpumped_agent_pos_idx, on the first call and with
// no statistics; after ANALYZE the kept and the generic plan read it by
// outbox_pos_idx, every delivered row of the subject's root read and dropped
// by the page's filter. The choice is by cost and the cost reads the partial
// index's size: every outbox row passes through outbox_unpumped_agent_pos_idx
// (written not yet delivered, then marked), which holds about 145 pages for a
// handful of live rows after this seed (logged); VACUUM does not shrink it, a
// REINDEX makes it 2 pages and the planner takes it. (pumpSeed, written turn
// by turn with a read between, leaves it 2 pages for 41 rows.) No form of the statement removes
// the choice without a change of the schema (a table of the backlog alone,
// to be measured before it is built). A change of either verdict fails the
// test, and this list changes with its reason, never alone.
var pumpPageRed = map[string]string{
	"no statistics | the first call":   "the backlog alone, by outbox_unpumped_agent_pos_idx; " + pageAsAsserted,
	"no statistics | the kept plan":    "the backlog alone, by outbox_unpumped_agent_pos_idx; " + pageAsAsserted,
	"no statistics | the generic plan": "the backlog alone, by outbox_unpumped_agent_pos_idx; " + pageAsAsserted,
	"analyzed | the first call":        "the backlog alone, by outbox_unpumped_agent_pos_idx; " + pageAsAsserted,
	"analyzed | the kept plan":         "red: the subject's delivered history, by outbox_pos_idx; " + pageBloat,
	"analyzed | the generic plan":      "red: the subject's delivered history, by outbox_pos_idx; " + pageBloat,
}

const (
	// pageAsAsserted: the plan TestThePumpsReadSeeksOnlyTheSessionsUndeliveredRows asserts on pumpSeed
	pageAsAsserted = "as asserted on pumpSeed"
	// pageBloat: the planner's choice by cost against the partial index's
	// size, which every delivered row grows and a vacuum does not shrink
	pageBloat = "a choice by cost against the partial index's bloat"
)

var bitmapIndexRe = regexp.MustCompile(`Bitmap Index Scan on (\S+)`)

// pageVerdict is what the page step's read of the outbox in plan reads:
// the backlog alone (outbox_unpumped_agent_pos_idx, no row dropped by the
// page's filter) or the subject's delivered history (outbox_pos_idx, the
// delivered rows read and dropped), and the rows its filter dropped in all.
func pageVerdict(plan string) (string, int) {
	scan, _ := pageScan(plan)
	lines := strings.Split(plan, "\n")
	idx := ""
	removed, loops := 0, 1
	for i, l := range lines {
		if strings.TrimSpace(l) != scan || scan == "" {
			continue
		}
		if m := regexp.MustCompile(`using (\S+) on outbox_event o `).FindStringSubmatch(l); m != nil {
			idx = m[1]
		}
		if m := planRowsRe.FindStringSubmatch(l); m != nil {
			fmt.Sscan(m[2], &loops)
		} else if m := regexp.MustCompile(`rows=[0-9]+ loops=([0-9]+)`).FindStringSubmatch(l); m != nil {
			fmt.Sscan(m[1], &loops)
		}
		for _, n := range lines[i+1 : min(i+8, len(lines))] {
			if m := removedByFilter.FindStringSubmatch(n); m != nil && removed == 0 {
				fmt.Sscan(m[1], &removed)
			}
			if m := bitmapIndexRe.FindStringSubmatch(n); m != nil && idx == "" {
				idx = m[1]
			}
		}
		break
	}
	switch {
	case idx == "outbox_unpumped_agent_pos_idx" && removed == 0:
		return "the backlog alone, by outbox_unpumped_agent_pos_idx", 0
	case idx == "outbox_pos_idx" && removed > 0:
		return "red: the subject's delivered history, by outbox_pos_idx", removed * loops
	}
	return fmt.Sprintf("another read: by %q, %d rows dropped a loop: %s", idx, removed, scan), removed * loops
}

// The pump's read on pageSeed's state, a SEED's state and not a node's:
// pageSeed writes the outbox by SQL inserts and marks it with one bulk
// UPDATE, which no store path does. The same red is reached by a node's
// own writes, through the store's commits and the sweeper's marks after an
// outage, and is recorded on that state by
// TestThePumpsPageAfterAnOutageReadsAsRecorded (pump_page_outage_test.go);
// this test keeps the SQL seed's plan as recorded. The subject's root with
// 1,200 replies delivered and a backlog of a handful, among 1,000 sessions
// of the seeder's shape whose roots wrote 20 replies each (the cures'
// database, TestMeasureYoungPlanCures), with no statistics and analyzed,
// on the first call, the kept plan and the generic plan: the page step's
// read is pumpPageRed, a recorded red (its doc). pumpSeed's subject (25
// rows among actors of 20) never showed the generic plan's choice of
// outbox_pos_idx.
func TestThePumpsPageOnAnSQLWrittenSeedReadsAsRecorded(t *testing.T) {
	const history = 1200
	pool, s, rows := pageSeed(t, pageShape{sessions: 1000, perSession: 20, history: history}, pageSeedOptions{})
	ctx := context.Background()
	for _, idx := range []string{"outbox_unpumped_agent_pos_idx", "outbox_pos_idx"} {
		var pages, live int
		require.NoError(t, pool.QueryRow(ctx, `SELECT pg_relation_size($1::regclass) / 8192`, idx).Scan(&pages))
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE $1 = 'outbox_pos_idx' OR (pumped_at IS NULL AND for_whom <> '@none')) FROM outbox_event`, idx).Scan(&live))
		t.Logf("after the seed: %s %d pages for %d rows of its predicate", idx, pages, live)
	}
	got := map[string]string{}
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "mine", Limit: 500})
		require.NoError(t, err)
		require.Len(t, backlog, rows)
		require.Equal(t, rows, pageRowsBound(t, pool))
		plans := plantest.ProcedurePlans(t, pool, `SELECT * FROM stream_backlog('mine', '', 0, false, NULL, 500)`)
		first, kept, generic := plans.Of(t, "WITH page AS MATERIALIZED")
		for _, p := range []struct{ name, plan string }{{"the first call", first}, {"the kept plan", kept}, {"the generic plan", generic}} {
			v, dropped := pageVerdict(p.plan)
			t.Logf("%s, %s: %s (%d rows dropped)\n%s", way, p.name, v, dropped, p.plan)
			got[way+" | "+p.name] = v
			if strings.HasPrefix(v, "red: ") {
				assert.Equal(t, history, dropped, "%s, %s: every delivered row of the subject's root read and dropped", way, p.name)
			}
		}
	})
	want := map[string]string{}
	for k, v := range pumpPageRed {
		verdict, reason, ok := strings.Cut(v, "; ")
		require.True(t, ok, "%s: a verdict and its reason", k)
		require.Contains(t, []string{pageAsAsserted, pageBloat}, reason, k)
		want[k] = verdict
	}
	assert.Equal(t, want, got, "the pump's page in a long session reads as recorded (pumpPageRed): a change either way is a finding")
}
