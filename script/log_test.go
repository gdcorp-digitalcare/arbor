package script_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// ctx.log lines are the session's: they carry its facets, the turn's epoch
// and step, and source=script, so the session logs view can tell them from
// the loop's and the runtime's.
func TestScriptLogCarriesFacetsAndSource(t *testing.T) {
	f := newFixture(t, nil)
	_, err := f.step(t, f.agent("front", domain.AgentRunning), msg(3, domain.KindUserMsg, `{"text":"hi"}`))
	require.NoError(t, err)
	var line string
	for _, l := range strings.Split(f.logs.String(), "\n") {
		if strings.Contains(l, "msg=turned") {
			line = l
		}
	}
	require.NotEmpty(t, line)
	for _, want := range []string{"session.id=s1", "agent.id=front-1", "turn.epoch=2", "turn.step=1", "source=script", "n=1"} {
		assert.Contains(t, line, want)
	}
}
