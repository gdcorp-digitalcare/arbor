//go:build integration && measure

package postgres_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
)

// The measurements beside the young-plan survey (docs/read-write.md §4.6,
// *A plan made young and kept*), under the measure tag as well as the
// integration one, so no suite runs them: they take minutes and assert
// nothing about the values. Reproduce them with:
//
//	go test -p 1 -tags 'integration measure' -run '^TestMeasureYoungPlanSecondWindow$' -count=1 -v -timeout 120m ./store/postgres/
//	go test -p 1 -tags 'integration measure' -run '^TestMeasureYoungPlanCures$' -count=1 -v -timeout 120m ./store/postgres/

// outboxRows is the outbox's rows now.
func outboxRows(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM outbox_event`).Scan(&n))
	return n
}

// growTo writes plain chats of 20 turns, up to 50 at a time (each batch's turns
// round by round, so their rows interleave), the subject a turn each
// round, until the outbox holds target rows; it marks every reply delivered
// but the subject's last and leaves the subject a message due.
func (sd *seeder) growTo(t *testing.T, subject *chat, next *int, target int) {
	t.Helper()
	ctx := context.Background()
	for have := outboxRows(t, sd.pool); have < target; have = outboxRows(t, sd.pool) {
		var batch []*chat
		for range min(50, max(1, (target-have+39)/40)) {
			c := newChat(fmt.Sprintf("w%06d", *next), false)
			c.app = fmt.Sprintf("seed-%02d", *next%20)
			*next++
			batch = append(batch, c)
		}
		require.NoError(t, parallel(batch, 6, func(c *chat) error { return sd.open(ctx, c) }))
		for range 19 {
			require.NoError(t, parallel(batch, 6, func(c *chat) error { return sd.turn(ctx, c) }))
			require.NoError(t, sd.turn(ctx, subject))
		}
	}
	sd.markDelivered(t, subject)
	sd.postDue(t, subject)
}

// readOf is one read through h: its time (the median of reps calls, one
// call when the first takes over 2 s) and its plans' facts on one more
// call.
type readOf struct {
	ms    float64
	facts string
	seq   bool
}

func measureRead(t *testing.T, h *held, reps int, run func() error) readOf {
	t.Helper()
	var ds []float64
	for i := range reps {
		began := time.Now()
		require.NoError(t, run())
		ds = append(ds, float64(time.Since(began).Microseconds())/1000)
		if i == 0 && ds[0] > 2000 {
			break
		}
	}
	sort.Float64s(ds)
	plans, err := h.explain(t, run)
	require.NoError(t, err)
	var seqs []string
	worst, worstNode := 0.0, ""
	for _, e := range plans {
		for _, r := range scanReads(e.plan) {
			if strings.HasPrefix(r.node, "Seq Scan") && (r.table == "outbox_event" || r.table == "ledger_blob" || r.table == "agent" || r.table == "session" || r.table == "binding") {
				seqs = append(seqs, fmt.Sprintf("%s %s×%d", r.node, fmtN(r.read/float64(max(r.loops, 1))), r.loops))
			}
			if r.read > worst {
				worst, worstNode = r.read, r.String()
			}
		}
	}
	facts := "no Seq Scan; most read: " + worstNode
	if len(seqs) > 0 {
		facts = strings.Join(uniq(seqs), "; ")
	}
	return readOf{ms: ds[len(ds)/2], facts: facts, seq: len(seqs) > 0}
}

func uniq(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// TestMeasureYoungPlanSecondWindow is the second window's question: a plan
// a connection keeps after an ANALYZE at N outbox rows (100, 1,000, 10,000:
// MEASURE_WINDOW_SIZES), used once the outbox holds 10 and 100 times as
// many, the statistics left as the ANALYZE made them (autovacuum off on
// every table). The subject is a rich session written a turn per round
// throughout (its stream spread over the whole outbox); the reads are the
// pump's (the subject's last reply undelivered) and the heal's one row
// and 100 rows behind on the root's stream; each on the connection that
// planned at N and on a fresh one at the same moment, with the plans' Seq
// Scans of outbox_event, ledger_blob, agent, session and binding.
func TestMeasureYoungPlanSecondWindow(t *testing.T) {
	sizes := []int{100, 1000, 10000}
	if v := os.Getenv("MEASURE_WINDOW_SIZES"); v != "" {
		sizes = nil
		for _, s := range strings.Split(v, ",") {
			n, err := strconv.Atoi(s)
			require.NoError(t, err)
			sizes = append(sizes, n)
		}
	}
	ctx := context.Background()
	var b strings.Builder
	b.WriteString("| Analyzed at (outbox rows) | Read at (outbox rows) | Read | Held: ms | Held: its plan | Fresh: ms | Fresh: its plan |\n|---|---|---|---|---|---|---|\n")
	for _, n := range sizes {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			pool := newPlanPool(t)
			sd := newSeeder(t, pool)
			gs := newChat("gs", true)
			require.NoError(t, sd.open(ctx, gs))
			for range 5 {
				require.NoError(t, sd.turn(ctx, gs))
			}
			next := 0
			sd.growTo(t, gs, &next, n)
			_, err := pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			analyzedByTheTest(t, pool)
			at := outboxRows(t, pool)
			h := newHeld(t, pool)
			reads := []probe{
				{"the pump's read", pathStreams, pumpProbe},
				{"a heal one row behind", pathStreams, healProbe(1)},
				{"a heal 100 rows behind", pathStreams, healProbe(100)},
			}
			a := argsOf(t, sd.s, pool, gs)
			for range keptCalls {
				for _, p := range reads {
					require.NoError(t, p.run(ctx, h, a))
				}
			}
			t.Logf("analyzed at %d outbox rows: %s", at, statsOf(t, pool))
			for _, factor := range []int{10, 100} {
				sd.growTo(t, gs, &next, n*factor)
				analyzedByTheTest(t, pool)
				now := outboxRows(t, pool)
				a := argsOf(t, sd.s, pool, gs)
				f := newHeld(t, pool)
				for _, p := range reads {
					for range keptCalls {
						require.NoError(t, p.run(ctx, f, a))
					}
					hr := measureRead(t, h, 5, func() error { return p.run(ctx, h, a) })
					fr := measureRead(t, f, 5, func() error { return p.run(ctx, f, a) })
					b.WriteString(fmt.Sprintf("| %s | %s (×%d) | %s | %.2f | %s | %.2f | %s |\n", fmtN(float64(at)), fmtN(float64(now)), factor, p.name, hr.ms, hr.facts, fr.ms, fr.facts))
				}
				t.Logf("SECOND WINDOW so far:\n%s", b.String())
			}
		})
	}
	t.Logf("MEASURE the second window:\n%s", b.String())
}

// cure is one candidate for the cure, made on the test's database: a
// connection's setup (its search path, a setting) and the schema of copies
// it reads through, if any.
type cure struct {
	name    string
	setup   []string // run on each of its connections
	install func(t *testing.T, pool *pgxpool.Pool)
}

// copiedEntries are the functions the measured reads enter by: a copy of
// each in a candidate's schema, with the candidate's setting on the copy,
// is what the connection calls through its search path; what they call is
// the store's own (public), run under the copy's setting for the call.
var copiedEntries = []string{"stream_backlog", "commit_step", "claim_agent", "due_messages", "mark_delivered", "release_lease"}

// copyWithSetting makes, in schema, a copy of every copied entry with SET
// setting on it.
func copyWithSetting(schema, setting string) func(t *testing.T, pool *pgxpool.Pool) {
	return func(t *testing.T, pool *pgxpool.Pool) {
		t.Helper()
		ctx := context.Background()
		_, err := pool.Exec(ctx, `CREATE SCHEMA `+schema)
		require.NoError(t, err)
		for _, fn := range copiedEntries {
			var def string
			require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_functiondef($1::regproc)`, "public."+fn).Scan(&def))
			def = strings.Replace(def, "FUNCTION public."+fn+"(", "FUNCTION "+schema+"."+fn+"(", 1)
			require.Contains(t, def, "FUNCTION "+schema+"."+fn+"(")
			_, err := pool.Exec(ctx, def)
			require.NoError(t, err, fn)
			var sig string
			require.NoError(t, pool.QueryRow(ctx, `SELECT p.oid::regprocedure::text FROM pg_proc p WHERE p.proname = $1 AND p.pronamespace = $2::regnamespace`, fn, schema).Scan(&sig))
			_, err = pool.Exec(ctx, `ALTER FUNCTION `+sig+` SET `+setting)
			require.NoError(t, err, sig)
		}
	}
}

