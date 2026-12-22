package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The session step (docs/2026-11-23-plan-store-branch-2.md, item 4): every
// committed step is stored with its number among its session's steps,
// 1-based and dense, the session meter's steps after the commit's own
// count (domain.TurnStep.SessionStep); the actor's row keeps the number of
// the step that spawned it and of its newest (domain.Agent.SpawnedSessionStep,
// LastSessionStep). A fork keeps the numbers of the steps it copies and the
// counter continues from them; an import reads them from the archive.

var sessionStepScenarios = map[string]func(*testing.T, SessionsStore){
	"SessionStepIsTheCounterAfterEachCommit": testSessionStepIsTheCounterAfterEachCommit,
	"SessionStepSurvivesAFork":               testSessionStepSurvivesAFork,
	"SessionStepSurvivesAForkOfAFork":        testSessionStepSurvivesAForkOfAFork,
	"SessionStepSurvivesAnImport":            testSessionStepSurvivesAnImport,
	"UncarriedMarkIsKeptByImportAndFork":     testUncarriedMarkIsKeptByImportAndFork,
	"SessionStepCounterIsTheNewestOrdinal":   testSessionStepCounterIsTheNewestOrdinal,
	"AStepNamingAKernelCounterIsRefused":     testAStepNamingAKernelCounterIsRefused,
	"ImportRefusesStepsThatAreNotNumbered":   testImportRefusesStepsThatAreNotNumbered,
	"ImportNumbersAnOutsideTranscript":       testImportNumbersAnOutsideTranscript,
}

// sessionSteps is the session's steps in position order, as LedgerSince
// reads them.
func sessionSteps(t *testing.T, s SessionsStore, sessionID string) []domain.TurnStep {
	t.Helper()
	rows, err := s.LedgerSince(context.Background(), sessionID, 0, 0)
	require.NoError(t, err)
	var out []domain.TurnStep
	for _, e := range rows {
		if e.Entry == domain.EntryStep && e.Step != nil {
			out = append(out, *e.Step)
		}
	}
	return out
}

// checkSessionSteps holds the rules on session sessionID as it stands: the
// numbers are 1..k in position order, k is the session meter's steps, each
// actor's LastSessionStep is the newest number among its steps (0 with
// none), what ActorLedger reads of a step carries the number, and a spawned
// actor's SpawnedSessionStep names a step of its parent.
func checkSessionSteps(t *testing.T, s SessionsStore, sessionID, what string) []domain.TurnStep {
	t.Helper()
	ctx := context.Background()
	steps := sessionSteps(t, s, sessionID)
	for i, st := range steps {
		assert.Equal(t, int64(i+1), st.SessionStep, "%s: the %dth step of the session is numbered %d", what, i+1, i+1)
	}
	assert.Equal(t, int64(len(steps)), sessionRow(t, s, sessionID).Meter.Get(domain.CounterSteps), "%s: the counter is the steps' count", what)
	if len(steps) > 0 {
		assert.Equal(t, steps[len(steps)-1].SessionStep, sessionRow(t, s, sessionID).Meter.Get(domain.CounterSteps), "%s: the counter is the newest step's number", what)
	}
	agents, err := s.ListAgents(ctx, sessionID)
	require.NoError(t, err)
	last := map[string]int64{}
	byNumber := map[int64]domain.TurnStep{}
	for _, st := range steps {
		last[st.AgentID] = max(last[st.AgentID], st.SessionStep)
		byNumber[st.SessionStep] = st
	}
	for _, a := range agents {
		assert.Equal(t, last[a.ID], a.LastSessionStep, "%s: %s's newest step", what, a.ID)
		assert.Equal(t, a.LastSessionStep, agentRow(t, s, a.ID).LastSessionStep, "%s: GetAgent reads what ListAgents does", what)
		if a.ParentID == "" {
			assert.Zero(t, a.SpawnedSessionStep, "%s: a root is spawned by no step", what)
		} else if a.SpawnedSessionStep != 0 {
			assert.Equal(t, a.ParentID, byNumber[a.SpawnedSessionStep].AgentID, "%s: %s is spawned by a step of its parent", what, a.ID)
		}
		own, err := s.ActorLedger(ctx, sessionID, a.ID, 0, 0, false)
		require.NoError(t, err)
		for _, e := range own {
			if e.Recorded != nil {
				assert.Equal(t, byNumber[e.Recorded.SessionStep].Pos, e.Recorded.Pos, "%s: %s's own ledger carries the step's number", what, a.ID)
				assert.NotZero(t, e.Recorded.SessionStep, "%s: %s's own ledger carries the step's number", what, a.ID)
			}
		}
	}
	return steps
}

