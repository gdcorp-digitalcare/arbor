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

// chatWake is the SDK's 'chat' preset (sdk/src/modules/host.ts): a fast
// first reply, then a 300 ms linger.
const chatWake = `{"debounce":"300ms","debounceInitial":"0ms","debounceAfterTurns":1,"mergeMidTurn":true,"maxSteps":25}`

// joined inserts a participant_joined client_event to the root, due at.
func (h *harness) joined(f forest, participant string, at time.Time) int64 {
	h.t.Helper()
	payload, _ := json.Marshal(map[string]string{"subtype": domain.LedgerEventParticipantJoined, "type": domain.LedgerEventParticipantJoined, "participant": participant, "role": "player"})
	seq, _, err := h.coord.InsertMessage(context.Background(), domain.Message{
		ID: id("join"), SessionID: f.session.ID, ToAgent: f.root.ID, Kind: domain.KindClientEvent,
		Payload: payload, DeliverAt: at, CreatedAt: h.clock.Now(),
	}, h.clock.Now())
	require.NoError(h.t, err)
	return seq
}

// Found by the live RPG evening (tasks 29a, session 181f76f6): two
// participant_joined events 22 ms apart, inside wake.debounce 300ms, ran
// as two turns and the narrator said the same thing twice. The agent had
// run its boot turn only, so the first-turns debounce (debounceInitial,
// 0 in the chat preset) applied: the first join was claimed at once and
// the second arrived while its one model call ran. The fast first reply is
// for a person waiting on one (a user message, or the boot): events alone
// linger the ordinary debounce, and two of them arriving together are one
// turn that sees both.
func TestEventsArrivingTogetherWakeOnce(t *testing.T) {
	for name, resident := range map[string]bool{"hibernated": false, "resident after its boot": true} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, nil)
			lingers := make(chan time.Duration, 8)
			h.node.hooks.linger = func(_ string, d time.Duration) { lingers <- d }
			f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(chatWake)})
			if resident {
				h.start()
				h.node.Kick()
				recv(t, h.beh.started, "boot Receive")
				recv(t, h.beh.steps, "boot step")
				recv(t, h.turnEnds, "boot turn end")
				recv(t, h.idles, "idle hold armed")
			} else {
				h.bootDirect(f)
				h.start()
			}
			require.Equal(t, 1, h.agent(f.root.ID).TurnCount, "one turn (the boot) done: the first-turns debounce would apply")

			s1 := h.joined(f, "p1", h.clock.Now())
			assert.Equal(t, 300*time.Millisecond, recv(t, lingers, "linger for the first join"), "an event lingers the debounce, not the fast first-reply one")
			h.clock.Advance(22 * time.Millisecond)
			s2 := h.joined(f, "p2", h.clock.Now())
			h.clock.Advance(278 * time.Millisecond)
			h.timers.Fire()

			tc := recv(t, h.beh.started, "Receive")
			assert.Equal(t, []int64{s1, s2}, seqsOf(tc.Batch), "one turn sees both joins")
			recv(t, h.beh.steps, "step")
			recv(t, h.turnEnds, "turn end")
			select {
			case tc := <-h.beh.started:
				t.Fatalf("a second turn ran for %v", seqsOf(tc.Batch))
			default:
			}
		})
	}
}

// A user message in the first turns still gets the fast first reply.
func TestUserMessageInTheFirstTurnsIsNotDebounced(t *testing.T) {
	h := newHarness(t, nil)
	lingers := make(chan time.Duration, 8)
	h.node.hooks.linger = func(_ string, d time.Duration) { lingers <- d }
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(chatWake)})
	h.bootDirect(f)
	h.start()
	seq := h.post(f, "hi", h.clock.Now())
	assert.Equal(t, time.Duration(0), recv(t, lingers, "linger"))
	tc := recv(t, h.beh.started, "Receive")
	assert.Equal(t, []int64{seq}, seqsOf(tc.Batch))
}
