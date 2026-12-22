package usecase_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A write that may come before an app's first release (a settings
// document, a draft staged or patched, a prompt) creates a record under
// the app's name, so it follows the one rule for every app's name
// (domain.CheckAppName); a read of an unknown name stays not_found.
func TestWritesBeforeTheFirstReleaseFollowTheAppNameRule(t *testing.T) {
	e := newEnv(t)
	ctx := as(employee)
	writes := map[string]func(app string) error{
		"settings": func(app string) error {
			_, err := e.putSettings.Do(ctx, usecase.PutAppSettingsCmd{App: app, Kind: catalog.SettingsEnvironment, Doc: json.RawMessage(`{}`)})
			return err
		},
		"stage": func(app string) error {
			_, err := usecase.StageDraft{Coord: e.cat, Clock: e.clock}.Do(ctx, usecase.StageDraftCmd{App: app})
			return err
		},
		"patch": func(app string) error {
			_, err := usecase.PatchDraft{Coord: e.cat, Clock: e.clock}.Do(ctx, usecase.PatchDraftCmd{App: app, Overlay: domain.Overlay{}})
			return err
		},
		"prompt": func(app string) error {
			_, err := usecase.PutPrompt{Prompts: e.cat, Clock: e.clock}.Do(ctx, usecase.PutPromptCmd{App: app, ID: "intro", Text: "Hello."})
			return err
		},
	}
	for what, write := range writes {
		for app, code := range map[string]string{"": "required", "x": "format", "Care": "format", "care-": "format", "ca--re": "format", "ca.re": "format"} {
			err := write(app)
			require.Error(t, err, "%s %q", what, app)
			assert.True(t, domain.HasCode(err, "req.invalid"), "%s %q: %v", what, app, err)
			e := domain.As(err)
			assert.Equal(t, domain.AppNameRule, e.Reason, "%s %q", what, app)
			require.Len(t, e.Details, 1, "%s %q", what, app)
			assert.Equal(t, "app", e.Details[0].Field, "%s %q", what, app)
			assert.Equal(t, code, e.Details[0].Code, "%s %q", what, app)
		}
		// a good name passes the check (what the write's own payload lacks is
		// refused on its own field)
		if err := write("care"); err != nil {
			for _, d := range domain.As(err).Details {
				assert.NotEqual(t, "app", d.Field, "%s: %v", what, err)
			}
		}
	}
}
