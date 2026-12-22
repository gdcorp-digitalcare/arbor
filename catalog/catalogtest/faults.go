package catalogtest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ops is every catalog.Store method by name, each called with arguments
// that would write (or read) something on a live store: the done-context
// scenario and the fault scenarios call them all.
func ops(s catalog.Store) map[string]func(ctx context.Context) error {
	build := careBuild("d1")
	return map[string]func(ctx context.Context) error{
		"PutBuild":   func(ctx context.Context) error { _, _, err := s.PutBuild(ctx, build); return err },
		"GetBuild":   func(ctx context.Context) error { _, err := s.GetBuild(ctx, "care", "d1"); return err },
		"ListBuilds": func(ctx context.Context) error { _, err := s.ListBuilds(ctx, ""); return err },
		"CreateRelease": func(ctx context.Context) error {
			_, err := s.CreateRelease(ctx, catalog.Release{App: "care", Version: "1.0.0", Digest: "d1", CreatedAt: T0})
			return err
		},
		"GetRelease":   func(ctx context.Context) error { _, err := s.GetRelease(ctx, "care", "1.0.0"); return err },
		"ListReleases": func(ctx context.Context) error { _, err := s.ListReleases(ctx, ""); return err },
		"CreateRevision": func(ctx context.Context) error {
			_, err := s.CreateRevision(ctx, catalog.Revision{App: "care", ReleaseVersion: "1.0.0", Settings: domain.AppSettings{App: "care"}, CreatedAt: T0})
			return err
		},
		"GetRevision":   func(ctx context.Context) error { _, err := s.GetRevision(ctx, "care", 1); return err },
		"ListRevisions": func(ctx context.Context) error { _, err := s.ListRevisions(ctx, ""); return err },
		"PutLabel": func(ctx context.Context) error {
			return s.PutLabel(ctx, catalog.Label{App: "care", Label: "latest", Revision: 1, UpdatedAt: T0})
		},
		"DeleteLabel": func(ctx context.Context) error { _, err := s.DeleteLabel(ctx, "care", "stable"); return err },
		"PutIngress":  func(ctx context.Context) error { return s.PutIngress(ctx, prodIngress()) },
		"GetIngress":  func(ctx context.Context) error { _, err := s.GetIngress(ctx, "care", "prod"); return err },
		"ListIngresses": func(ctx context.Context) error {
			_, err := s.ListIngresses(ctx, "")
			return err
		},
		"DeleteIngress": func(ctx context.Context) error {
			_, err := s.DeleteIngress(ctx, "care", "dev", "op-1", T0)
			return err
		},
		"IngressLog": func(ctx context.Context) error { _, err := s.IngressLog(ctx, "care", "prod"); return err },
		"PublishBuild": func(ctx context.Context) error {
			_, err := s.PublishBuild(ctx, catalog.BuildPublish{Build: build, Version: "1.0.0", Settings: domain.AppSettings{App: "care"}, Label: "latest"})
			return err
		},
		"ReviseRelease": func(ctx context.Context) error {
			_, err := s.ReviseRelease(ctx, catalog.Revise{App: "care", Release: "1.0.0", Settings: domain.AppSettings{App: "care"}, Label: "latest", CreatedAt: T0})
			return err
		},
		"GetLabel":   func(ctx context.Context) error { _, err := s.GetLabel(ctx, "care", "latest"); return err },
		"ListLabels": func(ctx context.Context) error { _, err := s.ListLabels(ctx, ""); return err },
		"PutAppSettingsDoc": func(ctx context.Context) error {
			_, err := s.PutAppSettingsDoc(ctx, catalog.SettingsDoc{App: "care", Kind: catalog.SettingsEnvironment, Doc: []byte(`{}`), UpdatedAt: T0})
			return err
		},
		"GetAppSettings": func(ctx context.Context) error { _, err := s.GetAppSettings(ctx, "care"); return err },
		"GetAppSettingsDoc": func(ctx context.Context) error {
			_, err := s.GetAppSettingsDoc(ctx, "care", catalog.SettingsOverrides)
			return err
		},
		"PutPrompt": func(ctx context.Context) error {
			_, _, err := s.PutPrompt(ctx, catalog.Prompt{App: "care", ID: "intro", Text: "hello", CreatedAt: T0})
			return err
		},
		"GetPrompt":          func(ctx context.Context) error { _, err := s.GetPrompt(ctx, "care", "intro", 1); return err },
		"ListPrompts":        func(ctx context.Context) error { _, err := s.ListPrompts(ctx, "care"); return err },
		"ListPromptVersions": func(ctx context.Context) error { _, err := s.ListPromptVersions(ctx, "care", "intro"); return err },
		"TagPrompt": func(ctx context.Context) error {
			return s.TagPrompt(ctx, catalog.PromptTag{App: "care", ID: "intro", Tag: "stable", Version: 1})
		},
		"UntagPrompt":   func(ctx context.Context) error { _, err := s.UntagPrompt(ctx, "care", "intro", "stable"); return err },
		"ResolvePrompt": func(ctx context.Context) error { _, err := s.ResolvePrompt(ctx, "care", "intro", ""); return err },
		"PutPriceSheet": func(ctx context.Context) error {
			return s.PutPriceSheet(ctx, catalog.PriceSheet{Sheet: []byte("x"), UpdatedAt: T0})
		},
		"GetPriceSheet": func(ctx context.Context) error { _, err := s.GetPriceSheet(ctx); return err },
		"ListTunables":  func(ctx context.Context) error { _, err := s.ListTunables(ctx); return err },
		"PutTunable": func(ctx context.Context) error {
			return s.PutTunable(ctx, domain.TunableMaxCalls, domain.TunableValue{Value: "3", UpdatedAt: T0})
		},
		"DeleteTunable": func(ctx context.Context) error { return s.DeleteTunable(ctx, domain.TunableMaxCalls) },
		"PutProvider":   func(ctx context.Context) error { return s.PutProvider(ctx, cfProvider()) },
		"GetProvider":   func(ctx context.Context) error { _, err := s.GetProvider(ctx, "cf"); return err },
		"ListProviders": func(ctx context.Context) error { _, err := s.ListProviders(ctx); return err },
		"DeleteProvider": func(ctx context.Context) error {
			_, err := s.DeleteProvider(ctx, "local")
			return err
		},
		"PutConnectionRecipe": func(ctx context.Context) error { return s.PutConnectionRecipe(ctx, jiraRecipe()) },
		"AddConnectionRecipe": func(ctx context.Context) error {
			r := jiraRecipe()
			r.Name = "github"
			_, err := s.AddConnectionRecipe(ctx, r)
			return err
		},
		"GetConnectionRecipe": func(ctx context.Context) error {
			_, err := s.GetConnectionRecipe(ctx, "atlassian")
			return err
		},
		"ListConnectionRecipes": func(ctx context.Context) error { _, err := s.ListConnectionRecipes(ctx); return err },
		"DeleteConnectionRecipe": func(ctx context.Context) error {
			_, err := s.DeleteConnectionRecipe(ctx, "microsoft")
			return err
		},
		"RecordSpend": func(ctx context.Context) error {
			_, err := s.RecordSpend(ctx, catalog.SpendRecord{Session: "s1", App: "care", Revision: 1, Opened: T0, ModelMicros: 1})
			return err
		},
		"SpendRecorded": func(ctx context.Context) error { _, err := s.SpendRecorded(ctx, []string{"s1"}); return err },
		"ReadSpend":     func(ctx context.Context) error { _, err := s.ReadSpend(ctx, "care", time.Time{}); return err },
		"ReadSpendHours": func(ctx context.Context) error {
			_, err := s.ReadSpendHours(ctx, "care", time.Time{})
			return err
		},
		"GetDraft":    func(ctx context.Context) error { _, err := s.GetDraft(ctx, "care"); return err },
		"PutDraft":    func(ctx context.Context) error { _, err := s.PutDraft(ctx, liveDraft(ctx, s)); return err },
		"DeleteDraft": func(ctx context.Context) error { _, err := s.DeleteDraft(ctx, "care"); return err },
		"PublishDraft": func(ctx context.Context) error {
			_, err := s.PublishDraft(ctx, storedDraftPublish(ctx, s))
			return err
		},
	}
}

