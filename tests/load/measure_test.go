//go:build measure

package load_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// The measured table of docs/read-write.md §4.6: what a step's commit
// waits for the SQLite store's mutex with zero, one and four ledger
// followers of one session, at 1,000 and at 9,000 ledger positions, read
// from the store's own counters (sqlite.Contention) with the wall clock.
// It asserts nothing about the values; it prints one line per run and the
// table. Not part of any suite (build tag measure):
//
//	go test -tags measure -run '^TestMeasureCommitWaitBesideLedgerFollowers$' -count=1 -v -timeout 30m ./tests/load/
//
// MEASURE_RUNS (default 3) repeats each cell; MEASURE_COMMITS (default
// 200) is the commits each run measures.

const (
	measureSession = "m-s0" // coordtest.SeedConversations' first session of prefix "m"
	measureRoot    = measureSession + "-root"
	measurePace    = 10 * time.Millisecond // between two measured commits
)

func TestMeasureCommitWaitBesideLedgerFollowers(t *testing.T) {
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	commits := measureEnv(t, "MEASURE_COMMITS", 200)
	type cell struct{ positions, followers int }
	var cells []cell
	for _, p := range []int{1000, 9000} {
		for _, f := range []int{0, 1, 4} {
			cells = append(cells, cell{p, f})
		}
	}
	results := map[cell][]measured{}
	for _, c := range cells {
		for run := 1; run <= runs; run++ {
			t.Run(fmt.Sprintf("positions=%d/followers=%d/run=%d", c.positions, c.followers, run), func(t *testing.T) {
				m := measureCell(t, c.positions, c.followers, commits)
				results[c] = append(results[c], m)
				t.Logf("MEASURE positions=%d (head %d at the start, %d at the end) followers=%d run=%d commits=%d mean_wait=%s max_wait=%s mean_work=%s follower_reads=%d snapshots=%d mean_snapshot_work=%s over %s",
					c.positions, m.headBefore, m.headAfter, c.followers, run, m.commits, m.meanWait(), m.maxWait, m.meanWork(), m.reads, m.snapshots, m.meanSnapshot(), m.span.Round(time.Millisecond))
			})
		}
	}
	var b strings.Builder
	b.WriteString("| Ledger positions | Followers | Commit: mean wait on the mutex (median of runs) | Commit: largest wait | Commit: mean work (median of runs) | A follower's read at the tip: mean work (median of runs) |\n|---|---|---|---|---|---|\n")
	for _, c := range cells {
		rs := results[c]
		if len(rs) == 0 {
			continue
		}
		var waits, works, snaps []time.Duration
		var largest time.Duration
		for _, m := range rs {
			waits, works, snaps = append(waits, m.meanWait()), append(works, m.meanWork()), append(snaps, m.meanSnapshot())
			largest = max(largest, m.maxWait)
		}
		snap := "none"
		if c.followers > 0 {
			snap = median(snaps).String()
		}
		fmt.Fprintf(&b, "| %d | %d | %s | %s | %s | %s |\n", c.positions, c.followers, median(waits), largest, median(works), snap)
	}
	t.Logf("MEASURE table (%d runs of %d commits a cell, a commit every %s):\n%s", runs, commits, measurePace, b.String())
}

// measured is one run's growth of CommitStep's counters, and of
// SessionSnapshot's (the follows' reads at the tip; the node's own
// snapshots too, when it makes any).
type measured struct {
	commits               int64
	wait, maxWait, work   time.Duration
	snapshots             int64
	snapshotWork          time.Duration
	headBefore, headAfter int64
	reads                 int64 // the follows' reads during the commits
	span                  time.Duration
}

func (m measured) meanSnapshot() time.Duration {
	return time.Duration(int64(m.snapshotWork) / max(m.snapshots, 1))
}

func (m measured) meanWait() time.Duration { return time.Duration(int64(m.wait) / max(m.commits, 1)) }
func (m measured) meanWork() time.Duration { return time.Duration(int64(m.work) / max(m.commits, 1)) }

