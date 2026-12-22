package arbor_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/usecase"
)

// Resource modules on the real node (docs/2026-10-04-design-resource.md §1, §2): the
// counter module (moduletest) declared by a bundle, its tool called by a
// scripted agent, its method by a plain actor, its routes read as a granted
// participant and refused to others, and its lifecycle called when a session is
// forked and closed.

// moduleGet calls a module route over HTTP as caller (anonymous with an
// empty token) and returns the status and the body.
func moduleCall(t *testing.T, n *arbortest.Node, method, path, token string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+"/v1"+path, strings.NewReader(`{"by":5}`))
	require.NoError(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestAModuleReachesAppsThatDeclareIt(t *testing.T) {
	counter := moduletest.NewCounter()
	n := arbortest.Counting(t, counter, true)
	app := arbortest.PublishCounting(t, n)

	ops := n.Identity("ops", domain.AudienceEmployee)
	ses := n.OpenAs(ops, app, nil)
	sid := ses.Session.ID

	// the session pins what the module accepted and what each role may do
	p := domain.ParamsOf(ses.Session)
	assert.JSONEq(t, `{"start":1}`, string(p.Uses["counter"]))
	assert.Equal(t, map[string][]string{"gm": {"counter.*"}, "player": {"counter.read"}}, p.May)

	// the agent's model is offered the module's tools and reads its context; its call adds 2
	table := n.Say(sid, "table", "count", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, table)) > 0 })
	v, _ := counter.Value(sid)
	assert.Equal(t, int64(3), v, "start 1, the tool added 2")
	reqs := n.Model.Requests()
	require.NotEmpty(t, reqs)
	assert.True(t, scripted.Offers(reqs[0], "counter_add"), "the module's tool is offered")
	var tail []string
	for _, it := range reqs[0].Items {
		if b, err := json.Marshal(it); err == nil && strings.Contains(string(b), "Counter: 1") {
			tail = append(tail, "found")
		}
	}
	assert.NotEmpty(t, tail, "the module's context text is in the window")

	// a plain actor calls the module's method from its receive
	tally := n.Say(sid, "tally", "count", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, tally)) > 0 })
	assert.Equal(t, []string{`tally {"value":13}`}, arbortest.Replies(r, tally))

	// the edge: a granted participant reads, an ungranted one is refused, a write needs a write grant
	ana, bo := n.Identity("ana", "player"), n.Identity("bo", "player")
	_, err := arbortest.CallAs(ana.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player", Name: "Ana"})
	require.NoError(t, err)
	_, err = arbortest.CallAs(bo.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "watcher", Name: "Bo"})
	require.NoError(t, err)
	value := "/apps/" + app + "/m/counter/value?session=" + sid
	code, body := moduleCall(t, n, http.MethodGet, value, ana.Token)
	assert.Equal(t, http.StatusOK, code, body)
	assert.JSONEq(t, `{"session":"`+sid+`","value":13}`, body)
	code, body = moduleCall(t, n, http.MethodPost, "/apps/"+app+"/m/counter/add?session="+sid, ana.Token)
	assert.Equal(t, http.StatusForbidden, code, "a player may read, not write: %s", body)
	code, body = moduleCall(t, n, http.MethodGet, value, bo.Token)
	assert.Equal(t, http.StatusForbidden, code, "a watcher is granted nothing: %s", body)
	assert.Contains(t, body, `"auth.forbidden"`)
	code, body = moduleCall(t, n, http.MethodGet, value, "")
	assert.Equal(t, http.StatusUnauthorized, code, "anonymous: %s", body)
	stranger := n.Identity("cy", "player")
	code, _ = moduleCall(t, n, http.MethodGet, value, stranger.Token)
	assert.Equal(t, http.StatusForbidden, code, "no standing in the session")
	code, body = moduleCall(t, n, http.MethodPost, "/apps/"+app+"/m/counter/add?session="+sid, ops.Token)
	assert.Equal(t, http.StatusOK, code, "an operator may do every action: %s", body)
	code, body = moduleCall(t, n, http.MethodGet, "/apps/"+app+"/m/counter/items", ops.Token)
	assert.Equal(t, http.StatusOK, code, body)
	assert.JSONEq(t, `{"items":[{"session":"`+sid+`","value":18}]}`, body)
	code, _ = moduleCall(t, n, http.MethodGet, "/apps/"+app+"/m/counter/items", ana.Token)
	assert.Equal(t, http.StatusForbidden, code, "the app scope has no participants")
	code, _ = moduleCall(t, n, http.MethodGet, "/apps/"+app+"/m/counter/nothing", ops.Token)
	assert.Equal(t, http.StatusNotFound, code)
	code, _ = moduleCall(t, n, http.MethodDelete, "/apps/"+app+"/m/counter/items", ops.Token)
	assert.Equal(t, http.StatusMethodNotAllowed, code)
	code, _ = moduleCall(t, n, http.MethodGet, "/apps/"+app+"/m/memory/items", ops.Token)
	assert.Equal(t, http.StatusNotFound, code, "a module the node lacks")

	// a fork: the module decides what the fork sees (the counter copies)
	led := n.Ledger(sid)
	at := led.Entries[len(led.Entries)-1].Pos
	fork, err := arbortest.CallAs(ops.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do, usecase.ForkSessionCmd{At: at})
	require.NoError(t, err)
	assert.Equal(t, []string{"forked:" + sid + "@" + itoa64(at)}, counter.Calls(fork.Session.ID))
	fv, _ := counter.Value(fork.Session.ID)
	assert.Equal(t, int64(18), fv)

	// the close: a module error does not fail it; it is recorded and retried on the sweep
	counter.FailClosed(1000) // however often the node tells it, it fails until the sweep
	_, err = arbortest.Call0(ops.Context(n.Ctx), n.App.TerminateSession.Coord, sid, n.App.TerminateSession.Do)
	require.NoError(t, err)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			if e.Kind == domain.LedgerEventModuleFailed {
				return true
			}
		}
		return false
	})
	closed, err := arbortest.Call0(ops.Context(n.Ctx), n.App.GetSession.Coord, sid, n.App.GetSession.Do)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, closed.Session.Status, "the session closed whatever the module said")
	assert.Empty(t, counter.Calls(sid))
	counter.FailClosed(0)
	n.App.Node.Sweep()
	assert.Equal(t, []string{"closed"}, counter.Calls(sid), "the sweep made the call again")
}

