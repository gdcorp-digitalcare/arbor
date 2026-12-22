package arbor_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
)

// cancelOnWrite cancels the run when start-up prints the setup line and
// holds the print until the node has seen the cancel and stopped: the
// interleaving where the node is gone before Run starts waiting for it.
type cancelOnWrite struct {
	cancel  context.CancelFunc
	stopped func() <-chan struct{}
}

func (w cancelOnWrite) Write(p []byte) (int, error) {
	w.cancel()
	<-w.stopped()
	return len(p), nil
}

// A cancel that lands while Run is still starting up (here: while it prints
// the bootstrap invite) must still end in Run returning: the node stopping
// first is not a reason to wait for it forever.
func TestRunReturnsWhenCancelledDuringStartUp(t *testing.T) {
	for i := 0; i < 5; i++ { // the old wait lost this race half the time
		cfg := arbor.Config{Store: "sqlite", Ephemeral: "memory", DataDir: t.TempDir(), Listen: "127.0.0.1:0", Auth: "users,local,jwt",
			Secret: "s", NodeID: "n", Behavior: "echo"}
		ctx, cancel := context.WithCancel(context.Background())
		var a *arbor.App
		cfg.SetupOut = cancelOnWrite{cancel: cancel, stopped: func() <-chan struct{} { return a.Node.Stopped() }}
		a = arbortest.BootApp(t, cfg)
		require.True(t, a.Users, "the setup line is printed")
		done := make(chan error, 1)
		go func() { done <- a.Run(ctx) }()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(20 * time.Second):
			t.Fatalf("run %d: Run did not return after the cancel", i)
		}
		cancel()
	}
}
