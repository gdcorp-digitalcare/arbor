package load_test

// What a load run asserts besides what it measures, and what it records of
// the outbox. Nothing here is a time: a run fails when the driver counted a
// timeout or an error, or when a session is not finished at the end of it;
// latency, rates and the difference between runs stay the report's to show.
// The helpers are plain functions over the report and over what the nodes
// say at the end, so the unit suite tests them without Postgres.

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli/soak"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
)

// loadMachine is what the runner is, as whoever launched the run says it
// (LOAD_MACHINE, free text); the test reads no hardware itself.
func loadMachine() string {
	if m := strings.TrimSpace(os.Getenv("LOAD_MACHINE")); m != "" {
		return m
	}
	return "not stated"
}

// reportProblems are what the driver's own report says is wrong with the
// run (never a time): a timeout, an error, and the sums of what was opened,
// posted and answered against what the run set out to do. Empty when none.
func reportProblems(l load, rep *soak.LoadReport) []string {
	var out []string
	if rep.Timeouts != 0 {
		out = append(out, fmt.Sprintf("the driver counted %d timeouts (a turn's reply not seen within the turn timeout)", rep.Timeouts))
	}
	if len(rep.Errors) != 0 {
		out = append(out, fmt.Sprintf("the driver counted %d errors, the first: %s", len(rep.Errors), rep.Errors[0]))
	}
	if rep.Opened != l.sessions {
		out = append(out, fmt.Sprintf("%d of %d sessions opened", rep.Opened, l.sessions))
	}
	if want := l.sessions * l.turns; rep.Posts != want {
		out = append(out, fmt.Sprintf("%d of %d turns posted", rep.Posts, want))
	}
	if rep.Replies != rep.Posts {
		out = append(out, fmt.Sprintf("%d of %d posted turns answered", rep.Replies, rep.Posts))
	}
	return out
}

// sessionEnd is what a node says of one session when the run is over, read
// from its ledger.
type sessionEnd struct {
	ID string `json:"id"`
	// Posted is the user messages posted from outside, Consumed those the
	// session's actors have processed, Replied the outbox rows the actors
	// wrote for the outside.
	Posted   int `json:"posted"`
	Consumed int `json:"consumed"`
	Replied  int `json:"replied"`
	// Quiet is arbortest.Quiet over the ledger: no message to a live actor
	// left unconsumed, every actor's newest step ended its turn.
	Quiet bool `json:"quiet"`
	// Turns are the posted messages' turns by the ledger's instants and
	// Unconsumed the posted messages no step took (spansOfLedger).
	Turns      []turnTimes `json:"-"`
	Unconsumed int         `json:"-"`
}

// sessionProblems are the sessions not finished: one line each, naming the
// session, plus a line when the nodes hold another number of sessions than
// the run opened. found is how many sessions the nodes listed.
func sessionProblems(l load, found int, ends []sessionEnd) []string {
	var out []string
	if found != l.sessions {
		out = append(out, fmt.Sprintf("the node lists %d sessions of the app, the run opened %d", found, l.sessions))
	}
	for _, e := range ends {
		var why []string
		if e.Posted != l.turns {
			why = append(why, fmt.Sprintf("%d of %d turns posted", e.Posted, l.turns))
		}
		if e.Consumed != e.Posted {
			why = append(why, fmt.Sprintf("%d of %d posted messages consumed", e.Consumed, e.Posted))
		}
		if e.Replied < e.Posted {
			why = append(why, fmt.Sprintf("%d replies for %d turns", e.Replied, e.Posted))
		}
		if !e.Quiet {
			why = append(why, "work left (a message not consumed or a turn not ended)")
		}
		if len(why) > 0 {
			out = append(out, fmt.Sprintf("session %s not finished: %s", e.ID, strings.Join(why, "; ")))
		}
	}
	return out
}

// failure is the run's failure, naming the configuration, sessions, model
// latency and run number and the counts the report holds; "" for a clean
// run.
func failure(l load, rep *soak.LoadReport, problems []string) string {
	if len(problems) == 0 {
		return ""
	}
	return fmt.Sprintf("%s: timeouts %d, errors %d, opened %d, posts %d, replies %d:\n  %s",
		l.label(), rep.Timeouts, len(rep.Errors), rep.Opened, rep.Posts, rep.Replies, strings.Join(problems, "\n  "))
}

// readEnds reads every session of the app from the first node (the nodes of
// a configuration share their store) and, from its ledger, what each has
// done. It sees the ledger: messages posted and consumed, the actors' steps,
// the outbox rows written. It does not see a lease a node still holds, the
// pump's delivery of the outbox to a stream, or a session another app or
// partition holds.
func readEnds(t *testing.T, n *arbortest.Node, app string) (int, []sessionEnd) {
	t.Helper()
	var all []domain.Session
	f := domain.SessionFilter{App: app, Kind: domain.SessionKindAny, Limit: 100}
	for {
		page, err := n.App.Stores.Coord.FindSessions(n.Ctx, f)
		if err != nil {
			t.Fatalf("list the sessions of %s: %v", app, err)
		}
		all = append(all, page...)
		if len(page) < f.Limit {
			break
		}
		c := domain.CursorOf(page[len(page)-1])
		f.After = &c
	}
	ends := make([]sessionEnd, 0, len(all))
	for _, s := range all {
		r := n.Ledger(s.ID)
		e := sessionEnd{ID: s.ID, Quiet: arbortest.Quiet(r)}
		posted := map[int64]bool{}
		for _, row := range r.Entries {
			switch {
			case row.Entry == "message" && row.Kind == string(domain.KindUserMsg) && row.FromAgent == "":
				e.Posted++
				posted[row.Seq] = true
			case row.Entry == "outbox":
				e.Replied++
			}
		}
		for _, row := range r.Entries {
			if row.Entry == "processed" && posted[row.Seq] {
				e.Consumed++
			}
		}
		e.Turns, e.Unconsumed = spansOfLedger(r.Entries)
		ends = append(ends, e)
	}
	sort.Slice(ends, func(i, j int) bool { return ends[i].ID < ends[j].ID })
	return len(all), ends
}