func cures() []cure {
	return []cure{
		{name: "as built"},
		{name: "(a) SET enable_seqscan = off on the functions", setup: []string{`SET search_path = cure_a, public`}, install: copyWithSetting("cure_a", "enable_seqscan = off")},
		{name: "(b) SET plan_cache_mode = force_custom_plan on the functions", setup: []string{`SET search_path = cure_b, public`}, install: copyWithSetting("cure_b", "plan_cache_mode = force_custom_plan")},
		{name: "(c1) the pool: enable_seqscan = off on every connection", setup: []string{`SET enable_seqscan = off`}},
		{name: "(c2) the pool: plan_cache_mode = force_custom_plan on every connection", setup: []string{`SET plan_cache_mode = force_custom_plan`}},
	}
}

// curedHeld is a held connection with c's setup.
func curedHeld(t *testing.T, pool *pgxpool.Pool, c cure) *held {
	t.Helper()
	h := newHeld(t, pool)
	for _, s := range c.setup {
		_, err := h.pool.Exec(context.Background(), s)
		require.NoError(t, err, s)
	}
	return h
}

// curedReads are the reads the candidates are measured on.
func curedReads() []probe {
	return []probe{
		{"the pump's read", pathStreams, pumpProbe},
		{"a heal 100 rows behind", pathStreams, healProbe(100)},
		{"the actor ledger, a page of 50 back from its head", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.ActorLedger(ctx, a.c.id, a.c.root, 0, 50, true)
			return err
		}},
		{"a commit of one reply (claim, commit, pump's read, mark)", pathCommit, replyTurn},
	}
}

