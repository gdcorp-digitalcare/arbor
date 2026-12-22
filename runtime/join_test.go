package runtime

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func joinState(deadline time.Time, children ...string) json.RawMessage {
	return domain.WithJoin(raw(`{"n":0}`), &domain.JoinState{ID: "j1", Children: children, Deadline: deadline})
}

func report(from string) domain.Message {
	return domain.Message{Seq: 1, Kind: domain.KindChildReport, FromAgent: from, Payload: raw(`{"text":"done","from":"` + from + `"}`)}
}

// Waiting is the behavior's (docs/2026-10-04-design-agent.md decision 1): the wake
// policy never reads the agent's state, so a pending join holds nothing
// back. A report claims the agent like any message; the loop passes a batch
// that does not meet the join (loop/join_pass_test.go).
func TestDefaultPolicyReadsNoJoin(t *testing.T) {
	p := DefaultPolicy{}
	a := domain.Agent{State: joinState(t0.Add(time.Minute), "k1", "k2", "k3")}
	assert.False(t, p.ShouldClaim(a, domain.DefaultWake(), nil, nil, time.Time{}), "nothing due")
	assert.True(t, p.ShouldClaim(a, domain.DefaultWake(), []domain.Message{report("k1")}, nil, time.Time{}), "one report of three claims: the behavior passes")
	assert.True(t, p.ShouldClaim(a, domain.DefaultWake(), []domain.Message{report("k1"), report("k2"), report("k3")}, nil, time.Time{}))
	assert.Equal(t, p.Linger(domain.Agent{}, domain.DefaultWake(), []domain.Message{report("k1")}), p.Linger(a, domain.DefaultWake(), []domain.Message{report("k1")}),
		"the join changes nothing the policy decides")
}

// The poll claims a joined agent for each report as it arrives: no claim
// is held back for the rest of the join (the loop passes the early ones).
func TestPollClaimsAJoinedAgentForEachReport(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{state: joinState(t0.Add(2*time.Minute), "k1", "k2", "k3")})
	h.bootDirect(f)
	h.start()

	h.report(f, "k1")
	h.node.Kick()
	tc := recv(t, h.beh.started, "Receive on the first report")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, "k1", tc.Batch[0].FromAgent)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
}

// A future-dated self-wake already in the inbox (a join's deadline wake
// after the join was met, a scheduled wake, a checkup) ends the idle window
// when it comes due: the poll does not claim leased agents, so a resident
// that held on for the whole window would sit on the wake until then.
func TestFutureWakeInInboxCutsIdleWindow(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.LeaseTTL = time.Hour
		c.IdleHibernate = time.Hour
	})
	f := h.createForest(nil)
	h.bootDirect(f)
	_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{
		ID: id("wake"), SessionID: f.session.ID, ToAgent: f.root.ID, FromAgent: f.root.ID, Kind: domain.KindWake,
		Payload: raw(`{"kind":"wake","note":"later"}`), DeliverAt: t0.Add(2 * time.Minute), CreatedAt: t0,
	}, t0)
	require.NoError(t, err)
	// Posted before start so its notice never reaches the node: delivered
	// late (after the advance below) it would wake the idle resident, which
	// would then find the wake due and run it in place instead of
	// hibernating, a legitimate path this test is not about.
	h.post(f, "hello", h.clock.Now())
	h.start()
	h.node.Kick()
	tc := recv(t, h.beh.started, "Receive on the user message")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, domain.KindUserMsg, tc.Batch[0].Kind)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
	recv(t, h.idles, "idle wait armed")

	h.clock.Advance(2 * time.Minute)
	require.GreaterOrEqual(t, h.timers.Fire(), 1)
	recv(t, h.hibernates, "released when the wake is due")
	h.node.Kick()
	tc = recv(t, h.beh.started, "Receive on the wake")
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, domain.KindWake, tc.Batch[0].Kind)
	recv(t, h.beh.steps, "step 2")
	recv(t, h.turnEnds, "turn end 2")
}