// The outbox's two partial indexes (store/postgres/sql/001_schema.sql): by
// position alone (the sweeper's read of every session's backlog) and by
// actor and position (the pump's read of one session; the agent index).
const (
	outboxTable    = "outbox_event"
	outboxPosIndex = "outbox_unpumped_pos_idx"
	outboxAgentIdx = "outbox_unpumped_agent_pos_idx"
)

// The queries the record is read with, live (relpages is stale without an
// analyze): an index's size in pages of the server's block size, the table's
// row count, the server's autovacuum settings, the table's own options.
const (
	indexPagesSQL = `SELECT pg_relation_size($1::regclass) / current_setting('block_size')::bigint`
	rowCountSQL   = `SELECT count(*) FROM ` + outboxTable
	settingSQL    = `SELECT current_setting($1)`
	tableOptsSQL  = `SELECT coalesce(reloptions::text, '') FROM pg_class WHERE oid = $1::regclass`
)

// autovacuumSettings are the ones the record says, as SHOW reports them.
var autovacuumSettings = []string{"autovacuum", "autovacuum_naptime", "autovacuum_vacuum_threshold", "autovacuum_vacuum_scale_factor",
	"autovacuum_vacuum_insert_threshold", "autovacuum_vacuum_insert_scale_factor", "autovacuum_analyze_threshold", "autovacuum_analyze_scale_factor"}

// OutboxPoint is the outbox at one moment: its rows and the pages of each
// partial index.
type OutboxPoint struct {
	Rows       int64            `json:"rows"`
	IndexPages map[string]int64 `json:"index_pages"`
}

// OutboxRecord is a run's record of the outbox on a Postgres configuration:
// at the start (the nodes booted, the app published, nothing driven) and at
// the end, with the autovacuum settings the server reported (none of them
// changed) and the table's own storage options.
type OutboxRecord struct {
	Start        OutboxPoint       `json:"start"`
	End          OutboxPoint       `json:"end"`
	Autovacuum   map[string]string `json:"autovacuum"`
	TableOptions string            `json:"table_options"`
}

// pgPool is the Postgres pool of a node's coordination store, nil when the
// node's store is not Postgres.
func pgPool(n *arbortest.Node) *pgxpool.Pool {
	if s, ok := n.App.Stores.Coord.(*postgres.CoordinationStore); ok {
		return s.Pool()
	}
	return nil
}

// readOutbox reads the outbox's point now.
func readOutbox(ctx context.Context, pool *pgxpool.Pool) (OutboxPoint, error) {
	p := OutboxPoint{IndexPages: map[string]int64{}}
	for _, ix := range []string{outboxPosIndex, outboxAgentIdx} {
		var pages int64
		if err := pool.QueryRow(ctx, indexPagesSQL, ix).Scan(&pages); err != nil {
			return p, fmt.Errorf("pages of %s: %w", ix, err)
		}
		p.IndexPages[ix] = pages
	}
	if err := pool.QueryRow(ctx, rowCountSQL).Scan(&p.Rows); err != nil {
		return p, fmt.Errorf("rows of %s: %w", outboxTable, err)
	}
	return p, nil
}

// startOutbox begins a run's record: the autovacuum settings and the table's
// options as the server reports them, and the outbox now.
func startOutbox(ctx context.Context, pool *pgxpool.Pool) (*OutboxRecord, error) {
	rec := &OutboxRecord{Autovacuum: map[string]string{}}
	for _, name := range autovacuumSettings {
		var v string
		if err := pool.QueryRow(ctx, settingSQL, name).Scan(&v); err != nil {
			return nil, fmt.Errorf("SHOW %s: %w", name, err)
		}
		rec.Autovacuum[name] = v
	}
	if err := pool.QueryRow(ctx, tableOptsSQL, outboxTable).Scan(&rec.TableOptions); err != nil {
		return nil, fmt.Errorf("options of %s: %w", outboxTable, err)
	}
	var err error
	rec.Start, err = readOutbox(ctx, pool)
	return rec, err
}

// autovacuumNote says the settings as the server reported them.
func (r *OutboxRecord) autovacuumNote() string {
	var kv []string
	for _, name := range autovacuumSettings {
		kv = append(kv, name+" = "+r.Autovacuum[name])
	}
	opts := "no storage options of its own"
	if r.TableOptions != "" {
		opts = "storage options " + r.TableOptions
	}
	return "outbox record: the server's autovacuum settings, unchanged by the test and as it reports them (SHOW): " + strings.Join(kv, ", ") +
		"; " + outboxTable + " has " + opts
}

// outboxNote says what the outbox record is, and that SQLite has none.
func outboxNote(pg bool) string {
	if !pg {
		return "outbox record: none on SQLite (the two partial outbox indexes are Postgres's)"
	}
	return "outbox record: at the start (nodes booted, app published, nothing driven) and at the end of the run, pages of " + outboxPosIndex + " and " + outboxAgentIdx +
		" as pg_relation_size / block_size read live, and the row count of " + outboxTable + " (count(*))"
}
