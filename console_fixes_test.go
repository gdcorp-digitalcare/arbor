package arbor_test

import (
	"encoding/json"
	"net/http"
	"runtime"
	"strconv"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The console views' fix pass (docs/console-handoff.md "Console views,
// the fix pass (2026-11-10)"), each against a whole node.

// heldViewSession is a session whose desk holds a refund on an approval,
// as the kernel writes it: the step that staged the hold carries the
// loop's approval_requested note and the call_waiting outbox row.
func heldViewSession(t *testing.T) (*arbortest.Node, arbortest.Caller, string, string, string) {
	t.Helper()
	n := heldEffectsNode(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(heldEffectsApp)}})
	n.PutSettings(domain.AppSettings{App: app,
		Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})},
	})
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminWrite)
	ses := n.Open(app, nil)
	sid, desk := ses.Session.ID, ses.Roots["desk"]
	n.Say(sid, "desk", "refund", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, desk, domain.OutboxCallWaiting)
	})
	n.WaitQuiet(sid)
	return n, ops, app, sid, desk
}

// heldStep is the session step whose write staged the hold of the
// session's one held call, counted from the ledger as the kernel wrote it.
func heldStep(t *testing.T, n *arbortest.Node, sid string) int64 {
	t.Helper()
	var steps, at int64
	for _, e := range n.WaitQuiet(sid).Entries {
		if e.Entry == domain.EntryStep {
			steps++
		}
		if e.Entry == "outbox" && e.Kind == domain.OutboxCallWaiting {
			at = steps
		}
	}
	require.Positive(t, at)
	return at
}

