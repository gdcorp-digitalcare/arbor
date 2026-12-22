//go:build measure

package load_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// TestMeasureSQLiteBlobJoin is SQLite's pump and heal reads at the sizes
// of TestMeasurePostgresBlobJoin, for comparison: the pump's session (an
// exposed root and a peer, nine positions a turn) at
// MEASURE_BLOB_POSITIONS (default 100,1000,9000), then other sessions'
// delivered replies (100 sessions, 50 a commit) to the row count that puts
// MEASURE_BLOB_TOTALS (default 1000,10000,100000) rows in ledger_blob when
// every reply is distinct; each cell with every reply distinct and with
// every reply one body (the same rows, one blob). The store's file is
// opened once and its statements are the store's (SQLite runs no ANALYZE
// here, as the store never does). Each cell: the pump's read
// (StreamBacklog{Session, Limit: 500}, the session's last reply not yet
// delivered), the heal's (Stream, After, Delivered, Limit 100) one row and
// 100 rows behind, each read's time as blobRead takes it; and the plan of
// the statement the store runs for one actor (streamActorQuery's text,
// copied: EXPLAIN QUERY PLAN), its read of ledger_blob. It asserts nothing
// about the values.
//
//	go test -tags measure -run '^TestMeasureSQLiteBlobJoin$' -count=1 -v -timeout 120m ./tests/load/
func TestMeasureSQLiteBlobJoin(t *testing.T) {
	positions := measureInts(t, "MEASURE_BLOB_POSITIONS", []int{100, 1000, 9000})
	totals := measureInts(t, "MEASURE_BLOB_TOTALS", []int{1000, 10000, 100000})
	var b strings.Builder
	b.WriteString("| Session positions | Bodies | Outbox rows / blobs | Pump's read | Heal, one row behind | Heal, 100 rows behind (rows) | Plan of one actor's read: ledger_blob |\n|---|---|---|---|---|---|---|\n")
	for _, pos := range positions {
		for _, bodies := range []string{"distinct", "same"} {
			t.Run(fmt.Sprintf("positions=%d/bodies=%s", pos, bodies), func(t *testing.T) {
				ctx := context.Background()
				s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
				t.Cleanup(func() { _ = s.Close() })
				w := &sqliteBlobWriter{t: t, s: s, db: s.DB(), distinct: bodies == "distinct"}
				w.session(pos)
				others := 0
				for _, total := range totals {
					// the rows that put total blobs in ledger_blob when every
					// reply is its own: the session's replies and steps' entry
					// counted, the rest other sessions'
					want := total - (pos/9 + 2) - others
					if want > 0 {
						w.others((want + 49) / 50 * 50)
						others += (want + 49) / 50 * 50
					}
					w.reply()
					var rows, blobs int
					require.NoError(t, w.db.QueryRow(`SELECT (SELECT count(*) FROM outbox_event), (SELECT count(*) FROM ledger_blob)`).Scan(&rows, &blobs))
					pump := func() error {
						got, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: pumpSID, Limit: 500})
						if err == nil && len(got) != 1 {
							err = fmt.Errorf("the pump's read returned %d rows", len(got))
						}
						return err
					}
					pt := blobRead(t, pump)
					rs, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: pumpSID, Stream: pumpRoot, Delivered: true})
					require.NoError(t, err)
					heal := func(back int) (time.Duration, int) {
						back = min(back, len(rs)-1)
						q := domain.StreamQuery{Session: pumpSID, Stream: pumpRoot, After: rs[len(rs)-1-back].Pos, Delivered: true, Limit: 100}
						var n int
						d := blobRead(t, func() error { got, err := s.StreamBacklog(ctx, q); n = len(got); return err })
						return d, n
					}
					h1, _ := heal(1)
					h100, n100 := heal(100)
					plan := sqlitePlan(t, s, `SELECT e.pos, e.agent_id, a.session_id, e.kind, e.payload, e.for_whom, e.trace_context, e.created_at, e.rekey
						FROM outbox_read e JOIN agent a ON a.id = e.agent_id WHERE e.agent_id = ? AND e.for_whom <> '@none' AND e.pumped_at IS NULL AND e.pos > ? ORDER BY e.pos LIMIT ?`,
						pumpRoot, 0, 500)
					var blobPlan []string
					for _, l := range plan {
						if strings.Contains(l, " b ") || strings.Contains(l, "ledger_blob") || strings.HasSuffix(l, " b") {
							blobPlan = append(blobPlan, strings.TrimSpace(l))
						}
					}
					t.Logf("MEASURE sqlite blob join positions=%d bodies=%s rows=%d blobs=%d pump=%s heal1=%s heal100=%s (%d)\n%s", pos, bodies, rows, blobs, pt, h1, h100, n100, strings.Join(plan, "\n"))
					fmt.Fprintf(&b, "| %d | %s | %d / %d | %s | %s | %s (%d) | %s |\n", pos, bodies, rows, blobs, pt, h1, h100, n100, strings.Join(blobPlan, "; "))
					w.deliver()
				}
			})
		}
	}
	t.Logf("MEASURE sqlite blob join (no ANALYZE):\n%s", b.String())
}

