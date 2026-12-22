package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/tsgen"
)

// The arbor binary's tree: its name, every command, and the node flags serve
// carries.
func TestNewRootIsArborsCLI(t *testing.T) {
	root := NewRoot()
	assert.Equal(t, "arbor", root.Use)
	assert.Equal(t, binaryShort, root.Short)
	for _, name := range []string{"init", "env", "dev", "deploy", "release", "settings", "pull", "npm", "session", "docs", "serve", "node", "run", "admin", "trace", "stats", "metrics", "soak", "seed", "build"} {
		c, _, err := root.Find([]string{name})
		require.NoError(t, err, name)
		assert.Equal(t, name, c.Name())
	}
	serve, _, _ := root.Find([]string{"serve"})
	for _, f := range []string{"tls", "tls-san", "auth", "model", "model-header", "operator-audiences", "audience-scopes", "node-events", "tunables",
		"tools", "demo-tools", "sdk", "app", "settings", "identity-token-ttl", "no-quality-app"} {
		assert.NotNil(t, serve.Flag(f), "serve --%s", f)
	}
	assert.NotNil(t, root.PersistentFlags().Lookup("env-file"))
	assert.NotNil(t, root.PersistentFlags().Lookup("otlp"))
	for _, name := range []string{"node", "run", "dev watch"} {
		c, _, err := root.Find(strings.Fields(name))
		require.NoError(t, err, name)
		assert.NotNil(t, c.Flags().Lookup("model"), "%s --model", name)
	}
}

// --identity-issuer (docs/2026-11-11-design-identity.md §4.1) is a node policy flag of
// serve and node, read from ARBOR_IDENTITY_ISSUER, beside
// --operator-audiences.
func TestTheIdentityIssuerIsANodeFlag(t *testing.T) {
	t.Setenv("ARBOR_IDENTITY_ISSUER", "/etc/arbor/issuer.yaml")
	root := NewRoot()
	for _, name := range []string{"serve", "node"} {
		c, _, err := root.Find([]string{name})
		require.NoError(t, err, name)
		f := c.Flags().Lookup("identity-issuer")
		require.NotNil(t, f, "%s --identity-issuer", name)
		assert.Equal(t, "/etc/arbor/issuer.yaml", f.DefValue, "%s: from ARBOR_IDENTITY_ISSUER", name)
	}
}

// --identity-client (ID7) is a node flag beside --identity-issuer, its
// default from ARBOR_IDENTITY_CLIENT, and it sets Config.IdentityClient.
func TestTheIdentityClientIsANodeFlag(t *testing.T) {
	t.Setenv("ARBOR_IDENTITY_CLIENT", "service:3c2b1a0f-9e8d-4c7b-a6f5-e4d3c2b1a0f9")
	root := NewRoot()
	for _, name := range []string{"serve", "node"} {
		c, _, err := root.Find([]string{name})
		require.NoError(t, err, name)
		f := c.Flags().Lookup("identity-client")
		require.NotNil(t, f, "%s --identity-client", name)
		assert.Equal(t, "service:3c2b1a0f-9e8d-4c7b-a6f5-e4d3c2b1a0f9", f.DefValue, "%s: from ARBOR_IDENTITY_CLIENT", name)
	}
	cfg := &cliConfig{}
	c := &cobra.Command{Use: "node"}
	addIdentityFlags(c, cfg)
	assert.Equal(t, "service:3c2b1a0f-9e8d-4c7b-a6f5-e4d3c2b1a0f9", cfg.IdentityClient, "the variable's value when the flag is not given")
	require.NoError(t, c.ParseFlags([]string{"--identity-client", "service:0f9e8d7c-6b5a-4f3e-8d2c-1b0a9f8e7d6c"}))
	assert.Equal(t, "service:0f9e8d7c-6b5a-4f3e-8d2c-1b0a9f8e7d6c", cfg.IdentityClient)
}

// NewRoot's options (the tests' seam) reach the node a command builds
// (newNode; tests/scenarios/scenario_run_test.go drives arbor run through them end to end).
func TestNewRootOptionsReachTheNode(t *testing.T) {
	want := domain.Capability{Name: "tabletop", Scope: domain.ScopeSessionsRead}
	cfg := &cliConfig{Config: arbor.Config{InMemory: true, Behavior: "echo", Secret: "test", NodeID: "opts"}, arborOpts: []arbor.Option{arbor.WithCapability(want)}}
	a, err := cfg.newNode(context.Background(), cfg.Config)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = a.Stores.Close(context.Background())
		_ = a.Telemetry.Shutdown(context.Background())
	})
	assert.Contains(t, a.Capabilities.Do(context.Background()).Features, want)
}

// The arbor binary's main is cli.Main: --version and --help work, an
// unknown command is a usage error.
func TestMainExitCodes(t *testing.T) {
	t.Chdir(t.TempDir()) // no .env here
	assert.Equal(t, 0, Main([]string{"--version"}))
	assert.Equal(t, 0, Main([]string{"--help"}))
	assert.NotEqual(t, 0, Main([]string{"no-such-command"}))
}

// --version says whether the SDK's declarations were embedded (make
// sdk-types), so a release's smoke step can refuse a binary without them.
func TestVersionSaysWhetherTheSDKTypesAreEmbedded(t *testing.T) {
	out, _, err := runArbor(t, "", "--version")
	require.NoError(t, err)
	want := sdkTypesString(len(tsgen.SDKDeclarations()) > 0)
	assert.True(t, strings.HasSuffix(strings.TrimSpace(out), "; "+want), out)
	assert.Equal(t, "sdk-types: embedded", sdkTypesString(true))
	assert.Equal(t, "sdk-types: missing (make sdk-types)", sdkTypesString(false))
}
