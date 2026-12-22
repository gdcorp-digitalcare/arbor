//go:build integration && measure

package ledger_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/postgres"
)

// go test -tags 'integration measure' -run TestMeasureAnswerInsert -count=1 -v ./store/postgres/
func TestMeasureAnswerInsert(t *testing.T) {
	for run := 1; run <= 3; run++ {
		pool := newPlanPool(t)
		s, err := postgres.NewCoordinationStore(context.Background(), pool)
		require.NoError(t, err)
		without, with := coordtest.MeasureAnswerInsert(t, s, 400)
		t.Logf("run %d: InsertMessage median without %v, with IfLedgerHead %v", run, without, with)
	}
}
