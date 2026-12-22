package arbor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The served bodies of the views (testdata/views): the bodies of the routes
// the console reads for the views that render kernel data (the session
// page, the ledger, a participant's outbox, the memory notes, the
// artifacts, the costs and the session list), read from a real node, the
// record of the shapes the server sends today. The console's mapper tests
// may read them as they read cli/testdata/activity.
// With ARBOR_WRITE_FIXTURES=1 the test writes them; otherwise it fails when
// what the server sends drifted from what is committed.
const fixturesDir = "testdata/views"

// A table that narrates (a tool call, notes, a handout, a scout it spawns
// and joins) and a plain actor beside it, one row per role, that
// keeps state, records a call, replies to everyone and whispers to each
// participant alone. The actor is instanced so its row is made when a
// player first addresses it: no two roots ever take a turn at once, and the
// ledger's order is the same on every run.
const fixturesAppTS = `import { actor, agent, bundle, isMessage } from '@arbor/sdk';

const scout = agent('scout', { instructions: 'You scout one place and report what you saw in one line.' });

const table = agent('table', { instructions: 'You narrate the hall for the table.' })
  .wake('chat')
  .participants(['gm', 'player'])
  .artifacts(['handout'], { write: ['handout'] })
  .subagents({ template: scout, when: 'a place to look at before the players walk in' })
  .tool({
    name: 'note',
    description: 'Note something behind the screen.',
    params: { type: 'object', properties: { text: { type: 'string' } }, required: ['text'] },
    handler: (args, ctx) => {
      ctx.event('fixtures.noted', { text: String(args['text'] ?? '') });
      return { ok: true };
    },
  });

const whisperer = actor('whisperer', {
  async receive(ctx, batch) {
    for (const m of batch) {
      if (!isMessage(m, 'user_msg')) continue;
      ctx.state.heard = ((ctx.state.heard as number | undefined) ?? 0) + 1;
      await ctx.call('lookup', async () => ({ found: 'a loose flagstone' }));
      ctx.emit('reply', { text: 'heard by all' });
      for (const p of ctx.participants) ctx.emit('whisper', { text: 'psst, ' + (p.name ?? p.id) + ': the flagstone' }, { for: p.id });
    }
  },
}).wake('chat').participants(['player']).instance('role');

export default bundle({
  app: 'fixtures',
  roots: [table, whisperer],
  session: { roles: { gm: { max: 1, principal: true }, player: { max: 4 } }, exposed: [table, whisperer] },
  uses: {
    artifacts: { kinds: { handout: { description: 'a handout: a map, a letter' } } },
    memory: { notes: { house: { across: 'app', description: 'the standing guidance' } } },
  },
});
`

// A till whose charge tool asks again after a crash (annotations
// interrupted: ask): the call is in flight when the node dies, so the
// resume holds it as an interrupted approval (domain.HeldCall.Interrupted),
// what the needs lists say (console ask S21). A second app, published after
// the first app's bodies are read, so those bodies do not move with it.
const fixturesTillTS = `import { agent, bundle } from '@arbor/sdk';

const till = agent('till', { instructions: 'You take payments at the till.' }).wake('chat').labels({ name: 'string' }).tool({
  name: 'charge',
  description: 'Charge the card on file.',
  params: { type: 'object', properties: { amount: { type: 'number' } }, required: ['amount'] },
  annotations: { interrupted: 'ask' },
  handler: (args) => ({ charged: Number(args['amount'] ?? 0) }),
});

export default bundle({ app: 'till', roots: [till], session: { exposed: [till] } });
`

// prefixRef is a case row's prefix file as served.
var prefixRef = regexp.MustCompile(`"prefix":"[0-9a-f]{64}"`)

// fixtureCallMicros is what the pricer charges each model call: a figure a
// vitest can multiply.
const fixtureCallMicros = 1234