// liveDraft is a draft of care on its live bases, read without failing:
// a read the store refuses leaves a zero base, and the put itself is what
// the caller tests.
func liveDraft(ctx context.Context, s catalog.Store) catalog.Draft {
	d := catalog.Draft{App: "care", Settings: domain.AppSettings{App: "care", Vars: map[string]string{"TONE": "terse"}}, UpdatedAt: T0}
	if set, err := s.GetAppSettings(ctx, "care"); err == nil {
		d.BaseSettings = set.Version
	}
	if revs, err := s.ListRevisions(ctx, "care"); err == nil && len(revs) > 0 {
		d.BaseRevision = revs[len(revs)-1].Number
	}
	return d
}

// storedDraftPublish is a publish of care's stored draft on v1, read
// without failing as liveDraft is.
func storedDraftPublish(ctx context.Context, s catalog.Store) catalog.PublishDraftCmd {
	cmd := catalog.PublishDraftCmd{Draft: catalog.Draft{App: "care"}, Release: "1.0.0", CreatedAt: T0}
	if d, err := s.GetDraft(ctx, "care"); err == nil {
		cmd.Draft = d
	}
	if set, err := s.GetAppSettings(ctx, "care"); err == nil {
		cmd.SettingsVersion = set.Version
	}
	return cmd
}

