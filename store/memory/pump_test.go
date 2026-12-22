package memory

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// soleWorkMailbox is the mailbox of the one work watch open.
func soleWorkMailbox(t *testing.T, s *CoordinationStore) *domain.NoticeMailbox {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Len(t, s.workWatchers, 1)
	for _, mb := range s.workWatchers {
		return mb
	}
	return nil
}

// pumpGone waits, with a hang guard, for the watch's channel to close and
// for the pump to have returned (Done): no sleep, no goroutine count.
func pumpGone(t *testing.T, ch <-chan domain.WorkNotice, mb *domain.NoticeMailbox) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for open := true; open; {
		select {
		case _, ok := <-ch:
			open = ok
		case <-timeout:
			require.FailNow(t, "the watch's channel never closed")
		}
	}
	select {
	case <-mb.Done():
	case <-timeout:
		require.FailNow(t, "the pump never returned")
	}
}

// The pump of a work watch is gone when the watch's context is done.
func TestTheWatchsPumpIsGoneWhenItsContextIsDone(t *testing.T) {
	s := NewCoordinationStore()
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := s.WatchWork(ctx)
	require.NoError(t, err)
	mb := soleWorkMailbox(t, s)
	cancel()
	pumpGone(t, ch, mb)
}

// The pump is gone when the store drops its watches (a listener lost).
func TestTheWatchsPumpIsGoneWhenTheStoreDropsItsWatches(t *testing.T) {
	s := NewCoordinationStore()
	ch, err := s.WatchWork(context.Background())
	require.NoError(t, err)
	mb := soleWorkMailbox(t, s)
	s.DropWatches()
	pumpGone(t, ch, mb)
}
