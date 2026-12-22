package scenarios_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/script/build/buildtest"
)

// runApp is a one-file app for `arbor run app.ts`: an agent on the base
// model.
const runApp = `import { agent, bundle } from '@arbor/sdk';

const oracle = agent('oracle', { instructions: 'You answer in one line.' }).wake('chat');

export default bundle({ app: 'oracle', roots: [oracle], session: { exposed: [oracle] } });
`

// `arbor run <app.ts>` end to end, in this process, through the command
// tree a binary runs (cli.NewRoot): the one-file app is built from its
// source, the node boots on the in-process stores, the task is one
// exchange with the model (scripted, handed to the CLI's node through
// NewRoot's options, the tests' seam), the reply is printed, and the command
// returns cleanly (exit 0) with the node shut down.
func TestArborRunAnAppFileEndToEnd(t *testing.T) {
	// the local profile's defaults, whatever the shell says: every store in
	// this process, nothing written to a data directory
	for _, k := range []string{"ARBOR_DATA_DIR", "ARBOR_STORE", "ARBOR_EPHEMERAL", "ARBOR_POSTGRES", "ARBOR_REDIS", "ARBOR_BEHAVIOR"} {
		t.Setenv(k, "")
	}
	dir := t.TempDir()
	app := filepath.Join(dir, "app.ts")
	require.NoError(t, os.WriteFile(app, []byte(runApp), 0o644))
	settings := filepath.Join(dir, "oracle.settings.yaml")
	require.NoError(t, os.WriteFile(settings, []byte("name: oracle\nrole: {user: [anonymous, service]}\n"), 0o644))

	prov := scripted.New(arbortest.ModelAPI, func(req model.Request) scripted.Reply {
		return scripted.Text("the ice holds, says the oracle")
	})
	reg := providers.Default()
	reg.Register(arbortest.ModelAPI, func(model.Endpoint) (model.Provider, error) { return prov, nil })
	root := cli.NewRoot(arbor.WithProviders(reg))
	root.SetArgs([]string{"run", app, "--settings", settings, "--task", "is the ice safe?", "--quiet",
		"--secret", "run-test-secret",
		"--model-api", arbortest.ModelAPI, "--model", arbortest.ModelName, "--model-base-url", "http://scripted.invalid",
		"--timeout", "30s", "--sdk", buildtest.SDK(t)})

	out := captureStdout(t, func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		require.NoError(t, root.ExecuteContext(ctx), "a clean run returns no error: exit 0")
	})
	assert.Equal(t, "the ice holds, says the oracle\n", out, "--quiet prints the reply alone")
	require.Len(t, prov.Requests(), 1, "one exchange")
	assert.Equal(t, "is the ice safe?", scripted.LastUserText(prov.Requests()[0]))
}

// captureStdout runs f with os.Stdout read into what it returns.
func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	saved := os.Stdout
	os.Stdout = w
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() { _, _ = io.Copy(&buf, r); close(done) }()
	defer func() {
		os.Stdout = saved
	}()
	f()
	os.Stdout = saved
	require.NoError(t, w.Close())
	<-done
	return buf.String()
}
