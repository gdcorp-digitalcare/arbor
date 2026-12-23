package plantest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest/stress"
	"github.com/loaapp/arbor/store/postgres"
)

// The kernel's invariants and readings that store/postgres and its
// packages apart (store/postgres/races, store/postgres/plans/ledger) share,
// moved here unchanged but for their exported names: each package calls
// them by its own names, its aliases.

// The invariant of the rows a stream's prev is read from (docs/read-write.md
// 4.6): every outbox row's prev_pos is the position of the nearest earlier
// row of the same actor with an audience (for_whom <> '@none'; 0 for none),
// and every actor's out_pos the position of its last such row (0 for none).
// PrevInvariant is the number of rows each breaks, and how many rows it
// covered.
func PrevInvariant(ctx context.Context, pool *pgxpool.Pool) (wrongRows, wrongActors, rows int, err error) {
	err = pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FILTER (WHERE d.prev_pos <> d.want) FROM (
		            SELECT o.prev_pos, coalesce(max(CASE WHEN o.for_whom <> '@none' THEN o.pos END)
		                       OVER (PARTITION BY o.agent_id ORDER BY o.pos ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING), 0) AS want
		              FROM outbox_event o) d),
		       (SELECT count(*) FROM agent a
		         WHERE a.out_pos <> coalesce((SELECT max(o.pos) FROM outbox_event o WHERE o.agent_id = a.id AND o.for_whom <> '@none'), 0)),
		       (SELECT count(*) FROM outbox_event)`).Scan(&wrongRows, &wrongActors, &rows)
	return
}

func PrevInvariantError(ctx context.Context, pool *pgxpool.Pool) error {
	wr, wa, _, err := PrevInvariant(ctx, pool)
	if err != nil {
		return err
	}
	if wr+wa > 0 {
		return fmt.Errorf("%d outbox rows whose prev_pos is not their actor's previous row with an audience, %d actors whose out_pos is not their last", wr, wa)
	}
	return nil
}

// RequirePrevInvariantAfter holds the invariant on whatever rows the test
// leaves in pool's database, after it, before the database goes.
func RequirePrevInvariantAfter(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	t.Cleanup(func() {
		wr, wa, rows, err := PrevInvariant(context.Background(), pool)
		require.NoError(t, err)
		require.Zero(t, wr, "every row's prev_pos is its actor's previous row with an audience (%d rows)", rows)
		require.Zero(t, wa, "every actor's out_pos is its last row with an audience")
	})
}

// PrevInvariantStore asserts the invariant on the whole database before
// every StreamBacklog (one statement, so one snapshot under concurrent
// writers): a failure is the read's error, which the stress harness
// reports as the store differing from the reference model.
type PrevInvariantStore struct {
	domain.CoordinationStore
	Pool *pgxpool.Pool
}

func (s PrevInvariantStore) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	if err := PrevInvariantError(ctx, s.Pool); err != nil {
		return nil, domain.Internal("the prev invariant: "+err.Error(), err)
	}
	return s.CoordinationStore.StreamBacklog(ctx, q)
}

// DanglingBlobs are the shas the session's rows name (all sessions when sid
// is empty) that ledger_blob does not hold.
func DanglingBlobs(ctx context.Context, pool *pgxpool.Pool, sid string) ([]string, error) {
	rows, err := pool.Query(ctx, `
		SELECT DISTINCT x.sha FROM (
		    SELECT t.entries_ref AS sha FROM turn_step t WHERE t.entries_ref IS NOT NULL AND ($1 = '' OR t.session_id = $1)
		    UNION ALL
		    SELECT o.payload_ref FROM outbox_event o WHERE o.payload_ref IS NOT NULL AND ($1 = '' OR o.session_id = $1)) x
		 WHERE NOT EXISTS (SELECT 1 FROM ledger_blob b WHERE b.sha = x.sha) ORDER BY 1`, sid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// RequireNoDanglingBlobsAfter holds the invariant on what a test leaves.
func RequireNoDanglingBlobsAfter(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	t.Cleanup(func() {
		got, err := DanglingBlobs(context.Background(), pool, "")
		require.NoError(t, err)
		require.Empty(t, got, "every sha a row names is in ledger_blob")
	})
}

// BlobInvariantStore checks, after every commit that succeeded, that no row
// of its session names a blob the store does not hold.
type BlobInvariantStore struct {
	*postgres.CoordinationStore
	Pool *pgxpool.Pool
}

func (s BlobInvariantStore) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	if err := s.CoordinationStore.CommitStep(ctx, c, now); err != nil {
		return err
	}
	a, err := s.CoordinationStore.GetAgent(ctx, c.AgentID)
	if err != nil {
		return err
	}
	got, err := DanglingBlobs(ctx, s.Pool, a.SessionID)
	if err != nil {
		return err
	}
	if len(got) > 0 {
		return domain.Internal(fmt.Sprintf("the blob invariant: session %s's rows name %d blobs that are not stored (%v)", a.SessionID, len(got), got), nil)
	}
	return nil
}

// SessionHeadReference is a session's ledger head read the long way, every
// row of the session scanned (session_head's body before it read each term
// by an index): the highest position any row of it holds, an actor's close
// included. session_head must answer the same for every session, whatever
// wrote it (a fork of a fork, an import, a re-claim at a later epoch).
const SessionHeadReference = `
	SELECT greatest(
	    (SELECT coalesce(max(greatest(m.seq, m.processed_pos)), 0) FROM message m WHERE m.session_id = s.id),
	    (SELECT coalesce(max(o.pos), 0) FROM outbox_event o JOIN agent a ON a.id = o.agent_id WHERE a.session_id = s.id),
	    (SELECT coalesce(max(e.pos), 0) FROM ledger_event e WHERE e.session_id = s.id),
	    (SELECT coalesce(max(t.pos), 0) FROM turn_step t JOIN agent a ON a.id = t.agent_id WHERE a.session_id = s.id),
	    (SELECT coalesce(max(a.closed_pos), 0) FROM agent a WHERE a.session_id = s.id))`

// SessionHeadsDiffer is every session whose session_head differs from the
// reference, with both heads, and how many sessions were compared.
func SessionHeadsDiffer(ctx context.Context, pool *pgxpool.Pool) (wrong []string, sessions int, err error) {
	rows, err := pool.Query(ctx, `
		SELECT s.id, session_head(s.id), (`+SessionHeadReference+`)
		  FROM session s ORDER BY s.id`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var got, want int64
		if err := rows.Scan(&id, &got, &want); err != nil {
			return nil, 0, err
		}
		sessions++
		if got != want {
			wrong = append(wrong, fmt.Sprintf("%s: session_head %d, the rows' head %d", id, got, want))
		}
	}
	return wrong, sessions, rows.Err()
}

// RequireSessionHeadsAfter checks, on what a contract case left, that
// session_head answers the reference for every session: every scenario of
// the suite (forks of forks, imports, re-claims, closes, terminates, sweeps,
// archives) is a writer of the rows it reads.
func RequireSessionHeadsAfter(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	t.Cleanup(func() {
		wrong, _, err := SessionHeadsDiffer(context.Background(), pool)
		require.NoError(t, err)
		require.Empty(t, wrong, "session_head is every row's head")
	})
}

// The ledger page's two statements as they were before docs/bugs.md K-83
// (one ORDER BY pos LIMIT over the session's union view, and its steps joined
// to their agents by actor), their arguments $1 (the session), $2 (the head)
// and $3 (the limit): the reference every page of the procedures must equal.
const (
	LedgerSinceRowsReference = `
		SELECT v.pos, v.entry, v.kind, coalesce(v.from_agent, ''), coalesce(v.to_agent, ''), coalesce(v.seq, 0),
		       CASE WHEN v.entry = 'outbox' THEN p.payload ELSE coalesce(p.payload, '{}'::jsonb) END, v.at, coalesce(v.epoch, 0), coalesce(v.trace_context, ''), coalesce(lo.origin_pos, 0),
		       we.pos IS NOT NULL, p.speaker, p.deliver_at, p.created_at, coalesce(p.for_whom, ''), coalesce(p.uncarried, false)
		  FROM v_conversation_flow v
		  LEFT JOIN ledger_origin lo ON lo.pos = v.pos
		  LEFT JOIN write_end we ON we.session_id = v.session_id AND we.pos = v.pos
		  LEFT JOIN LATERAL (
		       SELECT m.payload, CASE WHEN v.entry = 'message' THEN m.speaker END AS speaker,
		              CASE WHEN v.entry = 'message' THEN m.deliver_at END AS deliver_at, m.created_at, NULL::text AS for_whom, false AS uncarried
		         FROM message m WHERE v.entry IN ('message','processed','withdrawn') AND m.seq = v.seq
		       UNION ALL
		       SELECT e.payload, e.speaker, NULL::timestamptz, NULL::timestamptz, e.for_whom, e.uncarried FROM outbox_read e WHERE v.entry = 'outbox' AND e.pos = v.pos
		       UNION ALL
		       SELECT ev.payload, NULL::jsonb, NULL::timestamptz, NULL::timestamptz, NULL::text, false FROM ledger_event ev WHERE v.entry = 'event' AND ev.pos = v.pos
		  ) p ON true
		 WHERE v.session_id = $1 AND v.pos > $2
		 ORDER BY v.pos
		 LIMIT CASE WHEN $3::int > 0 THEN $3::int END`
	LedgerSinceStepsReference = `
		SELECT t.agent_id, t.epoch, t.step, t.entries, t.processed, t.final, t.committed_at, t.meter, t.pos, t.notes, t.session_step, t.projection, coalesce(lo.origin_pos, 0), we.pos IS NOT NULL
		  FROM turn_step_read t JOIN agent a ON a.id = t.agent_id
		  LEFT JOIN ledger_origin lo ON lo.pos = t.pos AND t.pos > 0
		  LEFT JOIN write_end we ON we.session_id = a.session_id AND we.pos = t.pos
		 WHERE a.session_id = $1 AND t.pos > $2
		 ORDER BY t.pos
		 LIMIT CASE WHEN $3::int > 0 THEN $3::int END`
)

// The procedures' OUT columns, which name the reference's rows too.
const (
	RowsColumns  = "pos, entry, kind, from_agent, to_agent, seq, payload, at, epoch, trace_context, origin_pos, fork_end, speaker, deliver_at, created_at, for_whom, uncarried"
	StepsColumns = "agent_id, epoch, step, entries, processed, final, committed_at, meter, pos, notes, session_step, projection, origin_pos, fork_end"
)

// JSONRows is a statement's rows, each as JSON, in order, its columns named
// cols.
func JSONRows(ctx context.Context, pool *pgxpool.Pool, q, cols string, args ...any) ([]string, error) {
	rows, err := pool.Query(ctx, `SELECT to_jsonb(r)::text FROM (`+q+`) r(`+cols+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// LedgerPagesDiffer is every page, of every session the database holds, that
// a procedure answers otherwise than its reference: from the start, from a
// third, from the middle and from one before the head, a page of every row
// and pages of 1, 2 and 5.
func LedgerPagesDiffer(ctx context.Context, pool *pgxpool.Pool) (wrong []string, pages int, err error) {
	rows, err := pool.Query(ctx, `SELECT id FROM session ORDER BY id`)
	if err != nil {
		return nil, 0, err
	}
	var sessions []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, 0, err
		}
		sessions = append(sessions, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	for _, sid := range sessions {
		var poss []int64
		prow, err := pool.Query(ctx, `SELECT r.pos FROM (`+LedgerSinceRowsReference+`) r(`+RowsColumns+`)
			UNION SELECT s.pos FROM (`+LedgerSinceStepsReference+`) s(`+StepsColumns+`) ORDER BY 1`, sid, int64(0), 0)
		if err != nil {
			return nil, 0, err
		}
		for prow.Next() {
			var p int64
			if err := prow.Scan(&p); err != nil {
				prow.Close()
				return nil, 0, err
			}
			poss = append(poss, p)
		}
		prow.Close()
		if err := prow.Err(); err != nil {
			return nil, 0, err
		}
		afters := []int64{0}
		if n := len(poss); n > 0 {
			afters = append(afters, poss[n/3], poss[n/2], poss[max(0, n-2)])
		}
		for _, after := range afters {
			for _, limit := range []int{0, 1, 2, 5} {
				for _, c := range []struct{ fn, ref, cols string }{
					{"ledger_since_rows", LedgerSinceRowsReference, RowsColumns},
					{"ledger_since_steps", LedgerSinceStepsReference, StepsColumns},
				} {
					got, err := JSONRows(ctx, pool, `SELECT * FROM `+c.fn+`($1, $2, $3)`, c.cols, sid, after, limit)
					if err != nil {
						return nil, 0, err
					}
					want, err := JSONRows(ctx, pool, c.ref, c.cols, sid, after, limit)
					if err != nil {
						return nil, 0, err
					}
					pages++
					if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
						wrong = append(wrong, fmt.Sprintf("%s(%s, %d, %d):\n got %s\nwant %s", c.fn, sid, after, limit, g, w))
					}
				}
			}
		}
	}
	return wrong, pages, nil
}

// RequireLedgerPagesAfter checks, on what a contract case left, that every
// page the two procedures answer is the page the statements before K-83
// answered: the same rows, the same order, the same values.
func RequireLedgerPagesAfter(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	t.Cleanup(func() {
		wrong, _, err := LedgerPagesDiffer(context.Background(), pool)
		require.NoError(t, err)
		require.Empty(t, wrong, "a ledger page is the page the statements before K-83 read")
	})
}

// RequireSessionColumnsAfter checks, on what a case left, that every step
// and outbox row carries its agent's session; the foreign key on (agent_id,
// session_id) keeps it so, and this reads that it did.
func RequireSessionColumnsAfter(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	t.Cleanup(func() {
		for _, table := range []string{"turn_step", "outbox_event"} {
			var n int
			require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM `+table+` x
				LEFT JOIN agent a ON a.id = x.agent_id WHERE a.id IS NULL OR a.session_id <> x.session_id`).Scan(&n))
			require.Zero(t, n, "%s: rows whose session_id is not their agent's", table)
		}
	})
}

