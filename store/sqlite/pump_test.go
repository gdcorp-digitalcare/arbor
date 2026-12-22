package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
)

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

func openWatched(t *testing.T) (*sqlite.Store, context.CancelFunc, <-chan domain.WorkNotice, *domain.NoticeMailbox) {
	t.Helper()
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = s.Close() })
	ch, err := s.WatchWork(ctx)
	require.NoError(t, err)
	mbs := s.WorkMailboxes()
	require.Len(t, mbs, 1)
	return s, cancel, ch, mbs[0]
}

// The pump of a work watch is gone when the watch's context is done.
func TestTheWatchsPumpIsGoneWhenItsContextIsDone(t *testing.T) {
	_, cancel, ch, mb := openWatched(t)
	cancel()
	pumpGone(t, ch, mb)
}

// The pump is gone when the store is closed, its watch's context still live.
func TestTheWatchsPumpIsGoneWhenTheStoreIsClosed(t *testing.T) {
	s, _, ch, mb := openWatched(t)
	require.NoError(t, s.Close())
	pumpGone(t, ch, mb)
}
