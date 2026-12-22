package runtime

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Every kernel store operation, failing (docs/model.md §2.4, §8). Each of
// the coordination store's 43 methods (domain.CoordinationStore) is failed
// where a node or a use case calls it, twice: returning the store's
// unavailable error without reaching the store, and reaching the store
// under a context that is already done (which every store refuses as
// unavailable, changing nothing: coordtest CancelledContextChangesNothing
// for the writes, CancelledReadsAreRefused for the reads). Recovery is
// shown: no lost message, none consumed twice, no actor left without a
// claim, the error surfaced where the model says.
//
// The node's calls are failed here (faultStore, both modes) and in the
// files named. The use cases' calls are failed by the root package's
// sweeps, each cell in both modes (sweepCells): "write sweep" is
// faults_sweep_test.go TestEveryStoreCallOfAWritingUseCaseMayFail (as
// before or as after, never between; the retry ends where a run with no
// fault does), "read sweep" faults_reads_test.go
// TestEveryStoreCallOfAReadMayFail (the store's error or the same answer;
// the read made again answers the same), "end sweep" faults_archive_test.go
// TestEveryCallOfASessionsEndMayFail (as the write sweep). Four methods
// have no caller outside the stores and the stress harness, so no node or
// use case can be shown surviving them; their contract scenarios cover
// them, a done context included.
//
//	method               where it fails                                    recovery asserted
//	Sessions
//	 CreateSession       write sweep CreateSession                         as the write sweep
//	 GetSession          TestATurnWhoseSessionReadFails (a turn's start);  the turn ends crash, its lease released early;
//	                     write sweep (Join, Leave, Fork, Post, ...); read   the poll resumes it; the message consumed once
//	                     sweep (ReadLedger, ReadOutbox, GetSession)
//	 ForkSession         write sweep ForkSession                           as the write sweep
//	 ImportSession       write sweep ImportSession                         as the write sweep
//	 FindSessions        read sweep FindSessions                           as the read sweep
//	 TallySessions       read sweep SessionsView (the Sessions view)       as the read sweep
//	 ListPartitions      read sweep ListPartitions                         as the read sweep
//	 SetCaps             write sweep SetCaps                               as the write sweep
//	 TerminateSession    write sweep TerminateSession                      as the write sweep
//	 ArchiveSession      end sweep ArchiveSession                          as the write sweep
//	 DeleteSession       end sweep PurgeAClosedSession,                    as the write sweep; the blobs' and keys' order
//	                     PurgeAnArchivedSession; usecase purge tests       (usecase/purge_session_test.go)
//	 OwedLifecycleCalls  end sweep (all three: the module host's pass      the command succeeds (or the store's error and
//	                     after the change); coordtest                      the retry): the call stays owed, the node's next
//	                     AckLifecycleCallIsIdempotent,                     sweep makes and acknowledges it, nothing owed;
//	                     CancelledReadsAreRefused (done); memory           lifecycle_restart_test: an owed call outlives
//	                     TestFailNextOwedLifecycleCalls                    its node, a new node's first sweep makes it
//	 AckLifecycleCall    end sweep (all three, after the module's          as OwedLifecycleCalls: the call made again by
//	                     SessionDeleted); coordtest                        the next sweep (a module accepts a call twice,
//	                     AckLifecycleCallIsIdempotent (done); memory       moduletest), then acknowledged; a failed or
//	                     TestFailNextOwedLifecycleCalls                    cancelled ack acknowledges nothing
//	 DeferLifecycleCall  the module host after a call not made: root       the call stays owed where it was and the sweep
//	                     TestAFailedDeferralLeavesTheCallOwed; coordtest   goes on; a failing call goes behind the newer
//	                     DeferLifecycleCallGoesToTheBack (done); memory    (TestAFailingModuleStarvesNoNewerCall)
//	                     TestFailNextOwedLifecycleCalls
//	 AdvanceClock        clock_fault_test TestAClockAdvancedRunsATimer-    nothing moves and nothing runs; advanced again,
//	                     AtOnce (a replay's call, failed in both modes),   the resident's notice runs the timer, the node's
//	                     TestAClockAdvancedWhoseNoticeIsLost; coordtest    clock not moved; a lost notice: the poll claims
//	                     AdvanceClockCancelled (done); memory              it; consumed once; the replay surfaces the
//	                     TestFailNextAdvanceClock; usecase TestFeed-       store's error, and its next look advances
//	                     Replay_AFailedAdvanceIsTheStoresError             again
//	Actors
//	 ListAgents          write sweep (Fork, Post, SetCaps); end sweep      as the write sweep
//	                     PurgeAClosedSession
//	 GetAgent            TestANoticeWhoseAgentReadFails (a notice),        the poll claims; the resident holds idle and asks
//	                     TestAResidentWhoseReloadFails (a resident's next  again at the next poll tick, on the same
//	                     turn); write sweep (Post, Unpark, AnswerCall)     residency; the message consumed once
//	 EnsureRootInstance  usecase TestOpenRootSurfacesAStoreFailure         the error surfaced, nothing opened
//	                     (error); coordtest InstancesRefusals (done)
//	 TerminateSubtree    none outside the stores: coordtest only           -
//	 KillSubtree         none outside the stores: coordtest only           -
//	 Sweep               TestASweepThatFails                               the next sweep terminates the expired actor
//	Participants
//	 JoinParticipant     write sweep JoinParticipant                       as the write sweep
//	 LeaveParticipant    write sweep LeaveParticipant                      as the write sweep
//	 IdentifyParticipant write sweep IdentifyParticipant                   as the write sweep
//	Inbox
//	 InsertMessage       write sweep PostMessage, UnparkAgent, AnswerCall  as the write sweep
//	 PeekDue             TestAPeekThatFailsAtTheClaim (the linger's peek,  the claim peeks again, or the poll claims; the
//	                     then the claim's too)                             message consumed once
//	Bindings
//	 ListBindings        write sweep ForkSession                           as the write sweep
//	 StreamBacklog      TestAPumpWhoseBacklogReadFails                    the sweeper's re-pump delivers it, once
//	 MarkDelivered       TestAPumpWhoseMarkFails                           the re-pump marks it; the stream holds it once
//	 OutsideSince        none outside the stores (the outbox read takes    -
//	                     SessionSnapshot): coordtest only
//	Claims
//	 ClaimAgent          TestAClaimThatFailsOnANotice                      no lease taken; the poll claims; consumed once
//	 ClaimDue            TestAPollThatFails                                no lease taken; the next poll claims
//	 RenewLeases         lease_fault_test TestRenewErrorKeepsTheTurn-      nothing extended, the turn runs on; the next
//	                     Running (error), TestARenewalUnderADoneContext    renewal extends the lease; a second failure in a
//	                     (done); lease_lapse_test (errors in a row, a      row gives the resident up at the margin (less than
//	                     call that hangs past its deadline: BlockNext,     T/3 + T/6 left at a tick: its turn cancelled,
//	                     a reply lost: FailNextAfterApply)                 nothing released, lease_lost cause lapsed); the
//	                                                                       poll after T + P
//	 ReleaseLease        TestAReleaseThatFailsAtHibernation                the lease stays the node's, by no resident; the
//	                                                                       next notice re-claims it at once
//	 WatchWork           TestAWatchThatFailsFailsTheStart (error),         Run returns the error, nothing claimed, a new node
//	                     TestAWatchThatEndsLeavesThePoll (done)            runs the turn; a watch that ended leaves the poll
//	 WatchEvict          TestAWatchThatFailsFailsTheStart (error);         as WatchWork; with no evict notice the node learns
//	                     lease_fault_test TestRenewReportingTheLease-      of a stolen lease from the renewal and abandons
//	                     LostAbandonsTheTurn (deafCoord: a watch that      the turn
//	                     delivers nothing)
//	Steps
//	 CommitStep          commit_fault_test, commitfail_test (error),       the steps before it stand; the next claim resumes;
//	                     TestACommitUnderADoneContext (done)               nothing consumed twice
//	 AppendEvents        none outside modules.go (the module host records  -
//	                     a failed lifecycle call as module_failed; no
//	                     sweep cell reaches it): coordtest
//	                     AppendEventsOutsideAStep only
//	 LoadSteps           loop/journal_fault_test.go                        the run fails with the store's error before any
//	                     TestAJournalLoadThatFails (the history walk)      model call; the same run made again reads it all
//	Ledger
//	 LedgerSince         write sweep ForkSession                           as the write sweep
//	 LedgerEvents        write sweep (Fork, SetCaps, UnparkAgent)          as the write sweep
//	 SessionSnapshot     end sweep ArchiveSession; read sweep              as the end and read sweeps
//	                     (ReadLedger, ReadOutbox, GetSession)
//	 ActorLedger         actorledger_test TestALedgerReadThatFails...      the behavior gets the error; the next read sees
//	                     (error), TestAnOwnLedgerReadUnderADoneContext     the ledger unchanged; the turn ends final