// A join registered by a step holds nothing out of the mid-turn merge: a
// report due before the next step lands in it (the behavior decides what a
// report means while it waits).
func TestMidTurnMergeTakesAReportUnderAJoin(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`), State: joinState(t0.Add(2*time.Minute), "k1", "k2")},
		domain.Step{Recorded: raw(`[]`), Done: true},
	)

	h.post(f, "fan out", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	s1 := recv(t, h.beh.steps, "step 1")
	h.report(f, "k1") // due before step 1 commits
	close(s1.Release)
	s2 := recv(t, h.beh.steps, "step 2")
	require.Len(t, s2.Merged, 1, "the report merges: the kernel does not read the join")
	assert.Equal(t, "k1", s2.Merged[0].FromAgent)
	close(s2.Release)
	recv(t, h.turnEnds, "turn end")
}

// joinWake inserts a pending join's deadline wake for the root, as the loop
// stages it (loop/subagents.go, stageJoinWake): due at the deadline, its
// payload naming the join and the children it waits on.
func (h *harness) joinWake(f forest, deadline time.Time, children ...string) {
	h.t.Helper()
	body, err := json.Marshal(map[string]any{"kind": domain.WakeJoinTimeout, "join": "j1", "children": children, "text": "join timed out"})
	require.NoError(h.t, err)
	_, _, err = h.coord.InsertMessage(context.Background(), domain.Message{
		ID: id("joinwake"), SessionID: f.session.ID, ToAgent: f.root.ID, FromAgent: f.root.ID, Kind: domain.KindWake,
		Payload: body, DeliverAt: deadline, CreatedAt: h.clock.Now(),
	}, h.clock.Now())
	require.NoError(h.t, err)
}

// A pending join's child wakes its parent whatever wake.on says (field
// report 2026-10-28, finding 11): under on: [user_msg] a report from a
// child the join waits on is due at once, the way a held call's answer is;
// a report from another child still queues until something On lists (or
// the joined child) arrives, and then rides along.
func TestAJoinedChildsReportWakesPastOn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{modules: map[string]json.RawMessage{domain.ModuleWake: raw(
		`{"debounce":0,"debounceInitial":0,"debounceAfterTurns":1,"mergeMidTurn":true,"maxSteps":25,"on":["user_msg"]}`)}})
	h.bootDirect(f)
	h.joinWake(f, t0.Add(2*time.Minute), "k1")
	h.start()
	ctx := context.Background()

	h.report(f, "k9")
	h.node.Kick()
	h.node.poll(ctx)
	select {
	case tc := <-h.beh.started:
		t.Fatalf("a report from a child no join waits on woke the agent past on: [user_msg]: %v", tc.Batch)
	default:
	}

	h.report(f, "k1")
	h.node.Kick()
	tc := recv(t, h.beh.started, "Receive on the joined child's report")
	var from []string
	for _, m := range tc.Batch {
		from = append(from, m.FromAgent)
	}
	assert.Equal(t, []string{"k9", "k1"}, from, "the queued report rides along with the joined child's")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
}

// The policy reads a pending join off the inbox, not the actor's state: the
// join's deadline wake, not yet due, names the children it waits on. A
// report or an event from one of them passes On and Batch on its own; a
// report from another child does not; once the wake is consumed nothing is
// joined.
func TestPolicyLetsAJoinedChildPastOnAndBatch(t *testing.T) {
	p := DefaultPolicy{}
	cfg := domain.WakeConfig{On: []domain.MessageKind{domain.KindUserMsg}, Batch: &domain.WakeBatch{Count: 5}}
	wake := domain.Message{Seq: 9, Kind: domain.KindWake, Payload: raw(`{"kind":"join-timeout","join":"j1","children":["k1","k2"]}`), DeliverAt: t0.Add(time.Minute)}
	event := domain.Message{Seq: 2, Kind: domain.KindChildEvent, FromAgent: "k2", Payload: raw(`{"event":"failed"}`), DeliverAt: t0}
	inbox := []domain.Message{wake, report("k1"), report("k9"), event}

	assert.True(t, p.ShouldClaim(domain.Agent{}, cfg, []domain.Message{report("k1")}, inbox, t0), "the joined child's report")
	assert.True(t, p.ShouldClaim(domain.Agent{}, cfg, []domain.Message{event}, inbox, t0), "the joined child's event")
	assert.False(t, p.ShouldClaim(domain.Agent{}, cfg, []domain.Message{report("k9")}, inbox, t0), "a child the join does not wait on queues")
	assert.False(t, p.ShouldClaim(domain.Agent{}, cfg, []domain.Message{report("k1")}, nil, t0), "no join pending: On holds the report")
	consumed := wake
	consumed.ProcessedAt = &t0
	assert.False(t, p.ShouldClaim(domain.Agent{}, cfg, []domain.Message{report("k1")}, []domain.Message{consumed, report("k1")}, t0),
		"a consumed deadline wake joins nothing")
}
