package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The overlay program's verification pass (docs/2026-10-24-report-overlay-verification.md,
// task V0 of docs/2026-10-23-design-overlay.md §9): the rows of §4 that hold in this
// package, B5 among them since O1 closed it.

// actorManifest is manifestV2JSON with two, the wiretap, a plain actor
// (kind actor: its receive is the bundle's function, it calls no model).
var actorManifest = strings.Replace(manifestV2JSON, `"two": {
      "modules"`, `"two": {
      "kind": "actor",
      "modules"`, 1)

// tunedCare is careSettings with something set under most of the
// configuration's containers: an agent's lifetime, model and caps, a model
// role, the guardrails, the retention, the steps cap and the loop.
func tunedCare() domain.AppSettings {
	s := careSettings()
	temp := 0.4
	s.Actors = map[string]domain.ActorTuning{"one": {
		Lifetime: &domain.LifetimeConfig{Idle: domain.Duration(10 * time.Minute)},
		Model:    &domain.ModelConfig{Model: "m-one", Temperature: &temp},
	}}
	s.Models = map[string]domain.ModelConfig{"smart": {Model: "m-smart"}}
	s.Guardrails = &domain.GuardrailsConfig{MaxRepeatCalls: 3}
	s.Retention = &domain.RetentionSettings{ArchiveAfter: domain.Retain(24 * time.Hour)}
	s.Steps = &domain.StepsConfig{Cap: 40}
	s.Loop = &domain.LoopSettings{InterimText: domain.InterimDrop}
	return s
}

// configurationOf is a revision's configuration as a document, without the
// record keys (name, version, updated_at), as the draft's diff reads it.
func configurationOf(t *testing.T, s domain.AppSettings) map[string]any {
	t.Helper()
	s.Version, s.UpdatedAt = 0, time.Time{}
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	delete(doc, "version")
	delete(doc, "updated_at")
	return doc
}

// B8, docs/2026-10-23-design-overlay.md §4. A draft inherits every key of its base
// revision unless the operator changed it: care's configuration is two
// documents (the environment's, tuned under most containers, and an
// override of the var TONE), published as r1; a draft staged over r1 that
// changes one var shows exactly that change in its review and publishes r2
// whose configuration is r1's with that one value changed, the override
// included.
func TestADraftInheritsEveryKeyOfItsBaseRevisionUnlessChanged(t *testing.T) {
	e := newEnv(t)
	_, err := e.putSettings.Do(as(service), envDoc(tunedCare()))
	require.NoError(t, err)
	_, err = e.putSettings.Do(as(service), usecase.PutSettingsOf(catalog.SettingsOverrides, domain.AppSettings{App: "care", Vars: map[string]string{"TONE": "terse"}}))
	require.NoError(t, err)
	e.publishManifest(t, manifestV2JSON)
	revisions := usecase.GetRevision{Coord: e.coord, Catalog: e.cat}
	r1, err := revisions.Do(as(employee), "care", 1)
	require.NoError(t, err)
	base := r1.Revision.Settings
	require.Equal(t, "terse", base.Vars["TONE"], "the override is in r1's configuration")
	require.NotNil(t, base.Actors["one"].Model, "and the environment's tuning")

	d := draftsOf(e)
	ctx := as(employee)
	edited := base
	edited.Vars = map[string]string{"FRONT_PROMPT": "Be thorough.", "TONE": base.Vars["TONE"]}
	_, err = d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: base.Version, BaseRevision: 1, Settings: edited})
	require.NoError(t, err)
	review, err := d.review.Do(ctx, "care")
	require.NoError(t, err)
	require.Empty(t, review.Blocks)
	assert.Equal(t, []catalog.DraftChange{{Kind: "configuration", Path: "var.FRONT_PROMPT", From: "Be brief.", To: "Be thorough.", Scopes: []string{"app"}}}, review.Changes,
		"the review shows the one change")

	rev, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care"})
	require.NoError(t, err)
	r2, err := revisions.Do(as(employee), "care", rev.Number)
	require.NoError(t, err)
	want := configurationOf(t, base)
	want["var"].(map[string]any)["FRONT_PROMPT"] = "Be thorough."
	assert.Equal(t, want, configurationOf(t, r2.Revision.Settings), "r2 is r1 with the one value changed")
}

