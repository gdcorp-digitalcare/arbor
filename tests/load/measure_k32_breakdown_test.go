//go:build measure

package load_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"runtime/metrics"
	"runtime/pprof"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// K-32 (docs/bugs.md): the SQLite backlog read of 500 rows, broken down:
// wall time, the process's CPU time (getrusage, user and system) around each
// read, the time off the CPU (wall less both), the garbage collector's pauses
// and CPU, the read warm (the connection's page cache filled by earlier reads)
// and cold (the database closed and opened again before each read: a new
// connection, an empty SQLite page cache; the operating system's cache is
// not touched), a CPU profile of many reads,
// and the read's parts as statements alone.
//
//	MEASURE_K32_DIR=<dir for the profiles> go test -tags measure -run '^TestMeasureK32Breakdown$' -count=1 -v -timeout 30m ./tests/load/
//
// The test runs alone in its process (-run names it, nothing is parallel); a
// store's own goroutines are counted before every run (the log's "goroutines"),
// and the CPU time is the whole process's, so anything else running in it is
// in the figures. It asserts nothing about the values.

// kbSample is one read's figures.
type kbSample struct {
	wall, user, sys time.Duration
	gcPause         time.Duration // stop-the-world pauses (MemStats.PauseTotalNs)
	gcPauses        float64       // their number (runtime/metrics /gc/pauses:seconds)
	gcCPU           time.Duration // the collector's CPU (runtime/metrics /cpu/classes/gc/total:cpu-seconds)
	allocated       uint64
}

func (s kbSample) off() time.Duration { return s.wall - s.user - s.sys }

func kbMetrics() (pauses uint64, gcCPU time.Duration) {
	samples := []metrics.Sample{{Name: "/gc/pauses:seconds"}, {Name: "/cpu/classes/gc/total:cpu-seconds"}}
	metrics.Read(samples)
	if samples[0].Value.Kind() == metrics.KindFloat64Histogram {
		for _, c := range samples[0].Value.Float64Histogram().Counts {
			pauses += c
		}
	}
	if samples[1].Value.Kind() == metrics.KindFloat64 {
		gcCPU = time.Duration(samples[1].Value.Float64() * float64(time.Second))
	}
	return
}

func kbRusage() (user, sys time.Duration) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		panic(err)
	}
	return time.Duration(ru.Utime.Nano()), time.Duration(ru.Stime.Nano())
}

// kbMeasure runs f once and says what it cost. The readings of the
// collector's counters (a stop of the world) are outside the timed window.
func kbMeasure(f func()) kbSample {
	var ms0, ms1 runtime.MemStats
	runtime.ReadMemStats(&ms0)
	p0, c0 := kbMetrics()
	u0, s0 := kbRusage()
	began := time.Now()
	f()
	wall := time.Since(began)
	u1, s1 := kbRusage()
	runtime.ReadMemStats(&ms1)
	p1, c1 := kbMetrics()
	return kbSample{wall: wall, user: u1 - u0, sys: s1 - s0,
		gcPause: time.Duration(ms1.PauseTotalNs - ms0.PauseTotalNs), gcPauses: float64(p1 - p0), gcCPU: c1 - c0, allocated: ms1.TotalAlloc - ms0.TotalAlloc}
}

func kbMean(ss []kbSample) kbSample {
	var m kbSample
	for _, s := range ss {
		m.wall += s.wall
		m.user += s.user
		m.sys += s.sys
		m.gcPause += s.gcPause
		m.gcPauses += s.gcPauses
		m.gcCPU += s.gcCPU
		m.allocated += s.allocated
	}
	n := len(ss)
	d := time.Duration(n)
	return kbSample{wall: m.wall / d, user: m.user / d, sys: m.sys / d, gcPause: m.gcPause / d, gcPauses: m.gcPauses / float64(n), gcCPU: m.gcCPU / d, allocated: m.allocated / uint64(n)}
}

// kbMedian is, of several runs' means, each figure's own median.
func kbMedian(ss []kbSample) kbSample {
	pick := func(f func(kbSample) time.Duration) time.Duration {
		var ds []time.Duration
		for _, s := range ss {
			ds = append(ds, f(s))
		}
		return median(ds)
	}
	return kbSample{wall: pick(func(s kbSample) time.Duration { return s.wall }), user: pick(func(s kbSample) time.Duration { return s.user }),
		sys: pick(func(s kbSample) time.Duration { return s.sys }), gcPause: pick(func(s kbSample) time.Duration { return s.gcPause }),
		gcCPU:     pick(func(s kbSample) time.Duration { return s.gcCPU }),
		gcPauses:  float64(pick(func(s kbSample) time.Duration { return time.Duration(s.gcPauses * 1000) })) / 1000,
		allocated: uint64(pick(func(s kbSample) time.Duration { return time.Duration(s.allocated) }))}
}

