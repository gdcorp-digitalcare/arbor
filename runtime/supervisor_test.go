package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// supervisorSession is a front root (resident elsewhere, so its inbox stays
// put), a worker child under it that parks on a crash, and a supervisor root
// bound to the events of front's subtree.
type supervisorSession struct {
	session    domain.Session
	front      domain.Agent
	worker     domain.Agent
	supervisor domain.Agent
	bind       domain.Binding
}

func (h *harness) createSupervisorSession(events ...string) supervisorSession {
	h.t.Helper()
	return h.createSupervisorSessionWake(zeroWake, events...)
}

// createSupervisorSessionWake is createSupervisorSession with the supervisor's wake
// module given.
func (h *harness) createSupervisorSessionWake(supervisorWake string, events ...string) supervisorSession {
	h.t.Helper()
	sid := id("session")
	leased := t0.Add(100 * time.Hour)
	front := domain.Agent{ID: id("front"), SessionID: sid, DefinitionURN: "care:front:1", Modules: exposed(),
		Status: domain.AgentRunning, State: raw(`{}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0,
		Epoch: 1, LeaseHolder: nodeB, LeaseExpiresAt: &leased}
	front.Modules[domain.ModuleWake] = raw(zeroWake)
	workerMods := parked()
	delete(workerMods, domain.ModuleHTTP)
	workerMods[domain.ModuleWake] = raw(zeroWake)
	worker := domain.Agent{ID: id("worker"), SessionID: sid, ParentID: front.ID, DefinitionURN: "care:worker:1", Modules: workerMods,
		Status: domain.AgentInitializing, State: raw(`{"n":0}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0}
	supervisor := domain.Agent{ID: id("supervisor"), SessionID: sid, DefinitionURN: "care:supervisor:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(supervisorWake), domain.ModuleSupervisor: raw(`{}`)},
		Status:  domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0}
	supervisor.Granted = domain.RootGrants(supervisor, domain.AgentDef{}) // the definition grants its supervisor the session (§7.8)
	bind := domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindActor, Actor: front.ID, Descendants: true}, Types: events,
		Target: domain.BindingTarget{Actor: supervisor.ID}, Made: domain.MadeByDefinition}
	ses := domain.Session{ID: sid, Definition: domain.Definition{App: "care", Release: "1.0.0", Params: raw(`{}`)}, Status: domain.SessionRunning, CreatedAt: t0}
	boots := []domain.Message{
		{ID: id("boot"), SessionID: sid, ToAgent: supervisor.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0},
	}
	ctx := context.Background()
	require.NoError(h.t, h.coord.CreateSession(ctx, ses, []domain.Agent{front, supervisor}, boots, []domain.Binding{bind}))
	// front (resident on nodeB) spawns the worker, so its path is under front's
	require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, nil, domain.StepCommit{AgentID: front.ID, Epoch: front.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.SpawnSend(worker, domain.Message{ID: id("boot"), SessionID: sid, ToAgent: worker.ID, FromAgent: front.ID,
		Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0})}}}, t0))
	return supervisorSession{session: ses, front: front, worker: worker, supervisor: supervisor, bind: bind}
}

