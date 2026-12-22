//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The pump's page's candidates against the store as built
// (store/plantest/backlogcand.go: A, a backlog table; B, a row's prev
// written with the row; measured on copies, nothing built): what each
// costs a commit and its marks, and what each saves the pump's read, by
// the store's own methods called as a node calls them.
//
//	go test -tags measure -p 1 -run '^TestMeasurePostgresBacklogTable$' -count=1 -v -timeout 180m ./tests/load/
//
// Each arrangement gets a database of its own (autovacuum off on every
// table since before the seed, plantest.NewPlanPool, and ANALYZE after
// it), seeded alike by the store's calls: 1,000 other sessions, each an
// exposed root replying once a round for 20 rounds (MEASURE_BT_OTHERS,
// MEASURE_BT_ROUNDS), each round's replies written undelivered by their
// commits and then marked delivered in bulk by mark_delivered; and the
// subjects, each an exposed root whose replies the pump's way delivers
// turn by turn (its read after the commit, then MarkDelivered of each
// row): q (quiet, 20 replies), u (the outage's, 20 replies), L1a and L1b
// (1,200 replies each, spread over the rounds), L2 (1,200 over the
// rounds, then grown to 12,000). The cells: quiet (q), long 1,200 (L1a;
// L1b for the burst), long 12,000 (L2), and the outage (u, after 50,000
// rows of the other sessions written and left undelivered, 50 a commit).
// The operations of a cell: one reply (a claim, the commit, the pump's
// read, the mark); a turn of 3 sends (a reply, a line and a whisper to a
// participant: three outbox rows, the read, three marks); a burst of 100
// replies in one commit (the read, 100 marks). MEASURE_BT_REPS (50) of
// each, after 5 not timed; each figure the median of the reps (a mark's,
// of every mark). After a cell's ops, the pump's read's kept plan
// (auto_explain on a connection's 21st call) gives the rows its page step
// and its prev read; in the long cells the heal's (100 rows from a cursor
// 1 and 100 behind and from 0) too. The load average is read at each
// cell. MEASURE_BT_ARRANGEMENTS picks arrangements by index (default all:
// as built twice, A with the partial indexes kept, A replacing them, A
// replacing them and B).
func TestMeasurePostgresBacklogTable(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	arrangements := []struct {
		name string
		c    plantest.Candidate
	}{
		{"as built (1)", plantest.Candidate{}},
		{"as built (2)", plantest.Candidate{}},
		{"A, partial indexes kept", plantest.Candidate{Backlog: true}},
		{"A, partial indexes dropped", plantest.Candidate{Backlog: true, DropPartials: true}},
	}
	pick := measureInts(t, "MEASURE_BT_ARRANGEMENTS", []int{0, 1, 2, 3, 4})
	cfg := btConfig{
		others: measureEnv(t, "MEASURE_BT_OTHERS", 1000), rounds: measureEnv(t, "MEASURE_BT_ROUNDS", 20),
		long1: measureEnv(t, "MEASURE_BT_LONG1", 1200), long2: measureEnv(t, "MEASURE_BT_LONG2", 12000),
		outage: measureEnv(t, "MEASURE_BT_OUTAGE", 50000), reps: measureEnv(t, "MEASURE_BT_REPS", 50), warm: 5,
	}
	var rows []btRow
	var sizes []string
	for _, i := range pick {
		a := arrangements[i]
		t.Run(a.name, func(t *testing.T) {
			began := time.Now()
			d := newBTDB(t, url, a.c, cfg)
			t.Logf("MEASURE bt %s: seeded in %s (load %s)", a.name, time.Since(began).Round(time.Second), loadAverage())
			for _, cell := range []struct{ shape, subject, burst string }{
				{"quiet", "q", "q"},
				{fmt.Sprintf("long %d", cfg.long1), "L1a", "L1b"},
			} {
				rows = append(rows, d.cell(t, a.name, cell.shape, cell.subject, cell.burst)...)
			}
			d.grow(t, "L2", cfg.long2)
			rows = append(rows, d.cell(t, a.name, fmt.Sprintf("long %d", cfg.long2), "L2", "L2")...)
			d.outage(t, cfg.outage)
			rows = append(rows, d.cell(t, a.name, fmt.Sprintf("outage (%d undelivered)", cfg.outage), "u", "u")...)
			sizes = append(sizes, fmt.Sprintf("%s: %s", a.name, d.sizes(t)))
			t.Logf("MEASURE bt %s: done in %s", a.name, time.Since(began).Round(time.Second))
		})
	}
	var b strings.Builder
	b.WriteString("| Arrangement | Shape | Operation | Commit | Read | Mark (each) | Marks (the turn's) | WAL bytes a turn | Page step rows read (removed, heap fetches) | Prev rows read | Load |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %d | %s | %s | %s |\n", r.arrangement, r.shape, r.op, ms(r.commit), ms(r.read), ms(r.mark), ms(r.marks), r.wal, r.page, r.prev, r.load)
	}
	t.Logf("MEASURE bt table (median of %d reps after %d):\n%s", cfg.reps, cfg.warm, b.String())
	t.Logf("MEASURE bt sizes at the end:\n%s", strings.Join(sizes, "\n"))
}

