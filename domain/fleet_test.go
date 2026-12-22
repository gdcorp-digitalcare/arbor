package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// A node event flattens into one stream entry (kind, at, its fields) and
// reads back the same; the key lives in the fleet's slot, one per node.
func TestNodeEventRoundTripsThroughStreamFields(t *testing.T) {
	at := time.Date(2026, 10, 1, 12, 0, 0, 123456789, time.UTC)
	e := domain.NodeEvent{At: at, Node: "n1", Kind: domain.NodeEventClaim, Fields: map[string]string{"agent.id": "a1", "due": "2"}}

	f := e.StreamFields()
	assert.Equal(t, map[string]string{"kind": "claim", "at": "2026-10-01T12:00:00.123456789Z", "agent.id": "a1", "due": "2"}, f)

	back := domain.NodeEventOf("n1", f)
	assert.Equal(t, e.Kind, back.Kind)
	assert.Equal(t, e.Node, back.Node)
	assert.True(t, at.Equal(back.At))
	assert.Equal(t, e.Fields, back.Fields)

	assert.Equal(t, domain.Key{Session: "fleet", Name: "node-events:n1"}, domain.NodeEventsKey("n1"))
	assert.Equal(t, domain.FleetKey().Session, domain.NodeEventsKey("n1").Session, "same hash slot as the fleet hash")
}

// A malformed at reads as the zero time rather than failing the read.
func TestNodeEventOfToleratesABadTime(t *testing.T) {
	e := domain.NodeEventOf("n1", map[string]string{"kind": "poll", "at": "yesterday"})
	assert.True(t, e.At.IsZero())
	assert.Equal(t, "poll", e.Kind)
	assert.Empty(t, e.Fields)
}

// A node's notices have a window of their own beside its events, in the
// same hash slot; a read names it, and an unknown name is none.
func TestNodeNoticesHaveTheirOwnWindow(t *testing.T) {
	assert.Equal(t, domain.Key{Session: "fleet", Name: "node-notices:n1"}, domain.NodeNoticesKey("n1"))
	assert.Equal(t, domain.NodeEventsKey("n1").Session, domain.NodeNoticesKey("n1").Session, "same hash slot as the events")
	assert.NotEqual(t, domain.NodeEventsKey("n1"), domain.NodeNoticesKey("n1"))
	for window, want := range map[string]domain.Key{
		"": domain.NodeEventsKey("n1"), domain.NodeWindowEvents: domain.NodeEventsKey("n1"), domain.NodeWindowNotices: domain.NodeNoticesKey("n1"),
	} {
		got, ok := domain.NodeWindowKey("n1", window)
		assert.True(t, ok, window)
		assert.Equal(t, want, got, window)
	}
	_, ok := domain.NodeWindowKey("n1", "everything")
	assert.False(t, ok)
}
