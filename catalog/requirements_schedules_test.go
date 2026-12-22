package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

func scheduleReqManifest(t *testing.T) domain.Manifest {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"app": "brief", "roots": []string{"front"},
		"session": map[string]any{"exposed": []string{"front"}, "partition": map[string]any{"by": "customer"}},
		"inputs":  map[string]any{"customer": "string"},
		"agents":  map[string]any{"front": map[string]any{"modules": map[string]any{}}},
		"schedules": map[string]any{
			"morning": map[string]any{"text": "brief me", "description": "the morning brief", "root": "front"},
			"fixed":   map[string]any{"text": "tick", "partition": "acme", "root": "front"},
			"idle":    map[string]any{"text": "z", "root": "front"},
		},
	})
	require.NoError(t, err)
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err)
	return m
}

// Each declared schedule says whether the environment armed it: a spec,
// and a partition when the app is partitioned; an unarmed one says what
// it lacks. A node without the schedules module arms none.
func TestRequirementsOfSchedules(t *testing.T) {
	m := scheduleReqManifest(t)
	s := domain.AppSettings{App: "brief", Schedules: map[string]domain.ScheduleSettings{
		"morning": {Spec: "0 7 * * 1-5", Partition: "globex", Overlap: domain.ScheduleOverlapAllow},
		"fixed":   {Spec: "every 5m", Paused: true},
	}}
	reqs := catalog.RequirementsOf(nil, m, s, nil, []string{domain.SchedulesModule})
	require.Len(t, reqs.Schedules, 3)
	assert.Equal(t, catalog.ScheduleRequirement{Name: "fixed", Spec: "every 5m", Partition: "acme", PartitionSource: domain.SchedulePartitionFromBundle,
		Overlap: domain.ScheduleOverlapSkip, Paused: true, Armed: true}, reqs.Schedules[0])
	idle := reqs.Schedules[1]
	assert.Equal(t, "idle", idle.Name)
	assert.False(t, idle.Armed)
	assert.Contains(t, idle.Reason, "schedule.idle.spec")
	assert.Equal(t, catalog.ScheduleRequirement{Name: "morning", Description: "the morning brief", Spec: "0 7 * * 1-5", Partition: "globex",
		PartitionSource: domain.SchedulePartitionFromSettings, Overlap: domain.ScheduleOverlapAllow, Armed: true}, reqs.Schedules[2])

	none := catalog.RequirementsOf(nil, m, s, nil, []string{"memory"})
	for _, r := range none.Schedules {
		assert.False(t, r.Armed, r.Name)
	}
	assert.Contains(t, none.Schedules[0].Reason, "no schedules module")
	assert.True(t, catalog.RequirementsOf(nil, m, s, nil, nil).Schedules[0].Armed, "unknown capabilities find nothing absent")

	empty := catalog.RequirementsOf(nil, domain.Manifest{App: "x"}, domain.AppSettings{}, nil, nil)
	assert.NotNil(t, empty.Schedules, "an empty list, never null")
}

// An unarmed schedule is the environment's choice, never a block; what
// looks like a mistake is a warning: a spec with no partition, settings
// for a schedule the release does not declare.
func TestCheckRevisionSchedules(t *testing.T) {
	m := scheduleReqManifest(t)
	s := domain.AppSettings{App: "brief", Schedules: map[string]domain.ScheduleSettings{
		"morning": {Spec: "0 7 * * *"},
		"stray":   {Spec: "every 5m"},
	}}
	check := catalog.CheckRevision(nil, m, s, nil, nil)
	assert.Empty(t, check.Blocking)
	warnings := detailFields(check.Warnings)
	assert.Equal(t, catalog.CodeUnused, warnings["schedule.stray"])
	assert.Equal(t, "required", warnings["schedule.morning.partition"])
	assert.NotContains(t, warnings, "schedule.idle")

	warn := detailFields(catalog.RequirementWarnings(catalog.RequirementsOf(nil, m, s, nil, nil)))
	assert.Equal(t, "required", warn["schedule.morning.partition"])
	assert.NotContains(t, warn, "schedule.idle.spec", "not armed is not a warning")
}