func kbRow(name string, s kbSample) string {
	return fmt.Sprintf("| %s | %s | %s | %s | %s | %s | %.2f | %s | %s |", name, kbD(s.wall), kbD(s.user), kbD(s.sys), kbD(s.off()), kbD(s.gcPause), s.gcPauses, kbD(s.gcCPU), bytesOf(int64(s.allocated)))
}

func kbD(d time.Duration) string { return fmt.Sprintf("%.2f ms", float64(d)/float64(time.Millisecond)) }

const kbHeader = "| Read | Wall | User | System | Off the CPU | GC pause | GC pauses | GC CPU | Go heap allocated |\n|---|---|---|---|---|---|---|---|---|"

func TestMeasureK32Breakdown(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 20)
	warmup := measureEnv(t, "MEASURE_WARMUP", 3)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	profReads := measureEnv(t, "MEASURE_PROFILE_READS", 150)
	only := os.Getenv("MEASURE_K32_CELL") // e.g. "9000/50000": one cell
	dir := os.Getenv("MEASURE_K32_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	require.NoError(t, os.MkdirAll(dir, 0o755))
	ctx := context.Background()
	var b strings.Builder
	b.WriteString("Warm and cold reads (median of runs' means):\n" + kbHeader + "\n")
	for _, c := range []backlogCell{{1000, 5000, 0}, {1000, 50000, 0}, {9000, 5000, 0}, {9000, 50000, 0}} {
		if only != "" && only != fmt.Sprintf("%d/%d", c.history, c.deliverable) {
			continue
		}
		t.Run(c.name(), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "arbor.db")
			s := arbortest.OpenSQLite(t, path)
			db, _ := seedBacklog(t, s, c)
			require.NoError(t, s.Close())
			reopen := func() {
				s = arbortest.OpenSQLite(t, path)
				// MEASURE_K32_PRAGMAS="cache_size=-65536;mmap_size=268435456": set on the one connection
				for _, p := range strings.Split(os.Getenv("MEASURE_K32_PRAGMAS"), ";") {
					if p != "" {
						_, err := s.DB().Exec("PRAGMA " + p)
						require.NoError(t, err)
					}
				}
			}
			reopen()
			t.Cleanup(func() { _ = s.Close() })
			q := db.sweepQuery()
			read := func() {
				got, err := s.StreamBacklog(ctx, q)
				if err != nil || len(got) != 500 {
					t.Errorf("read: %d rows, %v", len(got), err)
				}
			}
			fi, _ := os.Stat(path)
			var pageSize, pages, cacheSize int64
			require.NoError(t, s.DB().QueryRow(`PRAGMA page_size`).Scan(&pageSize))
			require.NoError(t, s.DB().QueryRow(`PRAGMA page_count`).Scan(&pages))
			require.NoError(t, s.DB().QueryRow(`PRAGMA cache_size`).Scan(&cacheSize))
			t.Logf("MEASURE k32 %s: file %s, page_size %d, page_count %d, cache_size %d (negative: KiB), head %d, outbox %d", c.name(), bytesOf(fi.Size()), pageSize, pages, cacheSize, db.head, db.outbox)

			// warm: the connection's cache filled by the warmup reads
			for range warmup {
				read()
			}
			var warmRuns []kbSample
			for run := 1; run <= runs; run++ {
				runtime.GC()
				t.Logf("MEASURE k32 %s warm run %d: goroutines %d, GOMAXPROCS %d", c.name(), run, runtime.NumGoroutine(), runtime.GOMAXPROCS(0))
				var ss []kbSample
				for range reads {
					ss = append(ss, kbMeasure(read))
				}
				m := kbMean(ss)
				warmRuns = append(warmRuns, m)
				t.Logf("MEASURE k32 %s warm run %d mean: wall %v user %v sys %v off %v gcpause %v gccpu %v", c.name(), run, m.wall, m.user, m.sys, m.off(), m.gcPause, m.gcCPU)
			}
			fmt.Fprintf(&b, "%s\n", kbRow(fmt.Sprintf("%s warm", c.name()), kbMedian(warmRuns)))

			// the same read with no age bound (domain.StreamQuery{Limit: 500}): in
			// this database every undelivered row is older than the repump age,
			// so it returns the same entries, and it takes the store's
			// shortcut for a row's previous row (streamPrev: the bound is
			// unset), which the sweeper's read, always bounded, never does
			noAge := domain.StreamQuery{Limit: 500}
			wantRows, err := s.StreamBacklog(ctx, q)
			require.NoError(t, err)
			gotRows, err := s.StreamBacklog(ctx, noAge)
			require.NoError(t, err)
			t.Logf("MEASURE k32 %s: the read with no age bound returns the same 500 entries (Prev included): %v", c.name(), reflect.DeepEqual(wantRows, gotRows))
			readNoAge := func() {
				got, err := s.StreamBacklog(ctx, noAge)
				if err != nil || len(got) != 500 {
					t.Errorf("read: %d rows, %v", len(got), err)
				}
			}
			for range warmup {
				readNoAge()
			}
			var noAgeRuns []kbSample
			for range runs {
				runtime.GC()
				var ss []kbSample
				for range reads {
					ss = append(ss, kbMeasure(readNoAge))
				}
				noAgeRuns = append(noAgeRuns, kbMean(ss))
			}
			fmt.Fprintf(&b, "%s\n", kbRow(fmt.Sprintf("%s warm, no age bound (the shortcut applies)", c.name()), kbMedian(noAgeRuns)))

			// cold: closed and opened again before each read, so the read
			// runs on a connection with an empty SQLite page cache (the
			// operating system's file cache is warm). The reads after the
			// first show the cache filling.
			var firsts, seconds, thirds []kbSample
			var coldRuns []kbSample
			for run := 1; run <= runs; run++ {
				runtime.GC()
				var ss []kbSample
				for range reads {
					require.NoError(t, s.Close())
					reopen()
					first := kbMeasure(read)
					second := kbMeasure(read)
					third := kbMeasure(read)
					ss = append(ss, first)
					seconds, thirds = append(seconds, second), append(thirds, third)
				}
				firsts = append(firsts, ss...)
				m := kbMean(ss)
				coldRuns = append(coldRuns, m)
				t.Logf("MEASURE k32 %s cold run %d mean: wall %v user %v sys %v off %v gcpause %v gccpu %v", c.name(), run, m.wall, m.user, m.sys, m.off(), m.gcPause, m.gcCPU)
			}
			fmt.Fprintf(&b, "%s\n", kbRow(fmt.Sprintf("%s cold, the first read after open", c.name()), kbMedian(coldRuns)))
			fmt.Fprintf(&b, "%s\n", kbRow(fmt.Sprintf("%s cold, the second read", c.name()), kbMean(seconds)))
			fmt.Fprintf(&b, "%s\n", kbRow(fmt.Sprintf("%s cold, the third read", c.name()), kbMean(thirds)))
			_ = firsts

			// the store's own counter for the same calls
			for _, m := range s.Contention().Methods {
				if m.Method == "StreamBacklog" {
					t.Logf("MEASURE k32 %s store counters (this open's reads only): StreamBacklog calls %d, work %v, mutex wait %v, conn wait %v", c.name(), m.Calls, m.Work/time.Duration(max(m.Calls, 1)), m.MutexWait/time.Duration(max(m.Calls, 1)), m.ConnWait/time.Duration(max(m.Calls, 1)))
				}
			}

			// CPU profiles: warm (many reads on one connection), cold
			// (close, open, read; the profile holds the open too, read it
			// with a focus on StreamBacklog)
			prof := func(name string, f func()) {
				fn := filepath.Join(dir, fmt.Sprintf("h%d-d%d-%s.pprof", c.history, c.deliverable, name))
				fh, err := os.Create(fn)
				require.NoError(t, err)
				runtime.GC()
				require.NoError(t, pprof.StartCPUProfile(fh))
				began := time.Now()
				f()
				pprof.StopCPUProfile()
				require.NoError(t, fh.Close())
				t.Logf("MEASURE k32 %s profile %s: %v, %s", c.name(), name, time.Since(began), fn)
			}
			prof("warm", func() {
				for range profReads {
					read()
				}
			})
			prof("cold", func() {
				for range profReads / 3 {
					require.NoError(t, s.Close())
					reopen()
					read()
				}
			})
			// the parts as statements alone, in a transaction as the read
			// has (each one run profReads/5 times)
			kbParts(t, s, db, q, &b, c)
		})
	}
	t.Logf("MEASURE k32 sqlite:\n%s", b.String())
}

