package usecase_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A draft keeps who staged each key and when: a PATCH stamps the keys it
// touches, a PUT of the whole draft the keys whose value it changes, the
// other keys keeping who staged them; the review carries each change's
// stamp, and a stage made for someone (a promote: the quality service)
// stamps them.
func TestADraftKeepsWhoStagedEachKey(t *testing.T) {
	e, d := draftCare(t)
	ana := domain.Identity{Subject: "ana", Audience: domain.AudienceEmployee, Scopes: employee.Scopes}
	bo := domain.Identity{Subject: "bo", Audience: domain.AudienceEmployee, Scopes: employee.Scopes}
	t1 := e.clock.Now()

	_, err := patcherOf(e).Do(as(ana), usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{"var.TONE": "terse", "actor.one.model.temperature": 0.4}`)})
	require.NoError(t, err)
	got, err := d.get.Do(as(employee), "care")
	require.NoError(t, err)
	assert.Equal(t, map[string]catalog.Staged{"var.TONE": {By: "ana", At: t1}, "actor.one.model.temperature": {By: "ana", At: t1}}, got.Staged)

	// bo puts the whole draft back with one key changed and the release
	e.clock.Advance(time.Minute)
	t2 := e.clock.Now()
	next := got.Settings
	next.Vars = map[string]string{}
	for k, v := range got.Settings.Vars {
		next.Vars[k] = v
	}
	next.Vars["TONE"] = "warm again"
	_, err = d.stage.Do(as(bo), usecase.StageDraftCmd{App: "care", BaseSettings: got.BaseSettings, BaseRevision: got.BaseRevision, Settings: next, Release: "1.0.0"})
	require.NoError(t, err)
	got, err = d.get.Do(as(employee), "care")
	require.NoError(t, err)
	assert.Equal(t, catalog.Staged{By: "bo", At: t2}, got.Staged["var.TONE"], "the key the put changed")
	assert.Equal(t, catalog.Staged{By: "ana", At: t1}, got.Staged["actor.one.model.temperature"], "a key it left keeps who staged it")
	assert.Equal(t, catalog.Staged{By: "bo", At: t2}, got.Staged[catalog.StagedRelease])

	r, err := d.review.Do(as(employee), "care")
	require.NoError(t, err)
	changes := changesByPath(r.Changes)
	assert.Equal(t, "ana", r.Staged[catalog.StagedKey(changes["configuration:actor.one.model.temperature"])].By)
	assert.Equal(t, "bo", r.Staged[catalog.StagedKey(changes["configuration:var.TONE"])].By)
	assert.Equal(t, "bo", r.Staged[catalog.StagedRelease].By)

	// a stage made for the quality service is stamped as its
	_, err = patcherOf(e).Do(as(ana), usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{"var.TONE": "terse"}`), By: "quality"})
	require.NoError(t, err)
	got, err = d.get.Do(as(employee), "care")
	require.NoError(t, err)
	assert.Equal(t, "quality", got.Staged["var.TONE"].By)
}
