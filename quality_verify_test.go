package arbor_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/check"
	sbuild "github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/tooltest"
	"github.com/loaapp/arbor/usecase"
)

// The verification of the quality module on a node (docs/2026-10-04-design-resource.md
// §7, docs/2026-10-21-design-eval.md §6, §8): what the module's own tests over a fake
// host cannot show.

// benchRun runs app's benchmark smoke (its cases, cut by qualityCase)
// against the latest revision with policy, waits for it and returns it
// with its replays.
func benchRun(t *testing.T, n *arbortest.Node, app string, ops arbortest.Caller, policy map[string]any) (map[string]any, []quality.Replay) {
	t.Helper()
	body := map[string]any{}
	if policy != nil {
		body["policy"] = policy
	}
	code, run := qualityCall(t, n, app, http.MethodPost, "/benchmarks/smoke/runs", ops.Token, body)
	require.Equal(t, http.StatusAccepted, code, "%v", run)
	id := run["id"].(string)
	arbortest.WaitRun(t, n, id)
	code, done := qualityCall(t, n, app, http.MethodGet, "/benchmarks/smoke/runs/"+id, ops.Token, nil)
	require.Equal(t, http.StatusOK, code)
	replays, err := n.App.Quality.Replays(n.Ctx, app, id)
	require.NoError(t, err)
	return done, replays
}

// qualityCase cuts a case of app's benchmark smoke (written when it is not
// there) as body says.
func qualityCase(t *testing.T, n *arbortest.Node, app string, ops arbortest.Caller, body map[string]any) map[string]any {
	t.Helper()
	code, b := qualityCall(t, n, app, http.MethodPut, "/benchmarks/smoke", ops.Token, nil)
	require.Equal(t, http.StatusOK, code, "%v", b)
	body["benchmark"] = "smoke"
	code, c := qualityCall(t, n, app, http.MethodPost, "/cases", ops.Token, body)
	require.Equal(t, http.StatusCreated, code, "%v", c)
	return c
}

// replaySide is a kept replay's steps past its point, read as the service
// (a kept replay is archived: the read is its archive file's).
func replaySide(t *testing.T, n *arbortest.Node, res quality.Replay) check.Side {
	t.Helper()
	ctx := domain.WithIdentity(n.Ctx, arbortest.Service)
	c, err := n.App.Callers.Session(ctx, res.Session)
	require.NoError(t, err)
	snap, err := n.App.ReadSnapshot.Do(ctx, c, domain.SnapshotQuery{Ledger: true, Steps: true, Outside: true})
	require.NoError(t, err)
	return check.SideOf(snap, res.Point)
}

// saidIn is what the entry root said in a side's steps, and what
// intercepts answered.
func saidIn(side check.Side) ([]string, []string) {
	var said, intercepted []string
	entry := ""
	for _, a := range side.Actors {
		if a.Place == side.Entry {
			entry = a.ID
		}
	}
	for _, s := range side.Steps {
		if s.AgentID != entry {
			continue
		}
		for _, it := range s.Recorded {
			if it.Kind == domain.RecordedReply {
				said = append(said, it.Text)
			}
		}
		intercepted = append(intercepted, s.Intercepted...)
	}
	return said, intercepted
}

// quality's build publishes src on n as the service, as a dev build.
func qualityBuild(t *testing.T, n *arbortest.Node, src string) (usecase.BuildResult, error) {
	t.Helper()
	s, err := usecase.CollectBundleSourcesFS(fstest.MapFS{"app.ts": {Data: []byte(src)}}, "")
	require.NoError(t, err)
	return n.App.Build.Do(domain.WithIdentity(n.Ctx, arbortest.Service), usecase.BuildCmd{Entry: s.Entry, Files: s.Files, Publish: true, Dev: true, Label: "latest"})
}

const declaresQuality = `import { agent, bundle } from '@arbor/sdk';
const front = agent('front', { instructions: 'x' }).wake('chat');
export default bundle({ app: 'declares', roots: [front], session: { exposed: [front] }, uses: { quality: {} } });
`

