//go:build measure

package load_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/plantest"
)

// The pump's page's recorded red (TestThePumpsPageOnAnSQLWrittenSeedReadsAsRecorded,
// store/postgres/plans/streams/pump_page_test.go: the page step reading the
// subject's delivered history by outbox_pos_idx after ANALYZE) was shown on
// a seed that writes the outbox by SQL inserts and marks it with one bulk
// UPDATE, which no store path does. This is one bounded look for a
// sequence a node writes that reaches it, every row written and marked
// through the store's own calls, the store as built:
//
//   - outage: the subject's history and every other session's rows written
//     with nothing delivered (no follower, the stream's deliveries
//     failing), then marked by the sweeper's path (StreamBacklog of every
//     session, 500 at a time, then MarkDelivered of each row, until none is
//     left);
//   - fork and import: the subject's history delivered the pump's way,
//     then copied by ForkSession at its head and by ImportSession of its
//     archive (the rows already delivered: what do they write into the
//     partial indexes?), each copy's root then writing the backlog;
//   - slow follower: the subject's turns written while its marks are held
//     back, its backlog marked in order every 100 turns.
//
// The other sessions are 1,000 exposed roots replying once a round for 20
// rounds (in the outage undelivered with the subject; otherwise marked in
// bulk by mark_delivered each round), the subject's history spread over
// the rounds. Each subject at MEASURE_PPS_HISTORIES (1,200 and 12,000),
// then its backlog of 5 by its commit, then ANALYZE: the partial indexes'
// pages against their live rows, and the pump's read of the subject on a
// connection's first call, its kept plan (11th) and the generic plan, the
// page step's reads of the outbox (rows read, removed by its filter, the
// index). A page step reading more than the backlog is reported as the
// red.
//
//	go test -tags measure -p 1 -run '^TestMeasurePostgresPumpPageSequences$' -count=1 -v -timeout 120m ./tests/load/
func TestMeasurePostgresPumpPageSequences(t *testing.T) {
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	ctx := context.Background()
	const rounds, backlog = 20, 5
	var b strings.Builder
	b.WriteString("| Sequence | History | Subject | outbox_unpumped_agent_pos_idx pages / live rows | outbox_unpumped_pos_idx pages / live rows | Plan | Page step: outbox rows read (removed) | Paths | Verdict |\n|---|---|---|---|---|---|---|---|---|\n")
	reds := 0
	for _, history := range measureInts(t, "MEASURE_PPS_HISTORIES", []int{1200, 12000}) {
		for _, seq := range []string{"outage", "fork and import", "slow follower"} {
			t.Run(fmt.Sprintf("%s/%d", seq, history), func(t *testing.T) {
				began := time.Now()
				pool := plantest.NewPlanPool(t, url)
				others := otherIDs(1000)
				d := openBTDB(t, ctx, pool, plantest.Candidate{}, append([]string{"L"}, others...), func(*btDB) {})
				share := history / rounds
				outage := seq == "outage"
				for r := 1; r <= rounds; r++ {
					require.NoError(t, btParallel(append([]string{"L"}, others...), 6, func(sid string) error {
						if sid != "L" {
							_, err := d.turn(ctx, sid, d.replies(sid, 1), false)
							return err
						}
						for i := range share {
							switch seq {
							case "outage":
								if _, err := d.turn(ctx, sid, d.replies(sid, 1), false); err != nil {
									return err
								}
							case "fork and import":
								if _, err := d.turn(ctx, sid, d.replies(sid, 1), true); err != nil {
									return err
								}
							case "slow follower":
								if _, err := d.turn(ctx, sid, d.replies(sid, 1), false); err != nil {
									return err
								}
								if (i+1)%100 == 0 || i == share-1 {
									if err := deliverAll(ctx, d, "L"); err != nil {
										return err
									}
								}
							}
						}
						return nil
					}))
					if !outage {
						plantest.MarkAllDelivered(t, pool, `r.session_id LIKE 'o%'`)
					}
				}
				if outage {
					// the sweeper's path: every session's backlog, 500 at a time
					swept := 0
					for {
						rows, err := d.s.StreamBacklog(ctx, domain.StreamQuery{Limit: 500})
						require.NoError(t, err)
						if len(rows) == 0 {
							break
						}
						for _, e := range rows {
							require.NoError(t, d.s.MarkDelivered(ctx, e.Binding, e.Pos, d.at))
						}
						swept += len(rows)
					}
					t.Logf("MEASURE pps outage/%d: the sweeper's path marked %d rows", history, swept)
				}
				subjects := []string{"L"}
				if seq == "fork and import" {
					before := partialSizes(t, pool)
					var head int64
					require.NoError(t, pool.QueryRow(ctx, `SELECT session_head('L')`).Scan(&head))
					_, err := d.s.ForkSession(ctx, domain.ForkCmd{From: "L", At: head, NewID: "F", AgentIDs: map[string]string{"L-root": "F-root"}, By: "op"}, d.at)
					require.NoError(t, err)
					afterFork := partialSizes(t, pool)
					snap, err := domain.SessionSnapshotOf(ctx, d.s, domain.SnapshotQuery{SessionIDs: []string{"L"}, Ledger: true, Outside: true, Bindings: true})
					require.NoError(t, err)
					arc := domain.Archive{Session: snap.Session, Head: snap.Head, Actors: snap.Agents, Bindings: snap.Bindings, Entries: snap.Entries, Outside: snap.Outside}
					for _, ag := range snap.Agents {
						own, err := d.s.ActorLedger(ctx, "L", ag.ID, 0, 0, false)
						require.NoError(t, err)
						arc.Index = append(arc.Index, domain.IndexRowsOf(ag.ID, own)...)
					}
					binds := map[string]string{}
					for _, bd := range snap.Bindings {
						binds[bd.ID] = "I-" + bd.ID
					}
					_, err = d.s.ImportSession(ctx, domain.ImportCmd{Archive: arc, NewID: "I", AgentIDs: map[string]string{"L-root": "I-root"}, BindingIDs: binds, By: "op"}, d.at)
					require.NoError(t, err)
					afterImport := partialSizes(t, pool)
					var forked, imported int
					require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE agent_id = 'F-root'), count(*) FILTER (WHERE agent_id = 'I-root') FROM outbox_event WHERE pumped_at IS NOT NULL`).Scan(&forked, &imported))
					t.Logf("MEASURE pps fork and import/%d: partial indexes before the fork %s; after it (%d rows copied delivered) %s; after the import (%d rows) %s",
						history, before, forked, afterFork, imported, afterImport)
					subjects = []string{"L", "F", "I"}
				}
				for _, sid := range subjects {
					_, err := d.turn(ctx, sid, []domain.Send{lineSend(1), lineSend(2), lineSend(3), lineSend(4), lineSend(5)}, false)
					require.NoError(t, err)
				}
				_, err := pool.Exec(ctx, `ANALYZE`)
				require.NoError(t, err)
				sizes := partialSizes(t, pool)
				for _, sid := range subjects {
					var delivered int
					require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event WHERE agent_id = $1 AND pumped_at IS NOT NULL`, btRoot(sid)).Scan(&delivered))
					first, kept, generic := planKinds(t, pool, fmt.Sprintf(`SELECT * FROM stream_backlog('%s', '', 0, false, NULL, 500)`, sid))
					for _, p := range []struct{ name, plans string }{{"first", first}, {"kept", kept}, {"generic", generic}} {
						page := pageStepOf(p.plans)
						o, _, paths, _ := bloatFacts(page)
						var read, removed int
						fmt.Sscanf(o, "%d (%d)", &read, &removed)
						verdict := "the backlog alone"
						if read+removed > backlog {
							verdict = "RED: more than the backlog"
							reds++
						}
						t.Logf("MEASURE pps plan %s/%d/%s/%s:\n%s", seq, history, sid, p.name, page)
						fmt.Fprintf(&b, "| %s | %d | %s (%d delivered) | %s | %s | %s | %s | %s | %s |\n", seq, history, sid, delivered, sizes[0], sizes[1], p.name, o, paths, verdict)
					}
				}
				t.Logf("MEASURE pps %s/%d done in %s (load %s)", seq, history, time.Since(began).Round(time.Second), loadAverage())
			})
		}
	}
	t.Logf("MEASURE pps table (%d reds):\n%s", reds, b.String())
}

// deliverAll marks sid's backlog the pump's way until none is left.
func deliverAll(ctx context.Context, d *btDB, sid string) error {
	for {
		rows, err := d.s.StreamBacklog(ctx, domain.StreamQuery{Session: sid, Limit: 500})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, e := range rows {
			if err := d.s.MarkDelivered(ctx, e.Binding, e.Pos, d.at); err != nil {
				return err
			}
		}
	}
}

// partialSizes is each partial index's blocks against the rows of its
// predicate, now.
func partialSizes(t *testing.T, pool *pgxpool.Pool) [2]string {
	t.Helper()
	var live int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM outbox_event WHERE pumped_at IS NULL AND for_whom <> '@none'`).Scan(&live))
	var out [2]string
	for i, idx := range []string{"outbox_unpumped_agent_pos_idx", "outbox_unpumped_pos_idx"} {
		var blocks int
		require.NoError(t, pool.QueryRow(context.Background(), `SELECT pg_relation_size($1::regclass) / current_setting('block_size')::int`, idx).Scan(&blocks))
		out[i] = fmt.Sprintf("%d / %d", blocks, live)
	}
	return out
}
