package loop_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// failingLoads is the journal store with its next LoadSteps failing: with
// the store's error (the call never reached it), or made under a done
// context (the store must refuse it).
type failingLoads struct {
	*memory.CoordinationStore
	fail string // "", "error", "done"
}

func (s *failingLoads) LoadSteps(ctx context.Context, agentID string, epoch int64) ([]domain.TurnStep, error) {
	mode := s.fail
	s.fail = ""
	switch mode {
	case "error":
		return nil, domain.Unavailable("store unavailable: LoadSteps (injected)", nil)
	case "done":
		dead, cancel := context.WithCancel(ctx)
		cancel()
		ctx = dead
	}
	return s.CoordinationStore.LoadSteps(ctx, agentID, epoch)
}

// A journal load that fails while the loop rebuilds the history (the
// epoch-by-epoch walk, docs/model.md §9) fails the step with the store's
// error, retryable, before any model call: the runtime ends the turn as a
// crash and the retry resumes it (runtime/store_fault_test.go). The same
// run made again reads the whole history.
func TestAJournalLoadThatFails(t *testing.T) {
	for _, mode := range []string{"error", "done"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			for i := 1; i <= 3; i++ {
				h.commit(fmt.Sprintf(`[{"type":"message","role":"user","content":"q%d"},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"a%d"}]}]`, i, i), true)
			}
			store := &failingLoads{CoordinationStore: h.coord, fail: mode}
			e, err := loop.New(loop.Config{Generator: h.gw, Steps: store, Agents: h.coord, Ledger: h.coord,
				Clock: h.clock, IDs: memory.NewIDGen("id"), Timers: timers{}, CallTimers: heldTimers{}, DemoTools: true,
				Base: domain.ModelConfig{Model: "base-model", API: "chat", BaseURL: "http://base/v1"}})
			require.NoError(t, err)
			tc := h.turn([]domain.Message{h.msg(20, domain.KindUserMsg, `{"text":"now"}`)})

			h.gw.plan = []reply{{text: "x"}}
			_, err = e.Run(context.Background(), h.request(tc))
			require.Error(t, err, "the failed load fails the run")
			assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "the store's error: %v", err)
			assert.True(t, domain.IsRetryable(err), "%v", err)
			assert.Empty(t, h.gw.requests(), "no model call on a history it could not read")

			_, err = e.Run(context.Background(), h.request(tc))
			require.NoError(t, err)
			reqs := h.gw.requests()
			require.Len(t, reqs, 1)
			assert.Equal(t, []string{"q1", "a1", "q2", "a2", "q3", "a3", "now"}, texts(reqs[0].Items), "the whole history, read again")
		})
	}
}
