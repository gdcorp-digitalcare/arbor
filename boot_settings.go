package arbor

import (
	"context"
	"log/slog"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// putSettingsIfChanged puts settings as the app's environment document
// through the PutAppSettings use case, unless the stored environment
// document already says the same (catalog.SameSettingsDoc): then the
// effective settings are returned untouched. A restart that puts the same
// settings file again (an embedded app's, a --settings file) so bumps no
// version, and the revision publish after it reuses latest's revision
// instead of minting one.
func (a *App) putSettingsIfChanged(ctx context.Context, settings domain.AppSettings) (usecase.PutAppSettingsResult, error) {
	doc := catalog.SettingsDocOf(settings)
	if old, err := a.Stores.Catalog.GetAppSettingsDoc(ctx, settings.App, catalog.SettingsEnvironment); err == nil && catalog.SameSettingsDoc(old.Doc, doc) {
		live, err := a.Stores.Catalog.GetAppSettings(ctx, settings.App)
		if err != nil {
			return usecase.PutAppSettingsResult{}, err
		}
		a.Telemetry.Logger().InfoContext(ctx, "app settings unchanged", slog.String(string(telemetry.KeyBundleApp), live.App), slog.Int("settings.version", live.Version))
		return usecase.PutAppSettingsResult{AppSettings: live}, nil
	}
	stored, err := a.PutAppSettings.Do(ctx, usecase.PutSettingsOf(catalog.SettingsEnvironment, settings))
	if err != nil {
		return usecase.PutAppSettingsResult{}, err
	}
	a.Telemetry.Logger().InfoContext(ctx, "app settings put", slog.String(string(telemetry.KeyBundleApp), stored.App), slog.Int("settings.version", stored.Version))
	return stored, nil
}
