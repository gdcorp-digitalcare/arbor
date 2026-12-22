package domain

import (
	"context"
	"sync/atomic"
	"time"
)

// ListenerPing is how a store's listener (a LISTEN connection a watch holds)
// notices a connection that went half-open: the peer gone with no FIN or
// RST (a NAT drop, a failover, a pulled cable). Such a connection answers
// nothing and fails nothing until the kernel's keepalive gives up, minutes
// later, and the watch is deaf meanwhile with nobody told. Once per tick the
// listener's own loop pings its own connection under a deadline; a ping that
// fails or is late ends the watch exactly as a lost connection does (its
// channel closes while the caller's context is live), and the node reopens
// it. Both triggers are handed in, so a test drives them with no sleep.
//
// The zero value is TimerPing(DefaultListenerPingEvery, DefaultListenerPingWithin).
type ListenerPing struct {
	// Tick starts one watch's ticks: a channel that receives once per ping
	// interval, and the call that stops it (called when the watch ends).
	Tick func() (<-chan time.Time, func())
	// Within starts one ping's deadline: a channel that receives when the
	// ping is late, and the call that stops it.
	Within func() (<-chan time.Time, func())
}

// The defaults: a tick once a node's default poll interval (1 s), so a
// watch is deaf for at most about their sum (6 s) where a kernel's
// keepalive would take minutes, at one empty round trip per watch a second.
const (
	DefaultListenerPingEvery  = time.Second
	DefaultListenerPingWithin = 5 * time.Second
)

// TimerPing is the ListenerPing on real timers: a tick every `every`, a ping
// late after `within`.
func TimerPing(every, within time.Duration) ListenerPing {
	return ListenerPing{
		Tick: func() (<-chan time.Time, func()) {
			t := time.NewTicker(every)
			return t.C, t.Stop
		},
		Within: func() (<-chan time.Time, func()) {
			t := time.NewTimer(within)
			return t.C, func() { t.Stop() }
		},
	}
}

// OrDefault is p, with a trigger left nil made the default one.
func (p ListenerPing) OrDefault() ListenerPing {
	d := TimerPing(DefaultListenerPingEvery, DefaultListenerPingWithin)
	if p.Tick == nil {
		p.Tick = d.Tick
	}
	if p.Within == nil {
		p.Within = d.Within
	}
	return p
}

// Listen is a listener's loop: wait is one wait for the next payload on the
// connection (it reports a payload, whether there was one, and an error: the
// connection's, or the context's end), ping one round trip on the same
// connection, deliver what arrived. It returns when ctx is done, wait fails
// of itself, or a ping fails or is late; the caller closes the connection.
// A wait ended by a tick is not a failure: the connection is pinged and the
// wait goes on, a payload that arrived at the tick still delivered.
func (p ListenerPing) Listen(ctx context.Context, wait func(context.Context) (string, bool, error), ping func(context.Context) error, deliver func(string)) {
	p = p.OrDefault()
	tick, stopTick := p.Tick()
	defer stopTick()
	for {
		var ticked atomic.Bool
		wctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			select {
			case <-tick:
				ticked.Store(true)
				cancel()
			case <-wctx.Done():
			}
		}()
		payload, got, err := wait(wctx)
		cancel()
		<-done
		if got {
			deliver(payload)
		}
		if ctx.Err() != nil {
			return
		}
		if !ticked.Load() {
			if err != nil {
				return // the connection is lost
			}
			continue
		}
		if !p.pingOnce(ctx, ping) {
			return
		}
	}
}

// pingOnce is one ping under its deadline; false when it failed or was late.
func (p ListenerPing) pingOnce(ctx context.Context, ping func(context.Context) error) bool {
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	late, stop := p.Within()
	defer stop()
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	go func() {
		defer close(done)
		select {
		case <-late:
			cancel()
		case <-pctx.Done():
		}
	}()
	return ping(pctx) == nil
}