// faultMode is how an armed call fails.
type faultMode int

const (
	// failError: the call returns the store's unavailable error and never
	// reaches the store (a dropped connection, a failover).
	failError faultMode = iota
	// failDone: the call reaches the store under a context that is
	// already done; the store must refuse it as unavailable.
	failDone
)

func (m faultMode) String() string {
	if m == failDone {
		return "done_context"
	}
	return "error"
}

var faultModes = []faultMode{failError, failDone}

// failedCall is one armed call as it failed.
type failedCall struct {
	op  string
	err error
}

// faultStore is the node's store with any of the calls the node makes
// able to fail, one shot per arm, in either mode. Each armed call that
// fails is reported on failed with the error the node got.
type faultStore struct {
	Store
	mu     sync.Mutex
	armed  map[string][]faultMode
	failed chan failedCall
	// renewals is every RenewLeases outcome, failed or not.
	renewals chan error
}

func newFaultHarness(t *testing.T, mod func(*Config)) (*harness, *faultStore) {
	t.Helper()
	var fs *faultStore
	h := newHarnessDeps(t, mod, func(d *Deps) {
		fs = &faultStore{Store: d.Coord, armed: map[string][]faultMode{}, failed: make(chan failedCall, 64), renewals: make(chan error, 64)}
		d.Coord = fs
	})
	return h, fs
}