// replyTurn is a whole turn of one reply as a node makes it, rolled back:
// the claim, the commit consuming what is due and replying, the pump's
// read and the mark of its row.
func replyTurn(ctx context.Context, h *held, a *probeArgs) error {
	now := surveyNow()
	return h.rollback(ctx, func(tx pgx.Tx) error {
		cl, ok, err := postgres.ClaimAgentIn(ctx, tx, a.c.root, "n2", 30*time.Second, now)
		if err != nil || !ok {
			return fmt.Errorf("claim: %v %v", ok, err)
		}
		st := domain.Step{Recorded: []byte(`[{"probe":"reply"}]`), State: []byte(`{}`), Done: true,
			Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"%s"}`, filler(a.c.id+"/turn")))}}}
		for _, m := range cl.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		sql, args, err := postgres.CommitCall(domain.StepCommit{AgentID: a.c.root, Epoch: cl.Agent.Epoch, Step: 1, Node: "n2", Out: st}, now)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT binding_id, pos FROM stream_backlog($1, '', 0, false, NULL, 500)`, a.c.id)
		if err != nil {
			return err
		}
		type row struct {
			b   string
			pos int64
		}
		var got []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.b, &r.pos); err != nil {
				return err
			}
			got = append(got, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, r := range got {
			if _, err := tx.Exec(ctx, `SELECT mark_delivered($1, $2, $3)`, r.b, r.pos, now); err != nil {
				return err
			}
		}
		return nil
	})
}

var pageIndexRe = regexp.MustCompile(`(?:Index Scan|Index Only Scan|Bitmap Index Scan)(?: using)? (outbox_\w+)`)

// pumpPageIndex is the index the pump's page step reads the outbox by, in
// the plans of one pump read on h ("" for none).
func pumpPageIndex(t *testing.T, h *held, a *probeArgs) string {
	t.Helper()
	plans, err := h.explain(t, func() error { return pumpProbe(context.Background(), h, a) })
	require.NoError(t, err)
	for _, e := range plans {
		if !strings.Contains(e.plan, "WITH page AS MATERIALIZED") {
			continue
		}
		page := e.plan
		if i := strings.Index(page, "CTE bounds"); i >= 0 {
			page = page[:i]
		}
		var got []string
		for _, l := range strings.Split(page, "\n") {
			if strings.Contains(l, "on outbox_event") || strings.Contains(l, "Bitmap Index Scan on outbox") {
				if m := pageIndexRe.FindStringSubmatch(l); m != nil {
					got = append(got, m[1])
				} else if strings.Contains(l, "Seq Scan") {
					got = append(got, "Seq Scan")
				}
			}
		}
		return strings.Join(uniq(got), ", ")
	}
	return ""
}

