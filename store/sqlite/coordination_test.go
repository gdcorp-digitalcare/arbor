package sqlite_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// The contract suite, over a file per scenario: what the memory and
// Postgres stores pass, this one passes.
//
// Not the generated case of a stream's prev (coordtest.StreamPrevOnSeeds):
// it costs seconds on this store under the race detector, so it runs in the
// integration run (streamprev_full_test.go) and, there, in full mode;
// the two shapes it caught are hand-written cases of this suite.
func TestCoordinationStore_Contract(t *testing.T) {
	skip := map[string]string{streamPrevGenerated: "the generated case costs seconds on SQLite under the race detector; its shapes that were wrong are two hand-written cases of this suite, and its six seeds run in the store's integration run (store/sqlite/streamprev_full_test.go)"}
	if raceEnabled {
		skip[inboxCapByPath] = "it holds an inbox at its cap of 1,000 rows (one commit of 1,000 sends, 4.8 s here under the race detector, then a fork and an import of it, 3 s): about 10 s on SQLite with the detector, 0.3 s without it; it runs without the detector in the store's integration run and under it on the memory store"
	}
	coordtest.RunSkipping(t, func(t *testing.T) domain.CoordinationStore {
		s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })
		t.Cleanup(func() { requireSessionColumnsAfter(t, s.DB()) }) // before the close: on what the case left
		return s
	}, skip)
}

// inboxCapByPath is the suite's case of the inbox cap, path by path.
const inboxCapByPath = "Inbox/InboxCapByPath"

// streamPrevGenerated is the suite's generated case of a stream's prev.
const streamPrevGenerated = "Bindings/StreamPrevIsTheDefinitionsOnGeneratedSessions"

// A store whose database is closed answers every call unavailable, as the
// memory store that is down and the Postgres store whose pool is closed do.
func TestCoordinationStore_Down(t *testing.T) {
	coordtest.RunDown(t, func(t *testing.T) (domain.CoordinationStore, func()) {
		s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
		require.NoError(t, err)
		return s, func() { require.NoError(t, s.Close()) }
	})
}

// The point of the file: what was committed is there after a reopen, with
// the ledger position where it was.
func TestStateSurvivesReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "arbor.db")
	at := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	s, err := sqlite.Open(path)
	require.NoError(t, err)
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0", Params: []byte(`{"x":1}`)}, Status: domain.SessionRunning, Labels: map[string]string{"k": "v"}, CreatedAt: at, EntryAgent: "a1"}
	root := domain.Agent{ID: "a1", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentInitializing, State: []byte(`{"n":1}`),
		Modules: map[string]json.RawMessage{"http": json.RawMessage(`{"path":"/chat"}`)}, MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	boot := domain.Message{ID: "b", SessionID: "s1", ToAgent: "a1", Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{root}, []domain.Message{boot}, nil))
	c, ok, err := s.ClaimAgent(ctx, "a1", "n1", time.Minute, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: []byte(`[{"type":"message","role":"assistant","content":"hi"}]`), Consumed: []int64{c.Due[0].Seq}, Status: domain.AgentRunning, Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: "a1", Epoch: c.Agent.Epoch, Kind: "reply", Payload: []byte(`{"text":"hi"}`)})}}}, at))
	// a crash: the turn never finished
	require.NoError(t, s.Close())

	s, err = sqlite.Open(path)
	require.NoError(t, err)
	defer s.Close()
	got, err := s.GetSession(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, "v", got.Labels["k"])
	assert.JSONEq(t, `{"x":1}`, string(got.Params))
	assert.Equal(t, "a1", got.EntryAgent)
	a, err := s.GetAgent(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, a.Status)
	assert.Equal(t, "", a.LeaseHolder, "one process per file: the dead process's lease is released at open")
	assert.JSONEq(t, `{"n":1}`, string(a.State))
	// so the next claim resumes the unfinished turn at once
	c2, ok, err := s.ClaimAgent(ctx, "a1", "n2", time.Minute, at.Add(time.Second))
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, c2.Resume, 1, "the journal survived")
	assert.Equal(t, 1, c2.Agent.FailedTurns)
	assert.Contains(t, string(c2.Resume[0].Entries), `"hi"`)
	entries, err := s.LedgerSince(ctx, "s1", 0, 100)
	require.NoError(t, err)
	require.Len(t, entries, 4, "boot, its consumption, the step that processed it, the reply")
	assert.Equal(t, []int64{1, 2, 3, 4}, []int64{entries[0].Pos, entries[1].Pos, entries[2].Pos, entries[3].Pos})
	assert.Equal(t, domain.EntryStep, entries[2].Entry)
	own, err := s.ActorLedger(ctx, "s1", "a1", 0, 0, false)
	require.NoError(t, err)
	require.Len(t, own, 3, "the agent's own ledger survived: received, recorded, sent")
	assert.Equal(t, []int64{2, 3, 4}, []int64{own[0].Pos, own[1].Pos, own[2].Pos})
	assert.Equal(t, int64(3), c2.Agent.LedgerHead)
	seq, _, err := s.InsertMessage(ctx, domain.Message{ID: "m", SessionID: "s1", ToAgent: "a1", Kind: domain.KindUserMsg, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}, at)
	require.NoError(t, err)
	assert.EqualValues(t, 5, seq, "the ledger position continues where it was")
}

