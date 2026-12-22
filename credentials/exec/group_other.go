//go:build !unix

package exec

import osexec "os/exec"

// own kills the command's process when its context ends (no process groups
// here).
func own(cmd *osexec.Cmd) {
	cmd.Cancel = func() error { return cmd.Process.Kill() }
}

// reap does nothing here: there are no process groups.
func reap(*osexec.Cmd) {}
