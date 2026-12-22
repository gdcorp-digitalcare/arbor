package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The project's local node (arbor dev watch) is the development node:
// SQLite under the project's data directory, the local authenticator,
// loopback, no TLS, and development mode on, whatever --dev says (field
// report 10, 2026-10-28).
func TestTheLocalNodeRunsInDevelopmentMode(t *testing.T) {
	cfg := &cliConfig{}
	p := &project{Name: "hello"}
	nodeCfg := cfg.localNodeConfig(p, "/tmp/hello-data", 8790)
	assert.True(t, nodeCfg.Dev, "the project's own node is never production")
	assert.Equal(t, "sqlite", nodeCfg.Store)
	assert.Equal(t, "/tmp/hello-data", nodeCfg.DataDir)
	assert.Equal(t, "local,jwt", nodeCfg.Auth)
	assert.Equal(t, "127.0.0.1:8790", nodeCfg.Listen)
	assert.Equal(t, "off", nodeCfg.TLS)
	assert.Equal(t, "dev-hello", nodeCfg.NodeID)
	assert.False(t, nodeCfg.InMemory)
}

// The node dev watch starts names its project, so a project command can tell
// whose node answers its port.
func TestTheLocalNodeNamesItsProject(t *testing.T) {
	cfg := &cliConfig{}
	nodeCfg := cfg.localNodeConfig(&project{Name: "hello"}, "/tmp/hello-data", 8790)
	assert.Equal(t, "hello", nodeCfg.Project)
}