// kbParts runs the read's two kinds of statement alone, on the read's own
// rows: the page (the sweeper's statement, harness's sweepStatement, chunk
// of 500, the rows scanned) and 500 backward searches of an actor's rows
// (streamPrevQuery's text, between the row and the stream's last row of the
// read, as the read asks for each row), each its own statement in one
// transaction. They are replicas of the store's statements, not the store's
// calls; the sum is compared with the read's own wall time.
func kbParts(t *testing.T, s *sqlite.Store, db sweepDB, q domain.StreamQuery, b *strings.Builder, c backlogCell) {
	t.Helper()
	type row struct {
		pos   int64
		agent string
	}
	var rows []row
	const rowCols = `e.pos, e.agent_id, a.session_id, e.kind, e.payload, e.for_whom, e.trace_context, e.created_at, e.rekey`
	older := db.olderThan().UnixNano()
	pageOnce := func() {
		tx, err := s.DB().Begin()
		require.NoError(t, err)
		defer tx.Rollback()
		rs, err := tx.Query(sweepStatement, older, int64(0), 500)
		require.NoError(t, err)
		rows = rows[:0]
		for rs.Next() {
			var pos, at int64
			var agent, sid, kind, forWhom, trace string
			var payload, rekey any
			require.NoError(t, rs.Scan(&pos, &agent, &sid, &kind, &payload, &forWhom, &trace, &at, &rekey))
			rows = append(rows, row{pos, agent})
		}
		require.NoError(t, rs.Err())
		rs.Close()
	}
	prevOnce := func() int {
		tx, err := s.DB().Begin()
		require.NoError(t, err)
		defer tx.Rollback()
		last := map[string]int64{}
		n := 0
		for _, r := range rows {
			low := last[r.agent]
			before := r.pos
			for {
				rs, err := tx.Query(`SELECT `+rowCols+` FROM outbox_read e JOIN agent a ON a.id = e.agent_id
		WHERE e.agent_id = ? AND e.pos < ? AND e.pos > ? AND e.for_whom <> '@none' ORDER BY e.pos DESC LIMIT ?`, r.agent, before, low, 64)
				require.NoError(t, err)
				got := 0
				for rs.Next() {
					var pos, at int64
					var agent, sid, kind, forWhom, trace string
					var payload, rekey any
					require.NoError(t, rs.Scan(&pos, &agent, &sid, &kind, &payload, &forWhom, &trace, &at, &rekey))
					before = pos
					got++
				}
				require.NoError(t, rs.Err())
				rs.Close()
				n++
				if got < 64 {
					break
				}
			}
			last[r.agent] = r.pos
		}
		return n
	}
	const prevSQL = `SELECT ` + rowCols + ` FROM outbox_read e JOIN agent a ON a.id = e.agent_id
		WHERE e.agent_id = ? AND e.pos < ? AND e.pos > ? AND e.for_whom <> '@none' ORDER BY e.pos DESC LIMIT ?`
	// the same 500 searches, the statement prepared once in the transaction
	prevPrepared := func() {
		tx, err := s.DB().Begin()
		require.NoError(t, err)
		defer tx.Rollback()
		st, err := tx.Prepare(prevSQL)
		require.NoError(t, err)
		defer st.Close()
		last := map[string]int64{}
		for _, r := range rows {
			rs, err := st.Query(r.agent, r.pos, last[r.agent], 64)
			require.NoError(t, err)
			for rs.Next() {
			}
			rs.Close()
			last[r.agent] = r.pos
		}
	}
	// 500 statements that read no table: the floor of a statement through
	// database/sql and the driver
	selectOne := func() {
		tx, err := s.DB().Begin()
		require.NoError(t, err)
		defer tx.Rollback()
		for range 500 {
			rs, err := tx.Query(`SELECT 1`)
			require.NoError(t, err)
			for rs.Next() {
			}
			rs.Close()
		}
	}
	// a transaction that reads nothing
	emptyTx := func() {
		for range 500 {
			tx, err := s.DB().Begin()
			require.NoError(t, err)
			require.NoError(t, tx.Commit())
		}
	}
	pageOnce()
	require.Len(t, rows, 500)
	statements := prevOnce()
	var pages, prevs, prepared, ones, empties []kbSample
	for range 3 {
		var ps, qs, rs, os1, es []kbSample
		for range 20 {
			ps = append(ps, kbMeasure(pageOnce))
			qs = append(qs, kbMeasure(func() { prevOnce() }))
			rs = append(rs, kbMeasure(prevPrepared))
			os1 = append(os1, kbMeasure(selectOne))
			es = append(es, kbMeasure(emptyTx))
		}
		pages, prevs = append(pages, kbMean(ps)), append(prevs, kbMean(qs))
		prepared, ones, empties = append(prepared, kbMean(rs)), append(ones, kbMean(os1)), append(empties, kbMean(es))
	}
	fmt.Fprintf(b, "%s\n", kbRow(fmt.Sprintf("%s the prev statements prepared once (500 executions)", c.name()), kbMedian(prepared)))
	fmt.Fprintf(b, "%s\n", kbRow(fmt.Sprintf("%s 500 x SELECT 1 in one transaction", c.name()), kbMedian(ones)))
	fmt.Fprintf(b, "%s\n", kbRow(fmt.Sprintf("%s 500 transactions that read nothing", c.name()), kbMedian(empties)))
	fmt.Fprintf(b, "%s\n", kbRow(fmt.Sprintf("%s the page statement alone (500 rows scanned)", c.name()), kbMedian(pages)))
	fmt.Fprintf(b, "%s\n", kbRow(fmt.Sprintf("%s the prev statements alone (%d statements for the 500 rows)", c.name(), statements), kbMedian(prevs)))
	distinct := map[string]bool{}
	for _, r := range rows {
		distinct[r.agent] = true
	}
	t.Logf("MEASURE k32 %s parts: %d prev statements for 500 rows over %d actors", c.name(), statements, len(distinct))
}

