package scenarios_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// A replay's clock (usecase.FeedReplay, Sessions.AdvanceClock): a session
// whose actor took an hour-long timer is replayed as a quality probe whose
// cell deadline (quality.DefaultCellTimeout, five minutes) is a twelfth of
// the hour, and completes with the node's clock unmoved: the replay spends
// the origin's hour on the fork's clock, and the fork's own timer fires as
// it passes it. A self-sent message, an approval's timeout and a join's
// deadline alike; a candidate that sets no timer is graded with none fired.

// probeTimers is the stories' shared shape: the origin's session is run
// by origin (which may advance the clock to let its timers fire), an eval
// of the root's reply matching want is put, and a probe of the session at
// its first user message onto revision (0: its own), the model and the
// cutpoints live named live, is run to rest. It
// answers the probe's replay and asserts no clock moved during it.
func probeTimers(t *testing.T, n *arbortest.Node, app, root, want string, revision int, sid string, live ...string) map[string]any {
	t.Helper()
	intercepts := []any{map[string]any{"cutpoint": "model", "mode": "live"}}
	for _, c := range live {
		intercepts = append(intercepts, map[string]any{"cutpoint": c, "mode": "live"})
	}
	return probeWith(t, n, app, root, want, revision, sid, intercepts)
}

// probeWith is probeTimers with the probe's intercepts as given.
func probeWith(t *testing.T, n *arbortest.Node, app, root, want string, revision int, sid string, intercepts []any) map[string]any {
	t.Helper()
	ops := n.Identity("ops", domain.AudienceEmployee)
	r := n.WaitQuiet(sid)
	var at int64
	for _, e := range r.Entries {
		if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) {
			at = e.Pos
			break
		}
	}
	require.NotZero(t, at)
	call := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		b, err := json.Marshal(body)
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+"/v1/apps/"+app+"/m/quality"+path, io.Reader(bytes.NewReader(b)))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+ops.Token)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}
	code, e := call(http.MethodPut, "/evals/answered", map[string]any{
		"matcher": map[string]any{"when": map[string]any{"message_arrived": map[string]any{"kind": "user_msg", "root": root}}, "window": map[string]any{"extend": "close"}},
		"checks":  []any{map[string]any{"slot": "sent", "kind": "reply", "match": want}}})
	require.Equal(t, http.StatusOK, code, "%v", e)
	before := n.Clock.Now()
	body := map[string]any{"session": sid, "at": at, "until": map[string]any{"kind": "rest"}, "intercepts": intercepts}
	if revision > 0 {
		body["revision"] = revision
	}
	code, probe := call(http.MethodPost, "/probes", body)
	require.Equal(t, http.StatusOK, code, "%v", probe)
	assert.True(t, n.Clock.Now().Equal(before), "no clock moved")
	result := probe["replay"].(map[string]any)
	assert.NotEqual(t, quality.EndTimeout, result["end_reason"], "the cell did not wait out its deadline: %v", result)
	return result
}

// grade is a probe result's first grade's value.
func gradeOf(t *testing.T, result map[string]any) float64 {
	t.Helper()
	grades, _ := result["grades"].([]any)
	require.NotEmpty(t, grades, "graded: %v", result)
	return grades[0].(map[string]any)["value"].(float64)
}

func everyoneUses(n *arbortest.Node, app string) {
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
}

// reminderTimerApp's desk sends itself a reminder an hour out (a timer of
// its own kind) and answers it; reminderNoTimerApp, its candidate, says it
// will and sets none.
const reminderTimerApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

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

export default bundle({ app: 'reminders', roots: [desk], session: { exposed: [desk] } });
`

const reminderNoTimerApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: {} })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'set' });
    }
  });

export default bundle({ app: 'reminders', roots: [desk], session: { exposed: [desk] } });
`

// remindedSession runs the origin: told to remind, desk waits its hour.
func remindedSession(t *testing.T, n *arbortest.Node, app string) (string, int) {
	t.Helper()
	ses := n.Open(app, nil).Session
	sid := ses.ID
	desk := n.Say(sid, "desk", "remind me in an hour", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	n.Clock.Advance(time.Hour)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 2 })
	return sid, ses.Revision
}

