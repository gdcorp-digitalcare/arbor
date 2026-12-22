package shipped_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/docs"
	"github.com/loaapp/arbor/domain"
)

// runArbor runs the command tree as the binary builds it (cmd/arbor: the
// shipped documentation handed over with arbor.WithDocs) on args.
func runArbor(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	root := cli.NewRoot(arbor.WithDocs(docs.FS()))
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	return out.String(), errb.String(), err
}

// mustArbor is runArbor that fails the test on an error.
func mustArbor(t *testing.T, args ...string) string {
	t.Helper()
	out, errOut, err := runArbor(t, args...)
	require.NoError(t, err, "arbor %s\nstdout: %s\nstderr: %s", strings.Join(args, " "), out, errOut)
	return out
}

// Moved from cli/project_test.go.
func TestDocsSearchFindsAHeadingAndGetPrintsTheFile(t *testing.T) {
	out := mustArbor(t, "docs", "search", "project directory arbor.yaml")
	assert.Contains(t, out, "docs/2026-10-10-design-application.md:")
	assert.Contains(t, out, "The project directory")
	var hits []map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "docs", "search", "the local node", "--json")), &hits))
	require.NotEmpty(t, hits)
	assert.NotZero(t, hits[0]["line"])
	out = mustArbor(t, "docs", "get", "docs/2026-10-10-design-application.md")
	assert.True(t, strings.HasPrefix(out, "# The application plane"))
	_, _, err := runArbor(t, "docs", "get", "docs/nope.md")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

// A command with no route body prints the small object its help names:
// arbor docs list and get (moved from cli/output_test.go's
// TestCommandsWithNoRouteBodyPrintTheirOwnObject, which keeps admin token).
func TestDocsListAndGetPrintTheirOwnObject(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	var list struct {
		Docs []string `json:"docs"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "docs", "list", "--json")), &list))
	assert.Contains(t, list.Docs, "docs/2026-10-25-design-agent-cli.md")

	var shown map[string]string
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "docs", "get", "2026-10-25-design-agent-cli.md", "--heading", "6. The output audit", "--json")), &shown))
	assert.Equal(t, "docs/2026-10-25-design-agent-cli.md", shown["path"])
	assert.Contains(t, shown["text"], "cli/agent_surface_test.go")
}

// jsonBlock is the first fenced JSON block of a Markdown text.
var jsonBlock = regexp.MustCompile("(?s)```json\n(.*?)\n```")

// The agent's page ships in the binary (docs/agent.md), its sections are
// shown one at a time, and its permission recipe is the one arbor init
// writes into a project's AGENTS.md (moved from cli/output_test.go: the
// recipe is read from the AGENTS.md init writes, which cli's
// TestInitWritesAnAgentsFileThatPointsAtTheShippedPage pins to the recipe, and the exit codes from
// cli.ExitCode).
func TestTheAgentPageShipsWithInitsRecipe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	parent := t.TempDir()
	t.Chdir(parent)
	assert.Contains(t, mustArbor(t, "docs", "list"), "docs/agent.md")

	mustArbor(t, "init", "--name", "demo")
	agents, err := os.ReadFile(filepath.Join(parent, "demo", "AGENTS.md"))
	require.NoError(t, err)
	m := jsonBlock.FindStringSubmatch(string(agents))
	require.NotNil(t, m, "AGENTS.md carries the recipe as a JSON block:\n%s", agents)
	recipe := m[1]
	require.Contains(t, recipe, `"permissions"`)

	var shown map[string]string
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "docs", "get", "docs/agent.md", "--heading", "6. The permission recipe", "--json")), &shown))
	assert.Equal(t, "docs/agent.md", shown["path"])
	assert.Contains(t, shown["text"], recipe)

	// the exit codes the page quotes are the CLI's (cli/root.go)
	codes := mustArbor(t, "docs", "get", "agent.md", "--heading", "4. Output and errors")
	for _, cat := range []string{"req", "auth", "not_found", "conflict", "unavailable", "limit"} {
		assert.Contains(t, codes, fmt.Sprintf("| `%s.*` | %d |", cat, cli.ExitCode(domain.New(cat+".x", "x"))))
	}
	assert.Contains(t, codes, fmt.Sprintf("| cancelled (Ctrl-C) | %d |", cli.ExitCode(context.Canceled)))
	assert.Contains(t, codes, fmt.Sprintf("| anything else | %d |", cli.ExitCode(domain.New("internal.x", "x"))))
}
