package docker_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision/docker"
)

// The Docker backend is for the node's own machine: the daemon it is told of
// is a socket, a pipe or a loopback address, and any other is refused. None
// of this needs a Docker daemon: connecting contacts nothing.
func TestConnectReachesOnlyTheNodesOwnMachine(t *testing.T) {
	cfg := docker.Config{Scope: "node", Image: "workspace-docker", SeccompProfile: []byte(`{"defaultAction":"SCMP_ACT_ERRNO"}`)}
	for host, local := range map[string]bool{
		"unix:///var/run/docker.sock":                true,
		"unix:///Users/me/.orbstack/run/docker.sock": true,
		"tcp://127.0.0.1:2375":                       true,
		"tcp://[::1]:2375":                           true,
		"tcp://localhost:2375":                       true,
		"tcp://10.0.0.7:2375":                        false,
		"tcp://docker.example.test:2376":             false,
		"ssh://builder@10.0.0.7":                     false,
	} {
		t.Run(host, func(t *testing.T) {
			t.Setenv("DOCKER_HOST", host)
			t.Setenv("DOCKER_TLS_VERIFY", "")
			p, closeIt, err := docker.Connect(cfg)
			if local {
				require.NoError(t, err)
				require.NotNil(t, p)
				require.NoError(t, closeIt())
				return
			}
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, docker.CodeRemoteDaemon) || domain.HasCode(err, "req.invalid"), "%v", err)
			assert.False(t, domain.IsRetryable(err))
		})
	}
	t.Run("a configuration that does not fit is refused before anything is made", func(t *testing.T) {
		t.Setenv("DOCKER_HOST", "unix:///var/run/docker.sock")
		_, _, err := docker.Connect(docker.Config{Scope: "node"})
		require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	})
}
