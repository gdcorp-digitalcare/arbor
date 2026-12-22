package arbor_test

import (
	"context"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

const eraseScheduleApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: {} }).wake('chat').receive(async (ctx, batch) => {
  for (const m of batch) if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'on it: ' + m.body.text });
});

export default bundle({
  app: 'brief',
  roots: [desk],
  session: { partition: { by: 'customer', mode: 'one', from: 'identity.subject' }, exposed: [desk] },
  inputs: { customer: 'string' },
  schedules: {
    morning: { text: 'brief me', description: 'the morning brief', root: desk },
    evening: { text: 'brief me', description: 'the evening brief', root: desk },
  },
});
`

// A partition's erase pauses the schedules that fire into it and says
// which: the tick that follows opens nothing in the erased partition (it
// would re-create it), another partition's schedule fires as before, and
// the operator resumes the paused one by hand.
func TestAPartitionsEraseStopsItsSchedulesFiringInto(t *testing.T) {
	start := time.Date(2026, 10, 12, 6, 59, 0, 0, time.UTC) // a Monday
	n := arbortest.New(t, arbortest.WithStart(start))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(eraseScheduleApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}},
		Schedules: map[string]domain.ScheduleSettings{
			"morning": {Spec: "0 7 * * 1-5", Partition: "acme"},
			"evening": {Spec: "0 7 * * 1-5", Partition: "globex"},
		}})
	ctx := domain.WithIdentity(context.Background(), arbortest.Service)
	n.App.Schedules.Pass(ctx) // armed

	res, err := n.App.ErasePartition.Do(ctx, usecase.ErasePartitionCmd{App: app, Partition: "acme"})
	require.NoError(t, err)
	assert.Equal(t, []usecase.PausedSchedule{{App: app, Name: "morning"}}, res.SchedulesPaused, "the erase says which it paused")

	n.Clock.Set(start.Add(time.Minute))
	n.App.Schedules.Pass(ctx)
	found, err := n.App.FindSessions.Do(ctx, domain.SessionFilter{App: app})
	require.NoError(t, err)
	var partitions []string
	for _, s := range found {
		partitions = append(partitions, s.Partition)
	}
	assert.Equal(t, []string{"globex"}, partitions, "the erased partition got no session, the other's schedule fired")

	read, err := n.App.ReadSchedules.Do(ctx, app)
	require.NoError(t, err)
	paused := map[string]bool{}
	for _, s := range read.Schedules {
		paused[s.Name] = s.Paused
	}
	assert.Equal(t, map[string]bool{"morning": true, "evening": false}, paused, "paused, not removed")

	// the erase made again: paused already, so not newly paused, but said
	again, err := n.App.ErasePartition.Do(ctx, usecase.ErasePartitionCmd{App: app, Partition: "acme"})
	require.NoError(t, err)
	assert.Empty(t, again.SchedulesPaused, "idempotent: nothing newly paused")
	assert.Equal(t, []usecase.PausedSchedule{{App: app, Name: "morning"}}, again.SchedulesAlreadyPaused)

	// the settings were not written: the key is as the operator left it
	doc, err := n.App.Stores.Catalog.GetAppSettingsDoc(ctx, app, catalog.SettingsEnvironment)
	require.NoError(t, err)
	assert.NotContains(t, string(doc.Doc), `"paused"`, "the erase never writes the configuration")

	// resuming is the operator's explicit act: the next tick fires into it
	_, err = n.App.PauseSchedule.Do(ctx, app, "morning", false)
	require.NoError(t, err)
	n.Clock.Set(start.Add(24*time.Hour + time.Minute))
	n.App.Schedules.Pass(ctx)
	read, err = n.App.ReadSchedules.Do(ctx, app)
	require.NoError(t, err)
	for _, s := range read.Schedules {
		if s.Name == "morning" {
			assert.False(t, s.Paused)
			require.NotNil(t, s.LastRun)
			assert.Equal(t, domain.ScheduleFired, s.LastRun.Outcome, s.LastRun.Error)
		}
	}
}

// A schedule the settings paused before the erase is reported as paused
// already, not as the erase's.
func TestAPartitionsEraseSaysWhatWasPausedAlready(t *testing.T) {
	start := time.Date(2026, 10, 12, 6, 59, 0, 0, time.UTC)
	n := arbortest.New(t, arbortest.WithStart(start))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(eraseScheduleApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}},
		Schedules: map[string]domain.ScheduleSettings{
			"morning": {Spec: "0 7 * * 1-5", Partition: "acme", Paused: true},
			"evening": {Spec: "0 7 * * 1-5", Partition: "acme"},
		}})
	ctx := domain.WithIdentity(context.Background(), arbortest.Service)
	res, err := n.App.ErasePartition.Do(ctx, usecase.ErasePartitionCmd{App: app, Partition: "acme"})
	require.NoError(t, err)
	assert.Equal(t, []usecase.PausedSchedule{{App: app, Name: "evening"}}, res.SchedulesPaused)
	assert.Equal(t, []usecase.PausedSchedule{{App: app, Name: "morning"}}, res.SchedulesAlreadyPaused)
}
