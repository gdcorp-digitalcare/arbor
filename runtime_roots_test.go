package arbor_test

import (
	"fmt"
	"os"

	"github.com/loaapp/arbor/arbortest"
)

// runtimeRootsChecked is code, or 1 when a node of the harness left a coding
// module's runtime root under /tmp (arbortest.RuntimeRootsLeft: only the
// roots this run's own nodes made, never a listing of /tmp). Both builds'
// TestMain end with it.
func runtimeRootsChecked(code int) int {
	if left := arbortest.RuntimeRootsLeft(); len(left) > 0 {
		fmt.Fprintf(os.Stderr, "arbortest: the coding module's runtime roots outlived their tests: %v\n", left)
		if code == 0 {
			return 1
		}
	}
	return code
}
