//go:build !unix

package loop_test

import "time"

// cpuTime falls back to the clock where getrusage is not available.
func cpuTime() time.Duration { return time.Duration(time.Now().UnixNano()) }