// arm makes the next call of op fail in mode.
func (s *faultStore) arm(op string, m faultMode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.armed[op] = append(s.armed[op], m)
}

// enter spends the fault armed for op, if any: the context the call is
// to reach the store with, or the error it returns instead.
func (s *faultStore) enter(ctx context.Context, op string) (context.Context, error, bool) {
	s.mu.Lock()
	q := s.armed[op]
	if len(q) == 0 {
		s.mu.Unlock()
		return ctx, nil, false
	}
	m := q[0]
	s.armed[op] = q[1:]
	s.mu.Unlock()
	if m == failError {
		return ctx, domain.Unavailable("store unavailable: "+op+" (injected)", nil), true
	}
	dead, cancel := context.WithCancel(ctx)
	cancel()
	return dead, nil, true
}

func (s *faultStore) leave(op string, fired bool, err error) error {
	if fired {
		s.failed <- failedCall{op, err}
	}
	return err
}

func faulted[T any](s *faultStore, ctx context.Context, op string, call func(context.Context) (T, error)) (T, error) {
	ctx, injected, fired := s.enter(ctx, op)
	if injected != nil {
		var zero T
		return zero, s.leave(op, fired, injected)
	}
	v, err := call(ctx)
	return v, s.leave(op, fired, err)
}

func (s *faultStore) GetAgent(ctx context.Context, id string) (domain.Agent, error) {
	return faulted(s, ctx, "GetAgent", func(ctx context.Context) (domain.Agent, error) { return s.Store.GetAgent(ctx, id) })
}

func (s *faultStore) GetSession(ctx context.Context, id string) (domain.Session, error) {
	return faulted(s, ctx, "GetSession", func(ctx context.Context) (domain.Session, error) { return s.Store.GetSession(ctx, id) })
}

func (s *faultStore) PeekDue(ctx context.Context, agentID string, now time.Time) ([]domain.Message, error) {
	return faulted(s, ctx, "PeekDue", func(ctx context.Context) ([]domain.Message, error) { return s.Store.PeekDue(ctx, agentID, now) })
}

func (s *faultStore) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	return faulted(s, ctx, "ClaimDue", func(ctx context.Context) ([]domain.Claim, error) {
		return s.Store.ClaimDue(ctx, node, ttl, limit, now)
	})
}

func (s *faultStore) ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	type won struct {
		c  domain.Claim
		ok bool
	}
	w, err := faulted(s, ctx, "ClaimAgent", func(ctx context.Context) (won, error) {
		c, ok, err := s.Store.ClaimAgent(ctx, agentID, node, ttl, now)
		return won{c, ok}, err
	})
	return w.c, w.ok, err
}