// writeOrder is the order the writes run in so each finds what it needs
// (a release its build, a revision its release, a tag its prompt).
var writeOrder = []string{"PutBuild", "CreateRelease", "CreateRevision", "PutLabel", "PublishBuild", "ReviseRelease", "PutAppSettingsDoc", "PutDraft", "PublishDraft", "PutPrompt", "TagPrompt", "PutPriceSheet", "PutTunable", "RecordSpend", "PutIngress", "DeleteIngress", "PutProvider", "PutConnectionRecipe", "AddConnectionRecipe"}

func sortedNames(m map[string]func(ctx context.Context) error) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// assertEmpty checks that nothing was written.
func assertEmpty(t *testing.T, s catalog.Store) {
	t.Helper()
	ctx := context.Background()
	builds, err := s.ListBuilds(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, builds)
	rels, err := s.ListReleases(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, rels)
	revs, err := s.ListRevisions(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, revs)
	labels, err := s.ListLabels(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, labels)
	ingresses, err := s.ListIngresses(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, ingresses)
	_, err = s.GetAppSettings(ctx, "care")
	assert.True(t, domain.HasCode(err, "not_found.app_settings"), "%v", err)
	prompts, err := s.ListPrompts(ctx, "care")
	require.NoError(t, err)
	assert.Empty(t, prompts)
	_, err = s.GetPriceSheet(ctx)
	assert.True(t, domain.HasCode(err, "not_found.price_sheet"), "%v", err)
	tun, err := s.ListTunables(ctx)
	require.NoError(t, err)
	assert.Empty(t, tun)
	provs, err := s.ListProviders(ctx)
	require.NoError(t, err)
	assert.Empty(t, provs)
	recipes, err := s.ListConnectionRecipes(ctx)
	require.NoError(t, err)
	assert.Empty(t, recipes)
	spend, err := s.ReadSpend(ctx, "", time.Time{})
	require.NoError(t, err)
	assert.Empty(t, spend)
	_, err = s.GetDraft(ctx, "care")
	assert.True(t, domain.HasCode(err, "not_found.draft"), "%v", err)
}

// testDoneContext: every method refuses a done context as unavailable
// (retryable), and none of the refused writes changed anything.
func testDoneContext(t *testing.T, s catalog.Store) {
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	all := ops(s)
	for _, name := range sortedNames(all) {
		err := all[name](dead)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", name, err)
	}
	assertEmpty(t, s)
}

// RunDown runs the scenario of a store that cannot be reached, on every
// store: open gives a fresh store and what takes it down (the memory
// store's Unavailable, a closed database, a closed pool). A store that is
// down answers every call unavailable and retryable, never internal: the
// caller may try again, and the edge answers 503, not 500. It calls every
// method of the interface (ops, checked against it).
func RunDown(t *testing.T, open func(t *testing.T) (s catalog.Store, down func())) {
	t.Run("DownIsUnavailable", func(t *testing.T) {
		s, down := open(t)
		ctx := context.Background()
		all := ops(s)
		require.Equal(t, reflect.TypeOf((*catalog.Store)(nil)).Elem().NumMethod(), len(all), "ops names every method of the store")
		require.NoError(t, all["PutBuild"](ctx))
		down()
		for _, name := range sortedNames(all) {
			err := all[name](ctx)
			assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", name, err)
			assert.True(t, domain.IsRetryable(err), "%s is retryable: %v", name, err)
		}
	})
}

