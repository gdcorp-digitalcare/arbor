//go:build !unix

package telemetry

// processCPU has no getrusage off Unix.
func processCPU() (float64, bool) { return 0, false }

// processMaxRSS has no getrusage off Unix.
func processMaxRSS() (int64, bool) { return 0, false }