// B10, docs/2026-10-23-design-overlay.md §4. A tag moved after a revision is
// published changes what new sessions of that revision run, and the pin
// records which version: the revision points the declared prompt style at
// store:style@stable; a session opened with stable on version 1 pins
// version 1's text, and after stable moves to version 2 (no publish) a new
// session of the same revision pins version 2's, recording the version and
// the override that chose it; the first session's pin is unchanged.
func TestATagMovedAfterPublishChangesNewSessionsAndThePinRecordsTheVersion(t *testing.T) {
	e := newEnv(t)
	m := strings.Replace(manifestV2JSON, `"instructions": "var:FRONT_PROMPT"`, `"instructions": "prompt:file:style"`, 1)
	m = strings.Replace(m, `"app": "care",`, `"app": "care", "prompt_files": {"style": "Shipped style."},`, 1)
	e.publishManifest(t, m)
	e.putPrompt(t, "style", "Style v1.")
	e.putPrompt(t, "style", "Style v2.")
	require.NoError(t, e.cat.TagPrompt(context.Background(), catalog.PromptTag{App: "care", ID: "style", Tag: "stable", Version: 1}))
	s := careSettings()
	s.Prompts = map[string]domain.PromptValue{"style": domain.PromptPointer("store:style@stable")}
	e.putCare(t, s)
	rev := latestRevision(t, e)

	first, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: v2Inputs})
	require.NoError(t, err)
	require.Equal(t, rev, first.Session.Revision)
	assert.Equal(t, domain.PinnedPrompt{Version: 1, From: "store:style@stable", Text: "Style v1."},
		pinnedPrompts(t, first.Session)["file:style"])

	require.NoError(t, e.cat.TagPrompt(context.Background(), catalog.PromptTag{App: "care", ID: "style", Tag: "stable", Version: 2}))
	second, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: v2Inputs})
	require.NoError(t, err)
	assert.Equal(t, rev, second.Session.Revision, "the same revision: nothing was published")
	assert.Equal(t, domain.PinnedPrompt{Version: 2, From: "store:style@stable", Text: "Style v2."},
		pinnedPrompts(t, second.Session)["file:style"], "the tag's new version, recorded")
	text, err := domain.ResolveInstructions("prompt:file:style", domain.ParamsOf(second.Session))
	require.NoError(t, err)
	assert.Equal(t, "Style v2.", text, "and what the agent's instructions read")

	got, err := e.coord.GetSession(context.Background(), first.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, "Style v1.", pinnedPrompts(t, got)["file:style"].Text, "a running session keeps its pin")
}

// B5's fixture: the same key on an agent is accepted by the put and the
// draft's review, so TestAnAgentsKeyOnAnActorThatIsNotAnAgentIsRefusedAtPublish
// refuses on the actor alone; and the overlay's check refuses the actor
// too (domain.Overlay.Check, not_an_agent).
func TestAnAgentsModelKeyOnAnAgentIsAccepted(t *testing.T) {
	e := newEnv(t)
	_, err := e.putSettings.Do(as(service), envDoc(careSettings()))
	require.NoError(t, err)
	e.publishManifest(t, actorManifest)
	s := careSettings()
	s.Actors = map[string]domain.ActorTuning{"one": {Model: &domain.ModelConfig{Model: "m2"}}}
	_, err = e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)

	d := draftsOf(e)
	live, err := e.getSettings.Do(as(employee), "care")
	require.NoError(t, err)
	_, err = d.stage.Do(as(employee), usecase.StageDraftCmd{App: "care", BaseSettings: live.Version, BaseRevision: 1, Settings: s})
	require.NoError(t, err)
	r, err := d.review.Do(as(employee), "care")
	require.NoError(t, err)
	assert.NotContains(t, detailCodes(r.Blocks), "actor.one.model")

	m, err := domain.ParseManifest([]byte(actorManifest))
	require.NoError(t, err)
	err = domain.Overlay{"actor.two.model.model": json.RawMessage(`"m2"`)}.Check(m, nil)
	require.True(t, domain.HasCode(err, domain.CodeInvalidOverlay), "%v", err)
	assert.Equal(t, "not_an_agent", detailCodes(domain.As(err).Details)["actor.two.model.model"])
}

// B5, docs/2026-10-23-design-overlay.md §4 and §3.4 ("A key of the wrong kind
// (actor.ledger.model where ledger is an actor that is not an agent) is a
// block, req.invalid.settings with the key"), closed by O1: care's two is
// a plain actor; actor.two.model is refused by the settings put
// (domain.ValidateSettings, domain.KindDetails: not_an_agent), blocks the
// draft's review on actor.two.model, and the publish refuses the draft.
func TestAnAgentsKeyOnAnActorThatIsNotAnAgentIsRefusedAtPublish(t *testing.T) {
	e := newEnv(t)
	_, err := e.putSettings.Do(as(service), envDoc(careSettings()))
	require.NoError(t, err)
	e.publishManifest(t, actorManifest)
	s := careSettings()
	s.Actors = map[string]domain.ActorTuning{"two": {Model: &domain.ModelConfig{Model: "m2"}}}

	_, err = e.putSettings.Do(as(service), envDoc(s))
	if assert.True(t, domain.HasCode(err, domain.CodeInvalidSettings), "the put of actor.two.model on an actor: %v", err) {
		assert.Contains(t, detailCodes(domain.As(err).Details), "actor.two.model")
	}

	d := draftsOf(e)
	live, err := e.getSettings.Do(as(employee), "care")
	require.NoError(t, err)
	_, err = d.stage.Do(as(employee), usecase.StageDraftCmd{App: "care", BaseSettings: live.Version, BaseRevision: 1, Settings: s})
	require.NoError(t, err)
	r, err := d.review.Do(as(employee), "care")
	require.NoError(t, err)
	assert.Contains(t, detailCodes(r.Blocks), "actor.two.model", "the review blocks the key: blocks %v, warnings %v", r.Blocks, r.Warnings)
	_, err = d.publish.Do(as(employee), usecase.PublishDraftCmd{App: "care"})
	assert.True(t, domain.HasCode(err, catalog.CodeInvalidDraft), "the publish refuses it: %v", err)
}
