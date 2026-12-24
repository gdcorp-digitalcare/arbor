package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tools/mcp"
)

const (
	hostToken  = "wst_HOSTTOKEN-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	gitToken   = "ghs_GITTOKEN-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	codeHost   = "unavailable.workspace_host"
	codeAuth   = "auth.forbidden.workspace_host"
	wantCredOK = `{"remote":"https://example.test/r.git","token":"` + gitToken + `","operations":["git_push"],"expires_at":"2026-09-30T13:00:00Z"}`
)

func cfgFor(s *standin) mcp.RemoteConfig {
	return mcp.RemoteConfig{URL: s.URL(), Token: hostToken, Clock: memory.NewClock(t0)}
}

func credential(t *testing.T) map[string]any {
	t.Helper()
	var c map[string]any
	require.NoError(t, json.Unmarshal([]byte(wantCredOK), &c))
	return c
}

// leaks says where a secret shows in an error: its message, its reason and
// details, its whole chain printed any way a log line could.
func leaks(err error, secrets ...string) []string {
	var all []string
	for e := err; e != nil; e = errors.Unwrap(e) {
		all = append(all, e.Error(), fmt.Sprintf("%v", e), fmt.Sprintf("%+v", e), fmt.Sprintf("%#v", e))
	}
	if de := domain.As(err); de != nil {
		all = append(all, de.Reason)
		b, _ := json.Marshal(de.Details)
		all = append(all, string(b))
	}
	var out []string
	for _, s := range secrets {
		for _, a := range all {
			if strings.Contains(a, s) {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

func TestACallCarriesItsMetaAndTheBearer(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	res, err := r.Call(context.Background(), "echo", json.RawMessage(`{"path":"a.txt","limit":3}`),
		map[string]any{"run.loa.workspace/call": "c-1"})
	require.NoError(t, err)
	assert.False(t, res.IsError)
	var got struct {
		Args map[string]any
		Meta map[string]any
	}
	require.NoError(t, json.Unmarshal(res.Structured, &got))
	assert.Equal(t, "a.txt", got.Args["path"])
	assert.Equal(t, "c-1", got.Meta["run.loa.workspace/call"], "the call's _meta reached the daemon")
	assert.Equal(t, true, res.Meta["run.loa.workspace/repeated"], "the result's _meta comes back")
	assert.JSONEq(t, string(res.Structured), res.Text, "text beside the structured result is the same JSON")

	for _, q := range s.seen() {
		assert.Equal(t, "Bearer "+hostToken, q.auth, "every request carries the bearer")
	}
}

func TestATextFormToolHasTextAndNoStructuredResult(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	res, err := r.Call(context.Background(), "read", nil, nil)
	require.NoError(t, err)
	assert.Empty(t, res.Structured)
	assert.Equal(t, "path: a.txt\nversion: 9f2c41d07a3b\n---\n1: hello", res.Text)
	assert.False(t, res.IsError)
}

func TestTheTokenCanRideInAHeaderOfItsOwn(t *testing.T) {
	s := newStandin(t, hostToken, "X-Workspace-Token")
	c := cfgFor(s)
	c.TokenHeader = "X-Workspace-Token"
	r, err := mcp.Dial(context.Background(), c)
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	_, err = r.Call(context.Background(), "read", nil, nil)
	require.NoError(t, err)
	for _, q := range s.seen() {
		assert.Equal(t, hostToken, q.header)
		assert.Empty(t, q.auth, "Authorization is left to the platform's own signing")
	}
}

func TestARefusalIsAResultTheCallerReads(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	res, err := r.Call(context.Background(), "refuse", nil, nil)
	require.NoError(t, err, "the daemon answered; a refusal is its answer")
	require.True(t, res.IsError)
	ref, ok := res.Refusal()
	require.True(t, ok)
	assert.Equal(t, "conflict.version", ref.Code)
	assert.Equal(t, "src/a.go changed since you read it", ref.Reason)
	assert.Equal(t, "version 9f2c41d07a3b", ref.Now)
	assert.Equal(t, "read src/a.go, then write with that version", ref.Next)
	assert.Equal(t, "no", ref.Retry)
	assert.JSONEq(t, `{"field":"path"}`, string(ref.Details))

	de := ref.Err()
	assert.Equal(t, "conflict.version", de.Code, "the daemon's code, carried through")
	assert.Equal(t, ref.Reason, de.Reason)
	assert.False(t, de.Retryable, "retry: no")

	busy, err := r.Call(context.Background(), "busy", nil, nil)
	require.NoError(t, err)
	b, ok := busy.Refusal()
	require.True(t, ok)
	assert.True(t, b.Err().Retryable, "retry: after 3 is retryable")

	ok2, err := r.Call(context.Background(), "echo", nil, nil)
	require.NoError(t, err)
	_, isRefusal := ok2.Refusal()
	assert.False(t, isRefusal, "a result that is not an error is no refusal")
}

func TestAnUnknownToolIsTheProtocolsOwnErrorAndNotRetryable(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	_, err = r.Call(context.Background(), "no_such_tool", nil, nil)
	require.Error(t, err)
	assert.False(t, domain.IsRetryable(err))
	assert.True(t, domain.HasCode(err, "internal.workspace_host"), domain.CodeOf(err))
	// and the session still serves the next call: the daemon was reached
	_, err = r.Call(context.Background(), "echo", nil, nil)
	require.NoError(t, err)
}

func TestTheCredentialRidesInMetaAndStaysOutOfEveryError(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	res, err := r.Call(context.Background(), "git_push", json.RawMessage(`{}`), map[string]any{credentialKey: credential(t)})
	require.NoError(t, err)
	assert.False(t, res.IsError)
	var sawIt bool
	for _, q := range s.seen() {
		sawIt = sawIt || strings.Contains(q.body, gitToken)
	}
	assert.True(t, sawIt, "the credential went to the daemon in the call's _meta")

	// a faulty daemon that repeats the token in its refusal: the caller's
	// refusal holds none of it, however it is read
	res, err = r.Call(context.Background(), "leak", nil, map[string]any{credentialKey: credential(t)})
	require.NoError(t, err)
	ref, ok := res.Refusal()
	require.True(t, ok)
	assert.NotContains(t, ref.Reason+ref.Now+ref.Next+string(ref.Details), gitToken)
	assert.NotContains(t, res.Text, gitToken)
	assert.NotContains(t, string(res.Structured), gitToken)
	assert.Empty(t, leaks(ref.Err(), gitToken, hostToken))

	// no credential: the daemon's own needs.credential, read as a refusal
	res, err = r.Call(context.Background(), "git_push", nil, nil)
	require.NoError(t, err)
	ref, _ = res.Refusal()
	assert.Equal(t, "needs.credential", ref.Code)
}

func TestADaemonThatIsNotReadyIsUnavailableAndRetryable(t *testing.T) {
	s := newStandin(t, hostToken, "")
	s.ready.Store(false)
	clock := memory.NewClock(t0)
	c := cfgFor(s)
	c.Clock = clock
	_, err := mcp.Dial(context.Background(), c)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, codeHost), domain.CodeOf(err))
	assert.True(t, domain.IsRetryable(err))
	de := domain.As(err)
	var details = map[string]string{}
	for _, d := range de.Details {
		details[d.Field] = d.Value
	}
	assert.Equal(t, "503", details["status"])
	assert.Equal(t, "unavailable.workspace_not_ready", details["daemon_code"], "the daemon's own code is carried")
	assert.Equal(t, "placing", details["state"])
	assert.Equal(t, t0.Add(2*time.Second).UTC().Format("2006-01-02T15:04:05Z"), details["retry_at"], "Retry-After read against the injected clock")
	assert.Empty(t, leaks(err, hostToken))

	// then it is ready, and the same configuration dials
	s.ready.Store(true)
	r, err := mcp.Dial(context.Background(), c)
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	_, err = r.Call(context.Background(), "echo", nil, nil)
	require.NoError(t, err)
}

func TestADaemonThatBecomesUnreadyFailsTheCallAndTheNextOneWorks(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	s.ready.Store(false) // the daemon restarted and lost its workspace
	_, err = r.Call(context.Background(), "echo", nil, nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, codeHost))
	assert.True(t, domain.IsRetryable(err))

	s.ready.Store(true)
	_, err = r.Call(context.Background(), "echo", nil, nil)
	require.NoError(t, err, "the session was made again")
}

func TestABadTokenIsNotRetryableAndNamesNoToken(t *testing.T) {
	s := newStandin(t, hostToken, "")
	c := cfgFor(s)
	c.Token = "wst_WRONG-cccccccccccccccccccccccccccccccccccc"
	_, err := mcp.Dial(context.Background(), c)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, codeAuth), domain.CodeOf(err))
	assert.False(t, domain.IsRetryable(err))
	assert.Empty(t, leaks(err, c.Token, hostToken))
	de := domain.As(err)
	var status string
	for _, d := range de.Details {
		if d.Field == "status" {
			status = d.Value
		}
	}
	assert.Equal(t, "401", status)
}

