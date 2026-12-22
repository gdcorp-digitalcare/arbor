package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Sessions.MarkPartitionErasing: while a mark stands, CreateSession refuses
// an open into the partition inside its own write; the mark is judged
// against the session's CreatedAt, so the store reads no clock.
var erasingScenarios = map[string]func(*testing.T, SessionsStore){
	"ErasingMarkRefusesAnOpenInItsPartition": testErasingRefuses,
	"ErasingMarkLeavesOtherPartitionsAlone":  testErasingOthers,
	"ErasingClearAdmits":                     testErasingClear,
	"ErasingMarkEndsAtItsUntil":              testErasingExpires,
	"ErasingSetTwiceKeepsTheLaterUntil":      testErasingLater,
	"ErasingRefusalWritesNothing":            testErasingWritesNothing,
	"ErasingRefusesWhateverTheMode":          testErasingModes,
	"ErasingMarkRequiresNames":               testErasingValidates,
}

func erasingOpen(t *testing.T, s SessionsStore, app, partition string, at time.Time) error {
	t.Helper()
	f := inApp(partitionForest(id("er"), partition, domain.PartitionMany, at), app)
	return createIn(context.Background(), s, f)
}

func erasingRefused(t *testing.T, err error, partition string) {
	t.Helper()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodePartitionErasing), "want conflict.partition_erasing, got %v", err)
	assert.True(t, domain.IsRetryable(err), "the refusal is retryable")
	var named bool
	for _, d := range domain.As(err).Details {
		if d.Field == "partition" && d.Value == partition {
			named = true
		}
	}
	assert.True(t, named, "the details name the partition: %v", domain.As(err).Details)
}

func testErasingRefuses(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", T0().Add(time.Hour)))
	erasingRefused(t, erasingOpen(t, s, "care", "acme", T0()), "acme")
	// still refused a minute before it ends
	erasingRefused(t, erasingOpen(t, s, "care", "acme", T0().Add(59*time.Minute)), "acme")
}

func testErasingOthers(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", T0().Add(time.Hour)))
	require.NoError(t, erasingOpen(t, s, "care", "globex", T0()), "another partition")
	require.NoError(t, erasingOpen(t, s, "rpg", "acme", T0()), "another app's partition of the same name")
	f := inApp(newForest(id("er")), "care")
	require.NoError(t, createIn(ctx, s, f), "a session with no partition")
}

func testErasingClear(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", T0().Add(time.Hour)))
	erasingRefused(t, erasingOpen(t, s, "care", "acme", T0()), "acme")
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", time.Time{}))
	require.NoError(t, erasingOpen(t, s, "care", "acme", T0()))
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", time.Time{}), "a clear of no mark is a no-op")
}

func testErasingExpires(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	until := T0().Add(10 * time.Minute)
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", until))
	erasingRefused(t, erasingOpen(t, s, "care", "acme", until.Add(-time.Microsecond)), "acme")
	require.NoError(t, erasingOpen(t, s, "care", "acme", until), "at its until the mark has ended")
	require.NoError(t, erasingOpen(t, s, "care", "acme", until.Add(time.Hour)))
	// a later erase marks it again
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", until.Add(2*time.Hour)))
	erasingRefused(t, erasingOpen(t, s, "care", "acme", until.Add(time.Hour)), "acme")
	// a set whose until is already past admits as a clear does
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "globex", T0().Add(-time.Hour)))
	require.NoError(t, erasingOpen(t, s, "care", "globex", T0()))
}

func testErasingLater(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", T0().Add(time.Hour)))
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", T0().Add(10*time.Minute)), "an earlier until does not shorten it")
	erasingRefused(t, erasingOpen(t, s, "care", "acme", T0().Add(30*time.Minute)), "acme")
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", T0().Add(3*time.Hour)), "a later one renews it")
	erasingRefused(t, erasingOpen(t, s, "care", "acme", T0().Add(2*time.Hour)), "acme")
	require.NoError(t, erasingOpen(t, s, "care", "acme", T0().Add(3*time.Hour)))
}

func testErasingWritesNothing(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", T0().Add(time.Hour)))
	f := inApp(partitionForest(id("er"), "acme", domain.PartitionMany, T0()), "care")
	erasingRefused(t, createIn(ctx, s, f), "acme")
	_, err := s.GetSession(ctx, f.session.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "no session row: %v", err)
	_, err = s.GetAgent(ctx, f.one.ID)
	assert.True(t, domain.HasCode(err, "not_found"), "no root: %v", err)
	got, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", Partition: "acme", Kind: domain.SessionKindAny})
	require.NoError(t, err)
	assert.Empty(t, got)
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", time.Time{}))
	require.NoError(t, createIn(ctx, s, f), "the same open, once cleared, lands")
}

func testErasingModes(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	require.NoError(t, s.MarkPartitionErasing(ctx, "care", "acme", T0().Add(time.Hour)))
	for _, mode := range []domain.PartitionMode{domain.PartitionMany, domain.PartitionOne, domain.PartitionOnce} {
		f := inApp(partitionForest(id("er"), "acme", mode, T0()), "care")
		erasingRefused(t, createIn(ctx, s, f), "acme")
	}
}

func testErasingValidates(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	assert.True(t, domain.HasCode(s.MarkPartitionErasing(ctx, "", "acme", T0()), "req.invalid"))
	assert.True(t, domain.HasCode(s.MarkPartitionErasing(ctx, "care", "", T0()), "req.invalid"))
	done, cancel := context.WithCancel(ctx)
	cancel()
	err := s.MarkPartitionErasing(done, "care", "acme", T0().Add(time.Hour))
	assert.True(t, domain.HasCode(err, "unavailable"), "a done context is unavailable: %v", err)
}
