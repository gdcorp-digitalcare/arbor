package arbor_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// a2aStreamGuard bounds a wait of these tests: a hang guard, never a pause.
const a2aStreamGuard = 20 * time.Second

// a2aStreams is the node's memory ephemeral store with the controls the
// A2A stream's heal tests need over one task's outbox stream (key): its
// appends bounded at trim entries (a trim past a reader), or failing (a
// failed pump, the row left for the sweeper; before a key is watched,
// every outbox stream's); a blocking read of it held
// at gate until the gate opens (a reader that falls behind), held closed
// once such a read waits there; terminal closed once the task's completed
// status is appended.
type a2aStreams struct {
	*memory.EphemeralStore
	mu       sync.Mutex
	key      domain.Key
	trim     int
	failing  bool
	gate     chan struct{}
	held     chan struct{}
	terminal chan struct{}
}

func newA2AStreams() *a2aStreams {
	return &a2aStreams{EphemeralStore: memory.NewEphemeralStore(), terminal: make(chan struct{})}
}

// watch makes the task actor task of session the key the controls apply to.
func (s *a2aStreams) watch(session, task string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.key = domain.OutboxStreamKey(session, task)
}

func (s *a2aStreams) set(f func(s *a2aStreams)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// hold arms the gate: the next blocking reads of the key wait at it.
func (s *a2aStreams) hold() {
	s.set(func(s *a2aStreams) { s.gate, s.held = make(chan struct{}), make(chan struct{}) })
}

// release opens the gate.
func (s *a2aStreams) release() {
	s.set(func(s *a2aStreams) {
		close(s.gate)
		s.gate = nil
	})
}

func (s *a2aStreams) AppendStream(ctx context.Context, key domain.Key, id *domain.StreamID, fields map[string]string, opts domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	s.mu.Lock()
	watched := key == s.key
	if s.failing && (watched || s.key == (domain.Key{}) && strings.HasPrefix(key.Name, "outbox:")) {
		s.mu.Unlock()
		return domain.StreamID{}, domain.Unavailable("the task's stream is down (injected)", nil)
	}
	if watched && s.trim > 0 {
		opts.MaxLen = s.trim
	}
	s.mu.Unlock()
	got, err := s.EphemeralStore.AppendStream(ctx, key, id, fields, opts, now)
	if err == nil && watched && fields[domain.StreamFieldKind] == "a2a.status" && strings.Contains(fields[domain.StreamFieldPayload], `"state":"completed"`) {
		close(s.terminal)
	}
	return got, err
}

func (s *a2aStreams) ReadStreams(ctx context.Context, reads []domain.StreamRead, limit int, block bool, now time.Time) ([]domain.StreamBatch, error) {
	s.mu.Lock()
	gate, held := s.gate, s.held
	watched := false
	for _, r := range reads {
		watched = watched || r.Key == s.key
	}
	if block && watched && gate != nil && held != nil {
		close(held)
		s.held = nil
	}
	s.mu.Unlock()
	if block && watched && gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, nil
		}
	}
	return s.EphemeralStore.ReadStreams(ctx, reads, limit, block, now)
}

// a2aStreamNode is a2aNode on a2aStreams.
func a2aStreamNode(t *testing.T) (*arbortest.Node, string, *a2aStreams) {
	t.Helper()
	eph := newA2AStreams()
	n, app := a2aNode(t, nil, arbortest.WithArborOptions(arbor.WithStores(memory.NewCoordinationStore(), eph, memory.NewArtifactStore(), nil)))
	return n, app, eph
}

// waitFor receives from ch within the guard.
func waitFor[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(a2aStreamGuard):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

// inputRequired asks for a lamp and reads the task until it asks where to
// ship it.
func inputRequired(t *testing.T, cl *a2aClient) a2aTask {
	t.Helper()
	task := cl.send(a2aText("m1", "a lamp"))
	for task.Status.State != "TASK_STATE_INPUT_REQUIRED" {
		cl.must("GetTask", map[string]any{"id": task.ID}, &task)
	}
	return task
}

// collect is every event left on a stream until the server closes it.
func collect(t *testing.T, ch <-chan json.RawMessage, first ...json.RawMessage) []string {
	t.Helper()
	evs := append([]json.RawMessage(nil), first...)
	deadline := time.After(a2aStreamGuard)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return streamKinds(t, evs)
			}
			evs = append(evs, ev)
		case <-deadline:
			t.Fatalf("the stream never closed: %v", streamKinds(t, evs))
			return nil
		}
	}
}

