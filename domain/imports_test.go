package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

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

func TestManifestImportsMustBeHostModules(t *testing.T) {
	m := importingManifest(t, "arbor:crypto", "arbor:http")
	assert.Equal(t, []string{"arbor:crypto", "arbor:http"}, m.Imports)

	_, err := domain.ParseManifest(json.RawMessage(`{"app":"care","roots":["front"], "session": {"exposed": ["front"]},"agents":{"front":{"modules":{}}},"imports":["lodash","arbor:"]}`))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	fields := map[string]bool{}
	for _, d := range domain.As(err).Details {
		fields[d.Field] = true
	}
	assert.True(t, fields["imports[0]"])
	assert.True(t, fields["imports[1]"])
}