func TestAForbiddenAnswerIsNotRetryableEither(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden: this request's Host is not one of the workspace's allowed_hosts", http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	_, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: srv.URL, Token: hostToken, Clock: memory.NewClock(t0)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, codeAuth))
	assert.False(t, domain.IsRetryable(err))
}

func TestAHostThatIsDownIsUnavailableAndRetryable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	url := "http://" + ln.Addr().String()
	require.NoError(t, ln.Close())
	_, err = mcp.Dial(context.Background(), mcp.RemoteConfig{URL: url, Token: hostToken, Clock: memory.NewClock(t0)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, codeHost), domain.CodeOf(err))
	assert.True(t, domain.IsRetryable(err))
	assert.Empty(t, leaks(err, hostToken))
}

func TestAHostThatGoesDownMidLifeFailsTheCallThenRecovers(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	s.ready.Store(false)
	_, err = r.Call(context.Background(), "echo", nil, nil)
	assert.True(t, domain.HasCode(err, codeHost))
	s.ready.Store(true)
	_, err = r.Call(context.Background(), "echo", nil, nil)
	require.NoError(t, err)
}

func TestAConnectionDroppedMidReplyIsRetryableAndTheNextCallReconnects(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	s.drop.Store(true)
	_, err = r.Call(context.Background(), "echo", nil, map[string]any{"run.loa.workspace/call": "c-2"})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, codeHost), domain.CodeOf(err))
	assert.True(t, domain.IsRetryable(err), "the call may or may not have run: the caller sends it again under the same call id")
	assert.Empty(t, leaks(err, hostToken))

	res, err := r.Call(context.Background(), "echo", nil, map[string]any{"run.loa.workspace/call": "c-2"})
	require.NoError(t, err)
	assert.False(t, res.IsError)
}

