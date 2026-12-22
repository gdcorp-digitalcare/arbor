package cli

import (
	"fmt"
	"os"
	"testing"

	"github.com/loaapp/arbor/script/build/buildtest"
)

// TestMain points every node the tests' commands build at the checkout's
// SDK copied outside the module (ARBOR_SDK, --sdk's default): a build
// against the checkout's own (arbor.DefaultSDK, found upward from the
// working directory) lists sdk/ and the repository root, which made any
// top-level change re-run this package (CLAUDE.md "Test inputs").
func TestMain(m *testing.M) {
	os.Exit(runWithCopiedSDK(m))
}

func runWithCopiedSDK(m *testing.M) int {
	dir, err := os.MkdirTemp("", "arbor-cli-sdk-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "cli tests: a temporary directory:", err)
		return 1
	}
	defer os.RemoveAll(dir)
	sdk, err := buildtest.CopySDK(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cli tests: copy the SDK:", err)
		return 1
	}
	if err := os.Setenv("ARBOR_SDK", sdk); err != nil {
		fmt.Fprintln(os.Stderr, "cli tests:", err)
		return 1
	}
	return m.Run()
}