// KernelTables are the Postgres store's kernel tables: each run empties
// every one of them, and after its teardown each must hold no row.
func KernelTables() []string {
	return []string{"session", "agent", "message", "turn_step", "agent_open_turn", "outbox_event", "ledger_event", "binding", "ledger_origin", "actor_ledger", "lifecycle_call", "write_end", "ledger_blob", "partition_erasing"}
}

// OSProcess is the process the stress harness reads ARBOR_STRESS_* from
// and writes a failing trace into (stress.Process).
func OSProcess() stress.Process {
	return stress.Process{Getenv: os.Getenv, ReadFile: os.ReadFile, TempDir: os.TempDir,
		WriteFile: func(path string, b []byte) error {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			return os.WriteFile(path, b, 0o644)
		}}
}

// TextScan is one node of a text plan (auto_explain's, ANALYZE) that reads
// a table, as a nested statement's plan is read: through a procedure there is
// no EXPLAIN of the statement to ask for, only the plan the connection made
// and ran, captured by auto_explain with log_nested_statements
// (plantest.ProcedurePlans).
type TextScan struct {
	NodeType, Relation, Line string
	Rows, Loops, Removed     float64
}

// ReadRows is the rows the node read over all its loops.
func (n TextScan) ReadRows() float64 { return (n.Rows + n.Removed) * max(n.Loops, 1) }

