package arbor_test

import (
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/usecase"
)

// Intercepts on the real node (model.md §2.12 "Intercepts"): a fresh replay
// opened with a table whose rows answer a module's method a plain actor
// calls (stub per call, then a fault the code catches), its agent's model
// (a stub that calls the module's tool) and the module's tool (a stub);
// the module itself is never reached, and the session records the table.

const interceptedApp = `import { actor, agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'Count when asked.' }).wake('chat');

const tally = actor('tally').wake('chat').receive(async (ctx, batch) => {
  for (const m of batch) {
    if (m.type !== 'user_msg') continue;
    try {
      const r = await ctx.use('counter').call('add', { by: 10 });
      ctx.emit('reply', { text: 'tally ' + JSON.stringify(r) });
    } catch (e: any) {
      ctx.emit('reply', { text: 'failed ' + (e.code ?? e.message) });
    }
  }
});

export default bundle({ app: 'counting', roots: [table, tally], session: { exposed: [table, tally] }, uses: { counter: { start: 1 } } });
`

func TestAReplaysInterceptsAnswerItsModuleMethodsModelAndTools(t *testing.T) {
	counter := moduletest.NewCounter()
	n := arbortest.Counting(t, counter, true)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(interceptedApp)}})
	everyone := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	svc := arbortest.Caller{Identity: arbortest.Service}
	seed := int64(5)
	rows := []domain.Intercept{
		{Cutpoint: "module:counter.add", Mode: "stub", Values: []json.RawMessage{json.RawMessage(`{"value":100}`), json.RawMessage(`{"value":200}`)}},
		{Cutpoint: "model", Mode: "stub", Values: []json.RawMessage{json.RawMessage(`{"calls":[{"name":"counter_add","arguments":{"by":2}}]}`), json.RawMessage(`"counted"`)}},
		{Cutpoint: "tool:counter_add", Mode: "stub", Values: []json.RawMessage{json.RawMessage(`{"value":42}`)}},
	}
	res, err := n.App.CreateSession.Do(ops.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Kind: domain.SessionReplay, Intercepts: rows, Seed: &seed, Scenario: "a busy day"})
	require.NoError(t, err)
	sid := res.Session.ID
	assert.Equal(t, domain.Intercepts(rows), domain.InterceptsOf(res.Session.Params), "params.intercepts")
	got, ok := domain.SeedOf(res.Session.Params)
	require.True(t, ok)
	assert.Equal(t, seed, got)
	assert.Equal(t, "a busy day", domain.ScenarioOf(res.Session.Params))

	asked := len(n.Model.Requests())
	table := n.Say(sid, "table", "count", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, table)) > 0 })
	assert.Equal(t, []string{"counted"}, arbortest.Replies(r, table), "the stubbed model's reply")
	assert.Equal(t, asked, len(n.Model.Requests()), "no model was asked")

	tally := n.Say(sid, "tally", "one", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) == 1 })
	n.Say(sid, "tally", "two", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) == 2 })
	n.Say(sid, "tally", "three", svc)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) == 3 })
	assert.Equal(t, []string{`tally {"value":100}`, `tally {"value":200}`, `tally {"value":200}`}, arbortest.Replies(r, tally),
		"the stub's values per call, across turns, the last repeated")
	v, _ := counter.Value(sid)
	assert.Less(t, v, int64(11), "the module was never reached")

	// a fault on the method: the module's unavailable, which the code catches
	res, err = n.App.CreateSession.Do(ops.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Kind: domain.SessionReplay,
		Intercepts: []domain.Intercept{{Cutpoint: "module:counter.add", Mode: "fault", Every: 2}}})
	require.NoError(t, err)
	sid = res.Session.ID
	tally = n.Say(sid, "tally", "one", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) == 1 })
	n.Say(sid, "tally", "two", svc)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) == 2 })
	assert.Equal(t, []string{`tally {"value":11}`, "failed unavailable.module: the module is unavailable"}, arbortest.Replies(r, tally), "every second call fails")

	// a live session takes a table only on a --dev node; a recorded row
	// needs a fork
	_, err = n.App.CreateSession.Do(ops.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Kind: domain.SessionReplay,
		Intercepts: []domain.Intercept{{Cutpoint: "model", Mode: "recorded"}}})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidIntercepts), "%v", err)
	_, err = n.App.CreateSession.Do(ops.Context(n.Ctx), usecase.CreateSessionCmd{App: app,
		Params: json.RawMessage(`{"intercepts":[]}`)})
	assert.True(t, domain.HasCode(err, "req.invalid"), "the table is the open's field, never a param: %v", err)
}