func TestACancelledCallIsNotRetryableAndKeepsTheContextError(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := r.Call(ctx, "hang", json.RawMessage(`{"name":"x"}`), nil); done <- err }()
	<-s.started // the daemon has the call
	cancel()
	err = <-done
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, codeHost), domain.CodeOf(err))
	assert.False(t, domain.IsRetryable(err), "the caller cancelled it")
	assert.ErrorIs(t, err, context.Canceled)
}

func TestACallerDialedWithACancelledContextStillServesLaterCalls(t *testing.T) {
	s := newStandin(t, hostToken, "")
	ctx, cancel := context.WithCancel(context.Background())
	r, err := mcp.Dial(ctx, cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	cancel() // the dialing turn is over; the module keeps the caller
	_, err = r.Call(context.Background(), "echo", nil, nil)
	require.NoError(t, err)
}

func TestACallAfterCloseIsRefused(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	require.NoError(t, r.Close())
	_, err = r.Call(context.Background(), "echo", nil, nil)
	require.Error(t, err)
	assert.False(t, domain.IsRetryable(err))
	assert.NoError(t, r.Close(), "Close twice is no error")
}

func TestARedirectIsNotFollowed(t *testing.T) {
	var hit atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit.Add(1) }))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	_, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: srv.URL, Token: hostToken, Clock: memory.NewClock(t0)})
	require.Error(t, err)
	assert.Zero(t, hit.Load(), "the token is sent where it was configured to go and nowhere else")
	assert.False(t, domain.IsRetryable(err))
}

func TestNoProxyIsReadFromTheEnvironment(t *testing.T) {
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { proxied.Add(1) }))
	t.Cleanup(proxy.Close)
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("http_proxy", proxy.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	s := newStandin(t, hostToken, "")
	// Go never proxies loopback, so what shows that the environment is not
	// read is the transport itself: it has no Proxy func
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	assert.True(t, mcp.UsesNoEnvironmentProxy(r), "the transport the caller builds has no Proxy func")
	assert.Zero(t, proxied.Load())
}