// tailHeals are the tail_healed events the node's window holds for actor.
func tailHeals(t *testing.T, n *arbortest.Node, actor string) []usecase.NodeEventEntry {
	t.Helper()
	n.App.Node.FlushEvents()
	res, err := n.App.ReadNodeEvents.Do(n.Ctx, usecase.ReadNodeEventsQuery{Node: n.App.Cfg.NodeID, Limit: usecase.MaxNodeEventsLimit})
	require.NoError(t, err)
	var out []usecase.NodeEventEntry
	for _, e := range res.Events {
		if e.Kind == domain.NodeEventTailHealed && e.Fields["agent.id"] == actor {
			out = append(out, e)
		}
	}
	return out
}

// the events of the answer that completes the task, as a stream that
// began before it is sent them
var completes = []string{"status:TASK_STATE_WORKING", "artifact", "status:TASK_STATE_COMPLETED"}

// A connected A2A stream falls behind and the task's stream is trimmed
// past it: the events after the hole come from the store, once and in
// order, and the terminal event ends the stream as before. The heal is a
// tail_healed event of cause hole.
func TestA2AStreamHealsATrimPastIt(t *testing.T) {
	n, app, eph := a2aStreamNode(t)
	cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
	task := inputRequired(t, cl)
	n.WaitAtRest(task.ContextID)
	eph.watch(task.ContextID, task.ID)
	eph.set(func(s *a2aStreams) { s.trim = 1 })
	eph.hold()

	sub := cl.streamCh("SubscribeToTask", map[string]any{"id": task.ID})
	first := waitFor(t, sub, "the task")
	eph.mu.Lock()
	held := eph.held
	eph.mu.Unlock()
	if held != nil {
		waitFor(t, held, "the stream's read to wait at the gate")
	}
	done := cl.send(a2aText("m2", "12 Elm St", task.ContextID, task.ID))
	require.Equal(t, "TASK_STATE_COMPLETED", done.Status.State)
	waitFor(t, eph.terminal, "the terminal status on the stream")
	eph.release()

	got := collect(t, sub, first)
	assert.Equal(t, append([]string{"task:TASK_STATE_INPUT_REQUIRED"}, completes...), got, "every event after the hole, once, in order")
	heals := tailHeals(t, n, task.ID)
	require.Len(t, heals, 1)
	assert.Equal(t, domain.TailHealHole, heals[0].Fields[domain.NodeFieldCause])
	assert.Equal(t, task.ContextID, heals[0].Fields["session.id"])
}

// A pump fails while an A2A stream is connected (the answer's events wait
// for the sweeper): the stream is sent nothing until the repump, then each
// event once, in order, with no heal (each entry's prev is the one before).
func TestA2AStreamThroughAFailedPumpAndTheRepump(t *testing.T) {
	n, app, eph := a2aStreamNode(t)
	cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
	task := inputRequired(t, cl)
	n.WaitAtRest(task.ContextID)
	eph.watch(task.ContextID, task.ID)

	sub := cl.streamCh("SubscribeToTask", map[string]any{"id": task.ID})
	first := waitFor(t, sub, "the task")
	eph.set(func(s *a2aStreams) { s.failing = true })
	done := cl.send(a2aText("m2", "12 Elm St", task.ContextID, task.ID))
	require.Equal(t, "TASK_STATE_COMPLETED", done.Status.State)
	n.WaitQuiet(task.ContextID)
	backlog, err := n.App.Stores.Coord.StreamBacklog(n.Ctx, domain.StreamQuery{Session: task.ContextID, Stream: task.ID})
	require.NoError(t, err)
	require.NotEmpty(t, backlog, "the answer's events wait for the sweeper")

	eph.set(func(s *a2aStreams) { s.failing = false })
	n.Clock.Advance(2 * time.Minute) // past the repump age
	n.App.Node.Sweep()

	assert.Equal(t, append([]string{"task:TASK_STATE_INPUT_REQUIRED"}, completes...), collect(t, sub, first), "no duplicate, no hole")
	assert.Empty(t, tailHeals(t, n, task.ID), "the stream held every entry after the cursor")
}

