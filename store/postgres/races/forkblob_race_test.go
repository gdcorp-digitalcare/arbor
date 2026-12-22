//go:build integration

package races_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
)

// A fork names its origin's blobs (turn_step.entries_ref, outbox_event.payload_ref)
// by copying the references, without _blob_put and so without the FOR KEY SHARE
// that _blob_put holds on a blob it names. The question: can the archive (or the
// deletion) of the origin, whose _remove_rows deletes the blobs no committed row
// names, delete a blob the fork then commits a reference to?
//
// It cannot, because both take the origin's session row first: fork_session
// FOR NO KEY UPDATE and its first statement, archive_session and
// delete_session FOR UPDATE, and the two conflict.
//
//   - fork first: the archive waits on the row until the fork commits; it then
//     re-reads the row (READ COMMITTED), every later statement of the
//     procedure takes a fresh snapshot and sees the fork's rows, so
//     _remove_rows keeps every blob they name (and the fork's event in the
//     origin moved its head, so archive_session is refused as stale anyway).
//   - archive first: the fork waits on the row, then re-reads it archived (or
//     gone) and refuses before reading any row of the origin; it has read
//     nothing before that lock.
//
// Each test is an exact interleave with no wall clock: a holder transaction
// stalls the first caller while it holds the origin's row, pg_blocking_pids
// shows the second waiting on it, then the holder goes. After both finish
// (either may fail) every blob any remaining row names must exist.

type forkKit struct {
	t    *testing.T
	ctx  context.Context
	s    *postgres.CoordinationStore
	pool *pgxpool.Pool
	t0   time.Time
}

func newForkKit(t *testing.T) *forkKit {
	t.Helper()
	ctx := context.Background()
	pool := newPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool, postgres.WithAttempts(1), postgres.WithBackoff(func(int) time.Duration { return 0 }))
	require.NoError(t, err)
	return &forkKit{t: t, ctx: ctx, s: s, pool: pool, t0: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
}

func forkBody(tag string) json.RawMessage { return json.RawMessage(fmt.Sprintf(`{"k": %q}`, tag)) }

func forkSha(b json.RawMessage) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// closedSession is a closed session with one step whose entries are recorded and
// whose one outbox body is outbox, and its archive record at its head.
func (k *forkKit) closedSession(sid, root string, recorded, outbox json.RawMessage) domain.SessionArchive {
	t := k.t
	t.Helper()
	ses := domain.Session{ID: sid, Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: k.t0}
	ag := domain.Agent{ID: root, SessionID: sid, DefinitionURN: "care:" + root + ":1", Status: domain.AgentInitializing,
		State: json.RawMessage(`{}`), MaxLifetimeAt: k.t0.Add(24 * time.Hour), CreatedAt: k.t0}
	require.NoError(t, k.s.CreateSession(k.ctx, ses, []domain.Agent{ag},
		[]domain.Message{{ID: "boot-" + root, SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: k.t0, CreatedAt: k.t0}}, nil))
	c, ok, err := k.s.ClaimAgent(k.ctx, root, "node-a", time.Minute, k.t0)
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	require.NoError(t, k.s.CommitStep(k.ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: recorded, Consumed: seqs, Status: domain.AgentRunning, Done: true,
			Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: root, Epoch: c.Agent.Epoch, Kind: "reply", Payload: outbox})}}}, k.t0))
	require.NoError(t, k.s.ReleaseLease(k.ctx, root, c.Agent.Epoch))
	_, err = k.s.KillSubtree(k.ctx, root, k.t0)
	require.NoError(t, err)
	return k.archiveRecord(sid)
}

func (k *forkKit) archiveRecord(sid string) domain.SessionArchive {
	snap, err := domain.SessionSnapshotOf(k.ctx, k.s, domain.SnapshotQuery{SessionIDs: []string{sid}})
	require.NoError(k.t, err)
	require.NotZero(k.t, snap.Head)
	return domain.SessionArchive{Ref: "art_" + sid, Size: 1, Head: snap.Head, At: k.t0.Add(time.Hour)}
}

func (k *forkKit) forkCmd(from string, at int64, fromRoot, to, toRoot string) domain.ForkCmd {
	return domain.ForkCmd{From: from, At: at, NewID: to, AgentIDs: map[string]string{fromRoot: toRoot}, By: "operator"}
}

