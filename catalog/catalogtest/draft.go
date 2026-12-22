package catalogtest

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Drafts (catalog.Drafts) and their publish (catalog.Publishing
// PublishDraft): one draft per app, refused when its base moved; a
// publish is one operation, all or nothing, and two racing for one draft
// mint once.

// draftOf is a draft of app on the given bases proposing settings.
func draftOf(app string, baseSettings, baseRevision int, settings domain.AppSettings) catalog.Draft {
	settings.App = app
	return catalog.Draft{App: app, BaseSettings: baseSettings, BaseRevision: baseRevision, Settings: settings,
		Labels: map[string]int{}, UpdatedBy: "op-1", UpdatedAt: T0}
}

// draftApp publishes app's build d1 (v1, r1 with the app's settings as
// they are, latest on r1) and returns its revision.
func draftApp(t *testing.T, s catalog.Store, app string) catalog.Revision {
	t.Helper()
	ctx := context.Background()
	set, err := s.GetAppSettings(ctx, app)
	if domain.HasCode(err, "not_found.app_settings") {
		set, err = domain.AppSettings{App: app}, nil
	}
	require.NoError(t, err)
	pub, err := s.PublishBuild(ctx, publishOf(app, "d1", "1.0.0", set, catalog.LabelLatest))
	require.NoError(t, err)
	return pub.Revision
}

// release2 tags a second build of app as release 2.0.0.
func release2(t *testing.T, s catalog.Store, app string) catalog.Release {
	t.Helper()
	ctx := context.Background()
	_, _, err := s.PutBuild(ctx, appBuild(app, "d2"))
	require.NoError(t, err)
	rel, err := s.CreateRelease(ctx, catalog.Release{App: app, Version: "2.0.0", Digest: "d2", CreatedAt: T0})
	require.NoError(t, err)
	return rel
}

// draftState is everything a draft publish could change of app, as one
// comparable text.
func draftState(t *testing.T, s catalog.Store, app string) string {
	t.Helper()
	ctx := context.Background()
	out := appRows(t, s, app)
	if set, err := s.GetAppSettings(ctx, app); err == nil {
		out += fmt.Sprintf("settings #%d %v\n", set.Version, set.Vars)
	} else {
		require.True(t, domain.HasCode(err, "not_found.app_settings"), "%v", err)
	}
	if d, err := s.GetDraft(ctx, app); err == nil {
		out += fmt.Sprintf("draft %d\n", d.Version)
	} else {
		require.True(t, domain.HasCode(err, "not_found.draft"), "%v", err)
	}
	return out
}

// testDrafts: a draft is created, replaced (its version bumped) and
// deleted, round-trips whole, and is the app's own.
func testDrafts(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	_, err := s.GetDraft(ctx, "care")
	assert.True(t, domain.HasCode(err, "not_found.draft"), "%v", err)

	in := draftOf("care", 0, 0, domain.AppSettings{
		Roles:           map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
		Vars:            map[string]string{"TONE": "warm"},
		Prompts:         map[string]domain.PromptValue{"style": domain.PromptPointer("store:style@latest")},
		AppWideSettings: domain.AppWideSettings{Lifetime: &domain.LifetimeConfig{Max: domain.Duration(time.Hour)}}})
	in.Release = "3.0.0"
	in.Labels = map[string]int{"stable": 2, "old": catalog.LabelRemove}
	prod := prodIngress()
	in.Ingresses = map[string]*catalog.Ingress{"prod": &prod, "gone": nil}
	in.Note = "tone and a split"
	stored, err := s.PutDraft(ctx, in)
	require.NoError(t, err)
	want := in
	want.Version = 1
	assert.Equal(t, want, stored, "the draft as stored, version 1")
	got, err := s.GetDraft(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, want, got, "it round-trips whole")

	in.Note, in.UpdatedAt = "replaced", T0.Add(time.Minute)
	in.Labels = nil
	in.Ingresses = nil
	stored, err = s.PutDraft(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, 2, stored.Version, "a put replaces the draft and bumps its version")
	got, err = s.GetDraft(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, "replaced", got.Note)
	assert.Empty(t, got.Labels)
	assert.Empty(t, got.Ingresses)
	assert.Equal(t, T0.Add(time.Minute), got.UpdatedAt)

	_, err = s.GetDraft(ctx, "other")
	assert.True(t, domain.HasCode(err, "not_found.draft"), "a draft is its app's own: %v", err)
	other, err := s.PutDraft(ctx, draftOf("other", 0, 0, domain.AppSettings{}))
	require.NoError(t, err)
	assert.Equal(t, 1, other.Version, "versions count per app")

	gone, err := s.DeleteDraft(ctx, "care")
	require.NoError(t, err)
	assert.True(t, gone)
	gone, err = s.DeleteDraft(ctx, "care")
	require.NoError(t, err)
	assert.False(t, gone, "deleting nothing is no error")
	_, err = s.GetDraft(ctx, "care")
	assert.True(t, domain.HasCode(err, "not_found.draft"), "%v", err)
	_, err = s.GetDraft(ctx, "other")
	require.NoError(t, err, "the other app's draft stays")

	again, err := s.PutDraft(ctx, draftOf("care", 0, 0, domain.AppSettings{}))
	require.NoError(t, err)
	assert.Equal(t, 1, again.Version, "a new draft after a delete starts over")
}

// testDraftStale: a put whose base is not the live settings version or
// the newest revision is conflict.draft_stale, naming the base that
// moved, and writes nothing.
func testDraftStale(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	_, err := s.PutDraft(ctx, draftOf("care", 0, 0, domain.AppSettings{}))
	require.NoError(t, err)

	set, err := catalog.PutSettingsAs(ctx, s, catalog.SettingsEnvironment, domain.AppSettings{App: "care", UpdatedAt: T0})
	require.NoError(t, err)
	before := draftState(t, s, "care")
	_, err = s.PutDraft(ctx, draftOf("care", 0, 0, domain.AppSettings{}))
	require.True(t, domain.HasCode(err, catalog.CodeDraftStale), "%v", err)
	assert.False(t, domain.IsRetryable(err), "the caller reloads the draft onto the new base")
	assert.Equal(t, []string{"base_settings"}, detailFields(err))
	assert.Equal(t, before, draftState(t, s, "care"), "refused: nothing written")

	_, err = s.PutDraft(ctx, draftOf("care", set.Version, 0, domain.AppSettings{}))
	require.NoError(t, err, "on the live base")

	rev := draftApp(t, s, "care")
	_, err = s.PutDraft(ctx, draftOf("care", set.Version, 0, domain.AppSettings{}))
	require.True(t, domain.HasCode(err, catalog.CodeDraftStale), "%v", err)
	assert.Equal(t, []string{"base_revision"}, detailFields(err))
	_, err = s.PutDraft(ctx, draftOf("care", 0, rev.Number+1, domain.AppSettings{}))
	require.True(t, domain.HasCode(err, catalog.CodeDraftStale), "%v", err)
	assert.Equal(t, []string{"base_settings", "base_revision"}, detailFields(err), "both moved: both named")
	_, err = s.PutDraft(ctx, draftOf("care", set.Version, rev.Number, domain.AppSettings{}))
	require.NoError(t, err)
}

func detailFields(err error) []string {
	var out []string
	if e := domain.As(err); e != nil {
		for _, d := range e.Details {
			out = append(out, d.Field)
		}
	}
	return out
}

// publishCmd is a publish of the stored draft of app on release.
func publishCmd(t *testing.T, s catalog.Store, app string, release string) catalog.PublishDraftCmd {
	t.Helper()
	d, err := s.GetDraft(context.Background(), app)
	require.NoError(t, err)
	live := 0
	if set, err := s.GetAppSettings(context.Background(), app); err == nil {
		live = set.Version
	}
	return catalog.PublishDraftCmd{Draft: d, Release: release, SettingsVersion: live,
		Requirements: []domain.Detail{{Field: "vars.X", Code: "unused", Message: "x"}}, CreatedAt: T0.Add(time.Hour), CreatedBy: "op-1"}
}

// testPublishDraft: a draft that changes the configuration writes it as a
// new settings version, mints a revision on the chosen release with that
// snapshot and its requirements, moves latest to it and the draft's labels
// where they say (one removed), and deletes the draft.
func testPublishDraft(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	r1 := draftApp(t, s, "care")
	require.NoError(t, s.PutLabel(ctx, catalog.Label{App: "care", Label: "old", Revision: r1.Number, UpdatedAt: T0}))
	rel2 := release2(t, s, "care")

	d := draftOf("care", 0, r1.Number, domain.AppSettings{Vars: map[string]string{"TONE": "terse"}})
	d.Labels = map[string]int{"stable": r1.Number, "next": r1.Number + 1, "old": catalog.LabelRemove}
	_, err := s.PutDraft(ctx, d)
	require.NoError(t, err)

	cmd := publishCmd(t, s, "care", rel2.Version)
	cmd.Note = "terse, on v2"
	rev, err := s.PublishDraft(ctx, cmd)
	require.NoError(t, err)
	assert.Equal(t, r1.Number+1, rev.Number, "a revision is minted")
	assert.Equal(t, "terse, on v2", rev.Note, "with the publisher's note")
	assert.Equal(t, rel2.Version, rev.ReleaseVersion, "on the chosen release")
	assert.Equal(t, 1, rev.SettingsVersion, "of the configuration written")
	assert.Equal(t, "terse", rev.Settings.Vars["TONE"], "the snapshot is the draft's configuration")
	assert.Equal(t, []domain.Detail{{Field: "vars.X", Code: "unused", Message: "x"}}, rev.Requirements)
	assert.Equal(t, "op-1", rev.CreatedBy)
	assert.Equal(t, T0.Add(time.Hour), rev.CreatedAt)
	got, err := s.GetRevision(ctx, "care", rev.Number)
	require.NoError(t, err)
	assert.Equal(t, rev, got)

	live, err := s.GetAppSettings(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, 1, live.Version)
	assert.Equal(t, "terse", live.Vars["TONE"])
	assert.Equal(t, T0.Add(time.Hour), live.UpdatedAt, "the configuration is stamped with the publish's time")

	assert.Equal(t, "build d1\nbuild d2\nrelease 1.0.0 d1 \"n-d1\"\nrelease 2.0.0 d2 \"\"\nrevision r1 1.0.0 s0\nrevision r2 2.0.0 s1\n"+
		"label latest r2\nlabel next r2\nlabel stable r1\ningress latest label:latest kind=http outbound=false public=true log=1\n", appRows(t, s, "care"),
		"latest on the new revision, stable and next where the draft put them, old removed")
	_, err = s.GetDraft(ctx, "care")
	assert.True(t, domain.HasCode(err, "not_found.draft"), "the draft is gone: %v", err)
}

// testPublishDraftReuse: a draft that changes neither the configuration
// nor the release mints nothing and moves only its labels; one that
// changes only the release mints a revision of the live configuration
// without writing a settings version.
func testPublishDraftReuse(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	set, err := catalog.PutSettingsAs(ctx, s, catalog.SettingsEnvironment, domain.AppSettings{App: "care", Vars: map[string]string{"TONE": "warm"}, UpdatedAt: T0})
	require.NoError(t, err)
	r1 := draftApp(t, s, "care")
	require.Equal(t, set.Version, r1.SettingsVersion)

	d := draftOf("care", set.Version, r1.Number, set)
	d.Labels = map[string]int{"stable": r1.Number}
	_, err = s.PutDraft(ctx, d)
	require.NoError(t, err)
	reuse := publishCmd(t, s, "care", r1.ReleaseVersion)
	reuse.Note = "only labels"
	rev, err := s.PublishDraft(ctx, reuse)
	require.NoError(t, err)
	assert.Equal(t, r1, rev, "labels only: the newest revision, unchanged (its note too)")
	assert.Equal(t, "build d1\nrelease 1.0.0 d1 \"n-d1\"\nrevision r1 1.0.0 s1\nlabel latest r1\nlabel stable r1\ningress latest label:latest kind=http outbound=false public=true log=1\nsettings #1 map[TONE:warm]\n",
		draftState(t, s, "care"), "no settings version, no revision; the draft is gone")

	rel2 := release2(t, s, "care")
	_, err = s.PutDraft(ctx, draftOf("care", set.Version, r1.Number, set))
	require.NoError(t, err)
	rev, err = s.PublishDraft(ctx, publishCmd(t, s, "care", rel2.Version))
	require.NoError(t, err)
	assert.Equal(t, 2, rev.Number)
	assert.Equal(t, rel2.Version, rev.ReleaseVersion)
	assert.Equal(t, set.Version, rev.SettingsVersion, "the release alone: the live configuration, no new version")
	live, err := s.GetAppSettings(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, set.Version, live.Version)
	p, err := s.GetLabel(ctx, "care", catalog.LabelLatest)
	require.NoError(t, err)
	assert.Equal(t, 2, p.Revision, "latest follows the minted revision")

	// a configuration put directly since the newest revision: a draft
	// equal to it mints a revision of it, writing no settings version
	set2, err := catalog.PutSettingsAs(ctx, s, catalog.SettingsEnvironment, domain.AppSettings{App: "care", Vars: map[string]string{"TONE": "terse"}, UpdatedAt: T0})
	require.NoError(t, err)
	_, err = s.PutDraft(ctx, draftOf("care", set2.Version, rev.Number, set2))
	require.NoError(t, err)
	rev3, err := s.PublishDraft(ctx, publishCmd(t, s, "care", rel2.Version))
	require.NoError(t, err)
	assert.Equal(t, 3, rev3.Number)
	assert.Equal(t, set2.Version, rev3.SettingsVersion)
	live, err = s.GetAppSettings(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, set2.Version, live.Version, "no new settings version")
}

// testPublishDraftRefusals: each refusal writes nothing.
func testPublishDraftRefusals(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	_, err := s.PublishDraft(ctx, catalog.PublishDraftCmd{Draft: catalog.Draft{App: "care", Version: 1}, Release: "1.0.0"})
	assert.True(t, domain.HasCode(err, catalog.CodeDraftStale), "no draft: what was reviewed is gone: %v", err)

	r1 := draftApp(t, s, "care")
	_, err = s.PutDraft(ctx, draftOf("care", 0, r1.Number, domain.AppSettings{Vars: map[string]string{"TONE": "terse"}}))
	require.NoError(t, err)
	refused := func(name string, cmd catalog.PublishDraftCmd, code string) {
		t.Helper()
		before := draftState(t, s, "care")
		_, err := s.PublishDraft(ctx, cmd)
		require.True(t, domain.HasCode(err, code), "%s: %v", name, err)
		assert.Equal(t, before, draftState(t, s, "care"), "%s: nothing written", name)
	}

	cmd := publishCmd(t, s, "care", r1.ReleaseVersion)
	_, err = s.PutDraft(ctx, cmd.Draft) // replaced since the review
	require.NoError(t, err)
	refused("replaced", cmd, catalog.CodeDraftStale)

	cmd = publishCmd(t, s, "care", "9.0.0")
	refused("missing release", cmd, "not_found.release")

	cmd = publishCmd(t, s, "care", r1.ReleaseVersion)
	cmd.SettingsVersion = 3
	refused("settings read at another version", cmd, catalog.CodeSettingsMoved)
	_, err = s.PublishDraft(ctx, cmd)
	assert.True(t, domain.IsRetryable(err), "settings moved is retryable: read again")

	for _, labels := range []map[string]int{{"stable": 7}, {catalog.LabelLatest: r1.Number}, {"stable": 0}} {
		d, err := s.GetDraft(ctx, "care")
		require.NoError(t, err)
		d.Labels = labels
		_, err = s.PutDraft(ctx, d)
		require.NoError(t, err)
		refused(fmt.Sprintf("labels %v", labels), publishCmd(t, s, "care", r1.ReleaseVersion), catalog.CodeInvalidDraft)
	}

	_, err = catalog.PutSettingsAs(ctx, s, catalog.SettingsEnvironment, domain.AppSettings{App: "care", UpdatedAt: T0})
	require.NoError(t, err) // published under the draft
	refused("stale base", publishCmd(t, s, "care", r1.ReleaseVersion), catalog.CodeDraftStale)
	_, err = s.PublishDraft(ctx, publishCmd(t, s, "care", r1.ReleaseVersion))
	assert.Equal(t, []string{"base_settings"}, detailFields(err))
	assert.False(t, domain.IsRetryable(err))
}

// testPublishDraftAllOrNothing: a publish cancelled before each of its
// internal writes leaves nothing it would have written, the draft
// included; the retry publishes it once.
func testPublishDraftAllOrNothing(t *testing.T, s catalog.Store) {
	st, ok := s.(Staged)
	require.True(t, ok, "the store has a stage hook")
	stages := []string{catalog.StageSettings, catalog.StageRevision, catalog.StageLabel, catalog.StageIngress, catalog.StageDraft}
	for i, stage := range stages {
		app := fmt.Sprintf("app%d", i)
		r1 := draftApp(t, s, app)
		d := draftOf(app, 0, r1.Number, domain.AppSettings{Vars: map[string]string{"TONE": "terse"}})
		d.Labels = map[string]int{"stable": r1.Number}
		d.Ingresses = map[string]*catalog.Ingress{"front": {Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: r1.Number}}}
		_, err := s.PutDraft(context.Background(), d)
		require.NoError(t, err)
		before := draftState(t, s, app)

		ctx, cancel := context.WithCancel(context.Background())
		var seen []string
		st.OnStage(func(op, at string) {
			seen = append(seen, op+"/"+at)
			if at == stage {
				cancel()
			}
		})
		_, err = s.PublishDraft(ctx, publishCmd(t, s, app, r1.ReleaseVersion))
		st.OnStage(nil)
		cancel()
		require.Error(t, err, stage)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", stage, err)
		assert.Equal(t, stages[:i+1], stageNames(seen), "the stages run in order up to the failed one")
		assert.Equal(t, before, draftState(t, s, app), "cancelled at %s: nothing written", stage)

		rev, err := s.PublishDraft(context.Background(), publishCmd(t, s, app, r1.ReleaseVersion))
		require.NoError(t, err)
		assert.Equal(t, 2, rev.Number, "the retry publishes it once")
	}
}