func (s *faultStore) RenewLeases(ctx context.Context, node string, ids []string, ttl time.Duration, now time.Time) ([]string, error) {
	kept, err := faulted(s, ctx, "RenewLeases", func(ctx context.Context) ([]string, error) {
		return s.Store.RenewLeases(ctx, node, ids, ttl, now)
	})
	select {
	case s.renewals <- err:
	default:
	}
	return kept, err
}

func (s *faultStore) ReleaseLease(ctx context.Context, agentID string, epoch int64) error {
	_, err := faulted(s, ctx, "ReleaseLease", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, s.Store.ReleaseLease(ctx, agentID, epoch)
	})
	return err
}

func (s *faultStore) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	_, err := faulted(s, ctx, "CommitStep", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, s.Store.CommitStep(ctx, c, now)
	})
	return err
}

func (s *faultStore) Sweep(ctx context.Context, now time.Time) (domain.SweepResult, error) {
	return faulted(s, ctx, "Sweep", func(ctx context.Context) (domain.SweepResult, error) { return s.Store.Sweep(ctx, now) })
}

func (s *faultStore) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	return faulted(s, ctx, "StreamBacklog", func(ctx context.Context) ([]domain.StreamEntry, error) {
		return s.Store.StreamBacklog(ctx, q)
	})
}

func (s *faultStore) MarkDelivered(ctx context.Context, bindingID string, pos int64, now time.Time) error {
	_, err := faulted(s, ctx, "MarkDelivered", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, s.Store.MarkDelivered(ctx, bindingID, pos, now)
	})
	return err
}

func (s *faultStore) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	return faulted(s, ctx, "ActorLedger", func(ctx context.Context) ([]domain.ActorEntry, error) {
		return s.Store.ActorLedger(ctx, sessionID, agentID, from, limit, backward)
	})
}

func (s *faultStore) WatchWork(ctx context.Context) (<-chan domain.WorkNotice, error) {
	return faulted(s, ctx, "WatchWork", func(ctx context.Context) (<-chan domain.WorkNotice, error) { return s.Store.WatchWork(ctx) })
}

func (s *faultStore) WatchEvict(ctx context.Context) (<-chan domain.EvictNotice, error) {
	return faulted(s, ctx, "WatchEvict", func(ctx context.Context) (<-chan domain.EvictNotice, error) {
		return s.Store.WatchEvict(ctx)
	})
}

// failedWith receives the armed call's failure and checks the node got
// the store's error: unavailable, retryable (a done context refused as
// unavailable, never accepted, never another code).
func failedWith(t *testing.T, fs *faultStore, op string) {
	t.Helper()
	f := recv(t, fs.failed, op+" failing")
	require.Equal(t, op, f.op)
	require.Error(t, f.err, "%s reached the store under a done context and the store accepted it", op)
	assert.True(t, domain.HasCode(f.err, domain.CodeUnavailable), "%s: the store's unavailable error: %v", op, f.err)
	assert.True(t, domain.IsRetryable(f.err), "%s: retryable: %v", op, f.err)
}

// processed is how many times message seq was consumed (its processed
// rows in the session's ledger): exactly once when nothing was lost or
// doubled.
func processed(t *testing.T, h *harness, f forest, seq int64) int {
	t.Helper()
	rows, err := h.coord.LedgerSince(context.Background(), f.session.ID, 0, 0)
	require.NoError(t, err)
	n := 0
	for _, r := range rows {
		if r.Entry == "processed" && r.Seq == seq {
			n++
		}
	}
	return n
}

// throughTheHold moves the clock through an idle resident's hold (3 min:
// IdleHibernate scaled by one resident of four) a renewal tick at a time,
// each renewal made before the next tick, so the lease never lapses (and
// no poll re-hosts the agent) before the hold ends at the last tick.
func throughTheHold(t *testing.T, h *harness, fs *faultStore) {
	t.Helper()
	const hold = 3 * time.Minute
	for at := ttl / 3; at < hold; at += ttl / 3 {
		h.clock.Advance(ttl / 3)
		h.timers.Fire()
		require.NoError(t, recv(t, fs.renewals, "a renewal in the hold"))
	}
	h.clock.Advance(ttl / 3)
	h.timers.Fire()
}

