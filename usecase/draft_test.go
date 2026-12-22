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

// The draft (docs/2026-10-05-design-rollout.md §3): staged whole, reviewed against
// its base, published as one revision.

type drafts struct {
	stage   usecase.StageDraft
	get     usecase.GetDraft
	review  usecase.ReviewDraft
	publish usecase.PublishDraft
	discard usecase.DiscardDraft
}

func draftsOf(e *env) drafts {
	review := usecase.ReviewDraft{Coord: e.cat}
	return drafts{
		stage:   usecase.StageDraft{Coord: e.cat, Clock: e.clock},
		get:     usecase.GetDraft{Coord: e.cat},
		review:  review,
		publish: usecase.PublishDraft{Review: review, Clock: e.clock},
		discard: usecase.DiscardDraft{Coord: e.cat},
	}
}

// draftCare is care with settings v1 and v1 published as r1 (latest).
func draftCare(t *testing.T) (*env, drafts) {
	t.Helper()
	e := newEnv(t)
	_, err := e.putSettings.Do(as(service), envDoc(careSettings()))
	require.NoError(t, err)
	e.publishManifest(t, manifestV2JSON)
	rev, err := e.cat.GetRevision(context.Background(), "care", 1)
	require.NoError(t, err)
	require.Equal(t, 1, rev.SettingsVersion)
	return e, draftsOf(e)
}

func changesByPath(cs []catalog.DraftChange) map[string]catalog.DraftChange {
	out := map[string]catalog.DraftChange{}
	for _, c := range cs {
		out[c.Kind+":"+c.Path] = c
	}
	return out
}

func detailCodes(ds []domain.Detail) map[string]string {
	out := map[string]string{}
	for _, d := range ds {
		out[d.Field] = d.Code
	}
	return out
}

// A draft that changes a var, puts a label and writes an ingress: staged,
// read back, reviewed per kind with nothing blocking, published as r2 of
// the same release with the new configuration, latest moved to it, the
// label where the draft put it, the ingress written and the draft gone;
// new sessions through latest run r2, through the ingress r1.
// prodIngress is a public ingress fixed on r1.
var prodIngress = catalog.Ingress{Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 1}}

func TestDraft_StageReviewPublish(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)
	s := careSettings()
	s.Vars["FRONT_PROMPT"] = "Be thorough."
	e.clock.Advance(time.Minute)
	staged, err := d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: s,
		Labels: map[string]int{"stable": 1}, Ingresses: map[string]*catalog.Ingress{"prod": &prodIngress}, Note: "thorough"})
	require.NoError(t, err)
	assert.Equal(t, 1, staged.Version)
	assert.Equal(t, "emp-1", staged.UpdatedBy)
	assert.Equal(t, T0.Add(time.Minute), staged.UpdatedAt)

	got, err := d.get.Do(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, "Be thorough.", got.Settings.Vars["FRONT_PROMPT"])
	assert.Equal(t, "thorough", got.Note)

	r, err := d.review.Do(ctx, "care")
	require.NoError(t, err)
	assert.Empty(t, r.Blocks)
	assert.Nil(t, r.Release, "the release does not change")
	byPath := changesByPath(r.Changes)
	assert.Len(t, r.Changes, 3)
	assert.Equal(t, catalog.DraftChange{Kind: "configuration", Path: "var.FRONT_PROMPT", From: "Be brief.", To: "Be thorough.", Scopes: []string{"app"}}, byPath["configuration:var.FRONT_PROMPT"])
	assert.Equal(t, catalog.DraftChange{Kind: "label", Path: "stable", From: nil, To: 1}, byPath["label:stable"])
	want := prodIngress
	want.Name = "prod"
	assert.Equal(t, catalog.DraftChange{Kind: "ingress", Path: "prod", From: nil, To: want.Normalized()}, byPath["ingress:prod"])

	e.clock.Advance(time.Minute)
	rev, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, 2, rev.Number)
	assert.Equal(t, "0.1.0-dev.1", rev.ReleaseVersion, "the release the newest revision runs")
	assert.Equal(t, 2, rev.SettingsVersion)
	assert.Equal(t, "emp-1", rev.CreatedBy)
	assert.Equal(t, T0.Add(2*time.Minute), rev.CreatedAt)
	assert.Equal(t, "thorough", rev.Note, "no publish note: the draft's own")

	_, err = d.get.Do(ctx, "care")
	assert.True(t, domain.HasCode(err, "not_found.draft"), "%v", err)
	stable, err := e.cat.GetLabel(context.Background(), "care", "stable")
	require.NoError(t, err)
	assert.Equal(t, 1, stable.Revision)
	prod, err := e.cat.GetIngress(context.Background(), "care", "prod")
	require.NoError(t, err)
	assert.Equal(t, catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 1}, prod.Target, "the draft's ingress is written")
	live, err := e.getSettings.Do(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, 2, live.Version)

	created, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Ingress: "prod", Params: v2Inputs})
	require.NoError(t, err)
	assert.Equal(t, 1, created.Session.Revision, "the ingress prod, published with the draft, is fixed on r1")
	assert.Equal(t, "Be brief.", pinnedVars(t, created.Session)["FRONT_PROMPT"])
	created, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: v2Inputs})
	require.NoError(t, err)
	assert.Equal(t, 2, created.Session.Revision, "latest follows the published revision")
	latest, err := e.cat.GetLabel(context.Background(), "care", catalog.LabelLatest)
	require.NoError(t, err)
	assert.Equal(t, 2, latest.Revision, "latest moved to the published revision")

	gone, err := d.discard.Do(ctx, "care")
	require.NoError(t, err)
	assert.False(t, gone, "nothing to discard")
}

