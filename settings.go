package arbor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/domain"
)

// ReadSettingsFile reads an app settings file. YAML (.yaml, .yml) is
// converted to JSON first so both spell the same domain.AppSettings shape;
// anything else is read as JSON. A model config's api_key or header value
// may name "${NAME}" or "secret:<ref>" rather than hold the secret itself
// (docs/tasks.md §8a): this is read, and stored, as given — a checked-in
// file never holds the secret — and resolved only where a provider client
// is built from the config (secrets.ResolveRef), never here. Only the
// file's shape is checked here; the use case validates it against the
// bundle.
func ReadSettingsFile(path string) (domain.AppSettings, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return domain.AppSettings{}, domain.Invalid("cannot read settings", domain.FieldDetail("settings", "io", err.Error()))
	}
	return ParseSettings(raw, filepath.Ext(path))
}

// ReadSettingsDoc reads a settings file as a settings document: the file's
// JSON (YAML converted), as written, so it sets exactly what the file sets
// (a partial domain.AppSettings), and the app the file names (its name,
// "" when it names none).
func ReadSettingsDoc(path string) (json.RawMessage, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", domain.Invalid("cannot read settings", domain.FieldDetail("settings", "io", err.Error()))
	}
	doc, err := settingsJSON(raw, filepath.Ext(path))
	if err != nil {
		return nil, "", err
	}
	var named struct {
		App string `json:"name"`
	}
	if err := json.Unmarshal(doc, &named); err != nil {
		return nil, "", domain.Invalid("settings file is not a settings document", domain.FieldDetail("settings", "format.json", err.Error()))
	}
	return doc, named.App, nil
}

// settingsJSON is a settings file's bytes as JSON: YAML (ext ".yaml" or
// ".yml") converted, anything else as given.
func settingsJSON(raw []byte, ext string) ([]byte, error) {
	if e := strings.ToLower(ext); e == ".yaml" || e == ".yml" {
		var doc any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return nil, domain.Invalid("settings file is not valid YAML", domain.FieldDetail("settings", "format.yaml", err.Error()))
		}
		converted, err := json.Marshal(doc)
		if err != nil {
			return nil, domain.Invalid("settings YAML does not map to JSON", domain.FieldDetail("settings", "format.yaml", err.Error()))
		}
		return converted, nil
	}
	return raw, nil
}

// ParseSettings decodes settings from YAML (ext ".yaml" or ".yml") or JSON.
func ParseSettings(raw []byte, ext string) (domain.AppSettings, error) {
	raw, err := settingsJSON(raw, ext)
	if err != nil {
		return domain.AppSettings{}, err
	}
	var s domain.AppSettings
	if err := json.Unmarshal(raw, &s); err != nil {
		return domain.AppSettings{}, domain.Invalid("settings file is not valid", domain.FieldDetail("settings", "format.json", err.Error()))
	}
	return s, nil
}
