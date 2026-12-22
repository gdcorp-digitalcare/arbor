package quality

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// A reply until is met at the subject's recorded answer once the reply it
// records has gone out, not before: the loop commits the model's response
// as a step of its own and the reply in the turn's final step after it, so
// a reading between the two (a final step refused and retried, a resumed
// turn re-emitting the journaled reply) does not stop the replay. A reply
// sent in the step that records it (an interim reply beside its calls) is
// met there; so is one whose turn ended without sending it.
func TestAReplyUntilWaitsForTheReplyToGoOut(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 10, 22, 9, 0, 0, 0, time.UTC)
	reply := json.RawMessage(`[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"It ships Monday."}]}]`)
	interim := json.RawMessage(`[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Looking."}]},{"type":"function_call","name":"lookup","arguments":"{}","call_id":"c1"}]`)
	sent := []domain.Send{{To: domain.ToOutside, Type: "reply", Body: json.RawMessage(`{"text":"It ships Monday."}`)}}
	u := Until{Kind: UntilReply}
	for name, tc := range map[string]struct {
		steps []domain.Step
		met   []bool // after each step
	}{
		"recorded, then sent by the final step": {steps: []domain.Step{{Recorded: reply}, {Done: true, Send: sent}}, met: []bool{false, true}},
		"recorded and sent in one step":         {steps: []domain.Step{{Recorded: interim, Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: json.RawMessage(`{"text":"Looking.","interim":true}`)}}}}, met: []bool{true}},
		"recorded, then the turn ended":         {steps: []domain.Step{{Recorded: reply}, {Done: true}}, met: []bool{false, true}},
		"sent before it was recorded":           {steps: []domain.Step{{Send: sent}, {Recorded: reply}}, met: []bool{false, false}},
	} {
		t.Run(name, func(t *testing.T) {
			coord := memory.NewCoordinationStore()
			ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "shop", Release: "1.0.0", Revision: 1,
				Manifest: json.RawMessage(`{"app":"shop","roots":["front"], "session": {"exposed": ["front"]},"agents":{"front":{"modules":{}}}}`)}, Status: domain.SessionRunning,
				Kind: domain.SessionReplay, EntryAgent: "s1-front", CreatedAt: t0}
			root := domain.Agent{ID: "s1-front", SessionID: "s1", DefinitionURN: "shop:front:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`),
				MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
			require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil))
			_, _, err := coord.InsertMessage(ctx, domain.Message{ID: "m1", SessionID: "s1", ToAgent: root.ID, Kind: domain.KindUserMsg,
				Payload: json.RawMessage(`{"text":"where is my order?"}`), DeliverAt: t0, CreatedAt: t0}, t0)
			require.NoError(t, err)
			l, err := coord.LedgerSince(ctx, "s1", 0, 0)
			require.NoError(t, err)
			replay := Started{Session: "s1", Point: l[len(l)-1].Pos}
			c, ok, err := coord.ClaimAgent(ctx, root.ID, "n", time.Minute, t0)
			require.NoError(t, err)
			require.True(t, ok)
			for i, st := range tc.steps {
				if i == 0 {
					for _, m := range c.Due {
						st.Consumed = append(st.Consumed, m.Seq)
					}
				}
				require.NoError(t, coord.CommitStep(ctx, domain.StepCommit{AgentID: root.ID, Epoch: c.Agent.Epoch, Step: i + 1, Node: "n", Out: st}, t0))
				snap, err := domain.SessionSnapshotOf(ctx, coord, domain.SnapshotQuery{SessionIDs: []string{"s1"}, Ledger: true, Steps: true, Outside: true})
				require.NoError(t, err)
				until, end, stop := untilOf(u, replay, Reading{Snapshot: snap}, true)
				assert.Equal(t, tc.met[i], stop, "after step %d", i+1)
				if tc.met[i] {
					assert.Equal(t, UntilMet, until)
					assert.Equal(t, EndUntil, end)
				}
			}
		})
	}
}
