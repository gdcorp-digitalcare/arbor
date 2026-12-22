//go:build measure

package load_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A tail's heal on Postgres (docs/read-write.md §4.6): StreamBacklog with
// the session, the root's stream, the tail's cursor, Delivered and a page
// of usecase.TailHealPage (100) rows (usecase/tail.go, healPage), as main
// runs it (_stream_backlog_general) and as built (_stream_backlog_stream),
// the two back to back on one database, cell by cell. Reproduce it with:
//
//	go test -tags measure -run '^TestMeasurePostgresHealStatement$' -count=1 -v -timeout 180m ./tests/load/
//
// MEASURE_HEAL_POSITIONS (default 1000,9000,90000) are the session's
// positions, MEASURE_PUMP_OTHERS (default 1000,9000,90000) the delivered
// rows of other sessions written after its history; MEASURE_READS,
// MEASURE_WARMUP and MEASURE_RUNS as the pump's tests. It asserts nothing
// about the values; it checks that main's read returns what the read as
// built returns.

// healCandidates are main (stream_backlog without the heal's case, so a
// heal runs _stream_backlog_general) and as built.
var healCandidates = []string{"main", "here"}

const healCase = "IF p_session <> '' AND p_delivered THEN"

// useHealCandidate puts c's dispatcher on the database (built, the
// dispatcher as the schema made it) and makes every connection plan again.
func useHealCandidate(t *testing.T, pool *pgxpool.Pool, built, c string) {
	t.Helper()
	def := built
	if c == "main" {
		i := strings.Index(built, healCase)
		require.GreaterOrEqual(t, i, 0, "the heal's case")
		j := strings.Index(built[i:], "END IF;")
		def = built[:i] + built[i+j+len("END IF;"):]
	}
	_, err := pool.Exec(context.Background(), def)
	require.NoError(t, err)
	pool.Reset()
}

// outboxReads is, over every plan of plans (separated as keptPlan joins
// them), the rows the nodes on outbox_event read (rows × loops) and the
// rows their filters removed.
func outboxReads(plans string) (read, removed int) {
	for _, p := range strings.Split(plans, "\n----\n") {
		lines := strings.Split(p, "\n")
		for i, l := range lines {
			if !strings.Contains(l, " on outbox_event ") {
				continue
			}
			if m := pgRowsRe.FindStringSubmatch(l); m != nil {
				r, _ := strconv.Atoi(m[1])
				k, _ := strconv.Atoi(m[2])
				read += r * k
			}
			for _, n := range lines[i+1 : min(i+8, len(lines))] {
				if strings.Contains(n, "->") {
					break
				}
				if m := pgRemovedRe.FindStringSubmatch(n); m != nil {
					r, _ := strconv.Atoi(m[1])
					removed += r
				}
			}
		}
	}
	return read, removed
}

