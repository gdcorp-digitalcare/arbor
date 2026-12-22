package script

import (
	"context"
	"fmt"
	"sync"

	"github.com/grafana/sobek"

	"github.com/loaapp/arbor/domain"
)

// The bridge is how Go work becomes a JS promise: the work runs on its own
// goroutine under a ctx derived from the drive's, and its result is posted
// to the event loop, where the owner settles the promise inside the VM. The
// shape follows TLDR's internal/infra/runtime/sobek/bridge (bridge.Call and
// CancelRegistry), keyed on *sobek.Promise, whose identity is stable for the
// life of the VM.

// cancels maps each promise with a goroutine behind it to that goroutine's
// cancel, so a closing activation can end them all.
type cancels struct {
	mu sync.Mutex
	m  map[*sobek.Promise]context.CancelFunc
}

func newCancels() *cancels { return &cancels{m: map[*sobek.Promise]context.CancelFunc{}} }

func (c *cancels) add(p *sobek.Promise, cancel context.CancelFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[p] = cancel
}

func (c *cancels) remove(p *sobek.Promise) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, p)
}

// cancelAll cancels every goroutine still registered. Each observes its
// ctx, returns, and posts a rejection; whether anyone drains it is the
// caller's business.
func (c *cancels) cancelAll() {
	c.mu.Lock()
	fns := make([]context.CancelFunc, 0, len(c.m))
	for p, fn := range c.m {
		fns = append(fns, fn)
		delete(c.m, p)
	}
	c.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// bridge returns a promise that fn's result settles. fn runs on a new
// goroutine under a child of ctx (the drive's ctx: host operations run
// under the step, not the hook deadline); its value goes through
// vm.ToValue, its error becomes a GoError rejection, and a panic inside it
// is an error, not a crash. The settlement runs on the owner under the hook
// deadline like any VM entry.
func (a *activation) bridge(ctx context.Context, fn func(context.Context) (any, error)) *sobek.Promise {
	p, resolve, reject := a.vm.NewPromise()
	opCtx, cancel := context.WithCancel(ctx)
	a.cancels.add(p, cancel)
	done, gen := a.loop.beginGen()
	go func() {
		defer done()
		out, err := recovering(opCtx, fn)
		if cut(err) {
			// The turn is over (a cap's stop cut it after a commit): the
			// handler is ended where it awaits, with nothing to catch. The
			// drive ends with the error and the promise never settles.
			a.loop.postAt(gen, ctx, func() error {
				a.cancels.remove(p)
				cancel()
				return err
			})
			return
		}
		a.loop.postAt(gen, ctx, func() error {
			return a.enter(ctx, func() error {
				a.cancels.remove(p)
				cancel()
				if err != nil {
					return reject(ErrorValue(a.vm, err))
				}
				v, err := settleValue(a.vm, out)
				if err != nil {
					return reject(ErrorValue(a.vm, err))
				}
				return resolve(v)
			})
		})
	}()
	return p
}

// cut says a host operation failed because the turn can commit nothing
// more (conflict.turn_final: a cap's stop cut it, the watchdog ended it, or
// its final step is in). The handler is not told: nothing it could do
// would commit, so it ends where it is (docs/model.md §2.7).
func cut(err error) bool { return err != nil && domain.HasCode(err, domain.CodeTurnFinal) }

// recovering runs fn and turns a panic into its error.
func recovering(ctx context.Context, fn func(context.Context) (any, error)) (out any, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, fmt.Errorf("host operation panicked: %v", r)
		}
	}()
	return fn(ctx)
}

