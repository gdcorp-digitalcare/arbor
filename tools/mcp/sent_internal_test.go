package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// roundTripFunc is a transport that is a function.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A request written in full stays written for its call: a later request under the same call's context that is not written
// (a stream reconnect that fails to dial, a request a signer refuses) does not turn "sent" back into "not sent", which would
// run a shell command again. The first request here reports a write as net/http's transport does; the second fails before any.
func TestSentIsStickyForTheCallWhateverFollowsItsRequest(t *testing.T) {
	p := &probe{}
	ctx := context.WithValue(context.Background(), probeKey{}, p)
	n := 0
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n++
		if n == 1 {
			if tr := httptrace.ContextClientTrace(r.Context()); tr != nil && tr.WroteRequest != nil {
				tr.WroteRequest(httptrace.WroteRequestInfo{}) // fully written
			}
			return nil, errors.New("connection reset by peer") // and no answer came
		}
		if tr := httptrace.ContextClientTrace(r.Context()); tr != nil && tr.WroteRequest != nil {
			tr.WroteRequest(httptrace.WroteRequestInfo{Err: errors.New("write: broken pipe")}) // a later write that broke
		}
		return nil, errors.New("dial tcp: connection refused")
	})
	rt := remoteTransport{base: base, token: "t"}
	for i := 0; i < 2; i++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://host.invalid/mcp", nil)
		require.NoError(t, err)
		_, err = rt.RoundTrip(req)
		require.Error(t, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	assert.True(t, p.wrote, "the first request was written: what follows it does not undo that")
}