// nodeTSC is the tsc n found for its own builds, or the test is skipped
// (failed where ARBOR_REQUIRE_TOOLS names tsc) saying how to get one.
func nodeTSC(t *testing.T, n *arbortest.Node) string {
	t.Helper()
	tc := n.App.Node.Reflection().Typecheck
	return tooltest.Need(t, tooltest.TSC, func() tooltest.Probe {
		if tc == nil || tc.TSC == nil {
			looked := []string{}
			if tc != nil {
				looked = tc.Looked
			}
			return tooltest.Probe{Answer: fmt.Sprintf("the node found no tsc (looked in %s): pnpm -C sdk install gives the checkout one", strings.Join(looked, ", "))}
		}
		return tooltest.Exec(tooltest.TSC, tc.TSC.Path)
	}).Path
}

// F1, the type: the SDK's BundleUses refuses uses.quality, a type error,
// so the build is not ok (docs/configuration-model.md §10, C2). Only where
// the node has a tsc: TestVerify_QualityIsRefusedAtThePublishWithoutATypecheck
// is the same bundle on a node with none.
func TestVerify_QualityTheTypeRefuses(t *testing.T) {
	n := arbortest.New(t)
	nodeTSC(t, n)
	typed, err := qualityBuild(t, n, declaresQuality)
	require.NoError(t, err)
	assert.False(t, typed.OK, "the type refuses uses.quality: %v", typed.Diagnostics)
}

// F1 with no type check: on a node that finds no tsc the same bundle is
// refused at the publish by the module check, and the build's result
// said the type check was not made.
func TestVerify_QualityIsRefusedAtThePublishWithoutATypecheck(t *testing.T) {
	sdk := buildtest.SDK(t)
	require.NoError(t, os.RemoveAll(filepath.Join(sdk, "node_modules")))
	bins := t.TempDir()
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.SDK = sdk }),
		arbortest.WithArborOptions(arbor.WithTSCDirs(func() []string { return []string{bins} })))
	// the build alone (no publish): ok, with the skipped check's warning
	s, err := usecase.CollectBundleSourcesFS(fstest.MapFS{"app.ts": {Data: []byte(declaresQuality)}}, "")
	require.NoError(t, err)
	built, err := n.App.Build.Do(domain.WithIdentity(n.Ctx, arbortest.Service), usecase.BuildCmd{Entry: s.Entry, Files: s.Files})
	require.NoError(t, err)
	assert.True(t, built.OK, "%v", built.Diagnostics)
	var skipped []usecase.BuildDiagnostic
	for _, d := range built.Diagnostics {
		if d.Code == sbuild.CodeTypecheckSkipped {
			skipped = append(skipped, d)
		}
	}
	require.Len(t, skipped, 1, "%v", built.Diagnostics)
	assert.Equal(t, "warning", skipped[0].Severity)
	// the publish: the module check refuses it
	_, err = qualityBuild(t, n, declaresQuality)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, err.Error(), "the bundle declares modules this node does not accept")
	require.NotEmpty(t, domain.As(err).Details)
	assert.Equal(t, "uses.quality", domain.As(err).Details[0].Field)
}

