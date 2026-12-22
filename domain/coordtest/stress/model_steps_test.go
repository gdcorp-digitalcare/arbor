package stress_test

import (
	"testing"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/domain/coordtest/stress"
)

// The reference model reads steps as the stores do: by position, every
// step once to a reader that pages them (docs/read-write.md W8).
func TestTheModelReadsStepsByPosition(t *testing.T) {
	coordtest.StepsAreReadByPosition(t, stress.NewModel())
}

// The reference model refuses the backlog read every store refuses
// (StreamQuery.Check): a read of every session with its delivered rows.
func TestTheModelRefusesEverySessionDelivered(t *testing.T) {
	coordtest.StreamBacklogRefusesEverySessionDelivered(t, stress.NewModel())
}

// The reference model refuses a step whose meter names a kernel counter,
// as every store does, and numbers its steps by the counter.
func TestTheModelRefusesAKernelCounterInAStep(t *testing.T) {
	coordtest.KernelCounterInAStepIsRefused(t, stress.NewModel())
}

func TestTheModelNumbersStepsByTheCounter(t *testing.T) {
	coordtest.SessionStepCounterIsTheNewestOrdinal(t, stress.NewModel())
}
