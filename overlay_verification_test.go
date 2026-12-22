package arbor_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/usecase"
)

// The overlay program's verification pass (docs/2026-10-24-report-overlay-verification.md,
// task V0 of docs/2026-10-23-design-overlay.md §9): the rows of §4, each a test
// against the code. V0's red tests were kept under the build tag
// overlay_red until O2 turned the root package's green and moved them
// here (the CLI's B7, moved by O3 to cli/overlay_verification_test.go).

// overlayNode is a node of the variants app (front reads fromPrompt('style'),
// shipped as "Be warm.", and loads the bundle tool lookup) on a model that
// answers "noted" and records every request it is asked, with the app's
// role map put as revision 1's configuration (the revision
// the node's latest label names after the put).
func overlayNode(t *testing.T) (n *arbortest.Node, app string, asked func() []model.Request) {
	t.Helper()
	var mu sync.Mutex
	var reqs []model.Request
	n = arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
		return scripted.Text("noted")
	}))
	app = n.Publish(fstest.MapFS{"app.ts": {Data: []byte(variantsApp)}, "prompts/style.md": {Data: []byte("Be warm.")}})
	n.PutSettings(overlayBaseSettings(app))
	return n, app, func() []model.Request {
		mu.Lock()
		defer mu.Unlock()
		return append([]model.Request(nil), reqs...)
	}
}

// overlayBaseSettings is the variants app's configuration with nothing
// tuned: service and employees in the role user.
func overlayBaseSettings(app string) domain.AppSettings {
	return domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}}
}

// storePrompt writes text as the next version of app's prompt id and points
// tag at it, as the service identity; the version written.
func storePrompt(t *testing.T, n *arbortest.Node, app, id, tag, text string) int {
	t.Helper()
	ctx := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)
	put, err := n.App.PutPrompt.Do(ctx, usecase.PutPromptCmd{App: app, ID: id, Text: text})
	require.NoError(t, err)
	_, err = n.App.TagPrompt.Do(ctx, usecase.TagPromptCmd{App: app, ID: id, Tag: tag, Version: put.Prompt.Version})
	require.NoError(t, err)
	return put.Prompt.Version
}

// openReplayAt opens a fresh replay of app on revision rev through front with
// the overlay, as the quality host does (qualityHost.Open), as the service.
func openReplayAt(t *testing.T, n *arbortest.Node, app string, rev int, o domain.Overlay) domain.Session {
	t.Helper()
	ctx := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)
	res, err := n.App.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: app, Revision: rev, Root: "front", Kind: domain.SessionReplay, Overlay: o})
	require.NoError(t, err)
	return res.Session
}