// measureCell is one run: a session filled to about positions, a node
// booted on it, followers ledger follows opened over HTTP and caught up to
// the tip, then commits commits of the root, one every measurePace, while
// they follow.
func measureCell(t *testing.T, positions, followers, commits int) measured {
	t.Helper()
	path := filepath.Join(t.TempDir(), "arbor.db")
	seedMeasureSession(t, path, positions)

	// the store the node runs on, measuring by the wall clock; nothing has
	// waited on it yet, so its maxima are this run's
	coord := arbortest.OpenSQLite(t, path)
	// the node's clock stands at the seed's origin, so the seeded actors'
	// lifetimes and the leases below are current by it: its sweep closes
	// nothing and its claims find nothing to take
	n := arbortest.New(t, arbortest.WithStart(coordtest.T0()), arbortest.WithResponder(func(model.Request) scripted.Reply { return scripted.Text("unused") }),
		arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), func(context.Context) error { return coord.Close() })))
	ctx := context.Background()
	head := headOf(t, coord)

	ops := n.Identity("ops", domain.AudienceEmployee)
	var wg sync.WaitGroup
	followCtx, stop := context.WithCancel(ctx)
	for range followers {
		req, err := http.NewRequestWithContext(followCtx, http.MethodGet, n.URL()+"/v1/apps/seed/sessions/"+measureSession+"/ledger?follow=true", nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+ops.Token)
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, res.StatusCode)
		wg.Add(1)
		go func() { // a follower that reads everything it is sent
			defer wg.Done()
			defer res.Body.Close()
			sc := bufio.NewScanner(res.Body)
			sc.Buffer(make([]byte, 1<<20), 1<<24)
			for sc.Scan() {
			}
		}()
	}
	t.Cleanup(func() { stop(); wg.Wait() })
	// each follow pages from the start; the commits begin once every one
	// has caught up to the tip (its cursor at the head)
	atTip(t, n, followers, head)

	start := coord.Contention()
	before, snapBefore := methodOf(start, "CommitStep"), methodOf(start, "SessionSnapshot")
	readsBefore := followReads(n)
	began := time.Now()
	pace := time.NewTicker(measurePace)
	defer pace.Stop()
	at := coordtest.T0()
	for i := range commits {
		<-pace.C
		at = at.Add(time.Millisecond)
		c, ok, err := coord.ClaimAgent(ctx, measureRoot, "measure-node", 24*time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, coord.CommitStep(ctx, domain.StepCommit{AgentID: measureRoot, Epoch: c.Agent.Epoch, Step: 1, Node: "measure-node", Out: domain.Step{
			Recorded: []byte(`[{"type":"message","role":"assistant","content":"measured ` + strconv.Itoa(i) + `"}]`),
			Send:     []domain.Send{{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"a reply"}`)}},
			State:    []byte(`{"measured":` + strconv.Itoa(i) + `}`), Done: true,
		}}, at))
	}
	span := time.Since(began)
	all := coord.Contention()
	after, snapAfter := methodOf(all, "CommitStep"), methodOf(all, "SessionSnapshot")
	for _, m := range all.Methods {
		t.Logf("  since the store opened: %s calls=%d mutex_wait=%s max_mutex_wait=%s work=%s max_work=%s", m.Method, m.Calls, m.MutexWait, m.MaxMutexWait, m.Work, m.MaxWork)
	}
	return measured{
		commits: after.Calls - before.Calls, wait: after.MutexWait - before.MutexWait, maxWait: after.MaxMutexWait, work: after.Work - before.Work,
		snapshots: snapAfter.Calls - snapBefore.Calls, snapshotWork: snapAfter.Work - snapBefore.Work,
		headBefore: head, headAfter: headOf(t, coord), reads: followReads(n) - readsBefore, span: span,
	}
}

// seedMeasureSession fills one session at path to about positions with
// real steps through the store (coordtest.SeedConversations: two actors,
// nine positions a turn), then has each actor take what is still due
// with nothing more sent, so the node booted on the file finds no work
// and commits nothing; the store is closed again, and what it measured
// with it (the run's store is opened afresh).
func seedMeasureSession(t *testing.T, path string, positions int) {
	t.Helper()
	ctx := context.Background()
	s := arbortest.OpenSQLite(t, path)
	coordtest.SeedConversations(t, s, "m", 1, positions/9)
	at := coordtest.T0()
	for _, id := range []string{measureRoot, measureSession + "-peer"} {
		c, ok, err := s.ClaimAgent(ctx, id, "seed-node", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		var consumed []int64
		for _, m := range c.Due {
			consumed = append(consumed, m.Seq)
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: "seed-node",
			Out: domain.Step{Recorded: []byte(`[]`), Consumed: consumed, Done: true}}, at))
	}
	require.NoError(t, s.Close())
}

// headOf is the session's last ledger position.
func headOf(t *testing.T, s *sqlite.Store) int64 {
	t.Helper()
	rows, err := s.LedgerSince(context.Background(), measureSession, 0, 0)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	return rows[len(rows)-1].Pos
}

// atTip waits until followers ledger follows of the session are open on n
// and each one's cursor has reached head, re-checking every 10ms; an hour
// guards against a hang.
func atTip(t *testing.T, n *arbortest.Node, followers int, head int64) {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	guard := time.After(time.Hour)
	for {
		open := n.App.Follows.Of(measureSession)
		caught := 0
		for _, f := range open {
			if p, err := strconv.ParseInt(f.Cursor, 10, 64); err == nil && p >= head {
				caught++
			}
		}
		if len(open) == followers && caught == followers {
			return
		}
		select {
		case <-tick.C:
		case <-guard:
			t.Fatalf("the follows never reached the tip: %+v", open)
		}
	}
}

// followReads is the reads the session's follows have made in all.
func followReads(n *arbortest.Node) int64 {
	var total int64
	for _, f := range n.App.Follows.Of(measureSession) {
		total += f.Reads
	}
	return total
}

func methodOf(c sqlite.Contention, method string) sqlite.MethodCalls {
	for _, m := range c.Methods {
		if m.Method == method {
			return m
		}
	}
	return sqlite.MethodCalls{}
}

func median(ds []time.Duration) time.Duration {
	s := slices.Clone(ds)
	slices.Sort(s)
	return s[len(s)/2]
}

func measureEnv(t *testing.T, name string, def int) int {
	t.Helper()
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	require.NoError(t, err, name)
	return n
}

// The backlog read of docs/read-write.md §4.6's second table: one
// StreamBacklog of one session as the pump asks it after every commit
// that wrote for the outside (runtime/pump.go: StreamQuery{Session,
// Limit: 500}), on a session whose root is exposed (its stream binding
// made by the store), at 1,000 and at 9,000 ledger positions, in four
// shapes:
//
//   - none: the root replies to the outside every turn and every reply is
//     delivered (the read after a commit that sent nothing outside: the
//     pump's own read finds nothing);
//   - one: as none, the last reply just written and not delivered (the
//     common case: its prev is the turn before's reply);
//   - far: one reply, delivered, at the session's start, then turns that
//     send nothing outside, then one reply not delivered (its prev far
//     back, among positions that are messages, events and steps);
//   - among: as far, with an outbox row that is not the stream's (a send
//     to the outside addressed to no one) in every turn between (the
//     longest backward search for the row's prev);
//   - first: the stream's first row, not delivered, nothing before it
//     (the search down to position zero);
//   - unbound: the root is not exposed (no stream binding), so its reply
//     every turn is a row no stream carries, never delivered, read again
//     by every backlog read (docs/read-write.md §9, question 4): the shape
//     coordtest.SeedConversations writes;
//   - burst: as none, then one commit that writes 120 lines and, every
//     tenth, a whisper to each of two participants (144 rows, none
//     delivered: the shape of tests/scenarios' OutboxRebuild).
//
// Read from the store's own counters (sqlite.Contention) with the wall
// clock, through arbortest.OpenSQLite; no node runs. It asserts nothing
// about the values; it prints one line per cell and the table:
//
//	go test -tags measure -run '^TestMeasureBacklogReadWithRows$' -count=1 -v -timeout 30m ./tests/load/
//
// MEASURE_READS (default 300) is the reads each cell measures.
func TestMeasureBacklogReadWithRows(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 300)
	shapes := backlogShapes
	var b strings.Builder
	b.WriteString("| Ledger positions | Shape | Rows read | Backlog read: mean work | Largest |\n|---|---|---|---|---|\n")
	for _, positions := range []int{1000, 9000} {
		for _, shape := range shapes {
			t.Run(fmt.Sprintf("positions=%d/shape=%s", positions, shape), func(t *testing.T) {
				s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
				t.Cleanup(func() { _ = s.Close() })
				head, want := seedStreamSession(t, s, positions, shape)
				ctx := context.Background()
				q := domain.StreamQuery{Session: backlogSession, Limit: 500} // the pump's read (runtime/pump.go)
				got, err := s.StreamBacklog(ctx, q)
				require.NoError(t, err)
				require.Len(t, got, want, "the backlog of shape %s", shape)
				if want > 0 {
					t.Logf("  the row: pos=%d prev=%d", got[0].Pos, got[0].Prev)
				}
				before := methodOf(s.Contention(), "StreamBacklog")
				for range reads {
					if _, err := s.StreamBacklog(ctx, q); err != nil {
						t.Fatal(err)
					}
				}
				after := methodOf(s.Contention(), "StreamBacklog")
				calls := after.Calls - before.Calls
				mean := time.Duration(int64(after.Work-before.Work) / max(calls, 1))
				t.Logf("MEASURE backlog positions=%d (head %d) shape=%s rows=%d reads=%d mean_work=%s max_work=%s",
					positions, head, shape, want, calls, mean, after.MaxWork)
				fmt.Fprintf(&b, "| %d (%d) | %s | %d | %s | %s |\n", positions, head, shape, want, mean, after.MaxWork)
			})
		}
	}
	t.Logf("MEASURE backlog table (%d reads a cell):\n%s", reads, b.String())
}

// backlogShapes are the shapes the backlog read is measured in
// (TestMeasureBacklogReadWithRows).
var backlogShapes = []string{"none", "one", "far", "among", "first", "unbound", "burst"}

const (
	backlogSession = "b-s0"
	backlogRoot    = backlogSession + "-root" // exposed: the store makes its stream binding
	backlogPeer    = backlogSession + "-peer"
)

// seedStreamSession fills one session to about positions in the shape
// named (TestMeasureBacklogReadWithRows), through the store's own calls:
// a root and a peer exchanging notes, nine positions a turn as
// coordtest.SeedConversations writes them; each actor then takes what is
// still due. It is the head and the rows the pump's read finds.
func seedStreamSession(t *testing.T, s domain.CoordinationStore, positions int, shape string) (int64, int) {
	t.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	const node, ttl = "seed-node", 24 * time.Hour
	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	if shape == "unbound" {
		exposed = nil
	}
	agents := []domain.Agent{
		{ID: backlogRoot, SessionID: backlogSession, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			Modules: exposed,
			Granted: []domain.Address{domain.Address(backlogPeer)}, MaxLifetimeAt: at.Add(ttl), CreatedAt: at},
		{ID: backlogPeer, SessionID: backlogSession, DefinitionURN: "seed:peer:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			Granted: []domain.Address{domain.Address(backlogRoot)}, MaxLifetimeAt: at.Add(ttl), CreatedAt: at},
	}
	boots := []domain.Message{
		{ID: backlogRoot + "-boot", SessionID: backlogSession, ToAgent: backlogRoot, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
		{ID: backlogPeer + "-boot", SessionID: backlogSession, ToAgent: backlogPeer, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
	}
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: backlogSession, EntryAgent: backlogRoot, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, agents, boots, nil))
	reply := domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"a reply"}`)}
	commit := func(id string, sends ...domain.Send) {
		c, ok, err := s.ClaimAgent(ctx, id, node, ttl, at)
		require.NoError(t, err)
		require.True(t, ok)
		st := domain.Step{Recorded: []byte(`[{"type":"message","role":"assistant","content":"a turn"}]`), Send: sends, State: []byte(`{}`), Done: true}
		for _, m := range c.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		if c.Agent.Status == domain.AgentInitializing {
			st.Status = domain.AgentRunning
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: st}, at))
	}
	deliver := func() {
		rows, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: backlogSession})
		require.NoError(t, err)
		for _, e := range rows {
			require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, at))
		}
	}
	every := shape == "none" || shape == "one" || shape == "unbound" || shape == "burst" // a reply every turn
	if shape == "far" || shape == "among" {
		commit(backlogRoot, reply) // the stream's first row, delivered
		deliver()
	}
	perTurn := 8 // the two actors' turns: a consumption, a step, a note and an event each
	if every || shape == "among" {
		perTurn = 9
	}
	for turn := 1; turn <= positions/perTurn; turn++ {
		for _, a := range []struct{ id, other string }{{backlogRoot, backlogPeer}, {backlogPeer, backlogRoot}} {
			sends := []domain.Send{
				{To: domain.Address(a.other), Type: string(domain.KindPeerMsg), Body: []byte(`{"text":"a note"}`)},
				domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: []byte(`{}`)}),
			}
			if a.id == backlogRoot && every {
				sends = append(sends, reply)
			}
			if a.id == backlogRoot && shape == "among" {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "note", Body: []byte(`{}`), For: domain.ForNone})
			}
			commit(a.id, sends...)
			if a.id == backlogRoot && every && shape != "unbound" {
				deliver()
			}
		}
	}
	commit(backlogPeer) // the peer takes the root's last note
	want := 0
	if shape == "burst" {
		var sends []domain.Send
		for i := 1; i <= 120; i++ {
			sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: []byte(`{"n":` + strconv.Itoa(i) + `}`)})
			if i%10 == 0 {
				for _, p := range []string{"p1", "p2"} {
					sends = append(sends, domain.Send{To: domain.ToOutside, Type: "whisper", Body: []byte(`{}`), For: domain.ForParticipant(p)})
				}
			}
		}
		commit(backlogRoot, sends...)
		want = len(sends)
	} else if shape != "none" && shape != "unbound" {
		commit(backlogRoot, reply) // a commit that has just written for the outside
		want = 1
	} else {
		commit(backlogRoot)
	}
	rows, err := s.LedgerSince(ctx, backlogSession, 0, 0)
	require.NoError(t, err)
	return rows[len(rows)-1].Pos, want
}

