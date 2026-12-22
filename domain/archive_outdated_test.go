package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// The refusal says which way the versions differ: a file of an older format
// was written by an older Arbor, one of a newer format by a newer one.
func TestArchiveOutdatedNamesWhichArborWroteIt(t *testing.T) {
	older := domain.ArchiveOutdated("s-1", 20, 21)
	assert.Contains(t, older.Reason, "version 20, written by an older Arbor; this node reads version 21")
	newer := domain.ArchiveOutdated("s-1", 22, 21)
	assert.Contains(t, newer.Reason, "version 22, written by a newer Arbor; this node reads version 21")
	assert.Equal(t, domain.CodeArchiveOutdated, newer.Code)
	assert.False(t, newer.Retryable)
}
