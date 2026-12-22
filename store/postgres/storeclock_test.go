//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The server's clock_timestamp(), against this process's: one machine, so
// within a couple of seconds.
func TestStoreClock_Contract(t *testing.T) {
	coordtest.RunStoreClock(t, func(t *testing.T) coordtest.ClockSubject {
		pool := newPool(t)
		s, err := postgres.NewCoordinationStore(context.Background(), pool)
		require.NoError(t, err)
		return coordtest.ClockSubject{Store: s, Now: time.Now, Slack: 2 * time.Second, Down: pool.Close}
	})
}
