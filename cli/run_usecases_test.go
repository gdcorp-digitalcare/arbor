package cli

import (
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// arbor run is a client of the node it starts: it posts the task, reads the
// session and its entry root's tail, and ends it through the use cases the
// edge runs (with the caller resolved as the edge resolves it), never by
// writing to or reading from the stores itself.
func TestRunGoesThroughTheUseCases(t *testing.T) {
	src, err := os.ReadFile("run.go")
	require.NoError(t, err)
	store := regexp.MustCompile(`\.Stores\.(Coord|Ephemeral|Artifacts)\b`)
	assert.Empty(t, store.FindAllString(string(src), -1), "run.go reaches a store past the use cases")
	for _, uc := range []string{"a.Callers.Session", "a.PostMessage.Do", "a.TerminateSession.Do", "a.ReadLedger.Do", "a.Tail.Read", "a.GetSession.Do"} {
		assert.Contains(t, string(src), uc)
	}
}