type btConfig struct {
	others, rounds, long1, long2, outage, reps, warm int
}

type btRow struct {
	arrangement, shape, op    string
	commit, read, mark, marks time.Duration
	wal                       int64
	page, prev, load          string
}

func ms(d time.Duration) string { return fmt.Sprintf("%.3f", float64(d.Microseconds())/1000) }

// loadAverage is the machine's load average now (sysctl vm.loadavg).
func loadAverage() string {
	out, err := exec.Command("sysctl", "-n", "vm.loadavg").Output()
	if err != nil {
		return "?"
	}
	return strings.Trim(strings.TrimSpace(string(out)), "{} ")
}

type btDB struct {
	pool *pgxpool.Pool
	s    *postgres.CoordinationStore
	c    plantest.Candidate
	cfg  btConfig
	at   time.Time
	mu   sync.Mutex
	n    map[string]int // replies written, per root
}

var btExposed = map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}

func btRoot(sid string) string { return sid + "-root" }

func newBTDB(t *testing.T, url string, c plantest.Candidate, cfg btConfig) *btDB {
	t.Helper()
	ctx := context.Background()
	pool := plantest.NewPlanPool(t, url)
	others := otherIDs(cfg.others)
	d := openBTDB(t, ctx, pool, c, append([]string{"q", "u", "L1a", "L1b", "L2"}, others...), func(d *btDB) {
		for _, sid := range []string{"q", "u"} {
			for range 20 {
				_, err := d.turn(ctx, sid, d.replies(sid, 1), true)
				require.NoError(t, err)
			}
		}
	})
	d.cfg = cfg
	// the rounds: every other root's reply, and the long subjects' share
	share := max(cfg.long1/cfg.rounds, 1)
	for r := 1; r <= cfg.rounds; r++ {
		jobs := append([]string{"L1a", "L1b", "L2"}, others...)
		require.NoError(t, btParallel(jobs, 6, func(sid string) error {
			if strings.HasPrefix(sid, "L") {
				for range share {
					if _, err := d.turn(ctx, sid, d.replies(sid, 1), true); err != nil {
						return err
					}
				}
				return nil
			}
			_, err := d.turn(ctx, sid, d.replies(sid, 1), false)
			return err
		}))
		// the round's replies of the other sessions, delivered in bulk
		plantest.MarkAllDelivered(t, pool, `r.session_id LIKE 'o%'`)
	}
	_, err := pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	return d
}

