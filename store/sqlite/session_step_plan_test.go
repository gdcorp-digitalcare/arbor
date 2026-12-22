package sqlite_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// A session's step is found by its session step (turn_step.session_step) by
// one seek of turn_step_session_step_idx (session_id, session_step), whatever
// the other sessions hold: the position of the step a reader names by its
// number, and the newest steps of a session by number, backward, which stop
// at their limit. The reads that ask them are the next change's; this holds
// the index to the statements they will send.
func TestASessionStepIsOneSeekOfItsIndex(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	coordtest.SeedConversations(t, s, "other", 100, 3)
	coordtest.SeedConversations(t, s, "mine", 1, 40)
	_, err = s.DB().Exec(`ANALYZE`)
	require.NoError(t, err)

	for _, c := range []struct{ name, q string }{
		{"the position of a step by its number", `SELECT pos FROM turn_step WHERE session_id = ? AND session_step = ?`},
		{"the steps from a number on", `SELECT pos FROM turn_step WHERE session_id = ? AND session_step >= ? ORDER BY session_step LIMIT 10`},
		{"the newest steps by number", `SELECT pos FROM turn_step WHERE session_id = ? AND session_step <= ? ORDER BY session_step DESC LIMIT 10`},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := plan(t, s, c.q, "mine-s0", 2)
			t.Logf("plan:\n%s", strings.Join(p, "\n"))
			assert.Contains(t, strings.Join(p, "\n"), "USING INDEX turn_step_session_step_idx (session_id=? AND session_step")
			for _, line := range p {
				assert.False(t, strings.HasPrefix(line, "SCAN"), "a scan: %q", line)
				assert.NotContains(t, line, "TEMP B-TREE", "a sort: %q", line)
			}
		})
	}
}

// The sweeper's and the pump's reads leave an uncarried outbox row out, and
// the partial indexes that serve them (outbox_unpumped_pos_idx,
// outbox_unpumped_agent_pos_idx) exclude it: a row marked in the table is
// not read by either, and the heal's read of the delivered rows still reads it.
func TestTheSweepersAndThePumpsReadsLeaveAnUncarriedRowOut(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	session, before := coordtest.UncarriedFixture(t, s)
	marked := before[len(before)-1].Pos
	_, err = s.DB().Exec(`UPDATE outbox_event SET uncarried = 1 WHERE pos = ?`, marked)
	require.NoError(t, err)
	coordtest.CheckUncarriedSkipped(t, s, session, before, marked)
}
