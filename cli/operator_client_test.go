package cli

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

// withDevPort points the project's local environment at port (dev.port).
func withDevPort(t *testing.T, dir string, port int) {
	t.Helper()
	t.Setenv(devPortEnv, "")
	raw := readFile(t, filepath.Join(dir, "arbor.yaml"))
	writeFile(t, filepath.Join(dir, "arbor.yaml"), raw+"dev:\n  port: "+strconv.Itoa(port)+"\n")
}

func TestOperatorCommandsInsideAProjectTalkToItsEnvironment(t *testing.T) {
	t.Setenv("ARBOR_SERVER", "")
	t.Setenv("ARBOR_TOKEN", "")
	dir, _ := newProject(t, "hello")
	n := arbortest.New(t)
	addEnv(t, "test", n)
	n.PublishDir(dir)

	// --env names the environment: its host from arbor.yaml, its stored token
	_, errOut, err := runArbor(t, "", "release", "list", "--env", "test")
	require.NoError(t, err, errOut)
	_, errOut, err = runArbor(t, "", "--env", "test", "release", "list")
	require.NoError(t, err, "--env is a root flag: %s", errOut)

	// --server wins over --env, with --token
	_, _, err = runArbor(t, "", "release", "list", "--env", "test", "--server", n.URL())
	assert.True(t, domain.HasCode(err, "auth"), "--server takes no stored token: %v", err)
	_, errOut, err = runArbor(t, "", "release", "list", "--server", n.URL(), "--token", operatorToken(n))
	require.NoError(t, err, errOut)

	// an environment arbor.yaml does not list
	_, _, err = runArbor(t, "", "release", "list", "--env", "prod")
	assert.True(t, domain.HasCode(err, "not_found.environment"), "%v", err)
}

func TestALocalTargetNothingAnswersIsUnavailableLocalNode(t *testing.T) {
	t.Setenv("ARBOR_SERVER", "")
	dir, _ := newProject(t, "hello")
	port := freePort(t) // nothing listens on it
	withDevPort(t, dir, port)
	host := "http://127.0.0.1:" + strconv.Itoa(port)
	want := "nothing answers " + host + ": start the project's node with arbor dev watch (dev.port in arbor.yaml or --port changes the port)"

	for _, args := range [][]string{
		{"release", "list"},                   // a catalog command, the operator's client
		{"session", "get", "--session", "s1"}, // a project's command
		{"settings", "get"},
	} {
		_, _, err := runArbor(t, "", args...)
		require.Error(t, err, "%v", args)
		assert.True(t, domain.HasCode(err, "unavailable.local_node"), "%v: %v", args, err)
		assert.Equal(t, want, domain.As(err).Reason, "%v", args)
		assert.Equal(t, 6, ExitCode(err))
	}
}

func TestOperatorClientOutsideAProject(t *testing.T) {
	t.Setenv("ARBOR_SERVER", "")
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	root := newRoot()
	cmd, _, err := root.Find([]string{"admin", "provider", "list"})
	require.NoError(t, err)
	cfg := &cliConfig{}
	c := cfg.operatorClient(cmd)
	require.NoError(t, c.err)
	assert.Equal(t, defaultServer, c.server, "no project, no --server: the default")
	assert.True(t, c.fallback)
	assert.False(t, c.local)

	// nothing answering the default says how the CLI got there
	c.server = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	err = c.do(context.Background(), "GET", "/v1/me", nil, nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	assert.Contains(t, domain.As(err).Reason, "the operator's default outside a project")
	assert.Contains(t, domain.As(err).Reason, "--server")

	// a named server is used as it is
	cfg.Server = "http://node.example:9000/"
	c = cfg.operatorClient(cmd)
	assert.Equal(t, "http://node.example:9000", c.server)
	assert.False(t, c.fallback || c.local)
}

func TestServerHelpDescribesTheResolution(t *testing.T) {
	t.Setenv("ARBOR_SERVER", "")
	out := mustArbor(t, "--help")
	assert.Contains(t, out, "default: the project's --env; outside a project http://localhost:8080")
	assert.NotContains(t, out, `(default "http://localhost:8080")`)
	assert.True(t, strings.Contains(out, "--env string"), "--env is the root's")
}
