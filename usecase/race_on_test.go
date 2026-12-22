//go:build race

package usecase

// raceEnabled says the race detector is on: it adds its own allocations to
// every read, so a bound on a read's bytes holds only without it.
const raceEnabled = true
