//go:build race

package sqlite_test

// raceEnabled says the race detector is on: the SQLite driver is Go, and
// under the detector a generated session's reads take some thirty times as
// long, so a test that runs very many of them says it runs without it.
const raceEnabled = true
