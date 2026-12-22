//go:build measure

package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
)

// What the backward seek for a row's prev costs the pump's read on SQLite
// (streamPrev: without Delivered a row after the first of its binding in
// the read used to take the previous row of the read as its prev when the
// binding's position was below it; now it seeks, bounded by that row).
// The pump's read (StreamBacklog{Session, Limit: 500}) after a commit of
// one reply, of three sends and of a burst of 100, on a session whose
// delivered history is 20 rows and 12,000 rows, each read's time (median of
// MEASURE_SP_REPS, default 50) and the SQL statements it ran, counted by a
// driver that wraps the store's. Run on the tree with the shortcut and on
// the tree with the fix:
//
//	go test -tags measure -run '^TestMeasureStreamPrevCost$' -count=1 -v -timeout 60m ./store/sqlite/
func TestMeasureStreamPrevCost(t *testing.T) {
	reps := 50
	var rows []string
	for _, history := range []int{20, 12000} {
		s, stmts := openCounted(t)
		const sid, root = "mp-s", "mp-s-root"
		ctx := context.Background()
		at := coordtest.T0()
		exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}},
			[]domain.Agent{{ID: root, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), Modules: exposed,
				MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}},
			[]domain.Message{{ID: root + "-boot", SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
		n := 0
		commit := func(k int) {
			c, ok, err := s.ClaimAgent(ctx, root, "n", 24*time.Hour, at)
			require.NoError(t, err)
			require.True(t, ok)
			var sends []domain.Send
			for range k {
				n++
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"n":%d}`, n))})
			}
			st := domain.Step{Recorded: []byte(`[]`), Send: sends, State: []byte(`{}`), Done: true}
			for _, m := range c.Due {
				st.Consumed = append(st.Consumed, m.Seq)
			}
			if c.Agent.Status == domain.AgentInitializing {
				st.Status = domain.AgentRunning
			}
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
		}
		deliver := func() {
			es, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: sid})
			require.NoError(t, err)
			for _, e := range es {
				require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, at))
			}
		}
		for n < history {
			commit(1)
			deliver()
		}
		for _, cell := range []struct {
			name string
			k    int
		}{{"one reply", 1}, {"three sends", 3}, {"burst of 100", 100}} {
			var times []time.Duration
			var statements int64
			for r := range reps + 3 {
				commit(cell.k)
				before := stmts.Load()
				began := time.Now()
				got, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: sid, Limit: 500})
				took := time.Since(began)
				require.NoError(t, err)
				require.Len(t, got, cell.k)
				if r >= 3 {
					times = append(times, took)
					statements = stmts.Load() - before
				}
				deliver()
			}
			slices.Sort(times)
			rows = append(rows, fmt.Sprintf("| %d | %s | %.3f | %d |", history, cell.name, float64(times[len(times)/2].Microseconds())/1000, statements))
		}
	}
	load, _ := exec.Command("sysctl", "-n", "vm.loadavg").Output()
	t.Logf("MEASURE sqlite prev (load %s):\n| History | Commit read | Read ms (median of %d) | SQL statements a read |\n|---|---|---|---|\n%s", strings.TrimSpace(string(load)), reps, strings.Join(rows, "\n"))
}

// ---- a driver that counts the statements the store's driver runs ----

var countedSeq atomic.Int64

func openCounted(t *testing.T) (*Store, *atomic.Int64) {
	t.Helper()
	probe, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	base := probe.Driver()
	require.NoError(t, probe.Close())
	count := &atomic.Int64{}
	name := fmt.Sprintf("sqlite-counted-%d", countedSeq.Add(1))
	sql.Register(name, countingDriver{base: base, n: count})
	path := filepath.Join(t.TempDir(), "arbor.db")
	dsn := path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	db, err := sql.Open(name, dsn)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	s := &Store{db: db, path: path, workWatchers: map[int]*domain.NoticeMailbox{}, evictWatchers: map[int]chan domain.EvictNotice{}}
	require.NoError(t, s.migrate())
	t.Cleanup(func() { _ = db.Close() })
	return s, count
}

type countingDriver struct {
	base driver.Driver
	n    *atomic.Int64
}

func (d countingDriver) Open(name string) (driver.Conn, error) {
	c, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	return &countingConn{Conn: c, n: d.n}, nil
}

type countingConn struct {
	driver.Conn
	n *atomic.Int64
}

func (c *countingConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	c.n.Add(1)
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, q)
}

func (c *countingConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.n.Add(1)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}

func (c *countingConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.n.Add(1)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func (c *countingConn) BeginTx(ctx context.Context, o driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, o)
}

// The same read where the check has history to read: one reply of the root
// stuck undelivered at the bottom, history replies above it delivered, then
// a binding made with history (a forest binding of an instance, position 0)
// that takes the root's rows over, and five new replies; the pump's read
// returns the stuck row and the five, so every row after the first has a
// delivered row above its read's previous row. Each read's time (median of
// 50) and statements, at 1,200 and 12,000 delivered rows.
//
//	go test -tags measure -run '^TestMeasureStreamPrevHistoryCell$' -count=1 -v -timeout 40m ./store/sqlite/
func TestMeasureStreamPrevHistoryCell(t *testing.T) {
	var rows []string
	for _, history := range []int{1200, 12000} {
		s, stmts := openCounted(t)
		const sid, root = "mh-s", "mh-s-root"
		ctx := context.Background()
		at := coordtest.T0()
		exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}},
			[]domain.Agent{{ID: root, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), Modules: exposed,
				MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}},
			[]domain.Message{{ID: root + "-boot", SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
		n := 0
		commit := func(k int) {
			c, ok, err := s.ClaimAgent(ctx, root, "n", 24*time.Hour, at)
			require.NoError(t, err)
			require.True(t, ok)
			var sends []domain.Send
			for range k {
				n++
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"n":%d}`, n))})
			}
			st := domain.Step{Recorded: []byte(`[]`), Send: sends, State: []byte(`{}`), Done: true}
			for _, m := range c.Due {
				st.Consumed = append(st.Consumed, m.Seq)
			}
			if c.Agent.Status == domain.AgentInitializing {
				st.Status = domain.AgentRunning
			}
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
		}
		var stuck int64
		deliver := func() {
			es, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: sid})
			require.NoError(t, err)
			for _, e := range es {
				if stuck == 0 {
					stuck = e.Pos
				}
				if e.Pos != stuck {
					require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, at))
				}
			}
		}
		commit(1)
		deliver()
		for n < history+1 {
			commit(1)
			deliver()
		}
		inst := sid + "-inst"
		ia := domain.Agent{ID: inst, SessionID: sid, DefinitionURN: "seed:inst:1", Name: domain.InstanceName("inst", "k"), InstanceKey: "k", Modules: exposed,
			Status: domain.AgentInitializing, State: []byte(`{}`), MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
		_, _, err := s.EnsureRootInstance(ctx, domain.RootInstance{Agent: ia, Definition: "inst",
			Boot: domain.Message{ID: inst + "-boot", SessionID: sid, ToAgent: inst, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
			Bindings: []domain.Binding{{ID: "a-forest", Session: sid, Source: domain.BindingSource{Kind: domain.BindForest, Actor: inst, Descendants: true},
				Target: domain.BindingTarget{Stream: inst}, Made: domain.MadeByDefinition}}}, at)
		require.NoError(t, err)
		var times []time.Duration
		var statements int64
		for r := range 53 {
			commit(5)
			before := stmts.Load()
			began := time.Now()
			got, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: sid, Limit: 500})
			took := time.Since(began)
			require.NoError(t, err)
			require.Len(t, got, 6, "the stuck row and the five")
			if r >= 3 {
				times = append(times, took)
				statements = stmts.Load() - before
			}
			deliver()
		}
		slices.Sort(times)
		rows = append(rows, fmt.Sprintf("| %d | %.3f | %d |", history, float64(times[len(times)/2].Microseconds())/1000, statements))
	}
	load, _ := exec.Command("sysctl", "-n", "vm.loadavg").Output()
	t.Logf("MEASURE sqlite prev, history cell (load %s):\n| Delivered rows above the stuck row | Read ms (median of 50) | SQL statements a read |\n|---|---|---|\n%s", strings.TrimSpace(string(load)), strings.Join(rows, "\n"))
}

