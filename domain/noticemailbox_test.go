package domain_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// pumped starts the mailbox's pump as a store's watch does and returns a
// channel closed when it has returned, so a test can wait for the end of
// what the mailbox started (no sleep, no goroutine count).
func pumped(ctx context.Context, m *domain.NoticeMailbox) <-chan struct{} {
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		m.Pump(ctx)
	}()
	return ended
}

func read(t *testing.T, ch <-chan domain.WorkNotice, why string) domain.WorkNotice {
	t.Helper()
	select {
	case n, ok := <-ch:
		require.True(t, ok, "the channel closed: %s", why)
		return n
	case <-time.After(10 * time.Second):
		require.FailNow(t, "timeout", why)
		return domain.WorkNotice{}
	}
}

func wn(agent, hint string) domain.WorkNotice {
	return domain.WorkNotice{AgentID: agent, NodeHint: hint}
}

func balanced(t *testing.T, m *domain.NoticeMailbox) domain.NoticeCounts {
	t.Helper()
	c := m.Counts()
	assert.Equal(t, c.Put, c.Handed+c.Merged+c.Waiting, "put = handed + merged + waiting: %+v", c)
	return c
}

func TestAMailboxHandsNoticesOverInArrivalOrder(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	m := domain.NewNoticeMailbox()
	ended := pumped(ctx, m)
	const n = 1000 // past the conduit
	for i := 0; i < n; i++ {
		m.Put(wn(fmt.Sprintf("a%d", i), ""))
	}
	for i := 0; i < n; i++ {
		got := read(t, m.Chan(), "a notice")
		assert.Equal(t, fmt.Sprintf("a%d", i), got.AgentID)
		assert.Zero(t, got.Merged)
	}
	c := balanced(t, m)
	assert.EqualValues(t, n, c.Put)
	assert.EqualValues(t, n, c.Handed)
	assert.Zero(t, c.Merged)
	cancel()
	<-ended
}

func TestANoticeForAKeyAlreadyWaitingIsMergedAndCounted(t *testing.T) {
	m := domain.NewNoticeMailbox() // no pump: nothing is handed over past the conduit
	for i := 0; i < 256; i++ {     // fill the conduit
		m.Put(wn(fmt.Sprintf("fill%d", i), ""))
	}
	for i := 0; i < 5; i++ {
		m.Put(wn("x", "node-a"))
	}
	m.Put(wn("x", "node-b")) // another hint is another key
	m.Put(wn("y", "node-a"))
	c := balanced(t, m)
	assert.EqualValues(t, 3, c.Waiting, "x/node-a, x/node-b, y/node-a")
	assert.EqualValues(t, 4, c.Merged)

	ctx, cancel := context.WithCancel(context.Background())
	ended := pumped(ctx, m)
	for i := 0; i < 256; i++ {
		read(t, m.Chan(), "a filler")
	}
	a := read(t, m.Chan(), "x/node-a")
	b := read(t, m.Chan(), "x/node-b")
	y := read(t, m.Chan(), "y/node-a")
	assert.Equal(t, domain.WorkNotice{AgentID: "x", NodeHint: "node-a", Merged: 4}, a)
	assert.Equal(t, domain.WorkNotice{AgentID: "x", NodeHint: "node-b"}, b)
	assert.Equal(t, domain.WorkNotice{AgentID: "y", NodeHint: "node-a"}, y)
	c = balanced(t, m)
	assert.EqualValues(t, 0, c.Waiting)
	cancel()
	<-ended
}

// What waits is bounded by the distinct keys raised, however often each is
// raised.
func TestWhatWaitsIsBoundedByTheDistinctKeys(t *testing.T) {
	m := domain.NewNoticeMailbox()
	for i := 0; i < 256; i++ {
		m.Put(wn(fmt.Sprintf("fill%d", i), ""))
	}
	const keys, repeats = 100, 50
	for r := 0; r < repeats; r++ {
		for k := 0; k < keys; k++ {
			m.Put(wn(fmt.Sprintf("k%d", k), ""))
		}
	}
	c := balanced(t, m)
	assert.EqualValues(t, keys, c.Waiting, "after %d keys and %d puts of each, %d wait", keys, repeats, keys)
	assert.EqualValues(t, keys*(repeats-1), c.Merged)
}

// The ordering that must never fail: a notice handed over, the watcher reads
// its inbox, a new message is committed and its notice is put: it is not
// merged into the one already taken. Forced here with the notice waiting
// behind a full conduit when the first is put, handed, and the second put.
func TestANoticeAfterOneWasHandedIsNew(t *testing.T) {
	m := domain.NewNoticeMailbox()
	for i := 0; i < 256; i++ {
		m.Put(wn(fmt.Sprintf("fill%d", i), ""))
	}
	m.Put(wn("x", "")) // M1's notice, waiting
	ctx, cancel := context.WithCancel(context.Background())
	ended := pumped(ctx, m)
	var got domain.WorkNotice
	for got.AgentID != "x" {
		got = read(t, m.Chan(), "x's first notice")
	}
	// handed and read: the inbox is read now, then M2 commits
	m.Put(wn("x", ""))
	second := read(t, m.Chan(), "x's second notice")
	assert.Equal(t, domain.WorkNotice{AgentID: "x"}, second, "M2's notice arrives, merged into nothing")
	assert.Zero(t, got.Merged)
	balanced(t, m)
	cancel()
	<-ended
}

// The pump is the watch's: it ends with the watch's context, and the channel
// closes; Close ends it too, and what it holds is still read.
func TestNothingOutlivesTheWatch(t *testing.T) {
	t.Run("the context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		m := domain.NewNoticeMailbox()
		ended := pumped(ctx, m)
		m.Put(wn("a", ""))
		cancel()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			require.FailNow(t, "the pump outlived its context")
		}
		assert.Equal(t, "a", read(t, m.Chan(), "what it held").AgentID)
		_, ok := <-m.Chan()
		assert.False(t, ok, "closed")
		m.Put(wn("late", ""))
		assert.EqualValues(t, 1, m.Counts().Put, "a put after the end counts nothing")
	})
	t.Run("Close", func(t *testing.T) {
		m := domain.NewNoticeMailbox()
		ended := pumped(context.Background(), m)
		m.Put(wn("a", ""))
		m.Close()
		m.Close()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			require.FailNow(t, "the pump outlived Close")
		}
		assert.Equal(t, "a", read(t, m.Chan(), "what it held").AgentID)
		_, ok := <-m.Chan()
		assert.False(t, ok, "closed")
	})
	t.Run("Close with the pump holding a notice nobody reads", func(t *testing.T) {
		m := domain.NewNoticeMailbox()
		for i := 0; i < 256; i++ {
			m.Put(wn(fmt.Sprintf("fill%d", i), ""))
		}
		m.Put(wn("held", "")) // the pump takes it and blocks on the full conduit
		ended := pumped(context.Background(), m)
		m.Close()
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			require.FailNow(t, "the pump outlived Close while holding a notice")
		}
		n := 0
		for range m.Chan() { // closed: the conduit's own, then the end
			n++
		}
		assert.Equal(t, 256, n)
	})
}