func TestWebFixtures(t *testing.T) {
	start := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	usage := domain.Usage{Input: 120, Output: 30}
	// Each model call takes a second of the injected clock, so what a call
	// commits lands after what woke it, as on a node whose clock runs (with
	// the clock still, a turn's every row would share one instant).
	// The scout's model call waits for its parent's turn to end (the spawn
	// and the join committed), so the two never commit at once.
	var n *arbortest.Node
	var sid, table string
	coord := memory.NewCoordinationStore()
	n = arbortest.New(t,
		arbortest.WithStart(start),
		arbortest.WithArborOptions(arbor.WithPricer(price.Func(func(context.Context, price.Request) (domain.Cost, error) {
			return domain.Priced(fixtureCallMicros, "fixtures", ""), nil
		})), arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if isScout(req) {
				// the table's fifth turn asks for the scout: the boot,
				// one per join, the hall, then this one
				awaitFinal(n, sid, table, 5)
			}
			if !isScout(req) && strings.Contains(scripted.LastUserText(req), "scout") && toolCalls(req, "spawn") > 0 {
				// The table's call after the spawn waits for the scout's
				// request to have arrived (the scout held above until this
				// turn ends). The two turns run at once, and without this
				// the scout's turn read the clock before or after this
				// call's Advance as the scheduler chose (its exchange's
				// instant and latency moved). The call ids follow the order
				// the calls are answered, not the order they raced in
				// (model/scripted numbers a call when it answers it): a
				// loaded runner once had the scout ask first and drifted
				// the join's id to call-7-1.
				awaitRequest(n, isScout)
			}
			n.Clock.Advance(time.Second)
			r := fixtureReply(req)
			r.Usage = usage
			return r
		}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(fixturesAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService)}, "player": []domain.Admit{domain.AdmitAudience("player")}},
		AppWideSettings: domain.AppWideSettings{Budget: &domain.BudgetConfig{SessionMicros: 2_000_000}}})

	ana, bo := n.Identity("ana", "player"), n.Identity("bo", "player")
	ops := n.Identity("ops", domain.AudienceEmployee)
	opened := n.Open(app, nil)
	sid, table = opened.Session.ID, opened.Roots["table"]
	settle(n, sid)
	for _, p := range []struct {
		who  arbortest.Caller
		name string
	}{{ana, "Ana"}, {bo, "Bo"}} {
		n.Clock.Advance(time.Second)
		_, err := arbortest.CallAs(p.who.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player", Name: p.name})
		require.NoError(t, err)
		settle(n, sid)
	}

	// One thing at a time, so the ids and the instants come out the same on
	// every run: the table's turn, the whisperer's, then the scout's errand.
	// (the table has answered each join in a turn of its own by now: settle
	// waited for it, so a join is never merged into the next message's turn
	// on one machine and answered alone on another)
	said := len(arbortest.Replies(n.Ledger(sid), table))
	n.Clock.Advance(time.Second)
	n.Say(sid, "table", "we enter the hall", ana)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, table)) == said+1 })
	settle(n, sid)
	n.Clock.Advance(time.Second)
	whisperer := n.Say(sid, "whisperer", "anything odd here?", bo)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return strings.Count(arbortest.Dump(r), "the flagstone") >= 2 })
	settle(n, sid)
	n.Clock.Advance(time.Second)
	n.Say(sid, "table", "send a scout to the north door", ana)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, table)) == said+2 })
	settle(n, sid)

	q := "?session=" + sid
	reads := []struct{ name, path, token string }{
		{"session.operator", "/apps/" + app + "/sessions/" + sid, ops.Token},
		{"session.ana", "/apps/" + app + "/sessions/" + sid, ana.Token},
		{"ledger.operator", "/apps/" + app + "/sessions/" + sid + "/ledger?limit=1000", ops.Token},
		{"outbox.operator", "/apps/" + app + "/sessions/" + sid + "/outbox?after=0&limit=1000", ops.Token},
		{"outbox.ana", "/apps/" + app + "/sessions/" + sid + "/outbox?after=0&limit=1000", ana.Token},
		{"outbox.bo", "/apps/" + app + "/sessions/" + sid + "/outbox?after=0&limit=1000", bo.Token},
		{"costs.operator", "/apps/" + app + "/sessions/" + sid + "/costs", ops.Token},
		{"sessions.operator", "/sessions?limit=200&app=" + app, ops.Token},
		{"view.sessions.operator", "/admin/apps/" + app + "/view/sessions", ops.Token},
		{"notes.session", "/apps/" + app + "/m/memory/notes" + q, ops.Token},
		{"notes.app", "/apps/" + app + "/m/memory/notes", ops.Token},
		{"artifacts.session", "/apps/" + app + "/m/artifacts/items" + q, ops.Token},
		{"apps.operator", "/admin/apps", ops.Token},
	}
	got := map[string][]byte{}
	for _, rd := range reads {
		code, body := arbortest.HTTPGet(t, n, "/v1"+rd.path, rd.token)
		require.Equal(t, http.StatusOK, code, "%s %s: %s", rd.name, rd.path, body)
		var out bytes.Buffer
		require.NoError(t, json.Indent(&out, []byte(strings.TrimSpace(body)), "", "  "), rd.name)
		out.WriteByte('\n')
		got[rd.name+".json"] = out.Bytes()
	}
	// view/ledger read forward (S17) from the end of the table's join's
	// write: the scout's turn and the table's answer are new, the join's row
	// is sent again with its result.
	{
		code, body := arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/view/ledger?limit=1000", ops.Token)
		require.Equal(t, http.StatusOK, code, body)
		var page usecase.SessionLedgerView
		require.NoError(t, json.Unmarshal([]byte(body), &page))
		var at int64
		for _, r := range page.Rows {
			for _, c := range r.Calls {
				if c.Tool == "join" {
					at = r.ForkAt
				}
			}
		}
		require.NotZero(t, at, "the table's join is on the page")
		require.NotNil(t, page.Newer)
		// the page's cursor's state: the state the page was served with
		path := fmt.Sprintf("/v1/apps/%s/sessions/%s/view/ledger?after=%d&state=%s", app, sid, at, page.Newer.State)
		code, body = arbortest.HTTPGet(t, n, path, ops.Token)
		require.Equal(t, http.StatusOK, code, "%s: %s", path, body)
		var fwd usecase.SessionLedgerView
		require.NoError(t, json.Unmarshal([]byte(body), &fwd))
		require.NotNil(t, fwd.Newer)
		require.NotEmpty(t, fwd.Rows)
		require.LessOrEqual(t, fwd.Rows[0].Pos, at, "the join's row is sent again")
		require.Greater(t, fwd.Rows[len(fwd.Rows)-1].Pos, at, "with the rows past it")
		var out bytes.Buffer
		require.NoError(t, json.Indent(&out, []byte(strings.TrimSpace(body)), "", "  "))
		out.WriteByte('\n')
		got["view.ledger.after.operator.json"] = out.Bytes()
	}
	// view/activity read forward (S17) from the same position, the end of
	// the table's join's write: the activities with a row past it, whole
	// (the table's, which the join's answer grew, and the scout's), and
	// the position to read on from.
	{
		code, body := arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/view/ledger?limit=1000", ops.Token)
		require.Equal(t, http.StatusOK, code, body)
		var page usecase.SessionLedgerView
		require.NoError(t, json.Unmarshal([]byte(body), &page))
		var at int64
		for _, r := range page.Rows {
			for _, c := range r.Calls {
				if c.Tool == "join" {
					at = r.ForkAt
				}
			}
		}
		require.NotZero(t, at, "the table's join is on the page")
		require.NotNil(t, page.Newer)
		path := fmt.Sprintf("/v1/apps/%s/sessions/%s/view/activity?after=%d&state=%s", app, sid, at, page.Newer.State)
		code, body = arbortest.HTTPGet(t, n, path, ops.Token)
		require.Equal(t, http.StatusOK, code, "%s: %s", path, body)
		var fwd usecase.SessionActivityView
		require.NoError(t, json.Unmarshal([]byte(body), &fwd))
		require.NotNil(t, fwd.Newer)
		require.NotEmpty(t, fwd.Activities)
		require.Less(t, len(fwd.Activities), fwd.Total.Activities, "an activity with nothing past it is not sent")
		var out bytes.Buffer
		require.NoError(t, json.Indent(&out, []byte(strings.TrimSpace(body)), "", "  "))
		out.WriteByte('\n')
		got["view.activity.after.operator.json"] = out.Bytes()
		// the same read counted (S19): no rows, the cursor as it is
		path = path + "&count=true"
		code, body = arbortest.HTTPGet(t, n, path, ops.Token)
		require.Equal(t, http.StatusOK, code, "%s: %s", path, body)
		var counted usecase.SessionActivityCount
		require.NoError(t, json.Unmarshal([]byte(body), &counted))
		require.Equal(t, len(fwd.Activities), counted.Count.Activities)
		require.Equal(t, fwd.Newer, counted.Newer)
		var cout bytes.Buffer
		require.NoError(t, json.Indent(&cout, []byte(strings.TrimSpace(body)), "", "  "))
		cout.WriteByte('\n')
		got["view.activity.count.operator.json"] = cout.Bytes()
	}
	// view/ledger around a step (S16): a small page in the middle, both
	// cursors present
	{
		path := "/v1/apps/" + app + "/sessions/" + sid + "/view/ledger?around_step=10&limit=4"
		code, body := arbortest.HTTPGet(t, n, path, ops.Token)
		require.Equal(t, http.StatusOK, code, "%s: %s", path, body)
		var page usecase.SessionLedgerView
		require.NoError(t, json.Unmarshal([]byte(body), &page))
		require.NotNil(t, page.Next, "steps before the page")
		require.True(t, page.Newer != nil && page.Newer.More, "steps after the page")
		var out bytes.Buffer
		require.NoError(t, json.Indent(&out, []byte(strings.TrimSpace(body)), "", "  "))
		out.WriteByte('\n')
		got["view.ledger.around.operator.json"] = out.Bytes()
	}
	// The till's charge, in flight when the node dies (the step that would
	// journal its result never commits), held at the resume as an
	// interrupted approval: the bodies that list it.
	till := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(fixturesTillTS)}})
	n.PutSettings(domain.AppSettings{App: till, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}}})
	// opened with a name label, so the bodies that name the session (the
	// needs-me items, the costliest sessions on the app's spend) carry it
	tillOpened, err := n.App.CreateSession.Do(arbortest.ServiceCaller.Context(n.Ctx), usecase.CreateSessionCmd{App: till, Labels: map[string]string{usecase.LabelName: "the coffee"}})
	require.NoError(t, err)
	tillSID, tillRoot := tillOpened.Session.ID, tillOpened.Roots["till"]
	settle(n, tillSID)
	crashed := false
	coord.FailCommitWhen(func(c domain.StepCommit) bool {
		if crashed || c.AgentID != tillRoot || !bytes.Contains(c.Out.Recorded, []byte(`function_call_result`)) {
			return false
		}
		crashed = true
		return true
	}, errors.New("the node died here"))
	n.Clock.Advance(time.Second)
	n.Say(tillSID, "till", "charge 12 for the coffee", arbortest.ServiceCaller)
	n.WaitLedger(tillSID, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, tillRoot, domain.OutboxCallWaiting)
	})
	settle(n, tillSID)
	// views/apps' head is the nodes' reflections: read it once this node
	// has reflected at the clock's now, so it says the same on every run.
	awaitReflection(t, n)
	for _, rd := range []struct{ name, path string }{
		{"view.overview.interrupted.operator", "/apps/" + till + "/sessions/" + tillSID + "/view/overview"},
		{"view.actor.interrupted.operator", "/apps/" + till + "/sessions/" + tillSID + "/view/topology/actors/till"},
		{"view.app.overview.interrupted.operator", "/admin/apps/" + till + "/view/overview"},
		{"views.apps.interrupted.operator", "/admin/views/apps?app=" + till},
		{"views.home.interrupted.operator", "/admin/views/home"},
		{"view.app.spend.interrupted.operator", "/admin/apps/" + till + "/view/spend"},
		{"streams.operator", "/admin/sessions/" + tillSID + "/streams"},
	} {
		code, body := arbortest.HTTPGet(t, n, "/v1"+rd.path, ops.Token)
		require.Equal(t, http.StatusOK, code, "%s %s: %s", rd.name, rd.path, body)
		var out bytes.Buffer
		require.NoError(t, json.Indent(&out, []byte(strings.TrimSpace(body)), "", "  "), rd.name)
		out.WriteByte('\n')
		got[rd.name+".json"] = out.Bytes()
	}
	for _, name := range []string{"view.overview.interrupted.operator.json", "view.actor.interrupted.operator.json", "view.app.overview.interrupted.operator.json", "views.apps.interrupted.operator.json", "views.home.interrupted.operator.json"} {
		require.Contains(t, string(got[name]), `"interrupted": true`, "%s lists the interrupted call", name)
	}
	for _, name := range []string{"view.app.overview.interrupted.operator.json", "views.apps.interrupted.operator.json", "views.home.interrupted.operator.json", "view.app.spend.interrupted.operator.json"} {
		require.Contains(t, string(got[name]), `"value": "the coffee"`, "%s carries the session's name label", name)
	}
	require.Contains(t, string(got["views.home.interrupted.operator.json"]), `"needs_me_sessions": 1`)
	require.Contains(t, string(got["views.apps.interrupted.operator.json"]), `"sessions": 1`)

	// The cases pages (console ask Q1): a checks-only eval of the
	// whisperer's turn (its reply heard by all) graded on demand, a benchmark
	// with a case cut at that grade's slice (its original's grade kept) and
	// a fresh one beside it, then an experiment holding a copy of the first;
	// read last, so nothing above moves with them.
	quality := func(method, path string, body any, want int) map[string]any {
		t.Helper()
		code, out := qualityCall(t, n, app, method, path, ops.Token, body)
		require.Equal(t, want, code, "%s %s: %v", method, path, out)
		return out
	}
	quality(http.MethodPut, "/evals/looks", map[string]any{
		"matcher": map[string]any{"when": map[string]any{"message_arrived": map[string]any{"kind": "user_msg", "root": "whisperer"}}},
		"checks":  []any{map[string]any{"slot": "sent", "kind": "reply", "match": "heard"}}}, http.StatusOK)
	graded := quality(http.MethodPost, "/grades", map[string]any{"eval": "looks", "session": sid}, http.StatusOK)["items"].([]any)
	require.Len(t, graded, 1, "the whisperer's one turn")
	quality(http.MethodPut, "/benchmarks/hall", map[string]any{}, http.StatusOK)
	kept := quality(http.MethodPost, "/cases", map[string]any{"benchmark": "hall", "name": "the flagstone",
		"origin": map[string]any{"session": sid}, "slice": graded[0].(map[string]any)["slice"]}, http.StatusCreated)
	quality(http.MethodPost, "/cases", map[string]any{"benchmark": "hall", "name": "a fresh start",
		"feed": map[string]any{"items": []any{map[string]any{"text": "hello"}}}}, http.StatusCreated)
	x := quality(http.MethodPost, "/experiments", map[string]any{"question": "does the whisperer still look?",
		"evals": []any{"looks"}, "cases": []any{kept["id"]}}, http.StatusCreated)
	for _, rd := range []struct{ name, path string }{
		{"view.quality.benchmark.operator", "/admin/apps/" + app + "/view/quality/benchmarks/hall"},
		{"view.quality.experiment.cases.operator", "/admin/apps/" + app + "/view/quality/experiments/" + x["id"].(string) + "/cases"},
	} {
		code, body := arbortest.HTTPGet(t, n, "/v1"+rd.path, ops.Token)
		require.Equal(t, http.StatusOK, code, "%s %s: %s", rd.name, rd.path, body)
		// The prefix file's SHA-256 moves from run to run: an archive cut
		// twice from one session is not byte-identical (docs/tasks.md, the
		// P2 row on reproducible archives), so the one field is zeroed
		// here, its shape kept; everything else is as served.
		require.Regexp(t, prefixRef, body, rd.name)
		body = prefixRef.ReplaceAllString(body, `"prefix":"`+strings.Repeat("0", 64)+`"`)
		var out bytes.Buffer
		require.NoError(t, json.Indent(&out, []byte(strings.TrimSpace(body)), "", "  "), rd.name)
		out.WriteByte('\n')
		got[rd.name+".json"] = out.Bytes()
	}
	require.Contains(t, string(got["view.quality.benchmark.operator.json"]), `"passed": true`, "the kept case's grade passed")

	// A boot-only tunable put for the fleet: the node runs its boot value
	// until it restarts, so views/attention lists the drift (console ask
	// E2). Read last, so no body above moves with the put.
	_, err = n.App.SetConfig.Do(ops.Context(n.Ctx), domain.TunableLeaseTTL, "45s")
	require.NoError(t, err)
	n.Clock.Advance(time.Second)
	awaitReflection(t, n)
	code, body := arbortest.HTTPGet(t, n, "/v1/admin/views/attention", ops.Token)
	require.Equal(t, http.StatusOK, code, "views/attention: %s", body)
	var att bytes.Buffer
	require.NoError(t, json.Indent(&att, []byte(strings.TrimSpace(body)), "", "  "))
	att.WriteByte('\n')
	got["views.attention.drift.operator.json"] = att.Bytes()
	require.Contains(t, att.String(), `"kind": "tunable_drift"`)

	// the ids the vitests name, so a test reads "the whisperer" and not an id
	ids, _ := json.MarshalIndent(map[string]string{"session": sid, "table": table, "whisperer": whisperer, "app": app,
		"till_app": till, "till_session": tillSID, "till": tillRoot, "experiment": x["id"].(string)}, "", "  ")
	got["ids.json"] = append(ids, '\n')

	for name, b := range got {
		require.NotContains(t, string(b), "eyJ", "%s carries a token", name)
		require.NotContains(t, string(b), "arbortest-secret", "%s carries the node's secret", name)
	}

	if os.Getenv("ARBOR_WRITE_FIXTURES") == "1" {
		require.NoError(t, os.MkdirAll(fixturesDir, 0o755))
		for name, b := range got {
			require.NoError(t, os.WriteFile(filepath.Join(fixturesDir, name), b, 0o644))
		}
		return
	}
	var drifted []string
	for name, b := range got {
		was, err := os.ReadFile(filepath.Join(fixturesDir, name))
		if err != nil {
			drifted = append(drifted, name+": "+err.Error())
		} else if !bytes.Equal(was, b) {
			drifted = append(drifted, name+": "+firstDiff(was, b))
		}
	}
	sort.Strings(drifted)
	require.Empty(t, drifted, "fixtures drifted from the server: rerun with ARBOR_WRITE_FIXTURES=1")
}

