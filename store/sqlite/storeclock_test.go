package sqlite_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// The database's own clock, against this process's: one machine, so within
// a couple of seconds.
func TestStoreClock_Contract(t *testing.T) {
	coordtest.RunStoreClock(t, func(t *testing.T) coordtest.ClockSubject {
		s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
		require.NoError(t, err)
		return coordtest.ClockSubject{Store: s, Now: time.Now, Slack: 2 * time.Second, Down: func() { require.NoError(t, s.Close()) }}
	})
}
