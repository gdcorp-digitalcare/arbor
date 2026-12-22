//go:build integration

package postgres_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The blob lock order (a soak on Postgres logged deadlock detected, SQLSTATE
// 40P01, on commit_step, archive_session and renew_leases). The hypothesis
// under test: _blob_put holds FOR KEY SHARE on every ledger_blob row a commit
// names until the transaction ends, in the order the step names them (the
// recorded entries first, then each outbox body), while _remove_rows (an
// archive's) locks its candidate blobs FOR UPDATE in sha order. A commit that
// names Y then X (sha(X) < sha(Y)) and an archive of another session whose
// rows name both then wait on each other.
//
// The tests assert the cure's behaviour, that no call fails: they are red on
// the code that locks in the step's order.

// blobKit is a store over a fresh database, with the helpers the blob tests
// share. Its calls return errors (they run in goroutines); setup helpers
// require.
type blobKit struct {
	t    *testing.T
	ctx  context.Context
	s    *postgres.CoordinationStore
	pool *pgxpool.Pool
	t0   time.Time
}

const blobNode, blobTTL = "node-a", time.Minute

func newBlobKit(t *testing.T, maxConns int32, opts ...postgres.Option) *blobKit {
	t.Helper()
	ctx := context.Background()
	var pool *pgxpool.Pool
	if maxConns > 0 {
		pool = integtest.NewPool(t, adminURL, integtest.WithMaxConns(maxConns))
	} else {
		pool = newPool(t)
	}
	// one attempt and no wait: a deadlock the server breaks reaches the test
	// as the error, not as a retry that hides it
	opts = append([]postgres.Option{postgres.WithAttempts(1), postgres.WithBackoff(func(int) time.Duration { return 0 })}, opts...)
	s, err := postgres.NewCoordinationStore(ctx, pool, opts...)
	require.NoError(t, err)
	return &blobKit{t: t, ctx: ctx, s: s, pool: pool, t0: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
}

func blobRaw(v string) json.RawMessage { return json.RawMessage(v) }

// blobBody is a JSON text in the form jsonb prints it, so a body written as
// the recorded entries and the same body written as an outbox payload are
// the same bytes, and one ledger_blob row.
func blobBody(tag string) json.RawMessage { return blobRaw(fmt.Sprintf(`{"k": %q}`, tag)) }

func blobSha(b json.RawMessage) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (k *blobKit) agent(id, sid, parent string) domain.Agent {
	return domain.Agent{ID: id, SessionID: sid, ParentID: parent, DefinitionURN: "care:" + id + ":1", Status: domain.AgentInitializing,
		State: blobRaw(`{}`), MaxLifetimeAt: k.t0.Add(24 * time.Hour), CreatedAt: k.t0}
}

// createSession opens session sid with one root agent and its boot message.
func (k *blobKit) createSession(sid, root string) {
	k.t.Helper()
	ses := domain.Session{ID: sid, Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: k.t0}
	require.NoError(k.t, k.s.CreateSession(k.ctx, ses, []domain.Agent{k.agent(root, sid, "")},
		[]domain.Message{{ID: "boot-" + root, SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: blobRaw(`{}`), DeliverAt: k.t0, CreatedAt: k.t0}}, nil))
}

func (k *blobKit) claim(id string) domain.Claim {
	k.t.Helper()
	c, ok, err := k.s.ClaimAgent(k.ctx, id, blobNode, blobTTL, k.t0)
	require.NoError(k.t, err)
	require.True(k.t, ok, "claim %s", id)
	return c
}

func blobSeqs(c domain.Claim) []int64 {
	out := make([]int64, 0, len(c.Due))
	for _, m := range c.Due {
		out = append(out, m.Seq)
	}
	return out
}

func (k *blobKit) outbox(agent string, epoch int64, body json.RawMessage) domain.Send {
	return domain.OutboxSend(domain.OutboxEvent{AgentID: agent, Epoch: epoch, Kind: "reply", Payload: body})
}

// closedSession is a closed session whose one step names recorded as its
// entries and outbox as an outbox body, ready to archive: the record
// archive_session takes.
func (k *blobKit) closedSession(sid, root string, recorded, outbox json.RawMessage) domain.SessionArchive {
	k.t.Helper()
	k.createSession(sid, root)
	c := k.claim(root)
	require.NoError(k.t, k.s.CommitStep(k.ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: blobNode,
		Out: domain.Step{Recorded: recorded, Consumed: blobSeqs(c), Status: domain.AgentRunning, Done: true,
			Send: []domain.Send{k.outbox(root, c.Agent.Epoch, outbox)}}}, k.t0))
	require.NoError(k.t, k.s.ReleaseLease(k.ctx, root, c.Agent.Epoch))
	_, err := k.s.KillSubtree(k.ctx, root, k.t0)
	require.NoError(k.t, err)
	snap, err := domain.SessionSnapshotOf(k.ctx, k.s, domain.SnapshotQuery{SessionIDs: []string{sid}})
	require.NoError(k.t, err)
	require.NotZero(k.t, snap.Head)
	return domain.SessionArchive{Ref: "art_" + sid, Size: 1, Head: snap.Head, At: k.t0.Add(time.Hour)}
}

// waitFor polls cond up to n times (no sleep: each poll is a round trip,
// and the loop yields between them); the bound is a count, not a time.
func waitFor(t *testing.T, n int, what string, cond func() (bool, error)) {
	t.Helper()
	for i := 0; i < n; i++ {
		ok, err := cond()
		require.NoError(t, err, what)
		if ok {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("never saw: %s (after %d polls)", what, n)
}

// blockedBy is the pid of the backend running a statement that starts with
// prefix and is waiting on a lock, and the pids blocking it.
func (k *blobKit) blockedBy(prefix string) (pid int, blockers []int32, err error) {
	err = k.pool.QueryRow(k.ctx, `
		SELECT a.pid, pg_blocking_pids(a.pid)
		  FROM pg_stat_activity a
		 WHERE a.datname = current_database() AND a.wait_event_type = 'Lock' AND a.query LIKE $1 || '%'
		 LIMIT 1`, prefix).Scan(&pid, &blockers)
	if err != nil && strings.Contains(err.Error(), "no rows") {
		return 0, nil, nil
	}
	return pid, blockers, err
}

// A commit that names two blobs in the reverse of their sha order and an
// archive of another session whose rows name the same two never deadlock,
// and the commit's blobs are there when it commits.
//
// The interleave, with no wall clock in it (before the cure the commit held
// Y, the higher sha, while it waited for X, and the archive held X while it
// waited for Y):
//
//  1. a transaction holds FOR UPDATE on the child agent the commit sends a
//     message to. commit_step's rows name Y (its entries) and X (an outbox
//     body) by sha, and the message's INSERT then waits on that agent row (its
//     foreign key's FOR KEY SHARE); the commit has put nothing yet, it puts
//     its blobs last, in sha order;
//  2. archive_session of the other session runs to the end: it locks X and Y
//     (nothing holds them) and deletes them, as no committed row names them
//     any more: the commit's rows are uncommitted;
//  3. the holder rolls back. The commit puts X and Y, in that order, putting
//     again what the archive deleted: every sha its rows name exists.
func TestBlobOrder_CommitAndArchiveNeverDeadlock(t *testing.T) {
	k := newBlobKit(t, 12)
	ctx := k.ctx

	// X < Y by sha; the commit names Y, then X
	x, y := blobBody("blob-1"), blobBody("blob-2")
	if blobSha(x) > blobSha(y) {
		x, y = y, x
	}
	require.Less(t, blobSha(x), blobSha(y))

	// the session to archive: its rows name both bodies, so both are its
	// candidates, and both rows exist (committed) before anything starts
	rec := k.closedSession("ses-archive", "a-root", x, y)

	// the session that commits: a root and a child it may send to
	k.createSession("ses-commit", "b-root")
	c := k.claim("b-root")
	child := k.agent("b-child", "ses-commit", "b-root")
	require.NoError(t, k.s.CommitStep(ctx, domain.StepCommit{AgentID: "b-root", Epoch: c.Agent.Epoch, Step: 1, Node: blobNode,
		Out: domain.Step{Recorded: blobRaw(`[]`), Consumed: blobSeqs(c), Status: domain.AgentRunning,
			Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: "boot-child", SessionID: "ses-commit", ToAgent: "b-child", FromAgent: "b-root",
				Kind: domain.KindBoot, Payload: blobRaw(`{}`), DeliverAt: k.t0, CreatedAt: k.t0})}}}, k.t0))
	// step 2 of the same turn is the commit under test
	commit := domain.StepCommit{AgentID: "b-root", Epoch: c.Agent.Epoch, Step: 2, Node: blobNode,
		Out: domain.Step{Recorded: y, Done: true, Send: []domain.Send{
			domain.MessageSend(domain.Message{ID: "to-child", SessionID: "ses-commit", ToAgent: "b-child", FromAgent: "b-root",
				Kind: domain.KindUserMsg, Payload: blobRaw(`{"text": "more"}`), DeliverAt: k.t0, CreatedAt: k.t0}),
			k.outbox("b-root", c.Agent.Epoch, x)}}}

	// (1) the holder
	hold, err := k.pool.Begin(ctx)
	require.NoError(t, err)
	released := false
	release := func() {
		if !released {
			released = true
			_ = hold.Rollback(ctx)
		}
	}
	defer release()
	_, err = hold.Exec(ctx, `SELECT 1 FROM agent WHERE id = 'b-child' FOR UPDATE`)
	require.NoError(t, err)

	var wg sync.WaitGroup
	var commitErr error
	wg.Add(1)
	go func() { defer wg.Done(); commitErr = k.s.CommitStep(ctx, commit, k.t0) }()
	k.waitBlockedOn("commit_step waiting on the child's agent row", 0, "SELECT commit_step(")

	// (2) the archive, to its end
	archiveErr := k.s.ArchiveSession(ctx, "ses-archive", rec)
	var n int
	require.NoError(t, k.pool.QueryRow(ctx, `SELECT count(*) FROM ledger_blob WHERE sha = ANY ($1)`, []string{blobSha(x), blobSha(y)}).Scan(&n))
	require.Zero(t, n, "the archive deleted both blobs: no committed row names them")

	// (3) let the commit go on to its blobs
	release()
	wg.Wait()
	t.Logf("commit: %s", detailOf(commitErr))
	t.Logf("archive: %s", detailOf(archiveErr))
	require.NoError(t, commitErr, "the commit (a deadlock is SQLSTATE 40P01)")
	require.NoError(t, archiveErr, "the archive (a deadlock is SQLSTATE 40P01)")
	got, err := danglingBlobs(ctx, k.pool, "")
	require.NoError(t, err)
	require.Empty(t, got, "every sha a row names is stored (the commit put the blobs the archive deleted)")
}