// testPublishDraftConcurrent: two publishes of one app's draft, racing:
// exactly one revision is minted, and the other is conflict.draft_stale.
func testPublishDraftConcurrent(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	r1 := draftApp(t, s, "care")
	_, err := s.PutDraft(ctx, draftOf("care", 0, r1.Number, domain.AppSettings{Vars: map[string]string{"TONE": "terse"}}))
	require.NoError(t, err)
	cmd := publishCmd(t, s, "care", r1.ReleaseVersion)

	const n = 2
	var wg sync.WaitGroup
	revs := make([]catalog.Revision, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			revs[i], errs[i] = s.PublishDraft(ctx, cmd)
		}()
	}
	wg.Wait()
	won, stale := 0, 0
	for i := range n {
		switch {
		case errs[i] == nil:
			won++
			assert.Equal(t, 2, revs[i].Number)
		case domain.HasCode(errs[i], catalog.CodeDraftStale):
			stale++
		default:
			t.Fatalf("unexpected: %v", errs[i])
		}
	}
	assert.Equal(t, 1, won, "one publish")
	assert.Equal(t, 1, stale, "the other finds its draft gone")
	all, err := s.ListRevisions(ctx, "care")
	require.NoError(t, err)
	assert.Len(t, all, 2, "exactly one revision minted")
	live, err := s.GetAppSettings(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, 1, live.Version, "one settings version written")
}

