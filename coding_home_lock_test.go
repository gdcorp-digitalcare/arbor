package arbor_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/store/memory"

	"github.com/loaapp/arbor/tooltest"
)

// A node owns its coding home: a second node on the same coding home is
// refused at its start (App.Run) with conflict.coding_home naming the home,
// even on a database of its own; once the first has stopped, a node starts
// on it.
func TestANodeIsRefusedACodingHomeAnotherHolds(t *testing.T) {
	tooltest.Path(t, tooltest.Git)
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	node := func(id string) *arbor.App {
		cfg := arbor.Config{Ephemeral: "memory", DataDir: t.TempDir(), CodingHome: home, Listen: "127.0.0.1:0", Auth: "jwt", Secret: "s", NodeID: id, Behavior: "echo"}
		a, err := arbor.New(context.Background(), cfg, arbor.WithStores(memory.NewCoordinationStore(), memory.NewEphemeralStore(), memory.NewArtifactStore(), nil))
		require.NoError(t, err)
		require.NotNil(t, a.Coding)
		return a
	}
	run := func(a *arbor.App) (stop func() error) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- a.Run(ctx) }()
		select {
		case <-a.Node.Ready():
		case err := <-done:
			cancel()
			t.Fatalf("the node did not start: %v", err)
		case <-time.After(20 * time.Second):
			t.Fatal("the node did not start")
		}
		return func() error {
			cancel()
			select {
			case err := <-done:
				return err
			case <-time.After(20 * time.Second):
				t.Fatal("Run did not return after the cancel")
				return nil
			}
		}
	}

	stop := run(node("first"))
	second := node("second")
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	done2 := make(chan error, 1)
	go func() { done2 <- second.Run(ctx2) }()
	select {
	case err = <-done2:
	case <-second.Node.Ready():
		cancel2()
		<-done2
		t.Fatal("the second node started on a coding home the first holds")
	case <-time.After(20 * time.Second):
		t.Fatal("the second node's Run neither started nor returned")
	}
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, codingmod.CodeHomeHeld), "%v", err)
	assert.Contains(t, domain.As(err).Reason, home)
	require.NoError(t, stop())

	require.NoError(t, run(node("third"))(), "the first stopped: its coding home is free")
}