// TestMeasureYoungPlanCures measures the candidates for the cure, built on
// copies of the entry functions in schemas of the test's own (a, b) or as
// a setting of every connection of the test's pool (c1, c2), never on the
// store's procedures: in the young→grown shape (planned in the young
// database after its ANALYZE, read once it has grown to
// MEASURE_CURE_SESSIONS, default 1,000, sessions of the survey's seeder,
// its statistics the young ones), the quiet shape (the grown database
// analyzed, a fresh connection's 20 calls, then the median of
// MEASURE_CURE_REPS, default 50, calls: the planning cost of a custom plan
// shows here) and the outage shape (the quiet shape's connections kept,
// then 50,000 rows not yet delivered written across 500 other sessions,
// autovacuum off, no ANALYZE: TestMeasurePostgresPumpPlanKeptIntoAnOutage's
// shape). Each read: its median time, its plans' Seq Scans of the kernel's
// tables (or the most rows one node read), and for the pump's read the
// index its page step reads the outbox by (the plan test asserts
// outbox_unpumped_agent_pos_idx).
func TestMeasureYoungPlanCures(t *testing.T) {
	sessions := 1000
	if v := os.Getenv("MEASURE_CURE_SESSIONS"); v != "" {
		n, err := strconv.Atoi(v)
		require.NoError(t, err)
		sessions = n
	}
	reps := 50
	if v := os.Getenv("MEASURE_CURE_REPS"); v != "" {
		n, err := strconv.Atoi(v)
		require.NoError(t, err)
		reps = n
	}
	ctx := context.Background()
	var b strings.Builder
	b.WriteString("| Shape | Candidate | Read | ms | Its plan | The pump's page by |\n|---|---|---|---|---|---|\n")
	record := func(shape string, c cure, h *held, a *probeArgs, n int) {
		for _, p := range curedReads() {
			if strings.HasPrefix(c.name, "(a)") || strings.HasPrefix(c.name, "(b)") {
				if strings.Contains(p.name, "actor ledger") {
					b.WriteString(fmt.Sprintf("| %s | %s | %s | | not reached: a Go statement, no function to set it on | |\n", shape, c.name, p.name))
					continue
				}
			}
			r := measureRead(t, h, n, func() error { return p.run(ctx, h, a) })
			idx := ""
			if strings.HasPrefix(p.name, "the pump's") {
				idx = pumpPageIndex(t, h, a)
			}
			b.WriteString(fmt.Sprintf("| %s | %s | %s | %.3f | %s | %s |\n", shape, c.name, p.name, r.ms, r.facts, idx))
		}
	}
	t.Run("young to grown", func(t *testing.T) {
		pool := newPlanPool(t)
		sd := newSeeder(t, pool)
		y0 := sd.young(t)
		_, err := pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
		analyzedByTheTest(t, pool)
		var hs []*held
		for _, c := range cures() {
			if c.install != nil {
				c.install(t, pool)
			}
		}
		young := argsOf(t, sd.s, pool, y0)
		// every connection made before any plans: a connection's temporary
		// schema, made at its connect, is a new row of pg_namespace in a
		// fresh database, and that invalidates every plan of every
		// connection of the database (PlanCacheSysCallback)
		for _, c := range cures() {
			hs = append(hs, curedHeld(t, pool, c))
		}
		for i, c := range cures() {
			for range keptCalls {
				for _, p := range curedReads() {
					require.NoError(t, p.run(ctx, hs[i], young), "%s, %s", c.name, p.name)
				}
			}
		}
		gs := newChat("gs", true)
		sd.grow(t, sessions, 20, 6, gs, nil)
		analyzedByTheTest(t, pool)
		t.Logf("grown: %s", sizes(t, pool))
		grown := argsOf(t, sd.s, pool, gs)
		for i, c := range cures() {
			record("young to grown", c, hs[i], grown, 3)
		}
		t.Logf("CURES so far:\n%s", b.String())
	})
	t.Run("quiet, then an outage", func(t *testing.T) {
		pool := newPlanPool(t)
		sd := newSeeder(t, pool)
		gs := newChat("gs", true)
		chats := sd.grow(t, sessions, 20, 6, gs, nil)
		_, err := pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
		analyzedByTheTest(t, pool)
		for _, c := range cures() {
			if c.install != nil {
				c.install(t, pool)
			}
		}
		quiet := argsOf(t, sd.s, pool, gs)
		var hs []*held
		for _, c := range cures() {
			hs = append(hs, curedHeld(t, pool, c))
		}
		for i, c := range cures() {
			for range 20 {
				for _, p := range curedReads() {
					require.NoError(t, p.run(ctx, hs[i], quiet), "%s, %s", c.name, p.name)
				}
			}
		}
		for i, c := range cures() {
			record("quiet", c, hs[i], quiet, reps)
		}
		// the outage: 50,000 replies not delivered across 500 other
		// sessions, 100 a commit, the statistics left as they were
		for _, c := range chats[:500] {
			for range 1 {
				var sends []domain.Send
				for k := range 100 {
					sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"outage %s %d %s"}`, c.id, k, filler(c.id+fmt.Sprint(k))))})
				}
				require.NoError(t, sd.commit(ctx, c.root, 1000, sends...))
			}
		}
		analyzedByTheTest(t, pool)
		var undelivered int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event WHERE pumped_at IS NULL`).Scan(&undelivered))
		t.Logf("the outage: %d rows not yet delivered; %s", undelivered, sizes(t, pool))
		outage := argsOf(t, sd.s, pool, gs)
		for i, c := range cures() {
			record("outage of other sessions", c, hs[i], outage, 5)
		}
	})
	t.Logf("MEASURE the cures:\n%s", b.String())
}

