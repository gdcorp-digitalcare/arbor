package uplinktest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/uplink"
)

// answer is what a caller got: the status, the headers and the whole body,
// or the error that ended it (err set with the status of a response whose
// body failed).
type answer struct {
	status int
	header http.Header
	body   []byte
	err    error
}

// req is a request at the app's host: path as the caller sends it (its
// percent-encoding kept), the body (nil none).
func (c *Case) req(method, path string, body io.Reader) *http.Request {
	c.t.Helper()
	return c.reqAt(c.scheme+"://"+c.host, method, path, body)
}

func (c *Case) reqAt(base, method, path string, body io.Reader) *http.Request {
	c.t.Helper()
	r, err := http.NewRequestWithContext(c.ctx, method, base+path, body)
	require.NoError(c.t, err, "the suite's own request %s %s", method, path)
	return r
}

// do sends r and reads its answer whole.
func (c *Case) do(r *http.Request) answer {
	resp, err := c.client.Do(r)
	if err != nil {
		return answer{err: err}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return answer{status: resp.StatusCode, header: resp.Header, body: b, err: err}
}

// async sends r in its own goroutine; its answer arrives on the channel.
func (c *Case) async(r *http.Request) <-chan answer {
	out := make(chan answer, 1)
	go func() { out <- c.do(r) }()
	return out
}

// started is a response whose body the check reads itself, or the error.
type started struct {
	resp *http.Response
	err  error
}

// start sends r in its own goroutine and hands over the response as soon
// as its head arrives, its body unread.
func (c *Case) start(r *http.Request) <-chan started {
	out := make(chan started, 1)
	go func() {
		resp, err := c.client.Do(r)
		if err == nil {
			c.mu.Lock()
			c.bodies = append(c.bodies, resp.Body)
			c.mu.Unlock()
		}
		out <- started{resp, err}
	}()
	return out
}

// head is a started response, or a failure of the check.
func (c *Case) head(what string, ch <-chan started) *http.Response {
	c.t.Helper()
	select {
	case s := <-ch:
		if s.err != nil {
			c.t.Errorf("%s: the caller's request failed: %v", what, s.err)
			c.t.FailNow()
		}
		return s.resp
	case <-c.ctx.Done():
		c.t.Errorf("%s: the caller had no response within the check's time", what)
		c.t.FailNow()
	}
	return nil
}

// await is an answer, or a failure of the check when the check's time
// runs out first.
func (c *Case) await(what string, ch <-chan answer) answer {
	c.t.Helper()
	select {
	case a := <-ch:
		return a
	case <-c.ctx.Done():
		c.t.Errorf("%s: the caller's request was not answered within the check's time", what)
		c.t.FailNow()
	}
	return answer{}
}

// status fails the check unless a has status want.
func (c *Case) status(what string, a answer, want int) {
	c.t.Helper()
	if a.err != nil && a.status == 0 {
		c.t.Errorf("%s: the caller should be answered %d; its request failed: %v", what, want, a.err)
		return
	}
	if a.status != want {
		c.t.Errorf("%s: the caller should be answered %d; it was answered %d: %s", what, want, a.status, clip(a.body))
	}
}

// envelope fails the check unless a is status in the node's error
// envelope with code (§6.4): {code, reason, details, retryable, traceId}.
func (c *Case) envelope(what string, a answer, status int, code string) map[string]any {
	c.t.Helper()
	expect := fmt.Sprintf("%s: the edge answers %d in the node's envelope {\"code\": %q, \"reason\": \"…\", \"details\": [], \"retryable\": bool, \"traceId\": \"…\"} (§6.4)", what, status, code)
	if a.err != nil && a.status == 0 {
		c.t.Errorf("%s; the request failed: %v", expect, a.err)
		return nil
	}
	var env map[string]any
	if err := json.Unmarshal(a.body, &env); err != nil {
		c.t.Errorf("%s; it answered %d with a body that is not a JSON object: %s", expect, a.status, clip(a.body))
		return nil
	}
	got, _ := env["code"].(string)
	if a.status != status || got != code {
		c.t.Errorf("%s; it answered %d with code %q: %s", expect, a.status, got, clip(a.body))
	}
	if _, ok := env["reason"].(string); !ok {
		c.t.Errorf("%s; the envelope has no reason (a string): %s", expect, clip(a.body))
	}
	if _, ok := env["retryable"].(bool); !ok {
		c.t.Errorf("%s; the envelope has no retryable (a boolean): %s", expect, clip(a.body))
	}
	if _, ok := env["details"].([]any); !ok {
		c.t.Errorf("%s; the envelope has no details (a list, empty when there is none): %s", expect, clip(a.body))
	}
	if _, ok := env["traceId"].(string); !ok {
		c.t.Errorf("%s; the envelope has no traceId (a string, empty when the request brought no traceparent): %s", expect, clip(a.body))
	}
	return env
}

// unavailable fails the check unless a is 503 unavailable.uplink with
// retry-after (§3.3, §6.4).
func (c *Case) unavailable(what string, a answer) {
	c.t.Helper()
	c.envelope(what, a, http.StatusServiceUnavailable, uplink.CodeUnavailable)
	if a.status == http.StatusServiceUnavailable && a.header.Get("Retry-After") == "" {
		c.t.Errorf("%s: a 503 of the edge carries retry-after (§3.3)", what)
	}
}

// ok answers stream s of n with 200 and body, and checks the caller got
// it.
func (c *Case) served(what string, n *Node, ch <-chan answer, body string) {
	c.t.Helper()
	o := n.Open(what + ": the request reaches the node")
	n.Answer(o.S, 200, []uplink.Header{{"content-type", "text/plain"}}, []byte(body))
	a := c.await(what, ch)
	c.status(what, a, 200)
	if a.status == 200 && string(a.body) != body {
		c.t.Errorf("%s: the caller should read %q; it read %q", what, body, clip(a.body))
	}
}

// pathOf is a request target's path, without its query.
func pathOf(target string) string {
	p, _, _ := strings.Cut(target, "?")
	return p
}
