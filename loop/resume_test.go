package loop_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
)

// slowTool blocks until released or its context ends: a call long enough
// to kill a node under. runs counts how many times it was called.
type slowTool struct {
	started chan struct{}
	release chan struct{}
	runs    atomic.Int32

	mu   sync.Mutex
	keys []string // each run's idempotency key (call.ID())
}

func (s *slowTool) keysSeen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.keys...)
}

func newSlowTool() *slowTool {
	return &slowTool{started: make(chan struct{}, 4), release: make(chan struct{})}
}

func (s *slowTool) tool(name string, a domain.ToolAnnotations) domain.LoopTool {
	return domain.LoopTool{Name: name, Parameters: json.RawMessage(`{"type":"object"}`), Annotations: a,
		Call: func(ctx context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			s.runs.Add(1)
			s.mu.Lock()
			s.keys = append(s.keys, call.ID())
			s.mu.Unlock()
			s.started <- struct{}{}
			select {
			case <-s.release:
				return json.RawMessage(`{"done":true}`), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}}
}

// crashWhileRunning runs a turn whose model calls the slow tool, cancels the
// turn while the tool runs (the node dies mid-call), and returns the
// resuming turn: the epoch's committed rows hold the call, not its result.
func crashWhileRunning(t *testing.T, h *harness, tool domain.LoopTool, slow *slowTool) domain.Activation {
	t.Helper()
	h.gw.plan = []reply{{calls: []domain.Item{call("k1", tool.Name, `{}`)}}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"go"}`)}))
	req.Tools = []domain.LoopTool{tool}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := h.engine.Run(ctx, req)
		done <- err
	}()
	<-slow.started
	cancel()
	require.Error(t, <-done, "the turn died with the call in flight")
	require.Len(t, h.checkpoints, 1, "only the response with the call was journaled")
	var items []domain.Item
	require.NoError(t, json.Unmarshal(h.checkpoints[0].entries, &items))
	require.Equal(t, domain.ItemFunctionCall, items[len(items)-1].Kind())
	return h.crashAfter(1)
}

// The resume rule, driven by a call that was really in flight: the tool's
// interrupted setting decides, its default from the annotations
// (interrupted_test.go has the rest).
func TestResumeOfASlowToolInFlight(t *testing.T) {
	t.Run("read-only: re-executed with the same id", func(t *testing.T) {
		h := newHarness(t)
		slow := newSlowTool()
		tool := slow.tool("lookup", domain.ToolAnnotations{ReadOnly: true})
		tc := crashWhileRunning(t, h, tool, slow)

		close(slow.release) // this time it finishes
		h.gw.plan = []reply{{text: "found it"}}
		req := h.request(tc)
		req.Tools = []domain.LoopTool{tool}
		res := h.run(req)
		assert.Equal(t, "found it", res.Reply)
		assert.EqualValues(t, 2, slow.runs.Load(), "run again on resume")
		assert.JSONEq(t, `{"done":true}`, h.resultOf("k1"))
	})

	t.Run("mutative: outcome unknown, not re-run", func(t *testing.T) {
		h := newHarness(t)
		slow := newSlowTool()
		tool := slow.tool("charge", domain.ToolAnnotations{})
		tc := crashWhileRunning(t, h, tool, slow)

		h.gw.plan = []reply{{text: "I could not confirm the charge"}}
		req := h.request(tc)
		req.Tools = []domain.LoopTool{tool}
		res := h.run(req)
		assert.EqualValues(t, 1, slow.runs.Load(), "never re-run")
		assert.Contains(t, h.resultOf("k1"), loop.OutcomeUnknown)
		assert.Equal(t, "I could not confirm the charge", res.Reply)
		last := h.gw.requests()[len(h.gw.requests())-1]
		var seen []string
		for _, it := range last.Items {
			seen = append(seen, it.OutputText())
		}
		assert.Contains(t, strings.Join(seen, "|"), loop.OutcomeUnknown, "the model sees it")
	})

	t.Run("destructive, park chosen: parks", func(t *testing.T) {
		h := newHarness(t)
		slow := newSlowTool()
		tool := slow.tool("delete_account", domain.ToolAnnotations{Destructive: true, Interrupted: domain.InterruptPark})
		tc := crashWhileRunning(t, h, tool, slow)

		req := h.request(tc)
		req.Tools = []domain.LoopTool{tool}
		_, err := h.engine.Run(context.Background(), req)
		require.Error(t, err)
		assert.Equal(t, domain.CodeParked, domain.CodeOf(err), "the runtime parks on it whatever onCrash says (reason parked_resume)")
		assert.False(t, domain.IsRetryable(err))
		assert.EqualValues(t, 1, slow.runs.Load(), "never re-run")
		assert.Empty(t, h.gw.requests()[1:], "the model is not asked")
	})
}

// A tool call's idempotency key is its id as the model response recorded
// it (model.md §3.3), on the Go handle as ToolCall.ID(): the resume rule's
// rerun of a call that was in flight when the node died carries the same
// key, and another call carries another.
func TestAToolCallsIdempotencyKeyHoldsAcrossAResume(t *testing.T) {
	h := newHarness(t)
	slow := newSlowTool()
	tool := slow.tool("book", domain.ToolAnnotations{Idempotent: true})
	tc := crashWhileRunning(t, h, tool, slow)

	close(slow.release)
	h.gw.plan = []reply{{calls: []domain.Item{call("k2", tool.Name, `{}`)}}, {text: "booked"}}
	req := h.request(tc)
	req.Tools = []domain.LoopTool{tool}
	res := h.run(req)
	assert.Equal(t, "booked", res.Reply)
	assert.Equal(t, []string{"k1", "k1", "k2"}, slow.keysSeen(), "the rerun after the crash is the same key; the next call another")
}
