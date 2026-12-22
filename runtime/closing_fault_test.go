package runtime

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Defect pass P6: the edge refuses a post to a closing actor by a read
// (usecase/post_message.go), so a post that passes that read as the
// terminate commits used to land, and the actor's close consumed it unread:
// accepted and discarded, the caller told nothing. The insert refuses it
// now (domain.ErrAgentClosing), and the close takes only its terminate.
func TestAPostRacingATerminateIsRefusedNotDiscarded(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	ctx := context.Background()

	// the edge's read: the actor is running, so the post goes ahead
	require.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status)
	// the terminate commits between that read and the insert
	_, err := h.coord.TerminateSubtree(ctx, f.root.ID, h.clock.Now())
	require.NoError(t, err)
	_, _, err = h.coord.InsertMessage(ctx, domain.Message{ID: id("msg"), SessionID: f.session.ID, ToAgent: f.root.ID, Kind: domain.KindUserMsg,
		Payload: raw(`{"text":"are you there?"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now()}, h.clock.Now())
	require.Error(t, err, "the post is refused, not accepted")
	assert.True(t, domain.HasCode(err, domain.CodeAgentClosed), "%v", err)
	de := domain.As(err)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "closing", de.Details[0].Code)

	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Status: domain.AgentClosed, Done: true})
	h.start()
	// the terminate's notice went out before the node watched: its poll
	// finds the work
	h.clock.Advance(h.cfg.PollInterval)
	h.timers.Fire()
	tc := recv(t, h.beh.started, "Receive on the terminate")
	var kinds []domain.MessageKind
	for _, m := range tc.Batch {
		kinds = append(kinds, m.Kind)
	}
	assert.Equal(t, []domain.MessageKind{domain.KindTerminate}, kinds, "the close takes its terminate alone")
	recv(t, h.beh.steps, "the closing step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "closed").Outcome)
	assert.Equal(t, domain.AgentClosed, h.agent(f.root.ID).Status)
	for _, m := range h.inbox(f.root.ID) {
		assert.NotEqual(t, domain.KindUserMsg, m.Kind, "no post was stored for the closing actor")
	}
}
