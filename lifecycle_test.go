package arbor

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The first component to end, for any reason, is visible on first(); each
// is waited on through its own done channel, so taking one's result never
// strands a later wait.
func TestComponentsFirstExitAndWait(t *testing.T) {
	cs := newComponents()
	release := make(chan struct{})
	boom := errors.New("listen failed")
	cs.start("http", func() error { return boom })
	cs.start("node", func() error { <-release; return nil })
	select {
	case <-cs.first():
	case <-time.After(10 * time.Second):
		t.Fatal("no first exit")
	}
	close(release)
	never := make(chan struct{})
	assert.Empty(t, cs.wait(never), "every component stopped")
	assert.ErrorIs(t, cs.err(), boom)
}

// A component that never stops does not hang the shutdown: once the grace
// channel closes, wait returns the names still running.
func TestComponentsWaitGivesUpAfterGraceAndNamesTheStragglers(t *testing.T) {
	cs := newComponents()
	stuck := make(chan struct{})
	defer close(stuck)
	cs.start("node", func() error { <-stuck; return nil })
	cs.start("http", func() error { return nil })
	cs.start("sse", func() error { <-stuck; return nil })
	<-cs.first()
	grace := make(chan struct{})
	close(grace)
	require.Equal(t, []string{"node", "sse"}, cs.wait(grace))
	assert.NoError(t, cs.err(), "only finished components report")
}