func testSessionStepIsTheCounterAfterEachCommit(t *testing.T, s SessionsStore) {
	fx := buildForkFixture(t, s, s1ID)
	steps := checkSessionSteps(t, s, s1ID, "origin")
	require.GreaterOrEqual(t, len(steps), 5)
	// the step that spawned the child is the root's first commit after its boot
	var spawning int64
	for _, st := range steps {
		if st.AgentID == fx.f.one.ID && st.Epoch == fx.epoch && st.Step == 1 {
			spawning = st.SessionStep
		}
	}
	require.NotZero(t, spawning)
	assert.Equal(t, spawning, agentRow(t, s, fx.child.ID).SpawnedSessionStep, "the spawn's commit numbers the child's birth")
	assert.Zero(t, agentRow(t, s, fx.f.one.ID).SpawnedSessionStep)

	// one more commit: the next number, on the step and on the actor's row
	meterStep(t, s, fx.f.two.ID, T0().Add(3*time.Hour), nil)
	after := checkSessionSteps(t, s, s1ID, "after one more")
	assert.Len(t, after, len(steps)+1)
	assert.Equal(t, int64(len(steps)+1), agentRow(t, s, fx.f.two.ID).LastSessionStep)
}

// checkForkOf forks fx's session at at, checks the copy's numbers equal its
// origin's for the same rows, that the counter continues, and returns the
// fork's id and its actors' new ids.
func checkForkOf(t *testing.T, s SessionsStore, fx forkFixture, at int64, now time.Time) (domain.ForkCmd, map[string]string) {
	t.Helper()
	ctx := context.Background()
	cmd, ids := fx.forkCmd(at)
	_, err := s.ForkSession(ctx, cmd, now)
	require.NoError(t, err)
	origin := map[int64]domain.TurnStep{} // by position in the origin
	for _, st := range sessionSteps(t, s, fx.session) {
		origin[st.Pos] = st
	}
	got := checkSessionSteps(t, s, cmd.NewID, "fork at")
	require.NotEmpty(t, got)
	for _, st := range got {
		var o domain.TurnStep
		for _, x := range origin {
			if ids[x.AgentID] == st.AgentID && x.Epoch == st.Epoch && x.Step == st.Step {
				o = x
			}
		}
		assert.Equal(t, o.SessionStep, st.SessionStep, "a copied step keeps its number")
	}
	for old, nu := range ids {
		o, c := agentRow(t, s, old), agentRow(t, s, nu)
		assert.Equal(t, o.SpawnedSessionStep, c.SpawnedSessionStep, "%s: the copy keeps the number of the step that spawned it", old)
	}
	return cmd, ids
}

func testSessionStepSurvivesAFork(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	now := T0().Add(time.Hour)
	for _, at := range []int64{fx.at, fx.step1} { // a write's end, and mid-turn
		cmd, ids := checkForkOf(t, s, fx, at, now)
		copied := int64(len(sessionSteps(t, s, cmd.NewID)))
		one := ids[fx.f.one.ID]
		// a step committed in the fork counts on from the copied ones
		f := fx.f
		f.session.ID = cmd.NewID
		_, _, err := s.InsertMessage(ctx, userMsg(f, domain.Agent{ID: one}, "again", now), now)
		require.NoError(t, err)
		meterStep(t, s, one, now, nil)
		after := checkSessionSteps(t, s, cmd.NewID, "fork after a commit")
		require.Len(t, after, int(copied)+1)
		assert.Equal(t, copied+1, after[copied].SessionStep)
		assert.Equal(t, copied+1, agentRow(t, s, one).LastSessionStep)
	}
}

