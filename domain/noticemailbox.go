package domain

import (
	"context"
	"sync"
)

// noticeConduit is the buffer of the channel a mailbox hands notices over: a
// conduit for speed (a notice raised with room in it reaches the watcher at
// once, in the call that raised it), not a bound. What does not fit waits in
// the mailbox's set, which has none.
const noticeConduit = 256

// A NoticeMailbox is the set of work notices a watch has not yet handed to
// its watcher (K-57). A store's watch used to give the watcher a channel of
// 256 and drop a notice that found it full, which cost an idle actor's
// message the rest of its idle hold; the mailbox never drops and is never
// full.
//
// Put never blocks and never drops. A notice for an actor and node hint that
// already has one WAITING (put, not yet handed over) is merged into it and
// counted (WorkNotice.Merged on the one that is handed over, Counts().Merged
// here), so what waits is bounded by the distinct (actor, hint) pairs raised,
// never by a constant. A notice put after another for its key was handed
// over is a new one: the watcher may already have read the inbox, and what
// came after must arrive. Arrival order is kept for what is handed over.
//
// Counts: Put = Handed + Merged + Waiting at every instant.
//
// A mailbox holds no clock, no package variable and nothing that outlives
// its watch. It has one goroutine, the pump (Pump), because the watch's
// channel is a channel and a receive from it cannot make room by itself: the
// pump is the watch's, started by the store's WatchWork, and ends with the
// watch's context, with Close, or at the store's close.
type NoticeMailbox struct {
	mu       sync.Mutex
	out      chan WorkNotice
	queue    []*WorkNotice             // waiting, in arrival order
	waiting  map[noticeKey]*WorkNotice // the same, by key
	inflight bool                      // the pump holds a notice it is handing over
	closed   bool
	outShut  bool
	sig      chan struct{} // capacity 1: the queue went from empty
	done     chan struct{} // closed with the mailbox
	ended    chan struct{} // closed when Pump has returned
	counts   NoticeCounts
}

type noticeKey struct{ agent, hint string }

// NoticeCounts is what a mailbox was given and what became of it.
type NoticeCounts struct {
	Put     int64 // notices put while the mailbox was open
	Merged  int64 // put into a notice already waiting for the same actor and hint
	Handed  int64 // taken out of the set to be handed over (to the channel)
	Waiting int64 // in the set now
}

// NewNoticeMailbox returns an open mailbox. Its pump (Pump) is the caller's
// to start.
func NewNoticeMailbox() *NoticeMailbox {
	return &NoticeMailbox{
		out:     make(chan WorkNotice, noticeConduit),
		waiting: map[noticeKey]*WorkNotice{},
		sig:     make(chan struct{}, 1),
		done:    make(chan struct{}),
		ended:   make(chan struct{}),
	}
}

// Chan is the channel the notices are handed over on, in arrival order. It is
// closed when the mailbox ends (the pump's context, Close): what it held at
// that moment is still read first.
func (m *NoticeMailbox) Chan() <-chan WorkNotice { return m.out }

// Done is closed when Pump has returned and the channel is closed: the
// watch's goroutine is gone. A test waits on it.
func (m *NoticeMailbox) Done() <-chan struct{} { return m.ended }

// Put adds a notice. It never blocks and never drops; after the mailbox
// ended it does nothing and counts nothing.
func (m *NoticeMailbox) Put(n WorkNotice) {
	n.Merged = 0
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.counts.Put++
	if len(m.queue) == 0 && !m.inflight {
		select {
		case m.out <- n:
			m.counts.Handed++
			return
		default:
		}
	}
	k := noticeKey{n.AgentID, n.NodeHint}
	if w, ok := m.waiting[k]; ok {
		w.Merged++
		m.counts.Merged++
		return
	}
	w := &n
	m.queue = append(m.queue, w)
	m.waiting[k] = w
	select {
	case m.sig <- struct{}{}:
	default:
	}
}

// Counts is what the mailbox has been given and done, read at one instant.
func (m *NoticeMailbox) Counts() NoticeCounts {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.counts
	c.Waiting = int64(len(m.queue))
	return c
}

// Close ends the mailbox: notices put after it are ignored, the notices still
// waiting are abandoned (their loss is a lost watch's, which the node makes
// good), and the channel closes once what it already holds is read. The pump
// returns. Safe to call again and from any goroutine, with or without the
// store's own lock held: it waits for nothing.
func (m *NoticeMailbox) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeLocked()
}

func (m *NoticeMailbox) closeLocked() {
	if !m.closed {
		m.closed = true
		close(m.done)
	}
	if !m.inflight && !m.outShut {
		m.outShut = true
		close(m.out)
	}
}

// Pump moves the waiting notices to the channel, in order, as the watcher
// reads. It blocks until ctx is done or the mailbox is closed, then ends the
// mailbox and returns; the store starts it in the goroutine of the watch
// (go func() { mb.Pump(ctx); ... }()), and it is the only one.
func (m *NoticeMailbox) Pump(ctx context.Context) {
	defer func() {
		m.mu.Lock()
		m.inflight = false
		m.closeLocked()
		m.mu.Unlock()
		close(m.ended)
	}()
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return
		}
		var n WorkNotice
		have := len(m.queue) > 0
		if have {
			w := m.queue[0]
			m.queue[0] = nil
			m.queue = m.queue[1:]
			if len(m.queue) == 0 {
				m.queue = nil
			}
			delete(m.waiting, noticeKey{w.AgentID, w.NodeHint})
			m.counts.Handed++
			m.inflight = true
			n = *w
		}
		m.mu.Unlock()
		if !have {
			select {
			case <-m.sig:
			case <-ctx.Done():
				return
			case <-m.done:
				return
			}
			continue
		}
		select {
		case m.out <- n:
			m.mu.Lock()
			m.inflight = false
			m.mu.Unlock()
		case <-ctx.Done():
			return
		case <-m.done:
			return
		}
	}
}
