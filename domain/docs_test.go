package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

func TestDocPathsAndPatterns(t *testing.T) {
	for p, ok := range map[string]bool{
		"docs/rules/combat.md": true, "docs/a.txt": true, "docs/a.pdf": false, "rules/a.md": false,
		"docs/../a.md": false, "docs/.hidden/a.md": false, "docs//a.md": false,
	} {
		assert.Equal(t, ok, domain.ValidDocPath(p), p)
	}
	for pat := range map[string]map[string]bool{
		"docs/rules/**":   {"docs/rules/combat.md": true, "docs/rules/x/y.md": true, "docs/lore.txt": false},
		"docs/**/*.txt":   {"docs/lore.txt": true, "docs/a/b/c.txt": true, "docs/a.md": false},
		"docs/rules":      {"docs/rules/combat.md": true, "docs/rulesx.md": false},
		"docs/rules/*.md": {"docs/rules/combat.md": true, "docs/rules/x/y.md": false},
	} {
		assert.True(t, domain.ValidDocPattern(pat), pat)
	}
	assert.False(t, domain.ValidDocPattern("rules/**"))
}