// asBuiltSchema makes, in schema, a copy of every function of the store's
// schema without SET enable_seqscan = off, the procedures as they were
// before the setting (002_procs.sql differs from them in its headers and
// comments alone); a connection whose search path puts schema first runs
// them, every call they make to another procedure resolved there too.
func asBuiltSchema(schema string) func(t *testing.T, pool *pgxpool.Pool) {
	return func(t *testing.T, pool *pgxpool.Pool) {
		t.Helper()
		ctx := context.Background()
		_, err := pool.Exec(ctx, `CREATE SCHEMA `+schema)
		require.NoError(t, err)
		rows, err := pool.Query(ctx, `SELECT p.oid::regprocedure::text, pg_get_functiondef(p.oid) FROM pg_proc p
			 WHERE p.pronamespace = 'public'::regnamespace AND p.prokind = 'f' ORDER BY 1`)
		require.NoError(t, err)
		type def struct{ sig, body string }
		var defs []def
		for rows.Next() {
			var d def
			require.NoError(t, rows.Scan(&d.sig, &d.body))
			defs = append(defs, d)
		}
		require.NoError(t, rows.Err())
		stripped := 0
		for _, d := range defs {
			body := strings.Replace(d.body, "FUNCTION public.", "FUNCTION "+schema+".", 1)
			require.Contains(t, body, "FUNCTION "+schema+".", d.sig)
			if strings.Contains(body, " SET enable_seqscan TO 'off'\n") {
				body = strings.Replace(body, " SET enable_seqscan TO 'off'\n", "", 1)
				stripped++
			}
			require.NotContains(t, body, "enable_seqscan", d.sig)
			_, err := pool.Exec(ctx, body)
			require.NoError(t, err, d.sig)
		}
		require.Equal(t, 49, stripped, "the procedures that carry the setting")
	}
}

