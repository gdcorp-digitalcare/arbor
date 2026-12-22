package runtime

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/loaapp/arbor/domain"
)

// watchBackoffCap is the longest wait between two attempts to reopen a lost
// watch (or the poll interval, if that is longer).
const watchBackoffCap = 30 * time.Second

// Watch names, as the node events and log lines give them.
const (
	watchWork  = "work"
	watchEvict = "evict"
)

// watch is one of the node's watches on the store (WatchWork, WatchEvict),
// opened by Run. Its channel closing while the node's context is live means
// its listener was lost (on Postgres, the LISTEN connection dropped): the
// node opens it again on its timers, the first attempt one poll interval
// after the loss, each refused attempt doubling the wait up to
// watchBackoffCap. A closed channel with the context done is the ordinary
// end. Owned by one goroutine (dispatch, leases); never shared.
type watch[T any] struct {
	loop     string // the timer loop that owns it (loopDispatch, loopLeases): its reopen timers are that loop's
	name     string
	open     func(context.Context) (<-chan T, error)
	ch       <-chan T         // nil while lost
	retry    <-chan time.Time // the next attempt, armed while lost
	backoff  time.Duration
	attempts int
	since    time.Time // when it was lost
}

func newWatch[T any](loop, name string, open func(context.Context) (<-chan T, error), ch <-chan T) *watch[T] {
	return &watch[T]{loop: loop, name: name, open: open, ch: ch}
}

// down says the watch is lost and not yet back.
func (w *watch[T]) down() bool { return w.ch == nil }

// lost records the watch's end under a live node and arms the first reopen.
func (w *watch[T]) lost(ctx context.Context, n *Node) {
	w.ch = nil
	w.attempts = 0
	w.since = n.d.Clock.Now()
	w.backoff = n.cfg.PollInterval
	w.retry = n.loopTimer(w.loop, w.backoff)
	n.d.Logger.WarnContext(ctx, "store watch lost; notices are not heard until it is reopened",
		slog.String(domain.NodeFieldWatch, w.name), slog.Duration("retry_in", w.backoff))
	n.emit(domain.NodeEventWatchLost, map[string]string{domain.NodeFieldWatch: w.name})
	n.watchHook(w.name, "lost")
}

// reopen makes one attempt; true when the watch is open again. A refused
// attempt arms the next one, the wait doubled up to the cap.
func (w *watch[T]) reopen(ctx context.Context, n *Node) bool {
	w.retry = nil
	w.attempts++
	ch, err := w.open(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return false // shutting down: Run's ordinary end
		}
		w.backoff = min(2*w.backoff, max(watchBackoffCap, n.cfg.PollInterval))
		w.retry = n.loopTimer(w.loop, w.backoff)
		n.d.Logger.WarnContext(ctx, "store watch reopen failed; retrying",
			slog.String(domain.NodeFieldWatch, w.name), slog.Int(domain.NodeFieldAttempts, w.attempts),
			slog.Duration("retry_in", w.backoff), slog.Any("error", err))
		n.watchHook(w.name, "retry")
		return false
	}
	w.ch = ch
	n.d.Logger.InfoContext(ctx, "store watch restored",
		slog.String(domain.NodeFieldWatch, w.name), slog.Int(domain.NodeFieldAttempts, w.attempts),
		slog.Duration("down_for", n.d.Clock.Now().Sub(w.since)))
	n.emit(domain.NodeEventWatchRestored, map[string]string{
		domain.NodeFieldWatch: w.name, domain.NodeFieldAttempts: strconv.Itoa(w.attempts),
	})
	return true
}

func (n *Node) watchHook(name, state string) {
	if n.hooks.watch != nil {
		n.hooks.watch(name, state)
	}
}
