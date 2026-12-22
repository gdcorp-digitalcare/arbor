package sqlite_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// The steps are read by position (docs/read-write.md W8), and every read
// of them seeks an index; none scans turn_step. With 200 other sessions in
// the database, written before and after the one read:
//
//   - a ledger page's steps have no statement of their own: they are the
//     step rows the ledger read already reads (StepRowsQuery), which seeks
//     the session's steps by (session_id, pos) (docs/bugs.md K-82), or, past
//     most positions, turn_step_pos_idx (the planner's choice by the
//     cursor's value);
//   - the snapshot's read of every step of a session, and of the window of
//     time the activity figures read, seeks the session's steps by
//     (session_id, pos), in position order.
func TestStepReadsSeekAnIndex(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	coordtest.SeedConversations(t, s, "before", 100, 3)
	coordtest.SeedConversations(t, s, "mine", 1, 3)
	coordtest.SeedConversations(t, s, "after", 100, 3)
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)
	var hi int64
	require.NoError(t, s.DB().QueryRow(`SELECT max(pos) FROM turn_step WHERE agent_id LIKE 'mine-s0-%'`).Scan(&hi))

	type read struct {
		name, index string
		q           string
		args        []any
	}
	var reads []read
	add := func(name, index string, q string, args []any) {
		reads = append(reads, read{name: name, index: index, q: q, args: args})
	}
	q, args := sqlite.StepsQuery("mine-s0", time.Time{}, 0)
	add("every step of the session", "turn_step_session_pos_idx (session_id=?", q, args)
	q, args = sqlite.StepsQuery("mine-s0", coordtest.T0(), 10_000)
	add("a window of time", "turn_step_session_pos_idx (session_id=?", q, args)
	add("the ledger read's step rows from the start", "turn_step_session_pos_idx (session_id=?", sqlite.StepRowsQuery, []any{"mine-s0", 0})
	add("the ledger read's step rows at the tip", "turn_step", sqlite.StepRowsQuery, []any{"mine-s0", hi})
	for _, r := range reads {
		t.Run(r.name, func(t *testing.T) {
			p := plan(t, s, r.q, r.args...)
			t.Logf("plan:\n%s", strings.Join(p, "\n"))
			assert.Contains(t, strings.Join(p, "\n"), r.index)
			for _, line := range p {
				// the outer sort reads the limited result back (the newest
				// steps, in position order): a scan of that subquery, not of a table
				assert.False(t, strings.HasPrefix(line, "SCAN") && !strings.HasPrefix(line, "SCAN (subquery"), "a scan: %q in\n%s", line, strings.Join(p, "\n"))
			}
		})
	}

	// main's read, by commit time, for the record
	main := `SELECT agent_id, epoch, step, pos, entries, processed, meter, final, committed_at, notes, rekey FROM turn_step_read
		WHERE committed_at > ? AND agent_id IN (SELECT id FROM agent WHERE session_id = ?) ORDER BY committed_at, agent_id, epoch, step LIMIT ?`
	t.Logf("main's read by commit time:\n%s", strings.Join(plan(t, s, main, 0, "mine-s0", 200), "\n"))
}

// The newest steps of a session (StepLimit keeps the highest positions) are
// read by the session's key, (session_id, pos) (docs/bugs.md K-82), never by
// walking turn_step_pos_idx backward from the end of the table looking for
// the session's rows: with a short session written first among many
// sessions, that walk reads the whole table to find three rows. The limit
// below the session's steps, with and without a window, for a long session
// and for the old short one, on a database never analyzed and one analyzed.
func TestTheNewestStepsOfASessionSeekItsSessionsKey(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	coordtest.SeedConversations(t, s, "small", 1, 3)
	coordtest.SeedConversations(t, s, "other", 150, 3)
	coordtest.SeedConversations(t, s, "long", 1, 600)
	for _, analyzed := range []bool{false, true} {
		if analyzed {
			_, err := s.DB().Exec(`ANALYZE`)
			require.NoError(t, err)
		}
		for _, c := range []struct {
			name, session string
			since         time.Time
			limit         int
		}{
			{"the old short session", "small-s0", time.Time{}, 2},
			{"the old short session in a window", "small-s0", coordtest.T0(), 2},
			{"the long session", "long-s0", time.Time{}, 100},
			{"the long session in a window", "long-s0", coordtest.T0(), 100},
		} {
			t.Run(map[bool]string{false: "never analyzed", true: "analyzed"}[analyzed]+"/"+c.name, func(t *testing.T) {
				q, args := sqlite.StepsQuery(c.session, c.since, c.limit)
				p := strings.Join(plan(t, s, q, args...), "\n")
				t.Logf("plan:\n%s", p)
				assert.Contains(t, p, "turn_step_session_pos_idx (session_id=?", "the session's key")
				assert.NotContains(t, p, "turn_step_pos_idx", "never a walk of the position index")
				for _, line := range strings.Split(p, "\n") {
					assert.False(t, strings.HasPrefix(line, "SCAN") && !strings.HasPrefix(line, "SCAN (subquery"), "a scan: %q in\n%s", line, p)
				}
			})
		}
	}
}