// firstModelRequest says hi to the session's front and answers the first model
// request its turn made, of the requests asked after the ones before.
func firstModelRequest(t *testing.T, n *arbortest.Node, sid string, asked func() []model.Request) model.Request {
	t.Helper()
	before := len(asked())
	svc := arbortest.Caller{Identity: arbortest.Service}
	front := n.Say(sid, "front", "hi", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	all := asked()
	require.Greater(t, len(all), before, "the turn asked the model")
	return all[before]
}

// stylePin is the pin the session's front reads for the declared prompt
// style (its instructions are fromPrompt('style'), a file declaration,
// which a settings override may redirect: SessionParams.PinnedFor).
func stylePin(t *testing.T, s domain.Session) domain.PinnedPrompt {
	t.Helper()
	pin, ok := domain.ParamsOf(s).PinnedFor(domain.PromptDecl{ID: "style", Source: domain.PromptFromFile})
	require.True(t, ok, "style is pinned: %+v", domain.ParamsOf(s).Prompts)
	return pin
}

// B1, docs/2026-10-23-design-overlay.md §4 (one half; the other is
// TestAValueGivenAsOverlayOrAsConfigurationPinsIdentically).
// One value given either way runs the same: the prompt text "Be terse."
// and the temperature 0.3, given once as the revision's configuration
// (prompts.style naming a store version by a tag, agents.front.model) and
// once as a replay's overlay over a revision that tunes nothing, pin the
// same text and the same model config, and the agent's first model request
// carries the same instructions, model and temperature. Under V0 this held
// through two code paths; since O2 both go through one (the revision's
// document with the overlay over it, docs/2026-10-23-design-overlay.md §3.7).
func TestAPromptOrAModelGivenAsConfigurationOrAsOverlayRunsTheSameRequest(t *testing.T) {
	n, app, asked := overlayNode(t)
	plain := arbortest.LatestOf(t, n, app)
	temp := 0.3

	storePrompt(t, n, app, "style", "terse", "Be terse.")
	tuned := overlayBaseSettings(app)
	tuned.Prompts = map[string]domain.PromptValue{"style": domain.PromptPointer("store:style@terse")}
	tuned.Actors = map[string]domain.ActorTuning{"front": {Model: &domain.ModelConfig{Temperature: &temp}}}
	n.PutSettings(tuned)
	configured := n.Open(app, nil).Session
	require.NotEqual(t, plain, configured.Revision, "the configuration is a revision of its own")
	byConfiguration := firstModelRequest(t, n, configured.ID, asked)

	overlaid := openReplayAt(t, n, app, plain, domain.Overlay{"prompt.style": json.RawMessage(`{"text":"Be terse."}`),
		"actor.front.model.temperature": json.RawMessage(`0.3`)})
	byOverlay := firstModelRequest(t, n, overlaid.ID, asked)

	assert.Equal(t, "Be terse.", stylePin(t, configured).Text)
	assert.Equal(t, stylePin(t, configured).Text, stylePin(t, overlaid).Text, "the same text pinned")
	assert.Equal(t, domain.ParamsOf(configured).Models["front"], domain.ParamsOf(overlaid).Models["front"], "the same model config pinned")
	assert.Equal(t, byConfiguration.Instructions, byOverlay.Instructions, "the same instructions asked")
	assert.Contains(t, byOverlay.Instructions, "Be terse.")
	assert.Equal(t, byConfiguration.Model, byOverlay.Model)
	require.NotNil(t, byConfiguration.Temperature)
	require.NotNil(t, byOverlay.Temperature)
	assert.Equal(t, temp, *byConfiguration.Temperature)
	assert.Equal(t, *byConfiguration.Temperature, *byOverlay.Temperature, "the same temperature asked")
}

// ranExperiment is an experiment of app over revision base (0: the
// latest) with a candidate per overlay (c1, c2, ...), a case of it
// captured from the live session sid at at (until front's reply), and a
// run of it under policy, done; the experiment's and the run's ids.
func ranExperiment(t *testing.T, n *arbortest.Node, app string, ops arbortest.Caller, sid string, at int64, base int, policy map[string]any, overlays ...map[string]any) (string, string) {
	t.Helper()
	var cands []any
	for _, o := range overlays {
		cands = append(cands, map[string]any{"overlay": o})
	}
	code, x := qualityCall(t, n, app, http.MethodPost, "/experiments", ops.Token, map[string]any{"question": "does it?", "base": map[string]any{"revision": base}, "candidates": cands})
	require.Equal(t, http.StatusCreated, code, "%v", x)
	xid := x["id"].(string)
	code, c := qualityCall(t, n, app, http.MethodPost, "/cases", ops.Token, map[string]any{"experiment": xid,
		"name": "where is my order", "origin": map[string]any{"session": sid, "at": at}, "until": map[string]any{"kind": "reply"}})
	require.Equal(t, http.StatusCreated, code, "%v", c)
	code, run := qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/runs", ops.Token, map[string]any{"policy": policy})
	require.Equal(t, http.StatusAccepted, code, "%v", run)
	runID := run["id"].(string)
	arbortest.WaitRun(t, n, runID)
	return xid, runID
}

// armReplay is the run's kept replay of arm.
func armReplay(t *testing.T, n *arbortest.Node, run, arm string) domain.Session {
	t.Helper()
	for _, s := range arbortest.ReplaysOf(t, n, run) {
		if s.Labels[quality.LabelArm] == arm {
			return s
		}
	}
	t.Fatalf("run %s kept no replay of %s", run, arm)
	return domain.Session{}
}

// promoteFixture is qualityNode's app with an experiment of one candidate
// overlaying o, run once over a case captured from its live session,
// keeping its replays; the experiment's id and the candidate's replay,
// archived with its pins.
func promoteFixture(t *testing.T, o map[string]any) (n *arbortest.Node, app, experiment string, replay domain.Session) {
	t.Helper()
	n, app, sid, at, ops := qualityNode(t)
	xid, runID := ranExperiment(t, n, app, ops, sid, at, 0, map[string]any{"keep": true}, o)
	return n, app, xid, armReplay(t, n, runID, "c1")
}

// promote concludes the experiment by promoting its candidate c1 through
// the module's route as an operator holding the draft's scope, from latest
// (body nil) or as body says ({"from": "tested"}), and, when it is staged,
// publishes the draft it staged as that operator (a promote stages and the
// operator publishes, docs/2026-10-23-design-overlay.md §3.2); the status and the
// answer, with "revision" the revision the publish minted.
func promote(t *testing.T, n *arbortest.Node, app, experiment string, body ...map[string]any) (int, map[string]any) {
	t.Helper()
	pub := n.Identity("pub", domain.AudienceEmployee, domain.ScopeSessionsReadAll, domain.ScopeAdminRead, domain.ScopeSettingsWrite)
	b := map[string]any{"promote": "c1"}
	if len(body) > 0 {
		for k, v := range body[0] {
			b[k] = v
		}
	}
	code, out := qualityCall(t, n, app, http.MethodPost, "/experiments/"+experiment+"/conclude", pub.Token, b)
	if code != http.StatusOK {
		return code, out
	}
	rev, err := n.App.PublishDraft.Do(pub.Context(n.Ctx), usecase.PublishDraftCmd{App: app})
	require.NoError(t, err, "publish the draft the promote staged")
	out["revision"] = float64(rev.Number)
	return code, out
}

// B3, docs/2026-10-23-design-overlay.md §4 (its prompt and model part; the tool part
// is TestAPromotedVariantsRevisionPinsTheToolDefinitionsItsReplayRan).
// A variant overlaying the prompt and the agent's model wins a run (its
// replay kept); promoted, the revision it is written as gives a new session
// the text and the model config the replay ran with.
func TestAPromotedVariantsRevisionPinsThePromptAndModelItsReplayRan(t *testing.T) {
	temp := 0.2
	n, app, variant, replay := promoteFixture(t, map[string]any{"prompt.style": map[string]any{"text": "Be brief."},
		"actor.front.model.temperature": temp})
	ran := domain.ParamsOf(replay)
	require.Equal(t, "Be brief.", stylePin(t, replay).Text, "the replay ran the overlay")

	code, out := promote(t, n, app, variant)
	require.Equal(t, http.StatusOK, code, "%v", out)
	rev := int(out["revision"].(float64))
	require.Equal(t, rev, arbortest.LatestOf(t, n, app))

	s := n.Open(app, nil).Session
	require.Equal(t, rev, s.Revision)
	assert.Equal(t, stylePin(t, replay).Text, stylePin(t, s).Text, "the text the replay ran")
	assert.Equal(t, ran.Models["front"], domain.ParamsOf(s).Models["front"], "the model config the replay ran")
}

// B1, docs/2026-10-23-design-overlay.md §4. A value given either way pins
// identically: the pin is the record of what ran (§3.3: "the session pins
// what it resolved"), so whichever door the text "Be terse." came in by,
// the pin that holds it names no store version, and no override, whose
// text it does not hold. Through the configuration (prompts.style naming
// store version 2 by its tag) the pin is {version 2, "store:style@terse",
// "Be terse."}, which is true. Through an overlay on a revision whose
// configuration points prompt.style at store version 1 by stable, the
// overlay's text goes over the revision's document before anything
// resolves (one resolution path, §3.7), so the replay's pin is
// {"Be terse.", from "text", version 0}. Red under V0, when PinOverlay
// wrote the overlay's text into the pin the configuration's path had made
// and kept its version and override.
func TestAValueGivenAsOverlayOrAsConfigurationPinsIdentically(t *testing.T) {
	n, app, _ := overlayNode(t)
	v1 := storePrompt(t, n, app, "style", "stable", "Be warm, from the store.")
	v2 := storePrompt(t, n, app, "style", "terse", "Be terse.")
	require.Equal(t, []int{1, 2}, []int{v1, v2})

	stable := overlayBaseSettings(app)
	stable.Prompts = map[string]domain.PromptValue{"style": domain.PromptPointer("store:style@stable")}
	n.PutSettings(stable)
	pointing := arbortest.LatestOf(t, n, app)
	overlaid := stylePin(t, openReplayAt(t, n, app, pointing, domain.Overlay{"prompt.style": json.RawMessage(`{"text":"Be terse."}`)}))

	terse := overlayBaseSettings(app)
	terse.Prompts = map[string]domain.PromptValue{"style": domain.PromptPointer("store:style@terse")}
	n.PutSettings(terse)
	configured := stylePin(t, n.Open(app, nil).Session)

	assert.Equal(t, configured.Text, overlaid.Text, "the same text pinned")
	for door, pin := range map[string]domain.PinnedPrompt{"configuration": configured, "overlay": overlaid} {
		if strings.HasPrefix(pin.From, domain.PromptFromStore+":") && pin.Version > 0 {
			stored, err := n.App.Stores.Catalog.GetPrompt(n.Ctx, app, "style", pin.Version)
			require.NoError(t, err)
			assert.Equal(t, stored.Text, pin.Text, "through the %s: the pin names store version %d, whose text it does not hold: %+v", door, pin.Version, pin)
		}
		if ref, ok := domain.ParsePromptPointer(pin.From); ok && ref.Source == domain.PromptFromStore {
			stored, err := n.App.Stores.Catalog.ResolvePrompt(n.Ctx, app, "style", ref.Ref)
			require.NoError(t, err)
			assert.Equal(t, stored.Text, pin.Text, "through the %s: the pin records the pointer %q, which did not choose its text: %+v", door, pin.From, pin)
		}
	}
}

// B4, docs/2026-10-23-design-overlay.md §4 and §3.3 ("An evals run resolves every
// pointer once, when it starts, and pins that resolution for all its
// cells"). The two arms of one run (an experiment's base, the revision
// whose configuration points prompts.style at store:style@stable, and a
// candidate over it), run one cell after the other (policy.parallel 1)
// over a case captured from a live session; while the first cell's replay asks the model, the operator moves
// stable from version 1 to version 2. Both cells pin version 1: the run
// resolved the pointer when it started (Run.Resolutions, Host.Resolve) and
// hands every cell's replay that resolution (ReplaySpec.Resolutions, down
// to CreateSession.PinFork's pinPrompts). Red under V0, when each replay
// resolved the pointer at its own creation and the second cell pinned
// version 2.
func TestARunsCellsResolveEachPointerToOneVersionForTheWholeRun(t *testing.T) {
	var moved atomic.Bool
	var node atomic.Pointer[arbortest.Node]
	var appName atomic.Value
	n, app, sid, at, ops := qualityNode(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if nn := node.Load(); nn != nil && !moved.Load() && strings.Contains(req.Instructions, "Stable v1.") {
			ctx := arbortest.Caller{Identity: arbortest.Service}.Context(nn.Ctx)
			if _, err := nn.App.TagPrompt.Do(ctx, usecase.TagPromptCmd{App: appName.Load().(string), ID: "style", Tag: "stable", Version: 2}); err == nil {
				moved.Store(true)
			}
		}
		return qualityModel(req)
	}))
	node.Store(n)
	appName.Store(app)
	storePrompt(t, n, app, "style", "stable", "Stable v1.")
	ctx := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)
	_, err := n.App.PutPrompt.Do(ctx, usecase.PutPromptCmd{App: app, ID: "style", Text: "Stable v2."})
	require.NoError(t, err)
	s := overlayBaseSettings(app)
	s.Prompts = map[string]domain.PromptValue{"style": domain.PromptPointer("store:style@stable")}
	n.PutSettings(s)
	base := arbortest.LatestOf(t, n, app)

	_, runID := ranExperiment(t, n, app, ops, sid, at, base, map[string]any{"keep": true, "parallel": 1}, map[string]any{"tool.lookup.description": "Finds it."})
	require.True(t, moved.Load(), "the tag moved during the run")

	replays := arbortest.ReplaysOf(t, n, runID)
	require.Len(t, replays, 2)
	versions := map[string]int{}
	for _, tr := range replays {
		pin := stylePin(t, tr)
		require.Equal(t, base, tr.Revision, "each cell on the experiment's base")
		versions[tr.Labels[quality.LabelArm]] = pin.Version
	}
	require.Len(t, versions, 2)
	assert.Equal(t, versions[quality.BaseArm], versions["c1"], "one version of style for the whole run: %v", versions)
	assert.Equal(t, 1, versions["c1"], "the version stable named when the run started")
}

