//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/usecase"
)

// A typed stream binding's read (docs/tasks.md ST-13, the report
// docs/2026-11-15-report-typed-stream-read.md): StreamBacklog of the
// pump's read (the session, a limit of 500, undelivered rows) and of a
// heal's (the session, the root's stream, delivered rows too, from a
// cursor, a limit of 100), on a session with the history of delivered
// rows named, untyped and then with a stream binding that names a type,
// on Postgres, SQLite and memory. The seed is the plan test's
// (store/postgres/plans/streams/prev_row_plan_test.go prevSeed): 20 other
// sessions of 20 delivered replies, "mine", an exposed root with its
// history delivered row by row through the store's own calls (a commit of
// 50 sends, its backlog read and each row marked), then a tail of 30
// "line" rows not yet delivered (the plan test's: and, every tenth, a
// whisper to each of two participants), then the typed binding, "a-typed"
// naming "line", made after the rows through EnsureRootInstance. The
// history's rows are kind "line" (the typed binding's) at the positions
// whose index divides by the period (period 1: every row; 0: none) and
// "reply" otherwise.
//
//	go test -tags measure -run '^TestMeasureTypedRead$/^postgres$/^12000$/^10$/^lines$' -count=1 -v -timeout 9m ./tests/load/
//
// The subtests are named "<store>/<history>/<period>/<tail>"; run one at
// a time (the pattern's levels are the name's: '^postgres$/^12000$/^10$/^lines$') so a run ends
// in a few minutes. MEASURE_READS (default 50) timed reads of
// each read after MEASURE_WARMUP (default 3) that are not timed; the
// table gives their median. MEASURE_CAPTURE=1 (default on for Postgres)
// takes one auto_explain capture of each typed read, apart from the
// timing. The tests assert nothing about the values; they check the typed
// read returns the rows the untyped one does where the rows are the same.

type typedCell struct {
	store    string
	history  int
	period   int  // a history row is "line" when its index divides by period (0: never)
	whispers bool // the tail is the plan test's (lines and whispers), else 30 lines
}

func (c typedCell) name() string {
	tail := "lines"
	if c.whispers {
		tail = "lines+whispers"
	}
	return fmt.Sprintf("%s/%d/%d/%s", c.store, c.history, c.period, tail)
}

func typedCells() []typedCell {
	var out []typedCell
	for _, st := range []string{"postgres", "sqlite", "memory"} {
		for _, h := range []int{1200, 12000} {
			out = append(out, typedCell{st, h, 0, true}) // the plan test's shape
		}
	}
	for _, p := range []int{1, 10, 1000, 0} {
		out = append(out, typedCell{"postgres", 12000, p, false})
	}
	return out
}

const typedSession, typedRoot = "mine", "mine-root"

func uptimeLine() string {
	b, err := exec.Command("uptime").Output()
	if err != nil {
		return "?"
	}
	return strings.TrimSpace(string(b))
}

// typedCommit is one claimed step of agent id writing sends.
func typedCommit(t *testing.T, s domain.CoordinationStore, id string, sends ...domain.Send) {
	t.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	c, ok, err := s.ClaimAgent(ctx, id, "n", time.Hour, at)
	require.NoError(t, err)
	require.True(t, ok)
	st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	if c.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
	require.NoError(t, s.ReleaseLease(ctx, id, c.Agent.Epoch))
}

func typedDeliver(t *testing.T, s domain.CoordinationStore, session string) {
	t.Helper()
	ctx := context.Background()
	rows, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: session})
	require.NoError(t, err)
	for _, e := range rows {
		require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, coordtest.T0()))
	}
}