// The agent-row order (K-88, cycles B and C). A locker that holds one agent
// row and waits for another, and a locker that takes the same two in the
// other order, deadlock. renew_leases updated the rows of its array one at
// a time inside one transaction, in the caller's order, and held every one
// to the end; commit_step (its ancestors' sums) and the subtree walks
// (terminate, kill, sweep) take other rows under the session's row. The
// cure: a renewal is one row at a time, committed after each (a procedure),
// so it never holds a row while it waits for another.
//
// Both tests are exact interleaves, with no wall clock: a holder transaction
// stalls the call under test on a message row it needs, pg_blocking_pids
// says who waits on whom, then the holder goes.

// agentKit is a session with a root, its child, both leased to blobNode.
type agentKit struct {
	*blobKit
	sid, root, child string
	rootEpoch        int64
	childClaim       domain.Claim
}

func newAgentKit(t *testing.T, sid string) *agentKit {
	t.Helper()
	k := &agentKit{blobKit: newBlobKit(t, 12), sid: sid, root: sid + "-root", child: sid + "-child"}
	k.createSession(sid, k.root)
	c := k.claim(k.root)
	k.rootEpoch = c.Agent.Epoch
	child := k.agent(k.child, sid, k.root)
	require.NoError(t, k.s.CommitStep(k.ctx, domain.StepCommit{AgentID: k.root, Epoch: c.Agent.Epoch, Step: 1, Node: blobNode,
		Out: domain.Step{Recorded: blobRaw(`[]`), Consumed: blobSeqs(c), Status: domain.AgentRunning,
			Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: "boot-" + k.child, SessionID: sid, ToAgent: k.child, FromAgent: k.root,
				Kind: domain.KindBoot, Payload: blobRaw(`{}`), DeliverAt: k.t0, CreatedAt: k.t0})}}}, k.t0))
	k.childClaim = k.claim(k.child)
	return k
}