// RunProgrammingError runs the scenario of a call that fails for a reason
// that is not the store's availability, on the SQL stores: open gives a
// fresh store and what corrupts the tunables (a raw statement through the
// test's handle, making a column unreadable as the Go type the store scans
// it into). The store's read fails in its own code, not at the database,
// and that is internal and not retryable: reported as unavailable it would
// be retried forever and read as an outage.
func RunProgrammingError(t *testing.T, open func(t *testing.T) (s catalog.Store, corrupt func(t *testing.T))) {
	t.Run("ScanErrorIsInternal", func(t *testing.T) {
		s, corrupt := open(t)
		ctx := context.Background()
		require.NoError(t, s.PutTunable(ctx, domain.TunableMaxResidents, domain.TunableValue{Value: "64", UpdatedAt: T0, By: "ops"}))
		corrupt(t)
		_, err := s.ListTunables(ctx)
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, "internal"), "%v", err)
		assert.False(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
		assert.False(t, domain.IsRetryable(err), "a programming error is never retried: %v", err)
		require.NoError(t, s.PutTunable(ctx, domain.TunableIdleHibernate, domain.TunableValue{Value: "3m", UpdatedAt: T0}), "the store is up")
	})
}

// Faulty is the in-memory store's failure controls (catalog/store/memory).
type Faulty interface {
	catalog.Store
	// Unavailable makes every call fail unavailable while down.
	Unavailable(down bool)
	// FailNext fails the next call of the named method once with err (nil:
	// the store's unavailable error), changing nothing.
	FailNext(op string, err error)
	// FailWhen fails every call for which fail returns non-nil, with that
	// error; nil clears it.
	FailWhen(fail func(op string) error)
}

// RunFaults runs the failure-mode scenarios against fresh stores from open.
func RunFaults(t *testing.T, open func(t *testing.T) Faulty) {
	t.Helper()
	for name, fn := range map[string]func(*testing.T, Faulty){
		"UnavailableRefusesEverything": testUnavailable,
		"FailNextFailsOneCallOnce":     testFailNext,
		"FailWhenFailsWhatItNames":     testFailWhen,
		"PublishFailsAtEachWrite":      testPublishFaults,
		"PublishDraftFailsAtEachWrite": testPublishDraftFaults,
	} {
		t.Run(name, func(t *testing.T) { fn(t, open(t)) })
	}
}

func testUnavailable(t *testing.T, s Faulty) {
	ctx := context.Background()
	s.Unavailable(true)
	all := ops(s)
	for _, name := range sortedNames(all) {
		err := all[name](ctx)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", name, err)
		assert.True(t, domain.IsRetryable(err), "%s: unavailable is retryable", name)
	}
	s.Unavailable(false)
	assertEmpty(t, s)
	for _, name := range writeOrder {
		require.NoError(t, all[name](ctx), "%s works again once the store is back", name)
	}
}

func testFailNext(t *testing.T, s Faulty) {
	ctx := context.Background()
	all := ops(s)
	s.FailNext("PutBuild", nil)
	err := all["PutBuild"](ctx)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "a nil error is the store's unavailable: %v", err)
	_, err = s.GetBuild(ctx, "care", "d1")
	assert.True(t, domain.HasCode(err, "not_found.build"), "the failed put changed nothing: %v", err)
	require.NoError(t, all["PutBuild"](ctx), "one shot")

	boom := errors.New("boom")
	s.FailNext("GetBuild", boom)
	require.NoError(t, all["ListBuilds"](ctx), "only the named method fails")
	assert.ErrorIs(t, all["GetBuild"](ctx), boom, "with the error given")
	require.NoError(t, all["GetBuild"](ctx))

	// every write, failed once each, changes nothing; then each lands
	for _, name := range writeOrder[1:] {
		s.FailNext(name, nil)
		assert.True(t, domain.HasCode(all[name](ctx), domain.CodeUnavailable), name)
	}
	revs, err := s.ListRevisions(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, revs)
	_, err = s.GetPriceSheet(ctx)
	assert.True(t, domain.HasCode(err, "not_found.price_sheet"), "%v", err)
	_, err = s.GetProvider(ctx, "cf")
	assert.True(t, domain.HasCode(err, "not_found.provider"), "%v", err)
	_, err = s.GetConnectionRecipe(ctx, "atlassian")
	assert.True(t, domain.HasCode(err, domain.CodeRecipeNotFound), "%v", err)
	for _, name := range writeOrder[1:] {
		require.NoError(t, all[name](ctx), name)
	}

	// armed twice: two calls fail
	s.FailNext("ListTunables", nil)
	s.FailNext("ListTunables", nil)
	assert.Error(t, all["ListTunables"](ctx))
	assert.Error(t, all["ListTunables"](ctx))
	require.NoError(t, all["ListTunables"](ctx))
}