func typedExposedRoot(t *testing.T, s domain.CoordinationStore, id string) {
	t.Helper()
	at := coordtest.T0()
	root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	require.NoError(t, s.CreateSession(context.Background(), domain.Session{ID: id, EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{root},
		[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
}

func typedSend(kind string, i int) domain.Send {
	return domain.Send{To: domain.ToOutside, Type: kind, Body: []byte(fmt.Sprintf(`{"n":%d,"text":"a reply"}`, i))}
}

// typedSeed makes the cell's session on s: untyped, its history delivered.
func typedSeed(t *testing.T, s domain.CoordinationStore, c typedCell) {
	t.Helper()
	for i := range 20 {
		id := fmt.Sprintf("other-%d", i)
		typedExposedRoot(t, s, id)
		for range 20 {
			typedCommit(t, s, id+"-root", typedSend("reply", 0))
			typedDeliver(t, s, id)
		}
	}
	typedExposedRoot(t, s, typedSession)
	const perCommit = 50
	for done := 0; done < c.history; done += perCommit {
		var sends []domain.Send
		for i := done; i < min(done+perCommit, c.history); i++ {
			kind := "reply"
			if c.period > 0 && i%c.period == 0 {
				kind = "line"
			}
			sends = append(sends, typedSend(kind, i))
		}
		typedCommit(t, s, typedRoot, sends...)
		typedDeliver(t, s, typedSession)
	}
	var tail []domain.Send
	for i := 1; i <= 30; i++ {
		tail = append(tail, typedSend("line", c.history+i))
		if c.whispers && i%10 == 0 {
			for _, p := range []string{"p1", "p2"} {
				tail = append(tail, domain.Send{To: domain.ToOutside, Type: "whisper", Body: []byte(`{}`), For: domain.ForParticipant(p)})
			}
		}
	}
	typedCommit(t, s, typedRoot, tail...)
}

// typedBind makes the instance "inst" of "mine", with the typed binding
// when typed (made after the rows, as the plan test does).
func typedBind(t *testing.T, s domain.CoordinationStore, typed bool) {
	t.Helper()
	at := coordtest.T0()
	inst := domain.Agent{ID: "mine-inst", SessionID: typedSession, DefinitionURN: "seed:inst:1", Name: domain.InstanceName("inst", "k"), InstanceKey: "k",
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, Status: domain.AgentInitializing, State: []byte(`{}`),
		MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	ri := domain.RootInstance{Agent: inst, Definition: "inst",
		Boot: domain.Message{ID: "mine-inst-boot", SessionID: typedSession, ToAgent: inst.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}
	if typed {
		ri.Bindings = []domain.Binding{{ID: "a-typed", Session: typedSession, Source: domain.BindingSource{Kind: domain.BindActor, Actor: typedRoot}, Types: []string{"line"},
			Target: domain.BindingTarget{Stream: typedRoot}, Made: domain.MadeByDefinition}}
	}
	_, _, err := s.EnsureRootInstance(context.Background(), ri, at)
	require.NoError(t, err)
}

// typedReads times the cell's three reads, one call each time.
type typedRead struct {
	name string
	q    domain.StreamQuery
}

func typedReadsOf(t *testing.T, s domain.CoordinationStore) []typedRead {
	t.Helper()
	ctx := context.Background()
	all, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: typedSession, Stream: typedRoot, Delivered: true})
	require.NoError(t, err)
	require.Greater(t, len(all), 200)
	return []typedRead{
		{"pump", domain.StreamQuery{Session: typedSession, Limit: 500}},
		{"heal, mid-history cursor", domain.StreamQuery{Session: typedSession, Stream: typedRoot, After: all[len(all)/2].Pos, Delivered: true, Limit: 100}},
		{"heal, 100 rows behind the end", domain.StreamQuery{Session: typedSession, Stream: typedRoot, After: all[len(all)-101].Pos, Delivered: true, Limit: 100}},
	}
}

// typedTimes is the median, minimum and maximum of reads timed calls.
func typedTimes(t *testing.T, s domain.CoordinationStore, q domain.StreamQuery, warmup, reads int) (med, lo, hi time.Duration, rows int) {
	t.Helper()
	ctx := context.Background()
	for range warmup {
		_, err := s.StreamBacklog(ctx, q)
		require.NoError(t, err)
	}
	var ds []time.Duration
	for range reads {
		began := time.Now()
		got, err := s.StreamBacklog(ctx, q)
		ds = append(ds, time.Since(began))
		require.NoError(t, err)
		rows = len(got)
	}
	slices.Sort(ds)
	return ds[len(ds)/2], ds[0], ds[len(ds)-1], rows
}

func TestMeasureTypedRead(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 50)
	warmup := measureEnv(t, "MEASURE_WARMUP", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var table strings.Builder
	for _, c := range typedCells() {
		t.Run(c.name(), func(t *testing.T) {
			var s domain.CoordinationStore
			var pool *pgxpool.Pool
			switch c.store {
			case "postgres":
				pool = integtest.NewPool(t, url)
				cs, err := postgres.NewCoordinationStore(context.Background(), pool)
				require.NoError(t, err)
				s = cs
			case "sqlite":
				s = arbortest.OpenSQLite(t, "")
			default:
				s = memory.NewCoordinationStore()
			}
			began := time.Now()
			typedSeed(t, s, c)
			if pool != nil {
				_, err := pool.Exec(context.Background(), `ANALYZE`)
				require.NoError(t, err)
			}
			t.Logf("MEASURE typed read seeded %s in %s; %s", c.name(), time.Since(began).Round(time.Second), uptimeLine())
			var untypedRows map[string][]domain.StreamEntry
			for _, typed := range []bool{false, true} {
				if typed {
					typedBind(t, s, true)
				} else {
					untypedRows = map[string][]domain.StreamEntry{}
				}
				for _, r := range typedReadsOf(t, s) {
					med, lo, hi, n := typedTimes(t, s, r.q, warmup, reads)
					got, err := s.StreamBacklog(context.Background(), r.q)
					require.NoError(t, err)
					if !typed {
						untypedRows[r.name] = got
					} else {
						// the typed read returns the same rows, binding and prev aside
						require.Len(t, got, len(untypedRows[r.name]))
					}
					label := map[bool]string{false: "untyped", true: "typed"}[typed]
					line := fmt.Sprintf("| %s | %s | %s | %d | %.1f ms | %.1f ms | %.1f ms |", c.name(), label, r.name, n,
						float64(med.Microseconds())/1000, float64(lo.Microseconds())/1000, float64(hi.Microseconds())/1000)
					t.Logf("MEASURE typed read %s", line)
					fmt.Fprintln(&table, line)
					if typed && pool != nil && os.Getenv("MEASURE_CAPTURE") != "0" {
						typedCapture(t, pool, r)
					}
				}
			}
		})
	}
	t.Logf("MEASURE typed read (median of %d timed reads after %d, min, max):\n| Cell | Binding | Read | Rows | Median | Min | Max |\n|---|---|---|---|---|---|---|\n%s",
		reads, warmup, table.String())
}

// typedCapture is one auto_explain capture of the read on a connection
// that made three calls first, its statements told apart and summed.
func typedCapture(t *testing.T, pool *pgxpool.Pool, r typedRead) {
	t.Helper()
	ctx := context.Background()
	var notices []string
	cfg := pool.Config().ConnConfig.Copy()
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { notices = append(notices, n.Message) }
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer conn.Close(ctx)
	q := r.q
	call := fmt.Sprintf(`SELECT * FROM stream_backlog('%s', '%s', %d, %t, NULL, %d)`, q.Session, q.Stream, q.After, q.Delivered, q.Limit)
	run := func() {
		rows, err := conn.Query(ctx, call)
		require.NoError(t, err)
		for rows.Next() {
		}
		require.NoError(t, rows.Err())
		rows.Close()
	}
	for range 3 {
		run()
	}
	for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_analyze = on`,
		`SET auto_explain.log_buffers = on`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`} {
		_, err := conn.Exec(ctx, set)
		require.NoError(t, err)
	}
	notices = nil
	run()
	type agg struct {
		n, read, hit, rowsOutbox int
		ms                       float64
	}
	classes := map[string]*agg{}
	order := []string{}
	classify := func(n string) string {
		switch {
		case strings.Contains(n, "WITH page AS MATERIALIZED"):
			return "the page statement (its own plan; its time holds the prev's)"
		case strings.Contains(n, "ORDER BY o.pos DESC LIMIT 64"):
			return "prev search: one chunk of 64 rows of an actor's outbox"
		case strings.Contains(n, "outbox_read r WHERE r.pos") && strings.Contains(n, "_binding_types"):
			return "prev search: a row's binding choice (and its body)"
		case strings.Contains(n, "_binding_types") && strings.Contains(n, "p_b.id"):
			return "prev search: a row's binding choice (and its body)"
		case strings.Contains(n, "cardinality(b.types) > 0"):
			return "is the session typed (the EXISTS)"
		case strings.Contains(n, "prev_pos") || strings.Contains(n, "out_pos"):
			return "untyped prev: the row's prev_pos lookup"
		case strings.Contains(n, "p_b.source_kind = 'session'"):
			return "_binding_depth (the carrying test, per binding and actor)"
		case strings.Contains(n, "_stream_backlog_session(") || strings.Contains(n, "_stream_backlog_stream("):
			return "the dispatcher's nested call of the page's function"
		case strings.Contains(n, "FROM agent pa"):
			return "the actors a binding can carry"
		case strings.Contains(n, "stream_backlog("):
			return "the call"
		default:
			return "other: " + firstQueryLine(n)
		}
	}
	for _, n := range notices {
		k := classify(n)
		a := classes[k]
		if a == nil {
			a = &agg{}
			classes[k] = a
			order = append(order, k)
		}
		a.n++
		if m := pgDurationRe.FindStringSubmatch(n); m != nil {
			f, _ := strconv.ParseFloat(m[1], 64)
			a.ms += f
		}
		if m := pgTopBuffersRe.FindStringSubmatch(n); m != nil {
			a.hit += atoiOr(m[1])
			a.read += atoiOr(m[2])
		}
		for _, l := range strings.Split(n, "\n") {
			if strings.Contains(l, " on outbox_event ") || strings.Contains(l, " on outbox_read ") {
				if m := pgRowsRe.FindStringSubmatch(l); m != nil {
					a.rowsOutbox += atoiOr(m[1]) * atoiOr(m[2])
				}
			}
		}
	}
	var b strings.Builder
	for _, k := range order {
		a := classes[k]
		fmt.Fprintf(&b, "| %s | %d | %.1f | %d | %d | %d |\n", k, a.n, a.ms, a.hit, a.read, a.rowsOutbox)
	}
	t.Logf("MEASURE typed capture %s (auto_explain, nested statements, one call; the durations are under the capture)\n| Statement | Executions | Sum of durations ms | Shared hit | Shared read | Outbox rows read |\n|---|---|---|---|---|---|\n%s", r.name, b.String())
	if os.Getenv("MEASURE_DUMP") != "" {
		seen := map[string]bool{}
		for _, n := range notices {
			h := firstQueryLine(n)
			if !seen[h] {
				seen[h] = true
				t.Logf("MEASURE dump: %s\n%s", h, n)
			}
		}
	}
}

func atoiOr(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func firstQueryLine(n string) string {
	i := strings.Index(n, "Query Text:")
	if i < 0 {
		return "?"
	}
	l := strings.SplitN(n[i:], "\n", 2)[0]
	if len(l) > 110 {
		l = l[:110]
	}
	return l
}

var (
	pgDurationRe   = regexp.MustCompile(`duration: ([0-9.]+) ms`)
	pgTopBuffersRe = regexp.MustCompile(`(?m)^\s*Buffers: shared hit=([0-9]+)(?: read=([0-9]+))?`)
)

var _ = usecase.TailHealPage

// typedSearchOneStatement is _stream_prev_search with the binding choice
// of each row made inside one statement a chunk (the backward walk of an
// actor's rows, the first row the binding carries) in place of one
// statement run a row from the loop (the candidate measured, not built: the
// report's (e)).
const typedSearchOneStatement = `
CREATE OR REPLACE FUNCTION _stream_prev_search(p_b binding, p_pos bigint)
RETURNS bigint LANGUAGE plpgsql STABLE
SET enable_seqscan = off
AS $$
DECLARE
    v_best   bigint := 0;
    v_agent  agent;
    v_found  bigint;
    v_bodies boolean := EXISTS (SELECT 1 FROM binding b WHERE b.session_id = p_b.session_id AND b.target_stream <> ''
                                                        AND cardinality(b.types) > 0);
BEGIN
    FOR v_agent IN SELECT pa.* FROM agent pa
                    WHERE pa.session_id = p_b.session_id AND _binding_depth(p_b, pa) IS NOT NULL
                    ORDER BY pa.id LOOP
        SELECT o.pos INTO v_found FROM outbox_event o
         WHERE o.agent_id = v_agent.id
           AND (o.agent_id, o.pos) < (v_agent.id, p_pos)
           AND (o.agent_id, o.pos) > (v_agent.id, v_best)
           AND o.for_whom <> '@none'
           AND (SELECT b.id FROM binding b
                 WHERE b.session_id = v_agent.session_id AND b.target_stream <> ''
                   AND _binding_types(b, 'outbox', o.kind, CASE WHEN v_bodies THEN (SELECT r.payload FROM outbox_read r WHERE r.pos = o.pos) END)
                   AND _binding_depth(b, v_agent) IS NOT NULL
                 ORDER BY b.id LIMIT 1) = p_b.id
         ORDER BY o.pos DESC LIMIT 1;
        IF v_found IS NOT NULL THEN
            v_best := v_found;
        END IF;
    END LOOP;
    RETURN v_best;
END;
$$;`

// TestMeasureTypedReadSearchOneStatement times the typed pump's read as
// built and with typedSearchOneStatement, on the cells whose prev search
// walks 12,000, 1,000 and 10 rows, and checks that the rows (their prev
// among them) are the same.
func TestMeasureTypedReadSearchOneStatement(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 50)
	warmup := measureEnv(t, "MEASURE_WARMUP", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	for _, c := range []typedCell{{"postgres", 12000, 0, true}, {"postgres", 12000, 1000, false}, {"postgres", 12000, 10, false}} {
		t.Run(c.name(), func(t *testing.T) {
			ctx := context.Background()
			pool := integtest.NewPool(t, url)
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			typedSeed(t, s, c)
			typedBind(t, s, true)
			_, err = pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			var built string
			require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_functiondef('_stream_prev_search'::regproc)`).Scan(&built))
			for _, r := range typedReadsOf(t, s) {
				_, err = pool.Exec(ctx, built)
				require.NoError(t, err)
				pool.Reset()
				want, err := s.StreamBacklog(ctx, r.q)
				require.NoError(t, err)
				med, _, _, _ := typedTimes(t, s, r.q, warmup, reads)
				_, err = pool.Exec(ctx, typedSearchOneStatement)
				require.NoError(t, err)
				pool.Reset()
				got, err := s.StreamBacklog(ctx, r.q)
				require.NoError(t, err)
				require.Equal(t, want, got, "the candidate returns the rows as built")
				cmed, _, _, _ := typedTimes(t, s, r.q, warmup, reads)
				t.Logf("MEASURE typed search candidate | %s | %s | as built %.1f ms | one statement a chunk %.1f ms | %s", c.name(), r.name,
					float64(med.Microseconds())/1000, float64(cmed.Microseconds())/1000, uptimeLine())
			}
		})
	}
}