// bootedForest is a forest whose root booted, the node not yet started.
func bootedForest(h *harness, modules map[string]json.RawMessage) forest {
	f := h.createForest(modules)
	h.bootDirect(f)
	return f
}

// ---- the watches ------------------------------------------------------------

// A watch the store cannot open fails the node's start: Run returns the
// store's error (the supervisor restarts the node), nothing is claimed,
// and a node started on the same store runs the turn.
func TestAWatchThatFailsFailsTheStart(t *testing.T) {
	for _, op := range []string{"WatchWork", "WatchEvict"} {
		t.Run(op, func(t *testing.T) {
			h, fs := newFaultHarness(t, nil)
			f := bootedForest(h, nil)
			seq := h.post(f, "hi", h.clock.Now())
			fs.arm(op, failError)
			go func() { h.done <- h.node.Run(h.ctx) }()
			failedWith(t, fs, op)
			err := recv(t, h.done, "Run returns")
			assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "the store's error surfaces from Run: %v", err)
			recv(t, h.node.Stopped(), "the node is stopped")
			assert.Empty(t, h.agent(f.root.ID).LeaseHolder, "nothing claimed")

			// the supervisor's restart
			next := New(h.cfg, h.node.d)
			next.hooks = h.node.hooks
			h.node = next
			h.start()
			h.node.Kick()
			tc := recv(t, h.beh.started, "the restarted node's turn")
			require.Len(t, tc.Batch, 1)
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
			assert.Equal(t, 1, processed(t, h, f, seq))
		})
	}
}

// A work watch that ends (its context done under it: the listener's
// connection gone) leaves the node on its poll: nothing is lost, the work
// is claimed one poll interval late.
func TestAWatchThatEndsLeavesThePoll(t *testing.T) {
	h, fs := newFaultHarness(t, nil)
	f := bootedForest(h, nil)
	fs.arm("WatchWork", failDone)
	lost := make(chan string, 4)
	h.node.hooks.watch = func(name, state string) {
		if state == "lost" {
			lost <- name
		}
	}
	h.start()
	f0 := recv(t, fs.failed, "the watch opened under a done context")
	require.Equal(t, "WatchWork", f0.op)
	// The store ends a watch opened under a done context from a goroutine
	// of its own, a moment after it has returned the channel: until then
	// the watcher is registered, and a message posted in that moment has
	// its notice buffered and heard before the channel's close. The test
	// posts once the node has seen the watch end.
	for recv(t, lost, "the node sees its work watch end") != watchWork {
	}
	seq := h.post(f, "hi", h.clock.Now())
	assert.Equal(t, 0, h.node.Residents(), "no notice reaches the node")

	h.clock.Advance(h.cfg.PollInterval)
	h.node.Kick()
	tc := recv(t, h.beh.started, "the poll's claim")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	assert.Equal(t, 1, processed(t, h, f, seq))
}

// ---- claims -------------------------------------------------------------------

// A poll whose ClaimDue fails claims nothing and takes no lease; the next
// poll claims the work.
func TestAPollThatFails(t *testing.T) {
	for _, placing := range stores {
		for _, m := range faultModes {
			t.Run(placing+"/"+m.String(), func(t *testing.T) {
				h, fs := newFaultHarnessOn(t, placing, nil)
				f := bootedForest(h, nil)
				h.coord.DropWorkNotices(-1)
				h.start()
				seq := h.post(f, "hi", h.clock.Now())
				fs.arm("ClaimDue", m)
				h.node.Kick()
				failedWith(t, fs, "ClaimDue")
				assert.Equal(t, 0, h.node.Residents())
				assert.Empty(t, h.agent(f.root.ID).LeaseHolder, "the failed poll took no lease")

				h.clock.Advance(h.cfg.PollInterval)
				h.node.Kick()
				tc := recv(t, h.beh.started, "the next poll's claim")
				require.Len(t, tc.Batch, 1)
				assert.Equal(t, seq, tc.Batch[0].Seq)
				assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
				assert.Equal(t, 1, processed(t, h, f, seq))
			})
		}
	}
}