// Row 1: a held call's need on view/overview carries the step whose write
// staged the hold.
func TestAHeldCallsNeedCarriesItsStep(t *testing.T) {
	n, ops, app, sid, _ := heldViewSession(t)
	want := heldStep(t, n, sid)
	code, ov := getView(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/view/overview", ops.Token)
	require.Equal(t, http.StatusOK, code)
	var needs []usecase.SessionNeed
	require.NoError(t, json.Unmarshal(ov["needs_me"], &needs))
	require.Len(t, needs, 1)
	assert.Equal(t, "held", needs[0].Kind)
	assert.Equal(t, want, needs[0].SessionStep, "the step that staged the hold")
}

// Row 2: view/ledger and view/chat page from now backwards and stop at
// the session's start: no page's next leads past the first step to a page
// with nothing on it (next is absent at the end, as every list's is).
func TestTheJournalsPagesEndAtTheStart(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.say(t, s.desk, "again", s.ops)
	s.n.WaitAtRest(s.sid)
	for _, view := range []string{"ledger", "chat"} {
		q := "?limit=3"
		pages := 0
		for ; pages < 50; pages++ {
			code, v := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/"+view+q, s.ops.Token)
			require.Equal(t, http.StatusOK, code)
			raw, ok := v["next"]
			if !ok {
				break
			}
			var next usecase.LedgerNext
			require.NoError(t, json.Unmarshal(raw, &next))
			assert.Positive(t, next.BeforeStep, "%s page %d: a next with no step before it is past the end", view, pages)
			q = "?limit=3&before_step=" + strconv.FormatInt(next.BeforeStep, 10)
		}
		assert.Less(t, pages, 50, "%s ends", view)
	}
}

// Row 3: on view/ledger, the row whose call is held (not yet answered)
// carries an open held mark naming the call, as the step that staged the
// hold does; the actor's page counts the hold once.
func TestAStepWithAnOpenHeldCallIsMarkedHeld(t *testing.T) {
	n, ops, app, sid, desk := heldViewSession(t)
	code, v := getView(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/view/ledger", ops.Token)
	require.Equal(t, http.StatusOK, code)
	var rows []usecase.LedgerRow
	require.NoError(t, json.Unmarshal(v["rows"], &rows))
	called, staged := false, false
	for _, r := range rows {
		open := false
		for _, c := range r.Calls {
			if c.Tool == "refund" {
				called = true
				assert.Equal(t, "held", c.State)
				assert.True(t, c.Open)
				open = true
			}
		}
		marked := false
		for _, m := range r.Marks {
			if m.Kind == "held" {
				marked = true
				assert.True(t, m.Open, "step %d: the hold still waits", r.SessionStep)
				assert.NotEmpty(t, m.CallID, "step %d: the mark names the call", r.SessionStep)
				assert.Equal(t, domain.LedgerEventApprovalRequested, m.Detail)
			}
		}
		if open {
			assert.True(t, marked, "step %d: a row whose call is held says so", r.SessionStep)
			assert.Equal(t, "held", r.Kind)
		}
		if marked && !open {
			staged = true
		}
	}
	assert.True(t, called, "the row that called refund")
	assert.True(t, staged, "the step that staged the hold")

	code, av := getView(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/view/topology/actors/"+desk, ops.Token)
	require.Equal(t, http.StatusOK, code)
	var led usecase.ActorLedger
	require.NoError(t, json.Unmarshal(av["ledger"], &led))
	assert.Equal(t, 1, led.Held, "one held call, counted once")
}

// crashOnceApp is an actor whose first turn crashes after a recorded call
// (its turn_crashed row is the marker the node commits) and whose retry
// replies.
const crashOnceApp = `import { actor, bundle } from '@arbor/sdk';

const once = actor('once', { state: {} }).wake('chat').receive(async (ctx) => {
  let crashes = 0;
  for await (const e of ctx.ledger.back()) if (e.type === 'turn_crashed') crashes++;
  await ctx.call('one', async () => 'a');
  if (crashes === 0) throw new Error('the index is not loaded');
  ctx.emit('reply', { text: 'ok' });
});

export default bundle({ app: 'once', roots: [once], session: { exposed: [once] } });
`

// crashedDiagnostics is view/diagnostics of a session whose root crashed
// once and replied on its retry: the root's turns and the counts.
func crashedDiagnostics(t *testing.T) ([]usecase.DiagTurn, usecase.DiagCounts) {
	t.Helper()
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(crashOnceApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminWrite)
	sid := n.OpenAs(ops, app, nil).Session.ID
	root := n.Say(sid, "once", "go", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) == 1 })
	n.WaitQuiet(sid)

	// a quiet ledger is not yet a finished span: the replying turn's span
	// ends after its last commit, and a loaded runner read the view between
	// the two (CI, 2026-11-10). Wait on what the view is asked for: the
	// root's replying turn, ended.
	var mine []usecase.DiagTurn
	var counts usecase.DiagCounts
	n.WaitLedger(sid, func(usecase.ReadLedgerResult) bool {
		code, v := getView(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/view/diagnostics", ops.Token)
		require.Equal(t, http.StatusOK, code)
		var turns []usecase.DiagTurn
		require.NoError(t, json.Unmarshal(v["turns"], &turns))
		mine = mine[:0]
		ok := false
		for _, tr := range turns {
			if tr.Agent == root {
				mine = append(mine, tr)
				ok = ok || tr.Status == "ok"
			}
		}
		require.NoError(t, json.Unmarshal(v["counts"], &counts))
		return ok
	})
	return mine, counts
}

// Row 4: a turn that crashed reads its real status on view/diagnostics
// (the reason its turn_crashed row records, or its span's exit) and
// counts as failed; the turn that finished reads ok.
func TestACrashedTurnReadsItsStatusOnDiagnostics(t *testing.T) {
	turns, counts := crashedDiagnostics(t)
	statuses := map[string]int{}
	for _, tr := range turns {
		statuses[tr.Status]++
	}
	assert.Equal(t, 1, statuses[domain.TurnEndCrash], "the crashed turn: %v", statuses)
	assert.Positive(t, statuses["ok"], "the turn that replied")
	assert.Equal(t, 1, counts.FailedTurns)
}

// Row 13: a failed turn on view/diagnostics carries its error's words (its
// turn_crashed row's error, or its span's status message) and every turn
// this node ran its duration; a turn's spans carry their status message.
func TestAFailedTurnCarriesItsErrorAndDuration(t *testing.T) {
	turns, _ := crashedDiagnostics(t)
	require.NotEmpty(t, turns)
	crashed := 0
	for _, tr := range turns {
		require.NotNil(t, tr.DurationMS, "a turn this node ran has its duration")
		switch tr.Status {
		case domain.TurnEndCrash:
			crashed++
			assert.Contains(t, tr.Error, "the index is not loaded", "the crash's words")
		case usecase.TurnStatusOK:
			assert.Empty(t, tr.Error)
		}
	}
	assert.Equal(t, 1, crashed)
}

// Row 5: views/spend's models name the fleet's provider record the model
// config names (docs/2026-10-08-design-providers.md), the API kind beside it.
func TestTheSpendViewsModelsNameTheProviderRecord(t *testing.T) {
	n := arbortest.New(t)
	svc := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)
	_, err := n.App.PutProvider.Do(svc, "fleet", catalog.Provider{API: arbortest.ModelAPI, BaseURL: "http://scripted.invalid",
		Models: []catalog.ProviderModel{{ID: arbortest.ModelName, Offered: true}}})
	require.NoError(t, err)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(inboxApp)}})
	n.PutSettings(domain.AppSettings{App: app, Model: &domain.ModelConfig{Provider: "fleet", Model: arbortest.ModelName},
		Roles: map[string][]domain.Admit{"employee": {domain.AdmitAudience(domain.AudienceEmployee)}}})
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSessionsReadAll, domain.ScopeAdminWrite)
	sid := n.OpenAs(ops, app, nil).Session.ID
	n.Say(sid, "desk", "hello", ops)
	n.WaitQuiet(sid)

	code, v := getView(t, n, "/v1/admin/views/spend?window=24h", ops.Token)
	require.Equal(t, http.StatusOK, code)
	var models []usecase.SpendModel
	require.NoError(t, json.Unmarshal(v["models"], &models))
	require.NotEmpty(t, models)
	for _, m := range models {
		assert.Equal(t, "fleet", m.Provider, "the provider record, not the API kind")
		assert.Equal(t, arbortest.ModelAPI, m.API)
		assert.Equal(t, arbortest.ModelName, m.Model)
	}
}