// testPublishDraftKey: a publish under a key records it on the revision it
// mints, in the revision's own read; a publish with none records "".
func testPublishDraftKey(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	r1 := draftApp(t, s, "care")
	assert.Equal(t, "", r1.PublishKey, "a revision made another way has no key")
	_, err := s.PutDraft(ctx, draftOf("care", 0, r1.Number, domain.AppSettings{Vars: map[string]string{"TONE": "terse"}}))
	require.NoError(t, err)
	cmd := publishCmd(t, s, "care", r1.ReleaseVersion)
	cmd.Key = "k-1"
	rev, err := s.PublishDraft(ctx, cmd)
	require.NoError(t, err)
	assert.Equal(t, "k-1", rev.PublishKey)
	got, err := s.GetRevision(ctx, "care", rev.Number)
	require.NoError(t, err)
	assert.Equal(t, "k-1", got.PublishKey)
	all, err := s.ListRevisions(ctx, "care")
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, "", all[0].PublishKey)
	assert.Equal(t, "k-1", all[1].PublishKey)

	_, err = s.PutDraft(ctx, draftOf("care", rev.SettingsVersion, rev.Number, domain.AppSettings{Vars: map[string]string{"TONE": "warm"}}))
	require.NoError(t, err)
	third, err := s.PublishDraft(ctx, publishCmd(t, s, "care", r1.ReleaseVersion))
	require.NoError(t, err)
	assert.Equal(t, "", third.PublishKey, "a publish with no key records none")
}

