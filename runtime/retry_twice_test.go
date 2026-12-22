package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// peekSpy reports every PeekDue the node makes of the actor id, once the
// call has returned: the last store read of a declined wake (idleFor's), so a
// test knows the resident has gone back to waiting.
type peekSpy struct {
	Store
	id    string
	peeks chan struct{}
}

func (s *peekSpy) PeekDue(ctx context.Context, agentID string, before time.Time) ([]domain.Message, error) {
	ms, err := s.Store.PeekDue(ctx, agentID, before)
	if agentID == s.id {
		select {
		case s.peeks <- struct{}{}:
		default:
		}
	}
	return ms, err
}

// A holding resident whose ask fails twice in a row (the reload of its row,
// then the retry tick's own) arms its retry again after each: the third ask,
// at the next poll tick, runs the message on the same residency, well before
// the hold ends. A retry not re-armed after the second failure would leave
// the message waiting for the hold's end (TestAResidentWhoseReloadFails is
// the first failure alone).
func TestAResidentWhoseAskFailsTwiceAsksAgainAtTheNextTick(t *testing.T) {
	for _, m := range faultModes {
		t.Run(m.String(), func(t *testing.T) {
			var fs *faultStore
			spy := &peekSpy{peeks: make(chan struct{}, 64)}
			h := newHarnessDeps(t, nil, func(d *Deps) {
				fs = &faultStore{Store: d.Coord, armed: map[string][]faultMode{}, failed: make(chan failedCall, 64), renewals: make(chan error, 64)}
				spy.Store = fs
				d.Coord = spy
			})
			f := bootedForest(h, nil)
			spy.id = f.root.ID
			// no notice but the one this test hands the resident
			h.coord.DropWorkNotices(-1)
			h.start()
			h.post(f, "one", h.clock.Now())
			h.node.Kick()
			recv(t, h.beh.started, "turn 1")
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn 1 end").Outcome)
			recv(t, h.idles, "idle")

			for len(spy.peeks) > 0 {
				<-spy.peeks
			}
			fs.arm("GetAgent", m)
			seq := h.post(f, "two", h.clock.Now())
			armed := h.timers.Pending()
			h.node.onNotice(h.ctx, domain.WorkNotice{AgentID: f.root.ID, SessionID: f.session.ID})
			failedWith(t, fs, "GetAgent")
			assert.Equal(t, nodeA, h.agent(f.root.ID).LeaseHolder, "held idle")

			// the first retry, armed on the resident's goroutine after the
			// failed read; the hold's own re-read (idleFor: the row, then
			// the inbox) is done when its peek returns. The second failure
			// is armed only now, so that it is the retry tick's ask that
			// meets it
			recv(t, spy.peeks, "the hold's re-read of the inbox")
			require.True(t, h.timers.Await(armed+1, waitFor), "the resident arms its retry")
			fs.arm("GetAgent", m)
			h.clock.Advance(time.Second) // the poll interval
			require.GreaterOrEqual(t, h.timers.Fire(), 1)
			failedWith(t, fs, "GetAgent")
			assert.Empty(t, h.beh.started, "the second ask failed: no turn yet")

			// the second failure arms the retry again; its tick's ask lands
			require.True(t, h.timers.Await(armed+1, waitFor), "the resident arms its retry again")
			h.clock.Advance(time.Second)
			require.GreaterOrEqual(t, h.timers.Fire(), 1)
			tc := recv(t, h.beh.started, "the resident asks a third time at the next poll tick")
			require.Len(t, tc.Batch, 1)
			assert.Equal(t, seq, tc.Batch[0].Seq)
			assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn 2 end").Outcome)
			assert.Equal(t, 1, processed(t, h, f, seq))
			select {
			case id := <-h.hibernates:
				t.Fatalf("%s hibernated: the wait was the hold, not a tick", id)
			default:
			}
			assert.Equal(t, nodeA, h.agent(f.root.ID).LeaseHolder, "the same residency")
		})
	}
}
