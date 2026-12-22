package telemetry

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// A Mac node's resident set is what ps says, in bytes; ps failing, timing
// out or saying something else leaves it absent. The command is the
// test's: no process runs.
func TestPSRSSReadsWhatPSSays(t *testing.T) {
	var asked []string
	says := func(out string, err error) commandRunner {
		return func(_ context.Context, name string, args ...string) ([]byte, error) {
			asked = append([]string{name}, args...)
			return []byte(out), err
		}
	}
	n, ok := psRSS(says("  51200\n", nil), 4242, time.Second)
	assert.True(t, ok)
	assert.Equal(t, int64(51200*1024), n)
	assert.Equal(t, []string{"/bin/ps", "-o", "rss=", "-p", "4242"}, asked)

	for name, run := range map[string]commandRunner{
		"ps failed":       says("", errors.New("exit status 1")),
		"not a count":     says("RSS\n", nil),
		"nothing":         says("", nil),
		"no such process": says("0", nil),
		"timed out": func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
			<-ctx.Done()
			return []byte("100"), nil
		},
	} {
		_, ok := psRSS(run, 1, time.Millisecond)
		assert.False(t, ok, name)
	}
}
