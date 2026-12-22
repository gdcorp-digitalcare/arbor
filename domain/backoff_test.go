package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

func TestOpenTurnBackoffSchedule(t *testing.T) {
	var got []time.Duration
	for _, n := range []int{0, 1, 2, 3, 4, 5, 6, 100} {
		got = append(got, domain.OpenTurnBackoff(n))
	}
	s := time.Second
	assert.Equal(t, []time.Duration{0, 5 * s, 10 * s, 20 * s, 40 * s, 60 * s, 60 * s, 60 * s}, got)
	assert.Zero(t, domain.OpenTurnBackoff(-1))
}
