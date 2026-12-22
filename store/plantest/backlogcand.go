package plantest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// The candidates of the pump's page measured on copies (2026-11-14,
// docs/read-write.md §4.6, *The pump's page*): nothing here is built into
// the store. A candidate is made on a test's own database, after its
// migration and before its seed, from the store's procedures as the
// schema built them (pg_get_functiondef), each changed by text and put
// back in place (CREATE OR REPLACE), so the store's own methods, called as
// a node calls them, run the candidate. Every edit asserts the text it
// replaces, so a change to a procedure fails the candidate rather than
// measuring something else.
//
//   - Backlog (A): a table of the rows a stream has yet to be given,
//     outbox_backlog (agent_id, pos), keyed by both, with an index on pos;
//     a row written for each outbox row with an audience (for_whom <>
//     '@none') not yet delivered, by every writer of one (commit_step, the
//     close's outcome in _maybe_close_session, import_session; fork_session
//     copies its rows delivered), deleted by mark_delivered and with its
//     session (_remove_rows). The pump's page (_stream_backlog_session)
//     reads it by actor and fetches each row from outbox_read by position;
//     the sweeper's chunk (_stream_backlog_undelivered_chunk) reads it by
//     position and fetches each row from outbox_event by position: each
//     fetch a lateral with a limit, which the planner cannot flatten into
//     a join (written as a join, the chunk's plan with no statistics was a
//     Merge Join walking all of outbox_event_pkey, 2026-11-14). DropPartials drops the two partial
//     indexes it replaces (outbox_unpumped_pos_idx,
//     outbox_unpumped_agent_pos_idx); without it they are kept beside it.
//   - Prev (B), built 2026-11-14 (docs/read-write.md 4.6, prev written with the
//     row): each outbox row carries prev_pos and each agent out_pos, written with
//     the row; no longer a candidate, the schema has them.
type Candidate struct {
	Backlog, DropPartials bool
	// BacklogAutovacuum leaves autovacuum on the backlog table at its
	// defaults; otherwise it is off, as NewPlanPool leaves every table
	BacklogAutovacuum bool
}

func (c Candidate) String() string {
	var parts []string
	if c.Backlog {
		parts = append(parts, "A (backlog table")
		if c.DropPartials {
			parts[len(parts)-1] += ", partial indexes dropped)"
		} else {
			parts[len(parts)-1] += ", partial indexes kept)"
		}
	}
	if len(parts) == 0 {
		return "as built"
	}
	return strings.Join(parts, " + ")
}