// What blocks a publish is in the review, with the field, and the publish
// refuses it (req.invalid.draft) and writes nothing.
func TestDraft_BlocksRefuseThePublish(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)
	s := careSettings()
	delete(s.Vars, "FRONT_PROMPT")
	_, err := d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: s,
		Labels: map[string]int{"stable": 9, "next": 2},
		Ingresses: map[string]*catalog.Ingress{
			"nope": {Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 9}},
			"one":  {Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressSplit, Split: []catalog.IngressShare{{Revision: 7, Weight: 50}, {Label: "gone", Weight: 50}}}},
		}})
	require.NoError(t, err)

	r, err := d.review.Do(ctx, "care")
	require.NoError(t, err)
	codes := detailCodes(r.Blocks)
	assert.Equal(t, "required", codes["var.FRONT_PROMPT"], "a required var the configuration drops")
	assert.Equal(t, "not_found", codes["labels.stable"], "a label to a revision that does not exist")
	assert.NotContains(t, codes, "labels.next", "r2 is the revision this publish mints")
	assert.Equal(t, "not_found", codes["ingresses.nope.target.revision"], "an ingress fixed on a revision that does not exist")
	assert.Equal(t, "not_found", codes["ingresses.one.target.split[0].revision"])
	assert.Equal(t, "not_found", codes["ingresses.one.target.split[1].label"])

	_, err = d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care"})
	require.True(t, domain.HasCode(err, catalog.CodeInvalidDraft), "%v", err)
	assert.Equal(t, codes, detailCodes(domain.As(err).Details), "the publish refuses with the review's blocks")
	revs, err := e.cat.ListRevisions(context.Background(), "care")
	require.NoError(t, err)
	assert.Len(t, revs, 1, "nothing published")
	_, err = d.get.Do(ctx, "care")
	require.NoError(t, err, "the draft stays")

	gone, err := d.discard.Do(ctx, "care")
	require.NoError(t, err)
	assert.True(t, gone)
}