// The same backlog read on Postgres (an embedded Postgres 17 through
// integtest, the store's own calls), timed by the wall clock around each
// call, since the Postgres store keeps no counters of its own: the
// table's Postgres rows. MEASURE_PG_PROC=main reads with main's
// procedure instead (stream_backlog(session, older_than, limit), copied
// below as main had it on 2026-11-13: no prev), so the before is main's;
// MEASURE_PG_READS (default 100) is the reads a cell measures, after
// MEASURE_PG_WARMUP (default 20) reads that are not timed.
//
//	go test -tags measure -run '^TestMeasureBacklogReadOnPostgres$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureBacklogReadOnPostgres(t *testing.T) {
	reads := measureEnv(t, "MEASURE_PG_READS", 100)
	warmup := measureEnv(t, "MEASURE_PG_WARMUP", 20)
	proc := strings.TrimSpace(os.Getenv("MEASURE_PG_PROC"))
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| Ledger positions | Shape | Rows read | Backlog read: mean | Largest |\n|---|---|---|---|---|\n")
	for _, positions := range []int{1000, 9000} {
		for _, shape := range backlogShapes {
			t.Run(fmt.Sprintf("positions=%d/shape=%s", positions, shape), func(t *testing.T) {
				ctx := context.Background()
				pool := integtest.NewPool(t, url)
				s, err := postgres.NewCoordinationStore(ctx, pool)
				require.NoError(t, err)
				head, want := seedStreamSession(t, s, positions, shape)
				_, err = pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				read := func() (int, error) {
					got, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: backlogSession, Limit: 500}) // the pump's read (runtime/pump.go)
					return len(got), err
				}
				if proc == "main" {
					_, err := pool.Exec(ctx, mainStreamBacklog)
					require.NoError(t, err)
					read = func() (int, error) {
						rows, err := pool.Query(ctx, `SELECT binding_id, pos FROM stream_backlog($1, NULL::timestamptz, $2)`, backlogSession, 500)
						if err != nil {
							return 0, err
						}
						defer rows.Close()
						n := 0
						for rows.Next() {
							n++
						}
						return n, rows.Err()
					}
				}
				n, err := read()
				require.NoError(t, err)
				require.Equal(t, want, n, "the backlog of shape %s", shape)
				// a plpgsql statement is planned on each of its first calls
				// on a connection, then kept: the node's long-lived pool
				// reads with kept plans, so the measure does too
				for range warmup {
					if _, err := read(); err != nil {
						t.Fatal(err)
					}
				}
				var total, largest time.Duration
				for range reads {
					began := time.Now()
					if _, err := read(); err != nil {
						t.Fatal(err)
					}
					d := time.Since(began)
					total += d
					largest = max(largest, d)
				}
				mean := total / time.Duration(reads)
				t.Logf("MEASURE pg backlog proc=%q positions=%d (head %d) shape=%s rows=%d reads=%d mean=%s max=%s", proc, positions, head, shape, want, reads, mean, largest)
				fmt.Fprintf(&b, "| %d (%d) | %s | %d | %s | %s |\n", positions, head, shape, want, mean, largest)
			})
		}
	}
	t.Logf("MEASURE pg backlog table (proc %q, %d reads a cell):\n%s", proc, reads, b.String())
}