// TestMeasureTheCureOnTheRealProcedures measures the cure as built
// (docs/read-write.md §4.6, *A plan made young and kept*: SET
// enable_seqscan = off on every procedure that reads a table) against the
// procedures without it, in the shapes of TestMeasureYoungPlanCures: young
// to grown, quiet, and an outage of other sessions. The procedures as they
// were run on two connections of their own (asBuiltSchema, twice), so the
// run-to-run spread of the same procedures is beside the difference; the
// three connections' calls are interleaved, one call of each read on each
// connection in turn, MEASURE_CURE_REPS (default 50) rounds, the median of
// each.
func TestMeasureTheCureOnTheRealProcedures(t *testing.T) {
	sessions := 1000
	if v := os.Getenv("MEASURE_CURE_SESSIONS"); v != "" {
		n, err := strconv.Atoi(v)
		require.NoError(t, err)
		sessions = n
	}
	reps := 50
	if v := os.Getenv("MEASURE_CURE_REPS"); v != "" {
		n, err := strconv.Atoi(v)
		require.NoError(t, err)
		reps = n
	}
	ctx := context.Background()
	cands := []cure{
		{name: "as built (1)", setup: []string{`SET search_path = as_built_1, public`}, install: asBuiltSchema("as_built_1")},
		{name: "the cure", setup: nil},
		{name: "as built (2)", setup: []string{`SET search_path = as_built_2, public`}, install: asBuiltSchema("as_built_2")},
	}
	reads := []probe{
		{"the pump's read", pathStreams, pumpProbe},
		{"a heal 100 rows behind", pathStreams, healProbe(100)},
		{"a commit of one reply (claim, commit, pump's read, mark)", pathCommit, replyTurn},
		{"a post (insert_message)", pathCommit, func(ctx context.Context, h *held, a *probeArgs) error {
			now := surveyNow()
			sql, args := postgres.InsertMessageCall(domain.Message{ID: "probe-post", SessionID: a.c.id, ToAgent: a.c.root, Kind: domain.KindUserMsg,
				Payload: []byte(`{"text":"a probe"}`), DeliverAt: now, CreatedAt: now}, now)
			return execTx(sql, args...)(ctx, h, a)
		}},
		{"claim_due_agents (the poll's claim)", pathClaims, func(ctx context.Context, h *held, a *probeArgs) error {
			return h.rollback(ctx, func(tx pgx.Tx) error {
				_, err := postgres.ClaimDueIn(ctx, tx, "n2", 30*time.Second, 256, surveyNow())
				return err
			})
		}},
	}
	var b strings.Builder
	b.WriteString("| Shape | Read | as built (1) ms | the cure ms | as built (2) ms | as built (1) plan | the cure's plan | as built (2) plan |\n|---|---|---|---|---|---|---|---|\n")
	record := func(shape string, hs []*held, a *probeArgs, n int) {
		ds := make([][][]float64, len(reads))
		for i := range reads {
			ds[i] = make([][]float64, len(hs))
		}
		for range n {
			for i, p := range reads {
				for j, h := range hs {
					began := time.Now()
					require.NoError(t, p.run(ctx, h, a), "%s, %s", cands[j].name, p.name)
					ds[i][j] = append(ds[i][j], float64(time.Since(began).Microseconds())/1000)
				}
			}
		}
		for i, p := range reads {
			row := fmt.Sprintf("| %s | %s |", shape, p.name)
			var facts []string
			for j, h := range hs {
				sort.Float64s(ds[i][j])
				row += fmt.Sprintf(" %.3f |", ds[i][j][len(ds[i][j])/2])
				r := measureRead(t, h, 1, func() error { return p.run(ctx, h, a) })
				f := r.facts
				if strings.HasPrefix(p.name, "the pump's") {
					f += "; the page by " + pumpPageIndex(t, h, a)
				}
				facts = append(facts, f)
			}
			b.WriteString(row + " " + strings.Join(facts, " | ") + " |\n")
		}
	}
	install := func(pool *pgxpool.Pool) []*held {
		for _, c := range cands {
			if c.install != nil {
				c.install(t, pool)
			}
		}
		var hs []*held
		for _, c := range cands {
			hs = append(hs, curedHeld(t, pool, c))
		}
		return hs
	}
	t.Run("young to grown", func(t *testing.T) {
		pool := newPlanPool(t)
		sd := newSeeder(t, pool)
		y0 := sd.young(t)
		_, err := pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
		analyzedByTheTest(t, pool)
		hs := install(pool)
		young := argsOf(t, sd.s, pool, y0)
		for j, h := range hs {
			for range keptCalls {
				for _, p := range reads {
					require.NoError(t, p.run(ctx, h, young), "%s, %s", cands[j].name, p.name)
				}
			}
		}
		gs := newChat("gs", true)
		sd.grow(t, sessions, 20, 6, gs, nil)
		analyzedByTheTest(t, pool)
		t.Logf("grown: %s", sizes(t, pool))
		record("young to grown", hs, argsOf(t, sd.s, pool, gs), reps)
		t.Logf("THE CURE so far:\n%s", b.String())
	})
	t.Run("quiet, then an outage", func(t *testing.T) {
		pool := newPlanPool(t)
		sd := newSeeder(t, pool)
		gs := newChat("gs", true)
		chats := sd.grow(t, sessions, 20, 6, gs, nil)
		_, err := pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
		analyzedByTheTest(t, pool)
		hs := install(pool)
		quiet := argsOf(t, sd.s, pool, gs)
		for j, h := range hs {
			for range 20 {
				for _, p := range reads {
					require.NoError(t, p.run(ctx, h, quiet), "%s, %s", cands[j].name, p.name)
				}
			}
		}
		record("quiet", hs, quiet, reps)
		for _, c := range chats[:500] {
			var sends []domain.Send
			for k := range 100 {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"outage %s %d %s"}`, c.id, k, filler(c.id+fmt.Sprint(k))))})
			}
			require.NoError(t, sd.commit(ctx, c.root, 1000, sends...))
		}
		analyzedByTheTest(t, pool)
		var undelivered int
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event WHERE pumped_at IS NULL`).Scan(&undelivered))
		t.Logf("the outage: %d rows not yet delivered; %s", undelivered, sizes(t, pool))
		record("outage of other sessions", hs, argsOf(t, sd.s, pool, gs), reps)
	})
	t.Logf("MEASURE the cure on the real procedures:\n%s", b.String())
}
