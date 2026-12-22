//go:build !linux && !darwin

package telemetry

// processRSS has no portable current-RSS reading off Linux.
func processRSS() (int64, bool) { return 0, false }

// processFDs has no /proc to count off Linux.
func processFDs() (int64, bool) { return 0, false }
