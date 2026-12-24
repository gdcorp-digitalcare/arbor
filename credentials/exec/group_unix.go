//go:build unix

package exec

import (
	osexec "os/exec"
	"syscall"
)

// own puts the command in a process group of its own and kills the whole
// group when its context ends, so a descendant does not outlive the
// deadline.
func own(cmd *osexec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// reap kills what is left of the command's process group, best effort: a
// child it forked does not outlive a normal exit. (The group's id is the
// leader's pid; with no member left the call finds nothing.)
func reap(cmd *osexec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
