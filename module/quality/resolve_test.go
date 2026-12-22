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

// A run resolves every pointer once, when it starts (docs/2026-10-23-design-overlay.md
// §3.3): each arm's revision's document with its overlay over it, through
// the host (Host.Resolve), written on the run as it moves to running
// (Run.Resolutions, "<arm>.prompt.<id>"), handed to every cell's replay
// by pointer (ReplaySpec.Resolutions) and shown in the summary. An inline
// text resolves nothing.
func TestARunResolvesItsPointersOnceAtItsStart(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	stable := domain.PinnedPrompt{Text: "Stable v1.", From: "store:style@stable", Version: 1}
	asked := 0
	h.resolve = func(o domain.Overlay) (map[string]domain.PinnedPrompt, error) {
		asked++
		if len(o.PromptTexts()) > 0 {
			return nil, nil // the overlay's text points at nothing
		}
		return map[string]domain.PinnedPrompt{"style": stable}, nil
	}
	f := newRunFixture(t, h, nil)
	c1, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	c2, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("two", 14))
	require.NoError(t, err)
	base, brief := twoArms(t, f)
	planned, err := planRun(t, f, quality.Run{Cases: []string{c1.ID, c2.ID}, Arms: armsWith(base, brief, base)})
	require.NoError(t, err)
	assert.Empty(t, planned.Resolutions, "nothing resolved before the start")

	started, err := f.m.StartRun(ctx, "shop", planned.ID, "olga")
	require.NoError(t, err)
	assert.Equal(t, 2, asked, "once per arm, at the start")
	require.Len(t, started.Resolutions, 1)
	assert.JSONEq(t, `{"text":"Stable v1.","from":"store:style@stable","version":1}`, string(started.Resolutions[quality.ResolutionKey(base.Name, "style")]))
	settle(t, f.m, planned.ID)
	assert.Equal(t, 2, asked, "no cell resolved again")

	h.mu.Lock()
	n := 0
	for _, tr := range h.replays {
		if tr.spec.Labels["quality.arm"] == base.Name {
			n++
			assert.Equal(t, domain.PromptResolutions{"store:style@stable": stable}, tr.spec.Resolutions, "the base's cell pins the run's resolution")
		} else {
			assert.Empty(t, tr.spec.Resolutions, "brief's text resolves nothing")
		}
	}
	h.mu.Unlock()
	assert.Equal(t, 2, n, "a cell per case")
	done, err := f.m.GetRun(ctx, "shop", planned.ID)
	require.NoError(t, err)
	assert.Equal(t, started.Resolutions, summaryOf(t, done).Resolutions, "the summary records the resolutions")
}

// An arm whose pointer does not resolve at the start gets no
// resolution and the run starts: its cells fail at their own creation
// with that error, as a cell's overlay is checked at the cell.
func TestARunWhosePointerDoesNotResolveStartsWithoutIt(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	h.resolve = func(domain.Overlay) (map[string]domain.PinnedPrompt, error) {
		return nil, domain.New(domain.CodePromptNotFound, "no prompt style@gone")
	}
	f := newRunFixture(t, h, nil)
	c1, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	planned, err := planRun(t, f, quality.Run{Cases: []string{c1.ID}, Arms: []quality.Arm{base}})
	require.NoError(t, err)
	started, err := f.m.StartRun(ctx, "shop", planned.ID, "olga")
	require.NoError(t, err)
	assert.Equal(t, quality.RunRunning, started.Status)
	assert.Empty(t, started.Resolutions)
	settle(t, f.m, planned.ID)
}

// A run's space (docs/2026-10-23-design-overlay.md §3.5, §3.6) is a list of keys or
// key prefixes a candidate may patch, stored as given; one outside the
// overlay's prefixes, or not a key, is req.invalid.params on the field
// space. Empty, the default, is none.
func TestARunsSpaceIsKeysACandidateMayPatch(t *testing.T) {
	ctx := context.Background()
	f := newRunFixture(t, newFakeHost(), nil)
	_, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	_, err = f.m.PutBenchmark(ctx, "shop", "ops", "smoke", quality.BenchmarkBody{})
	require.NoError(t, err)
	space := []string{"actor.front.model", "prompt.style", "tool.lookup.description", "var"}
	planned, err := f.m.RunBenchmark(ctx, "shop", "ops", "smoke", quality.BenchmarkRunBody{RunBody: quality.RunBody{Space: space}})
	require.NoError(t, err)
	assert.Equal(t, space, planned.Space)
	settle(t, f.m, planned.ID)
	got, err := f.m.GetRun(ctx, "shop", planned.ID)
	require.NoError(t, err)
	assert.Equal(t, space, got.Space, "stored and read")

	for _, bad := range []string{"app.budget.session_micros", "schedule.nightly", "role.user", "a..b", ""} {
		_, err := f.m.RunBenchmark(ctx, "shop", "ops", "smoke", quality.BenchmarkRunBody{RunBody: quality.RunBody{Space: []string{"prompt.style", bad}}})
		require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%q: %v", bad, err)
		assert.Equal(t, []string{"space"}, detailFields(err), "%q", bad)
	}
	none, err := f.m.RunBenchmark(ctx, "shop", "ops", "smoke", quality.BenchmarkRunBody{})
	require.NoError(t, err)
	settle(t, f.m, none.ID)
	assert.Empty(t, none.Space)
	raw, err := json.Marshal(none)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"space"`, "none is left out")
}
