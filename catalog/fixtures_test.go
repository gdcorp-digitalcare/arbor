package catalog_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
)

// careManifest is domain's settings fixture (domain/settings_test.go), for
// the requirement checks that moved here with the catalog.
func careManifest(t *testing.T) domain.Manifest {
	t.Helper()
	m, err := domain.ParseManifest(json.RawMessage(`{
	  "app": "care",
	  "session": {"exposed": ["front"]},
	  "roots": ["front", "observer"],
	  "vars": {"FRONT_PROMPT": {"type": "string", "required": true}, "TONE": {"type": "string", "enum": ["warm", "terse"], "default": "warm"}},
	  "agents": {
	    "front": {"instructions": "var:FRONT_PROMPT", "modules": {}},
	    "observer": {"modules": {}},
	    "helper": {"modules": {}}
	  }
	}`))
	require.NoError(t, err)
	return m
}

func goodSettings() domain.AppSettings {
	return domain.AppSettings{
		App:             "care",
		Roles:           map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)}},
		Vars:            map[string]string{"FRONT_PROMPT": "Be brief.", "TONE": "warm"},
		AppWideSettings: domain.AppWideSettings{Lifetime: &domain.LifetimeConfig{Max: domain.Duration(6 * time.Hour)}}}
}

func importingManifest(t *testing.T, imports ...string) domain.Manifest {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"app": "care", "roots": []string{"front"}, "session": map[string]any{"exposed": []string{"front"}},
		"agents":  map[string]any{"front": map[string]any{"modules": map[string]any{}}},
		"imports": imports,
	})
	require.NoError(t, err)
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err)
	return m
}

func detailCodes(t *testing.T, err error) map[string]string {
	t.Helper()
	require.Error(t, err)
	de := domain.As(err)
	require.NotNil(t, de)
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	out := map[string]string{}
	for _, d := range de.Details {
		out[d.Field] = d.Code
	}
	return out
}

// fields is the fields an error's details name, in order.
func fields(err error) []string {
	var out []string
	if e := domain.As(err); e != nil {
		for _, d := range e.Details {
			out = append(out, d.Field)
		}
	}
	return out
}

// shipped is the configuration's walk of a node with the modules Arbor
// ships: the kernel's sections and the coding module's (coding.*).
func shipped() *domain.SettingsWalk {
	w, err := catalog.ComposeSettings(*codingmod.SettingsFace())
	if err != nil {
		panic(err)
	}
	return w
}