func scnReplayAnHourLongTimer(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(reminderTimerApp)}})
	everyoneUses(n, app)
	sid, _ := remindedSession(t, n, app)
	result := probeTimers(t, n, app, "desk", "your reminder", 0, sid)
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	assert.Equal(t, 1.0, result["timers"], "%v", result)
	assert.Equal(t, 1.0, gradeOf(t, result), "the replay reached the reminder: %v", result)
}

// A candidate that sets no timer where the origin took one: the replay
// invents none, no timer fires, and the cell is graded.
func scnReplayACandidateWithNoTimer(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(reminderTimerApp)}})
	everyoneUses(n, app)
	sid, rev := remindedSession(t, n, app)
	n.Publish(fstest.MapFS{"app.ts": {Data: []byte(reminderNoTimerApp)}})
	result := probeTimers(t, n, app, "desk", "your reminder", rev+1, sid)
	assert.Nil(t, result["timers"], "no timer fired: %v", result)
	assert.Nil(t, result["advanced_ms"], "nothing to advance to: %v", result)
	assert.Equal(t, quality.UntilMet, result["until"], "at rest, graded: %v", result)
	assert.Equal(t, 0.0, gradeOf(t, result), "graded: the candidate never reminds: %v", result)
}

// approvalTimerApp's desk refunds only with an approval nobody gives: the
// approval times out after its hour (domain.DefaultApprovalTimeout).
const approvalTimerApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You refund things.' }).wake('chat').tool({
  name: 'refund',
  description: 'Refunds an order.',
  params: { type: 'object' },
  needsApproval: true,
  handler: () => ({ refunded: true }),
});

export default bundle({ app: 'refundtimeout', roots: [desk], session: { exposed: [desk] } });
`

func scnReplayAnApprovalTimeout(t *testing.T, boot booter) {
	n := boot(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, "refund") {
			return scripted.Text("not refunded: " + scripted.Last(req).OutputText())
		}
		return scripted.Calls(scripted.Call{Name: "refund", Args: map[string]any{}})
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(approvalTimerApp)}})
	everyoneUses(n, app)
	sid := n.Open(app, nil).Session.ID
	desk := n.Say(sid, "desk", "refund my order", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, desk, domain.OutboxCallWaiting)
	})
	n.Clock.Advance(domain.DefaultApprovalTimeout)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	require.True(t, strings.HasPrefix(arbortest.Replies(r, desk)[0], "not refunded"), "%v", arbortest.Replies(r, desk))

	result := probeTimers(t, n, app, "desk", "approval timed out", 0, sid, "tool:refund")
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	assert.Equal(t, 1.0, result["timers"], "%v", result)
	assert.Equal(t, 1.0, gradeOf(t, result), "the replay's approval timed out as the origin's did: %v", result)
}

// joinTimerApp's lead spawns a scout that never reports and joins it for
// an hour; the join's deadline answers.
const joinTimerApp = `import { actor, agent, bundle } from '@arbor/sdk';

const scout = actor('scout', { receive() {} });
const lead = agent('lead', { instructions: 'You lead the scout.' })
  .wake('chat')
  .subagents({ template: scout, when: 'a road to scout' });

