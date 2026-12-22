package shipped_test

import (
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/docs"
	"github.com/loaapp/arbor/script/build"
)

// docs/scripting.md lists every lint rule (moved from script/build's
// TestLintRulesListed, which keeps the rules' own checks).
func TestTheScriptingGuideListsEveryLintRule(t *testing.T) {
	doc, err := fs.ReadFile(docs.FS(), "docs/scripting.md")
	require.NoError(t, err)
	rules := build.LintRules()
	require.NotEmpty(t, rules)
	for _, r := range rules {
		assert.Contains(t, string(doc), "`"+r.Name+"`", "docs/scripting.md lists every rule")
	}
}