func itoa64(n int64) string { b, _ := json.Marshal(n); return string(b) }

// A node that lacks a module a bundle declares refuses the publish, with a
// field detail naming it; an app that declares none publishes as before.
func TestANodeWithoutTheModuleRefusesThePublish(t *testing.T) {
	n := arbortest.New(t)
	src, err := usecase.CollectBundleSourcesFS(fstest.MapFS{"app.ts": {Data: []byte(arbortest.CountingApp)}}, "")
	require.NoError(t, err)
	_, err = n.App.Build.Do(domain.WithIdentity(n.Ctx, arbortest.Service), usecase.BuildCmd{Entry: src.Entry, Files: src.Files, Publish: true, Dev: true, Label: "latest"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	require.NotEmpty(t, domain.As(err).Details)
	assert.Equal(t, "uses.counter", domain.As(err).Details[0].Field)
	assert.Equal(t, "unknown_module", domain.As(err).Details[0].Code)
}

// A declaration the module refuses fails the publish under uses.<module>.
func TestAModuleRefusesADeclaration(t *testing.T) {
	n := arbortest.Counting(t, moduletest.NewCounter(), true)
	src, err := usecase.CollectBundleSourcesFS(fstest.MapFS{"app.ts": {Data: []byte(strings.Replace(arbortest.CountingApp, "{ start: 1 }", "{ start: -4 }", 1))}}, "")
	require.NoError(t, err)
	_, err = n.App.Build.Do(domain.WithIdentity(n.Ctx, arbortest.Service), usecase.BuildCmd{Entry: src.Entry, Files: src.Files, Publish: true, Dev: true, Label: "latest"})
	require.Error(t, err)
	assert.Equal(t, "uses.counter.start", domain.As(err).Details[0].Field)
}

// Two modules of one name fail the build of the node.
func TestDuplicateModulesFailTheBuild(t *testing.T) {
	_, err := arbor.New(context.Background(), arbor.Config{InMemory: true, Behavior: "echo"},
		arbor.WithModule(moduletest.NewCounter()), arbor.WithModule(moduletest.NewCounter()))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "two modules of one name")
}

// The node lists its modules in GET /v1/capabilities, and the app read the
// console uses (GET /v1/admin/apps) lists the ones an app declares, with
// their views.
func TestModulesAreAdvertised(t *testing.T) {
	n := arbortest.Counting(t, moduletest.NewCounter(), true)
	app := arbortest.PublishCounting(t, n)
	ops := n.Identity("ops", domain.AudienceEmployee)

	code, body := moduleCall(t, n, http.MethodGet, "/capabilities", "")
	require.Equal(t, http.StatusOK, code)
	var caps struct {
		Modules []domain.ModuleInfo `json:"modules"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &caps))
	// the counter beside the node's standard modules (artifacts, coding, connections, console, memory, outbound, quality, schedules)
	var names []string
	var counter domain.ModuleInfo
	for _, mi := range caps.Modules {
		names = append(names, mi.Name)
		if mi.Name == "counter" {
			counter = mi
		}
	}
	assert.Equal(t, []string{"artifacts", "coding", "connections", "console", "counter", "memory", "outbound", "quality", "schedules"}, names, "by name")
	assert.Equal(t, "/items", counter.Views[0].Route)

	code, body = moduleCall(t, n, http.MethodGet, "/admin/apps", ops.Token)
	require.Equal(t, http.StatusOK, code, body)
	var apps struct {
		Apps []struct {
			App     string `json:"app"`
			Modules []struct {
				Name     string              `json:"name"`
				Declared json.RawMessage     `json:"declared"`
				Known    bool                `json:"known"`
				Views    []domain.ModuleView `json:"views"`
			} `json:"modules"`
		} `json:"apps"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &apps))
	require.Len(t, apps.Apps, 1)
	assert.Equal(t, app, apps.Apps[0].App)
	require.Len(t, apps.Apps[0].Modules, 1)
	m := apps.Apps[0].Modules[0]
	assert.Equal(t, "counter", m.Name)
	assert.True(t, m.Known)
	assert.JSONEq(t, `{"start":1}`, string(m.Declared))
	assert.Equal(t, domain.ModuleViewList, m.Views[0].Kind)
}
