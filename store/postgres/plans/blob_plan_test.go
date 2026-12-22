//go:build integration

package plans_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The statements of the sweeper's read that join ledger_blob read the
// blobs they name by their key (docs/tasks.md K-25, docs/read-write.md
// §4.6): every ledger_blob node of every statement of the read is an index
// scan of ledger_blob_pkey, none a Seq Scan, and the rows the statement
// reads of ledger_blob are no more than the page it returned, whatever
// the statistics were when the plan was made and however many blobs the
// table has grown to since. The row's shape: every reply its own blob
// ("distinct bodies"), the plan kept from a quiet database whose replies
// shared one body ("few blobs kept": an ANALYZE that saw one blob, a
// connection's twelve sweeps, then an outage of 1,000 delivered and 600
// undelivered replies, each its own blob, written through the store), and
// the control that has distinct bodies from its first row; with no
// statistics and after the test's own ANALYZE; the plan kept through the
// outage, a first call, the fresh connection's kept plan and the generic
// plan. Until the sequential scans were turned off on the procedures
// (docs/read-write.md §4.6) a kept plan joined ledger_blob by a Seq Scan
// per row (49,752 rows a loop, 500 loops: 4.42 s a call).
func TestTheSweepersStatementsReadTheBlobsByKeyWhateverTheBodies(t *testing.T) {
	for _, shape := range []string{"few blobs kept", "distinct from the start"} {
		for _, analyzed := range []bool{false, true} {
			name := fmt.Sprintf("%s, analyzed %v", shape, analyzed)
			t.Run(name, func(t *testing.T) {
				ctx := plantest.ReadGuard(t)
				pool := newPlanPool(t)
				s, err := postgres.NewCoordinationStore(ctx, pool)
				require.NoError(t, err)
				w := &blobWriter{t: t, s: s, distinct: shape == "distinct from the start"}
				for i := range 20 {
					w.chatty(fmt.Sprintf("other-%d", i), 4, 0)
				}
				w.chatty("mine", 4, 5)
				if analyzed {
					_, err := pool.Exec(ctx, `ANALYZE`)
					require.NoError(t, err)
					plantest.AnalyzedByTheTest(t, pool)
				} else {
					plantest.NeverAnalyzed(t, pool)
				}
				older := coordtest.T0().Add(time.Hour)
				call := `SELECT * FROM stream_backlog('', '', 0, false, $1, 500)`
				// the connection's twelve quiet sweeps, then the outage
				// written (through the store, on other connections), then
				// the same connection's sweep: the plan it kept
				calls := plantest.ExplainedCallsEach(t, pool, "auto", 13, func(i int) (string, []any) {
					if i == 12 {
						w.distinct = true
						w.outage(30, 1000, 600)
					}
					return call, []any{older}
				})
				got, err := s.StreamBacklog(ctx, domain.StreamQuery{OlderThan: older, Limit: 500})
				require.NoError(t, err)
				require.Len(t, got, 500)
				var blobs int
				require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM ledger_blob`).Scan(&blobs))
				assert.Greater(t, blobs, 3*len(got), "a table that would show a scan: more blobs than the page's rows")
				if !analyzed {
					plantest.NeverAnalyzed(t, pool)
				} else {
					plantest.AnalyzedByTheTest(t, pool)
				}
				assertBlobsByKey(t, name+", the plan kept through the outage", calls[12], len(got))
				fresh := plantest.ProcedurePlans(t, pool, call, older)
				assertBlobsByKey(t, name+", a first call", fresh.First, len(got))
				assertBlobsByKey(t, name+", a fresh connection's kept plan", fresh.Kept, len(got))
				assertBlobsByKey(t, name+", the generic plan", fresh.Generic, len(got))
			})
		}
	}
}

var (
	blobScanRe   = regexp.MustCompile(`(Seq Scan|Index Only Scan|Index Scan|Bitmap Heap Scan|Bitmap Index Scan)( using (\S+))? on ledger_blob\b`)
	blobFilterRe = regexp.MustCompile(`Rows Removed by (?:Filter|Index Recheck): ([0-9]+)`)
)

// assertBlobsByKey is the check of the doc above on the plans of one call:
// each statement that reads ledger_blob reads it by ledger_blob_pkey, a
// Seq Scan nowhere, and no more rows than the returned page.
func assertBlobsByKey(t *testing.T, name string, plans []string, returned int) {
	t.Helper()
	statements := 0
	for _, p := range plans {
		lines := strings.Split(p, "\n")
		read := 0
		var nodes []string
		for i, l := range lines {
			m := blobScanRe.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			node := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "->"))
			nodes = append(nodes, node)
			assert.NotEqual(t, "Seq Scan", m[1], "%s: ledger_blob is never read by a Seq Scan: %s", name, node)
			assert.Equal(t, "ledger_blob_pkey", m[3], "%s: ledger_blob is read by its key: %s", name, node)
			a := plantest.PlanRowsRe.FindStringSubmatch(l)
			if a == nil {
				continue // never executed
			}
			rows, _ := strconv.Atoi(a[1])
			loops, _ := strconv.Atoi(a[2])
			removed := 0
			for _, n := range lines[i+1 : min(i+8, len(lines))] {
				if strings.Contains(n, "->") {
					break
				}
				if r := blobFilterRe.FindStringSubmatch(n); r != nil {
					v, _ := strconv.Atoi(r[1])
					removed += v
				}
			}
			read += (rows + removed) * loops
		}
		if len(nodes) == 0 {
			continue
		}
		statements++
		assert.LessOrEqual(t, read, returned, "%s: the rows the statement reads of ledger_blob against the %d it returned (by %s)\n%s",
			name, returned, strings.Join(nodes, "; "), p)
	}
	assert.Positive(t, statements, "%s: a statement of the read joins ledger_blob", name)
}

// blobWriter writes the seed through the store's own calls: a root's reply
// turn by turn, each delivered as the pump delivers it.
type blobWriter struct {
	t        *testing.T
	s        *postgres.CoordinationStore
	distinct bool
	n        int
}

func (w *blobWriter) body() []byte {
	w.n++
	if !w.distinct {
		return []byte(`{"text":"a reply"}`)
	}
	return []byte(fmt.Sprintf(`{"text":"reply %07d %s"}`, w.n, strings.Repeat("x", 40)))
}

func (w *blobWriter) session(id string) string {
	ctx := context.Background()
	at := coordtest.T0()
	root := domain.Agent{ID: id + "-root", SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	require.NoError(w.t, w.s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{root},
		[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
	return root.ID
}

func (w *blobWriter) commit(agent string, sends ...domain.Send) {
	w.commitRecording(agent, []byte(`[]`), sends...)
}

// steps writes steps from to to-1 of the session id (made at step 0), each
// recording an entry of its own (a blob each): the shape of a session whose
// snapshot reads every step.
func (w *blobWriter) steps(id string, from, to int) {
	root := id + "-root"
	if from == 0 {
		root = w.session(id)
	}
	for i := from; i < to; i++ {
		w.commitRecording(root, []byte(fmt.Sprintf(`[{"type":"message","role":"assistant","content":"step %d of %s %s"}]`, i, id, strings.Repeat("y", 40))))
	}
}

func (w *blobWriter) commitRecording(agent string, recorded []byte, sends ...domain.Send) {
	ctx := context.Background()
	at := coordtest.T0()
	c, ok, err := w.s.ClaimAgent(ctx, agent, "n", time.Hour, at)
	require.NoError(w.t, err)
	require.True(w.t, ok)
	st := domain.Step{Recorded: recorded, Send: sends, Done: true}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	if c.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	require.NoError(w.t, w.s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
	require.NoError(w.t, w.s.ReleaseLease(ctx, agent, c.Agent.Epoch))
}

// deliver is the pump's delivery of a session's rows.
func (w *blobWriter) deliver(id string) {
	ctx := context.Background()
	backlog, err := w.s.StreamBacklog(ctx, domain.StreamQuery{Session: id})
	require.NoError(w.t, err)
	for _, e := range backlog {
		require.NoError(w.t, w.s.MarkDelivered(ctx, e.Binding, e.Pos, coordtest.T0()))
	}
}

// chatty is a session whose root replied in each of turns turns, each
// delivered, then burst lines not delivered.
func (w *blobWriter) chatty(id string, turns, burst int) {
	root := w.session(id)
	for range turns {
		w.commit(root, domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
		w.deliver(id)
	}
	var sends []domain.Send
	for i := 1; i <= burst; i++ {
		sends = append(sends, domain.Send{To: domain.ToOutside, Type: "line", Body: w.body()})
	}
	if len(sends) > 0 {
		w.commit(root, sends...)
	}
}

// outage is sessions new sessions, delivered replies of theirs delivered
// and undelivered not, 50 a commit across the sessions.
func (w *blobWriter) outage(sessions, delivered, undelivered int) {
	var ids, roots []string
	for i := range sessions {
		id := fmt.Sprintf("o-%d", i)
		ids = append(ids, id)
		roots = append(roots, w.session(id))
	}
	write := func(rows int, deliver bool) {
		for c := 0; c*50 < rows; c++ {
			var sends []domain.Send
			for range min(50, rows-c*50) {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
			}
			w.commit(roots[c%len(roots)], sends...)
			if deliver {
				w.deliver(ids[c%len(ids)])
			}
		}
	}
	write(delivered, true)
	write(undelivered, false)
}
