package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func (s *faultStore) AdvanceClock(ctx context.Context, sessionID string, by time.Duration, now time.Time) (domain.ClockAdvance, error) {
	return faulted(s, ctx, "AdvanceClock", func(ctx context.Context) (domain.ClockAdvance, error) {
		return s.Store.AdvanceClock(ctx, sessionID, by, now)
	})
}

// timer inserts a wake the root set for itself, due at due.
func (h *harness) timer(f forest, due time.Time) int64 {
	h.t.Helper()
	seq, _, err := h.store.InsertMessage(context.Background(), domain.Message{ID: id("wake"), SessionID: f.session.ID, ToAgent: f.root.ID, FromAgent: f.root.ID,
		Kind: domain.KindWake, Payload: raw(`{"kind":"later"}`), DeliverAt: due, CreatedAt: h.clock.Now()}, h.clock.Now())
	require.NoError(h.t, err)
	return seq
}

// A session's clock advanced past a timer (Sessions.AdvanceClock, a
// replay's) runs the timer at once on a resident actor, the node's clock
// not moved: the advance's work notice wakes it, and its turn takes the
// timer, consumed once. An advance the store fails moves nothing and runs
// nothing.
func TestAClockAdvancedRunsATimerAtOnce(t *testing.T) {
	for _, placing := range stores {
		for _, m := range faultModes {
			t.Run(placing+"/"+m.String(), func(t *testing.T) {
				h, fs := newFaultHarnessOn(t, placing, nil)
				f := bootedForest(h, nil)
				h.start()
				first := h.post(f, "hi", h.clock.Now())
				require.Equal(t, first, recv(t, h.beh.started, "the post's turn").Batch[0].Seq)
				assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
				at := h.clock.Now()
				timer := h.timer(f, at.Add(time.Hour))

				fs.arm("AdvanceClock", m)
				_, err := fs.AdvanceClock(context.Background(), f.session.ID, time.Hour, at)
				failedWith(t, fs, "AdvanceClock")
				require.Error(t, err)
				due, err := h.coord.PeekDue(context.Background(), f.root.ID, at)
				require.NoError(t, err)
				assert.Empty(t, due, "the failed call moved nothing")
				ses, err := h.coord.GetSession(context.Background(), f.session.ID)
				require.NoError(t, err)
				assert.Zero(t, ses.ClockOffset)

				adv, err := fs.AdvanceClock(context.Background(), f.session.ID, time.Hour, at)
				require.NoError(t, err)
				assert.Equal(t, domain.ClockAdvance{Offset: time.Hour, Due: 1}, adv)
				tc := recv(t, h.beh.started, "the timer's turn")
				require.Len(t, tc.Batch, 1)
				assert.Equal(t, timer, tc.Batch[0].Seq)
				assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
				assert.Equal(t, 1, processed(t, h, f, timer))
				assert.True(t, h.clock.Now().Equal(at), "the node's clock not moved")
			})
		}
	}
}

// A clock advanced whose work notice is lost: the next poll claims the
// timer it made due, once.
func TestAClockAdvancedWhoseNoticeIsLost(t *testing.T) {
	for _, placing := range stores {
		t.Run(placing, func(t *testing.T) {
			h, fs := newFaultHarnessOn(t, placing, nil)
			f := bootedForest(h, nil)
			timer := h.timer(f, h.clock.Now().Add(time.Hour))
			h.start()
			h.coord.DropWorkNotices(1)
			_, err := fs.AdvanceClock(context.Background(), f.session.ID, time.Hour, h.clock.Now())
			require.NoError(t, err)

			h.clock.Advance(h.cfg.PollInterval)
			h.node.Kick()
			tc := recv(t, h.beh.started, "the poll's claim")
			require.Len(t, tc.Batch, 1)
			assert.Equal(t, timer, tc.Batch[0].Seq)
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
			assert.Equal(t, 1, processed(t, h, f, timer))
		})
	}
}
