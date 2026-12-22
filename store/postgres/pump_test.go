//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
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

func watched(t *testing.T, ctx context.Context) (*postgres.CoordinationStore, <-chan domain.WorkNotice, *domain.NoticeMailbox) {
	t.Helper()
	s, err := postgres.NewCoordinationStore(context.Background(), newPool(t))
	require.NoError(t, err)
	boxes := make(chan *domain.NoticeMailbox, 1)
	s.OnWorkWatch(func(mb *domain.NoticeMailbox) { boxes <- mb })
	ch, err := s.WatchWork(ctx)
	require.NoError(t, err)
	return s, ch, <-boxes
}

// The pump of a work watch is gone when the watch's context is done.
func TestTheWatchsPumpIsGoneWhenItsContextIsDone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, ch, mb := watched(t, ctx)
	cancel()
	pumpGone(t, ch, mb)
}

// The pump is gone when the listener's connection is lost (its backend
// terminated, as the contract's lost watch does), the context still live.
func TestTheWatchsPumpIsGoneWhenTheListenerIsLost(t *testing.T) {
	s, ch, mb := watched(t, context.Background())
	s.DropWatches()
	pumpGone(t, ch, mb)
}