// nullPaths is every path in a decoded JSON body whose value is null.
func nullPaths(v any, path string, out *[]string) {
	switch x := v.(type) {
	case nil:
		*out = append(*out, path)
	case map[string]any:
		for k, y := range x {
			nullPaths(y, path+"."+k, out)
		}
	case []any:
		for _, y := range x {
			nullPaths(y, path+"[]", out)
		}
	}
}

// Row 7: the third pass's views on a whole node send no null where a list
// belongs (a nil list is [] on the wire, as an empty one is); the only
// nulls are a value that is not there (a log entry's before on the
// ingress's first, a capability sheet's revision on a draft-free app).
func TestTheViewsSendNoNullForAList(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.n.WaitAtRest(s.sid)
	allowed := map[string]bool{".ingresses[].log[].before": true, ".capabilities.revision": true}
	for _, p := range []string{"/v1/apps/" + s.app + "/sessions/" + s.sid + "/view/ledger", "/v1/apps/" + s.app + "/sessions/" + s.sid + "/view/chat", "/v1/apps/" + s.app + "/sessions/" + s.sid + "/view/diagnostics",
		"/v1/apps/" + s.app + "/sessions/" + s.sid + "/view/topology/actors/desk", "/v1/apps/" + s.app + "/sessions/" + s.sid + "/view/quality", "/v1/admin/apps/inbox/view/sessions", "/v1/admin/views/apps",
		"/v1/admin/views/nodes", "/v1/admin/views/spend", "/v1/admin/views/settings", "/v1/admin/apps/inbox/view/deployments", "/v1/admin/apps/inbox/view/spend",
		"/v1/admin/apps/inbox/view/revisions", "/v1/admin/apps/inbox/view/compare?a=1&b=1", "/v1/admin/apps/inbox/view/settings"} {
		code, body := getView(t, s.n, p, s.ops.Token)
		require.Equal(t, http.StatusOK, code, p)
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		var v any
		require.NoError(t, json.Unmarshal(raw, &v))
		var nulls []string
		nullPaths(v, "", &nulls)
		for _, n := range nulls {
			assert.True(t, allowed[n], "%s: null at %s", p, n)
		}
	}
	code, cmp := getView(t, s.n, "/v1/admin/apps/inbox/view/compare?a=1&b=1", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `[]`, string(cmp["files"]), "one release: no file differs, and the list is there")
}