// mainStreamBacklog is main's stream_backlog as it was on 2026-11-13
// (store/postgres/sql/002_procs.sql at origin/main), for the measure's
// before: no prev, the backlog alone.
const mainStreamBacklog = `CREATE OR REPLACE FUNCTION stream_backlog(p_session text, p_older_than timestamptz, p_limit integer)
RETURNS TABLE (binding_id text, session_id text, stream text, pos bigint, kind text, payload jsonb,
               for_whom text, trace_context text, created_at timestamptz)
LANGUAGE sql STABLE AS $$
    SELECT g.id, a.session_id, g.target_stream, o.pos, o.kind, o.payload, o.for_whom, o.trace_context, o.created_at
      FROM outbox_read o
      JOIN agent a ON a.id = o.agent_id
      CROSS JOIN LATERAL (SELECT b.id, b.target_stream FROM binding b
                           WHERE b.session_id = a.session_id AND b.target_stream <> ''
                             AND _binding_types(b, 'outbox', o.kind, o.payload) AND _binding_depth(b, a) IS NOT NULL
                           ORDER BY b.id LIMIT 1) g
     WHERE o.pumped_at IS NULL AND o.for_whom <> '@none'
       AND (p_session = '' OR a.session_id = p_session)
       AND (p_older_than IS NULL OR o.created_at < p_older_than)
     ORDER BY o.pos
     LIMIT CASE WHEN p_limit > 0 THEN p_limit END;
$$`
