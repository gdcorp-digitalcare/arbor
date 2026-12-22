package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/memory"
)

// A claim's read of its actor's activity (domain.ReadActivity) is the state
// the runtime kept commit by commit: for an actor whose activity is over
// (its newest note says so), and for one whose activity has been open since
// its first step (it spawned a child that reports and never does). Turns of
// one commit each, every count from 1 to 60 (the first commit writes 3 to 5
// rows, a later one 3; a page is 64).
func TestAClaimReadsTheActivityItsCommitsKept(t *testing.T) {
	for _, open := range []bool{false, true} {
		for turns := 1; turns <= 60; turns++ { // a page's boundary falls in every place of the first commit
			t.Run(fmt.Sprintf("open=%v/turns=%d", open, turns), func(t *testing.T) {
				s := memory.NewCoordinationStore()
				root, kept := seedKeptActivity(t, s, open, turns)
				got, err := domain.ReadActivity(context.Background(), s, "s1", root)
				require.NoError(t, err)
				want, _ := kept.MarshalJSON()
				read, _ := got.MarshalJSON()
				// the rebuild does not know positions: compare what the rule reads
				assert.Equal(t, kept.ID, got.ID)
				assert.Equal(t, kept.N, got.N, "kept %s, read %s", want, read)
				assert.Equal(t, kept.Open(), got.Open(), "kept %s, read %s", want, read)
				assert.Equal(t, kept.OwedBy(), got.OwedBy())
				assert.Equal(t, kept.Held(), got.Held())
			})
		}
	}
}

// seedKeptActivity writes turns turns of one root, each commit's activity
// note from the state kept between commits as a resident keeps it, and
// answers the root and that state. With open, the first step spawns a
// reporting child that never reports.
func seedKeptActivity(t *testing.T, s *memory.CoordinationStore, open bool, turns int) (string, *domain.ActivityState) {
	return seedKeptActivityEach(t, s, open, turns, nil)
}