func testSessionStepSurvivesAForkOfAFork(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	now := T0().Add(time.Hour)
	cmd, ids := checkForkOf(t, s, fx, fx.at, now)
	one := ids[fx.f.one.ID]
	f := fx.f
	f.session.ID = cmd.NewID
	_, _, err := s.InsertMessage(ctx, userMsg(f, domain.Agent{ID: one}, "again", now), now)
	require.NoError(t, err)
	meterStep(t, s, one, now, nil)
	checkSessionSteps(t, s, cmd.NewID, "the fork, committed to")

	// the fork's own fork, at its head
	rows, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	head := rows[len(rows)-1].Pos
	second := forkFixture{f: fx.f, binds: nil, child: fx.child, session: cmd.NewID}
	second.f.one.ID, second.f.two.ID = ids[fx.f.one.ID], ids[fx.f.two.ID]
	second.child.ID = ids[fx.child.ID]
	second.f.session.ID = cmd.NewID
	cmd2 := domain.ForkCmd{From: cmd.NewID, At: head, NewID: beside(cmd.NewID, id("fork2")), By: "op-1",
		AgentIDs: map[string]string{second.f.one.ID: id("gone"), second.f.two.ID: id("gtwo"), second.child.ID: id("gchild")}, BindingIDs: map[string]string{}}
	binds, err := s.ListBindings(ctx, cmd.NewID)
	require.NoError(t, err)
	for _, b := range binds {
		cmd2.BindingIDs[b.ID] = id("gbind")
	}
	_, err = s.ForkSession(ctx, cmd2, now.Add(time.Minute))
	require.NoError(t, err)
	want := sessionSteps(t, s, cmd.NewID)
	got := checkSessionSteps(t, s, cmd2.NewID, "fork of a fork")
	require.Len(t, got, len(want))
	for i := range want {
		assert.Equal(t, want[i].SessionStep, got[i].SessionStep, "step %d keeps its number through two forks", i+1)
	}
	for old, nu := range cmd2.AgentIDs {
		assert.Equal(t, agentRow(t, s, old).LastSessionStep, agentRow(t, s, nu).LastSessionStep, "%s's newest step", old)
		assert.Equal(t, agentRow(t, s, old).SpawnedSessionStep, agentRow(t, s, nu).SpawnedSessionStep, "%s's birth", old)
	}
}

func testSessionStepSurvivesAnImport(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	buildForkFixture(t, s, s1ID)
	closeSession(t, s, s1ID, T0().Add(time.Hour))
	arc := archiveFrom(t, s, s1ID)
	require.NoError(t, s.ArchiveSession(ctx, s1ID, domain.SessionArchive{Ref: "art", Size: 1, Head: arc.Head, At: T0().Add(2 * time.Hour)}))
	cmd := importCmd(arc)
	_, err := s.ImportSession(ctx, cmd, T0().Add(3*time.Hour))
	require.NoError(t, err)
	got := checkSessionSteps(t, s, cmd.NewID, "import")
	var want []domain.TurnStep
	for _, e := range arc.Entries {
		if e.Entry == domain.EntryStep && e.Step != nil {
			want = append(want, *e.Step)
		}
	}
	require.Len(t, got, len(want))
	for i := range want {
		assert.Equal(t, want[i].SessionStep, got[i].SessionStep, "an import keeps the archived numbers")
	}
	for old, nu := range cmd.AgentIDs {
		var o domain.Agent
		for _, a := range arc.Actors {
			if a.ID == old {
				o = a
			}
		}
		assert.Equal(t, o.SpawnedSessionStep, agentRow(t, s, nu).SpawnedSessionStep, "%s's birth", old)
		assert.Equal(t, o.LastSessionStep, agentRow(t, s, nu).LastSessionStep, "%s's newest step", old)
	}
}

