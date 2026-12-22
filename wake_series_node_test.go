package arbor_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// A node that has run turns has observations in the wake histogram, and its
// reflection carries none of its series (telemetry.OmittedFromReflection)
// while the metrics read serves them by turn.via.
func TestTheWakeSeriesIsReadFromTheMetricsAndNotTheReflection(t *testing.T) {
	assert.True(t, telemetry.OmittedFromReflection(telemetry.MetricRuntimeWakeTime))
	a, b := twoNodes(t, "")
	app := a.PublishDir("examples/seed/03-labels")
	a.PutSettingsFile("examples/seed/03-labels/settings.yaml")
	cust := a.Identity("cust-1", domain.AudienceCustomer)
	ses := a.OpenAs(cust, app, nil)
	front := a.Say(ses.Session.ID, "front", "when do you open?", cust)
	a.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	a.WaitQuiet(ses.Session.ID)
	a.Clock.Advance(2 * time.Minute)
	a.ReflectNow()
	a.Clock.Advance(2 * time.Minute)
	a.ReflectNow()

	ctx := context.Background()
	raw, ok, err := a.App.Opened.Ephemeral.HashGet(ctx, domain.FleetKey(), "node-a", a.Clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	var r domain.NodeReflection
	require.NoError(t, json.Unmarshal([]byte(raw), &r))
	require.NotEmpty(t, r.Metrics)
	for key := range r.Metrics {
		assert.NotContains(t, key, "arbor.runtime.wake.", "the reflection carries no series of this metric")
	}
	res, err := b.ReadMetricSeries.Do(ctx, usecase.MetricSeriesQuery{Name: telemetry.MetricRuntimeWakeTime, Window: "10m", Step: "1m",
		Dims: map[string]string{string(telemetry.KeyNodeID): "node-a"}})
	require.NoError(t, err)
	require.NotEmpty(t, res.Series, "the metrics read serves the series")
	for _, line := range res.Series {
		assert.Contains(t, []string{"notice", "poll", "resident_asking", "resident_woken"}, line.Dimensions[string(telemetry.KeyTurnVia)])
	}
}
