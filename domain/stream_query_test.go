package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A backlog read of every session with the delivered rows included is not a
// query the model has (docs/bugs.md, the K-row found with the tail's heal):
// it walks the whole outbox, and no caller asks it.
func TestStreamQueryCheckRefusesEverySessionWithDeliveredRows(t *testing.T) {
	err := domain.StreamQuery{Delivered: true}.Check()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "code %q", domain.CodeOf(err))
	de := domain.As(err)
	require.NotNil(t, de)
	require.Len(t, de.Details, 1)
	assert.Equal(t, "session", de.Details[0].Field)

	// the other shapes stay queries
	for name, q := range map[string]domain.StreamQuery{
		"every session, undelivered": {},
		"a session, undelivered":     {Session: "s"},
		"a session, delivered":       {Session: "s", Stream: "a", After: 3, Delivered: true, Limit: 10},
		"aged sweep":                 {Limit: 5},
	} {
		assert.NoError(t, q.Check(), name)
	}
}