// openBTDB makes c on pool's database, opens each of sids (an exposed
// root each) through the store, and runs then.
func openBTDB(t *testing.T, ctx context.Context, pool *pgxpool.Pool, c plantest.Candidate, sids []string, then func(d *btDB)) *btDB {
	t.Helper()
	plantest.InstallCandidate(t, pool, c)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	d := &btDB{pool: pool, s: s, c: c, at: coordtest.T0(), n: map[string]int{}}
	require.NoError(t, btParallel(sids, 6, func(sid string) error {
		root := btRoot(sid)
		return s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: d.at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}},
			[]domain.Agent{{ID: root, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), Modules: btExposed,
				MaxLifetimeAt: d.at.Add(24 * time.Hour), CreatedAt: d.at}},
			[]domain.Message{{ID: root + "-boot", SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: d.at, CreatedAt: d.at}}, nil)
	}))
	then(d)
	return d
}

// btParallel runs f over ids with workers goroutines; the first error.
func btParallel(ids []string, workers int, f func(string) error) error {
	var wg sync.WaitGroup
	work := make(chan string)
	errs := make(chan error, len(ids))
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range work {
				if err := f(id); err != nil {
					errs <- fmt.Errorf("%s: %w", id, err)
				}
			}
		}()
	}
	for _, id := range ids {
		work <- id
	}
	close(work)
	wg.Wait()
	close(errs)
	return <-errs
}

// replies is n replies of sid's root, each body distinct.
func (d *btDB) replies(sid string, n int) []domain.Send {
	d.mu.Lock()
	k := d.n[sid]
	d.n[sid] += n
	d.mu.Unlock()
	out := make([]domain.Send, 0, n)
	for i := range n {
		out = append(out, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"%s reply %07d %s"}`, sid, k+i, strings.Repeat("x", 40)))})
	}
	return out
}

// btTimes is one turn's figures.
type btTimes struct {
	commit, read time.Duration
	marks        []time.Duration
	rows         int
}

// turn is one claimed commit of sid's root writing sends; with deliver,
// the pump's way after it: its read of the session (StreamQuery{Session,
// Limit: 500}) and MarkDelivered of each row it gave, each timed.
func (d *btDB) turn(ctx context.Context, sid string, sends []domain.Send, deliver bool) (btTimes, error) {
	var tt btTimes
	root := btRoot(sid)
	c, ok, err := d.s.ClaimAgent(ctx, root, "seed-node", 24*time.Hour, d.at)
	if err != nil {
		return tt, err
	}
	if !ok {
		return tt, fmt.Errorf("claim %s refused", root)
	}
	st := domain.Step{Recorded: []byte(`[{"type":"message","role":"assistant","content":"a turn"}]`), Send: sends, State: []byte(`{}`), Done: true}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	if c.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	t0 := time.Now()
	if err := d.s.CommitStep(ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: "seed-node", Out: st}, d.at); err != nil {
		return tt, err
	}
	tt.commit = time.Since(t0)
	if err := d.s.ReleaseLease(ctx, root, c.Agent.Epoch); err != nil {
		return tt, err
	}
	if !deliver {
		return tt, nil
	}
	t1 := time.Now()
	rows, err := d.s.StreamBacklog(ctx, domain.StreamQuery{Session: sid, Limit: 500})
	if err != nil {
		return tt, err
	}
	tt.read = time.Since(t1)
	tt.rows = len(rows)
	for _, e := range rows {
		t2 := time.Now()
		if err := d.s.MarkDelivered(ctx, e.Binding, e.Pos, d.at); err != nil {
			return tt, err
		}
		tt.marks = append(tt.marks, time.Since(t2))
	}
	return tt, nil
}

// grow adds replies to sid's root, delivered turn by turn, to n in all.
func (d *btDB) grow(t *testing.T, sid string, n int) {
	t.Helper()
	ctx := context.Background()
	began := time.Now()
	for d.n[sid] < n {
		_, err := d.turn(ctx, sid, d.replies(sid, 1), true)
		require.NoError(t, err)
	}
	_, err := d.pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
	t.Logf("MEASURE bt grew %s to %d replies in %s (load %s)", sid, n, time.Since(began).Round(time.Second), loadAverage())
}

// outage writes rows replies of the other sessions, 50 a commit, left
// undelivered.
func (d *btDB) outage(t *testing.T, rows int) {
	t.Helper()
	ctx := context.Background()
	var jobs []string
	for c := 0; c*50 < rows; c++ {
		jobs = append(jobs, fmt.Sprintf("o%04d", c%d.cfg.others))
	}
	// one commit a root at a time: a root's jobs in one worker
	byRoot := map[string]int{}
	for _, j := range jobs {
		byRoot[j]++
	}
	var roots []string
	for r := range byRoot {
		roots = append(roots, r)
	}
	sort.Strings(roots)
	require.NoError(t, btParallel(roots, 6, func(sid string) error {
		for range byRoot[sid] {
			if _, err := d.turn(ctx, sid, d.replies(sid, 50), false); err != nil {
				return err
			}
		}
		return nil
	}))
	var n int
	require.NoError(t, d.pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none'`).Scan(&n))
	require.GreaterOrEqual(t, n, rows)
	_, err := d.pool.Exec(ctx, `ANALYZE`)
	require.NoError(t, err)
}

