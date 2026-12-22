//go:build measure

package sqlite_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// go test -tags measure -run TestMeasureAnswerInsert -count=1 -v ./store/sqlite/
func TestMeasureAnswerInsert(t *testing.T) {
	for run := 1; run <= 3; run++ {
		s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
		require.NoError(t, err)
		without, with := coordtest.MeasureAnswerInsert(t, s, 400)
		t.Logf("run %d: InsertMessage median without %v, with IfLedgerHead %v", run, without, with)
		require.NoError(t, s.Close())
	}
}