// A configuration published under a draft (a direct put) makes it stale:
// the stage and the publish refuse it, naming the bases and the fields
// that moved; the review shows it as a block.
func TestDraft_StaleBase(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)
	_, err := d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: careSettings()})
	require.NoError(t, err)

	moved := careSettings()
	moved.Vars["TONE"] = "terse"
	_, err = e.putSettings.Do(as(service), envDoc(moved))
	require.NoError(t, err)

	r, err := d.review.Do(ctx, "care")
	require.NoError(t, err)
	codes := detailCodes(r.Blocks)
	assert.Equal(t, "stale", codes["base_settings"])
	assert.Equal(t, "moved", codes["settings.var.TONE"], "the field that moved under the draft")

	_, err = d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care"})
	require.True(t, domain.HasCode(err, catalog.CodeDraftStale), "%v", err)
	assert.False(t, domain.IsRetryable(err))

	_, err = d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: careSettings()})
	require.True(t, domain.HasCode(err, catalog.CodeDraftStale), "%v", err)
	codes = detailCodes(domain.As(err).Details)
	assert.Equal(t, "stale", codes["base_settings"])
	assert.Equal(t, "moved", codes["settings.var.TONE"])

	_, err = d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 2, BaseRevision: 1, Settings: moved})
	require.NoError(t, err, "reloaded onto the new base")
	rev, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, 2, rev.Number)
	assert.Equal(t, 2, rev.SettingsVersion, "unchanged against the live record: no new configuration, a revision of it on latest")
}

// A draft that moves the code release reviews the declaration diff from
// the release the newest revision runs, blocks on what the new release
// needs, and publishes on it.
func TestDraft_ReleaseMove(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)
	manifest := strings.Replace(manifestV2JSON, `"vars": {`, `"vars": {"NEW": {"type": "string", "required": true},`, 1)
	digest := domain.BundleHash(json.RawMessage(manifest), []byte("js-2"))
	_, _, err := e.cat.PutBuild(context.Background(), catalog.Build{App: "care", Digest: digest, Manifest: json.RawMessage(manifest), Artifact: []byte("js-2"), CreatedAt: T0})
	require.NoError(t, err)
	rel, err := e.cat.CreateRelease(context.Background(), catalog.Release{App: "care", Version: "0.2.0", Digest: digest, CreatedAt: T0})
	require.NoError(t, err)

	_, err = d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: careSettings(), Release: rel.Version})
	require.NoError(t, err)
	r, err := d.review.Do(ctx, "care")
	require.NoError(t, err)
	require.NotNil(t, r.Release)
	assert.Equal(t, "0.1.0-dev.1", r.Release.From)
	assert.Equal(t, "0.2.0", r.Release.To)
	require.Len(t, r.Release.Diff.Vars.Added, 1)
	assert.Equal(t, "NEW", r.Release.Diff.Vars.Added[0].Name)
	assert.Equal(t, catalog.DraftChange{Kind: "release", Path: "release", From: "0.1.0-dev.1", To: "0.2.0"}, changesByPath(r.Changes)["release:release"])
	assert.Equal(t, "required", detailCodes(r.Blocks)["var.NEW"], "the new release needs a var the configuration lacks")

	s := careSettings()
	s.Vars["NEW"] = "x"
	_, err = d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: s, Release: rel.Version})
	require.NoError(t, err)
	rev, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, "0.2.0", rev.ReleaseVersion)
	assert.Equal(t, 2, rev.Number)
}

// Staging validates the draft's shape; a literal credential is redacted on
// every read and a redacted one sent back keeps the draft's value.
func TestDraft_StageShapeAndRedaction(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)
	_, err := d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: careSettings(),
		Labels: map[string]int{"Bad Label": 1, "latest": 1, "zero": 0},
		Ingresses: map[string]*catalog.Ingress{"one": {Target: catalog.IngressTarget{Kind: "ramp"}},
			"two": {Target: catalog.IngressTarget{Kind: catalog.IngressSplit, Split: []catalog.IngressShare{{Revision: 1, Weight: 40}}}}, catalog.IngressLatest: nil}})
	require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	codes := detailCodes(domain.As(err).Details)
	assert.Equal(t, "pattern", codes["labels.Bad Label"])
	assert.Equal(t, "reserved", codes["labels.latest"])
	assert.Equal(t, "range", codes["labels.zero"])
	assert.Equal(t, "enum", codes["ingresses.one.target.kind"])
	assert.Equal(t, "sum", codes["ingresses.two.target.split"])
	assert.Equal(t, "reserved", codes["ingresses.latest"], "latest is never deleted")

	s := careSettings()
	s.Model = &domain.ModelConfig{Model: "m", APIKey: "sk-draft-secret"}
	staged, err := d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: s})
	require.NoError(t, err)
	assert.Empty(t, staged.Settings.Model.APIKey, "redacted in the answer")
	got, err := d.get.Do(ctx, "care")
	require.NoError(t, err)
	assert.Empty(t, got.Settings.Model.APIKey, "and on a read")
	r, err := d.review.Do(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, domain.Redacted, changesByPath(r.Changes)["configuration:app.model.api_key"].To, "and in the review")

	s.Model.APIKey = domain.Redacted
	_, err = d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: s, Note: "again"})
	require.NoError(t, err)
	raw, err := e.cat.GetDraft(context.Background(), "care")
	require.NoError(t, err)
	assert.Equal(t, "sk-draft-secret", raw.Settings.Model.APIKey, "the redacted value keeps the draft's")
}

