package stress

import "testing"

// The held-call invariants catch a store that breaks them (HeldCallChecks),
// shown on the model, which is a store of the harness.
func TestHeldCallChecksOnTheModel(t *testing.T) {
	HeldCallChecks(t, "model", func(testing.TB) Harness { return Harness{Store: NewModel()} })
}