// cell is a shape's three operations on subject (the burst on burst).
func (d *btDB) cell(t *testing.T, arrangement, shape, subject, burst string) []btRow {
	t.Helper()
	ctx := context.Background()
	var out []btRow
	three := func(sid string) []domain.Send {
		s := d.replies(sid, 1)
		return append(s, domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(`{"n":1}`)},
			domain.Send{To: domain.ToOutside, Type: "whisper", Body: []byte(`{}`), For: domain.ForParticipant("p1")})
	}
	for _, op := range []struct {
		name  string
		sid   string
		sends func(string) []domain.Send
		rows  int
	}{
		{"one reply", subject, func(s string) []domain.Send { return d.replies(s, 1) }, 1},
		{"a turn of 3 sends", subject, three, 3},
		{"a burst of 100 replies", burst, func(s string) []domain.Send { return d.replies(s, 100) }, 100},
	} {
		load := loadAverage()
		histBefore := d.history(t, op.sid)
		for range d.cfg.warm {
			_, err := d.turn(ctx, op.sid, op.sends(op.sid), true)
			require.NoError(t, err)
		}
		walBefore := d.wal(t)
		var commits, reads, marks, turnMarks []time.Duration
		for range d.cfg.reps {
			tt, err := d.turn(ctx, op.sid, op.sends(op.sid), true)
			require.NoError(t, err)
			require.Equal(t, op.rows, tt.rows, "%s %s %s: the pump's read gives the turn's rows", arrangement, shape, op.name)
			commits, reads = append(commits, tt.commit), append(reads, tt.read)
			marks = append(marks, tt.marks...)
			var sum time.Duration
			for _, m := range tt.marks {
				sum += m
			}
			turnMarks = append(turnMarks, sum)
		}
		wal := (d.wal(t) - walBefore) / int64(d.cfg.reps)
		// the read's kept plan, with the turn's rows not yet delivered
		_, err := d.turn(ctx, op.sid, op.sends(op.sid), false)
		require.NoError(t, err)
		call := fmt.Sprintf(`SELECT * FROM stream_backlog('%s', '', 0, false, NULL, 500)`, op.sid)
		plans := keptPlan(t, d.pool, 20, call, "WITH page AS MATERIALIZED", "ORDER BY o.pos DESC LIMIT 64", plantest.PrevLookupMarker)
		page := btPageStep(plans["WITH page AS MATERIALIZED"])
		prev := btPrevRows(plans)
		t.Logf("MEASURE bt plans %s / %s / %s (history %d):\n%s\n----PREV\n%s\n%s", arrangement, shape, op.name, histBefore,
			plans["WITH page AS MATERIALIZED"], plans["ORDER BY o.pos DESC LIMIT 64"], plans[plantest.PrevLookupMarker])
		rows, err := d.s.StreamBacklog(ctx, domain.StreamQuery{Session: op.sid, Limit: 500})
		require.NoError(t, err)
		for _, e := range rows {
			require.NoError(t, d.s.MarkDelivered(ctx, e.Binding, e.Pos, d.at))
		}
		out = append(out, btRow{arrangement: arrangement, shape: fmt.Sprintf("%s (%s, history %d to %d)", shape, op.sid, histBefore, d.history(t, op.sid)), op: op.name,
			commit: median(commits), read: median(reads), mark: median(marks), marks: median(turnMarks), wal: wal, page: page, prev: prev, load: load})
		t.Logf("MEASURE bt %s / %s / %s: commit %s read %s mark %s marks %s wal %d page %s prev %s (load %s)", arrangement, shape, op.name,
			ms(median(commits)), ms(median(reads)), ms(median(marks)), ms(median(turnMarks)), wal, page, prev, load)
	}
	if strings.HasPrefix(shape, "long") {
		out = append(out, d.heal(t, arrangement, shape, subject)...)
	}
	return out
}

