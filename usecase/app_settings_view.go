package usecase

import (
	"context"
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ---- view/settings (an app's) ------------------------------------------------------

// AppSettingsKey is one key of the environment document: its value (a
// credential redacted), what latest pinned, the deploy's default, which
// document the effective value comes from, and who put the document when.
type AppSettingsKey struct {
	Key     string    `json:"key"`
	Value   any       `json:"value"`
	Pinned  any       `json:"pinned,omitempty"`
	Default any       `json:"default,omitempty"`
	Origin  string    `json:"origin"` // environment | override (an override replaces it)
	SetBy   string    `json:"set_by,omitempty"`
	Since   time.Time `json:"since"`
}

// AppSettingsDocHead is the environment document's version and last put.
type AppSettingsDocHead struct {
	Version   int       `json:"version"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by,omitempty"`
}

// AppSettingsLatest is latest's revision and its publish.
type AppSettingsLatest struct {
	Revision    int       `json:"revision"`
	PublishedAt time.Time `json:"published_at"`
	PublishedBy string    `json:"published_by,omitempty"`
}

// AppSettingsView is view/settings of an app.
type AppSettingsView struct {
	Env    string             `json:"env,omitempty"`
	AsOf   time.Time          `json:"as_of"`
	App    string             `json:"app"`
	State  string             `json:"state"`
	Live   *AppSessionsLive   `json:"live,omitempty"`
	Latest *AppSettingsLatest `json:"latest,omitempty"`
	// Document is the environment document's head; absent when the app
	// has none (the catalog's not_found), never a zero version.
	Document     *AppSettingsDocHead `json:"document,omitempty"`
	Keys         []AppSettingsKey    `json:"keys"`
	Capabilities *CapabilitiesView   `json:"capabilities,omitempty"`
	Schedules    []ScheduleView      `json:"schedules"`
}

// SettingsView runs view/settings for app.
func (u AppViews) SettingsView(ctx context.Context, app string) (AppSettingsView, error) {
	if err := requireApp(app); err != nil {
		return AppSettingsView{}, err
	}
	e := u.Env
	if e.Catalog == nil || e.Apps == nil {
		return AppSettingsView{}, domain.New("unavailable.views", "this node serves no app views")
	}
	apps, err := e.Apps(ctx)
	if err != nil {
		return AppSettingsView{}, err
	}
	var sum *AppSummary
	for i := range apps {
		if apps[i].App == app {
			sum = &apps[i]
		}
	}
	if sum == nil {
		return AppSettingsView{}, domain.NotFound("app", app)
	}
	out := AppSettingsView{Env: e.Name, AsOf: e.Clock.Now(), App: app, State: appState(*sum), Keys: []AppSettingsKey{}, Schedules: []ScheduleView{}}
	var pinned map[string]any
	if sum.LatestRevision > 0 {
		rev, err := e.Catalog.GetRevision(ctx, app, sum.LatestRevision)
		if err != nil {
			return AppSettingsView{}, err
		}
		out.Live = &AppSessionsLive{Ingress: catalog.LabelLatest, Revision: rev.Number, Release: rev.ReleaseVersion}
		out.Latest = &AppSettingsLatest{Revision: rev.Number, PublishedAt: rev.CreatedAt, PublishedBy: rev.CreatedBy}
		pinned = flatDoc(catalog.SettingsDocOf(redacted(rev.Settings)))
	}
	docs := map[catalog.SettingsKind]map[string]any{}
	for _, kind := range catalog.SettingsKinds() {
		d, err := e.Catalog.GetAppSettingsDoc(ctx, app, kind)
		switch {
		case domain.HasCode(err, "not_found"):
			continue
		case err != nil:
			return AppSettingsView{}, err
		}
		docs[kind] = flatDoc(catalog.RedactSettingsDoc(d.Doc))
		if kind == catalog.SettingsEnvironment {
			out.Document = &AppSettingsDocHead{Version: d.Version, UpdatedAt: d.UpdatedAt, UpdatedBy: d.UpdatedBy}
		}
	}
	env := docs[catalog.SettingsEnvironment]
	for _, k := range sortedKeys(env) {
		key := AppSettingsKey{Key: k, Value: env[k], Pinned: pinned[k], Default: docs[catalog.SettingsDefaults][k], Origin: "environment",
			SetBy: out.Document.UpdatedBy, Since: out.Document.UpdatedAt} // a key is the document's, so it is there
		if _, ok := docs[catalog.SettingsOverrides][k]; ok {
			key.Origin = "override"
		}
		out.Keys = append(out.Keys, key)
	}
	if u.Capabilities != nil && sum.LatestRevision > 0 {
		cv, err := u.Capabilities(ctx, CapabilitiesQuery{App: app})
		if err != nil && !domain.HasCode(err, "not_found") {
			return AppSettingsView{}, err
		}
		if err == nil {
			out.Capabilities = &cv
		}
	}
	if u.Schedules != nil {
		res, err := u.Schedules(ctx, app)
		if err != nil && !domain.HasCode(err, "not_found") {
			return AppSettingsView{}, err
		}
		out.Schedules = append(out.Schedules, res.Schedules...)
	}
	return out, nil
}

// flatDoc is a settings document as flat keys (dot paths) to their
// values: an object is descended, anything else is a value.
func flatDoc(doc json.RawMessage) map[string]any {
	out := map[string]any{}
	var v any
	if json.Unmarshal(doc, &v) != nil {
		return out
	}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		m, ok := v.(map[string]any)
		if !ok || len(m) == 0 {
			if prefix != "" {
				out[prefix] = v
			}
			return
		}
		for k, x := range m {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			walk(p, x)
		}
	}
	walk("", v)
	return out
}