// A claim on a notice that fails takes no lease; the poll claims the work.
func TestAClaimThatFailsOnANotice(t *testing.T) {
	for _, placing := range stores {
		for _, m := range faultModes {
			t.Run(placing+"/"+m.String(), func(t *testing.T) {
				h, fs := newFaultHarnessOn(t, placing, nil)
				f := bootedForest(h, nil)
				h.start()
				fs.arm("ClaimAgent", m)
				seq := h.post(f, "hi", h.clock.Now())
				failedWith(t, fs, "ClaimAgent")
				assert.Empty(t, h.agent(f.root.ID).LeaseHolder, "the failed claim took no lease")

				h.clock.Advance(h.cfg.PollInterval)
				h.node.Kick()
				recv(t, h.beh.started, "the poll's claim")
				assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
				assert.Equal(t, 1, processed(t, h, f, seq))
			})
		}
	}
}

// A notice whose agent read fails is dropped (logged); the poll claims.
func TestANoticeWhoseAgentReadFails(t *testing.T) {
	for _, m := range faultModes {
		t.Run(m.String(), func(t *testing.T) {
			h, fs := newFaultHarness(t, nil)
			f := bootedForest(h, nil)
			h.start()
			fs.arm("GetAgent", m)
			seq := h.post(f, "hi", h.clock.Now())
			failedWith(t, fs, "GetAgent")

			h.clock.Advance(h.cfg.PollInterval)
			h.node.Kick()
			recv(t, h.beh.started, "the poll's claim")
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
			assert.Equal(t, 1, processed(t, h, f, seq))
		})
	}
}

// A peek that fails as a notice is weighed lingers as for events and the
// claim peeks again; a second failure, at the claim, leaves it to the
// poll. Either way the message is consumed once.
func TestAPeekThatFailsAtTheClaim(t *testing.T) {
	for _, m := range faultModes {
		for _, n := range []int{1, 2} {
			t.Run(m.String()+"/"+[]string{"", "linger", "linger_and_claim"}[n], func(t *testing.T) {
				h, fs := newFaultHarness(t, nil)
				f := bootedForest(h, nil)
				h.start()
				for range n {
					fs.arm("PeekDue", m)
				}
				seq := h.post(f, "hi", h.clock.Now())
				for range n {
					failedWith(t, fs, "PeekDue")
				}
				if n == 2 {
					h.clock.Advance(h.cfg.PollInterval)
					h.node.Kick()
				}
				recv(t, h.beh.started, "the claim")
				assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
				assert.Equal(t, 1, processed(t, h, f, seq))
			})
		}
	}
}

// A resident woken by a notice whose reload of its row fails declines
// the turn, holding its lease (the poll does not claim a leased agent),
// and asks again at the next poll tick: the message waits one tick, not
// the idle hold, and runs on the same residency. Nothing is lost.
func TestAResidentWhoseReloadFails(t *testing.T) {
	for _, m := range faultModes {
		t.Run(m.String(), func(t *testing.T) {
			h, fs := newFaultHarness(t, nil)
			f := bootedForest(h, nil)
			// no notice but the one this test hands the resident: a
			// commit's own notice reaching the resident late would wake it
			// once more, and which wake met the failing read would vary
			h.coord.DropWorkNotices(-1)
			h.start()
			h.post(f, "one", h.clock.Now())
			h.node.Kick()
			recv(t, h.beh.started, "turn 1")
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn 1 end").Outcome)
			recv(t, h.idles, "idle")

			fs.arm("GetAgent", m)
			seq := h.post(f, "two", h.clock.Now())
			armed := h.timers.Pending()
			h.node.onNotice(h.ctx, domain.WorkNotice{AgentID: f.root.ID, SessionID: f.session.ID})
			failedWith(t, fs, "GetAgent")
			assert.Equal(t, nodeA, h.agent(f.root.ID).LeaseHolder, "held idle")

			// the resident arms its retry after the read fails, on its own
			// goroutine: the clock moves only once it has, or the retry's
			// deadline would be a tick past the one fired below
			require.True(t, h.timers.Await(armed+1, waitFor), "the resident arms its retry")
			h.clock.Advance(time.Second) // the poll interval
			h.timers.Fire()
			tc := recv(t, h.beh.started, "the resident asks again at the next poll tick")
			require.Len(t, tc.Batch, 1)
			assert.Equal(t, seq, tc.Batch[0].Seq)
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn 2 end").Outcome)
			assert.Equal(t, 1, processed(t, h, f, seq))
			select {
			case id := <-h.hibernates:
				t.Fatalf("%s hibernated: the wait was the hold, not a tick", id)
			default:
			}
			assert.Equal(t, nodeA, h.agent(f.root.ID).LeaseHolder, "the same residency")
		})
	}
}

