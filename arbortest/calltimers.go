package arbortest

import (
	"sync/atomic"
	"time"

	"github.com/loaapp/arbor/runtime"
)

// countedTimers are the node's RuntimeTimers as the model call's watch and
// the gateway arm them (arbor.WithCallTimers), counting each arm: a call's
// heartbeat re-arms right after it stamps the turn's activity
// (loop/callwatch.go), so a test that moves the clock past a beat can wait
// for that stamp before moving it again (Node.CallTimerArms).
type countedTimers struct {
	inner *runtime.FakeTimers
	arms  atomic.Int64
}

func (c *countedTimers) After(d time.Duration) <-chan time.Time {
	ch := c.inner.After(d)
	c.arms.Add(1)
	return ch
}

// CallTimerArms is how many timers the model calls' watches and the gateway
// have armed on RuntimeTimers so far, under WithFakeRuntimeTimers (0
// without).
func (n *Node) CallTimerArms() int64 {
	if n.callTimers == nil {
		return 0
	}
	return n.callTimers.arms.Load()
}
