package quality_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
)

// A cell that breaks once its replay stands (the host refuses a given item:
// a participant the replay lacks) is a failed result with the error as its
// end reason, and its replay is let go with its case's others: terminated,
// then purged, never left running.
func TestVerify_ACellThatBreaksLetsItsReplayGo(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	h.refuse = map[string]error{"boom": domain.Invalid("the given item names no participant of the replay", domain.FieldDetail("participant", "unknown", "nobody"))}
	f := newSpyFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "breaks", Feed: quality.Feed{Items: []json.RawMessage{json.RawMessage(`"hi"`), json.RawMessage(`"boom"`)}},
		Until: quality.Until{Kind: quality.UntilRest}})
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	run := runOne(t, f, quality.Policy{}, []string{c.ID}, base)
	require.Equal(t, quality.RunDone, run.Status, "%+v", run)
	res, err := f.m.Replay(ctx, "shop", run.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.Equal(t, "req.invalid.params: the given item names no participant of the replay", res.EndReason)
	h.fakeHost.mu.Lock()
	defer h.fakeHost.mu.Unlock()
	require.Len(t, h.replays, 1)
	for id, tr := range h.replays {
		assert.True(t, tr.closed, "the replay %s was terminated", id)
		assert.True(t, tr.gone, "the replay %s was purged", id)
	}
	assert.Empty(t, res.Session, "its result names no replay")
}
