package arbor_test

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	schedmem "github.com/loaapp/arbor/module/schedules/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A node that posts a tick and dies before recording it leaves the tick to
// the next node once the lease runs out (docs/2026-10-04-design-resource.md §6). The
// post is idempotent on the firing (app, schedule, tick): the next fire
// finds what the first opened and posted, and records fired with it. The
// record failing after the post stands for the death; the same module
// passing again after the lease stands for the next node.
const refireApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: {} }).wake('chat').receive(async (ctx, batch) => {
  for (const m of batch) if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'on it: ' + m.body.text });
});

export default bundle({
  app: 'brief',
  roots: [desk],
  session: { __PARTITION__ exposed: [desk] },
  inputs: { customer: 'string' },
  schedules: { morning: { text: 'brief me', description: 'the morning brief', root: desk } },
});
`

func TestAFiringWhoseRecordFailedIsNotPostedAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		partition string
		settings  domain.ScheduleSettings
	}{
		"no partition": {settings: domain.ScheduleSettings{Spec: "0 7 * * 1-5"}},
		// overlap allow: the running session does not skip the second fire
		"a partition": {partition: "partition: { by: 'customer', mode: 'one', from: 'identity.subject' },",
			settings: domain.ScheduleSettings{Spec: "0 7 * * 1-5", Partition: "acme", Overlap: domain.ScheduleOverlapAllow}},
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Date(2026, 10, 12, 6, 59, 0, 0, time.UTC) // a Monday
			store := schedmem.New()
			n := arbortest.New(t, arbortest.WithStart(start), arbortest.WithArborOptions(arbor.WithSchedulesStore(store)))
			app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(strings.Replace(refireApp, "__PARTITION__", tc.partition, 1))}})
			n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}},
				Schedules: map[string]domain.ScheduleSettings{"morning": tc.settings}})
			ctx := context.Background()
			sched := n.App.Schedules
			sched.Pass(ctx) // armed

			n.Clock.Set(start.Add(time.Minute))
			store.FailNext(schedmem.OpRecord, 1)
			sched.Pass(ctx)
			read, err := n.App.ReadSchedules.Do(ctx, app)
			require.NoError(t, err)
			require.Nil(t, read.Schedules[0].LastRun, "posted, not recorded")

			// the lease runs out; the tick is taken again
			n.Clock.Set(start.Add(time.Minute + 2*time.Minute))
			sched.Pass(ctx)
			read, err = n.App.ReadSchedules.Do(ctx, app)
			require.NoError(t, err)
			last := read.Schedules[0].LastRun
			require.NotNil(t, last)
			assert.Equal(t, domain.ScheduleFired, last.Outcome, last.Error)

			found, err := n.App.FindSessions.Do(domain.WithIdentity(ctx, arbortest.Service), domain.SessionFilter{App: app})
			require.NoError(t, err)
			require.Len(t, found, 1, "one session")
			assert.Equal(t, found[0].ID, last.Session, "the record names it")
			r := n.WaitLedger(found[0].ID, func(usecase.ReadLedgerResult) bool { return true })
			var posts int
			for _, e := range r.Entries {
				if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) && e.FromAgent == "" {
					posts++
				}
			}
			assert.Equal(t, 1, posts, "one message:\n%s", arbortest.Dump(r))
		})
	}
}