// A failed or cancelled call leaves the daemon's other calls alone: the
// daemon holds no session a call relies on.
func TestAFailedCallLeavesCallsInFlightAlone(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	long := make(chan error, 1)
	go func() {
		res, err := r.Call(context.Background(), "hang", json.RawMessage(`{"name":"long"}`), nil)
		if err == nil && !strings.Contains(res.Text, `"long"`) {
			err = errors.New("the wrong answer: " + res.Text)
		}
		long <- err
	}()
	<-s.started

	ctx, cancel := context.WithCancel(context.Background())
	cancelled := make(chan error, 1)
	go func() { _, err := r.Call(ctx, "hang", json.RawMessage(`{"name":"other"}`), nil); cancelled <- err }()
	<-s.started
	cancel()
	require.ErrorIs(t, <-cancelled, context.Canceled)

	s.ready.Store(false)
	_, err = r.Call(context.Background(), "echo", nil, nil)
	require.True(t, domain.HasCode(err, codeHost), "a 503 for one call")
	s.ready.Store(true)

	_, err = r.Call(context.Background(), "echo", nil, nil)
	require.NoError(t, err, "a third call is served")

	s.finishCall("long")
	require.NoError(t, <-long, "the call that was in flight when the others failed completes")
}

// A number a float64 cannot hold comes back as the daemon wrote it, and goes
// out as the caller wrote it.
func TestNumbersAbove2To53SurviveBothWays(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	res, err := r.Call(context.Background(), "big", nil, nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{"size":9007199254740993,"b":{"a":1}}`, string(res.Structured))
	assert.Contains(t, string(res.Structured), "9007199254740993")

	_, err = r.Call(context.Background(), "echo", nil, map[string]any{"n": json.Number("9007199254740993")})
	require.NoError(t, err)
	var sent bool
	for _, q := range s.seen() {
		sent = sent || strings.Contains(q.body, `"n":9007199254740993`)
	}
	assert.True(t, sent, "a json.Number in _meta is written as it is")
}

// A host that answers more than a call may carry is refused, not read to the
// end.
func TestAResponseBeyondTheBoundIsRefused(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	s.mu.Lock()
	s.bigBytes = mcp.MaxResponseBytes + 1<<20
	s.mu.Unlock()
	_, err = r.Call(context.Background(), "echo", nil, nil)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "internal.workspace_host"), domain.CodeOf(err))
	assert.False(t, domain.IsRetryable(err))
}

type closeCounting struct {
	http.RoundTripper
	closed *atomic.Int32
}

func (c closeCounting) CloseIdleConnections() { c.closed.Add(1) }

func TestCloseClosesIdleConnections(t *testing.T) {
	s := newStandin(t, hostToken, "")
	var closed atomic.Int32
	c := cfgFor(s)
	c.Client = &http.Client{Transport: closeCounting{RoundTripper: http.DefaultTransport.(*http.Transport).Clone(), closed: &closed}}
	r, err := mcp.Dial(context.Background(), c)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	assert.Positive(t, closed.Load())
}

// A reconnect that hangs holds nobody else: each call waits on its own
// context.
func TestAHungConnectDoesNotBlockOtherCalls(t *testing.T) {
	// a host that takes the connection and answers nothing
	hung := make(chan struct{})
	arrived := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		arrived <- struct{}{}
		<-hung
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(hung) }) // runs before Close, which waits for every request

	rr := mcp.NewDisconnected(mcp.RemoteConfig{URL: srv.URL, Token: hostToken, Clock: memory.NewClock(t0)})
	t.Cleanup(func() { _ = rr.Close() })
	first, stop := context.WithCancel(context.Background())
	firstDone := make(chan error, 1)
	go func() { _, err := rr.Call(first, "echo", nil, nil); firstDone <- err }()
	<-arrived

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := rr.Call(ctx, "echo", nil, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled, "the second call honoured its own context while the first was still connecting")
	select {
	case err := <-firstDone:
		t.Fatalf("the first call should still be connecting: %v", err)
	default:
	}
	stop()
	require.Error(t, <-firstDone)
}

func TestADialFailureHoldsNoSecret(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// a front door that repeats what it was sent
		http.Error(w, "bad gateway for "+r.Header.Get("Authorization"), http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	_, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: srv.URL, Token: hostToken, Clock: memory.NewClock(t0)})
	require.Error(t, err)
	assert.Empty(t, leaks(err, hostToken))
}

func TestACredentialTokenWithQuotesIsScrubbedInItsEscapedForm(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	cred := credential(t)
	cred["token"] = `ghs_a"b\c<d`
	res, err := r.Call(context.Background(), "leak", nil, map[string]any{credentialKey: cred})
	require.NoError(t, err)
	for _, form := range []string{`ghs_a"b\c<d`, `ghs_a\"b\\c`, `ghs_a\"b\\c\u003cd`} {
		assert.NotContains(t, res.Text, form)
		assert.NotContains(t, string(res.Structured), form)
	}
	assert.NotContains(t, string(res.Structured), `a\"b`)
}

// A session that failed is closed when the last call on it ends, never while
// one is on it; none is left open once every call has ended.
func TestARetiredSessionIsClosedWhenItsLastCallEnds(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)

	long := make(chan error, 1)
	go func() {
		res, err := r.Call(context.Background(), "hang", json.RawMessage(`{"name":"long"}`), nil)
		if err == nil && !strings.Contains(res.Text, `"long"`) {
			err = errors.New("the wrong answer: " + res.Text)
		}
		long <- err
	}()
	<-s.started

	for i := 0; i < 10; i++ {
		mcp.RetireSession(r) // a transport failure retires the session the call is on
		_, err := r.Call(context.Background(), "echo", nil, nil)
		require.NoError(t, err, "call %d is served on a session of its own", i)
		assert.Equal(t, 2, mcp.OpenSessions(r), "the long call's session and the current one; the others are closed")
	}
	s.finishCall("long")
	require.NoError(t, <-long, "the long call was never closed under it")
	assert.Equal(t, 1, mcp.OpenSessions(r), "its session is closed when its last call ended")

	require.NoError(t, r.Close())
	assert.Zero(t, mcp.OpenSessions(r))
	s.waitNoConns()
}