func forkWaitFor(t *testing.T, what string, cond func() (bool, error)) {
	t.Helper()
	for i := 0; i < 200000; i++ {
		ok, err := cond()
		require.NoError(t, err, what)
		if ok {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("never saw: %s", what)
}

// waitBlocked waits until a statement containing text waits on a lock held by
// pid (any pid when 0), and returns the waiter's pid.
func (k *forkKit) waitBlocked(what string, holder int, text string) int {
	k.t.Helper()
	var waiter int
	forkWaitFor(k.t, what, func() (bool, error) {
		var pid int
		var blockers []int32
		err := k.pool.QueryRow(k.ctx, `
			SELECT a.pid, pg_blocking_pids(a.pid)
			  FROM pg_stat_activity a
			 WHERE a.datname = current_database() AND a.pid <> pg_backend_pid()
			   AND a.wait_event_type = 'Lock' AND a.query LIKE '%' || $1 || '%'
			 LIMIT 1`, text).Scan(&pid, &blockers)
		if err != nil {
			if strings.Contains(err.Error(), "no rows") {
				return false, nil
			}
			return false, err
		}
		if holder == 0 {
			waiter = pid
			return true, nil
		}
		for _, b := range blockers {
			if int(b) == holder {
				waiter = pid
				return true, nil
			}
		}
		return false, nil
	})
	return waiter
}

// holder is a transaction that holds locks until it is released.
type forkHolder struct {
	tx      pgx.Tx
	pid     int
	ctx     context.Context
	t       *testing.T
	release func()
}

func (k *forkKit) hold(setup func(tx pgx.Tx)) *forkHolder {
	tx, err := k.pool.Begin(k.ctx)
	require.NoError(k.t, err)
	h := &forkHolder{tx: tx, ctx: k.ctx, t: k.t}
	done := false
	h.release = func() {
		if !done {
			done = true
			_ = tx.Rollback(k.ctx)
		}
	}
	k.t.Cleanup(h.release)
	require.NoError(k.t, tx.QueryRow(k.ctx, `SELECT pg_backend_pid()`).Scan(&h.pid))
	setup(tx)
	return h
}

// holdBlob holds FOR KEY SHARE on a blob, as a commit that named it through
// _blob_put does: the archive's FOR UPDATE on its candidates waits for it.
func (k *forkKit) holdBlob(sha string) *forkHolder {
	return k.hold(func(tx pgx.Tx) {
		_, err := tx.Exec(k.ctx, `SELECT 1 FROM ledger_blob WHERE sha = $1 FOR KEY SHARE`, sha)
		require.NoError(k.t, err)
	})
}

// holdSessionID inserts, uncommitted, a copy of session from under the id
// newID: fork_session's INSERT INTO session waits on its unique key, after
// the fork has taken its origin's row and read its rows.
func (k *forkKit) holdSessionID(from, newID string) *forkHolder {
	return k.hold(func(tx pgx.Tx) {
		var cols string
		require.NoError(k.t, tx.QueryRow(k.ctx, `SELECT string_agg(quote_ident(column_name), ', ' ORDER BY ordinal_position)
			FROM information_schema.columns WHERE table_name = 'session' AND table_schema = current_schema() AND is_generated = 'NEVER'`).Scan(&cols))
		for _, q := range []string{
			`CREATE TEMP TABLE hold_session ON COMMIT DROP AS SELECT ` + cols + ` FROM session WHERE id = '` + from + `'`,
			`UPDATE hold_session SET id = '` + newID + `'`,
			`INSERT INTO session (` + cols + `) SELECT ` + cols + ` FROM hold_session`,
		} {
			_, err := tx.Exec(k.ctx, q)
			require.NoError(k.t, err, q)
		}
	})
}

// dangling lists every sha a remaining turn_step or outbox_event row names that
// ledger_blob does not hold.
func (k *forkKit) dangling() []string {
	rows, err := k.pool.Query(k.ctx, `
		SELECT r.ref FROM (SELECT entries_ref AS ref FROM turn_step WHERE entries_ref IS NOT NULL
		                   UNION SELECT payload_ref FROM outbox_event WHERE payload_ref IS NOT NULL) r
		 WHERE NOT EXISTS (SELECT 1 FROM ledger_blob b WHERE b.sha = r.ref)`)
	require.NoError(k.t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		require.NoError(k.t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(k.t, rows.Err())
	return out
}

func (k *forkKit) sessionExists(id string) bool {
	var n int
	require.NoError(k.t, k.pool.QueryRow(k.ctx, `SELECT count(*) FROM session WHERE id = $1`, id).Scan(&n))
	return n > 0
}

// remover is the origin's archive or deletion.
type remover struct {
	name string
	text string // the statement's text, to find it in pg_stat_activity
	run  func(k *forkKit, sid string, rec domain.SessionArchive) error
}

var forkRemovers = []remover{
	{"archive", "archive_session(", func(k *forkKit, sid string, rec domain.SessionArchive) error {
		return k.s.ArchiveSession(k.ctx, sid, rec)
	}},
	{"delete", "delete_session(", func(k *forkKit, sid string, _ domain.SessionArchive) error {
		_, err := k.s.DeleteSession(k.ctx, sid)
		return err
	}},
}

func TestForkAndArchiveLeaveNoDanglingBlob(t *testing.T) {
	for _, rm := range forkRemovers {
		rm := rm

		// the fork takes the origin's row first and stalls; the removal waits on
		// the row, and goes when the fork has committed
		t.Run(rm.name+"/fork first", func(t *testing.T) {
			k := newForkKit(t)
			x, y := forkBody("entries-x"), forkBody("outbox-y")
			rec := k.closedSession("ses-s", "s-root", x, y)

			h := k.holdSessionID("ses-s", "ses-f")
			var wg sync.WaitGroup
			var forkErr, rmErr error
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, forkErr = k.s.ForkSession(k.ctx, k.forkCmd("ses-s", rec.Head, "s-root", "ses-f", "f-root"), k.t0)
			}()
			forkPid := k.waitBlocked("fork_session waiting on its new session's key, holding the origin's row", h.pid, "fork_session(")

			wg.Add(1)
			go func() { defer wg.Done(); rmErr = rm.run(k, "ses-s", rec) }()
			k.waitBlocked("the removal waiting on the origin's row, held by the fork", forkPid, rm.text)

			h.release()
			wg.Wait()
			t.Logf("fork: %v; %s: %v", forkErr, rm.name, rmErr)
			require.Empty(t, k.dangling(), "a remaining row names a blob that is gone")
			require.NoError(t, forkErr)
			require.True(t, k.sessionExists("ses-f"))
		})

		// the removal takes the origin's row first and stalls on its blobs; the
		// fork waits on the row, and goes when the removal has committed
		t.Run(rm.name+"/removal first", func(t *testing.T) {
			k := newForkKit(t)
			x, y := forkBody("entries-x"), forkBody("outbox-y")
			rec := k.closedSession("ses-s", "s-root", x, y)

			h := k.holdBlob(forkSha(x))
			var wg sync.WaitGroup
			var forkErr, rmErr error
			wg.Add(1)
			go func() { defer wg.Done(); rmErr = rm.run(k, "ses-s", rec) }()
			rmPid := k.waitBlocked("the removal waiting on a blob a holder names, holding the origin's row", h.pid, rm.text)

			wg.Add(1)
			go func() {
				defer wg.Done()
				_, forkErr = k.s.ForkSession(k.ctx, k.forkCmd("ses-s", rec.Head, "s-root", "ses-f", "f-root"), k.t0)
			}()
			k.waitBlocked("fork_session waiting on the origin's row, held by the removal", rmPid, "fork_session(")

			h.release()
			wg.Wait()
			t.Logf("fork: %v; %s: %v", forkErr, rm.name, rmErr)
			require.Empty(t, k.dangling(), "a remaining row names a blob that is gone")
			require.NoError(t, rmErr)
			require.Error(t, forkErr, "a fork of a session removed in the meantime is refused")
			require.False(t, k.sessionExists("ses-f"))
		})
	}

	// The chain: F1 is a fork of S, so S and F1 name the same blobs. A fork F2 of
	// F1 stalls holding F1's row; S is archived meanwhile (F1's rows keep the
	// blobs, so nothing is deleted); F1's archive waits for F2 and then runs
	// against a fork that has committed.
	t.Run("fork of a fork against the archive of its ancestor and of itself", func(t *testing.T) {
		k := newForkKit(t)
		x, y := forkBody("entries-x"), forkBody("outbox-y")
		recS := k.closedSession("ses-s", "s-root", x, y)
		_, err := k.s.ForkSession(k.ctx, k.forkCmd("ses-s", recS.Head, "s-root", "ses-f1", "f1-root"), k.t0)
		require.NoError(t, err)
		recS = k.archiveRecord("ses-s") // the fork wrote an event into S: its head moved
		recF1 := k.archiveRecord("ses-f1")

		h := k.holdSessionID("ses-f1", "ses-f2")
		var wg sync.WaitGroup
		var forkErr, archS, archF1 error
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, forkErr = k.s.ForkSession(k.ctx, k.forkCmd("ses-f1", recF1.Head, "f1-root", "ses-f2", "f2-root"), k.t0)
		}()
		forkPid := k.waitBlocked("the fork of F1 stalled, holding F1's row", h.pid, "fork_session(")

		// S's archive does not touch F1's row: it runs to the end now
		archS = k.s.ArchiveSession(k.ctx, "ses-s", recS)
		require.NoError(t, archS)
		require.Empty(t, k.dangling(), "F1's rows keep the blobs of the archived S")

		wg.Add(1)
		go func() { defer wg.Done(); archF1 = k.s.ArchiveSession(k.ctx, "ses-f1", recF1) }()
		k.waitBlocked("F1's archive waiting on F1's row, held by the fork", forkPid, "archive_session(")

		h.release()
		wg.Wait()
		t.Logf("fork F2: %v; archive F1: %v", forkErr, archF1)
		require.Empty(t, k.dangling(), "a remaining row names a blob that is gone")
		require.NoError(t, forkErr)
	})
}
