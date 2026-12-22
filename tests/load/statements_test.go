package load_test

// The server's own account of a drive's statements (K-56: what a turn
// costs in Postgres): pg_stat_statements, on only when LOAD_PG_STATEMENTS=1
// starts the embedded server with the library preloaded and
// pg_stat_statements.track = all, so the statements inside the procedures
// are counted beside the calls the node sends. The extension costs the
// server time on every statement: a run with it on is not compared with a
// run without it.

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// statementsOn says whether the run asked for the statements' statistics.
func statementsOn(getenv func(string) string) bool { return getenv("LOAD_PG_STATEMENTS") == "1" }

// Statement is one statement of the drive as the server counted it.
type Statement struct {
	TopLevel bool    `json:"top_level"`
	Calls    int64   `json:"calls"`
	TotalMS  float64 `json:"total_ms"`
	Rows     int64   `json:"rows"`
	Hit      int64   `json:"shared_blocks_hit"`
	Query    string  `json:"query"`
}

// StatementRecord is a drive's statements: the totals of those the node
// sent (top level: one is one round trip) and of those run inside them,
// and the statements that took the most time.
type StatementRecord struct {
	Posts       int         `json:"posts"`
	TopCalls    int64       `json:"top_level_calls"`
	TopMS       float64     `json:"top_level_ms"`
	NestedCalls int64       `json:"nested_calls"`
	Distinct    int         `json:"distinct_statements"`
	Top         []Statement `json:"top"`
}

// statementsKept is how many statements a record lists.
const statementsKept = 30

// resetStatements makes the extension in the run's database and empties
// its counts, so what is read after the drive is the drive's (and the
// harness's own few reads around it).
func resetStatements(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements"); err != nil {
		return fmt.Errorf("LOAD_PG_STATEMENTS=1 and the server has no pg_stat_statements: %w", err)
	}
	_, err := pool.Exec(ctx, "SELECT pg_stat_statements_reset()")
	return err
}

// readStatements reads the run's database's statements since the reset.
func readStatements(ctx context.Context, pool *pgxpool.Pool, posts int) (*StatementRecord, error) {
	rows, err := pool.Query(ctx, `SELECT toplevel, calls, total_exec_time, rows, shared_blks_hit, query
		FROM pg_stat_statements
		WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
		ORDER BY total_exec_time DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []Statement
	for rows.Next() {
		var s Statement
		if err := rows.Scan(&s.TopLevel, &s.Calls, &s.TotalMS, &s.Rows, &s.Hit, &s.Query); err != nil {
			return nil, err
		}
		all = append(all, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return statementRecord(all, posts), nil
}

// statementRecord totals the statements (given by time, the longest
// first) and keeps the first statementsKept.
func statementRecord(all []Statement, posts int) *StatementRecord {
	rec := &StatementRecord{Posts: posts, Distinct: len(all)}
	for _, s := range all {
		if s.TopLevel {
			rec.TopCalls += s.Calls
			rec.TopMS += s.TotalMS
		} else {
			rec.NestedCalls += s.Calls
		}
	}
	rec.Top = all
	if len(rec.Top) > statementsKept {
		rec.Top = rec.Top[:statementsKept]
	}
	return rec
}

// oneLine is a statement's text on one line, cut for a table's cell.
func oneLine(q string, max int) string {
	q = strings.ReplaceAll(strings.Join(strings.Fields(q), " "), "|", "\\|")
	if len(q) > max {
		q = q[:max] + "…"
	}
	return q
}

// statementsMarkdown is the statements' section over every run holding one.
func statementsMarkdown(gs []*group) string {
	var b strings.Builder
	for _, g := range gs {
		for _, r := range g.runs {
			s := r.Statements
			if s == nil {
				continue
			}
			per := func(n float64) float64 {
				if s.Posts == 0 {
					return 0
				}
				return n / float64(s.Posts)
			}
			fmt.Fprintf(&b, "\n### %s, %d x %d, %s, run %d\n\n", g.config, g.sessions, g.turns, latencyName(msDuration(g.latencyMS)), r.Run)
			fmt.Fprintf(&b, "Over %d posted turns: %d statements sent by the nodes and the harness (top level: each is one round trip), %.1f a turn, %.1f ms of the server's execution time in sum, %.2f ms a turn; %d statements run inside them (%.1f a turn); %d distinct statements.\n\n",
				s.Posts, s.TopCalls, per(float64(s.TopCalls)), s.TopMS, per(s.TopMS), s.NestedCalls, per(float64(s.NestedCalls)), s.Distinct)
			b.WriteString("| level | calls | a turn | total ms | mean ms | ms a turn | rows | shared blocks hit | hit a call | statement |\n|---|---|---|---|---|---|---|---|---|---|\n")
			for _, q := range s.Top {
				level := "inside"
				if q.TopLevel {
					level = "top"
				}
				mean, hit := 0.0, 0.0
				if q.Calls > 0 {
					mean, hit = q.TotalMS/float64(q.Calls), float64(q.Hit)/float64(q.Calls)
				}
				fmt.Fprintf(&b, "| %s | %d | %.2f | %.1f | %.3f | %.3f | %d | %d | %.1f | `%s` |\n", level, q.Calls, per(float64(q.Calls)), q.TotalMS, mean, per(q.TotalMS), q.Rows, q.Hit, hit, oneLine(q.Query, 160))
			}
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "\n## Postgres statements over the drive (pg_stat_statements)\n\nThe server's own count, emptied before the drive and read after it, with `pg_stat_statements.track = all`: a top-level statement is one the nodes (or the harness, a few around the drive) sent, an inside one ran within a procedure, and an inside statement's time is also within its caller's. The " +
		fmt.Sprint(statementsKept) + " that took the most time are listed; the whole is totalled. The extension costs the server time on every statement, so this run's times are not compared with a run without it.\n" + b.String()
}