// testPublishDraftKeyUnique: a key names one revision of an app: a second
// publish under it is conflict.idempotency_key and writes nothing (its draft
// stays), another key or another app's same key is fine.
func testPublishDraftKeyUnique(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	r1 := draftApp(t, s, "care")
	_, err := s.PutDraft(ctx, draftOf("care", 0, r1.Number, domain.AppSettings{Vars: map[string]string{"TONE": "terse"}}))
	require.NoError(t, err)
	cmd := publishCmd(t, s, "care", r1.ReleaseVersion)
	cmd.Key = "k-1"
	rev, err := s.PublishDraft(ctx, cmd)
	require.NoError(t, err)

	_, err = s.PutDraft(ctx, draftOf("care", rev.SettingsVersion, rev.Number, domain.AppSettings{Vars: map[string]string{"TONE": "warm"}}))
	require.NoError(t, err)
	before := draftState(t, s, "care")
	again := publishCmd(t, s, "care", r1.ReleaseVersion)
	again.Key = "k-1"
	_, err = s.PublishDraft(ctx, again)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeIdempotencyKey), "%v", err)
	assert.Equal(t, before, draftState(t, s, "care"), "refused: nothing written, the draft stays")
	all, err := s.ListRevisions(ctx, "care")
	require.NoError(t, err)
	assert.Len(t, all, 2)

	again.Key = "k-2"
	third, err := s.PublishDraft(ctx, again)
	require.NoError(t, err)
	assert.Equal(t, 3, third.Number)
	assert.Equal(t, "k-2", third.PublishKey)

	other := draftApp(t, s, "desk")
	_, err = s.PutDraft(ctx, draftOf("desk", 0, other.Number, domain.AppSettings{Vars: map[string]string{"TONE": "terse"}}))
	require.NoError(t, err)
	oc := publishCmd(t, s, "desk", other.ReleaseVersion)
	oc.Key = "k-1"
	_, err = s.PublishDraft(ctx, oc)
	require.NoError(t, err, "the key is unique per app")
}