// TestMeasureK32Ladder is the backward search's statement taken apart: the
// store's 500 searches for the read's 500 rows (a replica of
// streamPrevQuery's text and of the read's arguments), each as a statement
// of fewer tables, run unprepared (a statement parsed and planned every time,
// as the store runs them) and prepared once in the transaction. Each figure
// is 500 statements in one transaction; the mean of 20 runs, the median of 3.
//
//	MEASURE_K32_DIR=<dir> go test -tags measure -run '^TestMeasureK32Ladder$' -count=1 -v -timeout 30m ./tests/load/
func TestMeasureK32Ladder(t *testing.T) {
	c := backlogCell{9000, 50000, 0}
	s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
	t.Cleanup(func() { _ = s.Close() })
	db, _ := seedBacklog(t, s, c)
	type row struct {
		pos   int64
		agent string
	}
	var rows []row
	older := db.olderThan().UnixNano()
	func() {
		rs, err := s.DB().Query(sweepStatement, older, int64(0), 500)
		require.NoError(t, err)
		defer rs.Close()
		for rs.Next() {
			var pos, at int64
			var agent, sid, kind, forWhom, trace string
			var payload, rekey any
			require.NoError(t, rs.Scan(&pos, &agent, &sid, &kind, &payload, &forWhom, &trace, &at, &rekey))
			rows = append(rows, row{pos, agent})
		}
	}()
	require.Len(t, rows, 500)
	const cols = `e.pos, e.agent_id, a.session_id, e.kind, e.payload, e.for_whom, e.trace_context, e.created_at, e.rekey`
	const where = ` WHERE e.agent_id = ? AND e.pos < ? AND e.pos > ? AND e.for_whom <> '@none' ORDER BY e.pos DESC LIMIT ?`
	rungs := []struct{ name, sql string }{
		{"SELECT 1 (no table)", `SELECT 1`},
		{"outbox_event alone, the position", `SELECT e.pos FROM outbox_event e` + where},
		{"outbox_event alone, the columns the read uses", `SELECT e.pos, e.agent_id, e.kind, e.for_whom, e.trace_context, e.created_at FROM outbox_event e` + where},
		{"the view outbox_read (blob, agent, session joined)", `SELECT e.pos, e.agent_id, e.kind, e.payload, e.for_whom, e.trace_context, e.created_at, e.rekey FROM outbox_read e` + where},
		{"the store's statement: the view and agent again", `SELECT ` + cols + ` FROM outbox_read e JOIN agent a ON a.id = e.agent_id` + where},
	}
	for _, r := range rungs {
		if r.sql != `SELECT 1` {
			t.Logf("MEASURE k32 ladder plan for %q:\n%s", r.name, strings.Join(sqlitePlan(t, s, r.sql, rows[0].agent, rows[0].pos, rows[0].pos-1, 64), "\n"))
		}
	}
	args := func(sql string, r row, low int64) []any {
		if sql == `SELECT 1` {
			return nil
		}
		return []any{r.agent, r.pos, low, 64}
	}
	var b strings.Builder
	b.WriteString(kbHeader + "\n")
	for _, r := range rungs {
		for _, mode := range []struct {
			prepared bool
			group    string
		}{{false, "all 500"}, {true, "all 500"}, {false, "the 490 with a row of the stream before them in the read"}, {true, "the 490 with a row of the stream before them in the read"},
			{false, "the 10 first of an actor"}, {true, "the 10 first of an actor"}} {
			prepared := mode.prepared
			f := func() {
				tx, err := s.DB().Begin()
				require.NoError(t, err)
				defer tx.Rollback()
				last := map[string]int64{}
				var ps *sql.Stmt
				if prepared {
					ps, err = tx.Prepare(r.sql)
					require.NoError(t, err)
					defer ps.Close()
				}
				for _, x := range rows {
					first := last[x.agent] == 0
					if (mode.group == "the 10 first of an actor" && !first) || (strings.HasPrefix(mode.group, "the 490") && first) {
						last[x.agent] = x.pos
						continue
					}
					a := args(r.sql, x, last[x.agent])
					var rs *sql.Rows
					if prepared {
						rs, err = ps.Query(a...)
					} else {
						rs, err = tx.Query(r.sql, a...)
					}
					require.NoError(t, err)
					for rs.Next() {
					}
					require.NoError(t, rs.Err())
					rs.Close()
					last[x.agent] = x.pos
				}
			}
			for range 5 {
				f()
			}
			var runs []kbSample
			for range 3 {
				var ss []kbSample
				for range 20 {
					ss = append(ss, kbMeasure(f))
				}
				runs = append(runs, kbMean(ss))
			}
			how := "unprepared"
			if prepared {
				how = "prepared once"
			}
			fmt.Fprintf(&b, "%s\n", kbRow(r.name+", "+how+", "+mode.group, kbMedian(runs)))
		}
	}
	t.Logf("MEASURE k32 ladder (500 statements; GOMAXPROCS %d):\n%s", runtime.GOMAXPROCS(0), b.String())
}