// The same read where the check's window is a backlog: one actor with N rows
// not yet delivered (no delivered row above any of them), drained by the
// pump's own reads (StreamBacklog{Session, Limit: 500}, runtime's pumpBatch),
// each page marked delivered as the pump does. Per page: the read's time
// and statements (the first page, the middle and the last, and the median
// of the pages); the whole drain's read time. N is 1,200 and 12,000.
//
//	go test -tags measure -run '^TestMeasureStreamPrevBacklogDrain$' -count=1 -v -timeout 40m ./store/sqlite/
func TestMeasureStreamPrevBacklogDrain(t *testing.T) {
	var rows []string
	for _, n := range []int{1200, 12000} {
		s, stmts := openCounted(t)
		const sid, root = "md-s", "md-s-root"
		ctx := context.Background()
		at := coordtest.T0()
		exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}},
			[]domain.Agent{{ID: root, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), Modules: exposed,
				MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}},
			[]domain.Message{{ID: root + "-boot", SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
		written := 0
		for written < n {
			c, ok, err := s.ClaimAgent(ctx, root, "n", 24*time.Hour, at)
			require.NoError(t, err)
			require.True(t, ok)
			var sends []domain.Send
			for range 100 {
				written++
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"n":%d}`, written))})
			}
			st := domain.Step{Recorded: []byte(`[]`), Send: sends, State: []byte(`{}`), Done: true}
			for _, m := range c.Due {
				st.Consumed = append(st.Consumed, m.Seq)
			}
			if c.Agent.Status == domain.AgentInitializing {
				st.Status = domain.AgentRunning
			}
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
		}
		var times []time.Duration
		var counts []int64
		var total time.Duration
		for {
			before := stmts.Load()
			began := time.Now()
			got, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: sid, Limit: 500})
			took := time.Since(began)
			require.NoError(t, err)
			if len(got) == 0 {
				break
			}
			times = append(times, took)
			counts = append(counts, stmts.Load()-before)
			total += took
			for _, e := range got {
				require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, at))
			}
		}
		sorted := slices.Clone(times)
		slices.Sort(sorted)
		ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
		rows = append(rows, fmt.Sprintf("| %d | %d | %.3f | %.3f | %.3f | %.3f | %d, %d | %.3f |", n, len(times), ms(times[0]), ms(times[len(times)/2]), ms(times[len(times)-1]), ms(sorted[len(sorted)/2]), counts[0], counts[len(counts)-1], ms(total)))
	}
	load, _ := exec.Command("sysctl", "-n", "vm.loadavg").Output()
	t.Logf("MEASURE sqlite prev, backlog drain (load %s):\n| Undelivered rows | Pages | First page ms | Middle page ms | Last page ms | Median page ms | Statements, first and last page | Drain ms (reads) |\n|---|---|---|---|---|---|---|---|\n%s", strings.TrimSpace(string(load)), strings.Join(rows, "\n"))
}
