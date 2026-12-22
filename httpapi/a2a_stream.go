package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi/a2a"
	"github.com/loaapp/arbor/usecase"
)

// stream answers SendStreamingMessage and SubscribeToTask over SSE
// (docs/2026-11-07-design-a2a.md §5): the task first, then the task instance's events
// as its stream carries them (usecase.Tail: the task behavior's a2a.status
// and a2a.artifact entries), each a JSON-RPC response to the call, until a
// terminal state, when the stream closes (A2A 1.0 §3.1.2: never at an
// interrupted one). A task actor the kernel ended without a terminal entry
// (a park, a kill) closes the stream with the state its read shows.
//
// The events are the task's after its read (streamStart), each durable one
// once and in order whatever became of the task's stream cache: the follow
// heals as the edge's SSE tail does (usecase.TailCursor.HealFrom from one
// StreamInfo at the open, then a hole an entry's prev shows while
// connected), so a trim past a slow client, or a stream gone or expired,
// is read from the store.
func (x *rpcCall) stream(method string, raw json.RawMessage) error {
	ctx := x.r.Context()
	var t taskRef
	switch method {
	case a2a.MethodSendStreamingMessage:
		var err error
		if t, err = x.streamSend(ctx, raw); err != nil {
			return x.fail(err)
		}
	default:
		p, perr := params[a2a.SubscribeToTaskRequest](raw)
		if perr != nil {
			return x.rpcError(perr)
		}
		var err error
		if t, err = x.readTask(ctx, p.ID, ""); err != nil {
			return x.fail(err)
		}
		if stateOf(t).Terminal() {
			return x.rpcError(a2a.Errorf(a2a.CodeUnsupportedOperation, fmt.Sprintf("task %s is %s: there is nothing to subscribe to", t.actor.ID, t.record.State)))
		}
	}
	if err := x.s.deps.Tail.May(t.caller, t.actor); err != nil {
		return x.fail(err)
	}
	cur := streamStart(t)
	// where the start stands against the task's stream decides the open's
	// heal; read before headers go out, so a store's failure is an answer
	gap, err := x.s.deps.Tail.Gap(ctx, t.actor, cur.Outbox)
	if err != nil {
		return x.fail(err)
	}
	cur.HealFrom(gap)
	task, err := x.wire(ctx, t, nil, true)
	if err != nil {
		return x.fail(err)
	}
	out := NewSSE(x.w, x.r)
	send := func(ev any) error {
		if err := out.JSON("message", "", a2a.Result(x.id, ev)); err != nil {
			return err
		}
		return out.Flush()
	}
	if err := send(a2a.StreamResponse{Task: &task}); err != nil || task.Status.State.Terminal() {
		return nil
	}
	return x.follow(ctx, t, cur, send)
}

// streamSend is SendStreamingMessage's post: the task the message
// reaches, opened as SendMessage opens it and read before the post lands
// (where the stream starts, streamStart, so no event of the post is
// missed), and no wait.
func (x *rpcCall) streamSend(ctx context.Context, raw json.RawMessage) (taskRef, error) {
	t, payload, conf, err := x.reachTask(ctx, raw)
	if err != nil {
		return taskRef{}, err
	}
	if cfg := conf.TaskPushNotificationConfig; cfg != nil {
		if _, err := x.addPush(ctx, t, *cfg); err != nil {
			return taskRef{}, err
		}
	}
	if _, err := x.post(ctx, t, payload, conf, false); err != nil {
		return taskRef{}, err
	}
	return t, nil
}

// streamStart is where a stream of task t begins: the session's ledger
// head at t's read, as a stream id ({head}-0). Every row of the task's
// stream is at a position of the session's ledger, so the task's events
// after the read are after it, and its rows at or below it (its history,
// and a row whose pump failed that the sweeper repumps later) are never
// sent: the task the stream sends first is the task as of that read, and
// the events are what came after it. The start is a position, so the
// follow heals from it (a zero head, a session with no row, would be from
// now and what the stream holds).
func streamStart(t taskRef) usecase.TailCursor {
	return usecase.TailCursor{Outbox: domain.StreamEntryID(t.head)}
}

// follow sends task t's events after cur until a terminal one, the
// client's going, or the task actor's end as a read of it shows. Its heals
// are the node's tail_healed and tail_gap events, as the SSE tail's are
// (Server.tailHealed). A gap frame (a heal the store could not supply: the
// session's rows archived or purged while followed) is no A2A event and
// is not sent; the stream goes on until the task actor's end, as the next
// read of it shows, closes it.
func (x *rpcCall) follow(ctx context.Context, t taskRef, cur usecase.TailCursor, send func(any) error) error {
	frames := make(chan []usecase.TailFrame)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer close(frames)
		c := t.caller
		for ctx.Err() == nil {
			fs, err := x.s.deps.Tail.Read(ctx, &c, t.actor, &cur, true)
			x.s.tailHealed(t.actor, &cur)
			if err != nil {
				return
			}
			if len(fs) == 0 {
				continue
			}
			select {
			case frames <- fs:
			case <-ctx.Done():
				return
			}
		}
	}()
	tick := time.NewTicker(x.s.deps.PingInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case fs, ok := <-frames:
			if !ok {
				return nil
			}
			for _, f := range fs {
				if f.Live {
					continue
				}
				ev, final, ok := a2a.EventOf(f.Event, json.RawMessage(f.Data), t.actor.ID, t.actor.SessionID, time.Time{})
				if !ok {
					continue
				}
				if err := send(ev); err != nil || final {
					return nil
				}
			}
		case <-tick.C:
			// the kernel may end the actor with no terminal entry
			next, err := x.reread(ctx, t.caller, t.actor.ID)
			if err != nil {
				return nil
			}
			if next.actor.Status == domain.AgentParked || next.actor.Status == domain.AgentClosed {
				if task, _ := x.wire(ctx, next, new(int), false); task.Status.State.Terminal() && !stateOf(t).Terminal() {
					_ = send(a2a.StreamResponse{StatusUpdate: &a2a.TaskStatusUpdateEvent{TaskID: task.ID, ContextID: task.ContextID, Status: task.Status}})
					return nil
				}
			}
			t = next
		}
	}
}
