package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// arbor docs list puts the console handoff's entries newest first, their
// README before them, and every other document by path.
func TestDocsListPutsTheHandoffEntriesNewestFirst(t *testing.T) {
	got := handoffNewestFirst([]string{
		"docs/agent.md",
		"docs/console-handoff.md",
		"docs/console-handoff/2026-11-14-a-first-entry.md",
		"docs/console-handoff/2026-11-15-a-second-entry.md",
		"docs/console-handoff/README.md",
		"docs/model.md",
	})
	assert.Equal(t, []string{
		"docs/agent.md",
		"docs/console-handoff.md",
		"docs/console-handoff/README.md",
		"docs/console-handoff/2026-11-15-a-second-entry.md",
		"docs/console-handoff/2026-11-14-a-first-entry.md",
		"docs/model.md",
	}, got)
	assert.Equal(t, []string{"docs/agent.md"}, handoffNewestFirst([]string{"docs/agent.md"}))
}