// A child that parks delivers an event tap to the supervisor tapping its
// parent's subtree for park events: one wiretap message, direction
// "event", kind park, the park event's payload, the child as the source.
func TestAParkedChildDeliversAnEventTap(t *testing.T) {
	h := newHarness(t, nil)
	rs := h.createSupervisorSession(domain.LedgerEventPark)
	h.bootDirect(forest{session: rs.session, root: rs.worker})
	h.bootDirect(forest{session: rs.session, root: rs.supervisor})
	h.start()

	h.beh.set(func(b *fakeBehavior) {
		b.before = func(_ context.Context, tc domain.Activation, _ int) error {
			if tc.Agent.ID == rs.worker.ID {
				return errors.New("boom")
			}
			return nil
		}
	})
	h.post(forest{session: rs.session, root: rs.worker}, "hi", h.clock.Now())
	recv(t, h.beh.started, "worker Receive")
	recv(t, h.beh.steps, "worker step")
	assert.Equal(t, exitParked, h.turnEndOf(rs.worker.ID, "worker parks").Outcome)

	tc := recv(t, h.beh.started, "supervisor Receive")
	require.Equal(t, rs.supervisor.ID, tc.Agent.ID)
	require.Len(t, tc.Batch, 1, "one event tap")
	m := tc.Batch[0]
	assert.Equal(t, domain.MessageKind(domain.LedgerEventPark), m.Kind, "the entry itself")
	assert.Equal(t, domain.BoundEvent, m.Via.Entry)
	assert.Equal(t, rs.worker.ID, m.FromAgent)
	assert.Equal(t, "care:worker:1", m.Via.SourceURN)
	assert.Equal(t, 1, m.Via.Depth)
	var body map[string]any
	require.NoError(t, json.Unmarshal(m.Payload, &body))
	assert.Equal(t, "boom", body["error"])
	assert.Equal(t, "crash", body["reason"])
	recv(t, h.beh.steps, "supervisor step")
	assert.Equal(t, exitFinal, h.turnEndOf(rs.supervisor.ID, "supervisor turn end").Outcome)
	assert.Empty(t, h.deliveries(rs.supervisor.ID), "the delivery was consumed")
}

// A resident supervisor under wake.batch {count 5, within 5s} holds a single
// event tap until the tap is 5 s old, then turns over it. The tap's age is
// the parked row's time, not the time of whoever peeks it: a second peek
// does not make it young again, and the resident's hold ends at the batch's
// age (not at the idle window), so the supervisor is released and claimed.
func TestHeldTapBatchPassesOnTheTapsAge(t *testing.T) {
	h := newHarness(t, nil) // IdleHibernate 4m: the idle window alone would hold for minutes
	rs := h.createSupervisorSessionWake(`{"debounce":0,"debounceInitial":0,"debounceAfterTurns":1,"mergeMidTurn":true,"maxSteps":25,`+
		`"on":["wiretap"],"batch":{"count":5,"within":"5s"}}`, domain.LedgerEventPark)
	h.bootDirect(forest{session: rs.session, root: rs.worker})
	h.start()

	// the supervisor boots on this node and stays resident
	h.node.Kick()
	tc := recv(t, h.beh.started, "supervisor boot")
	require.Equal(t, rs.supervisor.ID, tc.Agent.ID)
	recv(t, h.beh.steps, "supervisor boot step")
	require.Equal(t, exitFinal, recv(t, h.turnEnds, "supervisor boot end").Outcome)
	require.Equal(t, rs.supervisor.ID, recv(t, h.idles, "supervisor idles after boot"))
	bootEpoch := h.agent(rs.supervisor.ID).Epoch

	// the worker parks at t0: one event tap for the supervisor
	parkedAt := h.clock.Now()
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(_ context.Context, tc domain.Activation, _ int) error {
			if tc.Agent.ID == rs.worker.ID {
				return errors.New("boom")
			}
			return nil
		}
	})
	h.post(forest{session: rs.session, root: rs.worker}, "hi", parkedAt)
	recv(t, h.beh.started, "worker Receive")
	recv(t, h.beh.steps, "worker step")
	require.Equal(t, exitParked, h.turnEndOf(rs.worker.ID, "worker parks").Outcome)
	require.Equal(t, rs.worker.ID, recv(t, h.hibernates, "a parked worker is not held"))
	require.Len(t, h.deliveries(rs.supervisor.ID), 1)

	// held at t0: one tap, not five, and not yet 5 s old; the hold is pulled in to the batch's age
	require.Equal(t, rs.supervisor.ID, recv(t, h.idles, "the supervisor's hold is re-armed at the batch's age"))
	supervisor := h.agent(rs.supervisor.ID)
	assert.Equal(t, nodeA, supervisor.LeaseHolder, "still resident")
	assert.Equal(t, bootEpoch, supervisor.Epoch, "held, not claimed for a turn")
	batch, _, err := h.node.peekBatch(context.Background(), supervisor)
	require.NoError(t, err)
	require.Len(t, batch, 1)
	assert.Equal(t, parkedAt, batch[0].DeliverAt, "a tap is as old as the row it taps")

	// a later peek of the same tap keeps its age
	h.clock.Advance(4 * time.Second)
	batch, _, err = h.node.peekBatch(context.Background(), supervisor)
	require.NoError(t, err)
	require.Len(t, batch, 1)
	assert.Equal(t, parkedAt, batch[0].DeliverAt, "peeking again does not reset the tap's age")
	h.ticks.Fire()
	// the hold's timer is a resident's, not a loop's: the handle does not
	// wait for it, so that it was not delivered is read off what it fired
	assert.Zero(t, h.ticks.Others(), "the supervisor's hold timer was not delivered: only the loops' timers fired")
	assert.Equal(t, nodeA, h.agent(rs.supervisor.ID).LeaseHolder, "still held before within")

	// at within the hold ends and the batch passes on age
	h.clock.Advance(time.Second)
	h.timers.Fire()
	require.Equal(t, rs.supervisor.ID, recv(t, h.hibernates, "the hold ends at the batch's age"))
	h.node.Kick()
	tc = recv(t, h.beh.started, "supervisor Receive over the tap")
	require.Equal(t, rs.supervisor.ID, tc.Agent.ID)
	require.Len(t, tc.Batch, 1, "the event tap")
	assert.Equal(t, domain.MessageKind(domain.LedgerEventPark), tc.Batch[0].Kind)
	assert.Equal(t, parkedAt, tc.Batch[0].DeliverAt)
	recv(t, h.beh.steps, "supervisor step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "supervisor turn end").Outcome)
	assert.Empty(t, h.deliveries(rs.supervisor.ID), "the delivery was consumed")
}