// heal is the heal's read in a long cell: 100 rows of the subject's
// stream from cursors 1 and 100 behind its last row and from 0, timed
// (median of reps) with its kept plan's rows.
func (d *btDB) heal(t *testing.T, arrangement, shape, sid string) []btRow {
	t.Helper()
	ctx := context.Background()
	all, err := d.s.StreamBacklog(ctx, domain.StreamQuery{Session: sid, Stream: btRoot(sid), Delivered: true})
	require.NoError(t, err)
	var out []btRow
	for _, cur := range []struct {
		name  string
		after int64
	}{{"1 behind", all[len(all)-2].Pos}, {"100 behind", all[len(all)-101].Pos}, {"from 0", 0}} {
		load := loadAverage()
		q := domain.StreamQuery{Session: sid, Stream: btRoot(sid), After: cur.after, Delivered: true, Limit: 100}
		var reads []time.Duration
		for i := range d.cfg.reps + d.cfg.warm {
			t0 := time.Now()
			_, err := d.s.StreamBacklog(ctx, q)
			require.NoError(t, err)
			if i >= d.cfg.warm {
				reads = append(reads, time.Since(t0))
			}
		}
		call := fmt.Sprintf(`SELECT * FROM stream_backlog('%s', '%s', %d, true, NULL, 100)`, sid, btRoot(sid), cur.after)
		plans := keptPlan(t, d.pool, 20, call, "WITH page AS MATERIALIZED", "ORDER BY o.pos DESC LIMIT 64", plantest.PrevLookupMarker)
		t.Logf("MEASURE bt heal plans %s / %s / %s:\n%s\n----PREV\n%s\n%s", arrangement, shape, cur.name, plans["WITH page AS MATERIALIZED"],
			plans["ORDER BY o.pos DESC LIMIT 64"], plans[plantest.PrevLookupMarker])
		out = append(out, btRow{arrangement: arrangement, shape: shape + " (" + sid + ")", op: "the heal, 100 rows " + cur.name, read: median(reads),
			page: btPageStep(plans["WITH page AS MATERIALIZED"]), prev: btPrevRows(plans), load: load})
	}
	return out
}

// history is sid's root's delivered rows.
func (d *btDB) history(t *testing.T, sid string) int {
	t.Helper()
	var n int
	require.NoError(t, d.pool.QueryRow(context.Background(), `SELECT count(*) FROM outbox_event WHERE agent_id = $1 AND pumped_at IS NOT NULL`, btRoot(sid)).Scan(&n))
	return n
}

// wal is the server's WAL position, in bytes.
func (d *btDB) wal(t *testing.T) int64 {
	t.Helper()
	var n int64
	require.NoError(t, d.pool.QueryRow(context.Background(), `SELECT pg_current_wal_lsn() - '0/0'::pg_lsn`).Scan(&n))
	return n
}