// F1: no bundle declares the quality module (uses.quality is refused at
// the publish), and a participant whose role names every quality action is
// still refused its routes: they are an operator's, and resolve no
// participant.
func TestVerify_QualityIsTheOperatorsOnANode(t *testing.T) {
	n := arbortest.New(t)
	build := func(src string) (usecase.BuildResult, error) { return qualityBuild(t, n, src) }
	// past the type (TestVerify_QualityTheTypeRefuses), the module refuses
	// it at the publish
	_, err := build(`import { agent, bundle } from '@arbor/sdk';
const front = agent('front', { instructions: 'x' }).wake('chat');
export default bundle({ app: 'declares', roots: [front], session: { exposed: [front] }, uses: { quality: {} } as never });
`)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	require.NotEmpty(t, domain.As(err).Details)
	assert.Equal(t, "uses.quality", domain.As(err).Details[0].Field)

	built, err := build(`import { agent, bundle } from '@arbor/sdk';
const front = agent('front', { instructions: 'x' }).wake('chat').participants(['gm']);
export default bundle({ app: 'grants', roots: [front], session: { roles: { gm: { max: 1, principal: true, may: ['quality.read', 'quality.write', 'quality.run', 'quality.*'] } }, exposed: [front] } });
`)
	require.NoError(t, err)
	require.True(t, built.OK, "%v", built.Diagnostics)
	app := built.Published.App
	everyone := []domain.Audience{"player", domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": arbortest.AdmitsOf(everyone)}})
	gm := n.Identity("gm1", "player")
	sid := n.OpenAs(gm, app, nil).Session.ID
	ses, err := n.App.Stores.Coord.GetSession(n.Ctx, sid)
	require.NoError(t, err)
	var role string
	for _, p := range domain.ParticipantsOf(ses) {
		if p.Subject == "gm1" {
			role = p.Role
		}
	}
	require.Equal(t, "gm", role, "the creator is the session's gm")
	for _, path := range []string{"/cases", "/cases?session=" + sid, "/experiments", "/benchmarks"} {
		code, out := qualityCall(t, n, app, http.MethodGet, path, gm.Token, nil)
		assert.Equal(t, http.StatusForbidden, code, "%s: %v", path, out)
	}
	code, out := qualityCall(t, n, app, http.MethodPost, "/probes", gm.Token, map[string]any{"session": sid, "at": 1})
	assert.Equal(t, http.StatusForbidden, code, "%v", out)
	ops := n.Identity("ops", domain.AudienceEmployee)
	code, out = qualityCall(t, n, app, http.MethodGet, "/cases", ops.Token, nil)
	assert.Equal(t, http.StatusOK, code, "an operator: %v", out)
}

// F7: a candidate's overlay is checked against its base when the run
// starts the cell: an overlay the base cannot take fails that cell, not the
// candidate (it stands) and not the run (the base's cell is graded).
func TestVerify_AnOverlayIsCheckedAtTheCell(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t)
	c := qualityCase(t, n, app, ops, map[string]any{"name": "where", "origin": map[string]any{"session": sid, "at": at}})
	code, x := qualityCall(t, n, app, http.MethodPost, "/experiments", ops.Token, map[string]any{"question": "a prompt the app has not?",
		"cases": []any{c["id"]}, "candidates": []any{map[string]any{"overlay": map[string]any{"prompt.nope": map[string]any{"text": "Be brief."}}}}})
	require.Equal(t, http.StatusCreated, code, "%v", x)
	xid := x["id"].(string)
	code, run := qualityCall(t, n, app, http.MethodPost, "/experiments/"+xid+"/runs", ops.Token, nil)
	require.Equal(t, http.StatusAccepted, code, "%v", run)
	arbortest.WaitRun(t, n, run["id"].(string))
	code, run = qualityCall(t, n, app, http.MethodGet, "/experiments/"+xid+"/runs/"+run["id"].(string), ops.Token, nil)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "done", run["status"], "%v", run)
	replays, err := n.App.Quality.Replays(n.Ctx, app, run["id"].(string))
	require.NoError(t, err)
	require.Len(t, replays, 2)
	for _, res := range replays {
		if res.Arm == quality.BaseArm {
			assert.False(t, res.Failed, "%+v", res)
			assert.Equal(t, quality.UntilMet, res.Until)
			continue
		}
		assert.True(t, res.Failed, "%+v", res)
		assert.True(t, strings.HasPrefix(res.EndReason, "req.invalid.overlay: "), "the overlay refused: %q", res.EndReason)
		assert.Empty(t, res.Session, "no replay stood")
	}
	code, got := qualityCall(t, n, app, http.MethodGet, "/experiments/"+xid+"/candidates", ops.Token, nil)
	assert.Equal(t, http.StatusOK, code)
	assert.Len(t, got["items"], 1, "the candidate stands: %v", got)
}