// TestMeasureK32Postgres is the sweeper's read of 500 rows on an embedded
// Postgres 17 as built, behind 500, 5,000 and 50,000 deliverable rows (the
// harness's cells: 9,000 positions of history, 50 sessions, 50 replies a
// commit): the store's call timed by the wall clock (warm connection, the
// median of 3 runs of MEASURE_READS), and one call on a fresh connection
// after warmup calls with auto_explain's ANALYZE and BUFFERS on, nested
// statements included: every statement the call ran, grouped by its text,
// its calls, its time and its shared buffers hit. auto_explain's timing makes
// the call slower than the plain one; the groups are read as shares of it.
//
//	MEASURE_K32_DIR=<dir> go test -tags measure -run '^TestMeasureK32Postgres$' -count=1 -v -timeout 40m ./tests/load/
func TestMeasureK32Postgres(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 20)
	warmup := measureEnv(t, "MEASURE_WARMUP", 10)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	dir := os.Getenv("MEASURE_K32_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	require.NoError(t, os.MkdirAll(dir, 0o755))
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b strings.Builder
	b.WriteString("| History | Deliverable rows behind | The call, plain (median of 3 runs of means) | The call under auto_explain | Statements run | Buffers hit (the call's) |\n|---|---|---|---|---|---|\n")
	for _, c := range []backlogCell{{9000, 500, 0}, {9000, 5000, 0}, {9000, 50000, 0}} {
		t.Run(c.name(), func(t *testing.T) {
			ctx := context.Background()
			pool := integtest.NewPool(t, url)
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			db, _ := seedBacklog(t, s, c)
			_, err = pool.Exec(ctx, `ANALYZE`)
			require.NoError(t, err)
			q := db.sweepQuery()
			got, err := s.StreamBacklog(ctx, q)
			require.NoError(t, err)
			require.Len(t, got, 500)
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
			parts := kbPGParts(t, pool, db, warmup, reads)
			t.Logf("MEASURE k32 pg %s plain parts (statements of the procedure run alone, warm connection, mean of %d x %d):\n%s", c.name(), runs, reads, parts)
			notices := kbExplainAll(t, pool, db, warmup)
			fn := filepath.Join(dir, fmt.Sprintf("pg-h%d-d%d-notices.txt", c.history, c.deliverable))
			require.NoError(t, os.WriteFile(fn, []byte(strings.Join(notices, "\n=====\n")), 0o644))
			groups, total, hits := kbGroupNotices(notices)
			t.Logf("MEASURE k32 pg %s: plain mean per run %v; %d statements logged, %s, buffers hit %d; notices in %s\n%s", c.name(), means, len(notices), total, hits, fn, groups)
			fmt.Fprintf(&b, "| %d (head %d) | %d | %s | %s | %d | %d |\n", c.history, db.head, c.deliverable, median(means), total, len(notices), hits)
		})
	}
	t.Logf("MEASURE k32 pg:\n%s", b.String())
}

