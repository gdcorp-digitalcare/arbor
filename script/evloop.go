package script

import (
	"context"
	"errors"
	"sync"
)

// eventLoop is the queue of callbacks that must run on the goroutine that
// owns a VM: the settlement of every promise a host operation handed out,
// and the JS calls other goroutines (the loop runner's tool calls) need made
// on their behalf. Host operations run on their own goroutines and post
// their results here; the owner drains the queue in callAsync.
//
// The shape follows TLDR's internal/infra/runtime/sobek/loop: an unbounded,
// mutex-protected queue, so posting never blocks and never drops, which is
// what lets every promise the VM handed out settle. One difference: the loop
// counts the operations in flight, so a drive ends on a condition instead of
// an idle timeout: the awaited promise settled and nothing in flight, or
// nothing in flight while the promise is still pending, which nothing can
// ever change (errStalled).
type eventLoop struct {
	mu       sync.Mutex
	q        []loopItem
	inflight int
	// gen is the drive the loop is in (startDrive); an operation belongs to
	// the generation it began in, and what it posts after a later drive began
	// is dropped (a leaked operation must not enter the next drive's VM).
	// Zero is no generation: begin and post without one belong to every drive.
	gen uint64
	// waited says this drive has waited for its operations once (cancelled):
	// a second call, from the caller's own defer, returns at once.
	waited bool
	wake   chan struct{} // capacity 1: a post or a finished operation signals it

	// guard bounds the wait for operations in flight once ctx has ended: it
	// derives the deadline (a context that outlives the cancel) the wait
	// ends at. Nil waits for nothing, which is for a loop whose operations
	// are known to finish (the unit tests').
	guard func(ctx context.Context) (context.Context, context.CancelFunc)
	// hung is told, with the count, that operations outlived their cancel
	// and the guard's deadline.
	hung func(ctx context.Context, inflight int)
}

// errStalled is the drive's verdict when the awaited promise is pending and
// no host operation is left to settle it. The message is part of the host
// protocol's observable behavior (protocol_test.go).
// loopItem is a queued callback with the generation and the context it
// belongs to: run skips one of an earlier drive, or whose context has ended.
type loopItem struct {
	fn  func() error
	gen uint64
	ctx context.Context // nil: none
}

var errStalled = errors.New("awaited a promise the host cannot settle (only host operations resolve across a hook)")

func newEventLoop() *eventLoop { return &eventLoop{wake: make(chan struct{}, 1)} }

// post enqueues fn for the owner. Safe from any goroutine; never blocks.
func (l *eventLoop) post(fn func() error) { l.postAt(0, nil, fn) }

// postAt enqueues fn as belonging to generation gen (0: any) and ctx (nil:
// none): run drops it, without an error, once a later drive has begun or ctx
// has ended.
func (l *eventLoop) postAt(gen uint64, ctx context.Context, fn func() error) {
	l.mu.Lock()
	l.q = append(l.q, loopItem{fn: fn, gen: gen, ctx: ctx})
	l.mu.Unlock()
	l.signal()
}

// startDrive begins a drive: operations of earlier drives that outlived theirs
// no longer count as in flight, and what they post is dropped. It returns the
// generation the drive's operations belong to.
func (l *eventLoop) startDrive() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.gen++
	l.q = nil
	l.inflight = 0
	l.waited = false
	return l.gen
}

// begin counts one host operation in flight until the returned func is
// called. Call begin before the operation's goroutine starts and the done
// func after its settlement is posted, so there is never a moment where the
// queue is empty, nothing is in flight, and a settlement is still to come.
func (l *eventLoop) begin() (done func()) {
	done, _ = l.beginGen()
	return done
}

// beginGen is begin, also returning the generation the operation belongs to,
// which its settlement is posted with (postAt). A done func of an earlier
// generation counts nothing.
func (l *eventLoop) beginGen() (done func(), gen uint64) {
	l.mu.Lock()
	l.inflight++
	gen = l.gen
	l.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			if l.gen == gen {
				l.inflight--
			}
			l.mu.Unlock()
			l.signal()
		})
	}, gen
}

func (l *eventLoop) signal() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// run drains callbacks on the calling goroutine, in post order, until
// settled() holds and nothing is in flight. It returns errStalled when the
// queue is empty, nothing is in flight, and settled() is still false; the
// first error a callback returns; or ctx.Err() once ctx has ended and every
// operation in flight has finished (each had the cancel through its own ctx).
// The loop never returns while one still runs, since it would go on to commit
// on the turn the caller is about to end; the guard bounds that wait, and
// the wait happens once per drive (cancelled), whoever asks first. Once
// ctx has ended no callback runs: the VM is not entered.
func (l *eventLoop) run(ctx context.Context, settled func() bool) error {
	for {
		l.mu.Lock()
		batch := l.q
		l.q = nil
		inflight := l.inflight
		gen := l.gen
		l.mu.Unlock()
		if len(batch) == 0 {
			if inflight == 0 {
				if settled() {
					return nil
				}
				return errStalled
			}
			select {
			case <-l.wake:
			case <-ctx.Done():
				return l.cancelled(ctx)
			}
			continue
		}
		for _, it := range batch {
			if ctx.Err() != nil {
				return l.cancelled(ctx)
			}
			if it.gen != 0 && it.gen != gen || it.ctx != nil && it.ctx.Err() != nil {
				continue // an operation that outlived its drive, or a caller that gave up
			}
			if err := it.fn(); err != nil {
				return err
			}
		}
		if ctx.Err() != nil {
			return l.cancelled(ctx)
		}
	}
}

// cancelled is the end of a drive whose ctx ended: it drops what is queued
// (the VM must not be entered) and waits until no operation is in flight, or
// the guard's deadline, then returns ctx.Err(). A drive waits once: run does on
// its ctx ending, and the caller's own defer asks again on every way out, which
// finds the wait done (no second guard deadline, no second warning).
func (l *eventLoop) cancelled(ctx context.Context) error {
	err := ctx.Err()
	l.mu.Lock()
	again := l.waited
	l.waited = true
	l.mu.Unlock()
	if l.guard == nil || again {
		l.mu.Lock()
		l.q = nil
		l.mu.Unlock()
		return err
	}
	wait, stop := l.guard(context.WithoutCancel(ctx))
	defer stop()
	for {
		l.mu.Lock()
		l.q = nil
		inflight := l.inflight
		l.mu.Unlock()
		if inflight == 0 {
			return err
		}
		select {
		case <-l.wake:
		case <-wait.Done():
			if l.hung != nil {
				l.hung(ctx, inflight)
			}
			return err
		}
	}
}