// B12 (found by V0; decided 2026-10-24, docs/2026-10-23-design-overlay.md §3.2, §11),
// the default form. Promote from latest merges the variant's overlay over
// the draft's base, the newest revision, and answers the key-by-key diff
// of the variant's tested base against it with the warning base_moved:
// front's temperature is 0.5 in r_base, where the variant was tested, and
// 0.9 in the newest revision, so base_diff names
// actor.front.model.temperature (tested 0.5, latest 0.9), and a session of
// the published draft runs 0.9 with the variant's text. The other form,
// from tested, is TestAPromotedVariantsRevisionIsItsBasePlusItsOverlay.
func TestAPromoteFromLatestWarnsWithTheTestedBasesDiff(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t)
	tuned := func(temp float64) domain.AppSettings {
		s := overlayBaseSettings(app)
		s.Actors = map[string]domain.ActorTuning{"front": {Model: &domain.ModelConfig{Temperature: &temp}}}
		return s
	}
	n.PutSettings(tuned(0.5))
	base := arbortest.LatestOf(t, n, app)
	n.PutSettings(tuned(0.9))
	newest := arbortest.LatestOf(t, n, app)
	require.NotEqual(t, base, newest)
	xid, _ := ranExperiment(t, n, app, ops, sid, at, base, nil, map[string]any{"prompt.style": map[string]any{"text": "Be brief."}})

	code, out := promote(t, n, app, xid)
	require.Equal(t, http.StatusOK, code, "%v", out)
	assert.Equal(t, []any{map[string]any{"key": "actor.front.model.temperature", "tested": 0.5, "latest": 0.9}}, out["base_diff"])
	warnings := out["warnings"].([]any)
	require.Len(t, warnings, 1)
	w := warnings[0].(map[string]any)
	assert.Equal(t, "base_moved", w["code"])
	assert.Equal(t, "actor.front.model.temperature", w["details"].([]any)[0].(map[string]any)["field"])
	assert.Equal(t, float64(newest), out["draft"].(map[string]any)["base_revision"], "the draft stands over the newest")

	s := n.OpenAt(app, int(out["revision"].(float64)), "front", nil).Session
	assert.Equal(t, "Be brief.", stylePin(t, s).Text, "the overlay's keys as the replay ran them")
	got := domain.ParamsOf(s).Models["front"]
	require.NotNil(t, got.Temperature)
	assert.Equal(t, 0.9, *got.Temperature, "every other key the draft's")
}