// holdRow starts a transaction that locks the message row seq and returns
// its release.
func (k *blobKit) holdMessage(seq int64) (release func()) {
	k.t.Helper()
	tx, err := k.pool.Begin(k.ctx)
	require.NoError(k.t, err)
	done := false
	release = func() {
		if !done {
			done = true
			_ = tx.Rollback(k.ctx)
		}
	}
	k.t.Cleanup(release)
	_, err = tx.Exec(k.ctx, `SELECT 1 FROM message WHERE seq = $1 FOR UPDATE`, seq)
	require.NoError(k.t, err)
	return release
}

// waitBlockedOn waits until a statement starting with one of prefixes waits
// on a lock held by pid (any pid when 0) and returns the waiter's pid.
func (k *blobKit) waitBlockedOn(what string, pid int, prefixes ...string) int {
	k.t.Helper()
	var waiter int
	waitFor(k.t, 200000, what, func() (bool, error) {
		for _, p := range prefixes {
			w, blockers, err := k.blockedBy(p)
			if err != nil {
				return false, err
			}
			if w == 0 {
				continue
			}
			if pid == 0 {
				waiter = w
				return true, nil
			}
			for _, b := range blockers {
				if int(b) == pid {
					waiter = w
					return true, nil
				}
			}
		}
		return false, nil
	})
	return waiter
}