// sqliteBlobWriter writes the pump's session and other sessions' rows on a
// SQLite store through its own calls.
type sqliteBlobWriter struct {
	t        *testing.T
	s        *sqlite.Store
	db       *sql.DB
	distinct bool
	n        int
}

func (w *sqliteBlobWriter) body() []byte {
	w.n++
	if !w.distinct {
		return []byte(`{"text":"a reply"}`)
	}
	return []byte(fmt.Sprintf(`{"text":"reply %07d %s"}`, w.n, strings.Repeat("x", 40)))
}

func (w *sqliteBlobWriter) commit(id string, sends ...domain.Send) {
	ctx := context.Background()
	at := coordtest.T0()
	c, ok, err := w.s.ClaimAgent(ctx, id, "seed-node", 24*time.Hour, at)
	require.NoError(w.t, err)
	require.True(w.t, ok, "claim %s", id)
	st := domain.Step{Recorded: []byte(`[{"type":"message","role":"assistant","content":"a turn"}]`), Send: sends, State: []byte(`{}`), Done: true}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	if c.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	require.NoError(w.t, w.s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: "seed-node", Out: st}, at))
}

func (w *sqliteBlobWriter) deliver() {
	ctx := context.Background()
	rows, err := w.s.StreamBacklog(ctx, domain.StreamQuery{Session: pumpSID})
	require.NoError(w.t, err)
	for _, e := range rows {
		require.NoError(w.t, w.s.MarkDelivered(ctx, e.Binding, e.Pos, coordtest.T0()))
	}
}

func (w *sqliteBlobWriter) reply() {
	w.commit(pumpRoot, domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
}

// session is the pump's session as newPumpSession writes it, its replies
// by body().
func (w *sqliteBlobWriter) session(positions int) {
	ctx := context.Background()
	at := coordtest.T0()
	const ttl = 24 * time.Hour
	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	agents := []domain.Agent{
		{ID: pumpRoot, SessionID: pumpSID, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), Modules: exposed,
			Granted: []domain.Address{domain.Address(pumpPeer)}, MaxLifetimeAt: at.Add(ttl), CreatedAt: at},
		{ID: pumpPeer, SessionID: pumpSID, DefinitionURN: "seed:peer:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			Granted: []domain.Address{domain.Address(pumpRoot)}, MaxLifetimeAt: at.Add(ttl), CreatedAt: at},
	}
	boots := []domain.Message{
		{ID: pumpRoot + "-boot", SessionID: pumpSID, ToAgent: pumpRoot, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
		{ID: pumpPeer + "-boot", SessionID: pumpSID, ToAgent: pumpPeer, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
	}
	require.NoError(w.t, w.s.CreateSession(ctx, domain.Session{ID: pumpSID, EntryAgent: pumpRoot, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, agents, boots, nil))
	for turn := 1; turn <= positions/9; turn++ {
		for _, a := range []struct{ id, other string }{{pumpRoot, pumpPeer}, {pumpPeer, pumpRoot}} {
			sends := []domain.Send{
				{To: domain.Address(a.other), Type: string(domain.KindPeerMsg), Body: []byte(`{"text":"a note"}`)},
				domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: []byte(`{}`)}),
			}
			if a.id == pumpRoot {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
			}
			w.commit(a.id, sends...)
			if a.id == pumpRoot {
				w.deliver()
			}
		}
	}
	w.commit(pumpPeer)
}

// others writes rows delivered replies of other sessions (100 sessions,
// each an exposed root, 50 a commit).
func (w *sqliteBlobWriter) others(rows int) {
	ctx := context.Background()
	at := coordtest.T0()
	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	for i := range 100 {
		sid := fmt.Sprintf("o-%d", i)
		var n int
		require.NoError(w.t, w.db.QueryRow(`SELECT count(*) FROM session WHERE id = ?`, sid).Scan(&n))
		if n > 0 {
			continue
		}
		root := sid + "-root"
		require.NoError(w.t, w.s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}},
			[]domain.Agent{{ID: root, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), Modules: exposed,
				MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}},
			[]domain.Message{{ID: root + "-boot", SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
	}
	for c := 0; c*50 < rows; c++ {
		var sends []domain.Send
		for range min(50, rows-c*50) {
			sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
		}
		w.commit(fmt.Sprintf("o-%d-root", c%100), sends...)
	}
	_, err := w.db.Exec(`UPDATE outbox_event SET pumped_at = ? WHERE pumped_at IS NULL AND agent_id LIKE 'o-%'`, at.UnixNano())
	require.NoError(w.t, err)
}
