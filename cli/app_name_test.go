package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// arbor.yaml's name is the app a deploy creates: it follows the one rule
// for every app's name (domain.CheckAppName), refused when the project
// loads, in the rule's words.
func TestTheProjectsNameFollowsTheAppNameRule(t *testing.T) {
	for name, code := range map[string]string{"": "required", "x": "format", "My-App": "format", "ab--cd": "format"} {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, usecase.ProjectFile), []byte("name: "+name+"\n"), 0o644))
		_, err := loadProject(dir)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%q: %v", name, err)
		e := domain.As(err)
		assert.Equal(t, domain.AppNameRule, e.Reason, name)
		require.Len(t, e.Details, 1, name)
		assert.Equal(t, usecase.ProjectFile+".name", e.Details[0].Field, name)
		assert.Equal(t, code, e.Details[0].Code, name)
	}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, usecase.ProjectFile), []byte("name: care-desk\n"), 0o644))
	p, err := loadProject(dir)
	require.NoError(t, err)
	assert.Equal(t, "care-desk", p.Name)
}
