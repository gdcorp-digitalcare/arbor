package arbor_test

import (
	"net/http"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// A quality replay over a session whose actor sent itself a message an
// hour out (a timer of its own kind) and acted on it (usecase.FeedReplay,
// a replay's clock): the origin's clock moved an hour after the fork
// point, and the replay spends it on the fork's clock (Sessions.
// AdvanceClock), so the fork's own reminder fires and the cell reaches it
// with the node's clock unmoved (the test's, where the origin left it),
// well inside a cell deadline that is a twelfth of the hour.
const reminderApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: {} })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) {
        ctx.send(ctx.self, 'remind', { about: 'the hour' }, { in: '1h' });
        ctx.emit('reply', { text: 'set' });
      } else if (m.type === 'remind') {
        ctx.emit('reply', { text: 'your reminder' });
      }
    }
  });

export default bundle({ app: 'reminder', roots: [desk], session: { exposed: [desk] } });
`

func TestAQualityCellReplaysAnHourLongWakeWithoutWaiting(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(reminderApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.Open(app, nil).Session.ID
	desk := n.Say(sid, "desk", "remind me in an hour", arbortest.ServiceCaller)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	var at int64
	for _, e := range r.Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) {
			at = e.Pos
		}
	}
	require.NotZero(t, at)
	n.Clock.Advance(time.Hour) // the origin waits its hour
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 2 })
	n.WaitQuiet(sid)
	before := n.Clock.Now()

	code, e := qualityCall(t, n, app, http.MethodPut, "/evals/reminded", ops.Token, map[string]any{
		"matcher": map[string]any{"when": map[string]any{"message_arrived": map[string]any{"kind": "user_msg", "root": "desk"}}, "window": map[string]any{"extend": "close"}},
		"checks":  []any{map[string]any{"slot": "sent", "kind": "reply", "match": "your reminder"}}})
	require.Equal(t, http.StatusOK, code, "%v", e)
	code, probe := qualityCall(t, n, app, http.MethodPost, "/probes", ops.Token, map[string]any{"session": sid, "at": at,
		"until": map[string]any{"kind": "rest"}})
	require.Equal(t, http.StatusOK, code, "%v", probe)
	result := probe["replay"].(map[string]any)
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	assert.Equal(t, float64(time.Hour.Milliseconds()), result["advanced_ms"], "the fork's clock spent the origin's hour: %v", result)
	assert.Equal(t, 1.0, result["timers"], "one timer fired: %v", result)
	grade := result["grades"].([]any)[0].(map[string]any)
	assert.Equal(t, 1.0, grade["value"], "the replay reached the reminder: %v", result)
	assert.True(t, n.Clock.Now().Equal(before), "no clock moved")
}