// fixtureReply is the model's script: the table notes, remembers and
// writes a handout, then narrates; asked for a scout, it spawns one and
// joins it, and answers with the report; the scout reports.
func fixtureReply(req model.Request) scripted.Reply {
	if strings.HasPrefix(req.Instructions, "You take payments") {
		if !scripted.CalledSinceUser(req, "charge") {
			return scripted.Calls(scripted.Call{Name: "charge", Args: map[string]any{"amount": 12}})
		}
		return scripted.Text("Charged.")
	}
	if isScout(req) {
		return scripted.Text("Report: two guards at the north door.")
	}
	last := scripted.LastUserText(req)
	switch {
	case strings.Contains(last, "Report:"):
		return scripted.Text("The scout is back: two guards hold the north door.")
	case strings.Contains(last, "scout"):
		switch {
		case toolCalls(req, "spawn") == 0:
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]string{"template": "scout", "name": "north-door", "task": "Look at the north door."}})
		case !scripted.CalledSinceUser(req, "join"):
			return scripted.Calls(scripted.Call{Name: "join", Args: map[string]any{"child_ids": []string{"north-door"}}})
		}
		return scripted.Text("(waiting)")
	case strings.Contains(last, "hall"):
		if !scripted.CalledSinceUser(req, "note") {
			return scripted.Calls(
				scripted.Call{Name: "note", Args: map[string]any{"text": "the duke is late"}},
				scripted.Call{Name: "remember", Args: map[string]any{"key": "house", "text": "Describe rooms in two sentences."}},
				scripted.Call{Name: "remember", Args: map[string]any{"key": "clue", "text": "The players noticed the cold hearth."}},
				scripted.Call{Name: "artifact_write", Args: map[string]any{"kind": "handout", "name": "hall-map", "content": "A map of the hall: two doors, one hearth."}},
			)
		}
		return scripted.Text("The hall is quiet; a map lies on the table.")
	}
	return scripted.Text("ok")
}

