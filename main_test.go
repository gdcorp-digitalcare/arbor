//go:build !integration

// (the integration build has its own TestMain, e2e_integration_test.go)

package arbor_test

import (
	"os"
	"testing"
)

// TestMain fails the run when a node of the harness left a coding module's
// runtime root under /tmp (runtimeRootsChecked).
func TestMain(m *testing.M) {
	os.Exit(runtimeRootsChecked(m.Run()))
}
