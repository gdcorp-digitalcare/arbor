package arbortest

import (
	"os"
	"sort"
	"sync"
	"testing"
)

// The coding module's runtime roots (module/coding, runtimedir.go: the
// workspaces' short directories under /tmp, one root per coding home) the
// run's own nodes made: each is removed at its test's cleanup, and a
// package's TestMain may ask RuntimeRootsLeft whether any outlived its
// test. Only the roots this run's harness registered are ever looked at,
// never the rest of /tmp, which other runs and real nodes share.
var runtimeRoots = struct {
	mu    sync.Mutex
	roots map[string]bool
}{roots: map[string]bool{}}

// registerRuntimeRoot notes root as one of this run's and removes it at
// t's cleanup (registered before the node's own cleanup, so it runs after
// the node has stopped), failing t when it cannot.
func registerRuntimeRoot(t testing.TB, root string) {
	if root == "" {
		return
	}
	runtimeRoots.mu.Lock()
	runtimeRoots.roots[root] = true
	runtimeRoots.mu.Unlock()
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("arbortest: remove the coding module's runtime root %s: %v", root, err)
		}
		if left := LeftRoots([]string{root}); len(left) > 0 {
			t.Errorf("arbortest: the coding module's runtime root %s outlived its test", root)
		}
	})
}

// RuntimeRootsLeft are the runtime roots this run's nodes made that still
// exist: none once every test that made one has cleaned up.
func RuntimeRootsLeft() []string {
	runtimeRoots.mu.Lock()
	roots := make([]string, 0, len(runtimeRoots.roots))
	for r := range runtimeRoots.roots {
		roots = append(roots, r)
	}
	runtimeRoots.mu.Unlock()
	return LeftRoots(roots)
}

// LeftRoots are those of roots that still exist (a link counts: it is
// never followed), sorted.
func LeftRoots(roots []string) []string {
	var left []string
	for _, r := range roots {
		if _, err := os.Lstat(r); err == nil {
			left = append(left, r)
		}
	}
	sort.Strings(left)
	return left
}
