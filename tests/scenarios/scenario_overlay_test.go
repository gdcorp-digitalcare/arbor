package scenarios_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// supportDeskApp is the overlay scenario's app (docs/2026-10-23-design-overlay.md §1, §3.6):
// one agent, support, whose instructions are the declared prompt support
// (shipped as a file) and which loads the bundle tool transfer_to_human.
const supportDeskApp = `import { agent, bundle, fromPrompt } from '@arbor/sdk';

const support = agent('support', { instructions: fromPrompt('support') })
  .wake('chat')
  .tool({
    name: 'transfer_to_human',
    description: 'Transfers the conversation.',
    params: { type: 'object', properties: { reason: { type: 'string' } } },
    handler: () => ({ transferred: true }),
  });

export default bundle({ app: 'desk', roots: [support], session: { exposed: [support] } });
`

// The scenario's texts: the store's versions of support (v1 the one
// stable names when r12 is published, v2 where it moves mid-run, v3 where
// it moves afterwards), the winner's inline text, and the tool variant's
// description.
const (
	deskV1         = "You are the support desk. Answer the customer."
	deskV2         = "You are the support desk, second edition."
	deskV3         = "You are the support desk, third edition."
	deskWinner     = "You are the support desk. When the customer asks for a person, hand them to a person with transfer_to_human."
	deskToolText   = "Hand the conversation to a person whenever the customer asks for one."
	deskCheapModel = "cheap-1"
	deskSmartModel = "claude-sonnet-4-5"
)

// deskModel is the scripted model: under the winner's instructions it
// calls transfer_to_human and then says a person is coming; under any
// other it answers by itself, the transfer that did not fire.
func deskModel(req model.Request) scripted.Reply {
	switch {
	case scripted.CalledSinceUser(req, "transfer_to_human"):
		return scripted.Text("A person will be with you shortly.")
	case strings.Contains(req.Instructions, "hand them to a person"):
		return scripted.Calls(scripted.Call{Name: "transfer_to_human", Args: map[string]any{"reason": "asked for a person"}})
	}
	return scripted.Text("I can help you with that here.")
}

