//go:build measure

package memory_test

import (
	"testing"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/memory"
)

// go test -tags measure -run TestMeasureAnswerInsert -count=1 -v ./store/memory/
func TestMeasureAnswerInsert(t *testing.T) {
	for run := 1; run <= 3; run++ {
		without, with := coordtest.MeasureAnswerInsert(t, memory.NewCoordinationStore(), 400)
		t.Logf("run %d: InsertMessage median without %v, with IfLedgerHead %v", run, without, with)
	}
}
