package runtime

import "testing"

// Stopped is closed once Run has returned, so a supervisor can wait on the
// node itself rather than on a value someone else may already have taken.
func TestStoppedClosesOnceRunReturns(t *testing.T) {
	h := newHarness(t, nil)
	select {
	case <-h.node.Stopped():
		t.Fatal("stopped before Run")
	default:
	}
	h.start()
	select {
	case <-h.node.Stopped():
		t.Fatal("stopped while running")
	default:
	}
	h.stop()
	recv(t, h.node.Stopped(), "node stopped")
}