// kbExplainAll is every notice auto_explain gives for one call of the
// sweeper's read on a fresh connection that made warmup calls first.
func kbExplainAll(t *testing.T, pool *pgxpool.Pool, db sweepDB, warmup int) []string {
	t.Helper()
	ctx := context.Background()
	var notices []string
	cfg := pool.Config().ConnConfig.Copy()
	cfg.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) { notices = append(notices, n.Message) }
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer conn.Close(ctx)
	call := `SELECT * FROM stream_backlog('', '', 0, false, $1, 500)`
	for range warmup {
		rows, err := conn.Query(ctx, call, db.olderThan())
		require.NoError(t, err)
		rows.Close()
	}
	for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = 0`, `SET auto_explain.log_analyze = on`,
		`SET auto_explain.log_buffers = on`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`} {
		_, err := conn.Exec(ctx, set)
		require.NoError(t, err)
	}
	notices = nil
	rows, err := conn.Query(ctx, call, db.olderThan())
	require.NoError(t, err)
	rows.Close()
	return notices
}

var (
	kbDurRe  = regexp.MustCompile(`duration: ([0-9.]+) ms`)
	kbHitRe  = regexp.MustCompile(`Buffers: shared hit=(\d+)`)
	kbQueryR = regexp.MustCompile(`(?s)Query Text: (.*?)\n[A-Z][A-Za-z ]+(  |\n|\()`)
)