// testPublishDraftKeyConcurrent: two publishes of one draft under one key,
// released together by a barrier: one revision is minted, it holds the key,
// and the other is refused, not a second revision.
func testPublishDraftKeyConcurrent(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	r1 := draftApp(t, s, "care")
	_, err := s.PutDraft(ctx, draftOf("care", 0, r1.Number, domain.AppSettings{Vars: map[string]string{"TONE": "terse"}}))
	require.NoError(t, err)
	cmd := publishCmd(t, s, "care", r1.ReleaseVersion)
	cmd.Key = "k-race"

	const n = 2
	var ready, wg sync.WaitGroup
	start := make(chan struct{})
	revs := make([]catalog.Revision, n)
	errs := make([]error, n)
	for i := range n {
		ready.Add(1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			ready.Done()
			<-start
			revs[i], errs[i] = s.PublishDraft(ctx, cmd)
		}()
	}
	ready.Wait()
	close(start)
	wg.Wait()
	won := 0
	for i := range n {
		switch {
		case errs[i] == nil:
			won++
			assert.Equal(t, 2, revs[i].Number)
			assert.Equal(t, "k-race", revs[i].PublishKey)
		case domain.HasCode(errs[i], catalog.CodeDraftStale), domain.HasCode(errs[i], domain.CodeIdempotencyKey), domain.HasCode(errs[i], "not_found.draft"):
		default:
			t.Fatalf("unexpected: %v", errs[i])
		}
	}
	assert.Equal(t, 1, won, "one publish")
	all, err := s.ListRevisions(ctx, "care")
	require.NoError(t, err)
	require.Len(t, all, 2, "exactly one revision minted")
	assert.Equal(t, "k-race", all[1].PublishKey)
}

