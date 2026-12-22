//go:build measure

package load_test

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	arborruntime "github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// The backlog shape of docs/read-write.md §4.6, the one the sweeper exists
// for: the stream store was down for a while, so many rows are not yet
// delivered and deliverable (stream-bound replies, older than the repump
// age, none marked), far more than the read's limit of 500. Each cell is
// the sweeper's clean shape (history: every reply delivered) at about
// 1,000 or 9,000 positions, then the outage's rows written through the
// store's own calls, round-robin over the exposed roots, 50 replies a
// commit, each body distinct (about 200 bytes): 5,000 or 50,000
// deliverable rows; or the mixed cell, the unbound-50 shape's history
// with 5,000 deliverable rows on its 25 exposed roots and 5,000 rows no
// stream carries on its 25 others, the two written commit by commit in turn.
//
//	go test -tags measure -run '^TestMeasureSweeperBacklogShape$' -count=1 -v -timeout 60m ./tests/load/
//	go test -tags measure -run '^TestMeasureSweeperBacklogShapeOnPostgres$' -count=1 -v -timeout 60m ./tests/load/
//	go test -tags measure -run '^TestMeasureSQLiteOutboxWrites$' -count=1 -v -timeout 60m ./tests/load/
//
// The C heap's bytes are not read: modernc's allocator counts only the
// bytes it maps (under the memory.counters tag), which a read reusing
// freed regions does not grow, and this build of SQLite keeps no memory
// statistics (SQLITE_DEFAULT_MEMSTATUS=0); a run with that tag and
// libc.MemStat around the read measured 0 bytes in every cell.

type backlogCell struct {
	history, deliverable, unbound int
}

func (c backlogCell) name() string {
	if c.unbound > 0 {
		return fmt.Sprintf("history=%d/deliverable=%d+unbound=%d", c.history, c.deliverable, c.unbound)
	}
	return fmt.Sprintf("history=%d/deliverable=%d", c.history, c.deliverable)
}

func backlogCells() []backlogCell {
	var out []backlogCell
	for _, h := range []int{1000, 9000} {
		out = append(out, backlogCell{h, 5000, 0}, backlogCell{h, 50000, 0}, backlogCell{h, 5000, 5000})
	}
	return out
}

// seedBacklog seeds c on s: the history shape, then the outage's rows. It
// is the sweep's database and the ids of the roots a stream carries.
func seedBacklog(t *testing.T, s domain.CoordinationStore, c backlogCell) (sweepDB, map[string]bool) {
	t.Helper()
	ctx := context.Background()
	shape := "clean"
	if c.unbound > 0 {
		shape = "unbound-50"
	}
	db := seedSweepDB(t, s, c.history, shape)
	var exposed, unexposed []string
	carried := map[string]bool{}
	for i := range sweepSessions {
		root := fmt.Sprintf("w-s%d-root", i)
		if shape == "unbound-50" && i%2 == 0 {
			unexposed = append(unexposed, root)
		} else {
			exposed = append(exposed, root)
			carried[root] = true
		}
	}
	at := db.now.Add(-time.Hour) // the history's time: older than the repump age
	n := 0
	lastRoot := ""
	// one commit of up to 50 rows by the next root of roots, from left rows
	// still to write; the rows it wrote
	one := func(roots []string, r, left int) int {
		{
			root := roots[r%len(roots)]
			k := min(50, left)
			sends := make([]domain.Send, k)
			for j := range sends {
				n++
				sends[j] = domain.Send{To: domain.ToOutside, Type: "reply",
					Body: []byte(fmt.Sprintf(`{"text":"reply %07d written while the stream store was down; %s"}`, n, strings.Repeat("x", 140)))}
			}
			cl, ok, err := s.ClaimAgent(ctx, root, "seed-node", 24*time.Hour, at)
			require.NoError(t, err)
			require.True(t, ok, "claim %s", root)
			st := domain.Step{Recorded: []byte(`[]`), Send: sends, State: []byte(`{}`), Done: true}
			for _, m := range cl.Due {
				st.Consumed = append(st.Consumed, m.Seq)
			}
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: root, Epoch: cl.Agent.Epoch, Step: 1, Node: "seed-node", Out: st}, at))
			lastRoot = root
			return k
		}
	}
	// the outage's commits, the two kinds interleaved commit by commit
	for r, d, u := 0, c.deliverable, c.unbound; d > 0 || u > 0; r++ {
		if d > 0 {
			d -= one(exposed, r, d)
		}
		if u > 0 {
			u -= one(unexposed, r, u)
		}
	}
	db.outbox += c.deliverable + c.unbound
	db.want = 500
	rows, err := s.LedgerSince(ctx, strings.TrimSuffix(lastRoot, "-root"), 0, 0)
	require.NoError(t, err)
	db.head = max(db.head, rows[len(rows)-1].Pos)
	return db, carried
}

