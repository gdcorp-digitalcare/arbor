package arbor

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Two nodes on one host under one pid (two containers on the host's network,
// each pid 1) get different default ids.
func TestTwoNodesOnOneHostAndPidGetDifferentIDs(t *testing.T) {
	a, b := defaultNodeID("host", 1), defaultNodeID("host", 1)
	assert.NotEqual(t, a, b)
	for _, id := range []string{a, b} {
		assert.Regexp(t, regexp.MustCompile(`^host-1-[0-9a-f]{8}$`), id)
	}
}
