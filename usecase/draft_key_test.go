package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// stageTerse stages care's draft with TONE set to tone.
func stageTerse(t *testing.T, d drafts, ctx context.Context, base int, tone string) {
	t.Helper()
	s := careSettings()
	s.Vars["TONE"] = tone
	_, err := d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: base, BaseRevision: base, Settings: s, Note: "staged"})
	require.NoError(t, err)
}

// A publish under a key records it on the revision it mints, and a repeat
// of it (its draft gone) answers that revision: the same number, no second
// revision, no second settings version.
func TestDraft_PublishKeyRepeatAnswersTheRevision(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)
	stageTerse(t, d, ctx, 1, "terse")
	rev, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care", Note: "n", Key: "k-1"})
	require.NoError(t, err)
	assert.Equal(t, 2, rev.Number)
	assert.Equal(t, "k-1", rev.PublishKey)

	again, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care", Note: "n", Key: "k-1"})
	require.NoError(t, err)
	assert.Equal(t, rev, again, "the same revision")
	noNote, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care", Key: "k-1"})
	require.NoError(t, err)
	assert.Equal(t, rev.Number, noNote.Number, "no note given: any note is the same publish")

	revs, err := e.cat.ListRevisions(context.Background(), "care")
	require.NoError(t, err)
	assert.Len(t, revs, 2, "no second revision")
	live, err := e.cat.GetAppSettings(context.Background(), "care")
	require.NoError(t, err)
	assert.Equal(t, 2, live.Version, "no second settings version")
}

// The repeat is the same caller's: another subject, or another note, under
// the key is conflict.idempotency_key, and writes nothing.
func TestDraft_PublishKeyOfAnotherUseIsRefused(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)
	stageTerse(t, d, ctx, 1, "terse")
	_, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care", Note: "n", Key: "k-1"})
	require.NoError(t, err)

	_, err = d.publish.Do(as(service), usecase.PublishDraftCmd{App: "care", Note: "n", Key: "k-1"})
	assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "another subject: %v", err)
	_, err = d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care", Note: "other", Key: "k-1"})
	assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "another note: %v", err)

	// with a new draft staged, the key is still the first publish's
	stageTerse(t, d, ctx, 2, "warm")
	_, err = d.publish.Do(as(service), usecase.PublishDraftCmd{App: "care", Key: "k-1"})
	assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "%v", err)
	revs, err := e.cat.ListRevisions(context.Background(), "care")
	require.NoError(t, err)
	assert.Len(t, revs, 2, "nothing minted")
	_, err = e.cat.GetDraft(context.Background(), "care")
	require.NoError(t, err, "the new draft stays")
}

// racingStore publishes the draft once under the command first, as an
// earlier attempt of the same publish would have, then runs the call: the
// retry that races the first finds its draft gone.
type racingStore struct {
	catalog.Store
	raced bool
}

func (r *racingStore) PublishDraft(ctx context.Context, cmd catalog.PublishDraftCmd) (catalog.Revision, error) {
	if !r.raced {
		r.raced = true
		if _, err := r.Store.PublishDraft(ctx, cmd); err != nil {
			return catalog.Revision{}, err
		}
	}
	return r.Store.PublishDraft(ctx, cmd)
}

// A retry that raced the first (the draft gone between its review and its
// write: conflict.draft_stale or not_found.draft) looks for the key again
// and answers the first attempt's revision.
func TestDraft_PublishKeyRacingRetryFindsTheKey(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)
	stageTerse(t, d, ctx, 1, "terse")
	racing := &racingStore{Store: e.cat}
	review := usecase.ReviewDraft{Coord: racing}
	publish := usecase.PublishDraft{Review: review, Clock: e.clock}

	rev, err := publish.Do(ctx, usecase.PublishDraftCmd{App: "care", Key: "k-race"})
	require.NoError(t, err)
	assert.Equal(t, 2, rev.Number)
	assert.Equal(t, "k-race", rev.PublishKey)
	revs, err := e.cat.ListRevisions(context.Background(), "care")
	require.NoError(t, err)
	assert.Len(t, revs, 2)

	// the same race without a key is the refusal it always was
	stageTerse(t, d, ctx, 2, "warm")
	racing.raced = false
	_, err = publish.Do(ctx, usecase.PublishDraftCmd{App: "care"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "not_found.draft") || domain.HasCode(err, catalog.CodeDraftStale), "%v", err)
}

// A publish that mints no revision (only a label moved) keeps no key: its
// retry stays not_found.draft.
func TestDraft_PublishKeyOfAPublishThatMintsNothing(t *testing.T) {
	e, d := draftCare(t)
	ctx := as(employee)
	_, err := d.stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: careSettings(), Labels: map[string]int{"stable": 1}})
	require.NoError(t, err)
	rev, err := d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care", Key: "k-label"})
	require.NoError(t, err)
	assert.Equal(t, 1, rev.Number, "nothing minted: the newest revision")
	assert.Equal(t, "", rev.PublishKey)

	_, err = d.publish.Do(ctx, usecase.PublishDraftCmd{App: "care", Key: "k-label"})
	assert.True(t, domain.HasCode(err, "not_found.draft"), "%v", err)
	revs, err := e.cat.ListRevisions(context.Background(), "care")
	require.NoError(t, err)
	assert.Len(t, revs, 1)
}