var (
	TextScanRe    = regexp.MustCompile(`^\s*(?:->\s+)?(Seq Scan|Index Only Scan|Index Scan|Bitmap Heap Scan)( Backward)? (?:using \S+ )?on (\S+)`)
	TextRemovedRe = regexp.MustCompile(`Rows Removed by (?:Filter|Index Recheck|Join Filter): ([0-9]+)`)
)

// TextScans is every node of the plan that reads a table, and the rows its
// root node returned (-1 if it has none).
func TextScans(plan string) (scans []TextScan, returned int) {
	returned = -1
	lines := strings.Split(plan, "\n")
	for i, l := range lines {
		if !PlanLineRe.MatchString(l) {
			continue
		}
		a := PlanRowsRe.FindStringSubmatch(l)
		if a == nil {
			continue
		}
		if returned < 0 {
			returned, _ = strconv.Atoi(a[1])
		}
		m := TextScanRe.FindStringSubmatch(l)
		if m == nil || strings.Contains(l, "never executed") {
			continue
		}
		n := TextScan{NodeType: m[1], Relation: m[3], Line: strings.TrimSpace(l)}
		n.Rows, _ = strconv.ParseFloat(a[1], 64)
		n.Loops, _ = strconv.ParseFloat(a[2], 64)
		for _, next := range lines[i+1 : min(i+8, len(lines))] {
			if strings.Contains(next, "->") {
				break
			}
			if r := TextRemovedRe.FindStringSubmatch(next); r != nil {
				v, _ := strconv.ParseFloat(r[1], 64)
				n.Removed += v
			}
		}
		scans = append(scans, n)
	}
	return scans, returned
}