// testUncarriedMarkIsKeptByImportAndFork: an outbox row's uncarried mark
// (domain.OutboxEvent.Uncarried, the rows no stream binding can carry) is
// carried by an archive, an import and a fork, and no row reads as marked
// that the archive did not mark. Nothing in a commit writes it yet: an
// import is the store's path for a row with it set.
func testUncarriedMarkIsKeptByImportAndFork(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	buildForkFixture(t, s, s1ID)
	closeSession(t, s, s1ID, T0().Add(time.Hour))
	arc := archiveFrom(t, s, s1ID)
	marked := 0
	for i, e := range arc.Entries {
		assert.False(t, e.Uncarried, "a commit marks no row")
		if e.Entry == "outbox" && marked == 0 {
			arc.Entries[i].Uncarried = true
			marked++
		}
	}
	require.Equal(t, 1, marked, "the fixture's outbox holds a row to mark")
	require.NoError(t, s.ArchiveSession(ctx, s1ID, domain.SessionArchive{Ref: "art", Size: 1, Head: arc.Head, At: T0().Add(2 * time.Hour)}))
	cmd := importCmd(arc)
	_, err := s.ImportSession(ctx, cmd, T0().Add(3*time.Hour))
	require.NoError(t, err)
	count := func(sessionID string) (all, uncarried int) {
		rows, err := s.LedgerSince(ctx, sessionID, 0, 0)
		require.NoError(t, err)
		for _, e := range rows {
			if e.Entry != "outbox" {
				assert.False(t, e.Uncarried, "only an outbox row is marked")
				continue
			}
			all++
			if e.Uncarried {
				uncarried++
			}
		}
		return
	}
	all, un := count(cmd.NewID)
	assert.Greater(t, all, 1, "the import holds more outbox rows than the marked one")
	assert.Equal(t, 1, un, "the import keeps the archived mark, on that row alone")

	rows, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	var ends []int64
	for _, e := range rows {
		if e.ForkPoint {
			ends = append(ends, e.Pos)
		}
	}
	require.NotEmpty(t, ends)
	fk := domain.ForkCmd{From: cmd.NewID, At: ends[len(ends)-1], NewID: beside(cmd.NewID, id("fork")), By: "op-1", AgentIDs: map[string]string{}, BindingIDs: map[string]string{}}
	for _, nu := range cmd.AgentIDs {
		fk.AgentIDs[nu] = beside(fk.NewID, rawID("fa"))
	}
	binds, err := s.ListBindings(ctx, cmd.NewID)
	require.NoError(t, err)
	for _, b := range binds {
		fk.BindingIDs[b.ID] = beside(fk.NewID, rawID("fb"))
	}
	_, err = s.ForkSession(ctx, fk, T0().Add(4*time.Hour))
	require.NoError(t, err)
	fall, fun := count(fk.NewID)
	assert.Equal(t, all, fall)
	assert.Equal(t, 1, fun, "a fork keeps the mark")
}

// testSessionStepCounterIsTheNewestOrdinal: after every commit of a run of
// them (a boot, two actors' turns, a spawn, a multi-step turn, a commit
// with counters of its own), the session's counter equals the number of
// the newest step, so a store whose number and counter are computed from
// different quantities fails at the commit that parts them.
func testSessionStepCounterIsTheNewestOrdinal(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	commit := func(a domain.Agent, at time.Time, what string, out func(c domain.Claim) domain.Step) {
		t.Helper()
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, at)
		require.NoError(t, err)
		require.True(t, ok)
		o := out(c)
		o.Consumed = seqs(c.Due)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: o}, at))
		require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
		checkSessionSteps(t, s, s1ID, what)
	}
	plain := func(m domain.Meter) func(domain.Claim) domain.Step {
		return func(domain.Claim) domain.Step {
			return domain.Step{Recorded: raw(`[]`), Status: domain.AgentRunning, Done: true, Meter: m}
		}
	}
	commit(f.one, T0(), "boot one", plain(nil))
	commit(f.two, T0(), "boot two", plain(domain.Meter{domain.CounterCostMicros: 7}))
	for i := 1; i <= 3; i++ {
		at := T0().Add(time.Duration(i) * time.Minute)
		_, _, err := s.InsertMessage(ctx, userMsg(f, f.one, "again", at), at)
		require.NoError(t, err)
		commit(f.one, at, "a turn", plain(domain.Meter{domain.CounterCostMicros: int64(i), domain.CounterModelCalls: 1}))
		assert.Equal(t, int64(2+i), sessionRow(t, s, s1ID).Meter.Get(domain.CounterSteps))
	}
}

// testAStepNamingAKernelCounterIsRefused: the kernel counts its own
// counters (domain.KernelCounters: steps), so a step whose own meter names
// one is refused (req.invalid, field meter.<counter>) before anything is
// read, and writes nothing: no step, no message consumed, no counter or
// number moved.
func testAStepNamingAKernelCounterIsRefused(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	at := T0().Add(time.Minute)
	msg := userMsg(f, f.one, "hi", at)
	_, _, err := s.InsertMessage(ctx, msg, at)
	require.NoError(t, err)
	before := checkSessionSteps(t, s, s1ID, "before the refusal")
	sesBefore, oneBefore := sessionRow(t, s, s1ID), agentRow(t, s, f.one.ID)

	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotEmpty(t, c.Due)
	for _, counter := range domain.KernelCounters() {
		err = s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Meter: domain.Meter{counter: 2, domain.CounterCostMicros: 5}}}, at)
		require.Error(t, err, counter)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", counter, err)
		e := domain.As(err)
		require.NotNil(t, e)
		var fields []string
		for _, d := range e.Details {
			fields = append(fields, d.Field)
		}
		assert.Contains(t, fields, "meter."+counter, "the detail names the field")
		assert.Equal(t, sesBefore.Meter, sessionRow(t, s, s1ID).Meter, "%s: the session's counters did not move", counter)
		assert.Equal(t, oneBefore.Meter, agentRow(t, s, f.one.ID).Meter, "%s: the actor's counters did not move", counter)
		assert.Equal(t, oneBefore.LastSessionStep, agentRow(t, s, f.one.ID).LastSessionStep)
		after := checkSessionSteps(t, s, s1ID, "after the refusal")
		assert.Equal(t, before, after, "%s: no step was written", counter)
		got, found, err := s.MessageByID(ctx, s1ID, msg.ID)
		require.NoError(t, err)
		require.True(t, found)
		assert.Nil(t, got.ProcessedAt, "%s: the message was not consumed", counter)
	}
	// the same commit without it lands, as the next number
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Meter: domain.Meter{domain.CounterCostMicros: 5}}}, at))
	after := checkSessionSteps(t, s, s1ID, "after the commit that lands")
	assert.Len(t, after, len(before)+1)
}