const renewPrefixes = "SELECT renew_leases("

// A child's commit holds the child's row and, further on, updates its
// ancestors' sums; a renewal of [ancestor, child] holds the ancestor and
// waits for the child. They never deadlock.
//
//  1. a holder locks the message the child's commit consumes; the commit,
//     which holds the session and the child's row, waits on the message;
//  2. the renewal updates the root (free: the commit has not reached it),
//     then the child, held by the commit: it waits;
//  3. the holder goes: the commit updates the root's sum, which a renewal
//     that kept its row would hold.
func TestAgentOrder_CommitAndRenewNeverDeadlock(t *testing.T) {
	k := newAgentKit(t, "ses-b")
	boot := k.childClaim.Due[0].Seq
	release := k.holdMessage(boot)

	var wg sync.WaitGroup
	var commitErr, renewErr error
	var renewed []string
	wg.Add(1)
	go func() {
		defer wg.Done()
		commitErr = k.s.CommitStep(k.ctx, domain.StepCommit{AgentID: k.child, Epoch: k.childClaim.Agent.Epoch, Step: 1, Node: blobNode,
			Out: domain.Step{Recorded: blobRaw(`[]`), Consumed: []int64{boot}, Status: domain.AgentRunning, Done: true}}, k.t0)
	}()
	commitPid := k.waitBlockedOn("the child's commit waiting on its message", 0, "SELECT commit_step(")

	wg.Add(1)
	go func() {
		defer wg.Done()
		renewed, renewErr = k.s.RenewLeases(k.ctx, blobNode, []string{k.root, k.child}, blobTTL, k.t0)
	}()
	k.waitBlockedOn("the renewal waiting on the child's row", commitPid, renewPrefixes, "CALL renew_leases(")

	release()
	wg.Wait()
	t.Logf("commit: %v; renew: %v %v", commitErr, renewed, renewErr)
	require.NoError(t, commitErr, "the commit (a deadlock is SQLSTATE 40P01)")
	require.NoError(t, renewErr, "the renewal (a deadlock is SQLSTATE 40P01)")
	require.Equal(t, []string{k.root, k.child}, renewed)
}

