package arbor_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// Schedules through the whole node (docs/2026-10-04-design-resource.md §6): the
// bundle declares the morning brief, the environment arms it for one
// customer's partition at 07:00 UTC; at the tick the module's pass posts to
// the partition as the app's own identity, which opens the partition's
// session, and the root answers; the next tick, with that session still
// running, is skipped; the operator reads it all back and pauses it.

const scheduledApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: {} }).wake('chat').receive(async (ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    ctx.emit('reply', { text: 'on it: ' + m.body.text });
  }
});

export default bundle({
  app: 'brief',
  roots: [desk],
  session: { partition: { by: 'customer', mode: 'one', from: 'identity.subject' }, exposed: [desk] },
  inputs: { customer: 'string' },
  schedules: { morning: { text: 'brief me', description: 'the morning brief', root: desk } },
});
`

func TestAScheduleFiresAPostThatOpensASession(t *testing.T) {
	start := time.Date(2026, 10, 12, 6, 59, 0, 0, time.UTC) // a Monday
	n := arbortest.New(t, arbortest.WithStart(start))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(scheduledApp)}})
	require.Equal(t, "brief", app)
	// the settings admit employees only, and the session declaration takes
	// the partition from the caller's subject: neither stops a schedule
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}},
		Schedules: map[string]domain.ScheduleSettings{"morning": {Spec: "0 7 * * 1-5", Partition: "acme"}},
		// The clock moves to the next morning below; the default lifetime (six
		// hours) would close the session by its own rule, and the second tick
		// is about a session still running.
		AppWideSettings: domain.AppWideSettings{Lifetime: &domain.LifetimeConfig{Max: domain.Duration(30 * 24 * time.Hour)}}})
	ctx := context.Background()
	sched := n.App.Schedules
	require.NotNil(t, sched, "the node registers the schedules module")

	due := sched.Pass(ctx)
	assert.Equal(t, start.Add(time.Minute), due, "armed: 07:00")
	found, err := n.App.FindSessions.Do(domain.WithIdentity(ctx, arbortest.Service), domain.SessionFilter{App: app})
	require.NoError(t, err)
	assert.Empty(t, found, "nothing before the tick")

	n.Clock.Set(start.Add(time.Minute))
	sched.Pass(ctx)
	read, err := n.App.ReadSchedules.Do(ctx, app)
	require.NoError(t, err)
	require.Len(t, read.Schedules, 1)
	morning := read.Schedules[0]
	require.NotNil(t, morning.LastRun, "fired")
	assert.Equal(t, domain.ScheduleFired, morning.LastRun.Outcome, morning.LastRun.Error)
	assert.True(t, morning.LastRun.Opened)
	sid := morning.LastRun.Session
	require.NotEmpty(t, sid)

	s, err := n.App.Stores.Coord.GetSession(ctx, sid)
	require.NoError(t, err)
	assert.Equal(t, "acme", s.Partition)
	assert.Equal(t, "app:brief", s.Participants[0].Subject, "the app's own identity opened it")
	n.Kick()
	led := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Entry == "outbox" && string(e.Kind) == "reply" {
				return true
			}
		}
		return false
	})
	assert.Contains(t, arbortest.Dump(led), "on it: brief me")

	spans := n.App.Telemetry.Store().Spans(telemetry.Query{NamePrefix: telemetry.SpanSchedulesFire})
	require.NotEmpty(t, spans, "a span per firing")
	assert.Equal(t, "morning", spans[0].Attributes[telemetry.KeyScheduleName])
	assert.Equal(t, domain.ScheduleFired, spans[0].Attributes[telemetry.KeyScheduleOutcome])
	assert.Equal(t, sid, spans[0].Attributes[telemetry.KeySessionID])

	// the next morning, the session still running: skip, the default
	n.Clock.Set(start.Add(24*time.Hour + time.Minute))
	// the node's sweeper runs on a real timer and may tick anywhere past
	// here: sweep now and let what it closes close, so the session is still
	// running by its lifetime above, not by the sweeper's luck
	n.App.Node.Sweep()
	n.Kick()
	n.WaitQuiet(sid)
	sched.Pass(ctx)
	read, err = n.App.ReadSchedules.Do(ctx, app)
	require.NoError(t, err)
	morning = read.Schedules[0]
	assert.Equal(t, domain.ScheduleSkipped, morning.LastRun.Outcome)
	assert.Equal(t, sid, morning.LastRun.Session, "it names the running session")
	require.NotNil(t, morning.NextRun)
	assert.Equal(t, start.Add(48*time.Hour+time.Minute), *morning.NextRun)
	assert.Len(t, morning.Firings, 2)

	// the operator pauses it over the API, through the settings: the tick
	// passes, nothing fires
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSettingsWrite)
	req, err := http.NewRequest(http.MethodPost, n.URL()+"/v1/admin/apps/brief/schedules/morning/pause", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+ops.Token)
	resp, err := n.Server().Client().Do(req)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var view usecase.ScheduleView
	require.NoError(t, json.Unmarshal(body, &view))
	assert.True(t, view.Paused)
	settings, err := n.App.GetAppSettings.Do(domain.WithIdentity(ctx, arbortest.Service), app)
	require.NoError(t, err)
	assert.True(t, settings.Schedules["morning"].Paused, "one source of truth: the settings")

	n.Clock.Set(start.Add(48*time.Hour + time.Minute))
	sched.Pass(ctx)
	read, err = n.App.ReadSchedules.Do(ctx, app)
	require.NoError(t, err)
	morning = read.Schedules[0]
	assert.True(t, morning.Paused)
	assert.Len(t, morning.Firings, 2, "a paused tick fires nothing")
	assert.Equal(t, start.Add(72*time.Hour+time.Minute), *morning.NextRun, "and the next run is still shown")
}