// F12: a case holds its prefix file, not its session: the origin closed and
// purged, the prefix is still served, the case still read, and a run of it
// still imports and grades it.
func TestVerify_APrefixOutlivesItsSession(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t)
	shipsEval(t, n, app, ops)
	c := qualityCase(t, n, app, ops, map[string]any{"name": "where", "origin": map[string]any{"session": sid, "at": at}})
	digest := c["origin"].(map[string]any)["prefix"].(string)
	_, before, err := n.App.Stores.Artifacts.Get(n.Ctx, quality.Home(app), "art_"+digest)
	require.NoError(t, err)

	arbortest.CloseAndWait(t, n, sid, arbortest.Caller{Identity: arbortest.Service})
	purged, err := arbortest.PurgeAs(n.Ctx, n.App, sid)
	require.NoError(t, err)
	require.True(t, purged.Purged)
	_, err = n.App.Stores.Coord.GetSession(n.Ctx, sid)
	require.True(t, domain.HasCode(err, "not_found.session"), "%v", err)

	req, err := http.NewRequestWithContext(n.Ctx, http.MethodGet, n.URL()+"/v1/apps/"+app+"/m/quality/prefixes/"+digest, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+ops.Token)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	after, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, res.StatusCode, "%s", after)
	assert.Equal(t, before, after, "the same file")
	code, got := qualityCall(t, n, app, http.MethodGet, "/cases/"+c["id"].(string), ops.Token, nil)
	require.Equal(t, http.StatusOK, code, "%v", got)

	run, results := benchRun(t, n, app, ops, nil)
	require.Equal(t, "done", run["status"], "%v", run)
	require.Len(t, results, 1)
	assert.False(t, results[0].Failed, "%+v", results[0])
	assert.Equal(t, quality.UntilMet, results[0].Until)
	require.Len(t, results[0].Grades, 1)
	assert.Equal(t, 1.0, *results[0].Grades[0].Value, "it looked the order up and said it ships")
}

// H8: a prefix's record ends at its point: an import is fed nothing of its
// origin's later inputs, while a probe's fork of the live session replays
// them, one at rest at a time; and H5: what an intercept answered is in the
// replay's record.
func TestVerify_AnImportIsFedNothingAForkItsOrigin(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t)
	svc := arbortest.Caller{Identity: arbortest.Service}
	front := n.Say(sid, "front", "and the other one?", svc)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 2 })
	n.WaitQuiet(sid)

	c := qualityCase(t, n, app, ops, map[string]any{"name": "where, to rest", "origin": map[string]any{"session": sid, "at": at},
		"until":      map[string]any{"kind": "rest"},
		"intercepts": []any{map[string]any{"cutpoint": "tool:lookup", "mode": "stub", "values": []any{map[string]any{"ok": "stubbed"}}}}})
	assert.Equal(t, quality.FeedRecorded, c["feed"].(map[string]any)["kind"])
	run, results := benchRun(t, n, app, ops, map[string]any{"keep": true})
	require.Equal(t, "done", run["status"], "%v", run)
	require.Len(t, results, 1)
	imported := results[0]
	assert.Equal(t, quality.UntilMet, imported.Until, "%+v", imported)
	said, intercepted := saidIn(replaySide(t, n, imported))
	assert.Equal(t, []string{"Your order A1 ships Monday."}, said, "the message at the point, nothing after it")
	assert.Contains(t, intercepted, "tool:lookup stub", "the stub answered the call")

	code, probe := qualityCall(t, n, app, http.MethodPost, "/probes", ops.Token, map[string]any{"session": sid, "at": at, "until": map[string]any{"kind": "rest"}})
	require.Equal(t, http.StatusOK, code, "%v", probe)
	result := probe["replay"].(map[string]any)
	assert.Equal(t, quality.UntilMet, result["until"], "%v", result)
	forked, _ := saidIn(replaySide(t, n, quality.Replay{Session: result["session"].(string), Point: int64(result["point"].(float64))}))
	assert.Len(t, forked, 2, "the fork replayed the origin's later input: %v", forked)
	assert.Greater(t, result["meter"].(map[string]any)["steps"].(float64), float64(imported.Meter.Get(domain.CounterSteps)))
}

