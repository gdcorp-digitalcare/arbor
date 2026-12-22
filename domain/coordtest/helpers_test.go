package coordtest

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// A store that delivers through LISTEN/NOTIFY can hand an earlier write's
// notice over after a later commit: the next notice on the watcher is not
// the one the commit under test caused. collect takes whichever is first;
// awaitWork waits for the agent the write must wake.
func TestAwaitWork_SkipsEarlierWritesNotices(t *testing.T) {
	feed := func() <-chan domain.WorkNotice {
		ch := make(chan domain.WorkNotice, 8)
		ch <- domain.WorkNotice{AgentID: "one", SessionID: s1ID}                  // a late notice from an earlier write
		ch <- domain.WorkNotice{AgentID: "child", SessionID: s1ID, NodeHint: "a"} // the commit under test
		return ch
	}
	assert.Equal(t, "one", collect(t, feed(), 1)[0].AgentID, "collect takes the first: the wrong one")

	got := awaitWork(t, feed(), "child")
	if assert.Len(t, got, 1) {
		assert.Equal(t, domain.WorkNotice{AgentID: "child", SessionID: s1ID, NodeHint: "a"}, got[0])
	}

	ch := make(chan domain.WorkNotice, 4)
	ch <- domain.WorkNotice{AgentID: "a"}
	ch <- domain.WorkNotice{AgentID: "x"}
	ch <- domain.WorkNotice{AgentID: "a"}
	assert.Len(t, awaitWork(t, ch, "a", "a"), 2, "an id listed twice is owed twice")
}