// testPublishDraftFaults: the memory store's fault hooks reach a draft
// publish's internal writes ("PublishDraft/<stage>"), each leaving nothing.
func testPublishDraftFaults(t *testing.T, s Faulty) {
	ctx := context.Background()
	for i, stage := range []string{catalog.StageSettings, catalog.StageRevision, catalog.StageLabel, catalog.StageIngress, catalog.StageDraft} {
		app := fmt.Sprintf("app%d", i)
		r1 := draftApp(t, s, app)
		d := draftOf(app, 0, r1.Number, domain.AppSettings{Vars: map[string]string{"TONE": "terse"}})
		d.Labels = map[string]int{"stable": r1.Number}
		d.Ingresses = map[string]*catalog.Ingress{"front": {Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: r1.Number}}}
		_, err := s.PutDraft(ctx, d)
		require.NoError(t, err)
		before := draftState(t, s, app)
		s.FailNext("PublishDraft/"+stage, nil)
		_, err = s.PublishDraft(ctx, publishCmd(t, s, app, r1.ReleaseVersion))
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", stage, err)
		assert.Equal(t, before, draftState(t, s, app), "failed at %s: nothing written", stage)
		_, err = s.PublishDraft(ctx, publishCmd(t, s, app, r1.ReleaseVersion))
		require.NoError(t, err, "one shot")
	}
}

