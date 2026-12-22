package arbor_test

import (
	"os/exec"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/sandboxtest"
	"github.com/loaapp/workspace/engine/sandbox"
)

// A node finds its sandboxes at boot and says what it found on its
// reflection: each strategy, whether it can run here and why not, what the
// operator allows (--coding-sandbox) and what auto resolves to. A node that
// allows none says so as a warning (a dev box's choice an operator must
// see); the default allows the OS sandboxes only.
func TestTheNodeReportsItsSandboxes(t *testing.T) {
	def := arbortest.BootApp(t, arbor.Config{InMemory: true, NodeID: "sandboxes", Behavior: "echo"})
	r := def.Node.Reflection()
	require.NotNil(t, r.Coding)
	assert.Equal(t, sandbox.DefaultAllowed(), r.Coding.Allowed)
	names := map[string]domain.NodeSandbox{}
	var probes []sandboxtest.Probe
	for _, s := range r.Coding.Sandboxes {
		names[s.Name] = s
		probes = append(probes, sandboxtest.Probe{Name: s.Name, Available: s.Available, Reason: s.Reason})
	}
	// a strategy ARBOR_REQUIRE_SANDBOX names is one the node found it can run
	sandboxtest.Available(t, probes)
	require.Contains(t, names, sandbox.Seatbelt)
	require.Contains(t, names, sandbox.Bubblewrap)
	if _, err := exec.LookPath("sandbox-exec"); err == nil && runtime.GOOS == "darwin" {
		assert.True(t, names[sandbox.Seatbelt].Available, names[sandbox.Seatbelt].Reason)
		assert.Equal(t, sandbox.Seatbelt, r.Coding.Auto)
	}
	if !names[sandbox.Seatbelt].Available && !names[sandbox.Bubblewrap].Available {
		assert.Empty(t, r.Coding.Auto, "nothing it allows: auto resolves to nothing, and every command is refused")
	}
	for _, w := range r.Warnings {
		assert.NotEqual(t, domain.WarningCodingSandboxNone, w.Code)
	}

	dev := arbortest.BootApp(t, arbor.Config{InMemory: true, NodeID: "nosandbox", Behavior: "echo", CodingSandbox: []string{sandbox.None}})
	r = dev.Node.Reflection()
	require.NotNil(t, r.Coding)
	assert.Equal(t, []string{sandbox.None}, r.Coding.Allowed)
	assert.Equal(t, sandbox.None, r.Coding.Auto)
	var codes []string
	for _, w := range r.Warnings {
		codes = append(codes, w.Code)
	}
	assert.Contains(t, codes, domain.WarningCodingSandboxNone)

	_, err := arbor.New(t.Context(), arbor.Config{InMemory: true, NodeID: "bad", Behavior: "echo", CodingSandbox: []string{"chroot"}})
	require.Error(t, err, "an unknown strategy is refused at boot")
}
