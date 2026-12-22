//go:build !unix

package coding

import "os"

// Without flock nothing is locked: Hold warns, the start goes on, and the
// start's sweep of the trees does not run (as the SQLite store takes no
// lock there).
func lockHome(string) (*os.File, bool, error) { return nil, false, nil }

func unlockHome(*os.File) {}