// sizes is the outbox's and the backlog's relations now, and the
// outbox's updates (HOT and not).
func (d *btDB) sizes(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	rows, err := d.pool.Query(ctx, `
		SELECT c.relname, pg_relation_size(c.oid) / current_setting('block_size')::int
		  FROM pg_class c WHERE c.relname IN ('outbox_event', 'outbox_pos_idx', 'outbox_event_pkey', 'outbox_unpumped_pos_idx',
		       'outbox_unpumped_agent_pos_idx', 'outbox_payload_ref_idx', 'outbox_backlog', 'outbox_backlog_pkey', 'outbox_backlog_pos_idx')
		 ORDER BY c.relname`)
	require.NoError(t, err)
	var parts []string
	for rows.Next() {
		var name string
		var blocks int64
		require.NoError(t, rows.Scan(&name, &blocks))
		parts = append(parts, fmt.Sprintf("%s %d", name, blocks))
	}
	require.NoError(t, rows.Err())
	var ins, upd, hot int64
	require.NoError(t, d.pool.QueryRow(ctx, `SELECT n_tup_ins, n_tup_upd, n_tup_hot_upd FROM pg_stat_user_tables WHERE relname = 'outbox_event'`).Scan(&ins, &upd, &hot))
	return fmt.Sprintf("blocks: %s; outbox_event inserts %d, updates %d (HOT %d)", strings.Join(parts, ", "), ins, upd, hot)
}

var (
	btHeapFetchesRe = regexp.MustCompile(`Heap Fetches: ([0-9]+)`)
	btNodeRe        = regexp.MustCompile(`(Seq Scan|Index Scan|Index Scan Backward|Index Only Scan|Index Only Scan Backward|Bitmap Heap Scan|Bitmap Index Scan)(?: using (\S+))? on (outbox_event|outbox_backlog)`)
)

// btReads sums, over every node of plans that reads outbox_event or
// outbox_backlog (a Bitmap Index Scan's rows counted under its heap
// scan's), per table, the rows it gave times its loops, the rows its
// filter removed and its heap fetches, with the paths it used.
func btReads(plans string) string {
	type facts struct{ read, removed, heap int }
	got := map[string]*facts{}
	var by []string
	seen := map[string]bool{}
	lines := strings.Split(plans, "\n")
	for i, l := range lines {
		m := btNodeRe.FindStringSubmatch(l)
		if m == nil || m[1] == "Bitmap Index Scan" {
			continue
		}
		name := m[1]
		if m[2] != "" {
			name += " " + m[2]
		} else {
			name += " " + m[3]
		}
		if !seen[name] {
			seen[name] = true
			by = append(by, name)
		}
		f := got[m[3]]
		if f == nil {
			f = &facts{}
			got[m[3]] = f
		}
		loops := 1
		if r := pgRowsRe.FindStringSubmatch(l); r != nil {
			n, _ := strconv.Atoi(r[1])
			loops, _ = strconv.Atoi(r[2])
			f.read += n * loops
		}
		for _, n := range lines[i+1 : min(i+8, len(lines))] {
			if strings.Contains(n, "->") {
				break
			}
			if r := pgRemovedRe.FindStringSubmatch(n); r != nil {
				k, _ := strconv.Atoi(r[1])
				f.removed += k * loops
			}
			if r := btHeapFetchesRe.FindStringSubmatch(n); r != nil {
				k, _ := strconv.Atoi(r[1])
				f.heap += k
			}
		}
	}
	if len(by) == 0 {
		return "none"
	}
	var parts []string
	for _, tb := range []string{"outbox_event", "outbox_backlog"} {
		if f := got[tb]; f != nil {
			parts = append(parts, fmt.Sprintf("%s %d (removed %d, heap fetches %d)", tb, f.read, f.removed, f.heap))
		}
	}
	return strings.Join(parts, "; ") + " by " + strings.Join(by, ", ")
}

// btPageStep is the page step's reads (the CTE page of the read's main
// statement).
func btPageStep(plan string) string {
	i := strings.Index(plan, "CTE page")
	if i < 0 {
		return "?"
	}
	p := plan[i:]
	if j := strings.Index(p, "CTE bounds"); j >= 0 {
		p = p[:j]
	}
	return btReads(p)
}