// seedKeptActivityEach is seedKeptActivity calling after (when not nil) with
// the root and the state kept after each commit.
func seedKeptActivityEach(t *testing.T, s *memory.CoordinationStore, open bool, turns int, after func(root string, kept *domain.ActivityState)) (string, *domain.ActivityState) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	const root = "r1"
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: "s1", EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "care", Release: "1.0.0"}},
		[]domain.Agent{{ID: root, SessionID: "s1", DefinitionURN: "care:root:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}},
		[]domain.Message{{ID: "b", SessionID: "s1", ToAgent: root, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
	st := &domain.ActivityState{}
	for turn := range turns {
		if turn > 0 {
			_, _, err := s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("m%d", turn), SessionID: "s1", ToAgent: root, Kind: domain.KindUserMsg, Payload: raw(`{"text":"again"}`), DeliverAt: at, CreatedAt: at}, at)
			require.NoError(t, err)
		}
		c, ok, err := s.ClaimAgent(ctx, root, nodeA, time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		out := domain.Step{Recorded: raw(`[]`), State: raw(`{}`), Done: true, Status: domain.AgentRunning,
			Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"hi"}`)}}}
		if open && turn == 0 {
			child := domain.Agent{ID: "c1", SessionID: "s1", ParentID: root, DefinitionURN: "care:worker:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
			out.Send = append(out.Send, domain.SpawnSend(child, domain.Message{ID: "cb", SessionID: "s1", ToAgent: child.ID, FromAgent: root, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: at, CreatedAt: at}))
		}
		for _, m := range c.Due {
			out.Consumed = append(out.Consumed, m.Seq)
		}
		commit := domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: out}
		st.ApplyCommit(root, commit, domain.ActivityCommit{})
		commit.Out.Notes = append(commit.Out.Notes, domain.ActivityNoteOf(st))
		require.NoError(t, s.CommitStep(ctx, commit, at))
		require.NoError(t, s.ReleaseLease(ctx, root, c.Agent.Epoch))
		if after != nil {
			after(root, st)
		}
	}
	return root, st
}

// A read cut (its context done: the lease lost, the turn cut) answers
// unavailable and leaves nothing half-built: the resident keeps no activity,
// the next turn reads it again, and no page answered, so none stamped the
// turn's progress.
func TestAReadCutKeepsNoActivityAndStampsNothing(t *testing.T) {
	mem := memory.NewCoordinationStore()
	root, _ := seedKeptActivity(t, mem, true, 60)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	clock := memory.NewClock(time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC))
	a, err := mem.GetAgent(context.Background(), root)
	require.NoError(t, err)
	tr := &turnRun{n: &Node{d: Deps{Coord: mem}}, res: &resident{}, agent: a, act: newActivity(clock)}
	gen, _ := tr.act.sample()

	_, err = tr.activityOf(ctx)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "a done context is unavailable: %v", err)
	assert.Nil(t, tr.res.activity, "nothing half-built is kept")
	after, _ := tr.act.sample()
	assert.Equal(t, gen, after, "no page answered, none stamped")
}

// A claim's read of an activity open for sixty turns is one page of the
// actor's ledger, stamped once, and is the state the resident kept.
func TestAClaimsReadOfALongOpenActivityIsOnePageAndStampsOnce(t *testing.T) {
	mem := memory.NewCoordinationStore()
	root, kept := seedKeptActivity(t, mem, true, 60)
	counter := &pagesRead{Store: mem}
	clock := memory.NewClock(time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC))
	a, err := mem.GetAgent(context.Background(), root)
	require.NoError(t, err)
	tr := &turnRun{n: &Node{d: Deps{Coord: counter}}, res: &resident{}, agent: a, act: newActivity(clock)}
	gen, _ := tr.act.sample()
	st, err := tr.activityOf(context.Background())
	require.NoError(t, err)
	assert.Equal(t, kept.OwedBy(), st.OwedBy())
	assert.EqualValues(t, 1, counter.pages.Load(), "one page, however long the activity has been open")
	after, _ := tr.act.sample()
	assert.Equal(t, gen+1, after, "stamped once")
	assert.Same(t, st, tr.res.activity, "kept on the resident")
}

// hungLedger is a store whose actor-ledger read, once armed, never returns
// until its context ends: a page that never comes back.
type hungLedger struct {
	Store
	armed   atomic.Bool
	waiting chan struct{}
}

func (s *hungLedger) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	if !s.armed.Load() {
		return s.Store.ActorLedger(ctx, sessionID, agentID, from, limit, backward)
	}
	select {
	case s.waiting <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, domain.Unavailable("the actor's ledger read was cut", ctx.Err())
}

// A turn's activity read whose page never returns stamps nothing, so the
// stall watchdog ends the turn at StallTimeout, before its behavior runs:
// the complement of each answered page stamping the turn's progress. (The
// store answers again once the read is hung, so the watchdog's crash marker
// records; a store hung for good would fail the marker too, a crash.)
func TestAnActivityReadThatNeverReturnsIsCutByTheStallWatchdog(t *testing.T) {
	var hung *hungLedger
	h := newHarnessDeps(t, stallCfg, func(d *Deps) {
		hung = &hungLedger{Store: d.Coord, waiting: make(chan struct{}, 1)}
		d.Coord = hung
	})
	f := h.createForest(nil)
	h.bootDirect(f)
	hung.armed.Store(true)
	h.start()
	h.post(f, "hi", h.clock.Now())
	recv(t, hung.waiting, "the turn's activity read hangs on its first page")
	// the store answers again for what comes after (the watchdog's crash
	// marker reads the activity); the hung read stays hung until its
	// context ends
	hung.armed.Store(false)

	h.clock.Advance(stall)
	h.timers.Fire()
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndWatchdog), end.Outcome, "the stall watchdog cut the turn")
	select {
	case <-h.beh.started:
		t.Fatal("the behavior ran though the turn's activity was never read")
	default:
	}
}

// A commit that applied with its reply lost leaves the resident's activity
// stale. The next turn's read of it then fails once (the store down a
// moment) and the store answers again: the read's failure fails that turn at
// its start, never a note computed from the state before the applied step
// (which would number the next activity as the applied step's); the turn
// after it reads the activity again, and every note is the activity the
// ledger holds: the boot's, the applied step's, then the next turn's, each a
// new activity of its own.
func TestAStaleActivityWhoseReadFailsNeverStampsANote(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()

	h.beh.script(f.root.ID, reply("hello"))
	h.coord.FailCommitAfterApply(nil)
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.turnEnds, "the turn whose commit's reply was lost")

	h.coord.FailNext("ActorLedger", nil) // the next turn's read of the stale activity
	h.clock.Advance(ttl)                 // whatever lease the turn left
	h.post(f, "again", h.clock.Now())
	h.node.Kick()
	// until a turn that ran the message ends final, however many turns end
	// before it (the turn the failed read ends, and any the node's claims
	// make), under the hang guard
	var last domain.Activation
	guard := time.After(10 * time.Second)
	for done := false; !done; {
		select {
		case last = <-h.beh.started:
		case e := <-h.turnEnds:
			if e.Outcome != exitFinal {
				h.clock.Advance(ttl)
				h.node.Kick()
				continue
			}
			// a turn that ran sent its Receive before its end: both may be
			// waiting when this select runs, and it picks either, so the
			// end's own Receive is taken here, never missed
			select {
			case last = <-h.beh.started:
			default:
			}
			done = true
		case <-guard:
			t.Fatal("no turn ran the message")
		}
	}
	require.NotZero(t, last.Agent.Epoch, "a turn ran the message")

	var notes []domain.ActivityNote
	for epoch := tc.Agent.Epoch - 1; epoch <= last.Agent.Epoch; epoch++ {
		for _, st := range h.steps(f.root.ID, epoch) {
			n, err := domain.ActivityNoteIn(st.Notes)
			require.NoError(t, err, "epoch %d step %d", epoch, st.Step)
			notes = append(notes, n)
		}
	}
	seen := map[int]int64{}
	for _, n := range notes {
		if e, ok := seen[n.N]; ok && e != n.Epoch {
			t.Errorf("activity %d begins at epoch %d and at %d: a note from a stale state (%+v)", n.N, e, n.Epoch, notes)
		}
		seen[n.N] = n.Epoch
	}
	assert.Equal(t, last.Agent.Epoch, notes[len(notes)-1].Epoch, "the last turn's activity begins at its own epoch: %+v", notes)
	assert.Equal(t, 3, notes[len(notes)-1].N, "the boot's, the applied step's, then this one: %+v", notes)
}

// The state a claim restores from its actor's newest note (one page) is the
// state the replay of the actor's commits since its activity began gives
// (coordtest.ReadActivityReplay, the claim's read before the note carried
// the open state), and the state the resident kept: after every commit of
// the kept fixtures, open and idle, one to sixty turns.
func TestTheNoteRestoresTheStateTheReplayGives(t *testing.T) {
	for _, open := range []bool{false, true} {
		t.Run(fmt.Sprintf("open=%v", open), func(t *testing.T) {
			s := memory.NewCoordinationStore()
			commits := 0
			seedKeptActivityEach(t, s, open, 60, func(root string, kept *domain.ActivityState) {
				commits++
				requireNoteEqualsReplay(t, s, "s1", root, kept, fmt.Sprintf("after commit %d", commits))
			})
			require.Equal(t, 60, commits)
		})
	}
}

// requireNoteEqualsReplay checks the state of agent's newest note, the replay
// and kept (when not nil) are one.
func requireNoteEqualsReplay(t *testing.T, s *memory.CoordinationStore, sid, agent string, kept *domain.ActivityState, when string) {
	t.Helper()
	ctx := context.Background()
	note, err := lastNote(ctx, s, agent)
	require.NoError(t, err)
	got := domain.ActivityStateOfNote(agent, note)
	read, err := domain.ReadActivity(ctx, s, sid, agent)
	require.NoError(t, err)
	if d := coordtest.ActivityDifference(read, got); d != "" {
		t.Fatalf("%s: the claim's read differs from the newest note's state: %s", when, d)
	}
	want, err := coordtest.ReadActivityReplay(ctx, s, sid, agent, nil)
	require.NoError(t, err)
	if d := coordtest.ActivityDifference(got, want); d != "" {
		t.Fatalf("%s: the state restored from the note differs from the replay: %s", when, d)
	}
	if kept != nil {
		if d := coordtest.ActivityDifference(got, kept); d != "" {
			t.Fatalf("%s: the state restored from the note differs from the resident's: %s", when, d)
		}
	}
}

// A call recorded at a model checkpoint, the turn crashed before its final
// step, and the resumed turn (a new epoch) holds the call: the note after
// each commit restores the replay's state, the checkpoint's note carrying
// the call as pending and the resumed turn's carrying it held.
func TestTheNoteRestoresTheStateAcrossACrashAndResume(t *testing.T) {
	t.Run("a call id the model gave", func(t *testing.T) { noteAcrossACrashAndResume(t, "call-1") })
	// the id the loop mints (loop/generate.go) holds its actor's id as a token
	t.Run("a call id the loop minted", func(t *testing.T) { noteAcrossACrashAndResume(t, "r1:2:0:0") })
}

func noteAcrossACrashAndResume(t *testing.T, call string) {
	ctx := context.Background()
	s := memory.NewCoordinationStore()
	at := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	const root = "r1"
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: "s1", EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "care", Release: "1.0.0"}},
		[]domain.Agent{{ID: root, SessionID: "s1", DefinitionURN: "care:root:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}},
		[]domain.Message{{ID: "b", SessionID: "s1", ToAgent: root, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
	st := &domain.ActivityState{}
	commit := func(now time.Time, c domain.Claim, step int, out domain.Step) {
		out.State = raw(`{}`)
		out.Status = domain.AgentRunning
		sc := domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: step, Node: nodeA, Out: out}
		st.ApplyCommit(root, sc, domain.ActivityCommit{})
		sc.Out.Notes = append(sc.Out.Notes, domain.ActivityNoteOf(st))
		require.NoError(t, s.CommitStep(ctx, sc, now))
	}
	claim := func(now time.Time) domain.Claim {
		c, ok, err := s.ClaimAgent(ctx, root, nodeA, time.Hour, now)
		require.NoError(t, err)
		require.True(t, ok)
		return c
	}
	consumed := func(c domain.Claim) []int64 {
		var seqs []int64
		for _, m := range c.Due {
			seqs = append(seqs, m.Seq)
		}
		return seqs
	}

	// epoch one: the boot's turn, a checkpoint that records a call, then the crash
	c1 := claim(at)
	commit(at, c1, 1, domain.Step{Recorded: raw(`[]`), Consumed: consumed(c1), Done: true})
	require.NoError(t, s.ReleaseLease(ctx, root, c1.Agent.Epoch))
	_, _, err := s.InsertMessage(ctx, domain.Message{ID: "m1", SessionID: "s1", ToAgent: root, Kind: domain.KindUserMsg, Payload: raw(`{"text":"refund"}`), DeliverAt: at, CreatedAt: at}, at)
	require.NoError(t, err)
	c2 := claim(at)
	commit(at, c2, 1, domain.Step{Recorded: raw(`[{"type":"function_call","callId":"` + call + `","name":"refund","arguments":"{}"}]`), Consumed: consumed(c2)})
	requireNoteEqualsReplay(t, s, "s1", root, st, "after the checkpoint")
	n, err := lastNote(ctx, s, root)
	require.NoError(t, err)
	assert.Equal(t, []string{call}, n.Pending, "the checkpoint's note carries the recorded call")

	// epoch two resumes it: the crash it is owed, and the call held
	later := at.Add(2 * time.Hour)
	c3 := claim(later)
	require.Equal(t, c2.Agent.Epoch+1, c3.Agent.Epoch)
	crash, _ := json.Marshal(domain.TurnCrashedPayload{Epoch: c2.Agent.Epoch, Step: 1, Reason: domain.TurnEndLeaseLost, Recorded: domain.CrashRecordedResume})
	commit(later, c3, 1, domain.Step{Recorded: raw(`[]`), Done: true,
		Notes: []domain.Note{{Type: domain.LoopNoteType(domain.LedgerEventCallRequested), Body: raw(`{"call_id":"` + call + `","tool":"refund"}`)}},
		Send:  []domain.Send{{To: domain.ToNoOne, Type: domain.LedgerEventTurnCrashed, Body: crash}}})
	requireNoteEqualsReplay(t, s, "s1", root, st, "after the resumed turn")
	n, err = lastNote(ctx, s, root)
	require.NoError(t, err)
	assert.Equal(t, []string{call}, n.Held, "the resumed turn holds the call the crashed one recorded")
	assert.True(t, n.Open)

	// the call answered: held no more, pending no more
	require.NoError(t, s.ReleaseLease(ctx, root, c3.Agent.Epoch))
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: "m2", SessionID: "s1", ToAgent: root, Kind: domain.KindUserMsg, Payload: raw(`{"text":"ok"}`), DeliverAt: later, CreatedAt: later}, later)
	require.NoError(t, err)
	c4 := claim(later)
	commit(later, c4, 1, domain.Step{Recorded: raw(`[{"type":"function_call_result","callId":"` + call + `","name":"refund","status":"completed","output":"{}"}]`), Consumed: consumed(c4), Done: true,
		Notes: []domain.Note{{Type: domain.LoopNoteType(domain.LedgerEventCallAnswered), Body: raw(`{"call_id":"` + call + `"}`)}}})
	requireNoteEqualsReplay(t, s, "s1", root, st, "after the answer")
	n, err = lastNote(ctx, s, root)
	require.NoError(t, err)
	assert.False(t, n.Open)
	assert.Empty(t, n.Pending)
}

// lastNote is the activity note of agent's newest step.
func lastNote(ctx context.Context, s *memory.CoordinationStore, agent string) (domain.ActivityNote, error) {
	es, err := s.ActorLedger(ctx, "s1", agent, 0, 64, true)
	if err != nil {
		return domain.ActivityNote{}, err
	}
	for _, e := range es {
		if e.Kind == domain.ActorRecorded && e.Recorded != nil {
			return domain.ActivityNoteIn(e.Recorded.Notes)
		}
	}
	return domain.ActivityNote{}, fmt.Errorf("no step")
}

// pagesRead counts the actor-ledger pages read through it (every reader's:
// the claim's activity read, the resume's own reads).
type pagesRead struct {
	Store
	pages atomic.Int64
}

func (s *pagesRead) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	s.pages.Add(1)
	return s.Store.ActorLedger(ctx, sessionID, agentID, from, limit, backward)
}

// A turn crashes between its model checkpoint (the step that journals a
// call) and its final step (where the call is held), after a long open
// stretch of steps: the claim of the resumed turn reads one page of its
// actor's ledger, the newest note's, never the stretch, and the activity
// stays open on the held call the crashed turn recorded.
func TestAClaimOfAResumedTurnReadsOnePageAndKeepsTheHeldCall(t *testing.T) {
	h := newHarness(t, nil)
	var activityPages atomic.Int64 // the pages the claim's activity read took (stampingReader)
	h.node.hooks.activityPage = func(string) { activityPages.Add(1) }
	f := h.createForest(exposed())
	h.bootDirect(f)
	ctx := context.Background()

	// the crashed epoch: seventy steps of one turn (an open stretch longer than a page of the
	// actor's ledger), then the checkpoint that records the call, and no more
	seq := h.post(f, "refund", h.clock.Now())
	c1, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	const stretch = 70
	for step := 1; step <= stretch; step++ {
		out := domain.Step{Recorded: raw(`[]`)}
		if step == 1 {
			out.Consumed = []int64{seq}
		}
		require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c1.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c1.Agent.Epoch, Step: step, Node: nodeB, Out: out}, h.clock.Now()))
	}
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, nil, domain.StepCommit{AgentID: f.root.ID, Epoch: c1.Agent.Epoch, Step: stretch + 1, Node: nodeB,
		Out: domain.Step{Recorded: raw(`[{"type":"function_call","callId":"call-1","name":"refund","arguments":"{}"}]`)}}, h.clock.Now()))
	h.clock.Advance(ttl + 1)

	// the resumed turn holds the call in its final step
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Done: true,
		Notes: []domain.Note{{Type: domain.LoopNoteType(domain.LedgerEventCallRequested), Body: raw(`{"call_id":"call-1","tool":"refund"}`)}}})
	h.start()
	activityPages.Store(0)
	h.post(f, "again", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	require.Equal(t, c1.Agent.Epoch+1, tc.Agent.Epoch)
	require.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	assert.EqualValues(t, 1, activityPages.Load(), "the claim read the newest note's page and nothing before it")
	var held domain.ActivityNote
	for _, st := range h.steps(f.root.ID, tc.Agent.Epoch) {
		n, err := domain.ActivityNoteIn(st.Notes)
		require.NoError(t, err)
		held = n
	}
	assert.Equal(t, []string{"call-1"}, held.Held, "the held call the crashed turn recorded")
	assert.True(t, held.Open, "the activity stays open on it")
	assert.Equal(t, 2, held.N, "the activity the crashed turn began, not a new one")
}