// Where an A2A stream starts: the session's ledger head as the task was
// read, before the post (SendStreamingMessage) or the subscription
// (SubscribeToTask), whatever the task's stream holds then. The stream owes
// the events after it, never the task's history: the task it sends first
// is the task as of that read.
func TestA2AStreamStartsAtTheTasksReadNotTheCachesEnd(t *testing.T) {
	// the stream holds the task's entries: SendStreamingMessage to the task
	// is sent the task, then the answer's events
	t.Run("TheCacheHoldsEntries", func(t *testing.T) {
		n, app, _ := a2aStreamNode(t)
		cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
		task := inputRequired(t, cl)
		n.WaitAtRest(task.ContextID)
		got := streamKinds(t, cl.stream("SendStreamingMessage", a2aText("m2", "12 Elm St", task.ContextID, task.ID)))
		assert.Equal(t, append([]string{"task:TASK_STATE_INPUT_REQUIRED"}, completes...), got)
	})

	// the task's stream is gone (a single node's restart, an expiry) while
	// its rows are durable: the subscription is sent the answer's events,
	// none of the history the store holds
	t.Run("TheCacheIsGone", func(t *testing.T) {
		n, app, eph := a2aStreamNode(t)
		cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
		task := inputRequired(t, cl)
		n.WaitAtRest(task.ContextID)
		require.NoError(t, eph.Del(n.Ctx, domain.OutboxStreamKey(task.ContextID, task.ID)))

		sub := cl.streamCh("SubscribeToTask", map[string]any{"id": task.ID})
		first := waitFor(t, sub, "the task")
		done := cl.send(a2aText("m2", "12 Elm St", task.ContextID, task.ID))
		require.Equal(t, "TASK_STATE_COMPLETED", done.Status.State)
		assert.Equal(t, append([]string{"task:TASK_STATE_INPUT_REQUIRED"}, completes...), collect(t, sub, first))
	})

	// the task's earlier events never reached its stream (their pump
	// failed) when the subscription began: the sweeper's repump of them
	// later is not sent as new events, which would take the task back to
	// working and input-required after the task the stream sent first
	t.Run("RowsTheSweeperRepumpsAreNotSentAsNew", func(t *testing.T) {
		n, app, eph := a2aStreamNode(t)
		cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
		eph.set(func(s *a2aStreams) { s.failing = true })
		task := inputRequired(t, cl)
		eph.watch(task.ContextID, task.ID)
		n.WaitQuiet(task.ContextID)
		backlog, err := n.App.Stores.Coord.StreamBacklog(n.Ctx, domain.StreamQuery{Session: task.ContextID, Stream: task.ID})
		require.NoError(t, err)
		require.NotEmpty(t, backlog, "the task's events wait for the sweeper")

		sub := cl.streamCh("SubscribeToTask", map[string]any{"id": task.ID})
		first := waitFor(t, sub, "the task")
		eph.set(func(s *a2aStreams) { s.failing = false })
		n.Clock.Advance(2 * time.Minute) // past the repump age
		n.App.Node.Sweep()
		backlog, err = n.App.Stores.Coord.StreamBacklog(n.Ctx, domain.StreamQuery{Session: task.ContextID, Stream: task.ID})
		require.NoError(t, err)
		require.Empty(t, backlog, "the sweeper delivered them")

		done := cl.send(a2aText("m2", "12 Elm St", task.ContextID, task.ID))
		require.Equal(t, "TASK_STATE_COMPLETED", done.Status.State)
		assert.Equal(t, append([]string{"task:TASK_STATE_INPUT_REQUIRED"}, completes...), collect(t, sub, first))
	})
}
