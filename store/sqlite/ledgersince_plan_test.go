package sqlite_test

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// The books' read past a head (LedgerSince, which a followed Ledger page
// polls on every frame, K-34) reads its four kinds of rows by seeks, never a
// scan of a table, on a database never analyzed and on one analyzed, with a
// large session at an older head and other sessions written after it. The
// statements are ledgerSince's (coordination.go) and the step read's
// (StepRowsQuery), each written here as the store writes it.
//
// That they visit no more rows than they return is
// TestTheLedgerReadPastAHeadVisitsOnlyWhatItReturns (K-79).
func TestTheLedgerReadPastAHeadScansNoTable(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	coordtest.SeedConversations(t, s, "mine", 1, 200)
	coordtest.SeedConversations(t, s, "other", 100, 3)
	sid := "mine-s0"
	var head int64
	require.NoError(t, s.DB().QueryRow(`SELECT max(seq) - 30 FROM message WHERE session_id = ?`, sid).Scan(&head))

	reads := []struct {
		name string
		q    string
		args []any
		uses string
	}{
		{"messages", sqlite.LedgerMessagesQuery, ledgerMessagesArgs(sid, head), "message_session_idx (session_id=?"},
		{"outbox", sqlite.LedgerOutboxQuery, ledgerOutboxArgs(sid, head), "outbox_session_pos_idx (session_id=? AND pos>?)"},
		{"events", sqlite.LedgerEventsQuery, []any{sid, head}, "ledger_event_session_idx (session_id=? AND pos>?)"},
		{"steps", sqlite.StepRowsQuery, []any{sid, head}, "turn_step_session_pos_idx (session_id=? AND pos>?)"},
	}
	for _, analyzed := range []bool{false, true} {
		if analyzed {
			_, err := s.DB().Exec(`ANALYZE`)
			require.NoError(t, err)
		}
		for _, r := range reads {
			t.Run(map[bool]string{false: "never analyzed", true: "analyzed"}[analyzed]+"/"+r.name, func(t *testing.T) {
				p := plan(t, s, r.q, r.args...)
				all := strings.Join(p, "\n")
				t.Logf("plan:\n%s", all)
				for _, line := range p {
					assert.False(t, strings.HasPrefix(line, "SCAN"), "a scan: %q in\n%s", line, all)
				}
				if r.uses != "" {
					assert.Contains(t, all, r.uses, "the session's rows are found by its key")
				}
			})
		}
	}
}

// The statements' arguments, in their order.
func ledgerMessagesArgs(sid string, head int64) []any { return []any{sid, head, sid, head} }
func ledgerOutboxArgs(sid string, head int64) []any   { return []any{sid, head} }

