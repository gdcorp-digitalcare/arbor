//go:build measure

package load_test

import (
	"context"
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
)

// TestMeasureSQLiteUpkeepOutage is the upkeep plan's step 1, item 9: the
// outage shape's pump read on SQLite, to show it has no such defect. The
// database is aged as the Postgres outage seed is, every row through the
// store's own calls: 1,000 other sessions of 20 replies and a subject with
// MEASURE_UP_HISTORY (1,200 and 12,000) replies, nothing delivered, then the
// sweeper's path (StreamBacklog of 500, MarkDelivered of each) until none is
// left, then the subject's backlog of 5 lines. The pump's read
// (StreamQuery{Session, Limit: 500}, the median of 50), the plan of the
// statement the store runs for the subject's root (EXPLAIN QUERY PLAN, its
// text as store/sqlite's streamActorQuery builds it) and the index entries
// that statement's seek covers (a count of the subject's rows with the
// partial index named), as the outage leaves it, after ANALYZE (the store
// never runs one) and after a REINDEX of the two partial indexes.
func TestMeasureSQLiteUpkeepOutage(t *testing.T) {
	ctx := context.Background()
	at := coordtest.T0()
	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	var b strings.Builder
	b.WriteString("| Delivered | State | Outbox rows | Pages of outbox_unpumped_agent_pos_idx / outbox_unpumped_pos_idx | Pump's read (ms) | Plan of the subject's actor read | Index entries the seek covers |\n|---|---|---|---|---|---|---|\n")
	for _, history := range measureInts(t, "MEASURE_UP_HISTORY_LIST", []int{1200, 12000}) {
		t.Run(fmt.Sprintf("%d", history), func(t *testing.T) {
			s := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
			t.Cleanup(func() { _ = s.Close() })
			w := &sqliteBlobWriter{t: t, s: s, db: s.DB(), distinct: true}
			sids := append([]string{"L"}, upIDs(1000, true)...)
			for _, sid := range sids {
				root := sid + "-root"
				require.NoError(t, s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
					Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}},
					[]domain.Agent{{ID: root, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), Modules: exposed,
						MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}},
					[]domain.Message{{ID: root + "-boot", SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
			}
			began := time.Now()
			share := history / 20
			for range 20 {
				for _, sid := range sids {
					n := 1
					if sid == "L" {
						n = share
					}
					for range n {
						w.commit(sid+"-root", domain.Send{To: domain.ToOutside, Type: "reply", Body: w.body()})
					}
				}
			}
			swept := 0
			for {
				rows, err := s.StreamBacklog(ctx, domain.StreamQuery{Limit: 500})
				require.NoError(t, err)
				if len(rows) == 0 {
					break
				}
				for _, e := range rows {
					require.NoError(t, s.MarkDelivered(ctx, e.Binding, e.Pos, at))
				}
				swept += len(rows)
			}
			w.commit("L-root", upLines(5)...)
			var rows int
			require.NoError(t, w.db.QueryRow(`SELECT count(*) FROM outbox_event`).Scan(&rows))
			t.Logf("MEASURE sup %d: seeded in %s (load %s), %d outbox rows, %d swept", history, time.Since(began).Round(time.Second), loadAverage(), rows, swept)
			pump := func() error {
				got, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "L", Limit: 500})
				if err == nil && len(got) != 5 {
					err = fmt.Errorf("the pump's read returned %d rows", len(got))
				}
				return err
			}
			read := func(state string) {
				var ds []time.Duration
				for i := range 55 {
					t0 := time.Now()
					require.NoError(t, pump())
					if i >= 5 {
						ds = append(ds, time.Since(t0))
					}
				}
				plan := sqlitePlan(t, s, `SELECT e.pos, e.agent_id, a.session_id, e.kind, e.payload, e.for_whom, e.trace_context, e.created_at, e.rekey
					FROM outbox_read e JOIN agent a ON a.id = e.agent_id WHERE e.agent_id = ? AND e.for_whom <> '@none' AND e.pumped_at IS NULL AND e.pos > ? ORDER BY e.pos LIMIT ?`,
					"L-root", 0, 500)
				var entries int
				require.NoError(t, w.db.QueryRow(`SELECT count(*) FROM outbox_event INDEXED BY outbox_unpumped_agent_pos_idx WHERE agent_id = ? AND pos > 0 AND pumped_at IS NULL AND for_whom <> '@none'`, "L-root").Scan(&entries))
				pages := func(name string) string {
					var n int
					if err := w.db.QueryRow(`SELECT count(*) FROM dbstat WHERE name = ?`, name).Scan(&n); err != nil {
						return "n/a"
					}
					return fmt.Sprintf("%d", n)
				}
				pg := pages("outbox_unpumped_agent_pos_idx") + " / " + pages("outbox_unpumped_pos_idx")
				fmt.Fprintf(&b, "| %d | %s | %d | %s | %s | %s | %d |\n", history, state, rows, pg, ms(median(ds)), strings.Join(plan, "; "), entries)
				t.Logf("MEASURE sup %d %s: pages %s; read %s ms; plan %s; %d entries", history, state, pg, ms(median(ds)), strings.Join(plan, "; "), entries)
			}
			read("as the outage leaves it")
			_, err := w.db.Exec(`ANALYZE`)
			require.NoError(t, err)
			read("after ANALYZE")
			_, err = w.db.Exec(`REINDEX outbox_unpumped_agent_pos_idx`)
			require.NoError(t, err)
			_, err = w.db.Exec(`REINDEX outbox_unpumped_pos_idx`)
			require.NoError(t, err)
			read("after REINDEX of both partial indexes")
		})
	}
	t.Logf("MEASURE sup table:\n%s", b.String())
}
