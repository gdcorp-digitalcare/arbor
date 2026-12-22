//go:build integration

package usecase_test

import (
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
)

// The tail's heal orderings on Redis (miniredis through the integration
// harness, its clock bridged to the rig's so a stream's expiry is the
// server's own): a trim is XADD's exact MAXLEN, an expiry PEXPIRE's, a
// lost stream a deleted key. The same orderings as on the memory store.
func TestTailHealOrderings_Redis(t *testing.T) {
	runStreamOrderings(t, func(t *testing.T) (domain.EphemeralStore, *memory.Clock) {
		eph, _ := integtest.NewEphemeralStore(t, healT0)
		return eph, memory.NewClock(healT0)
	})
}