// kbGroupNotices groups the notices by the first 90 characters of their
// statement's text.
func kbGroupNotices(notices []string) (table string, total string, hits int) {
	type g struct {
		text  string
		calls int
		ms    float64
		hit   int
	}
	var order []string
	groups := map[string]*g{}
	var sum float64
	for _, n := range notices {
		text := "?"
		if i := strings.Index(n, "Query Text: "); i >= 0 {
			text = n[i+len("Query Text: "):]
			if j := strings.Index(text, "\n"); j >= 0 {
				text = text[:j]
			}
			text = strings.Join(strings.Fields(text), " ")
			if len(text) > 90 {
				text = text[:90]
			}
		}
		var ms float64
		if m := kbDurRe.FindStringSubmatch(n); m != nil {
			ms, _ = strconv.ParseFloat(m[1], 64)
		}
		hit := 0
		if m := kbHitRe.FindStringSubmatch(n); m != nil {
			hit, _ = strconv.Atoi(m[1])
		}
		x := groups[text]
		if x == nil {
			x = &g{text: text}
			groups[text] = x
			order = append(order, text)
		}
		x.calls++
		x.ms += ms
		x.hit += hit
	}
	var b strings.Builder
	for _, k := range order {
		x := groups[k]
		fmt.Fprintf(&b, "  calls %5d  %9.3f ms  hit %8d  %s\n", x.calls, x.ms, x.hit, x.text)
	}
	if x := groups["SELECT * FROM stream_backlog('', '', 0, false, $1, 500)"]; x != nil {
		sum = x.ms
		hits = x.hit
	}
	return b.String(), fmt.Sprintf("%.1f ms", sum), hits
}