// ---- the turn ------------------------------------------------------------------

// A turn whose session read fails ends as a crash (a store read failed,
// docs/model.md §2.4 "Turn exits"): the lease is released early and the
// poll resumes it; the message is consumed once.
func TestATurnWhoseSessionReadFails(t *testing.T) {
	for _, m := range faultModes {
		t.Run(m.String(), func(t *testing.T) {
			h, fs := newFaultHarness(t, nil)
			f := bootedForest(h, nil)
			h.start()
			fs.arm("GetSession", m)
			seq := h.post(f, "hi", h.clock.Now())
			failedWith(t, fs, "GetSession")
			assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "the crashed turn").Outcome)
			assert.Empty(t, h.agent(f.root.ID).LeaseHolder, "released for the retry")
			assert.Zero(t, processed(t, h, f, seq), "nothing consumed")

			h.clock.Advance(h.cfg.PollInterval)
			h.node.Kick()
			tc := recv(t, h.beh.started, "the retried turn")
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
			assert.Equal(t, 1, processed(t, h, f, seq))
			assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status)
			_ = tc
		})
	}
}

// A commit made under a done context is refused as unavailable (the
// error mode is commit_fault_test's): the turn crashes, nothing of the
// step stands, and the resumed turn commits it; the message is consumed
// once.
func TestACommitUnderADoneContext(t *testing.T) {
	h, fs := newFaultHarness(t, nil)
	f := bootedForest(h, nil)
	h.start()
	h.beh.script(f.root.ID, reply("hello"))
	fs.arm("CommitStep", failDone)
	seq := h.post(f, "hi", h.clock.Now())
	first := recv(t, h.beh.started, "Receive")
	failedWith(t, fs, "CommitStep")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "the crashed turn").Outcome)
	for _, st := range h.steps(f.root.ID, first.Agent.Epoch) {
		assert.False(t, st.Final, "the refused step left nothing")
	}
	assert.Zero(t, processed(t, h, f, seq))

	h.clock.Advance(h.cfg.PollInterval)
	h.node.Kick()
	recv(t, h.beh.started, "the resumed turn")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	assert.Equal(t, 1, processed(t, h, f, seq))
}

// A read of the agent's own ledger under a done context is refused as
// unavailable and reaches the behavior as such (the error mode is
// actorledger_test's); the next read sees the ledger unchanged and the
// turn ends final.
func TestAnOwnLedgerReadUnderADoneContext(t *testing.T) {
	h, fs := newFaultHarness(t, nil)
	f := bootedForest(h, exposed())
	h.start()
	errs := make(chan error, 2)
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			fs.arm("ActorLedger", failDone)
			_, err := tc.Ledger.Head(ctx)
			errs <- err
			_, err = tc.Ledger.Head(ctx)
			errs <- err
			return nil
		}
	})
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	failedWith(t, fs, "ActorLedger")
	err := recv(t, errs, "the refused read")
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	require.NoError(t, recv(t, errs, "the read after"))
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
}

// ---- leases ---------------------------------------------------------------------