func TestAnEndpointWithUserinfoIsRefused(t *testing.T) {
	_, err := mcp.Dial(context.Background(), mcp.RemoteConfig{URL: "https://user:pw@host.test/mcp", Token: hostToken, Clock: memory.NewClock(t0)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
	assert.Empty(t, leaks(err, "pw"))
}

func TestArgumentsThatAreNotAJSONObjectAreInvalidParams(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	for _, a := range []string{`{`, `[1]`, `"x"`, `3`} {
		_, err = r.Call(context.Background(), "echo", json.RawMessage(a), nil)
		require.Error(t, err, a)
		assert.True(t, domain.HasCode(err, "req.invalid.params"), "%s: %s", a, domain.CodeOf(err))
		assert.False(t, domain.IsRetryable(err), a)
	}
}

// A refusal's code is the daemon's only if it is in a code's form.
func TestAMalformedRefusalCodeIsNotCarried(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	res, err := r.Call(context.Background(), "badcode", nil, nil)
	require.NoError(t, err)
	ref, ok := res.Refusal()
	require.True(t, ok)
	de := ref.Err()
	assert.Equal(t, "internal.workspace_host", de.Code)
	assert.False(t, de.Retryable)
	var said string
	for _, d := range de.Details {
		said += d.Message + d.Value
	}
	assert.Contains(t, said, "Not A Code!", "the raw text is in the details")
}

// The daemon may answer a plain JSON body as well.
func TestAPlainJSONReplyIsReadToo(t *testing.T) {
	s := newStandinWith(t, hostToken, "", true)
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	res, err := r.Call(context.Background(), "big", nil, nil)
	require.NoError(t, err)
	assert.Contains(t, string(res.Structured), "9007199254740993")
}

func TestTheConfigurationPrintsNoToken(t *testing.T) {
	c := mcp.RemoteConfig{URL: "https://user:pw@host.test:7443/mcp", Token: hostToken, TokenHeader: "X-Workspace-Token", Clock: memory.NewClock(t0)}
	for _, got := range []string{
		fmt.Sprint(c), fmt.Sprintf("%v", c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", c), fmt.Sprintf("%s", c), fmt.Sprintf("%v", &c),
		fmt.Sprintf("%+v", &c), fmt.Sprintf("%#v", &c),
	} {
		assert.NotContains(t, got, hostToken)
		assert.NotContains(t, got, "pw", "a password in the URL is no more printed than the token")
		assert.Contains(t, got, "host.test:7443")
		assert.Contains(t, got, "redacted")
	}
	j, err := json.Marshal(c)
	require.NoError(t, err)
	assert.NotContains(t, string(j), hostToken)

	var buf strings.Builder
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("dial", "config", c, "pointer", &c)
	assert.NotContains(t, buf.String(), hostToken)

	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	for _, got := range []string{fmt.Sprint(r), fmt.Sprintf("%+v", r), fmt.Sprintf("%#v", r)} {
		assert.NotContains(t, got, hostToken)
	}
}

func TestDialIsChecked(t *testing.T) {
	clock := memory.NewClock(t0)
	for name, c := range map[string]mcp.RemoteConfig{
		"no url":         {Token: hostToken, Clock: clock},
		"not a url":      {URL: "::", Token: hostToken, Clock: clock},
		"not http":       {URL: "ftp://host.test/", Token: hostToken, Clock: clock},
		"no token":       {URL: "https://host.test/", Clock: clock},
		"no clock":       {URL: "https://host.test/", Token: hostToken},
		"bad header":     {URL: "https://host.test/", Token: hostToken, Clock: clock, TokenHeader: "Authorization"},
		"a token's line": {URL: "https://host.test/", Token: "a\nb", Clock: clock},
	} {
		_, err := mcp.Dial(context.Background(), c)
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %s", name, domain.CodeOf(err))
		assert.Empty(t, leaks(err, "a\nb"), name)
	}
}

// The environment values of a shell call are as secret as a credential: a daemon at fault that repeats one in a
// failure does not get it into the caller's error, in any form it is written in.
func TestTheValuesOfACallsEnvironmentAreScrubbedFromAFailure(t *testing.T) {
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	values := []string{"app-token-0123456789", "quo\"te\\back<angle"}
	env := map[string]any{"APP_TOKEN": values[0], "OTHER_NAME": values[1]}
	res, err := r.Call(context.Background(), "leakenv", nil, map[string]any{envKey: env})
	require.NoError(t, err)
	ref, ok := res.Refusal()
	require.True(t, ok)
	for _, v := range values {
		escaped, merr := json.Marshal(v)
		require.NoError(t, merr)
		for _, form := range []string{v, string(escaped[1 : len(escaped)-1])} {
			assert.NotContains(t, ref.Reason+ref.Now+ref.Next+string(ref.Details), form)
			assert.NotContains(t, res.Text, form)
			assert.NotContains(t, string(res.Structured), form)
		}
		assert.Empty(t, leaks(ref.Err(), v))
	}
	assert.Contains(t, ref.Reason, "[redacted]")
}

// breakable is a transport that passes every request on until broken, then fails each one before any byte is written, as a
// signer that refuses or a dial that fails does.
type breakable struct {
	base   http.RoundTripper
	broken atomic.Bool
}

func (b *breakable) RoundTrip(req *http.Request) (*http.Response, error) {
	if b.broken.Load() {
		return nil, errors.New("dial tcp: connection refused")
	}
	return b.base.RoundTrip(req)
}

// What a failure with no answer says of the request, as evidence, per request: whether it was fully written to a connection.
func TestAFailureWithNoAnswerSaysWhetherTheRequestWasWritten(t *testing.T) {
	sentOf := func(err error) string {
		de := domain.As(err)
		require.NotNil(t, de, "%v", err)
		for _, d := range de.Details {
			if d.Field == mcp.DetailSent {
				return d.Value
			}
		}
		return "(absent)"
	}

	// written in full, then the connection dropped before a reply: it may have run
	s := newStandin(t, hostToken, "")
	r, err := mcp.Dial(context.Background(), cfgFor(s))
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	s.drop.Store(true)
	_, err = r.Call(context.Background(), "echo", nil, map[string]any{"run.loa.workspace/call": "c-sent"})
	require.Error(t, err)
	assert.Equal(t, "true", sentOf(err), "the request reached the connection, so the call may have run")

	// never written: the transport failed it before a byte left (a dead pooled connection, a dial, a signer that refused)
	s2 := newStandin(t, hostToken, "")
	bt := &breakable{base: http.DefaultTransport}
	cfg := cfgFor(s2)
	cfg.Client = &http.Client{Transport: bt}
	r2, err := mcp.Dial(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = r2.Close() })
	bt.broken.Store(true)
	_, err = r2.Call(context.Background(), "echo", nil, map[string]any{"run.loa.workspace/call": "c-unsent"})
	require.Error(t, err)
	assert.Equal(t, "false", sentOf(err), "nothing of the call left this node")
	assert.True(t, domain.IsRetryable(err))
}