// callOnLoop runs f inside the VM on the owner's goroutine and returns what
// it produced, waiting for a promise to settle when f returns one. It is how
// goroutines that are not the owner (the loop runner calling a tool) reach
// the sandbox.
//
// A promise nothing settles holds the caller until ctx ends: once a host
// operation is in flight the loop cannot tell a pending promise that will
// settle from one that never will, so the caller's ctx is the bound.
func (a *activation) callOnLoop(ctx context.Context, f func() (sobek.Value, error)) (sobek.Value, error) {
	type outcome struct {
		v   sobek.Value
		err error
	}
	ch := make(chan outcome, 1)
	delivered := false // guarded by a.mu: every settle runs inside an entry or under it
	settle := func(v sobek.Value, err error) {
		if delivered {
			return
		}
		delivered = true
		ch <- outcome{v, err}
	}
	a.loop.postAt(0, ctx, func() error {
		err := a.enter(ctx, func() error {
			v, err := f()
			if err != nil {
				return err
			}
			p, ok := promiseOf(v)
			switch {
			case !ok:
				settle(v, nil)
			case p.State() == sobek.PromiseStateFulfilled:
				settle(p.Result(), nil)
			case p.State() == sobek.PromiseStateRejected:
				settle(nil, a.app.mapStack(rejection(p.Result())))
			default:
				return a.onSettle(p,
					func(val sobek.Value) { settle(val, nil) },
					func(reason sobek.Value) { settle(nil, a.app.mapStack(rejection(reason))) })
			}
			return nil
		})
		if err != nil {
			// f threw, or the entry hit the hook deadline: the caller's
			// failure, not the drive's.
			a.mu.Lock()
			settle(nil, err)
			a.mu.Unlock()
		}
		return nil
	})
	select {
	case o := <-ch:
		return o.v, o.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// onSettle attaches Go reactions to p. They run on the owner, inside
// whichever VM entry settles p, as the microtasks drain.
func (a *activation) onSettle(p *sobek.Promise, fulfilled func(sobek.Value), rejected func(sobek.Value)) error {
	obj := a.vm.ToValue(p).ToObject(a.vm)
	then, ok := sobek.AssertFunction(obj.Get("then"))
	if !ok {
		return fmt.Errorf("promise has no then()")
	}
	_, err := then(obj,
		a.vm.ToValue(func(c sobek.FunctionCall) sobek.Value { fulfilled(c.Argument(0)); return sobek.Undefined() }),
		a.vm.ToValue(func(c sobek.FunctionCall) sobek.Value { rejected(c.Argument(0)); return sobek.Undefined() }))
	return err
}

func promiseOf(v sobek.Value) (*sobek.Promise, bool) {
	if v == nil || sobek.IsUndefined(v) || sobek.IsNull(v) {
		return nil, false
	}
	p, ok := v.Export().(*sobek.Promise)
	return p, ok
}

// hostFn wraps a function handed to JS so a Go panic inside it (a bug, a
// nil map, an error someone panicked with) surfaces as an exception the
// bundle can catch, instead of unwinding the node. Thrown JS values and the
// VM's own uncatchable interrupts pass through untouched.
func hostFn(vm *sobek.Runtime, f func(sobek.FunctionCall) sobek.Value) func(sobek.FunctionCall) sobek.Value {
	return func(call sobek.FunctionCall) sobek.Value {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			switch x := r.(type) {
			case sobek.Value, *sobek.Exception, *sobek.InterruptedError, *sobek.StackOverflowError:
				panic(r)
			case error:
				panic(vm.NewGoError(fmt.Errorf("host function: %w", x)))
			default:
				panic(vm.NewGoError(fmt.Errorf("host function: %v", x)))
			}
		}()
		return f(call)
	}
}

// gatedCheckpoint is the runtime's Checkpoint as a host operation reaches it:
// under the drive's gate (read side), refused once the operation's ctx, which
// derives from the drive's, is done. callAsync closes the drive under the
// gate's write lock before it returns, which is before the runtime seals the
// step, which is before it opens the next, so an operation of one drive never
// commits into another's step, even when it begins its call late. The gate is
// held across the runtime call alone, never across a report or anything that
// waits on the event loop (the owner would wait on the gate: a deadlock).
// opCtx is the operation's, which the gate watches; ctx is the call's own.
// An operation that detaches its ctx (context.WithoutCancel) is not covered
// here; the runtime's seal holds it within a step.
func (a *activation) gatedCheckpoint(opCtx, ctx context.Context, checkpoint func(context.Context, domain.Step, ...domain.CheckpointOpts) error, in domain.Step, opts ...domain.CheckpointOpts) error {
	a.gate.RLock()
	defer a.gate.RUnlock()
	if opCtx.Err() != nil {
		return domain.Conflict(domain.CodeTurnFinal, "the drive this operation belongs to has ended; nothing more can be committed")
	}
	return checkpoint(ctx, in, opts...)
}

// gatedDrain is the runtime's Drain under the same gate: nil once the
// operation's drive is over.
func (a *activation) gatedDrain(ctx context.Context, drain func(context.Context) []domain.Message, dctx context.Context) []domain.Message {
	a.gate.RLock()
	defer a.gate.RUnlock()
	if ctx.Err() != nil {
		return nil
	}
	return drain(dctx)
}
