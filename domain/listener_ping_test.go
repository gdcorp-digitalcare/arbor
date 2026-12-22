package domain_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// manual is a ListenerPing whose tick and deadline the test sends.
func manual() (domain.ListenerPing, chan time.Time, chan time.Time) {
	tick, within := make(chan time.Time), make(chan time.Time)
	return domain.ListenerPing{
		Tick:   func() (<-chan time.Time, func()) { return tick, func() {} },
		Within: func() (<-chan time.Time, func()) { return within, func() {} },
	}, tick, within
}

// A tick ends the wait, pings, and the loop waits again: payloads before
// and after are delivered, and nothing is ended by the ping that succeeds.
func TestListenerPingKeepsAHealthyConnection(t *testing.T) {
	p, tick, _ := manual()
	payloads := make(chan string)
	pings := make(chan struct{}, 8)
	got := make(chan string, 8)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		defer close(done)
		p.Listen(ctx, func(c context.Context) (string, bool, error) {
			select {
			case v := <-payloads:
				return v, true, nil
			case <-c.Done():
				return "", false, c.Err()
			}
		}, func(context.Context) error { pings <- struct{}{}; return nil }, func(s string) { got <- s })
	}()
	payloads <- "a"
	tick <- time.Time{}
	<-pings
	payloads <- "b"
	tick <- time.Time{}
	<-pings
	assert.Equal(t, []string{"a", "b"}, []string{<-got, <-got})
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the loop did not end with its context")
	}
}

// A ping that fails, or one still unanswered when its deadline passes,
// ends the loop under a live context.
func TestListenerPingEndsOnAFailedOrLatePing(t *testing.T) {
	for name, late := range map[string]bool{"failed": false, "late": true} {
		t.Run(name, func(t *testing.T) {
			p, tick, within := manual()
			done := make(chan struct{})
			sent := make(chan struct{})
			go func() {
				defer close(done)
				p.Listen(context.Background(), func(c context.Context) (string, bool, error) {
					<-c.Done()
					return "", false, c.Err()
				}, func(c context.Context) error {
					close(sent)
					if !late {
						return errors.New("broken pipe")
					}
					<-c.Done() // unanswered until the deadline
					return c.Err()
				}, func(string) {})
			}()
			tick <- time.Time{}
			<-sent
			if late {
				within <- time.Time{}
			}
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				require.FailNow(t, "the loop did not end")
			}
		})
	}
}

// A wait that fails of itself (the connection lost) ends the loop.
func TestListenerPingEndsWhenTheWaitFails(t *testing.T) {
	p, _, _ := manual()
	p.Listen(context.Background(), func(context.Context) (string, bool, error) {
		return "", false, errors.New("closed")
	}, func(context.Context) error { return nil }, func(string) {})
}
