package script

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The loop ends on a condition, never on an idle timeout: the awaited
// promise settled and nothing in flight; or nothing in flight and the promise
// still pending, which nothing can ever change.

func TestEventLoopRunsCallbacksInPostOrder(t *testing.T) {
	l := newEventLoop()
	var got []int
	for i := 0; i < 10; i++ {
		i := i
		l.post(func() error { got = append(got, i); return nil })
	}
	require.NoError(t, l.run(context.Background(), func() bool { return true }))
	assert.Equal(t, []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}, got)
}

func TestEventLoopRunsCallbacksPostedByCallbacks(t *testing.T) {
	l := newEventLoop()
	var nested bool
	l.post(func() error {
		l.post(func() error { nested = true; return nil })
		return nil
	})
	require.NoError(t, l.run(context.Background(), func() bool { return true }))
	assert.True(t, nested, "a callback posted by a callback runs in the same drive")
}

func TestEventLoopReportsAStallWhenNothingCanSettleThePromise(t *testing.T) {
	l := newEventLoop()
	err := l.run(context.Background(), func() bool { return false })
	assert.ErrorIs(t, err, errStalled)
}

func TestEventLoopWaitsForOperationsInFlightEvenAfterSettlement(t *testing.T) {
	l := newEventLoop()
	done := l.begin()
	var ran bool
	go func() {
		l.post(func() error { ran = true; return nil })
		done()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, l.run(ctx, func() bool { return true }))
	assert.True(t, ran, "an operation nobody awaited still delivers before the drive ends")
}

func TestEventLoopStopsWhenTheContextEnds(t *testing.T) {
	l := newEventLoop()
	done := l.begin() // an operation that never finishes
	defer done()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := l.run(ctx, func() bool { return false })
	assert.ErrorIs(t, err, context.Canceled, "with no guard it does not wait")
}

// guarded gives l a guard whose deadline the test ends by hand, and tells
// entered when the loop starts waiting under it.
func guarded(l *eventLoop) (entered <-chan struct{}, expire func()) {
	in := make(chan struct{})
	gctx, gcancel := context.WithCancel(context.Background())
	l.guard = func(ctx context.Context) (context.Context, context.CancelFunc) {
		close(in)
		return gctx, func() {}
	}
	return in, gcancel
}

func TestEventLoopWaitsForOperationsInFlightWhenTheContextEnds(t *testing.T) {
	l := newEventLoop()
	entered, _ := guarded(l)
	done := l.begin()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- l.run(ctx, func() bool { return false }) }()
	cancel()
	select {
	case <-entered:
	case err := <-result:
		t.Fatalf("the loop returned %v with an operation still in flight", err)
	}
	done() // the operation finishes
	assert.ErrorIs(t, <-result, context.Canceled)
}

func TestEventLoopDropsWhatIsQueuedAfterTheCancel(t *testing.T) {
	l := newEventLoop()
	entered, _ := guarded(l)
	done := l.begin()
	ctx, cancel := context.WithCancel(context.Background())
	var ran bool
	result := make(chan error, 1)
	go func() { result <- l.run(ctx, func() bool { return false }) }()
	cancel()
	<-entered
	// The operation's settlement lands after the cancel, then it finishes.
	l.post(func() error { ran = true; return nil })
	done()
	assert.ErrorIs(t, <-result, context.Canceled)
	assert.False(t, ran, "the VM is not entered once the context has ended")
}

func TestEventLoopDoesNotRunACallbackQueuedBeforeACancelThatPrecedesIt(t *testing.T) {
	l := newEventLoop()
	ctx, cancel := context.WithCancel(context.Background())
	var second bool
	l.post(func() error { cancel(); return nil })
	l.post(func() error { second = true; return nil })
	assert.ErrorIs(t, l.run(ctx, func() bool { return true }), context.Canceled)
	assert.False(t, second)
}

func TestEventLoopGivesUpOnAnOperationThatOutlivesItsCancel(t *testing.T) {
	l := newEventLoop()
	_, expire := guarded(l)
	var hungWith int
	l.hung = func(_ context.Context, n int) { hungWith = n }
	done := l.begin() // ignores its cancel
	defer done()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	expire() // the guard's deadline has passed
	assert.ErrorIs(t, l.run(ctx, func() bool { return false }), context.Canceled)
	assert.Equal(t, 1, hungWith)
}

func TestEventLoopStopsOnTheFirstCallbackError(t *testing.T) {
	l := newEventLoop()
	boom := errors.New("boom")
	var second bool
	l.post(func() error { return boom })
	l.post(func() error { second = true; return nil })
	err := l.run(context.Background(), func() bool { return true })
	assert.ErrorIs(t, err, boom)
	assert.False(t, second, "the drive is over once a callback fails")
}

func TestEventLoopPostNeverBlocks(t *testing.T) {
	l := newEventLoop()
	release := make(chan struct{})
	started := make(chan struct{})
	l.post(func() error { close(started); <-release; return nil })
	finished := make(chan error, 1)
	go func() { finished <- l.run(context.Background(), func() bool { return true }) }()
	<-started
	posted := make(chan struct{})
	go func() { l.post(func() error { return nil }); close(posted) }()
	select {
	case <-posted:
	case <-time.After(10 * time.Second):
		t.Fatal("post blocked while a callback was running")
	}
	close(release)
	require.NoError(t, <-finished)
}