// The same reads visit no more rows than they return (K-79): the message
// read seeks `seq > ?` and `processed_pos > ?` of the session apart, the
// outbox read the session's actors' positions past the head, and the event
// read is pinned to the session's index, so none of them reads what the
// session wrote before the head, nor what other sessions wrote after it.
//
// SQLite's driver here (modernc) exposes no scan status, so the rows a plan
// visits are read off the plan: each SEARCH or SCAN line of a table the
// ledger holds is the count of that table's rows its constraints name (a
// rowid=? lookup is one row of those returned, counted with the returned),
// counted by a COUNT(*) of the same constraints. Visited must not pass twice
// the returned (the message read's two seeks may meet the same row) and a
// small bound. Seeded as the plan test above, and as it is with the big
// session written last (the first probe of K-79 planned the event read's
// database-wide range there), never analyzed and analyzed.
func TestTheLedgerReadPastAHeadVisitsOnlyWhatItReturns(t *testing.T) {
	const bound = 4
	for _, mineLast := range []bool{false, true} {
		for _, analyzed := range []bool{false, true} {
			name := map[bool]string{false: "big session first", true: "big session last"}[mineLast] + "/" +
				map[bool]string{false: "never analyzed", true: "analyzed"}[analyzed]
			t.Run(name, func(t *testing.T) {
				s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
				require.NoError(t, err)
				t.Cleanup(func() { _ = s.Close() })
				if mineLast {
					coordtest.SeedConversations(t, s, "other", 100, 3)
					coordtest.SeedConversations(t, s, "mine", 1, 200)
				} else {
					coordtest.SeedConversations(t, s, "mine", 1, 200)
					coordtest.SeedConversations(t, s, "other", 100, 3)
				}
				if analyzed {
					_, err := s.DB().Exec(`ANALYZE`)
					require.NoError(t, err)
				}
				sid := "mine-s0"
				var head int64
				require.NoError(t, s.DB().QueryRow(`SELECT max(seq) - 30 FROM message WHERE session_id = ?`, sid).Scan(&head))
				reads := []struct {
					name string
					q    string
					args []any
				}{
					{"messages", sqlite.LedgerMessagesQuery, ledgerMessagesArgs(sid, head)},
					{"outbox", sqlite.LedgerOutboxQuery, ledgerOutboxArgs(sid, head)},
					{"events", sqlite.LedgerEventsQuery, []any{sid, head}},
				}
				for _, r := range reads {
					var returned int
					require.NoError(t, s.DB().QueryRow(`SELECT count(*) FROM (`+r.q+`)`, r.args...).Scan(&returned))
					p := plan(t, s, r.q, r.args...)
					visited := visitedByPlan(t, s, p, sid, head)
					t.Logf("%s: returned %d, visited %d\n%s", r.name, returned, visited, strings.Join(p, "\n"))
					assert.Positive(t, returned, "%s: the seed gives the read rows past the head", r.name)
					assert.LessOrEqual(t, visited, 2*returned+bound, "%s visits rows it does not return:\n%s", r.name, strings.Join(p, "\n"))
				}
			})
		}
	}
}

var planLine = regexp.MustCompile(`^(?:SEARCH|SCAN) (\w+)(?: USING (?:COVERING )?(?:INDEX \w+|INTEGER PRIMARY KEY))?(?: \((.*)\))?$`)

// visitedByPlan is the rows the plan's lines of the ledger's tables visit,
// less their rowid=? lookups (each of those is a returned row).
func visitedByPlan(t *testing.T, s *sqlite.Store, p []string, sid string, head int64) int {
	t.Helper()
	tables := map[string]string{"message": "message", "o": "outbox_event", "outbox_event": "outbox_event", "ledger_event": "ledger_event"}
	var agents []string
	rows, err := s.DB().Query(`SELECT id FROM agent WHERE session_id = ?`, sid)
	require.NoError(t, err)
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		agents = append(agents, id)
	}
	require.NoError(t, rows.Err())
	rows.Close()
	total := 0
	for _, line := range p {
		m := planLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		table, ok := tables[m[1]]
		if !ok {
			continue
		}
		var terms []string
		var args []any
		bindAgents, lookup := false, false
		for _, c := range strings.Split(m[2], " AND ") {
			if c == "" {
				continue
			}
			col, op, found := strings.Cut(strings.TrimSuffix(c, "?"), "=")
			if !found {
				col, _, _ = strings.Cut(strings.TrimSuffix(c, "?"), ">")
				op = ">"
			} else {
				op = "="
			}
			switch {
			case col == "rowid" && op == "=":
				lookup = true
			case col == "session_id":
				args = append(args, sid)
			case col == "agent_id":
				bindAgents = true
				args = append(args, nil)
			default:
				args = append(args, head)
			}
			terms = append(terms, col+" "+op+" ?")
		}
		if lookup {
			continue
		}
		{
			q := `SELECT count(*) FROM ` + table
			if len(terms) > 0 {
				q += ` WHERE ` + strings.Join(terms, " AND ")
			}
			if !bindAgents {
				var n int
				require.NoError(t, s.DB().QueryRow(q, args...).Scan(&n), q)
				total += n
				continue
			}
			for _, a := range agents {
				bound := make([]any, len(args))
				for i, v := range args {
					bound[i] = v
					if v == nil {
						bound[i] = a
					}
				}
				var n int
				require.NoError(t, s.DB().QueryRow(q, bound...).Scan(&n), fmt.Sprint(q, bound))
				total += n
			}
		}
	}
	return total
}