// B2, docs/2026-10-23-design-overlay.md §4 and §3.2 ("Promote is merge(draft,
// variant.overlay): the variant's keys staged into the draft verbatim …
// No translation, no tag, no refusal by kind"). Every key a variant may
// patch today (a prompt's text, a bundle tool's text, an agent's model)
// promotes into a revision, and promoting writes nothing beside the draft:
// no prompt version, no tag named for the variant. Red under V0, when a
// tool overlay was refused (conflict.quality_promote_tools) and a prompt
// overlay was translated into a store version, a tag evals-<variant> and a
// store pointer; since O2 the keys are merged into the draft as they are
// (usecase.PatchDraft).
func TestEveryKeyAVariantMayPatchPromotesWithoutTranslation(t *testing.T) {
	t.Run("a tool's text", func(t *testing.T) {
		n, app, sid, at, ops := qualityNode(t)
		xid, _ := ranExperiment(t, n, app, ops, sid, at, 0, nil, map[string]any{"tool.lookup.description": "Finds an order by its id."})
		code, out := promote(t, n, app, xid)
		assert.Equal(t, http.StatusOK, code, "a tool overlay promotes: %v", out)
	})
	t.Run("a prompt's text", func(t *testing.T) {
		n, app, sid, at, ops := qualityNode(t)
		_, err := n.App.GetPrompt.Do(n.Ctx, app, "style")
		require.True(t, domain.HasCode(err, "not_found"), "the store holds no style before: %v", err)
		xid, _ := ranExperiment(t, n, app, ops, sid, at, 0, nil, map[string]any{"prompt.style": map[string]any{"text": "Be brief."}})
		code, out := promote(t, n, app, xid)
		require.Equal(t, http.StatusOK, code, "%v", out)
		p, err := n.App.GetPrompt.Do(n.Ctx, app, "style")
		if assert.True(t, domain.HasCode(err, "not_found"), "the promote wrote the store: %+v", p.PromptSummary) {
			return
		}
		for tag := range p.Tags {
			assert.Equal(t, "latest", tag, "a tag named for the variant: %v", p.Tags)
		}
	})
}

