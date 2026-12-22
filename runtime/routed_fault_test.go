package runtime

import (
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/routed"
)

// The fault tests on a routed store (docs/2026-11-07-design-placement.md §4): the
// node's store is store/routed over the harness's memory store (the
// default handle, where the harness writes its sessions) and a second,
// empty one, so every per-handle loop runs over two handles and every
// call that names an agent finds its handle by asking.

// stores are the two placings a fault test runs on.
var stores = []string{"one handle", "routed"}

// routedCoord puts the router between the node and the harness's store.
func routedCoord(d *Deps) {
	d.Coord = routed.New(d.Coord.(domain.CoordinationStore), map[string]domain.CoordinationStore{"elsewhere": memory.NewCoordinationStore()})
}

// newHarnessOn is newHarness on the placing named.
func newHarnessOn(t *testing.T, placing string, mod func(*Config)) *harness {
	t.Helper()
	if placing != "routed" {
		return newHarness(t, mod)
	}
	return newHarnessDeps(t, mod, routedCoord)
}

// newFaultHarnessOn is newFaultHarness on the placing named: the fault
// store in front of the router.
func newFaultHarnessOn(t *testing.T, placing string, mod func(*Config)) (*harness, *faultStore) {
	t.Helper()
	if placing != "routed" {
		return newFaultHarness(t, mod)
	}
	var fs *faultStore
	h := newHarnessDeps(t, mod, func(d *Deps) {
		routedCoord(d)
		fs = &faultStore{Store: d.Coord, armed: map[string][]faultMode{}, failed: make(chan failedCall, 64), renewals: make(chan error, 64)}
		d.Coord = fs
	})
	return h, fs
}
