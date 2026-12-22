//go:build !race

package loop_test

// raceBuild says the race detector is on: it makes the screen's timing
// cases some ten times slower.
const raceBuild = false