// B3, docs/2026-10-23-design-overlay.md §4 (its tool part; the prompt and model part
// is green: TestAPromotedVariantsRevisionPinsThePromptAndModelItsReplayRan).
// A variant overlaying the bundle tool lookup's description and the prompt
// wins a run (its replay kept); promoted, the revision it is written as
// gives a new session the tool definition the replay ran with: the draft
// holds tool.lookup.description, and the one resolution path pins
// SessionParams.ToolDefs from the revision's document. Red under V0, when
// the promote was refused (conflict.quality_promote_tools): the
// configuration had no key for a tool's text.
func TestAPromotedVariantsRevisionPinsTheToolDefinitionsItsReplayRan(t *testing.T) {
	n, app, variant, replay := promoteFixture(t, map[string]any{"prompt.style": map[string]any{"text": "Be brief."},
		"tool.lookup.description": "Finds an order by its id."})
	ran := domain.ParamsOf(replay)
	require.Equal(t, "Finds an order by its id.", ran.ToolDefs["lookup"].Description, "the replay ran the overlay")

	code, out := promote(t, n, app, variant)
	require.Equal(t, http.StatusOK, code, "the promote of a variant with a tool overlay: %v", out)
	rev := int(out["revision"].(float64))

	s := n.Open(app, nil).Session
	require.Equal(t, rev, s.Revision)
	assert.Equal(t, ran.ToolDefs["lookup"], domain.ParamsOf(s).ToolDefs["lookup"], "the tool definition the replay ran")
	assert.Equal(t, stylePin(t, replay).Text, stylePin(t, s).Text, "and the text")
}

