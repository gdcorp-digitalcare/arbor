package runtime

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A step that sets session labels keeps them on its row as the
// arbor.labels note (domain.LabelsNote), as a step that changes the state
// keeps its hash: the session row holds only the labels' latest values,
// so the note is the ledger's record of where a label was set, a position
// an eval's matcher can name (docs/2026-11-08-design-eval-v2.md §4, label_set). A
// step that sets none carries no such note.
func TestAStepThatSetsLabelsKeepsThemAsANote(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[{"role":"assistant","text":"triaged"}]`), Labels: map[string]string{"review": "needed", "tier": "gold"}},
		reply("done"))
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.beh.steps, "step 2")
	recv(t, h.turnEnds, "turn end")

	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 2)
	assert.Equal(t, map[string]string{"review": "needed", "tier": "gold"}, domain.LabelsOf(st[0].Notes), "the step that set them")
	assert.Nil(t, domain.LabelsOf(st[1].Notes), "a step that sets none")
}