// An admin command opens the file beside a running node: it must leave the
// node's leases alone (Open, a node starting, releases them).
func TestOpenBesideKeepsLeases(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "arbor.db")
	at := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	s, err := sqlite.Open(path)
	require.NoError(t, err)
	defer s.Close()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: at, EntryAgent: "a1"}
	root := domain.Agent{ID: "a1", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentInitializing, MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	boot := domain.Message{ID: "b", SessionID: "s1", ToAgent: "a1", Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{root}, []domain.Message{boot}, nil))
	_, ok, err := s.ClaimAgent(ctx, "a1", "n1", time.Minute, at)
	require.NoError(t, err)
	require.True(t, ok)

	admin, err := sqlite.OpenBeside(path)
	require.NoError(t, err)
	other := domain.Session{ID: "s2", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: at}
	require.NoError(t, admin.CreateSession(ctx, other, nil, nil, nil))
	require.NoError(t, admin.Close())

	a, err := s.GetAgent(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, "n1", a.LeaseHolder, "the running node keeps its lease")
	_, err = s.GetSession(ctx, "s2")
	require.NoError(t, err, "and sees what the admin command wrote")
}

// Deleting a session and its fork leaves no row behind in any kernel table,
// including those no read reaches once the session is gone (an actor's own
// ledger, a fork's origin positions, the subject index, the write ends).
func TestDeleteSessionLeavesNoRow(t *testing.T) {
	ctx := context.Background()
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	defer s.Close()
	tables := []string{"session", "session_subject", "agent", "message", "turn_step", "outbox_event", "ledger_event", "binding", "ledger_origin", "actor_ledger", "write_end", "ledger_blob"}
	count := func(table string) int {
		var n int
		require.NoError(t, s.DB().QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&n))
		return n
	}
	sessions := coordtest.ClosedRichSession(t, s)
	for _, table := range tables {
		require.NotZero(t, count(table), "the fixture writes %s", table)
	}
	for _, id := range sessions {
		deleted, err := s.DeleteSession(ctx, id)
		require.NoError(t, err)
		require.True(t, deleted)
	}
	for _, table := range tables {
		assert.Zero(t, count(table), "%s is empty", table)
	}
}

// The ledger's bytes are stored once in ledger_blob and shared by a fork
// (coordtest LedgerBlobs): a fork adds no blob row, reads its copies
// re-keyed, identical bytes share a row, and a removal takes only the rows
// nothing else names.
func TestLedgerBlobs(t *testing.T) {
	ctx := context.Background()
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	defer s.Close()
	coordtest.LedgerBlobs(t, s, func() int {
		var n int
		require.NoError(t, s.DB().QueryRowContext(ctx, `SELECT count(*) FROM ledger_blob`).Scan(&n))
		return n
	})
}

// Every row that names a session carries its placement (docs/2026-11-07-design-placement.md
// §6): a column the table derives from the session id, as domain.PlacementOf
// does; a table keyed by its agent derives it from the agent id, which
// carries its session's. A table with a session_id or an agent_id column
// and no placement fails here; the tables keyed by neither (a position's
// origin, a content's bytes, the position counter) are listed.
func TestEveryRowNamingASessionCarriesItsPlacement(t *testing.T) {
	ctx := context.Background()
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	defer s.Close()
	coordtest.ClosedRichSession(t, s)

	keyOf := map[string]string{"session": "id", "turn_step": "agent_id", "outbox_event": "agent_id", "actor_ledger": "agent_id", "agent_open_turn": "agent_id"}
	unplaced := map[string]bool{"ledger_origin": true, "ledger_blob": true, "ledger_pos": true}
	rows, err := s.DB().QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	require.NoError(t, err)
	var tables []string
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		tables = append(tables, n)
	}
	require.NoError(t, rows.Close())
	cols := func(table string) map[string]bool {
		out := map[string]bool{}
		r, err := s.DB().QueryContext(ctx, `SELECT name FROM pragma_table_xinfo(?)`, table)
		require.NoError(t, err)
		defer r.Close()
		for r.Next() {
			var n string
			require.NoError(t, r.Scan(&n))
			out[n] = true
		}
		return out
	}
	placed := 0
	for _, table := range tables {
		c := cols(table)
		if unplaced[table] {
			assert.False(t, c["session_id"] || c["agent_id"], "%s names a session or an actor: it carries a placement", table)
			assert.False(t, c["placement"], "%s names no session", table)
			continue
		}
		key := keyOf[table]
		if key == "" {
			key = "session_id"
		}
		if !c[key] {
			continue // a module's or a plane's table on the same handle: not the kernel's
		}
		require.True(t, c["placement"], "%s names a session and carries no placement", table)
		r, err := s.DB().QueryContext(ctx, `SELECT `+key+`, placement FROM `+table)
		require.NoError(t, err)
		n := 0
		for r.Next() {
			var id, p string
			require.NoError(t, r.Scan(&id, &p))
			assert.Equal(t, domain.PlacementOf(id), p, "%s row of %q", table, id)
			n++
		}
		require.NoError(t, r.Close())
		if table != "lifecycle_call" && table != "agent_open_turn" { // the fixture may leave no turn open
			assert.Positive(t, n, "the fixture writes %s", table)
		}
		placed++
	}
	assert.Equal(t, 12, placed, "session, session_subject, agent, message, turn_step, agent_open_turn, outbox_event, ledger_event, binding, write_end, actor_ledger, lifecycle_call")
}

// An outbox row sent with no body keeps no ledger blob (coordtest
// OutboxNoBodyBlobs).
func TestAnOutboxRowWithNoBodyKeepsNoBlob(t *testing.T) {
	ctx := context.Background()
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	defer s.Close()
	coordtest.OutboxNoBodyBlobs(t, s, func() int {
		var n int
		require.NoError(t, s.DB().QueryRowContext(ctx, `SELECT count(*) FROM ledger_blob`).Scan(&n))
		return n
	})
}
