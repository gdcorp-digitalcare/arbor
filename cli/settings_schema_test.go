package cli

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
)

// schemaDeskApp is an agent with a prompt and a tool of its own: what
// settings schema fills its patterns with.
const schemaDeskApp = `import { agent, bundle, fromPrompt } from '@arbor/sdk';

const support = agent('support', { instructions: fromPrompt('support') })
  .wake('chat')
  .tool({
    name: 'transfer_to_human',
    description: 'Transfers the conversation.',
    params: { type: 'object', properties: { reason: { type: 'string' } } },
    handler: () => ({ transferred: true }),
  });

export default bundle({ app: 'desk', roots: [support], session: { exposed: [support] } });
`

// schemaLine is the line settings schema prints for key, or "".
func schemaLine(out, key string) string {
	m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `  .*$`).FindString(out)
	return m
}

// `arbor settings schema` lists the configuration's keys from the node's
// schema tree: one line per key, its type, its default and its
// description, the patterns filled with the app's own actors, prompts and
// tools and the defaults its deploy carries; a prefix narrows it; --json is
// the route's tree.
func TestSettingsSchemaListsTheKeysFilledWithTheAppsNames(t *testing.T) {
	dir, _ := newProject(t, "desk")
	n := arbortest.New(t)
	addEnv(t, "test", n)
	writeFile(t, filepath.Join(dir, "app.ts"), schemaDeskApp)
	writeFile(t, filepath.Join(dir, "prompts", "support.md"), "You are the support desk.\n")
	yml := readFile(t, filepath.Join(dir, "arbor.yaml"))
	yml = strings.Replace(yml, "  role:\n    user: [employee]\n", "  role:\n    user: [employee]\n  app:\n    budget:\n      session_micros: 42\n", 1)
	writeFile(t, filepath.Join(dir, "arbor.yaml"), yml)
	deployed, errOut, err := runArbor(t, "", "deploy", "--env", "test")
	require.Contains(t, deployed+errOut, "desk@0.1.0", "the release lands: %v %s", err, errOut)

	out := mustArbor(t, "settings", "schema", "--env", "test")
	for _, key := range []string{"actor.support.model.model", "prompt.support", "tool.transfer_to_human.description", "tool.transfer_to_human.params.<param>.description"} {
		assert.NotEmpty(t, schemaLine(out, key), "the pattern filled with the app's name: %s\n%s", key, out)
	}
	for _, pattern := range []string{"actor.<name>.model.model", "prompt.<id>", "tool.<name>.description"} {
		assert.Empty(t, schemaLine(out, pattern), "a filled pattern is not printed as one: %s", pattern)
	}
	assert.NotEmpty(t, schemaLine(out, "model.<role>.model"), "a pattern the app does not name stays one")
	assert.Regexp(t, `^actor\.support\.model\.model  +string  +env\|actor  +-  +\S`, schemaLine(out, "actor.support.model.model"), "key, type, scopes, default, description")
	assert.Regexp(t, `^app\.budget\.session_micros  +int  +app  +42  +\S`, schemaLine(out, "app.budget.session_micros"), "the default the deploy carries")
	assert.Empty(t, schemaLine(out, "name"), "the record's fields are not configuration")
	assert.Regexp(t, `^schedule\.<name>\.spec  +string  +env,live  +`, schemaLine(out, "schedule.<name>.spec"), "a live key says so")
	assert.Regexp(t, `^app\.caps  +list  +app\|actor\|session  +`, schemaLine(out, "app.caps"), "the first session key")
	assert.Regexp(t, `^app\.budget  +object  +app  +-  +\S`, schemaLine(out, "app.budget"), "an object's line shows no subtree as a default")

	narrowed := mustArbor(t, "settings", "schema", "actor.support.model", "--env", "test")
	lines := strings.Split(strings.TrimRight(narrowed, "\n"), "\n")
	require.NotEmpty(t, lines)
	for _, l := range lines {
		assert.True(t, strings.HasPrefix(l, "actor.support.model"), "a prefix narrows: %q", l)
	}

	var tree map[string]any
	require.NoError(t, json.Unmarshal([]byte(mustArbor(t, "settings", "schema", "--env", "test", "--json")), &tree))
	want, err := json.Marshal(map[string]any{"fields": catalog.SettingsSchema(arbor.ShippedSettings())})
	require.NoError(t, err)
	got, err := json.Marshal(tree)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got), "--json: the tree as the route answers it")
}

// Outside a project, without --app, settings schema prints the patterns.
func TestSettingsSchemaWithoutAnAppPrintsThePatterns(t *testing.T) {
	n := arbortest.New(t)
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	out := mustArbor(t, "settings", "schema", "--server", n.URL(), "--token", operatorToken(n))
	for _, pattern := range []string{"actor.<name>.model.model", "prompt.<id>", "tool.<name>.description", "model.<role>.model"} {
		assert.NotEmpty(t, schemaLine(out, pattern), "%s\n%s", pattern, out)
	}
	assert.Empty(t, schemaLine(out, "gateway.<name>.kind"), "no gateway in the configuration")
}