// btPrevRows is what the read's prev statements read: the search's, or
// B's keyed rows.
func btPrevRows(plans map[string]string) string {
	return btReads(plans["ORDER BY o.pos DESC LIMIT 64"] + "\n" + plans[plantest.PrevLookupMarker])
}

// TestMeasurePostgresBacklogWriteInterleaved is the write's cost with the
// machine's load taken out of the comparison: the databases of every
// arrangement (as built twice, A with the partial indexes kept, A
// replacing them, A replacing them and B) open at once, each seeded alike
// (100 other sessions of 20 replies delivered in bulk, the subject q with
// 20 delivered turn by turn), then MEASURE_BT_IREPS (300) rounds, each a
// turn of one reply on every database in turn (the order rotated each
// round), then MEASURE_BT_IBURSTS (50) rounds of a burst of 100: so every
// arrangement's turn n runs within a few milliseconds of every other's.
// Each figure is the median of its turns; the two as-built databases give
// the spread.
func TestMeasurePostgresBacklogWriteInterleaved(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	reps := measureEnv(t, "MEASURE_BT_IREPS", 300)
	bursts := measureEnv(t, "MEASURE_BT_IBURSTS", 50)
	arrangements := []struct {
		name string
		c    plantest.Candidate
	}{
		{"as built (1)", plantest.Candidate{}},
		{"as built (2)", plantest.Candidate{}},
		{"A, partial indexes kept", plantest.Candidate{Backlog: true}},
		{"A, partial indexes dropped", plantest.Candidate{Backlog: true, DropPartials: true}},
	}
	var dbs []*btDB
	others := otherIDs(100)
	for _, a := range arrangements {
		pool := plantest.NewPlanPool(t, url)
		d := openBTDB(t, ctx, pool, a.c, append([]string{"q"}, others...), func(d *btDB) {
			for range 20 {
				_, err := d.turn(ctx, "q", d.replies("q", 1), true)
				require.NoError(t, err)
			}
			for range 20 {
				require.NoError(t, btParallel(others, 6, func(sid string) error {
					_, err := d.turn(ctx, sid, d.replies(sid, 1), false)
					return err
				}))
				plantest.MarkAllDelivered(t, pool, `r.session_id LIKE 'o%'`)
			}
		})
		_, err := pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
		dbs = append(dbs, d)
	}
	type figures struct{ commit, read, mark, marks []time.Duration }
	run := func(name string, n, rows int) string {
		load := loadAverage()
		got := make([]figures, len(dbs))
		for r := range n + 5 {
			for k := range dbs {
				i := (k + r) % len(dbs)
				d := dbs[i]
				tt, err := d.turn(ctx, "q", d.replies("q", rows), true)
				require.NoError(t, err)
				require.Equal(t, rows, tt.rows)
				if r < 5 {
					continue // warm-up
				}
				var sum time.Duration
				for _, m := range tt.marks {
					sum += m
				}
				f := &got[i]
				f.commit, f.read, f.marks = append(f.commit, tt.commit), append(f.read, tt.read), append(f.marks, sum)
				f.mark = append(f.mark, tt.marks...)
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s (%d rounds after 5, load at the start %s, at the end %s):\n| Arrangement | Commit | Read | Mark (each) | Marks (the turn's) | Commit + marks |\n|---|---|---|---|---|---|\n", name, n, load, loadAverage())
		for i, a := range arrangements {
			f := got[i]
			var both []time.Duration
			for j := range f.commit {
				both = append(both, f.commit[j]+f.marks[j])
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n", a.name, ms(median(f.commit)), ms(median(f.read)), ms(median(f.mark)), ms(median(f.marks)), ms(median(both)))
		}
		return b.String()
	}
	one := run("one reply", reps, 1)
	burst := run("a burst of 100 replies", bursts, 100)
	var sizes []string
	for i, d := range dbs {
		sizes = append(sizes, arrangements[i].name+": "+d.sizes(t))
	}
	t.Logf("MEASURE bt interleaved:\n%s\n%s\n%s", one, burst, strings.Join(sizes, "\n"))
}