func testFailWhen(t *testing.T, s Faulty) {
	ctx := context.Background()
	Publish(t, s, "care", raw(`{"app":"care"}`), []byte("js"))
	digest := domain.BundleHash(raw(`{"app":"care"}`), []byte("js"))
	refused := domain.Unavailable("catalog refused", nil)
	var asked []string
	s.FailWhen(func(op string) error {
		asked = append(asked, op)
		if op == "GetBuild" {
			return nil
		}
		return refused
	})
	b, err := s.GetBuild(ctx, "care", digest)
	require.NoError(t, err, "the call the func lets through works")
	assert.Equal(t, []byte("js"), b.Artifact)
	code, err := catalog.CodeOf(s).Code(ctx, "care", digest)
	require.NoError(t, err, "code by digest is GetBuild only")
	assert.Equal(t, digest, code.Digest)

	all := ops(s)
	for _, name := range sortedNames(all) {
		if name == "GetBuild" {
			continue
		}
		err := all[name](ctx)
		assert.ErrorIs(t, err, refused, name)
	}
	assert.Contains(t, asked, "ListTunables", "the func is asked with the method's name")

	s.FailWhen(nil)
	_, err = s.GetLabel(ctx, "care", "latest")
	require.NoError(t, err, "a nil func clears it")
	revs, err := s.ListRevisions(ctx, "care")
	require.NoError(t, err)
	assert.Len(t, revs, 1, "the refused writes changed nothing")
}

// testPublishFaults: the publishing operations fail through the same hooks
// at each internal write ("<op>/<stage>"), and a failed one leaves nothing
// it would have written; the retry makes each thing once.
func testPublishFaults(t *testing.T, s Faulty) {
	ctx := context.Background()
	stages := []string{catalog.StageBuild, catalog.StageRelease, catalog.StageRevision, catalog.StageLabel}
	for i, stage := range stages {
		app := fmt.Sprintf("app%d", i)
		s.FailNext("PublishBuild/"+stage, nil)
		_, err := s.PublishBuild(ctx, publishOf(app, "d1", "1.0.0", domain.AppSettings{}, "latest"))
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", stage, err)
		assert.Empty(t, appRows(t, s, app), "failed at %s: nothing written", stage)
		got, err := s.PublishBuild(ctx, publishOf(app, "d1", "1.0.0", domain.AppSettings{}, "latest"))
		require.NoError(t, err, "one shot")
		assert.True(t, got.BuildCreated && got.ReleaseCreated && got.RevisionCreated && got.Moved)
	}

	boom := errors.New("boom")
	var asked []string
	s.FailWhen(func(op string) error {
		asked = append(asked, op)
		if op == "ReviseRelease/"+catalog.StageLabel {
			return boom
		}
		return nil
	})
	settings, err := catalog.PutSettingsAs(ctx, s, catalog.SettingsEnvironment, domain.AppSettings{App: "app0", UpdatedAt: T0})
	require.NoError(t, err)
	before := appRows(t, s, "app0")
	asked = nil
	_, err = s.ReviseRelease(ctx, reviseOf("app0", "1.0.0", settings, "latest"))
	assert.ErrorIs(t, err, boom)
	assert.Equal(t, []string{"ReviseRelease", "ReviseRelease/" + catalog.StageRevision, "ReviseRelease/" + catalog.StageLabel}, asked)
	assert.Equal(t, before, appRows(t, s, "app0"), "the revision it made before the label failed is gone")
	s.FailWhen(nil)
	got, err := s.ReviseRelease(ctx, reviseOf("app0", "1.0.0", settings, "latest"))
	require.NoError(t, err)
	assert.Equal(t, 2, got.Revision.Number, "the retry mints the one revision")
}
