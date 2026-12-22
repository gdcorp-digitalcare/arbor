//go:build unix

package telemetry

import (
	"runtime"
	"syscall"
)

// processCPU is the process's user and system CPU time, in seconds.
func processCPU() (float64, bool) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, false
	}
	sec := func(tv syscall.Timeval) float64 { return float64(tv.Sec) + float64(tv.Usec)/1e6 }
	return sec(ru.Utime) + sec(ru.Stime), true
}

// processMaxRSS is the process's peak resident set in bytes (getrusage's
// ru_maxrss: bytes on Darwin, kilobytes elsewhere). Darwin gives no
// current resident set without cgo (processRSS runs ps for it), so the
// peak is what every Unix reads here.
func processMaxRSS() (int64, bool) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, false
	}
	n := int64(ru.Maxrss)
	if runtime.GOOS != "darwin" && runtime.GOOS != "ios" {
		n *= 1024
	}
	return n, n > 0
}