// Row 9: the catalog views and the quality module's views carry the
// environment's name as env, as every other view does; none without one.
func TestTheCatalogAndQualityViewsCarryTheEnvironment(t *testing.T) {
	s := inboxNode(t, arbortest.WithArborOptions(arbor.WithEnvironmentName("staging")))
	paths := []string{"/view/configuration", "/view/drift", "/view/capabilities", "/view/releases",
		"/view/quality", "/view/quality/evals", "/view/quality/monitors", "/view/quality/probes", "/view/quality/experiments", "/view/quality/benchmarks"}
	for _, p := range paths {
		code, v := getView(t, s.n, "/v1/admin/apps/inbox"+p, s.ops.Token)
		require.Equal(t, http.StatusOK, code, p)
		assert.JSONEq(t, `"staging"`, string(v["env"]), p)
	}
	_, rel := getView(t, s.n, "/v1/admin/apps/inbox/view/releases", s.ops.Token)
	var rows []struct {
		Version string `json:"version"`
	}
	require.NoError(t, json.Unmarshal(rel["releases"], &rows))
	require.NotEmpty(t, rows)
	code, tree := getView(t, s.n, "/v1/admin/apps/inbox/view/release-tree?release="+rows[0].Version, s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `"staging"`, string(tree["env"]))

	plain := inboxNode(t)
	for _, p := range []string{"/view/configuration", "/view/quality"} {
		_, v := getView(t, plain.n, "/v1/admin/apps/inbox"+p, plain.ops.Token)
		assert.NotContains(t, v, "env", p)
	}
}

// Row 10: view/ledger/{step}, the step's drawer in one call: the
// view/ledger row, what it consumed and sent with their payloads, its
// calls with their arguments and results, its model calls (model,
// provider, tokens, cost, latency), its state's hash and whether it
// changed, its notes and what it recorded; a step past the session's is
// not found, and a participant without ledger.read is refused.
func TestTheStepView(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	s.n.WaitAtRest(s.sid)
	code, v := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var rows []usecase.LedgerRow
	require.NoError(t, json.Unmarshal(v["rows"], &rows))
	var said usecase.LedgerRow
	for _, r := range rows {
		for _, c := range r.Consumed {
			if c.Kind == "user_msg" {
				said = r
			}
		}
	}
	require.NotZero(t, said.SessionStep, "the desk's step that consumed hello")

	code, sv := getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger/"+strconv.FormatInt(said.SessionStep, 10), s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var step usecase.SessionStepView
	raw, _ := json.Marshal(sv)
	require.NoError(t, json.Unmarshal(raw, &step))
	assert.Equal(t, said, step.Row, "the ledger's row")
	require.NotEmpty(t, step.Consumed)
	assert.Equal(t, "hello", gjsonText(t, step.Consumed[0].Payload), "what it consumed, whole")
	require.NotEmpty(t, step.Model, "the model call")
	assert.Equal(t, arbortest.ModelName, step.Model[0].Model)
	assert.Equal(t, arbortest.ModelAPI, step.Model[0].API)
	assert.NotNil(t, step.Model[0].Tokens)
	if step.Model[0].Exchange != "" {
		assert.NotNil(t, step.Model[0].LatencyMS, "the exchange's latency")
		assert.NotEmpty(t, step.Model[0].Purpose)
	}
	assert.NotEmpty(t, step.Recorded)
	assert.Contains(t, sv, "state")

	code, _ = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger/999", s.ops.Token)
	assert.Equal(t, http.StatusNotFound, code)
	code, _ = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger/x", s.ops.Token)
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = getView(t, s.n, "/v1/apps/"+s.app+"/sessions/"+s.sid+"/view/ledger/1", s.ana.Token)
	assert.Equal(t, http.StatusForbidden, code)
}

