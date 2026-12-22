package telemetry

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// The resident set off Linux, where no file says it: macOS gives a process
// its own current resident set only through a Mach call (cgo) or through
// ps, so the node runs ps for it, once a sample, bounded by psTimeout. A
// failure leaves the field absent, never a made-up number.

// commandRunner runs a command and answers what it wrote to stdout: the
// seam a test replaces so it runs no process.
type commandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

// psCommand is ps by its absolute path: a node launchd starts has a
// minimal PATH.
const psCommand = "/bin/ps"

// psTimeout bounds one ps run.
const psTimeout = 2 * time.Second

// runCommand is the commandRunner that runs the command.
func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

// psRSS is pid's resident set in bytes as `ps -o rss= -p <pid>` says it
// (in KiB), through run, within timeout; ok is false when ps fails, times
// out or says something that is not a count.
func psRSS(run commandRunner, pid int, timeout time.Duration) (int64, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := run(ctx, psCommand, "-o", "rss=", "-p", strconv.Itoa(pid))
	if err != nil || ctx.Err() != nil {
		return 0, false
	}
	kib, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil || kib <= 0 {
		return 0, false
	}
	return kib * 1024, true
}