// A kill of a subtree walks the root first and then its child; a renewal of
// [child, root] holds the child and waits for the root. They never deadlock.
//
//  1. a holder locks a message waiting in the root's inbox; the kill, which
//     holds the session and the root's row, waits on it (it marks the
//     inbox processed as it closes the root);
//  2. the renewal updates the child (free), then the root, held by the
//     kill: it waits;
//  3. the holder goes: the kill goes on to the child.
func TestAgentOrder_TerminateAndRenewNeverDeadlock(t *testing.T) {
	k := newAgentKit(t, "ses-c")
	seq, stored, err := k.s.InsertMessage(k.ctx, domain.Message{ID: "hello", SessionID: k.sid, ToAgent: k.root,
		Kind: domain.KindUserMsg, Payload: blobRaw(`{"text": "hi"}`), DeliverAt: k.t0, CreatedAt: k.t0}, k.t0)
	require.NoError(t, err)
	require.True(t, stored)
	release := k.holdMessage(seq)

	var wg sync.WaitGroup
	var killErr, renewErr error
	var renewed []string
	wg.Add(1)
	go func() { defer wg.Done(); _, killErr = k.s.KillSubtree(k.ctx, k.root, k.t0) }()
	killPid := k.waitBlockedOn("the kill waiting on the root's message", 0, "SELECT kill_subtree(")

	wg.Add(1)
	go func() {
		defer wg.Done()
		renewed, renewErr = k.s.RenewLeases(k.ctx, blobNode, []string{k.child, k.root}, blobTTL, k.t0)
	}()
	k.waitBlockedOn("the renewal waiting on the root's row", killPid, renewPrefixes, "CALL renew_leases(")

	release()
	wg.Wait()
	t.Logf("kill: %v; renew: %v %v", killErr, renewed, renewErr)
	require.NoError(t, killErr, "the kill (a deadlock is SQLSTATE 40P01)")
	require.NoError(t, renewErr, "the renewal (a deadlock is SQLSTATE 40P01)")
}

// The closing commit's outcome blob (K-88, the edge A leaves). commit_step
// puts the step's blobs in sha order, then its closing path puts one more:
// _transition(closed) -> _maybe_close_session writes the session's outcome
// (_blob_put of {status, end_reason}), a body nearly the same in every
// session, so a hot shared blob. A commit that holds X (FOR KEY SHARE) and
// then wants the outcome O with sha(O) < sha(X), against archive_session of
// a closed session whose rows name both (O FOR UPDATE first, then X), is a
// cycle.

// closing is a session whose root has been told to terminate and has a
// claim at a new epoch: its next commit is the final step that closes it.
type closing struct {
	sid, root string
	claim     domain.Claim
	term      int64
	extra     int64
}

// closingSession opens sid with a root that ran one step, is terminated
// (status closing, a terminate message), and, when extra, has one more
// message in its inbox (sent before the terminate: a closing agent takes none)
// that the closing commit does not consume.
func (k *blobKit) closingSession(sid, root string, extra bool) closing {
	k.t.Helper()
	k.createSession(sid, root)
	c := k.claim(root)
	require.NoError(k.t, k.s.CommitStep(k.ctx, domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: blobNode,
		Out: domain.Step{Recorded: blobRaw(`[]`), Consumed: blobSeqs(c), Status: domain.AgentRunning, Done: true}}, k.t0))
	out := closing{sid: sid, root: root}
	if extra {
		seq, stored, err := k.s.InsertMessage(k.ctx, domain.Message{ID: "late-" + sid, SessionID: sid, ToAgent: root,
			Kind: domain.KindUserMsg, Payload: blobRaw(`{"text": "late"}`), DeliverAt: k.t0, CreatedAt: k.t0}, k.t0)
		require.NoError(k.t, err)
		require.True(k.t, stored)
		out.extra = seq
	}
	_, err := k.s.TerminateSubtree(k.ctx, root, k.t0)
	require.NoError(k.t, err)
	out.claim = k.claim(root)
	for _, m := range out.claim.Due {
		if m.Kind == domain.KindTerminate {
			out.term = m.Seq
		}
	}
	require.NotZero(k.t, out.term, "the terminate message is due")
	return out
}

// closeCommit is the final step: the entries x, the terminate consumed, the
// agent closed (so the session closes in this commit).
func (k *blobKit) closeCommit(c closing, x json.RawMessage) domain.StepCommit {
	return domain.StepCommit{AgentID: c.root, Epoch: c.claim.Agent.Epoch, Step: 1, Node: blobNode,
		Out: domain.Step{Recorded: x, Consumed: []int64{c.term}, Status: domain.AgentClosed, Done: true}}
}

func (k *blobKit) snapshotArchive(sid string) domain.SessionArchive {
	k.t.Helper()
	snap, err := domain.SessionSnapshotOf(k.ctx, k.s, domain.SnapshotQuery{SessionIDs: []string{sid}})
	require.NoError(k.t, err)
	require.NotZero(k.t, snap.Head)
	return domain.SessionArchive{Ref: "art_" + sid, Size: 1, Head: snap.Head, At: k.t0.Add(time.Hour)}
}

