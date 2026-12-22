package runtime

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A step's summary is one note at the commit: a behavior that wrote two
// keeps the last (domain.OneSummary), as the commit computes the state's
// and the bindings' notes; a step that wrote none has none.
func TestAStepKeepsOneSummaryTheLastWritten(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[{"role":"assistant","text":"ran"}]`), Notes: []domain.Note{domain.SummaryNote("ran go test: exit 1"), {Type: "loop.x"}, domain.SummaryNote("ran go test: exit 0")}},
		reply("done"))
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.beh.steps, "step 2")
	recv(t, h.turnEnds, "turn end")

	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 2)
	assert.Len(t, domain.NotesOf(st[0], domain.NoteSummary), 1, "one a step")
	assert.Equal(t, "ran go test: exit 0", domain.SummaryOf(st[0].Notes), "the last written")
	assert.Empty(t, domain.SummaryOf(st[1].Notes))
}
