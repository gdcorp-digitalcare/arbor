package uplink

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The table of §3.2, row by row.
func TestAStreamsStates(t *testing.T) {
	ok := func(s *StreamState, from Side, f Frame) {
		t.Helper()
		took, err := s.Apply(from, f)
		require.NoError(t, err)
		assert.True(t, took)
	}
	bad := func(s *StreamState, from Side, f Frame) {
		t.Helper()
		_, err := s.Apply(from, f)
		assertClose(t, err, CloseViolation, f.Name())
	}

	// a request with a body, answered after it
	s := Begin(Open{S: 1, End: false})
	ok(s, FromEdge, Data{S: 1, Body: []byte("a")})
	ok(s, FromEdge, End{S: 1})
	bad(s, FromEdge, Data{S: 1, Body: []byte("a")}) // request data after the edge's end
	bad(s, FromNode, Data{S: 1, Body: []byte("a")}) // response data before head
	bad(s, FromNode, End{S: 1})
	ok(s, FromNode, Head{S: 1, Status: 200})
	bad(s, FromNode, Head{S: 1, Status: 200}) // a second head
	ok(s, FromNode, Data{S: 1, Body: []byte("b")})
	ok(s, FromNode, End{S: 1})
	assert.True(t, s.Closed())
	took, err := s.Apply(FromNode, Data{S: 1, Body: []byte("late")})
	assert.NoError(t, err, "a frame for a closed stream is discarded, not a violation")
	assert.False(t, took)

	// a head while the request is still open: admitted
	s = Begin(Open{S: 2})
	ok(s, FromEdge, Data{S: 2, Body: []byte("a")})
	ok(s, FromNode, Head{S: 2, Status: 200})
	ok(s, FromEdge, Data{S: 2, Body: []byte("b")})
	ok(s, FromNode, Data{S: 2, Body: []byte("c")})
	ok(s, FromNode, End{S: 2})
	assert.False(t, s.Closed(), "the request is still open: the node then resets it with cancel")
	ok(s, FromNode, Reset{S: 2, Code: ResetCancel})
	assert.True(t, s.Closed())
	assert.True(t, s.WasReset())

	// open with end: true, head with end: true
	s = Begin(Open{S: 3, End: true})
	bad(s, FromEdge, Data{S: 3, Body: []byte("a")})
	bad(s, FromEdge, End{S: 3})
	ok(s, FromNode, Head{S: 3, Status: 204, End: true})
	assert.True(t, s.Closed())

	// a head with end: true while the request is open
	s = Begin(Open{S: 4})
	ok(s, FromNode, Head{S: 4, Status: 413, End: true})
	assert.False(t, s.Closed())
	ok(s, FromEdge, Data{S: 4, Body: []byte("in flight")})
	ok(s, FromNode, Reset{S: 4, Code: ResetCancel})
	assert.True(t, s.Closed())

	// a reset either way, in any open state
	s = Begin(Open{S: 5, End: true})
	ok(s, FromEdge, Reset{S: 5, Code: ResetCancel})
	took, err = s.Apply(FromEdge, Reset{S: 5, Code: ResetCancel})
	assert.NoError(t, err)
	assert.False(t, took, "both sides reset at once: the second is discarded")

	// frames of the wrong side
	s = Begin(Open{S: 6, End: true})
	bad(s, FromEdge, Head{S: 6, Status: 200})
	bad(s, FromNode, Open{S: 6})
}

// The table remembers every id: an open for one seen is a violation, and a
// late frame of a closed stream is discarded.
func TestTheTable(t *testing.T) {
	tb := NewTable()
	_, err := tb.Begin(Open{S: 7, End: true})
	require.NoError(t, err)
	assert.Equal(t, 1, tb.Open())
	s, err := tb.Apply(FromNode, Head{S: 7, Status: 200, End: true})
	require.NoError(t, err)
	assert.True(t, s.Closed())
	assert.Equal(t, 0, tb.Open())
	assert.True(t, tb.Seen(7))
	_, err = tb.Begin(Open{S: 7, End: true})
	assertClose(t, err, CloseViolation, "an open for an id seen")
	s, err = tb.Apply(FromEdge, Data{S: 7, Body: []byte("late")})
	assert.NoError(t, err)
	assert.Nil(t, s, "discarded")
	s, err = tb.Apply(FromEdge, Reset{S: 99, Code: ResetCancel})
	assert.NoError(t, err)
	assert.Nil(t, s, "an id never opened: discarded")
	_, err = tb.Apply(FromNode, Ping{})
	assert.Error(t, err)
	_, err = tb.Begin(Open{S: 8})
	require.NoError(t, err)
	_, err = tb.Apply(FromNode, Data{S: 8, Body: []byte("x")})
	assertClose(t, err, CloseViolation, "response data before head")
}