func (k *blobKit) outcomeSha(sid string) string {
	k.t.Helper()
	var sha string
	require.NoError(k.t, k.pool.QueryRow(k.ctx, `SELECT o.payload_ref FROM outbox_event o JOIN agent a ON a.id = o.agent_id
		WHERE a.session_id = $1 AND o.kind = 'outcome'`, sid).Scan(&sha))
	return sha
}

func detailOf(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return fmt.Sprintf("SQLSTATE %s: %s DETAIL: %s", pe.Code, pe.Message, pe.Detail)
	}
	return fmt.Sprint(err)
}

// The interleave, with no wall clock in it (before the cure the commit held
// X from its sorted loop while it waited for the outcome O, the archive held
// O while it waited for X, and sha(O) < sha(X)):
//
//  1. a holder locks the closing agent's late message. The commit's rows name
//     X (its entries) by sha, then _transition(closed) marks the agent's unread
//     inbox processed: it waits on the message, before the session's outcome
//     row is written and before any blob is put (they go last, in sha order);
//  2. archive_session of the other closed session (the same shape, so the
//     same X and O) runs to its end: it locks O and X, which nothing holds,
//     and deletes them;
//  3. the holder goes: the commit writes the outcome row, then puts X and O in
//     sha order, putting again what the archive deleted.
func TestBlobOrder_ClosingCommitAndArchiveNeverDeadlock(t *testing.T) {
	k := newBlobKit(t, 12)
	ctx := k.ctx

	// learn the outcome's sha from a session closed the same way, then pick
	// X with sha(X) > sha(O)
	probe := k.closingSession("ses-probe", "p-root", false)
	require.NoError(t, k.s.CommitStep(ctx, k.closeCommit(probe, blobBody("probe")), k.t0))
	o := k.outcomeSha("ses-probe")
	var x json.RawMessage
	for i := 0; ; i++ {
		x = blobBody(fmt.Sprintf("closing-%d", i))
		if blobSha(x) > o {
			break
		}
		require.Less(t, i, 200, "no body sorts after the outcome")
	}

	// the session to archive: closed the same way, with X; its rows name O and X
	arch := k.closingSession("ses-archive", "a-root", false)
	require.NoError(t, k.s.CommitStep(ctx, k.closeCommit(arch, x), k.t0))
	require.Equal(t, o, k.outcomeSha("ses-archive"), "the same outcome body")
	rec := k.snapshotArchive("ses-archive")
	// the probe's rows name O too: only the archive's go, so O is the archive's to delete
	_, err := k.s.DeleteSession(ctx, "ses-probe")
	require.NoError(t, err)

	// the session that commits
	cm := k.closingSession("ses-commit", "c-root", true)
	release := k.holdMessage(cm.extra)

	var wg sync.WaitGroup
	var commitErr error
	wg.Add(1)
	go func() { defer wg.Done(); commitErr = k.s.CommitStep(ctx, k.closeCommit(cm, x), k.t0) }()
	k.waitBlockedOn("the closing commit waiting on the late message", 0, "SELECT commit_step(")

	archiveErr := k.s.ArchiveSession(ctx, "ses-archive", rec)
	var n int
	require.NoError(t, k.pool.QueryRow(ctx, `SELECT count(*) FROM ledger_blob WHERE sha = ANY ($1)`, []string{o, blobSha(x)}).Scan(&n))
	require.Zero(t, n, "the archive deleted both blobs: no committed row names them")

	release()
	wg.Wait()
	t.Logf("sha(O) = %s < sha(X) = %s", o, blobSha(x))
	t.Logf("commit: %s", detailOf(commitErr))
	t.Logf("archive: %s", detailOf(archiveErr))
	require.NoError(t, commitErr, "the closing commit (a deadlock is SQLSTATE 40P01)")
	require.NoError(t, archiveErr, "the archive (a deadlock is SQLSTATE 40P01)")
	got, err := danglingBlobs(ctx, k.pool, "")
	require.NoError(t, err)
	require.Empty(t, got, "every sha a row names is stored (the outcome included)")
	var outcome string
	require.NoError(t, k.pool.QueryRow(ctx, `SELECT coalesce(outcome ->> 'status', '') FROM session WHERE id = 'ses-commit'`).Scan(&outcome))
	require.NotEmpty(t, outcome, "the session's outcome was kept from the blob put at the end")
}

