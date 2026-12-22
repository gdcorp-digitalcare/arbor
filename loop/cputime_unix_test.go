//go:build unix

package loop_test

import (
	"syscall"
	"time"
)

// cpuTime is the CPU time this process has used, user and system: the work
// done, whatever else the machine is running. The screen's linearity test
// measures it rather than the clock, so a loaded laptop (the CI runners and
// a gate share one) does not fail a linear screen.
func cpuTime() time.Duration {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return time.Duration(0)
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