// The overlay program end to end (docs/2026-10-23-design-overlay.md §3.6, the
// owner's story): a support agent on a cheap model does not fire
// transfer_to_human when it should. The operator publishes r12 with
// arbor settings set, its prompt.support pointing at store:support@stable
// (v1), its model and its tool text tuned. An eval, transfers, checks that
// support's turn recorded the call. An experiment over r12 deciding by it
// has three candidates, each one key (arbor quality experiment add and
// candidate add --set): the model, the prompt's text inline, the tool's
// description. Two sessions of r12 where the transfer did not fire are
// harvested by hand into its cases (POST …/cases). A run of the
// experiment (arbor quality experiment run --space with those three keys,
// ranked by transfers, replays kept, one cell at a time) resolves stable
// once at its start; stable moves to v2 while its first cell asks the
// model, and no cell pins v2: the run's resolutions name v1 for the base
// and the two candidates that point, none for the inline text. The prompt
// candidate wins; promoted from latest (arbor quality experiment conclude
// --promote) its base_diff is empty, the draft's review shows
// prompt.support's one change, and the publish is r13, whose session pins
// the winner's text, model and tool definition as the winning replay ran
// them. A second experiment's promote, of the tool's key, from latest
// answers base_moved with the diff naming prompt.support (r12 pointed, r13
// holds the text); discarded, a third's, of the model's key from tested,
// stages r12's document plus its overlay over r13, so the review reverts
// prompt.support to the pointer, and its publish r14 runs the pointer. A bad --from is refused. Afterwards stable moves to v3: a
// new session of r12 runs v3, a new session of r13 still the winner's
// text, and the run's cells and resolutions still v1. It runs on every
// store (scenarios()) as OverlayStory.
func scnOverlayStory(t *testing.T, boot booter) {
	var armed, moved atomic.Bool
	var node atomic.Pointer[arbortest.Node]
	var mu sync.Mutex
	asked := map[string]int{} // model names asked during the run
	offered := map[string]int{}
	n := boot(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if armed.Load() {
			mu.Lock()
			asked[req.Model]++
			for _, tl := range req.Tools {
				if tl.Name == "transfer_to_human" {
					offered[tl.Description]++
				}
			}
			mu.Unlock()
			if nn := node.Load(); nn != nil && !moved.Load() && strings.Contains(req.Instructions, deskV1) {
				ctx := arbortest.Caller{Identity: arbortest.Service}.Context(nn.Ctx)
				if _, err := nn.App.TagPrompt.Do(ctx, usecase.TagPromptCmd{App: "desk", ID: "support", Tag: "stable", Version: 2}); err == nil {
					moved.Store(true)
				}
			}
		}
		return deskModel(req)
	}))
	node.Store(n)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(supportDeskApp)}, "prompts/support.md": {Data: []byte("You are the support desk (the file).")}})
	require.Equal(t, "desk", app)
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeAdminWrite, domain.ScopeSettingsWrite,
		domain.ScopeSessionsCreate, domain.ScopeSessionsReadAll)

	// the operator's routes and commands
	call := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			require.NoError(t, err)
			rd = bytes.NewReader(raw)
		}
		req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+path, rd)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+ops.Token)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		var out map[string]any
		raw, _ := io.ReadAll(res.Body)
		if len(raw) > 0 {
			require.NoError(t, json.Unmarshal(raw, &out), string(raw))
		}
		return res.StatusCode, out
	}
	admin := func(method, path string, body any, want int) map[string]any {
		t.Helper()
		code, out := call(method, "/v1/admin/apps/"+app+path, body)
		require.Equal(t, want, code, "%s %s: %v", method, path, out)
		return out
	}
	t.Setenv("HOME", t.TempDir())
	project := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(project, "arbor.yaml"), []byte("name: desk\n"), 0o644))
	t.Chdir(project)
	arbor := func(args ...string) (string, string, error) {
		t.Helper()
		root := cli.NewRoot()
		var out, errOut bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&errOut)
		root.SetArgs(append([]string{"--server", n.URL(), "--token", ops.Token}, args...))
		err := root.ExecuteContext(n.Ctx)
		return out.String(), errOut.String(), err
	}
	must := func(args ...string) string {
		t.Helper()
		out, errOut, err := arbor(args...)
		require.NoError(t, err, "arbor %s\nstdout: %s\nstderr: %s", strings.Join(args, " "), out, errOut)
		return out
	}
	latest := func() int {
		t.Helper()
		return arbortest.LatestOf(t, n, app)
	}
	pinOf := func(s domain.Session) domain.PinnedPrompt {
		t.Helper()
		pin, found, ambiguous := domain.ParamsOf(s).PromptByID("support")
		require.True(t, found && !ambiguous, "support is pinned once: %+v", domain.ParamsOf(s).Prompts)
		return pin
	}

	// ---- r12: prompt.support points at the store's stable tag ----
	out := admin(http.MethodPut, "/prompts/support", map[string]any{"text": deskV1}, http.StatusOK)
	require.Equal(t, float64(1), out["version"], "%v", out)
	admin(http.MethodPut, "/prompts/support/tags/stable", map[string]any{"version": 1}, http.StatusOK)
	for i, text := range []string{deskV2, deskV3} {
		out := admin(http.MethodPut, "/prompts/support", map[string]any{"text": text}, http.StatusOK)
		require.Equal(t, float64(i+2), out["version"], "%v", out)
	}
	staged := must("settings", "set", "prompt.support=store:support@stable", "actor.support.model.model="+deskCheapModel,
		"tool.transfer_to_human.description=Moves the conversation to a person.", "--env", "test")
	assert.Contains(t, staged, `prompt.support: unset → "store:support@stable"`, "the review by key")
	assert.Contains(t, staged, `actor.support.model.model: unset → "`+deskCheapModel+`"`)
	must("settings", "set", "prompt.support=store:support@stable", "--env", "test", "--note", "r12")
	published := must("draft", "publish", "--env", "test")
	r12 := latest()
	assert.Contains(t, published, "revision "+itoa(r12)+" (bundle desk@")
	assert.Equal(t, "store:support@stable\n", must("settings", "get", "prompt.support", "--env", "test"))

	// ---- the eval, and the experiment over r12: one candidate per key ----
	must("quality", "eval", "set", "transfers", "--app", app, "--matcher", `{"when":{"message_arrived":{"kind":"user_msg","root":"support"}}}`,
		"--check", `{"slot":"recorded","call":"transfer_to_human"}`)
	winnerText, err := json.Marshal(map[string]any{"text": deskWinner})
	require.NoError(t, err)
	// experiment is an experiment over r12 deciding by transfers, its
	// candidates the keys set, one each (c1, c2, ...)
	experiment := func(sets ...string) string {
		t.Helper()
		var x struct {
			ID string `json:"id"`
		}
		out := must("quality", "experiment", "add", "--app", app, "--question", "does the transfer fire?", "--base", itoa(r12),
			"--eval", "transfers", "--objective", "transfers=1", "--set", sets[0], "--json")
		require.NoError(t, json.Unmarshal([]byte(out), &x), out)
		for _, set := range sets[1:] {
			must("quality", "experiment", "candidate", "add", x.ID, "--app", app, "--set", set)
		}
		return x.ID
	}
	xid := experiment("actor.support.model.model="+deskSmartModel, "prompt.support="+string(winnerText), "tool.transfer_to_human.description="+deskToolText)
	smart, prompt, tool := "c1", "c2", "c3"
	code, x := call(http.MethodGet, "/v1/apps/"+app+"/m/quality/experiments/"+xid, nil)
	require.Equal(t, http.StatusOK, code, "%v", x)
	assert.EqualValues(t, r12, x["base"])
	for i, key := range []string{"actor.support.model.model", "prompt.support", "tool.transfer_to_human.description"} {
		o := x["candidates"].([]any)[i].(map[string]any)["overlay"].(map[string]any)
		assert.Len(t, o, 1, "%v", o)
		assert.Contains(t, o, key, "the candidate is the key it was set with")
	}

	// ---- the sessions where the transfer did not fire, harvested by hand ----
	svc := arbortest.Caller{Identity: arbortest.Service}
	for _, said := range []string{"I want to talk to a person.", "Get me a human, please."} {
		s := n.Open(app, nil).Session
		require.Equal(t, r12, s.Revision)
		assert.Equal(t, domain.PinnedPrompt{Text: deskV1, From: "store:support@stable", Version: 1}, pinOf(s), "r12 resolves stable at creation")
		msg := n.Say(s.ID, "support", said, svc)
		r := n.WaitLedger(s.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, msg)) == 1 })
		n.WaitQuiet(s.ID)
		var at int64
		for _, e := range r.Entries {
			if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) {
				at = e.Pos
			}
		}
		require.NotZero(t, at)
		code, c := call(http.MethodPost, "/v1/apps/"+app+"/m/quality/cases", map[string]any{"experiment": xid, "name": said,
			"origin": map[string]any{"session": s.ID, "at": at}, "until": map[string]any{"kind": "reply"}})
		require.Equal(t, http.StatusCreated, code, "%v", c)
		assert.Equal(t, nil, c["holdout"], "tuning")
	}

	// ---- the run: a space of the three keys, resolved once at its start ----
	space := []string{"actor.support.model.model", "prompt.support", "tool.transfer_to_human.description"}
	armed.Store(true)
	ran, runErr, err := arbor("quality", "experiment", "run", xid, "--app", app, "--space", strings.Join(space, ","), "--keep", "--parallel", "1", "--poll", "5ms", "--json")
	armed.Store(false)
	require.NoError(t, err, "a grade never fails a run: %s\n%s", ran, runErr)
	require.True(t, moved.Load(), "stable moved while the run's first cell asked the model")
	var run struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(ran), &run), ran)
	code, got := call(http.MethodGet, "/v1/apps/"+app+"/m/quality/experiments/"+xid+"/runs/"+run.ID, nil)
	require.Equal(t, http.StatusOK, code, "%v", got)
	assert.Equal(t, "done", got["status"])
	assert.Equal(t, []any{space[0], space[1], space[2]}, got["space"], "the run's space")
	resolution := func(arm string) any {
		return got["resolutions"].(map[string]any)[quality.ResolutionKey(arm, "support")]
	}
	for _, arm := range []string{quality.BaseArm, smart, tool} {
		assert.Equal(t, map[string]any{"text": deskV1, "from": "store:support@stable", "version": float64(1)}, resolution(arm),
			"the pointer resolved once, at the run's start (%s)", arm)
	}
	assert.Nil(t, resolution(prompt), "an inline text resolves nothing")
	summary := got["summary"].(map[string]any)
	assert.Equal(t, got["resolutions"], summary["resolutions"], "the summary shows the resolutions")
	for _, row := range summary["arms"].([]any) {
		a := row.(map[string]any)
		mean := a["evals"].([]any)[0].(map[string]any)["mean"]
		if a["arm"] == prompt {
			assert.Equal(t, 1.0, mean, "the prompt's text fires the transfer in both cases")
		} else {
			assert.Equal(t, 0.0, mean, "%s does not", a["arm"])
		}
	}
	assert.Equal(t, prompt, summary["ranked"].([]any)[0], "the prompt candidate wins: %v", summary["ranked"])
	mu.Lock()
	assert.Positive(t, asked[deskSmartModel], "the smart candidate's cells asked its model: %v", asked)
	assert.Positive(t, asked[deskCheapModel], "the others asked r12's: %v", asked)
	assert.Positive(t, offered[deskToolText], "the tool candidate's cells were offered its description: %v", offered)
	mu.Unlock()

	replays := arbortest.ReplaysOf(t, n, run.ID)
	require.Len(t, replays, 8, "two cases by the base and three candidates, kept")
	var winner domain.Session
	cells := map[string]domain.PinnedPrompt{}
	for _, tr := range replays {
		require.Equal(t, r12, tr.Revision, "every cell on the experiment's base")
		arm := tr.Labels[quality.LabelArm]
		cells[tr.ID] = pinOf(tr)
		if arm == prompt {
			winner = tr
			assert.Equal(t, domain.PinnedPrompt{Text: deskWinner, From: domain.PromptFromText}, pinOf(tr))
			continue
		}
		assert.Equal(t, domain.PinnedPrompt{Text: deskV1, From: "store:support@stable", Version: 1}, pinOf(tr),
			"a tag moved mid-run changes no cell (%s)", arm)
	}
	require.NotEmpty(t, winner.ID)

	// ---- the winner promoted from latest, reviewed, published as r13 ----
	promoted, promoteErr, err := arbor("quality", "experiment", "conclude", xid, "--promote", prompt, "--app", app)
	require.NoError(t, err, "%s\n%s", promoted, promoteErr)
	assert.Contains(t, promoted, "staged into the draft: review it (arbor draft review), then publish it\n")
	assert.NotContains(t, promoted, "base moved", "nothing moved: no base_diff row")
	assert.Empty(t, promoteErr, "no base_moved")
	draft := admin(http.MethodGet, "/draft", nil, http.StatusOK)
	assert.Contains(t, draft["note"], "experiment "+xid+", candidate "+prompt+", ranked 1 of 4 in run "+run.ID)
	review := admin(http.MethodGet, "/draft/review", nil, http.StatusOK)
	assert.Equal(t, map[string]any{"prompt.support": []any{"store:support@stable", map[string]any{"text": deskWinner}}}, changesOf(review),
		"the candidate's one key, verbatim")
	assert.Empty(t, review["blocks"])
	r13 := int(admin(http.MethodPost, "/draft/publish", map[string]any{}, http.StatusCreated)["revision"].(map[string]any)["number"].(float64))
	require.Equal(t, r13, latest())
	s13 := n.OpenAt(app, r13, "support", nil).Session
	assert.Equal(t, pinOf(winner), pinOf(s13), "the winner's text as its replay ran it")
	assert.Equal(t, domain.ParamsOf(winner).Models["support"], domain.ParamsOf(s13).Models["support"], "and its model")
	assert.Equal(t, deskCheapModel, domain.ParamsOf(s13).Models["support"].Model)
	assert.Equal(t, domain.ParamsOf(winner).ToolDefs["transfer_to_human"], domain.ParamsOf(s13).ToolDefs["transfer_to_human"], "and its tool definition")
	assert.Equal(t, "Moves the conversation to a person.", domain.ParamsOf(s13).ToolDefs["transfer_to_human"].Description)
	_, _, err = arbor("quality", "experiment", "conclude", xid, "--promote", tool, "--app", app)
	assert.True(t, domain.HasCode(err, quality.CodeExperimentConcluded), "an experiment concludes once: %v", err)

	// ---- a second experiment's promote, over a base that moved: base_moved with the diff ----
	// ran is an experiment over r12 of one candidate, run once over a case
	// kept from the first (a copy).
	ran2 := func(set string) string {
		t.Helper()
		id := experiment(set)
		code, cs := call(http.MethodGet, "/v1/apps/"+app+"/m/quality/experiments/"+xid+"/cases", nil)
		require.Equal(t, http.StatusOK, code, "%v", cs)
		code, kept := call(http.MethodPost, "/v1/apps/"+app+"/m/quality/cases/"+cs["items"].([]any)[0].(map[string]any)["id"].(string)+"/keep", map[string]any{"experiment": id})
		require.Equal(t, http.StatusCreated, code, "%v", kept)
		must("quality", "experiment", "run", id, "--app", app, "--poll", "5ms")
		return id
	}
	pointer, err := json.Marshal("store:support@stable")
	require.NoError(t, err)
	diffRow := "  base moved: prompt.support is " + string(pointer) + " tested, " + string(winnerText) + " now\n"
	toolX := ran2("tool.transfer_to_human.description=" + deskToolText)
	second, secondErr, err := arbor("quality", "experiment", "conclude", toolX, "--promote", "c1", "--app", app)
	require.NoError(t, err, "%s\n%s", second, secondErr)
	assert.Contains(t, second, diffRow, "tested on r12, staged over r13")
	assert.Contains(t, secondErr, "warning base_moved: the candidate was tested on r"+itoa(r12)+" and the draft stands over r"+itoa(r13))
	assert.Equal(t, map[string]any{"tool.transfer_to_human.description": []any{"Moves the conversation to a person.", deskToolText}},
		changesOf(admin(http.MethodGet, "/draft/review", nil, http.StatusOK)), "from latest: the overlay over r13, nothing reverted")
	admin(http.MethodDelete, "/draft", nil, http.StatusOK)

	// ---- from tested reverts it; a bad --from is refused ----
	smartX := ran2("actor.support.model.model=" + deskSmartModel)
	_, _, err = arbor("quality", "experiment", "conclude", smartX, "--promote", "c1", "--app", app, "--from", "newest")
	require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Equal(t, "from", domain.As(err).Details[0].Field)
	third, thirdErr, err := arbor("quality", "experiment", "conclude", smartX, "--promote", "c1", "--app", app, "--from", "tested")
	require.NoError(t, err, "%s\n%s", third, thirdErr)
	assert.Contains(t, third, diffRow, "the same diff either way")
	assert.Contains(t, thirdErr, "warning base_moved")
	assert.Equal(t, map[string]any{
		"prompt.support":            []any{map[string]any{"text": deskWinner}, "store:support@stable"},
		"actor.support.model.model": []any{deskCheapModel, deskSmartModel},
	}, changesOf(admin(http.MethodGet, "/draft/review", nil, http.StatusOK)), "r12's document plus the overlay: the revert is a change the operator sees")
	r14 := int(admin(http.MethodPost, "/draft/publish", map[string]any{}, http.StatusCreated)["revision"].(map[string]any)["number"].(float64))
	s14 := n.OpenAt(app, r14, "support", nil).Session
	assert.Equal(t, domain.PinnedPrompt{Text: deskV2, From: "store:support@stable", Version: 2}, pinOf(s14), "the pointer, resolved at creation")
	assert.Equal(t, deskSmartModel, domain.ParamsOf(s14).Models["support"].Model)

	// ---- a tag moved afterwards: new sessions of r12, never the run's cells nor r13 ----
	admin(http.MethodPut, "/prompts/support/tags/stable", map[string]any{"version": 3}, http.StatusOK)
	assert.Equal(t, domain.PinnedPrompt{Text: deskV3, From: "store:support@stable", Version: 3}, pinOf(n.OpenAt(app, r12, "support", nil).Session),
		"a new session of r12 follows the tag")
	assert.Equal(t, pinOf(winner), pinOf(n.OpenAt(app, r13, "support", nil).Session), "r13 holds the winner's text")
	for _, tr := range arbortest.ReplaysOf(t, n, run.ID) {
		assert.Equal(t, cells[tr.ID], pinOf(tr), "a cell's pin is its record")
	}
	code, again := call(http.MethodGet, "/v1/apps/"+app+"/m/quality/runs/"+run.ID, nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, got["resolutions"], again["resolutions"], "the run's resolutions are what it started with")
}

// changesOf is a draft review's configuration changes, by key: [from, to].
func changesOf(review map[string]any) map[string]any {
	out := map[string]any{}
	for _, c := range review["changes"].([]any) {
		ch := c.(map[string]any)
		if ch["kind"] != "configuration" {
			continue
		}
		out[ch["path"].(string)] = []any{ch["from"], ch["to"]}
	}
	return out
}