// FunctionDef is the store's definition of fn as the schema built it.
func FunctionDef(t testing.TB, pool *pgxpool.Pool, fn string) string {
	t.Helper()
	var d string
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT pg_get_functiondef($1::regproc)`, fn).Scan(&d))
	return d
}

// edit replaces old by new in def, once, asserting old is there.
func edit(t testing.TB, fn, def, old, new string) string {
	t.Helper()
	require.Equal(t, 1, strings.Count(def, old), "%s: the text the candidate replaces, once:\n%s", fn, old)
	return strings.Replace(def, old, new, 1)
}

// InstallCandidate makes c on pool's database (see Candidate) and makes
// every connection of the pool start again, so none keeps a plan of the
// procedures as built.
func InstallCandidate(t testing.TB, pool *pgxpool.Pool, c Candidate) {
	t.Helper()
	ctx := context.Background()
	exec := func(stmt string) {
		t.Helper()
		_, err := pool.Exec(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	defs := map[string]string{}
	def := func(fn string) string {
		if d, ok := defs[fn]; ok {
			return d
		}
		d := FunctionDef(t, pool, fn)
		defs[fn] = d
		return d
	}
	changed := map[string]string{}
	set := func(fn, d string) { defs[fn], changed[fn] = d, d }
	if c.Backlog {
		av := "autovacuum_enabled = false, toast.autovacuum_enabled = false"
		if c.BacklogAutovacuum {
			av = "autovacuum_enabled = true, toast.autovacuum_enabled = true"
		}
		exec(`CREATE TABLE outbox_backlog (agent_id text COLLATE "C" NOT NULL, pos bigint NOT NULL, PRIMARY KEY (agent_id, pos)) WITH (` + av + `)`)
		exec(`CREATE INDEX outbox_backlog_pos_idx ON outbox_backlog (pos)`)
		if c.DropPartials {
			exec(`DROP INDEX outbox_unpumped_pos_idx`)
			exec(`DROP INDEX outbox_unpumped_agent_pos_idx`)
		}
	}

	if c.Backlog {
		// commit_step: the backlog row of each outbox row with an audience,
		// a statement of the data-modifying CTE the insert is (the product
		// writes prev_pos and out_pos in it)
		const insEnd = "    RETURNING agent_id, pos, for_whom\n    )\n"
		set("commit_step", edit(t, "commit_step", def("commit_step"), insEnd, "    RETURNING agent_id, pos, for_whom\n    ), bk AS (INSERT INTO outbox_backlog (agent_id, pos) SELECT i.agent_id, i.pos FROM ins i WHERE i.for_whom <> '@none')\n"))

		// the close's outcome row
		d := edit(t, "_maybe_close_session", def("_maybe_close_session"), "\nEND;", `
    INSERT INTO outbox_backlog (agent_id, pos) VALUES (v_entry, currval('ledger_pos'));
END;`)
		set("_maybe_close_session", d)

		// import: its rows' backlog, from the rows it wrote
		const importMark = `    v_first := (SELECT min(f.pos) FROM write_end f WHERE f.session_id = v_id);`
		set("import_session", edit(t, "import_session", def("import_session"), importMark, `    INSERT INTO outbox_backlog (agent_id, pos)
    SELECT o.agent_id, o.pos FROM outbox_event o JOIN agent a ON a.id = o.agent_id
     WHERE a.session_id = v_id AND o.pumped_at IS NULL AND o.for_whom <> '@none';
`+importMark))
	}
	if c.Backlog {
		const markUpdate = `    UPDATE outbox_event o SET pumped_at = p_now WHERE o.pos = p_pos AND o.pumped_at IS NULL;`
		set("mark_delivered", edit(t, "mark_delivered", def("mark_delivered"), markUpdate, markUpdate+`
    DELETE FROM outbox_backlog k WHERE k.pos = p_pos;`))
		const removeAgents = `    DELETE FROM agent a WHERE a.session_id = p_session;`
		set("_remove_rows", edit(t, "_remove_rows", def("_remove_rows"), removeAgents, `    DELETE FROM outbox_backlog k USING agent a WHERE a.id = k.agent_id AND a.session_id = p_session;
`+removeAgents))

		// the pump's page off the backlog
		d := def("_stream_backlog_session")
		d = edit(t, "_stream_backlog_session", d, `                FROM outbox_read o
                CROSS JOIN LATERAL (SELECT b AS bound, b.id, b.target_stream FROM binding b
                                     WHERE b.session_id = a.session_id`, `                FROM outbox_backlog k
                -- the row by its key alone: a lateral the planner cannot
                -- flatten into a join, so no plan walks the outbox's key
                -- to merge it with the backlog
                CROSS JOIN LATERAL (SELECT r.* FROM outbox_read r WHERE r.pos = k.pos LIMIT 1) o
                CROSS JOIN LATERAL (SELECT b AS bound, b.id, b.target_stream FROM binding b
                                     WHERE b.session_id = a.session_id`)
		d = edit(t, "_stream_backlog_session", d, `               WHERE o.agent_id = a.id AND o.pumped_at IS NULL AND o.for_whom <> '@none'
                 AND (p_stream = '' OR g.target_stream = p_stream)
                 AND o.pos > p_after
                 AND (p_older_than IS NULL OR o.created_at < p_older_than)
               ORDER BY o.pos`, `               WHERE k.agent_id = a.id AND k.pos > p_after
                 AND (p_stream = '' OR g.target_stream = p_stream)
                 AND (p_older_than IS NULL OR o.created_at < p_older_than)
               ORDER BY k.pos`)
		set("_stream_backlog_session", d)

		// the sweeper's chunk off the backlog
		set("_stream_backlog_undelivered_chunk", edit(t, "_stream_backlog_undelivered_chunk", def("_stream_backlog_undelivered_chunk"),
			`    SELECT o.* FROM outbox_event o
     WHERE o.pumped_at IS NULL AND o.for_whom <> '@none' AND o.pos > p_after
       AND (p_older_than IS NULL OR o.created_at < p_older_than)
     ORDER BY o.pos`, `    SELECT o.* FROM outbox_backlog k
     CROSS JOIN LATERAL (SELECT x.* FROM outbox_event x WHERE x.pos = k.pos LIMIT 1) o
     WHERE k.pos > p_after
       AND (p_older_than IS NULL OR o.created_at < p_older_than)
     ORDER BY k.pos`))
	}
	order := []string{"commit_step", "_maybe_close_session", "import_session", "fork_session",
		"mark_delivered", "_remove_rows", "_stream_backlog_session", "_stream_backlog_undelivered_chunk"}
	for _, fn := range order {
		if d, ok := changed[fn]; ok {
			exec(d)
		}
	}
	pool.Reset()
}

// PrevLookupMarker is the text of the statement of _stream_prev that reads a
// stream's previous row off the rows (the product's), for a test reading its plans.
const PrevLookupMarker = "SELECT o.agent_id, o.prev_pos FROM outbox_event o"

// MarkAllDelivered marks every row with an audience not yet delivered,
// each by the store's procedure (mark_delivered, the binding the stream's
// read gives it), in one statement: the bulk way rows leave the backlog.
func MarkAllDelivered(t testing.TB, pool *pgxpool.Pool, where string, args ...any) int64 {
	t.Helper()
	q := `SELECT count(mark_delivered(r.binding_id, r.pos, r.created_at)) FROM stream_backlog('', '', 0, false, NULL, 0) r`
	if where != "" {
		q += " WHERE " + where
	}
	var n int64
	require.NoError(t, pool.QueryRow(context.Background(), q, args...).Scan(&n))
	return n
}

// RelSize is a relation's size as the server holds it now (Blocks, its
// main fork's blocks) beside what pg_class records (Pages, Reltuples: what
// the planner reads, as of the relation's last vacuum, analyze or index
// build) and, for a table, its live and dead tuples as the statistics
// collector counts them.
type RelSize struct {
	Name                  string
	Blocks, Pages         int64
	Reltuples             float64
	LiveTuples, DeadTuple int64
}

func (r RelSize) String() string {
	return fmt.Sprintf("%s: %d blocks (relpages %d, reltuples %.0f, n_live %d, n_dead %d)", r.Name, r.Blocks, r.Pages, r.Reltuples, r.LiveTuples, r.DeadTuple)
}

// RelSizes is each relation's size now.
func RelSizes(t testing.TB, pool *pgxpool.Pool, names ...string) []RelSize {
	t.Helper()
	var out []RelSize
	for _, n := range names {
		r := RelSize{Name: n}
		err := pool.QueryRow(context.Background(), `
			SELECT pg_relation_size(c.oid) / current_setting('block_size')::int, c.relpages, c.reltuples,
			       coalesce(s.n_live_tup, 0), coalesce(s.n_dead_tup, 0)
			  FROM pg_class c LEFT JOIN pg_stat_user_tables s ON s.relid = c.oid WHERE c.relname = $1`, n).
			Scan(&r.Blocks, &r.Pages, &r.Reltuples, &r.LiveTuples, &r.DeadTuple)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // no such relation in this arrangement
		}
		require.NoError(t, err)
		out = append(out, r)
	}
	return out
}

// CheckCandidateInvariants asserts what c's writers hold on pool's rows
// now: under A, the backlog holds exactly the outbox rows with an audience
// not yet delivered; under B, every row's prev_pos is its actor's
// previous row with an audience and every agent's out_pos its last. It
// returns how many rows each check covered.
func CheckCandidateInvariants(t testing.TB, pool *pgxpool.Pool, c Candidate) (backlog, rows int) {
	t.Helper()
	ctx := context.Background()
	if c.Backlog {
		var missing, extra int
		require.NoError(t, pool.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM outbox_event o WHERE o.pumped_at IS NULL AND o.for_whom <> '@none'
			           AND NOT EXISTS (SELECT 1 FROM outbox_backlog k WHERE k.agent_id = o.agent_id AND k.pos = o.pos)),
			       (SELECT count(*) FROM outbox_backlog k WHERE NOT EXISTS (SELECT 1 FROM outbox_event o
			           WHERE o.agent_id = k.agent_id AND o.pos = k.pos AND o.pumped_at IS NULL AND o.for_whom <> '@none')),
			       (SELECT count(*) FROM outbox_backlog)`).Scan(&missing, &extra, &backlog))
		require.Zero(t, missing, "A: an outbox row with an audience not yet delivered has a backlog row")
		require.Zero(t, extra, "A: a backlog row is an outbox row with an audience not yet delivered")
	}
	return backlog, rows
}

// CandidateInvariantError is CheckCandidateInvariants as an error, for a
// caller that is not a test (a store's read the stress harness makes).
func CandidateInvariantError(ctx context.Context, pool *pgxpool.Pool, c Candidate) error {
	if c.Backlog {
		var missing, extra int
		if err := pool.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM outbox_event o WHERE o.pumped_at IS NULL AND o.for_whom <> '@none'
			           AND NOT EXISTS (SELECT 1 FROM outbox_backlog k WHERE k.agent_id = o.agent_id AND k.pos = o.pos)),
			       (SELECT count(*) FROM outbox_backlog k WHERE NOT EXISTS (SELECT 1 FROM outbox_event o
			           WHERE o.agent_id = k.agent_id AND o.pos = k.pos AND o.pumped_at IS NULL AND o.for_whom <> '@none'))`).Scan(&missing, &extra); err != nil {
			return err
		}
		if missing+extra > 0 {
			return fmt.Errorf("A: %d rows not yet delivered with no backlog row, %d backlog rows of no such row", missing, extra)
		}
	}
	return nil
}