export default bundle({ app: 'slowscout', roots: [lead], session: { exposed: [lead] } });
`

func scnReplayAJoinTimeout(t *testing.T, boot booter) {
	n := boot(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		switch {
		case scnCalls(req, "spawn") == 0:
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]string{"template": "scout", "name": "north", "task": "scout the north road"}})
		case scnCalls(req, "join") == 0:
			return scripted.Calls(scripted.Call{Name: "join", Args: map[string]any{"child_ids": []string{"north"}, "timeout_seconds": 3600}})
		}
		return scripted.Text("the scout is late")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(joinTimerApp)}})
	everyoneUses(n, app)
	sid := n.Open(app, nil).Session.ID
	lead := n.Say(sid, "lead", "scout the north road", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Entry == "message" && e.Kind == string(domain.KindWake) && e.ToAgent == lead && e.DeliverAt != nil {
				return true
			}
		}
		return false
	})
	n.WaitQuiet(sid)
	n.Clock.Advance(time.Hour)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, lead)) == 1 })

	result := probeTimers(t, n, app, "lead", "the scout is late", 0, sid)
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	assert.Equal(t, 1.0, result["timers"], "%v", result)
	assert.Equal(t, 1.0, gradeOf(t, result), "the replay's join timed out as the origin's did: %v", result)
}

// reminderAtApp is reminderTimerApp's candidate setting its reminder in
// the given delay.
func reminderAtApp(delay string) string {
	return strings.Replace(reminderTimerApp, "{ in: '1h' }", "{ in: '"+delay+"' }", 1)
}

// A candidate that sets its timer at half the origin's delay: it fires,
// earlier in the fork's time, and the cell reaches the reminder.
func scnReplayATimerAtHalfTheDelay(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(reminderTimerApp)}})
	everyoneUses(n, app)
	sid, rev := remindedSession(t, n, app)
	n.Publish(fstest.MapFS{"app.ts": {Data: []byte(reminderAtApp("30m"))}})
	result := probeTimers(t, n, app, "desk", "your reminder", rev+1, sid)
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	assert.Equal(t, 1.0, result["timers"], "%v", result)
	assert.Equal(t, float64((30 * time.Minute).Milliseconds()), result["advanced_ms"], "advanced to the half hour, no further: %v", result)
	assert.Equal(t, 1.0, gradeOf(t, result), "the reminder came, earlier: %v", result)
}

// A candidate that sets its timer at double the origin's delay: the
// origin's hour passes without it, so it never fires, and the cell is
// graded without the reminder.
func scnReplayATimerAtDoubleTheDelay(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(reminderTimerApp)}})
	everyoneUses(n, app)
	sid, rev := remindedSession(t, n, app)
	n.Publish(fstest.MapFS{"app.ts": {Data: []byte(reminderAtApp("2h"))}})
	result := probeTimers(t, n, app, "desk", "your reminder", rev+1, sid)
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	assert.Nil(t, result["timers"], "it did not fire in the origin's hour: %v", result)
	assert.Nil(t, result["advanced_ms"], "%v", result)
	assert.Equal(t, 0.0, gradeOf(t, result), "no reminder within the origin's time: %v", result)
}

// twoRemindersApp's desk, told to remind, sets two reminders, the second
// sent first and due later; it answers once both came, in the order they
// came.
const twoRemindersApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: { came: [] as string[] } })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) {
        ctx.send(ctx.self, 'remind', { n: 'second' }, { in: '40m' });
        ctx.send(ctx.self, 'remind', { n: 'first' }, { in: '20m' });
        ctx.emit('reply', { text: 'set' });
      } else if (m.type === 'remind') {
        // the fork's state is the origin's, which kept none
        ctx.state.came = [...(ctx.state.came ?? []), String((m.body as { n?: string } | null)?.n)];
        if (ctx.state.came.length === 2) ctx.emit('reply', { text: 'reminders ' + ctx.state.came.join(',') });
      }
    }
  });

export default bundle({ app: 'reminders', roots: [desk], session: { exposed: [desk] } });
`

// Two timers in one gap fire in due order: the one sent second and due
// first comes first, each in an advance of its own.
func scnReplayTwoTimersInOneGap(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(reminderTimerApp)}})
	everyoneUses(n, app)
	sid, rev := remindedSession(t, n, app)
	n.Publish(fstest.MapFS{"app.ts": {Data: []byte(twoRemindersApp)}})
	result := probeTimers(t, n, app, "desk", "reminders first,second", rev+1, sid)
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	assert.Equal(t, 2.0, result["timers"], "%v", result)
	assert.Equal(t, float64((40 * time.Minute).Milliseconds()), result["advanced_ms"], "%v", result)
	assert.Equal(t, 1.0, gradeOf(t, result), "both came, in due order: %v", result)
}