// B11 (found here; B3 over time). A promoted variant's revision keeps
// running the text its replay ran: two variants of one app, each
// overlaying the prompt style, are promoted one after the other as
// revisions rA and rB; a session opened on rA afterwards runs A's text.
// Since O2 each promote stages the text inline (prompt.style: {text}), so
// no tag stands between a revision and its text. Red under V0, when rA's
// configuration pointed style at the movable tag evals-<variant>, cut to
// 32 characters, which arbortest's ids
// (00000000-0000-4000-8000-00000000000N) share, so B's promote re-tagged
// the prompt and rA followed it.
func TestAPromotedVariantsRevisionKeepsRunningItsText(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t)
	var revs []int
	for _, text := range []string{"Be brief.", "Be thorough."} {
		xid, _ := ranExperiment(t, n, app, ops, sid, at, 0, nil, map[string]any{"prompt.style": map[string]any{"text": text}})
		code, out := promote(t, n, app, xid)
		require.Equal(t, http.StatusOK, code, "%v", out)
		revs = append(revs, int(out["revision"].(float64)))
	}
	assert.Equal(t, "Be brief.", stylePin(t, n.OpenAt(app, revs[0], "front", nil).Session).Text, "rA runs A's text")
	assert.Equal(t, "Be thorough.", stylePin(t, n.OpenAt(app, revs[1], "front", nil).Session).Text, "rB runs B's")
}

