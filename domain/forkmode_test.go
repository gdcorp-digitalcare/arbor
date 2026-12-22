package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A session is a fork when its params carry `fork`; a fork key that does
// not parse is still a fork.
func TestForkOfReadsTheSessionParams(t *testing.T) {
	_, ok := domain.ForkOf(json.RawMessage(`{"vars":{}}`))
	assert.False(t, ok, "no fork key: not a fork")
	_, ok = domain.ForkOf(nil)
	assert.False(t, ok)
	_, ok = domain.ForkOf(json.RawMessage(`{"fork":null}`))
	assert.False(t, ok)

	f, ok := domain.ForkOf(json.RawMessage(`{"fork":{"from":"s1","at":42,"replay":true}}`))
	require.True(t, ok)
	assert.Equal(t, "s1", f.From)
	assert.Equal(t, int64(42), f.At)
	assert.True(t, f.Replay)

	_, ok = domain.ForkOf(json.RawMessage(`{"fork":"garbled"}`))
	require.True(t, ok, "a fork key that does not parse is still a fork")
}
