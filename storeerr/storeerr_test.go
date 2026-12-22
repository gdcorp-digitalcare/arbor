package storeerr_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/storeerr"
)

func TestTheZeroClassIsInternal(t *testing.T) {
	var c storeerr.Class
	assert.Equal(t, storeerr.Internal, c)
	assert.Equal(t, "internal", c.String())
	assert.Equal(t, "unavailable", storeerr.Unavailable.String())
	assert.Equal(t, "driver", storeerr.Driver.String())
}

func TestDone(t *testing.T) {
	bg := context.Background()
	cancelled, cancel := context.WithCancel(bg)
	cancel()
	assert.True(t, storeerr.Done(cancelled, errors.New("whatever the driver said")), "the call's context is done")
	assert.True(t, storeerr.Done(bg, fmt.Errorf("x: %w", context.Canceled)))
	assert.True(t, storeerr.Done(bg, fmt.Errorf("x: %w", context.DeadlineExceeded)))
	assert.True(t, storeerr.Done(bg, fmt.Errorf("read tcp: %w", os.ErrDeadlineExceeded)))
	assert.True(t, storeerr.Done(nil, context.Canceled), "a nil context is no context")
	assert.False(t, storeerr.Done(bg, errors.New("sql: Scan error")))
	assert.False(t, storeerr.Done(nil, errors.New("sql: Scan error")))
}
