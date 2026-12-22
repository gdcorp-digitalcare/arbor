package arbor_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// a2aPushNode is a2aStreamNode with the address guard passing the
// receiver.
func a2aPushNode(t *testing.T) (*arbortest.Node, string, *a2aStreams) {
	t.Helper()
	eph := newA2AStreams()
	n, app := a2aNode(t, nil, arbortest.WithConfig(allowLoopback),
		arbortest.WithArborOptions(arbor.WithStores(memory.NewCoordinationStore(), eph, memory.NewArtifactStore(), nil)))
	return n, app, eph
}

// pushedKinds is each push as the stream's kinds name it (status:<state>,
// artifact).
func pushedKinds(t *testing.T, got []pushed) []string {
	t.Helper()
	var out []string
	for _, p := range got {
		for k, raw := range p.body {
			switch k {
			case "statusUpdate":
				var s struct {
					Status struct {
						State string `json:"state"`
					} `json:"status"`
				}
				require.NoError(t, json.Unmarshal(raw, &s))
				out = append(out, "status:"+s.Status.State)
			case "artifactUpdate":
				out = append(out, "artifact")
			default:
				out = append(out, k)
			}
		}
	}
	return out
}

// untilCompleted is every push the receiver had once one carries the
// completed status (the target's last: it ends with it).
func (r *pushReceiver) untilCompleted(t *testing.T) []string {
	t.Helper()
	var kinds []string
	require.Eventually(t, func() bool {
		r.mu.Lock()
		got := append([]pushed(nil), r.got...)
		r.mu.Unlock()
		kinds = pushedKinds(t, got)
		for _, k := range kinds {
			if k == "status:TASK_STATE_COMPLETED" {
				return true
			}
		}
		return false
	}, a2aStreamGuard, 2*time.Millisecond, "the completed status is pushed")
	return kinds
}

// registerPush makes recv a push config of task.
func registerPush(t *testing.T, cl *a2aClient, task a2aTask, recv *pushReceiver) {
	t.Helper()
	cl.must("CreateTaskPushNotificationConfig", map[string]any{"taskId": task.ID, "id": "c1", "url": recv.srv.URL + "/push", "token": "tok-1"}, nil)
}

// Where a push config's delivery starts: the session's ledger head as the
// task was read, whatever the task's stream cache holds then. The receiver
// is pushed the events after it, never the task's history.
func TestA2APushStartsAtTheTasksReadNotTheCachesEnd(t *testing.T) {
	// the stream holds the task's entries at the registration: the
	// answer's events are pushed, as before
	t.Run("TheCacheHoldsEntries", func(t *testing.T) {
		recv := newPushReceiver(t)
		n, app, _ := a2aPushNode(t)
		cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
		task := inputRequired(t, cl)
		n.WaitAtRest(task.ContextID)
		registerPush(t, cl, task, recv)
		done := cl.send(a2aText("m2", "12 Elm St", task.ContextID, task.ID))
		require.Equal(t, "TASK_STATE_COMPLETED", done.Status.State)
		assert.Equal(t, completes, recv.untilCompleted(t))
	})

	// the task's stream is gone at the registration (a single node's
	// restart, an expiry) while its rows are durable: the first new event's
	// pump finds the stream past the cursor, and the receiver is pushed the
	// answer's events, none of the history the ledger holds below it
	t.Run("TheCacheIsGone", func(t *testing.T) {
		recv := newPushReceiver(t)
		n, app, eph := a2aPushNode(t)
		cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
		task := inputRequired(t, cl)
		n.WaitAtRest(task.ContextID)
		require.NoError(t, eph.Del(n.Ctx, domain.OutboxStreamKey(task.ContextID, task.ID)))
		registerPush(t, cl, task, recv)
		done := cl.send(a2aText("m2", "12 Elm St", task.ContextID, task.ID))
		require.Equal(t, "TASK_STATE_COMPLETED", done.Status.State)
		assert.Equal(t, completes, recv.untilCompleted(t), "the answer's events, no history")
	})

	// the task's earlier events never reached its stream (their pump
	// failed) when the config was registered: the sweeper's repump of them
	// later is not pushed as new events; the answer's events are
	t.Run("RowsTheSweeperRepumpsAreNotPushed", func(t *testing.T) {
		recv := newPushReceiver(t)
		n, app, eph := a2aPushNode(t)
		cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
		eph.set(func(s *a2aStreams) { s.failing = true })
		task := inputRequired(t, cl)
		eph.watch(task.ContextID, task.ID)
		n.WaitQuiet(task.ContextID)
		backlog, err := n.App.Stores.Coord.StreamBacklog(n.Ctx, domain.StreamQuery{Session: task.ContextID, Stream: task.ID})
		require.NoError(t, err)
		require.NotEmpty(t, backlog, "the task's events wait for the sweeper")

		registerPush(t, cl, task, recv)
		eph.set(func(s *a2aStreams) { s.failing = false })
		n.Clock.Advance(2 * time.Minute) // past the repump age
		n.App.Node.Sweep()
		backlog, err = n.App.Stores.Coord.StreamBacklog(n.Ctx, domain.StreamQuery{Session: task.ContextID, Stream: task.ID})
		require.NoError(t, err)
		require.Empty(t, backlog, "the sweeper delivered them")

		done := cl.send(a2aText("m2", "12 Elm St", task.ContextID, task.ID))
		require.Equal(t, "TASK_STATE_COMPLETED", done.Status.State)
		assert.Equal(t, completes, recv.untilCompleted(t), "the answer's events, none of the repumped rows")
	})
}
