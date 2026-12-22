package sqlite_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/store/sqlite"
)

// Listing an app's prompts reads the app's rows once by the table's key and
// runs no subquery for each version (docs/tasks.md K-23), with no statistics
// and after an ANALYZE; each prompt is listed at its newest version, with
// that version's time.
func TestListingPromptsReadsEachVersionOnce(t *testing.T) {
	ctx := context.Background()
	k := openKernel(t)
	s, err := sqlite.New(k.DB())
	require.NoError(t, err)
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	for v := range 50 {
		for _, id := range []string{"greeting", "farewell"} {
			_, _, err := s.PutPrompt(ctx, catalog.Prompt{App: "app", ID: id, Text: fmt.Sprintf("%s %d", id, v), By: "op", CreatedAt: at.Add(time.Duration(v) * time.Minute)})
			require.NoError(t, err)
		}
	}
	got, err := s.ListPrompts(ctx, "app")
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, []string{"farewell", "greeting"}, []string{got[0].ID, got[1].ID})
	for _, p := range got {
		assert.Equal(t, 50, p.Latest)
		assert.Equal(t, at.Add(49*time.Minute), p.UpdatedAt, "the newest version's time")
	}
	for _, state := range []string{"no statistics", "analyzed"} {
		if state == "analyzed" {
			_, err := k.DB().Exec(`ANALYZE`)
			require.NoError(t, err)
		}
		rows, err := k.DB().Query(`EXPLAIN QUERY PLAN `+sqlite.ListPromptsQuery, "app")
		require.NoError(t, err)
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			require.NoError(t, rows.Scan(&id, &parent, &notused, &detail))
			plan = append(plan, detail)
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		joined := strings.Join(plan, "\n")
		t.Logf("%s:\n%s", state, joined)
		assert.Contains(t, joined, "SEARCH p USING", "%s: the app's rows by the key", state)
		assert.NotContains(t, joined, "SUBQUERY", "%s: no subquery for each version", state)
		assert.NotContains(t, joined, "SCAN p", "%s: no scan of the table", state)
	}
}
