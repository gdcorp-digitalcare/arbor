package runtime

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A sweep whose backlog read fails with an internal error, not retried
// (the Postgres store's refusal of a cursor that does not advance,
// internal.store, store/postgres/plans/sweep_plan_test.go,
// TestTheSweepersLoopRefusesACursorThatDoesNotAdvance), logs the failure
// with its context and delivers nothing; the sweep after it reads the
// backlog again and delivers the row once. The sweeper's loop (sweeper)
// runs Sweep on every tick whatever Sweep met, so a failing read never
// stops it. TestAPumpWhoseBacklogReadFails covers the pump's read failing
// as unavailable, the sweep then delivering; this is the sweep's own read.
func TestASweepWhoseBacklogReadFailsInternally(t *testing.T) {
	logs := &lockedBuffer{}
	h := newHarnessDeps(t, func(c *Config) { c.RepumpAge = time.Minute }, func(d *Deps) {
		d.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	f := bootedForest(h, exposed())
	h.start()
	h.beh.script(f.root.ID, reply("hello"))
	h.coord.FailNext("StreamBacklog", nil) // the pump's read after the commit: the row waits for the sweep
	h.post(f, "hi", h.clock.Now())
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	require.Len(t, h.unpumped(), 1, "the reply waits in the backlog")

	h.clock.Advance(2 * time.Minute)
	// the error as the Postgres store hands it back (errors.go: a raise
	// read by splitDomainCode, Retryable false for internal.store)
	refusal := &domain.Error{Code: "internal.store", Reason: "the sweeper's read did not move its cursor past position 10 (the chunk's last position 10) (injected)"}
	require.Equal(t, "internal", domain.Category(refusal))
	require.False(t, domain.IsRetryable(refusal))
	h.coord.FailNext("StreamBacklog", refusal)
	h.node.Sweep()
	require.Len(t, h.unpumped(), 1, "nothing delivered by the sweep whose read failed")
	assert.Empty(t, h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID)))
	var line string
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, "stream backlog lookup failed") {
			line = l
		}
	}
	require.NotEmpty(t, line, "the sweep logs its failed read:\n%s", logs.String())
	assert.Contains(t, line, "level=WARN")
	assert.Contains(t, line, "the sweeper's read did not move its cursor", "the error in the line")

	h.node.Sweep()
	assert.Empty(t, h.unpumped(), "the next sweep delivers it")
	entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
	require.Len(t, entries, 1, "delivered once")
	assert.Equal(t, h.streamEntryIDOf(f.root.ID), entries[0].ID.String())
}