// A renewal under a done context is refused and extends nothing (the
// error mode is lease_fault_test's): the turn runs on and the next
// renewal extends the lease.
func TestARenewalUnderADoneContext(t *testing.T) {
	h, fs := newFaultHarness(t, nil)
	f := bootedForest(h, nil)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	expires := *h.agent(f.root.ID).LeaseExpiresAt

	fs.arm("RenewLeases", failDone)
	h.clock.Advance(ttl/3 + time.Second)
	tc.Activity()
	h.ticks.Fire() // returns when the refused renewal's pass is done: its verdict and lapse check included
	failedWith(t, fs, "RenewLeases")
	require.Error(t, recv(t, fs.renewals, "the refused renewal"))
	assert.Equal(t, expires, *h.agent(f.root.ID).LeaseExpiresAt, "the refused renewal extended nothing")
	select {
	case <-call.Ctx.Done():
		t.Fatal("a refused renewal cancelled the turn")
	default:
	}

	h.clock.Advance(ttl/3 + time.Second)
	tc.Activity()
	h.ticks.Fire()
	require.NoError(t, recv(t, fs.renewals, "the next renewal"))
	assert.Equal(t, h.clock.Now().Add(ttl), *h.agent(f.root.ID).LeaseExpiresAt, "the next renewal extends the lease")
	close(call.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
}

// A release that fails when an idle resident hibernates leaves the lease
// held by this node, by no resident; the next notice re-claims it at once
// (the node's own lease), and another node could take it at its TTL. The
// message is consumed once.
func TestAReleaseThatFailsAtHibernation(t *testing.T) {
	for _, m := range faultModes {
		t.Run(m.String(), func(t *testing.T) {
			h, fs := newFaultHarness(t, nil)
			f := bootedForest(h, nil)
			h.start()
			h.post(f, "one", h.clock.Now())
			recv(t, h.beh.started, "turn 1")
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn 1 end").Outcome)
			recv(t, h.idles, "idle")

			fs.arm("ReleaseLease", m)
			throughTheHold(t, h, fs)
			failedWith(t, fs, "ReleaseLease")
			recv(t, h.hibernates, "hibernated")
			assert.Equal(t, 0, h.node.Residents())
			assert.Equal(t, nodeA, h.agent(f.root.ID).LeaseHolder, "the lease is still the node's")

			seq := h.post(f, "two", h.clock.Now())
			tc := recv(t, h.beh.started, "the notice re-claims the node's own lease")
			require.Len(t, tc.Batch, 1)
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn 2 end").Outcome)
			assert.Equal(t, 1, processed(t, h, f, seq))
		})
	}
}

// ---- the sweeper and the pump ------------------------------------------------

// A sweep that fails terminates nothing; the next sweep ends the actor
// past its lifetime.
func TestASweepThatFails(t *testing.T) {
	for _, placing := range stores {
		for _, m := range faultModes {
			t.Run(placing+"/"+m.String(), func(t *testing.T) {
				h, fs := newFaultHarnessOn(t, placing, nil)
				f := bootedForest(h, nil)
				h.start()
				h.clock.Advance(7 * time.Hour) // past MaxLifetimeAt (6 h)
				fs.arm("Sweep", m)
				h.node.Sweep()
				failedWith(t, fs, "Sweep")
				assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status, "nothing terminated")

				h.node.Sweep()
				assert.NotEqual(t, domain.AgentRunning, h.agent(f.root.ID).Status, "the next sweep terminates it")
			})
		}
	}
}

// The pump's backlog read failing after a commit leaves the outbox row
// unpumped; the sweeper's re-pump delivers it once.
func TestAPumpWhoseBacklogReadFails(t *testing.T) {
	for _, m := range faultModes {
		t.Run(m.String(), func(t *testing.T) {
			h, fs := newFaultHarness(t, func(c *Config) { c.RepumpAge = time.Minute })
			f := bootedForest(h, exposed())
			h.start()
			h.beh.script(f.root.ID, reply("hello"))
			fs.arm("StreamBacklog", m)
			h.post(f, "hi", h.clock.Now())
			failedWith(t, fs, "StreamBacklog")
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
			require.Len(t, h.unpumped(), 1, "the reply waits in the backlog")
			assert.Empty(t, h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID)))

			h.clock.Advance(2 * time.Minute)
			h.node.Sweep()
			assert.Empty(t, h.unpumped())
			entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
			require.Len(t, entries, 1, "delivered once")
			assert.Equal(t, h.streamEntryIDOf(f.root.ID), entries[0].ID.String())
		})
	}
}

// A delivery mark that fails after the append leaves the row in the
// backlog; the re-pump's append conflicts on the explicit id (counted as
// pumped) and marks it. The stream holds the entry once.
func TestAPumpWhoseMarkFails(t *testing.T) {
	for _, m := range faultModes {
		t.Run(m.String(), func(t *testing.T) {
			h, fs := newFaultHarness(t, func(c *Config) { c.RepumpAge = time.Minute })
			f := bootedForest(h, exposed())
			h.start()
			h.beh.script(f.root.ID, reply("hello"))
			fs.arm("MarkDelivered", m)
			h.post(f, "hi", h.clock.Now())
			failedWith(t, fs, "MarkDelivered")
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
			require.Len(t, h.unpumped(), 1, "unmarked")
			require.Len(t, h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID)), 1, "appended")

			h.clock.Advance(2 * time.Minute)
			h.node.Sweep()
			assert.Empty(t, h.unpumped(), "the re-pump marks it")
			assert.Len(t, h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID)), 1, "once")
		})
	}
}