// A held call's step on view/ledger/{step}: the call with its arguments,
// held and open, its result not yet there.
func TestTheStepViewOfAHeldCall(t *testing.T) {
	n, ops, app, sid, _ := heldViewSession(t)
	code, v := getView(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/view/ledger", ops.Token)
	require.Equal(t, http.StatusOK, code)
	var rows []usecase.LedgerRow
	require.NoError(t, json.Unmarshal(v["rows"], &rows))
	var at int64
	for _, r := range rows {
		for _, c := range r.Calls {
			if c.Tool == "refund" {
				at = r.SessionStep
			}
		}
	}
	require.NotZero(t, at)
	code, sv := getView(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/view/ledger/"+strconv.FormatInt(at, 10), ops.Token)
	require.Equal(t, http.StatusOK, code)
	var calls []usecase.StepCall
	require.NoError(t, json.Unmarshal(sv["calls"], &calls))
	require.Len(t, calls, 1)
	assert.Equal(t, "refund", calls[0].Tool)
	assert.Equal(t, "held", calls[0].State)
	assert.JSONEq(t, `{}`, string(calls[0].Arguments))
	assert.Empty(t, calls[0].Result, "no result while it is held")
}

// gjsonText is a payload's text.
func gjsonText(t *testing.T, p json.RawMessage) string {
	t.Helper()
	var x struct {
		Text string `json:"text"`
	}
	require.NoError(t, json.Unmarshal(p, &x))
	return x.Text
}

// Row 14: a fork's row on the app's view/sessions carries its fork point
// as a step of its origin (forked_from.step), as the session read does; a
// closed row its outcome.
func TestTheSessionsRowsCarryTheForkStep(t *testing.T) {
	s := inboxNode(t)
	s.say(t, s.desk, "hello", s.ops)
	led := s.n.WaitAtRest(s.sid)
	at := led.Entries[len(led.Entries)-1].Pos
	steps := 0
	for _, e := range led.Entries {
		if e.Entry == domain.EntryStep {
			steps++
		}
	}
	fork, err := arbortest.CallAs(s.ops.Context(s.n.Ctx), s.n.App.ForkSession.Coord, s.sid, "", s.n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at, Replay: true})
	require.NoError(t, err)
	code, v := getView(t, s.n, "/v1/admin/apps/inbox/view/sessions?replays=true&id="+fork.Session.ID, s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var rows []struct {
		ID         string `json:"id"`
		ForkedFrom *struct {
			Session string `json:"session"`
			At      int64  `json:"at"`
			Step    int    `json:"step"`
		} `json:"forked_from"`
	}
	require.NoError(t, json.Unmarshal(v["rows"], &rows))
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].ForkedFrom)
	assert.Equal(t, s.sid, rows[0].ForkedFrom.Session)
	assert.Equal(t, steps, rows[0].ForkedFrom.Step, "the origin's steps at the fork point")
}

// Row 15: views/nodes carries the node's resident memory: its peak on
// every Unix (max_rss_bytes, getrusage), and the resident set now where
// the platform reads it (rss_bytes, Linux).
func TestTheNodesViewCarriesTheResidentMemory(t *testing.T) {
	s := inboxNode(t)
	s.n.Kick()
	s.n.ReflectNow() // the row is the node's reflection
	code, v := getView(t, s.n, "/v1/admin/views/nodes", s.ops.Token)
	require.Equal(t, http.StatusOK, code)
	var nodes []usecase.EnvNodesRow
	require.NoError(t, json.Unmarshal(v["nodes"], &nodes))
	require.NotEmpty(t, nodes)
	if runtime.GOOS != "windows" {
		assert.Greater(t, nodes[0].Process.MaxRSSBytes, int64(1<<20), "the peak resident set, in bytes")
	}
	if runtime.GOOS == "linux" {
		assert.Positive(t, nodes[0].Process.RSSBytes)
	}
}
