package coordtest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An agent's own ledger (docs/2026-10-04-design-kernel.md §2 "The ledger reader", §11
// item 3): every row an agent's step writes carries an index local to the
// agent, from 1, gap-free, beside the session-wide position.

// actorLedger reads agent's whole ledger through the reader, page entries
// at a time (paging is part of what is proved).
func actorLedger(t *testing.T, s domain.Ledger, sessionID, agentID string) []domain.ActorEntry {
	t.Helper()
	es, err := domain.ReadAll(context.Background(), domain.NewLedgerReaderPaged(s, sessionID, agentID, 2).From(context.Background(), 1))
	require.NoError(t, err)
	return es
}

func head(t *testing.T, s ActorsStore, sessionID, agentID string) int64 {
	t.Helper()
	h, err := domain.NewLedgerReader(s, sessionID, agentID).Head(context.Background())
	require.NoError(t, err)
	a, err := s.GetAgent(context.Background(), agentID)
	require.NoError(t, err)
	assert.Equal(t, h, a.LedgerHead, "the agent row's head is the newest index")
	return h
}

func indexes(es []domain.ActorEntry) []int64 {
	out := make([]int64, 0, len(es))
	for _, e := range es {
		out = append(out, e.Index)
	}
	return out
}

// shapes is each entry as kind:type, for comparing a whole ledger at once.
func shapes(es []domain.ActorEntry) []string {
	out := make([]string, 0, len(es))
	for _, e := range es {
		out = append(out, string(e.Kind)+":"+e.Type)
	}
	return out
}

// gapFree asserts es are indexes 1..len(es) in order, with positions
// strictly increasing (an agent's indexes follow its positions).
func gapFree(t *testing.T, es []domain.ActorEntry) {
	t.Helper()
	for i, e := range es {
		assert.Equal(t, int64(i+1), e.Index, "index %d", i)
		if i > 0 {
			assert.Less(t, es[i-1].Pos, e.Pos, "positions follow indexes at %d", e.Index)
		}
	}
}