// testPublishDraftOverrides: a draft is a whole proposed configuration and
// its publish writes the overrides document only, as the patch over the
// defaults and the environment merged (SettingsPatch): what the draft
// changed, null for what it removed. The defaults and the environment
// documents are untouched, the effective settings are the draft's, and a
// later defaults put still shows through where the overrides say nothing.
func testPublishDraftOverrides(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	putDoc(t, s, "care", catalog.SettingsDefaults, `{"role":{"user":["customer"]},"app":{"budget":{"session_micros":5}},"var":{"TONE":"warm","GONE":"x"}}`, T0)
	putDoc(t, s, "care", catalog.SettingsEnvironment, `{"var":{"REGION":"eu"}}`, T0)
	r1 := draftApp(t, s, "care")
	live, err := s.GetAppSettings(ctx, "care")
	require.NoError(t, err)
	require.Equal(t, 2, live.Version)

	proposed := live
	proposed.Vars = map[string]string{"TONE": "terse", "REGION": "eu"} // TONE changed, GONE removed
	proposed.Budget = &domain.BudgetConfig{SessionMicros: 5, SoftPct: 60}
	_, err = s.PutDraft(ctx, draftOf("care", live.Version, r1.Number, proposed))
	require.NoError(t, err)
	rev, err := s.PublishDraft(ctx, publishCmd(t, s, "care", r1.ReleaseVersion))
	require.NoError(t, err)
	assert.Equal(t, 3, rev.SettingsVersion, "one more document version")

	over, err := s.GetAppSettingsDoc(ctx, "care", catalog.SettingsOverrides)
	require.NoError(t, err)
	assert.Equal(t, 1, over.Version)
	assert.JSONEq(t, `{"app":{"budget":{"soft_pct":60}},"var":{"TONE":"terse","GONE":null}}`, string(over.Doc), "only what the draft changed")
	assert.Equal(t, "op-1", over.UpdatedBy)
	def, err := s.GetAppSettingsDoc(ctx, "care", catalog.SettingsDefaults)
	require.NoError(t, err)
	assert.Equal(t, 1, def.Version, "the defaults are untouched")
	env, err := s.GetAppSettingsDoc(ctx, "care", catalog.SettingsEnvironment)
	require.NoError(t, err)
	assert.Equal(t, 1, env.Version, "the environment is untouched")

	live, err = s.GetAppSettings(ctx, "care")
	require.NoError(t, err)
	assert.True(t, catalog.SameConfiguration(proposed, live), "the effective settings are the draft's: %+v", live)
	assert.True(t, catalog.SameConfiguration(rev.Settings, live), "and the revision snapshots them")

	// a later deploy's defaults show through where the overrides say nothing
	putDoc(t, s, "care", catalog.SettingsDefaults, `{"role":{"user":["employee"]},"app":{"budget":{"session_micros":9}},"var":{"TONE":"warm","GONE":"x","NEW":"n"}}`, T0)
	live, err = s.GetAppSettings(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}, live.Roles)
	assert.Equal(t, map[string]string{"TONE": "terse", "REGION": "eu", "NEW": "n"}, live.Vars)
	assert.Equal(t, &domain.BudgetConfig{SessionMicros: 9, SoftPct: 60}, live.Budget)
}

// testDraftStaged: who staged each key of a draft and when is kept as
// given, round-trips, and a put replaces it whole.
func testDraftStaged(t *testing.T, s catalog.Store) {
	ctx := context.Background()
	in := draftOf("care", 0, 0, domain.AppSettings{Vars: map[string]string{"TONE": "warm"}})
	in.Staged = map[string]catalog.Staged{"var.TONE": {By: "ana", At: T0}, catalog.StagedRelease: {By: "service:quality", At: T0.Add(time.Second)}}
	stored, err := s.PutDraft(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, in.Staged, stored.Staged)
	got, err := s.GetDraft(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, in.Staged, got.Staged, "it round-trips")
	in.Staged = map[string]catalog.Staged{"var.TONE": {By: "bo", At: T0.Add(time.Minute)}}
	_, err = s.PutDraft(ctx, in)
	require.NoError(t, err)
	got, err = s.GetDraft(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, in.Staged, got.Staged, "a put replaces it whole")
	in.Staged = nil
	_, err = s.PutDraft(ctx, in)
	require.NoError(t, err)
	got, err = s.GetDraft(ctx, "care")
	require.NoError(t, err)
	assert.Empty(t, got.Staged)
}
