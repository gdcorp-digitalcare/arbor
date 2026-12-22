package cli

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An app whose agent runs on a model role that no setting maps: its revision
// carries the publish warning model.fast / unmapped.
const unmappedRoleApp = `import { agent, bundle } from '@arbor/sdk';

const helper = agent('helper', { instructions: 'Help.', model: 'fast' });

export default bundle({ app: 'hello', roots: [helper], session: { exposed: [helper] }, models: { fast: { description: 'quick work' } } });
`

const unmappedRoleWarning = `  warning: model.fast: model role "fast" is not mapped in the configuration (model.fast); its agents run on the node's base model`

// dev watch prints the warnings its revision was published with, under the
// revision's line, read from the revision the node stored: a build that
// carries none prints none; an unchanged build prints them again, since the
// builder still has to see what the revision it points at is missing.
func TestDevWatchPrintsTheRevisionsPublishWarnings(t *testing.T) {
	dir, _ := newProject(t, "hello")
	port := strconv.Itoa(freePort(t))
	t.Setenv(devPortEnv, "")

	out, errOut, err := runArbor(t, "", "dev", "watch", "--once", "--port", port)
	require.NoError(t, err, errOut)
	assert.Contains(t, out, "- revision 1 - OK")
	assert.NotContains(t, out, "warning", "a revision without warnings prints none")

	writeFile(t, filepath.Join(dir, "app.ts"), unmappedRoleApp)
	out, errOut, err = runArbor(t, "", "dev", "watch", "--once", "--port", port)
	require.NoError(t, err, errOut)
	assert.Contains(t, out, "- revision 2 - OK\n"+unmappedRoleWarning+"\n- latest -> 2\n", "under the revision's line, before the label's")

	out, errOut, err = runArbor(t, "", "dev", "watch", "--once", "--port", port)
	require.NoError(t, err, errOut)
	assert.Contains(t, out, "- unchanged: r2 (the sources build 0.1.0-dev.2 again)\n"+unmappedRoleWarning+"\n", "an unchanged build prints the revision's warnings too")

	out, errOut, err = runArbor(t, "", "dev", "watch", "--once", "--port", port, "--json")
	require.NoError(t, err, errOut)
	assert.Contains(t, out, `"field": "model.fast"`, "--json carries them")
}

// A running dev watch reads arbor.yaml's dev: block only at its start: when
// it changes, one line names the keys and says to restart, once per change.
// A change elsewhere in the file (defaults:) prints no such line.
func TestDevWatchSaysWhenItsDevBlockChanged(t *testing.T) {
	dir, _ := newProject(t, "hello")
	t.Setenv(devPortEnv, "")
	yamlPath := filepath.Join(dir, "arbor.yaml")
	base := readFile(t, yamlPath)
	writeFile(t, yamlPath, base+"dev:\n  model:\n    name: first-model\n")

	ticks := make(chan time.Time) // unbuffered: a send returns once the loop took it
	cfg := &cliConfig{devTick: ticks}
	root := rootOf(cfg)
	var out, errOut syncBuffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs([]string{"dev", "watch", "--port", strconv.Itoa(freePort(t))})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	// pass drives the loop through one whole pass: the first tick starts it,
	// the second returns once it has finished.
	pass := func() {
		t.Helper()
		for i := 0; i < 2; i++ {
			select {
			case ticks <- time.Time{}:
			case err := <-done:
				t.Fatalf("dev watch ended: %v\n%s", err, errOut.String())
			case <-time.After(60 * time.Second):
				t.Fatalf("dev watch took no tick\n%s", errOut.String())
			}
		}
	}
	line := func(k string) int {
		return strings.Count(errOut.String(), "dev: "+k+" changed in arbor.yaml; restart arbor dev watch to apply it\n")
	}

	pass() // the first build
	assert.Contains(t, out.String(), "- revision 1 - OK")
	assert.Zero(t, strings.Count(errOut.String(), "dev: "), "nothing changed yet")

	writeFile(t, yamlPath, base+"dev:\n  model:\n    name: second-model\n")
	pass()
	assert.Equal(t, 1, line("model.name"), errOut.String())
	pass()
	pass()
	assert.Equal(t, 1, line("model.name"), "once per change, not on every pass")

	writeFile(t, yamlPath, base+"dev:\n  port: 9999\n  model:\n    name: second-model\n")
	pass()
	assert.Equal(t, 1, line("port"), "each key by its path in the block: "+errOut.String())

	writeFile(t, yamlPath, strings.Replace(base, "user: [employee]", "user: [employee, service]", 1)+"dev:\n  port: 9999\n  model:\n    name: second-model\n")
	pass()
	assert.Contains(t, out.String(), "r2 (the sources build", "a change to defaults republishes: a new revision, the same build")
	assert.Equal(t, 2, strings.Count(errOut.String(), "dev: "), "and says nothing of the dev block: "+errOut.String())

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(60 * time.Second):
		t.Fatal("dev watch did not stop")
	}
}