// testActorLedgerIndexes: one commit's rows are ordered received →
// recorded → sent (sent in the order staged); indexes start at 1 and are
// gap-free; two agents of one session count independently while positions
// stay session-wide; what no step of the agent wrote has no index.
func testActorLedgerIndexes(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	assert.Zero(t, head(t, s, s1ID, f.one.ID), "a new agent's ledger is empty")
	empty, err := domain.ReadAll(ctx, domain.NewLedgerReader(s, s1ID, f.one.ID).Back(ctx, 0))
	require.NoError(t, err)
	assert.Empty(t, empty)

	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	assert.Equal(t, []string{"received:boot", "recorded:step"}, shapes(actorLedger(t, s, s1ID, one.ID)))
	assert.Equal(t, []string{"received:boot", "recorded:step"}, shapes(actorLedger(t, s, s1ID, two.ID)), "two counts from 1 on its own")

	// rows nobody's step of one wrote: a client's message not yet consumed,
	// an event appended outside a step, a session-wide event
	at := T0().Add(time.Minute)
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", at), at)
	require.NoError(t, err)
	require.NoError(t, s.AppendEvents(ctx, s1ID, []domain.LedgerEvent{
		{AgentID: one.ID, Kind: domain.LedgerEventToolsChanged, Payload: raw(`{"key":"x"}`)},
		{Kind: domain.LedgerEventSkillLoaded, Payload: raw(`{"key":"y"}`)},
	}, at))
	assert.Equal(t, int64(2), head(t, s, s1ID, one.ID), "only what one's own steps wrote is indexed")

	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: one.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	commit := domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[{"role":"assistant","text":"on it"}]`), Consumed: []int64{seq}, Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: child.ID, FromAgent: one.ID,
		Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: at, CreatedAt: at}), domain.MessageSend(domain.Message{ID: id("wake"), SessionID: s1ID, ToAgent: one.ID, Kind: domain.KindWake, Payload: raw(`{"why":"later"}`),
		DeliverAt: at.Add(time.Hour), CreatedAt: at}), domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{"text":"on it"}`)}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: raw(`{"tool":"x"}`)}), domain.StatusSend(one.ID, domain.TaskStatus{Text: "working", By: "self", At: at})}}}
	require.NoError(t, s.CommitStep(ctx, commit, at))

	es := actorLedger(t, s, s1ID, one.ID)
	gapFree(t, es)
	assert.Equal(t, []string{"received:boot", "recorded:step",
		"received:user_msg", "recorded:step",
		"sent:spawn", "sent:boot", "sent:wake", "sent:reply", "sent:guardrail_warn", "sent:status"}, shapes(es),
		"received, then recorded, then sent in the order staged")
	assert.Equal(t, int64(10), head(t, s, s1ID, one.ID))
	for _, e := range es[2:] {
		assert.Equal(t, c.Agent.Epoch, e.Epoch, "%d: the commit's epoch", e.Index)
		assert.Equal(t, 1, e.Step, "%d: the commit's step", e.Index)
	}

	recv := es[2]
	assert.Equal(t, "processed", recv.Entry)
	assert.Equal(t, seq, recv.Seq)
	assert.Equal(t, one.ID, recv.To)
	assert.Empty(t, recv.From, "a client's message")
	assert.JSONEq(t, `{"text":"hi"}`, string(recv.Body))
	assert.True(t, at.Equal(recv.At))
	assert.Nil(t, recv.Recorded)

	rec := es[3]
	assert.Equal(t, domain.EntryStep, rec.Entry)
	assert.Equal(t, one.ID, rec.From)
	assert.JSONEq(t, `[{"role":"assistant","text":"on it"}]`, string(rec.Body))
	require.NotNil(t, rec.Recorded)
	assert.Equal(t, rec.Pos, rec.Recorded.Pos)
	assert.Equal(t, []int64{seq}, rec.Recorded.Processed)
	assert.Equal(t, 1, rec.Recorded.Step)

	spawn, bootMsg, wake, reply, warn := es[4], es[5], es[6], es[7], es[8]
	assert.Equal(t, domain.EntryEvent, spawn.Entry)
	assert.Contains(t, string(spawn.Body), child.ID)
	assert.Equal(t, "message", bootMsg.Entry)
	assert.Equal(t, one.ID, bootMsg.From)
	assert.Equal(t, child.ID, bootMsg.To)
	assert.NotZero(t, bootMsg.Seq)
	assert.Equal(t, bootMsg.Pos, bootMsg.Seq, "a sent message's position is its seq")
	assert.JSONEq(t, `{"task":"x"}`, string(bootMsg.Body))
	assert.Equal(t, one.ID, wake.To, "a self-addressed wake is sent")
	assert.Equal(t, "outbox", reply.Entry)
	assert.Equal(t, one.ID, reply.From)
	assert.JSONEq(t, `{"text":"on it"}`, string(reply.Body))
	assert.JSONEq(t, `{"tool":"x"}`, string(warn.Body))

	// the session ledger agrees on positions, kinds and order
	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	byPos := map[int64]domain.LedgerEntry{}
	for i, e := range all {
		byPos[e.Pos] = e
		if i > 0 {
			assert.Less(t, all[i-1].Pos, e.Pos, "positions stay session-wide and strictly increasing")
		}
	}
	for _, e := range es {
		le, ok := byPos[e.Pos]
		require.True(t, ok, "index %d is a row of the session ledger", e.Index)
		assert.Equal(t, le.Entry, e.Entry, "index %d", e.Index)
	}

	// the child has received nothing yet; two is untouched
	assert.Zero(t, head(t, s, s1ID, child.ID))
	assert.Equal(t, int64(2), head(t, s, s1ID, two.ID))

	// a later commit continues the sequence
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, at))
	es = actorLedger(t, s, s1ID, one.ID)
	gapFree(t, es)
	assert.Equal(t, "recorded:step", shapes(es)[10])
	assert.Equal(t, 2, es[10].Step)

	// another session's reader sees nothing of one
	other, err := s.ActorLedger(ctx, s2ID, one.ID, 0, 0, false)
	require.NoError(t, err)
	assert.Empty(t, other, "an agent not of the session reads as empty")
}

