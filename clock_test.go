package arbor

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The node's clock hands out instants at the microsecond, the resolution
// Postgres keeps: an instant with a sub-microsecond part reaches the store
// rounded in a JSON row and truncated as a parameter, so a message due "now"
// read as due a microsecond later and raised no work notice
// (docs/load/2026-11-16b.md). The machine's own clock may have no such part
// (macOS), so the rule is tested on made instants.
func TestTheClocksInstantsHaveNoSubMicrosecondPart(t *testing.T) {
	base := time.Now()
	for _, ns := range []time.Duration{0, 1, 400, 500, 600, 999} {
		in := base.Truncate(time.Microsecond).Add(ns)
		out := atMicrosecond(in)
		assert.Zero(t, out.Nanosecond()%1000, "+%dns", ns)
		assert.False(t, out.After(in), "+%dns: never later than the instant read", ns)
		assert.Less(t, in.Sub(out), time.Microsecond, "+%dns", ns)
	}
	assert.Zero(t, SystemClock{}.Now().Nanosecond()%1000)
}

// The instant keeps its monotonic reading, so the difference of two of the
// clock's instants does not follow a step of the wall clock.
func TestTheClocksInstantsKeepTheirMonotonicReading(t *testing.T) {
	in := time.Now().Add(600)
	assert.Contains(t, in.String(), " m=", "the test's own instant has one")
	assert.True(t, strings.Contains(atMicrosecond(in).String(), " m="), "kept")
	assert.True(t, strings.Contains(SystemClock{}.Now().String(), " m="))
}