// firstDiff is the first line where the committed fixture and the server's
// body part.
func firstDiff(was, got []byte) string {
	a, b := strings.Split(string(was), "\n"), strings.Split(string(got), "\n")
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y string
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return fmt.Sprintf("line %d: committed %q, server %q", i+1, strings.TrimSpace(x), strings.TrimSpace(y))
		}
	}
	return "equal"
}

func isScout(req model.Request) bool { return strings.HasPrefix(req.Instructions, "You scout") }

// awaitFinal holds a model call (on the node's goroutine, so it never fails
// the test itself: a timeout lets the call through and the drift check
// says what moved) until the agent's turn at epoch has committed its final
// step.
func awaitFinal(n *arbortest.Node, sid, agentID string, epoch int64) {
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		for _, st := range n.Ledger(sid).Steps {
			if st.AgentID == agentID && st.Epoch == epoch && st.Final {
				return
			}
		}
		select {
		case <-tick.C:
		case <-n.Ctx.Done():
			return
		}
	}
}

// awaitRequest holds a model call, as awaitFinal does, until the model has
// been asked a request that matches.
func awaitRequest(n *arbortest.Node, match func(model.Request) bool) {
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		for _, r := range n.Model.Requests() {
			if match(r) {
				return
			}
		}
		select {
		case <-tick.C:
		case <-n.Ctx.Done():
			return
		}
	}
}

// awaitReflection has the node write its reflection at the clock's now
// (Node.ReflectNow: the reflect loop is ticked by nothing else).
func awaitReflection(t *testing.T, n *arbortest.Node) {
	t.Helper()
	n.ReflectNow()
	nodes, err := n.App.ListNodes.Do(n.Ctx)
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	require.True(t, nodes[0].Seen.Equal(n.Clock.Now()), "the node reflected at %s, not %s", nodes[0].Seen, n.Clock.Now())
}

// toolCalls is how many calls to tool the request's history holds.
func toolCalls(req model.Request, tool string) int {
	c := 0
	for _, it := range req.Items {
		if it.Kind() == domain.ItemFunctionCall && it.Name == tool {
			c++
		}
	}
	return c
}

// settle waits until the session has nothing left to do (a condition, not
// a pause: on a slow machine "nothing moved for a few reads" was true
// before the boot turn had started, and the next join landed ahead of it).
func settle(n *arbortest.Node, sid string) {
	n.T.Helper()
	n.WaitQuiet(sid)
}
