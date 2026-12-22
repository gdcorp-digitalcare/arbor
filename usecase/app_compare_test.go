package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// view/compare: b's configuration against a's key by key, and the files
// when their releases differ.
func TestRevisionsView_Compare(t *testing.T) {
	now := time.Date(2026, 11, 9, 3, 10, 0, 0, time.UTC)
	_, views := revisionsFixture(t, now)
	v, err := views.Compare(context.Background(), "care", usecase.RevisionCompareQuery{A: 1, B: 2})
	require.NoError(t, err)
	assert.Equal(t, usecase.RevisionCompareSide{Revision: 1, Release: "1.0.0"}, v.A)
	assert.Len(t, v.Keys, 2)
	assert.NotNil(t, v.Files, "the releases differ")
	same, err := views.Compare(context.Background(), "care", usecase.RevisionCompareQuery{A: 2, B: 2})
	require.NoError(t, err)
	assert.Empty(t, same.Keys)
	// one release: no file differs, and the lists are [] all the same (the
	// console counts entries)
	raw, err := json.Marshal(same)
	require.NoError(t, err)
	var body map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &body))
	assert.JSONEq(t, `[]`, string(body["files"]))
	assert.JSONEq(t, `[]`, string(body["keys"]))
	_, err = views.Compare(context.Background(), "care", usecase.RevisionCompareQuery{A: 1})
	assert.True(t, domain.HasCode(err, "req.invalid"))
}