// B12 (found here; B3 against an older base). A promoted variant's
// revision runs what its replay ran when the variant's base is not the
// newest revision: front's temperature is 0.5 in r_base and 0.9 in a later
// revision; a variant based on r_base overlaying the prompt wins a replay
// (temperature 0.5) and is promoted from tested; a session of the
// promoted revision runs temperature 0.5. The owner decided (2026-10-24,
// docs/2026-10-23-design-overlay.md §3.2, §11) that promote has two forms: this one,
// from tested, stages the tested base's document with the overlay over
// it; the default, from latest, is
// TestAPromoteFromLatestWarnsWithTheTestedBasesDiff. Red under V0, when the
// only promote staged the live configuration on the newest revision and
// the promoted revision ran 0.9.
func TestAPromotedVariantsRevisionIsItsBasePlusItsOverlay(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t)
	tuned := func(temp float64) domain.AppSettings {
		s := overlayBaseSettings(app)
		s.Actors = map[string]domain.ActorTuning{"front": {Model: &domain.ModelConfig{Temperature: &temp}}}
		return s
	}
	n.PutSettings(tuned(0.5))
	base := arbortest.LatestOf(t, n, app)
	n.PutSettings(tuned(0.9))
	require.NotEqual(t, base, arbortest.LatestOf(t, n, app))

	xid, runID := ranExperiment(t, n, app, ops, sid, at, base, map[string]any{"keep": true}, map[string]any{"prompt.style": map[string]any{"text": "Be brief."}})
	ran := domain.ParamsOf(armReplay(t, n, runID, "c1")).Models["front"]
	require.NotNil(t, ran.Temperature)
	require.Equal(t, 0.5, *ran.Temperature, "the replay ran its base")

	code, out := promote(t, n, app, xid, map[string]any{"from": "tested"})
	require.Equal(t, http.StatusOK, code, "%v", out)
	rev := int(out["revision"].(float64))
	s := n.OpenAt(app, rev, "front", nil).Session
	assert.Equal(t, "Be brief.", stylePin(t, s).Text)
	got := domain.ParamsOf(s).Models["front"]
	require.NotNil(t, got.Temperature)
	assert.Equal(t, *ran.Temperature, *got.Temperature, "the promoted revision runs the model config its replay ran")
}