// TestMeasureSweeperBacklogShape is the SQLite cells: the store's read
// through StreamBacklog (as built: candidate (ii); on the code before it,
// candidate (i) or main), and the statement alone, in
// the store's loop with the matching emulated by the roots a stream
// carries (stopping at 500 such rows), for main's statement (the walk of
// the key, chunks of 500), (i) (one statement over
// outbox_unpumped_agent_pos_idx, sorted, no limit), and (ii) (the partial
// index by position, named, chunks of 500; made on the test's database if
// the schema has none).
// Rows visited are counted by count(*) over each access path's predicate
// up to the last row the read needs, not read off a counter. Memory: the
// Go heap's bytes allocated per read (runtime.MemStats); (i)'s bytecode,
// for what its sorter holds.
func TestMeasureSweeperBacklogShape(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 20)
	warmup := measureEnv(t, "MEASURE_WARMUP", 3)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	var b strings.Builder
	b.WriteString("| History | Deliverable + unbound | Undelivered | Read | Mean (median of 3) | Rows visited | Go heap allocated per read |\n|---|---|---|---|---|---|---|\n")
	for _, c := range backlogCells() {
		t.Run(c.name(), func(t *testing.T) {
			ctx := context.Background()
			s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
			t.Cleanup(func() { _ = s.Close() })
			db, carried := seedBacklog(t, s, c)
			q := db.sweepQuery()
			got, err := s.StreamBacklog(ctx, q)
			require.NoError(t, err)
			require.Len(t, got, 500)
			last := got[len(got)-1].Pos
			older := db.olderThan().UnixNano()
			var undelivered, upToLast, undeliveredUpToLast int
			require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none'`).Scan(&undelivered))
			require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM outbox_event WHERE pos <= ?`, last).Scan(&upToLast))
			require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none' AND pos <= ?`, last).Scan(&undeliveredUpToLast))
			t.Logf("head %d, outbox %d, undelivered %d; the 500th row at %d: %d outbox rows and %d undelivered at or below it", db.head, db.outbox, undelivered, last, upToLast, undeliveredUpToLast)

			// the statement alone, in the store's loop, stopping at 500
			// rows a stream carries
			loop := func(stmt string) int {
				chunked := strings.HasSuffix(stmt, "LIMIT ?")
				var after int64
				taken := 0
				for {
					args := []any{older, after}
					if chunked {
						args = append(args, 500)
					}
					rows, err := s.DB().Query(stmt, args...)
					require.NoError(t, err)
					n := 0
					for rows.Next() {
						var pos, at int64
						var agent, sid, kind, forWhom, trace string
						var payload, rekey any
						require.NoError(t, rows.Scan(&pos, &agent, &sid, &kind, &payload, &forWhom, &trace, &at, &rekey))
						after = pos
						n++
						if carried[agent] {
							taken++
							if taken == 500 {
								break
							}
						}
					}
					require.NoError(t, rows.Err())
					rows.Close()
					if taken == 500 || !chunked || n < 500 {
						return taken
					}
				}
			}
			type read struct {
				name, stmt string
				visited    int
			}
			measureRead := func(r read, through func() error) {
				if r.stmt != "" {
					t.Logf("%s plan:\n%s", r.name, strings.Join(sqlitePlan(t, s, strings.TrimSuffix(r.stmt, " LIMIT ?"), older, int64(0)), "\n"))
				}
				for range warmup {
					require.NoError(t, through())
				}
				var means []time.Duration
				var ms0, ms1 runtime.MemStats
				runtime.ReadMemStats(&ms0)
				for range runs {
					began := time.Now()
					for range reads {
						require.NoError(t, through())
					}
					means = append(means, time.Since(began)/time.Duration(reads))
				}
				runtime.ReadMemStats(&ms1)
				alloc := (ms1.TotalAlloc - ms0.TotalAlloc) / uint64(reads*runs)
				t.Logf("MEASURE backlog sqlite %s %s means=%v visited=%d alloc=%d", c.name(), r.name, means, r.visited, alloc)
				fmt.Fprintf(&b, "| %d (head %d) | %d + %d | %d | %s | %s | %d | %s |\n", c.history, db.head, c.deliverable, c.unbound, undelivered,
					r.name, median(means), r.visited, bytesOf(int64(alloc)))
			}
			stmtRead := func(stmt string) func() error {
				return func() error {
					taken := loop(stmt)
					if taken != 500 {
						return fmt.Errorf("took %d", taken)
					}
					return nil
				}
			}
			// the store's read visits what its statement's access path visits:
			// by position with the index by position (as built), the key's walk
			// without it (main)
			var byPos int
			require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'outbox_unpumped_pos_idx'`).Scan(&byPos))
			storeVisited := upToLast
			if byPos > 0 {
				storeVisited = undeliveredUpToLast
			}
			measureRead(read{name: "the store's read", stmt: "", visited: storeVisited}, func() error {
				_, err := s.StreamBacklog(ctx, q)
				return err
			})
			// main's schema for main's statement and (i): no index by position
			_, err = s.DB().Exec(`DROP INDEX IF EXISTS outbox_unpumped_pos_idx`)
			require.NoError(t, err)
			measureRead(read{"main's statement", sweepStatementMain, upToLast}, stmtRead(sweepStatementMain))
			measureRead(read{"(i) statement", sweepStatementOne, undelivered}, stmtRead(sweepStatementOne))
			bytecode(t, s, sweepStatementOne, older)
			_, err = s.DB().Exec(`CREATE INDEX IF NOT EXISTS outbox_unpumped_pos_idx ON outbox_event (pos) WHERE pumped_at IS NULL AND for_whom <> '@none'`)
			require.NoError(t, err)
			two := sweepIndexedBy("outbox_unpumped_pos_idx")
			measureRead(read{"(ii) statement", two, undeliveredUpToLast}, stmtRead(two))
		})
	}
	t.Logf("MEASURE backlog sqlite (median of %d runs of %d reads after %d):\n%s", runs, reads, warmup, b.String())
}

// bytecode logs the opcodes of stmt that feed its sorter: what a sorted
// row holds (the columns made into the record a SorterInsert writes).
func bytecode(t *testing.T, s *sqlite.Store, stmt string, older int64) {
	t.Helper()
	rows, err := s.DB().Query(`EXPLAIN `+stmt, older, int64(0))
	require.NoError(t, err)
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var addr, p1, p2, p3, p5 int64
		var op string
		var p4, comment any
		require.NoError(t, rows.Scan(&addr, &op, &p1, &p2, &p3, &p4, &p5, &comment))
		lines = append(lines, fmt.Sprintf("%3d %-14s %4d %4d %4d %v %v", addr, op, p1, p2, p3, p4, comment))
	}
	require.NoError(t, rows.Err())
	t.Logf("(i)'s bytecode:\n%s", strings.Join(lines, "\n"))
}

func bytesOf(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// TestMeasureSweeperBacklogShapeOnPostgres is the same cells on an
// embedded Postgres 17: the options of pgOptions (as built, main, (a), (b)),
// through the store's call, each checked to return what the store's read
// as built returns; the kept plan's facts by auto_explain.
func TestMeasureSweeperBacklogShapeOnPostgres(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 20)
	warmup := measureEnv(t, "MEASURE_WARMUP", 10)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| History | Deliverable + unbound | Option | Mean (median of 3) | Outbox access path | Rows passed / removed by filter | Buffers hit |\n|---|---|---|---|---|---|---|\n")
	for _, c := range backlogCells() {
		t.Run(c.name(), func(t *testing.T) {
			ctx := context.Background()
			pool := integtest.NewPool(t, url)
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			db, _ := seedBacklog(t, s, c)
			_, err = pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			q := db.sweepQuery()
			want, err := s.StreamBacklog(ctx, q)
			require.NoError(t, err)
			require.Len(t, want, 500)
			built := builtProcedure(t, pool)
			for _, opt := range pgOptions {
				usePGOption(t, pool, built, opt)
				got, err := s.StreamBacklog(ctx, q)
				require.NoError(t, err)
				require.Equal(t, want, got, "%s returns what main's read returns", opt)
				for range warmup {
					_, err := s.StreamBacklog(ctx, q)
					require.NoError(t, err)
				}
				var means []time.Duration
				for range runs {
					began := time.Now()
					for range reads {
						_, err := s.StreamBacklog(ctx, q)
						require.NoError(t, err)
					}
					means = append(means, time.Since(began)/time.Duration(reads))
				}
				plan := explainSweep(t, pool, db, warmup)
				scan, removed, buffers := pgPlanFacts(plan)
				t.Logf("MEASURE backlog pg %s %s means=%v\n%s", c.name(), opt, means, plan)
				fmt.Fprintf(&b, "| %d (head %d) | %d + %d | %s | %s | %s | %s / %s | %s |\n", c.history, db.head, c.deliverable, c.unbound, opt, median(means), pgAccessPath(plan), scan, removed, buffers)
			}
		})
	}
	t.Logf("MEASURE backlog pg (median of %d runs of %d reads after %d):\n%s", runs, reads, warmup, b.String())
}

// TestMeasureSQLiteOutboxWrites is candidate (ii)'s write side on SQLite:
// as TestMeasurePostgresOutboxWrites, the sweeper's clean shape at 9,000
// positions, with the store's schema and with the partial index by
// position made on the test's database; each call's work from the
// store's own counters (sqlite.Contention).
func TestMeasureSQLiteOutboxWrites(t *testing.T) {
	commits := measureEnv(t, "MEASURE_COMMITS", 200)
	bursts := measureEnv(t, "MEASURE_BURSTS", 20)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	var b strings.Builder
	b.WriteString("| Indexes of undelivered rows | CommitStep, one reply | MarkDelivered, its row | CommitStep, a burst of 144 | MarkDelivered, a burst's row |\n|---|---|---|---|---|\n")
	for _, set := range []struct{ name, ddl string }{
		{"main's: outbox_unpumped_agent_pos_idx alone", `DROP INDEX IF EXISTS outbox_unpumped_pos_idx`},
		{"as built: and outbox_unpumped_pos_idx (pos) WHERE pumped_at IS NULL AND for_whom <> '@none'", `CREATE INDEX IF NOT EXISTS outbox_unpumped_pos_idx ON outbox_event (pos) WHERE pumped_at IS NULL AND for_whom <> '@none'`},
	} {
		var one, oneMark, burst, burstMark []time.Duration
		for run := 1; run <= runs; run++ {
			t.Run(fmt.Sprintf("%s/run=%d", strings.Fields(set.name)[0], run), func(t *testing.T) {
				s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
				t.Cleanup(func() { _ = s.Close() })
				db := seedSweepDB(t, s, 9000, "clean")
				if set.ddl != "" {
					_, err := s.DB().Exec(set.ddl)
					require.NoError(t, err)
				}
				w := outboxWriter{t: t, s: s, at: db.now}
				for range warmup {
					w.commit(w.reply())
				}
				w.markAll()
				work := func(method string) (int64, time.Duration) {
					m := methodOf(s.Contention(), method)
					return m.Calls, m.Work
				}
				phase := func(n int, sends func() []domain.Send) (time.Duration, time.Duration) {
					c0, cw0 := work("CommitStep")
					m0, mw0 := work("MarkDelivered")
					for range n {
						w.commit(sends())
						w.markAll()
					}
					c1, cw1 := work("CommitStep")
					m1, mw1 := work("MarkDelivered")
					return (cw1 - cw0) / time.Duration(max(c1-c0, 1)), (mw1 - mw0) / time.Duration(max(m1-m0, 1))
				}
				o, om := phase(commits, w.reply)
				bu, bm := phase(bursts, w.burst)
				one, oneMark, burst, burstMark = append(one, o), append(oneMark, om), append(burst, bu), append(burstMark, bm)
				t.Logf("MEASURE sqlite writes %q run=%d one=%s mark=%s burst=%s burst_mark=%s", set.name, run, o, om, bu, bm)
			})
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", set.name, median(one), median(oneMark), median(burst), median(burstMark))
	}
	t.Logf("MEASURE sqlite outbox writes (median of %d runs: %d one-reply commits, %d bursts; the store's counters):\n%s", runs, commits, bursts, b.String())
}

// TestMeasureMemoryStreamAppend is the append of the recovery figure
// (docs/tasks.md, the backlog read's P2 row): the pump's AppendStream of
// one entry (domain.StreamFields of a reply with a body of about 200
// bytes, the node's default AppendOpts) on the in-memory ephemeral store,
// 50,000 entries over 50 streams, the mean per append, the median of
// three runs. Redis is not measured.
//
//	go test -tags measure -run '^TestMeasureMemoryStreamAppend$' -count=1 -v -timeout 10m ./tests/load/
func TestMeasureMemoryStreamAppend(t *testing.T) {
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	cfg := arborruntime.DefaultConfig("measure")
	opts := domain.AppendOpts{MaxLen: cfg.OutboxMaxLen, TTL: cfg.StreamTTL}
	ctx := context.Background()
	var means []time.Duration
	for range runs {
		eph := memory.NewEphemeralStore()
		now := coordtest.T0()
		began := time.Now()
		for i := range 50000 {
			e := domain.StreamEntry{Kind: "reply", Payload: []byte(fmt.Sprintf(`{"text":"reply %07d written while the stream store was down; %s"}`, i, strings.Repeat("x", 140))),
				CreatedAt: now, Prev: int64(i)}
			id := domain.StreamEntryID(int64(i + 1))
			if _, err := eph.AppendStream(ctx, domain.OutboxStreamKey(fmt.Sprintf("w-s%d", i%50), fmt.Sprintf("w-s%d-root", i%50)), &id, domain.StreamFields(e), opts, now); err != nil {
				t.Fatal(err)
			}
		}
		means = append(means, time.Since(began)/50000)
	}
	t.Logf("MEASURE memory stream append: means=%v median=%s (opts %+v)", means, median(means), opts)
}