// import_session puts a step's entries and each outbox row's payload as it
// reaches the row (the steps in the plan's order, then the outbox rows by
// position), not in sha order. An import whose steps name Y (the higher sha)
// and then X, against an archive that locks X then Y, are a cycle.
//
//  1. a holder takes Y FOR KEY SHARE (a commit that has put Y);
//  2. archive_session of a closed session naming X and Y locks X, then waits
//     on Y (FOR UPDATE against the holder's share);
//  3. the import puts Y (a share, compatible with the holder's), then X,
//     which the archive holds: it waits on the archive;
//  4. the holder goes: the archive wants Y, which the import holds.
func TestBlobOrder_ImportAndArchiveNeverDeadlock(t *testing.T) {
	k := newBlobKit(t, 12)
	ctx := k.ctx
	x, y := blobBody("import-1"), blobBody("import-2")
	if blobSha(x) > blobSha(y) {
		x, y = y, x
	}
	require.Less(t, blobSha(x), blobSha(y))

	// the session to archive names both (its step X, its outbox body Y)
	rec := k.closedSession("ses-archive", "a-root", x, y)

	// the session imported: a root whose first step is Y and its second X
	k.createSession("ses-src", "s-root")
	c := k.claim("s-root")
	require.NoError(t, k.s.CommitStep(ctx, domain.StepCommit{AgentID: "s-root", Epoch: c.Agent.Epoch, Step: 1, Node: blobNode,
		Out: domain.Step{Recorded: y, Consumed: blobSeqs(c), Status: domain.AgentRunning}}, k.t0))
	require.NoError(t, k.s.CommitStep(ctx, domain.StepCommit{AgentID: "s-root", Epoch: c.Agent.Epoch, Step: 2, Node: blobNode,
		Out: domain.Step{Recorded: x, Status: domain.AgentRunning, Done: true}}, k.t0))
	snap, err := domain.SessionSnapshotOf(ctx, k.s, domain.SnapshotQuery{SessionIDs: []string{"ses-src"}, Ledger: true, Outside: true, Bindings: true})
	require.NoError(t, err)
	arc := domain.Archive{Session: snap.Session, Head: snap.Head, Actors: snap.Agents, Bindings: snap.Bindings, Entries: snap.Entries, Outside: snap.Outside}
	for _, ag := range snap.Agents {
		own, err := k.s.ActorLedger(ctx, "ses-src", ag.ID, 0, 0, false)
		require.NoError(t, err)
		arc.Index = append(arc.Index, domain.IndexRowsOf(ag.ID, own)...)
	}
	cmd := domain.ImportCmd{Archive: arc, NewID: "ses-imported", AgentIDs: map[string]string{"s-root": "ses-imported-root"}, BindingIDs: map[string]string{}, By: "op"}
	for _, b := range arc.Bindings {
		cmd.BindingIDs[b.ID] = "ses-imported-" + b.ID
	}

	// the import's own blobs are the archive's bytes, re-keyed: they must be
	// the shas X and Y for the test to mean anything (checked on a copy)
	t.Logf("sha(X) %s sha(Y) %s", blobSha(x), blobSha(y))

	// (1) the holder
	hold, err := k.pool.Begin(ctx)
	require.NoError(t, err)
	released := false
	release := func() {
		if !released {
			released = true
			_ = hold.Rollback(ctx)
		}
	}
	defer release()
	_, err = hold.Exec(ctx, `SELECT 1 FROM ledger_blob WHERE sha = $1 FOR KEY SHARE`, blobSha(y))
	require.NoError(t, err)

	var wg sync.WaitGroup
	var archiveErr, importErr error
	wg.Add(1)
	go func() { defer wg.Done(); archiveErr = k.s.ArchiveSession(ctx, "ses-archive", rec) }()
	archivePid := k.waitBlockedOn("archive_session waiting on the holder's blob", 0, "SELECT archive_session(")

	wg.Add(1)
	go func() { defer wg.Done(); _, importErr = k.s.ImportSession(ctx, cmd, k.t0) }()
	k.waitBlockedOn("import_session waiting on the archive", archivePid, "%FROM import_session(")

	release()
	wg.Wait()
	t.Logf("archive: %s", detailOf(archiveErr))
	t.Logf("import: %s", detailOf(importErr))
	require.NoError(t, archiveErr, "the archive (a deadlock is SQLSTATE 40P01)")
	require.NoError(t, importErr, "the import (a deadlock is SQLSTATE 40P01)")
}