// H13: a run acts as the quality service: on an app whose role map admits no
// operator, the operator who may not post to a session still runs a case
// that posts to its replay.
func TestVerify_ARunActsAsTheQualityService(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(qualityModel))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(variantsApp)}, "prompts/style.md": {Data: []byte("Be warm.")}})
	customers := []domain.Audience{domain.AudienceService, "customer"}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(customers)}})
	ops := n.Identity("ops", domain.AudienceEmployee)

	sid := n.Open(app, nil).Session.ID
	ctx := ops.Context(n.Ctx)
	caller, err := n.App.Callers.Session(ctx, sid)
	if err == nil {
		var root usecase.RootTarget
		if root, err = n.App.Roots.OpenRoot(ctx, caller, "front", domain.ActionPost); err == nil {
			_, err = n.App.PostMessage.Do(ctx, caller, usecase.PostMessageCmd{AgentID: root.Agent.ID, Payload: json.RawMessage(`{"text":"hi"}`)})
		}
	}
	require.Error(t, err, "the operator may not post")
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "%v", err)

	shipsEval(t, n, app, ops)
	qualityCase(t, n, app, ops, map[string]any{"name": "asked fresh", "feed": map[string]any{"items": []any{"where is my order?"}}})
	run, results := benchRun(t, n, app, ops, nil)
	require.Equal(t, "done", run["status"], "%v", run)
	require.Len(t, results, 1)
	res := results[0]
	assert.False(t, res.Failed, "%+v", res)
	assert.Equal(t, 1, res.Fed)
	assert.Equal(t, quality.UntilMet, res.Until)
	assert.Equal(t, "ops", run["started_by"], "who started it")
	require.Len(t, res.Grades, 1)
	assert.Equal(t, 1.0, *res.Grades[0].Value, "it looked the order up and said it ships")
}

// H15: a replay's spend never enters the spend record (it is not the app's
// traffic), while a live session's does once it closes.
func TestVerify_AReplayIsNoSpend(t *testing.T) {
	n, app, sid, at, ops := qualityNode(t)
	qualityCase(t, n, app, ops, map[string]any{"name": "where", "origin": map[string]any{"session": sid, "at": at}})
	run, results := benchRun(t, n, app, ops, map[string]any{"keep": true})
	require.Equal(t, "done", run["status"], "%v", run)
	require.Len(t, results, 1)
	replay := results[0].Session
	require.NotEmpty(t, replay, "kept")
	ses, err := n.App.Stores.Coord.GetSession(n.Ctx, replay)
	require.NoError(t, err)
	require.Equal(t, domain.SessionArchived, ses.Status)
	arbortest.CloseAndWait(t, n, sid, arbortest.Caller{Identity: arbortest.Service})
	n.App.Node.Sweep()
	recorded, err := n.App.Stores.Catalog.SpendRecorded(n.Ctx, []string{replay, sid})
	require.NoError(t, err)
	assert.False(t, recorded[replay], "a replay is not recorded")
	assert.True(t, recorded[sid], "the live session it was cut from is")
}

// A cell that breaks once its replay stands (a given item names a
// participant the replay lacks) is a failed replay, and its session is let go:
// terminated and purged, not left running.
func TestVerify_ABrokenCellsReplayIsLetGo(t *testing.T) {
	n, app, _, _, ops := qualityNode(t)
	qualityCase(t, n, app, ops, map[string]any{"name": "a stranger", "until": map[string]any{"kind": "rest"},
		"feed": map[string]any{"items": []any{"where is my order?", map[string]any{"text": "me again", "participant": "nobody"}}}})
	run, results := benchRun(t, n, app, ops, nil)
	require.Equal(t, "done", run["status"], "%v", run)
	require.Len(t, results, 1)
	assert.True(t, results[0].Failed, "%+v", results[0])
	assert.True(t, strings.HasPrefix(results[0].EndReason, "req.invalid"), "%q", results[0].EndReason)
	assert.Equal(t, 1, results[0].Fed, "the first item was posted")
	assert.Empty(t, results[0].Session, "purged")
	assert.Empty(t, arbortest.ReplaysOf(t, n, run["id"].(string)), "no replay left running")
}