// kbPGParts runs, plain (no auto_explain), the parts of the sweeper's read as
// statements of their own on one connection with the procedure's settings:
// the page with the binding match (the procedure's loop statement over the
// chunk, one chunk of 500), the page alone (the same without the lateral
// that matches a binding), and _stream_prev for each stream binding of the
// page (the chain's one call per binding). The rest of the call (the
// others, the chain, the final join, the transport) is not run alone.
func kbPGParts(t *testing.T, pool *pgxpool.Pool, db sweepDB, warmup, reads int) string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	require.NoError(t, err)
	defer conn.Close(ctx)
	for _, set := range []string{`SET plan_cache_mode = force_generic_plan`, `SET enable_seqscan = off`} {
		_, err := conn.Exec(ctx, set)
		require.NoError(t, err)
	}
	const from = `FROM _stream_backlog_undelivered_chunk($1::bigint, $2::timestamptz, $3::integer) c
	  JOIN agent a ON a.id = c.agent_id
	  LEFT JOIN session s ON s.id = a.session_id
	  LEFT JOIN ledger_blob lb ON lb.sha = c.payload_ref
	  CROSS JOIN LATERAL (SELECT (CASE WHEN c.pos <= s.fork_end THEN _fork_rekey(lb.body, s.fork_ids) ELSE lb.body END)::jsonb AS payload) p`
	withMatch := `SELECT c.pos, c.kind, c.for_whom, c.trace_context, c.created_at, a.session_id, p.payload, g.id, g.target_stream ` + from + `
	  LEFT JOIN LATERAL (SELECT b.id, b.target_stream FROM binding b
	                      WHERE b.session_id = a.session_id AND b.target_stream <> ''
	                        AND _binding_types(b, 'outbox', c.kind, p.payload) AND _binding_depth(b, a) IS NOT NULL
	                      ORDER BY b.id LIMIT 1) g ON true
	 ORDER BY c.pos`
	pageOnly := `SELECT c.pos, c.kind, c.for_whom, c.trace_context, c.created_at, a.session_id, p.payload ` + from + ` ORDER BY c.pos`
	run := func(sql string, each func(pgx.Rows)) func() {
		return func() {
			rows, err := conn.Query(ctx, sql, int64(0), db.olderThan(), 500)
			require.NoError(t, err)
			for rows.Next() {
				each(rows)
			}
			require.NoError(t, rows.Err())
		}
	}
	first := map[string]int64{}
	n := 0
	run(withMatch, func(r pgx.Rows) {
		var pos int64
		var kind, forWhom, trace, sid string
		var at time.Time
		var payload []byte
		var bid, stream *string
		require.NoError(t, r.Scan(&pos, &kind, &forWhom, &trace, &at, &sid, &payload, &bid, &stream))
		n++
		if bid != nil {
			if lo, ok := first[*bid]; !ok || pos < lo {
				first[*bid] = pos
			}
		}
	})()
	require.Equal(t, 500, n)
	timed := func(f func()) time.Duration {
		for range warmup {
			f()
		}
		var ms []time.Duration
		for range 3 {
			began := time.Now()
			for range reads {
				f()
			}
			ms = append(ms, time.Since(began)/time.Duration(reads))
		}
		return median(ms)
	}
	tWith := timed(run(withMatch, func(r pgx.Rows) {
		var pos int64
		var kind, forWhom, trace, sid string
		var at time.Time
		var payload []byte
		var bid, stream *string
		_ = r.Scan(&pos, &kind, &forWhom, &trace, &at, &sid, &payload, &bid, &stream)
	}))
	tPage := timed(run(pageOnly, func(r pgx.Rows) {
		var pos int64
		var kind, forWhom, trace, sid string
		var at time.Time
		var payload []byte
		_ = r.Scan(&pos, &kind, &forWhom, &trace, &at, &sid, &payload)
	}))
	prev := func() {
		for bid, lo := range first {
			var got int64
			require.NoError(t, conn.QueryRow(ctx, `SELECT _stream_prev(b, $2) FROM binding b WHERE b.id = $1`, bid, lo).Scan(&got))
		}
	}
	tPrev := timed(prev)
	return fmt.Sprintf("  page alone (the chunk of 500 joined to agent, session and blob): %s\n  page with the binding match (the lateral over binding, _binding_types and _binding_depth per row): %s\n  _stream_prev, once per stream binding of the page (%d bindings): %s",
		tPage, tWith, len(first), tPrev)
}