func TestEventLoopDoneIsIdempotent(t *testing.T) {
	l := newEventLoop()
	done := l.begin()
	done()
	done()
	require.NoError(t, l.run(context.Background(), func() bool { return true }), "the in-flight count never goes negative")
}

// An operation that outlived its drive (the guard's deadline passed) posts its
// settlement while the next drive runs: the next drive never enters the VM for
// it, and finishes with its own.
func TestEventLoopDropsTheSettlementOfAnOperationThatOutlivedItsDrive(t *testing.T) {
	l := newEventLoop()
	gctx, expire := context.WithCancel(context.Background())
	expire() // the guard's deadline has passed at once
	l.guard = func(context.Context) (context.Context, context.CancelFunc) { return gctx, func() {} }
	l.hung = func(context.Context, int) {}

	l.startDrive()
	ctx1, cancel1 := context.WithCancel(context.Background())
	leakedDone, leakedGen := l.beginGen() // ignores its cancel
	cancel1()
	assert.ErrorIs(t, l.run(ctx1, func() bool { return false }), context.Canceled)

	l.startDrive()
	ctx2 := context.Background()
	done, gen := l.beginGen()
	var stale, own bool
	// the leaked operation settles during the second drive, ahead of its own
	l.postAt(leakedGen, ctx1, func() error { stale = true; return errors.New("entered the VM on a dead ctx") })
	leakedDone()
	l.postAt(gen, ctx2, func() error { own = true; return nil })
	done()
	require.NoError(t, l.run(ctx2, func() bool { return own }))
	assert.False(t, stale, "what an earlier drive's operation posts is dropped")
	assert.True(t, own)
}

// A leaked operation that never finishes is not waited for by the next drive.
func TestEventLoopDoesNotCountAnOperationOfAnEarlierDrive(t *testing.T) {
	l := newEventLoop()
	l.startDrive()
	_, _ = l.beginGen() // never finishes
	l.startDrive()
	require.NoError(t, l.run(context.Background(), func() bool { return true }))
}

// A callback whose caller gave up (its ctx ended) is skipped, not run.
func TestEventLoopSkipsACallbackWhoseContextEnded(t *testing.T) {
	l := newEventLoop()
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	var ran bool
	l.postAt(0, gone, func() error { ran = true; return nil })
	require.NoError(t, l.run(context.Background(), func() bool { return true }))
	assert.False(t, ran)
}

// The wait for the operations in flight is once per drive: run's on the ctx
// ending and the caller's own on its way out are one, with one warning.
func TestEventLoopWaitsAndWarnsOncePerDrive(t *testing.T) {
	l := newEventLoop()
	gctx, expire := context.WithCancel(context.Background())
	expire()
	var guards, hung int
	l.guard = func(context.Context) (context.Context, context.CancelFunc) { guards++; return gctx, func() {} }
	l.hung = func(context.Context, int) { hung++ }
	l.startDrive()
	done := l.begin() // never finishes
	defer done()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, l.run(ctx, func() bool { return false }), context.Canceled)
	assert.ErrorIs(t, l.cancelled(ctx), context.Canceled, "the caller's own exit")
	assert.Equal(t, 1, guards)
	assert.Equal(t, 1, hung)
}

// The gate: a call into the runtime is refused once the operation's ctx is
// done, and the drive's close (the write lock) waits for one in progress, so
// none is half in when the next step begins.
func TestTheGateRefusesAnOperationWhoseDriveEndedAndHoldsTheCloseForOneInProgress(t *testing.T) {
	a := &activation{}
	ctx, cancel := context.WithCancel(context.Background())
	var checkpoints int
	cp := func(context.Context, domain.Step, ...domain.CheckpointOpts) error { checkpoints++; return nil }
	require.NoError(t, a.gatedCheckpoint(ctx, ctx, cp, domain.Step{}))

	inside, release := make(chan struct{}), make(chan struct{})
	slow := func(context.Context, domain.Step, ...domain.CheckpointOpts) error {
		close(inside)
		<-release
		return nil
	}
	res := make(chan error, 1)
	go func() { res <- a.gatedCheckpoint(ctx, ctx, slow, domain.Step{}) }()
	<-inside
	// the operation holds the gate's read side: the drive's close (the write
	// lock) cannot be taken while it is inside the runtime
	require.False(t, a.gate.TryLock(), "the drive closed while an operation was inside the runtime")
	close(release)
	require.NoError(t, <-res)
	require.True(t, a.gate.TryLock(), "the close is taken once the operation is out")
	cancel()
	a.gate.Unlock()
	err := a.gatedCheckpoint(ctx, ctx, cp, domain.Step{})
	assert.True(t, domain.HasCode(err, domain.CodeTurnFinal))
	assert.Equal(t, 1, checkpoints)
	var drains int
	assert.Empty(t, a.gatedDrain(ctx, func(context.Context) []domain.Message { drains++; return []domain.Message{{}} }, context.Background()))
	assert.Zero(t, drains)
}