// testImportRefusesStepsThatAreNotNumbered: an import of an archive whose
// steps do not carry the numbers the format promises (domain.CheckArchiveSteps)
// is req.invalid.archive, its reason naming the step, and writes nothing;
// the archive itself imports.
func testImportRefusesStepsThatAreNotNumbered(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	buildForkFixture(t, s, s1ID)
	closeSession(t, s, s1ID, T0().Add(time.Hour))
	arc := archiveFrom(t, s, s1ID)

	// a copy of the archive whose step entries and actors are its own to change
	cloned := func() domain.Archive { return cloneArchive(arc) }
	var stepIdx []int
	for i, e := range arc.Entries {
		if e.Entry == domain.EntryStep && e.Step != nil {
			stepIdx = append(stepIdx, i)
		}
	}
	require.GreaterOrEqual(t, len(stepIdx), 4)
	cases := map[string]func(c *domain.Archive){
		"one step with no number among numbered ones": func(c *domain.Archive) { c.Entries[stepIdx[1]].Step.SessionStep = 0 },
		"a gap in the numbers":                        func(c *domain.Archive) { c.Entries[stepIdx[2]].Step.SessionStep += 1 },
		"a number twice": func(c *domain.Archive) {
			c.Entries[stepIdx[2]].Step.SessionStep = c.Entries[stepIdx[1]].Step.SessionStep
		},
		"numbers out of position order": func(c *domain.Archive) {
			a, b := c.Entries[stepIdx[0]].Step, c.Entries[stepIdx[1]].Step
			a.SessionStep, b.SessionStep = b.SessionStep, a.SessionStep
		},
		"a numbered row with no steps in its meter": func(c *domain.Archive) {
			m := c.Entries[stepIdx[1]].Step.Meter.Clone()
			delete(m, domain.CounterSteps)
			c.Entries[stepIdx[1]].Step.Meter = m
		},
		"a numbered row whose steps is 2": func(c *domain.Archive) {
			c.Entries[stepIdx[1]].Step.Meter = c.Entries[stepIdx[1]].Step.Meter.Clone()
			c.Entries[stepIdx[1]].Step.Meter[domain.CounterSteps] = 2
		},
		"an unnumbered file with a row whose steps is 2": func(c *domain.Archive) {
			for _, i := range stepIdx {
				c.Entries[i].Step.SessionStep = 0
			}
			c.Entries[stepIdx[1]].Step.Meter = c.Entries[stepIdx[1]].Step.Meter.Clone()
			c.Entries[stepIdx[1]].Step.Meter[domain.CounterSteps] = 2
		},
		"an actor's newest step wrong": func(c *domain.Archive) {
			for i := range c.Actors {
				if c.Actors[i].LastSessionStep > 0 {
					c.Actors[i].LastSessionStep--
					return
				}
			}
		},
		"a child spawned by no step of its parent": func(c *domain.Archive) {
			for i := range c.Actors {
				if c.Actors[i].ParentID != "" {
					c.Actors[i].SpawnedSessionStep = int64(len(stepIdx)) + 5
					return
				}
			}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := cloned()
			mutate(&c)
			cmd := importCmd(c)
			_, err := s.ImportSession(ctx, cmd, T0().Add(3*time.Hour))
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, "req.invalid.archive"), "%v", err)
			e := domain.As(err)
			require.NotNil(t, e)
			assert.NotEmpty(t, e.Details)
			_, err = s.GetSession(ctx, cmd.NewID)
			assert.True(t, domain.HasCode(err, "not_found.session"), "nothing written: %v", err)
		})
	}
	_, err := s.ImportSession(ctx, importCmd(cloned()), T0().Add(3*time.Hour))
	require.NoError(t, err, "the archive as it is")
}

