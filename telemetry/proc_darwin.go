//go:build darwin

package telemetry

import "os"

// processRSS is the resident set ps says (psRSS): Darwin has no /proc.
func processRSS() (int64, bool) { return psRSS(runCommand, os.Getpid(), psTimeout) }

// processFDs has no /proc to count on Darwin.
func processFDs() (int64, bool) { return 0, false }