// The supervisor's diagnosis and actions reach the node activity feed, and its
// reply for a root lands on that root's stream under the ids it named.
func TestSupervisorCommitPingsTheFeedAndRepliesOnTheRootsStream(t *testing.T) {
	h, rec := newActivityHarness(t, nil)
	rs := h.createSupervisorSession(domain.LedgerEventPark)
	h.bootDirect(forest{session: rs.session, root: rs.supervisor})
	h.start()

	diag, _ := json.Marshal(domain.SupervisorDiagnosisPayload{AgentID: rs.worker.ID, Summary: "parked on a crash", Cause: "bundle_bug", Action: "terminate", By: rs.supervisor.ID})
	act, _ := json.Marshal(domain.SupervisorActionPayload{Action: domain.SupervisorActionReply, AgentID: rs.front.ID, Text: "sorry", By: rs.supervisor.ID})
	h.beh.script(rs.supervisor.ID, domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: rs.front.ID, Epoch: rs.front.Epoch, Kind: "reply",
		Payload: raw(`{"text":"sorry","by":"supervisor"}`)}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventSupervisorDiagnosis, Payload: diag}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventSupervisorAction, Payload: act})}})
	_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{ID: id("w"), SessionID: rs.session.ID, ToAgent: rs.supervisor.ID, FromAgent: rs.supervisor.ID,
		Kind: domain.KindWake, Payload: raw(`{}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()}, h.clock.Now())
	require.NoError(t, err)
	recv(t, h.beh.started, "supervisor Receive")
	recv(t, h.beh.steps, "supervisor step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "supervisor turn end").Outcome)

	pings := rec.of(domain.NodeEventSupervisor)
	require.Len(t, pings, 2)
	assert.Equal(t, "diagnosis", pings[0].Fields[domain.NodeFieldAction])
	assert.Equal(t, rs.worker.ID, pings[0].Fields[domain.NodeFieldTarget])
	assert.Equal(t, "bundle_bug", pings[0].Fields[domain.NodeFieldCause])
	assert.Equal(t, rs.supervisor.ID, pings[0].Fields[agentKey])
	assert.Equal(t, rs.session.ID, pings[0].Fields[sessionKey])
	assert.Equal(t, domain.SupervisorActionReply, pings[1].Fields[domain.NodeFieldAction])

	entries := h.stream(domain.OutboxStreamKey(rs.session.ID, rs.front.ID))
	require.Len(t, entries, 1, "the reply is on the root's stream")
	assert.Equal(t, int64(0), entries[0].ID.Minor, "under the entry's position ({pos}-0)")
	assert.Greater(t, entries[0].ID.Major, int64(0))
	assert.Empty(t, h.stream(domain.OutboxStreamKey(rs.session.ID, rs.supervisor.ID)), "nothing on the supervisor's own")
}