// TestMeasurePostgresHealStatement is §4.6's table of a tail's heal, main
// and as built: one row behind, 100 rows behind (one TailHealPage) and
// from the start, on the session at 1,000, 9,000 and 90,000 positions
// beside 1,000, 9,000 and 90,000 delivered rows of other sessions, with no
// statistics (autovacuum off on the tables the read reads, never
// analyzed, asserted) and after ANALYZE: the store's read (StreamBacklog
// through the store, the median of runs of the mean of reads after
// warmup), the kept plan's rows read on the outbox and removed by filter
// (the page's statement and the prev search's, summed) and the page
// statement's buffers. And, where the session's root stream holds more
// than 1,000 rows, a tail's heal end to end: usecase.Tail.Read healing
// the stream's last 1,000 rows over ten pages from an empty stream (the
// open's heal, TailCursor.HealFrom), as an operator.
func TestMeasurePostgresHealStatement(t *testing.T) {
	reads := measureEnv(t, "MEASURE_READS", 100)
	warmup := measureEnv(t, "MEASURE_WARMUP", 20)
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	var b, e strings.Builder
	b.WriteString("| Session positions | Other sessions' rows | Statistics | Cursor | Returned | Candidate | StreamBacklog (median of runs) | Page's read of the outbox | Outbox rows read / removed (page + prev) | Page's buffers |\n|---|---|---|---|---|---|---|---|---|---|\n")
	e.WriteString("| Session positions | Other sessions' rows | Statistics | Candidate | A heal of 1,000 rows, ten pages (median of runs) | Per page |\n|---|---|---|---|---|---|\n")
	operator := domain.Identity{Subject: "op", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}
	for _, positions := range measureInts(t, "MEASURE_HEAL_POSITIONS", []int{1000, 9000, 90000}) {
		for _, others := range measureInts(t, "MEASURE_PUMP_OTHERS", []int{1000, 9000, 90000}) {
			t.Run(fmt.Sprintf("positions=%d/others=%d", positions, others), func(t *testing.T) {
				ctx := context.Background()
				d := newPumpDB(t, url, positions+18, true) // a little more than positions, so the root stream holds more than 1,000 rows at 9,000
				d.others(t, others, false)
				var built string
				require.NoError(t, d.pool.QueryRow(ctx, `SELECT pg_get_functiondef('stream_backlog'::regproc)`).Scan(&built))
				replies, err := d.s.StreamBacklog(ctx, domain.StreamQuery{Session: pumpSID, Stream: pumpRoot, Delivered: true})
				require.NoError(t, err)
				require.Greater(t, len(replies), 101)
				cursors := []struct {
					name  string
					after int64
				}{{"one row behind", replies[len(replies)-2].Pos}, {"100 rows behind", replies[len(replies)-101].Pos}, {"from the start", 0}}
				for _, way := range []string{"none", "analyzed"} {
					if way == "analyzed" {
						_, err := d.pool.Exec(ctx, `ANALYZE`)
						require.NoError(t, err)
					} else {
						var reltuples float64
						require.NoError(t, d.pool.QueryRow(ctx, `SELECT reltuples FROM pg_class WHERE relname = 'outbox_event'`).Scan(&reltuples))
						require.Equal(t, float64(-1), reltuples, "no statistics")
					}
					for _, cur := range cursors {
						q := domain.StreamQuery{Session: pumpSID, Stream: pumpRoot, After: cur.after, Delivered: true, Limit: usecase.TailHealPage}
						useHealCandidate(t, d.pool, built, "here")
						want, err := d.s.StreamBacklog(ctx, q)
						require.NoError(t, err)
						for _, cand := range healCandidates {
							useHealCandidate(t, d.pool, built, cand)
							got, err := d.s.StreamBacklog(ctx, q)
							require.NoError(t, err)
							require.Equal(t, want, got, "%s returns what the read as built returns", cand)
							mean := timedReads(t, warmup, reads, runs, func() error { _, err := d.s.StreamBacklog(ctx, q); return err })
							call := fmt.Sprintf(`SELECT * FROM stream_backlog('%s', '%s', %d, true, NULL, %d)`, pumpSID, pumpRoot, cur.after, usecase.TailHealPage)
							plans := keptPlan(t, d.pool, warmup, call, "WITH page AS MATERIALIZED", "ORDER BY o.pos DESC LIMIT 64")
							page := plans["WITH page AS MATERIALIZED"]
							read, removed := outboxReads(page + "\n----\n" + plans["ORDER BY o.pos DESC LIMIT 64"])
							_, _, buffers := pgPlanFacts(page)
							t.Logf("MEASURE pg heal statement positions=%d others=%d stats=%s cursor=%s cand=%s rows=%d mean=%s\n%s\n%s", positions, others, way, cur.name, cand, len(got), mean, page, plans["ORDER BY o.pos DESC LIMIT 64"])
							fmt.Fprintf(&b, "| %d | %d | %s | %s | %d | %s | %s | %s | %d / %d | %s |\n", positions, others, way, cur.name, len(got), cand, mean, accessPath(page), read, removed, buffers)
						}
					}
					if len(replies) <= 1000 {
						continue
					}
					// a tail's heal end to end: the open's heal from an empty
					// stream, the cursor 1,000 rows behind the stream's last
					from := domain.StreamEntryID(replies[len(replies)-1001].Pos)
					tail := usecase.Tail{Coord: d.s, Ephemeral: memory.NewEphemeralStore(), Clock: memory.NewClock(d.at)}
					c, err := usecase.Callers{Coord: d.s}.Session(domain.WithIdentity(ctx, operator), pumpSID)
					require.NoError(t, err)
					root := domain.Agent{ID: pumpRoot, SessionID: pumpSID}
					heal := func() error {
						gap, err := tail.Gap(ctx, root, from)
						if err != nil {
							return err
						}
						cur := usecase.TailCursor{Outbox: from}
						cur.HealFrom(gap)
						frames, pages := 0, 0
						for len(cur.Healed) == 0 {
							fs, err := tail.Read(ctx, &c, root, &cur, false)
							if err != nil {
								return err
							}
							frames += len(fs)
							pages++
							require.Less(t, pages, 100, "the heal ends")
						}
						require.Equal(t, 1000, frames, "the heal sends the stream's last 1,000 rows")
						require.Equal(t, 1000, cur.Healed[0].Count)
						return nil
					}
					for _, cand := range healCandidates {
						useHealCandidate(t, d.pool, built, cand)
						mean := timedReads(t, 2, max(reads/10, 1), runs, heal)
						t.Logf("MEASURE pg heal end to end positions=%d others=%d stats=%s cand=%s mean=%s", positions, others, way, cand, mean)
						fmt.Fprintf(&e, "| %d | %d | %s | %s | %s | %s |\n", positions, others, way, cand, mean, mean/time.Duration(11))
					}
				}
				useHealCandidate(t, d.pool, built, "here")
			})
		}
	}
	t.Logf("MEASURE pg heal statement (median of %d runs of %d reads after %d):\n%s", runs, reads, warmup, b.String())
	t.Logf("MEASURE pg heal end to end (median of %d runs; ten full pages and the short one that ends the heal):\n%s", runs, e.String())
}