// cloneArchive is a copy of a whose entries (and their steps) and actors a
// test may change without touching a.
func cloneArchive(a domain.Archive) domain.Archive {
	c := a
	c.Entries = append([]domain.LedgerEntry(nil), a.Entries...)
	for i, e := range c.Entries {
		if e.Step != nil {
			st := *e.Step
			c.Entries[i].Step = &st
		}
	}
	c.Actors = append([]domain.Agent(nil), a.Actors...)
	return c
}

// testImportNumbersAnOutsideTranscript: a transcript from outside, written
// in the archive's shape, carries no step numbers (no TurnStep.SessionStep,
// no actor SpawnedSessionStep or LastSessionStep, no index, no header meter,
// no steps in its step rows' meters). The import derives them: the numbers
// are 1..k, the counter is k, each actor's two fields are what the real
// archive's were, and the next commit of the imported session is k+1.
func testImportNumbersAnOutsideTranscript(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	buildForkFixture(t, s, s1ID)
	arc := archiveFrom(t, s, s1ID)

	// the import of the file as the store wrote it, for comparison
	whole := importCmd(arc)
	_, err := s.ImportSession(ctx, whole, T0().Add(2*time.Hour))
	require.NoError(t, err)
	want := checkSessionSteps(t, s, whole.NewID, "the import of the real archive")

	out := cloneArchive(arc)
	for i, e := range out.Entries {
		if e.Step != nil {
			out.Entries[i].Step.SessionStep = 0
			out.Entries[i].Step.Meter = out.Entries[i].Step.Meter.Clone()
			delete(out.Entries[i].Step.Meter, domain.CounterSteps)
		}
	}
	out.Session.Meter = nil
	out.Index = nil
	for i := range out.Actors {
		out.Actors[i].SpawnedSessionStep, out.Actors[i].LastSessionStep = 0, 0
	}
	cmd := importCmd(out)
	ses, err := s.ImportSession(ctx, cmd, T0().Add(3*time.Hour))
	require.NoError(t, err)
	got := checkSessionSteps(t, s, cmd.NewID, "the import of the transcript")
	require.Len(t, got, len(want))
	for i := range want {
		assert.Equal(t, want[i].SessionStep, got[i].SessionStep, "step %d is numbered as the real archive's", i+1)
	}
	assert.Equal(t, int64(len(want)), ses.Meter.Get(domain.CounterSteps), "the counter is the steps' count")
	for old, nu := range cmd.AgentIDs {
		w, g := agentRow(t, s, whole.AgentIDs[old]), agentRow(t, s, nu)
		assert.Equal(t, w.SpawnedSessionStep, g.SpawnedSessionStep, "%s's birth", old)
		assert.Equal(t, w.LastSessionStep, g.LastSessionStep, "%s's newest step", old)
	}

	// one more commit in the imported session: the next number
	var one string
	for old, nu := range cmd.AgentIDs {
		for _, a := range arc.Actors {
			if a.ID == old && a.ParentID == "" && one == "" {
				one = nu
			}
		}
	}
	require.NotEmpty(t, one)
	f := forest{session: domain.Session{ID: cmd.NewID}}
	at := T0().Add(4 * time.Hour)
	_, _, err = s.InsertMessage(ctx, userMsg(f, domain.Agent{ID: one}, "more", at), at)
	require.NoError(t, err)
	meterStep(t, s, one, at, nil)
	after := checkSessionSteps(t, s, cmd.NewID, "after one more")
	require.Len(t, after, len(want)+1)
	assert.Equal(t, int64(len(want)+1), after[len(want)].SessionStep)
	assert.Equal(t, int64(len(want)+1), sessionRow(t, s, cmd.NewID).Meter.Get(domain.CounterSteps))
}

// KernelCounterInAStepIsRefused runs the refusal of a step naming a kernel
// counter on a store the Sessions group does not run on (the stress
// model), so the reference refuses what every store does.
func KernelCounterInAStepIsRefused(t *testing.T, s SessionsStore) {
	testAStepNamingAKernelCounterIsRefused(t, s)
}

// SessionStepCounterIsTheNewestOrdinal runs the counter-and-number case on
// the stress model.
func SessionStepCounterIsTheNewestOrdinal(t *testing.T, s SessionsStore) {
	testSessionStepCounterIsTheNewestOrdinal(t, s)
}