// testActorLedgerFromAndBack: From(k) is exactly k..head, Back(k) exactly
// k..1, from any index, through pages of any size; the store's read takes
// a limit and a direction.
func testActorLedgerFromAndBack(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	for i := 1; i <= 6; i++ {
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: i, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{}`)})}, Done: i == 6}}, T0()))
	}
	const h = 14 // 2 for the boot, 2 per commit
	require.Equal(t, int64(h), head(t, s, s1ID, one.ID))

	span := func(a, b int64) []int64 {
		var out []int64
		if a <= b {
			for i := a; i <= b; i++ {
				out = append(out, i)
			}
		} else {
			for i := a; i >= b; i-- {
				out = append(out, i)
			}
		}
		return out
	}
	for _, page := range []int{1, 3, 200} {
		r := domain.NewLedgerReaderPaged(s, s1ID, one.ID, page)
		for _, k := range []int64{1, 2, 7, h} {
			fwd, err := domain.ReadAll(ctx, r.From(ctx, k))
			require.NoError(t, err)
			assert.Equal(t, span(k, h), indexes(fwd), "From(%d), page %d", k, page)
			back, err := domain.ReadAll(ctx, r.Back(ctx, k))
			require.NoError(t, err)
			assert.Equal(t, span(k, 1), indexes(back), "Back(%d), page %d", k, page)
		}
		past, err := domain.ReadAll(ctx, r.From(ctx, h+1))
		require.NoError(t, err)
		assert.Empty(t, past, "From past the head")
		top, err := domain.ReadAll(ctx, r.Back(ctx, 0))
		require.NoError(t, err)
		assert.Equal(t, span(h, 1), indexes(top), "Back(0) starts at the head")
		over, err := domain.ReadAll(ctx, r.Back(ctx, h+50))
		require.NoError(t, err)
		assert.Equal(t, span(h, 1), indexes(over), "Back past the head starts at the head")
		first, err := domain.ReadAll(ctx, r.From(ctx, 0))
		require.NoError(t, err)
		assert.Equal(t, span(1, h), indexes(first), "From(0) starts at 1")
	}

	got, err := s.ActorLedger(ctx, s1ID, one.ID, 5, 3, false)
	require.NoError(t, err)
	assert.Equal(t, []int64{5, 6, 7}, indexes(got))
	got, err = s.ActorLedger(ctx, s1ID, one.ID, 5, 3, true)
	require.NoError(t, err)
	assert.Equal(t, []int64{5, 4, 3}, indexes(got))
	got, err = s.ActorLedger(ctx, s1ID, one.ID, 0, 2, true)
	require.NoError(t, err)
	assert.Equal(t, []int64{h, h - 1}, indexes(got))
	got, err = s.ActorLedger(ctx, s1ID, "nope", 0, 0, false)
	require.NoError(t, err)
	assert.Empty(t, got, "an unknown agent reads as empty")
}

// testActorLedgerRefusedCommitsAllocateNothing: a commit refused by the
// epoch fence, by step order, by a done context, or part way through its
// apply (a spawn past the depth limit, which a store may only find after
// writing the step) allocates no index: the next commit that lands takes
// the next one, with no gap.
func testActorLedgerRefusedCommitsAllocateNothing(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	step := func(n int, epoch int64) domain.StepCommit {
		return domain.StepCommit{AgentID: one.ID, Epoch: epoch, Step: n, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}, Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: epoch, Kind: "reply", Payload: raw(`{}`)})}}}
	}

	err = s.CommitStep(ctx, step(1, c.Agent.Epoch-1), T0())
	assert.True(t, domain.HasCode(err, domain.CodeStaleEpoch), "%v", err)
	err = s.CommitStep(ctx, step(2, c.Agent.Epoch), T0())
	assert.True(t, domain.HasCode(err, domain.CodeStepOrder), "%v", err)
	dead, cancel := context.WithCancel(ctx)
	cancel()
	err = s.CommitStep(dead, step(1, c.Agent.Epoch), T0())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	if ff, ok := s.(interface{ FailNextCommit(error) }); ok {
		ff.FailNextCommit(domain.Unavailable("injected", nil))
		require.Error(t, s.CommitStep(ctx, step(1, c.Agent.Epoch), T0()))
	}
	assert.Equal(t, int64(2), head(t, s, s1ID, one.ID), "nothing allocated by a refused commit")

	require.NoError(t, s.CommitStep(ctx, step(1, c.Agent.Epoch), T0()))
	es := actorLedger(t, s, s1ID, one.ID)
	gapFree(t, es)
	assert.Equal(t, []string{"received:boot", "recorded:step", "received:user_msg", "recorded:step", "sent:reply"}, shapes(es))

	// a chain as deep as the forest may go; the deepest agent's spawn is
	// refused, and its commit's processed row and step allocate nothing
	parent := one
	now := T0().Add(time.Minute)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	for d := 2; d <= domain.MaxTreeDepth; d++ {
		parent = spawnChild(t, s, f, parent, now)
	}
	deep, ok, err := s.ClaimAgent(ctx, parent.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, deep.Due, 1)
	before := head(t, s, s1ID, parent.ID)
	grand := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: parent.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: now.Add(time.Hour), CreatedAt: now}
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: parent.ID, Epoch: deep.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(deep.Due), Send: []domain.Send{domain.SpawnSend(grand, domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: grand.ID,
		FromAgent: parent.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: now, CreatedAt: now})}}}, now)
	require.Error(t, err, "past the depth limit")
	assert.Equal(t, before, head(t, s, s1ID, parent.ID), "the refused commit allocated nothing")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: parent.ID, Epoch: deep.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(deep.Due), Done: true}}, now))
	es = actorLedger(t, s, s1ID, parent.ID)
	gapFree(t, es)
	assert.Equal(t, []string{"received:boot", "recorded:step"}, shapes(es))
}

// testActorLedgerConcurrentCommits: two agents committing at the same time
// each get their own unbroken sequence; neither interleaves the other's.
func testActorLedgerConcurrentCommits(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	agents := []domain.Agent{bootAgent(t, s, f.one, T0()), bootAgent(t, s, f.two, T0())}
	const steps = 12
	var wg sync.WaitGroup
	errs := make([]error, len(agents))
	for i, a := range agents {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		wg.Add(1)
		go func(i int, a domain.Agent, epoch int64) {
			defer wg.Done()
			for n := 1; n <= steps; n++ {
				err := s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: epoch, Step: n, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: raw(`{}`)})}, Done: n == steps}}, T0())
				for domain.HasCode(err, domain.CodeStoreRetry) {
					err = s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: epoch, Step: n, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: raw(`{}`)})}, Done: n == steps}}, T0())
				}
				if err != nil {
					errs[i] = err
					return
				}
			}
		}(i, a, c.Agent.Epoch)
	}
	wg.Wait()
	for i, a := range agents {
		require.NoError(t, errs[i])
		es := actorLedger(t, s, s1ID, a.ID)
		gapFree(t, es)
		require.Len(t, es, 2+2*steps)
		for n := 1; n <= steps; n++ {
			rec, sent := es[2*n], es[2*n+1]
			assert.Equal(t, domain.ActorRecorded, rec.Kind)
			assert.Equal(t, n, rec.Step, "%s: step %d's row", a.ID, n)
			assert.Equal(t, domain.ActorSent, sent.Kind)
			assert.Equal(t, n, sent.Step, "%s: step %d's event", a.ID, n)
			assert.Equal(t, a.ID, sent.From)
		}
	}
}

// testActorLedgerFork: a fork keeps each copied row's index; each fork
// agent's ledger is its origin's up to the fork point, and its own new rows
// continue the sequence. A fork inside a commit (at a consumption whose step
// is past the fork point) keeps the message unconsumed and its index out,
// so the fork's sequence stays unbroken.
func testActorLedgerFork(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	now := T0().Add(time.Hour)
	origin := actorLedger(t, s, s1ID, fx.f.one.ID)
	upTo := func(at int64) []domain.ActorEntry {
		var out []domain.ActorEntry
		for _, e := range origin {
			if e.Pos <= at {
				out = append(out, e)
			}
		}
		return out
	}
	same := func(want, got []domain.ActorEntry, ids map[string]string) {
		t.Helper()
		require.Len(t, got, len(want))
		for i := range want {
			assert.Equal(t, want[i].Index, got[i].Index)
			assert.Equal(t, want[i].Kind, got[i].Kind)
			assert.Equal(t, want[i].Type, got[i].Type)
			assert.Equal(t, want[i].Entry, got[i].Entry)
			assert.Equal(t, want[i].Epoch, got[i].Epoch)
			assert.Equal(t, want[i].Step, got[i].Step)
			assert.Equal(t, normJSON(t, domain.RekeyJSON(want[i].Body, ids)), normJSON(t, got[i].Body), "index %d's body, re-keyed", want[i].Index)
		}
	}

	// at the end of the first turn
	cmd, ids := fx.forkCmd(fx.at)
	_, err := s.ForkSession(ctx, cmd, now)
	require.NoError(t, err)
	fOne := ids[fx.f.one.ID]
	want := upTo(fx.at)
	got := actorLedger(t, s, cmd.NewID, fOne)
	gapFree(t, got)
	same(want, got, ids)
	assert.Equal(t, int64(len(want)), head(t, s, cmd.NewID, fOne))
	assert.Less(t, len(want), len(origin), "the origin went on past the fork point")
	assert.Equal(t, []string{"received:boot", "recorded:step", "received:user_msg", "recorded:step", "sent:spawn", "sent:boot",
		"sent:guardrail_warn", "recorded:step", "sent:reply"}, shapes(got))
	for _, oldID := range []string{fx.f.two.ID, fx.child.ID} {
		var o []domain.ActorEntry
		for _, e := range actorLedger(t, s, s1ID, oldID) {
			if e.Pos <= fx.at {
				o = append(o, e)
			}
		}
		same(o, actorLedger(t, s, cmd.NewID, ids[oldID]), ids)
	}
	// the fork's own new rows continue the sequence
	seq, _, err := s.InsertMessage(ctx, domain.Message{ID: id("msg"), SessionID: cmd.NewID, ToAgent: fOne, Kind: domain.KindUserMsg,
		Payload: raw(`{"text":"what if"}`), DeliverAt: now, CreatedAt: now}, now)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, fOne, nodeB, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: fOne, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}, Done: true}}, now))
	got = actorLedger(t, s, cmd.NewID, fOne)
	gapFree(t, got)
	assert.Equal(t, []string{"received:user_msg", "recorded:step"}, shapes(got[len(want):]))
	assert.Equal(t, int64(len(want)+2), head(t, s, cmd.NewID, fOne))
	assert.Len(t, actorLedger(t, s, s1ID, fx.f.one.ID), len(origin), "the origin's ledger is untouched")

	// at the consumption of the first message, before the step that
	// consumed it: inside the commit, refused; the write end before it is
	// the message's own arrival (a post is a write), where a retry forks
	var recvPos int64
	for _, e := range origin {
		if e.Kind == domain.ActorReceived && e.Seq == fx.first {
			recvPos = e.Pos
		}
	}
	require.NotZero(t, recvPos)
	cmd, _ = fx.forkCmd(recvPos)
	_, err = s.ForkSession(ctx, cmd, now)
	require.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "%v", err)
	before, _ := domain.ForkPointsOf(err)
	require.Equal(t, fx.first, before, "the write end before the consumption is the message's arrival")
	cmd, ids = fx.forkCmd(before)
	_, err = s.ForkSession(ctx, cmd, now)
	require.NoError(t, err)
	got = actorLedger(t, s, cmd.NewID, ids[fx.f.one.ID])
	gapFree(t, got)
	assert.Equal(t, []string{"received:boot", "recorded:step"}, shapes(got), "the turn that consumed it is not in the fork")
	due, err := s.PeekDue(ctx, ids[fx.f.one.ID], now)
	require.NoError(t, err)
	require.Len(t, due, 1, "the message is due again in the fork")
	assert.JSONEq(t, `{"text":"hi"}`, string(due[0].Payload))
}

// testActorLedgerCancelled: a done context is refused as unavailable
// (retryable), through the store and the reader alike.
func testActorLedgerCancelled(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	dead, cancel := context.WithCancel(ctx)
	cancel()
	_, err := s.ActorLedger(dead, s1ID, one.ID, 0, 0, false)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	r := domain.NewLedgerReader(s, s1ID, one.ID)
	_, err = r.Head(dead)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	it := r.From(ctx, 1)
	_, _, err = it.Next(dead)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	// the iterator retries the page on the next call
	es, err := domain.ReadAll(ctx, it)
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 2}, indexes(es))
}
