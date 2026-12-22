package sqlite

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The placement column's expression is domain.PlacementOf's rule in SQL.
func TestPlacementColumnIsPlacementOf(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	defer s.Close()
	expr := placementColumns("PLACEMENT_OF(x)")
	for _, id := range []string{"care.1", "care.a.b", "s1", "", ".x", "Care.x", "a b.x", "-a.x", "_a.x", "9.x", "a-b_c.x",
		"arbor-quality.00000000-0000-4000-8000-000000000001", strings.Repeat("a", 64) + ".x", strings.Repeat("a", 65) + ".x", "a/b.x", "é.x"} {
		var got string
		require.NoError(t, s.DB().QueryRow(`SELECT `+expr+` FROM (SELECT ? AS x)`, id).Scan(&got))
		assert.Equal(t, domain.PlacementOf(id), got, "id %q", id)
	}
}