// The publisher's note is the minted revision's (over the draft's own); a
// draft that mints nothing leaves the newest revision's note as it was.
func TestDraft_PublishNote(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)
	s := careSettings()
	s.Vars["TONE"] = "terse"
	_, err := d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: s, Note: "the draft's"})
	require.NoError(t, err)
	rev, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care", Note: "terse for the launch"})
	require.NoError(t, err)
	assert.Equal(t, "terse for the launch", rev.Note)
	got, err := e.cat.GetRevision(context.Background(), "care", rev.Number)
	require.NoError(t, err)
	assert.Equal(t, "terse for the launch", got.Note, "stored")

	_, err = d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 2, BaseRevision: 2, Settings: s, Labels: map[string]int{"stable": 2}})
	require.NoError(t, err)
	reused, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care", Note: "only a label"})
	require.NoError(t, err)
	assert.Equal(t, 2, reused.Number, "nothing minted")
	assert.Equal(t, "terse for the launch", reused.Note, "the reused revision keeps its note")
}

// An ingress is reviewed against the labels the app will have once the
// draft's moves apply, and whole (catalog.Ingress.Details) even when the
// draft reached the store some other way.
func TestDraft_IngressReview(t *testing.T) {
	e := newEnv(t)
	s := careSettings()
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	e.publishManifest(t, manifestV2JSON)
	d := draftsOf(e)
	ctx := as(employee)
	_, err = d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: s,
		Labels: map[string]int{"canary": 1},
		Ingresses: map[string]*catalog.Ingress{
			"ramp": {Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressSplit,
				Split: []catalog.IngressShare{{Label: "canary", Weight: 10}, {Label: "stable", Weight: 90}}}},
			"agent": {Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 9}},
		}})
	require.NoError(t, err)
	r, err := d.review.Do(ctx, "care")
	require.NoError(t, err)
	codes := detailCodes(r.Blocks)
	assert.NotContains(t, codes, "ingresses.ramp.kind", "ramp is http by default")
	assert.Equal(t, "not_found", codes["ingresses.agent.target.revision"], "r9 is no revision of the app")
	assert.NotContains(t, codes, "ingresses.ramp.target.split[0].label", "canary is a label the draft puts")
	assert.Equal(t, "not_found", codes["ingresses.ramp.target.split[1].label"], "stable is no label of the app")

	raw, err := e.cat.GetDraft(context.Background(), "care")
	require.NoError(t, err)
	raw.Labels, raw.Ingresses = nil, map[string]*catalog.Ingress{"ramp": {Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressRevision}}}
	_, err = e.cat.PutDraft(context.Background(), raw)
	require.NoError(t, err)
	r, err = d.review.Do(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"ingresses.ramp.target.revision": "required"}, detailCodes(r.Blocks), "Ingress.Details' details block")
	_, err = d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care"})
	require.True(t, domain.HasCode(err, catalog.CodeInvalidDraft), "%v", err)
	_, err = e.cat.GetIngress(context.Background(), "care", "ramp")
	assert.True(t, domain.HasCode(err, "not_found.ingress"), "a refused publish writes no ingress: %v", err)
}
