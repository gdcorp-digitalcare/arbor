package usecase_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// PatchDraft (docs/2026-10-23-design-overlay.md §3.2, §6: PATCH …/draft {overlay,
// note?}) merges keys into the app's draft.

func patcherOf(e *env) usecase.PatchDraft {
	return usecase.PatchDraft{Coord: e.cat, Clock: e.clock}
}

// With no draft, a patch creates one over the live configuration and the
// newest revision; a second patch merges into it (each key verbatim, the
// rest kept, null removing a key) and appends its note; the review lists
// the patched keys as the draft's changes, and the publish mints a
// revision with them.
func TestPatchDraft_MergesKeysIntoTheDraft(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)
	u := patcherOf(e)

	got, err := u.Do(ctx, usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{"var.TONE": "terse"}`), Note: "colder"})
	require.NoError(t, err)
	assert.Equal(t, 1, got.BaseSettings, "over the live configuration")
	assert.Equal(t, 1, got.BaseRevision, "and the newest revision")
	assert.Equal(t, "terse", got.Settings.Vars["TONE"])
	assert.Equal(t, "Be brief.", got.Settings.Vars["FRONT_PROMPT"], "a key the patch leaves is the live one")
	assert.Equal(t, careSettings().Roles, got.Settings.Roles)
	assert.Equal(t, "colder", got.Note)

	got, err = u.Do(ctx, usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{"actor.one.model.temperature": 0.4, "prompt.greeting": {"text": "Hello."}}`), Note: "warmer model"})
	require.NoError(t, err)
	assert.Equal(t, "terse", got.Settings.Vars["TONE"], "merged into the draft, not over the live configuration")
	require.NotNil(t, got.Settings.Actors["one"].Model)
	assert.Equal(t, 0.4, *got.Settings.Actors["one"].Model.Temperature)
	assert.Equal(t, domain.InlinePrompt("Hello."), got.Settings.Prompts["greeting"], "a text stays a text")
	assert.Equal(t, "colder\nwarmer model", got.Note, "the note appended")

	r, err := d.review.Do(ctx, "care")
	require.NoError(t, err)
	changes := changesByPath(r.Changes)
	assert.Contains(t, changes, "configuration:var.TONE")
	assert.Contains(t, changes, "configuration:actor.one.model.temperature")
	assert.Empty(t, r.Blocks)
	assert.Equal(t, "unused", detailCodes(r.Warnings)["prompt.greeting"], "a key naming nothing is the review's warning")

	got, err = u.Do(ctx, usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{"var.TONE": null, "prompt.greeting": null}`)})
	require.NoError(t, err)
	_, has := got.Settings.Vars["TONE"]
	assert.False(t, has, "null removes the key")
	assert.Empty(t, got.Settings.Prompts)
	assert.Equal(t, "colder\nwarmer model", got.Note, "no note, none appended")

	rev, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, 2, rev.Number)
	assert.Equal(t, 0.4, *rev.Settings.Actors["one"].Model.Temperature)
	assert.Equal(t, "colder\nwarmer model", rev.Note, "the draft's note")
}

// Patch answers whether the patch created the draft (PATCH …/draft's 201)
// or merged into one (200).
func TestPatchDraft_SaysWhetherItCreatedTheDraft(t *testing.T) {
	e, _ := draftCare(t)
	ctx := as(employee)
	u := patcherOf(e)

	got, created, err := u.Patch(ctx, usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{"var.TONE": "terse"}`)})
	require.NoError(t, err)
	assert.True(t, created, "no draft before: created")
	assert.Equal(t, "terse", got.Settings.Vars["TONE"])
	got, created, err = u.Patch(ctx, usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{"var.TONE": "warm"}`)})
	require.NoError(t, err)
	assert.False(t, created, "a draft pending: merged")
	assert.Equal(t, "warm", got.Settings.Vars["TONE"])
	_, created, err = u.Patch(ctx, usecase.PatchDraftCmd{App: "care"})
	require.Error(t, err)
	assert.False(t, created, "a refused patch created nothing")
}

// A patch the release refuses changes nothing: a key of the wrong kind
// (a tool the bundle does not declare) is req.invalid.settings naming the
// key, a var's value its spec refuses is refused too; a malformed key, a record field, a key outside the document or no
// key at all is req.invalid.params.
func TestPatchDraft_RefusesWhatTheReleaseDoesNotTake(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)
	u := patcherOf(e)
	_, err := u.Do(ctx, usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{"tool.nope.description": "x"}`)})
	require.True(t, domain.HasCode(err, domain.CodeInvalidSettings), "%v", err)
	assert.Equal(t, "unknown_tool", detailCodes(domain.As(err).Details)["tool.nope"])
	_, err = u.Do(ctx, usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{"var.TONE": "cold"}`)})
	require.True(t, domain.HasCode(err, "req.invalid"), "a var's value against its spec: %v", err)
	assert.Equal(t, "enum", detailCodes(domain.As(err).Details)["var.TONE"])
	_, err = d.get.Do(ctx, "care")
	assert.True(t, domain.HasCode(err, "not_found"), "no draft was made: %v", err)

	for name, o := range map[string]domain.Overlay{
		"none":           {},
		"a record field": overlayOf(t, `{"version": 3}`),
		"malformed":      overlayOf(t, `{"var..TONE": "x"}`),
		"outside":        overlayOf(t, `{"agents.one.model.model": "m"}`),
		"a bad shape":    overlayOf(t, `{"app.steps.cap": "many"}`),
	} {
		_, err := u.Do(ctx, usecase.PatchDraftCmd{App: "care", Overlay: o})
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%s: %v", name, err)
	}
}

// A prompt pointer the patch brings that does not resolve is refused;
// one the draft already held is the review's to block.
func TestPatchDraft_RefusesAPointerThatDoesNotResolve(t *testing.T) {
	e := newEnv(t)
	_, err := e.putSettings.Do(as(service), envDoc(careSettings()))
	require.NoError(t, err)
	e.publishManifest(t, promptManifest(""))
	e.putPrompt(t, "dm_intro", "DM v1")
	u := patcherOf(e)
	ctx := as(employee)

	_, err = u.Do(ctx, usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{"prompt.dm_intro": "store:dm_intro@gone"}`)})
	require.True(t, domain.HasCode(err, domain.CodeInvalidSettings), "%v", err)
	var fields []string
	for _, dt := range domain.As(err).Details {
		fields = append(fields, dt.Field)
	}
	assert.Equal(t, []string{"prompt.dm_intro"}, fields, "only the patched key, not the bundle's own tone@stable")

	got, err := u.Do(ctx, usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{"prompt.dm_intro": "store:dm_intro"}`)})
	require.NoError(t, err)
	assert.Equal(t, domain.PromptPointer("store:dm_intro"), got.Settings.Prompts["dm_intro"])
	raw, err := json.Marshal(got.Settings.Prompts)
	require.NoError(t, err)
	assert.JSONEq(t, `{"dm_intro": "store:dm_intro"}`, string(raw))
}
