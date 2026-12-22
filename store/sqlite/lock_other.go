//go:build !unix

package sqlite

import "os"

// Without flock the node takes no lock, and Running reports nothing runs:
// a clone there relies on the operator having stopped the node.
func lockFile(string) *os.File { return nil }

func unlockFile(*os.File) {}

// Running always reports false where the platform has no advisory locks.
func Running(string) (int, bool) { return 0, false }
