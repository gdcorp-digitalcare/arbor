package cli

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// client is the CLI's thin HTTP client. Error envelopes become domain errors
// so exit codes and messages follow the same mapping as everything else.
type client struct {
	server string
	token  string
	http   *http.Client
	// err is why the node could not be resolved (operatorClient): every
	// request returns it.
	err error
	// local is set when server is the project's local node (--env local):
	// a request nothing answers is unavailable.local_node.
	local bool
	// fallback is set when server is defaultServer, the operator's node
	// outside a project when --server names none.
	fallback bool
	// header is sent on every do beside Authorization (withHeader).
	header http.Header
	// session is the session a session command resolved (forSession): its
	// not_found.session answers are worded for where the app came from.
	session *sessionRef
	// sleep is the wait between two opens of a stream (nil: a timer); the
	// tests' seam.
	sleep func(ctx context.Context, d time.Duration)
	// check is the project the local node must name, shared by the copies of
	// c (nil: nothing to check).
	check *projectCheck
}

// projectCheck is the probe of a project command's local node: GET /healthz
// before a request, until the node answers (at most one probe per request).
// A node that names another project (X-Arbor-Project) is
// conflict.other_project; one that names none or this project passes. An
// unanswered probe (a timeout, a transport error) is not a pass: the
// request goes on, failing as it would have (unavailable.local_node) if the
// node is down, and the next request probes again. An answer settles the
// check for the command.
type projectCheck struct {
	project string
	mu      sync.Mutex
	settled bool
	err     error
}

// ready is what every request asks first: why the node could not be
// resolved (err), else the project check's answer.
func (c *client) ready(ctx context.Context) error {
	if c.err != nil {
		return c.err
	}
	if c.check == nil {
		return nil
	}
	c.check.mu.Lock()
	defer c.check.mu.Unlock()
	if !c.check.settled {
		c.check.settled, c.check.err = c.probeProject(ctx)
	}
	return c.check.err
}

// probeProject asks /healthz which project the node serves: whether the node
// answered (false: the probe is to be made again) and the refusal.
func (c *client) probeProject(ctx context.Context) (answered bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url(httpapi.HealthPath), nil)
	if err != nil {
		return false, nil
	}
	res, err := c.http.Do(req)
	if err != nil {
		return false, nil
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	other := res.Header.Get(httpapi.ProjectHeader)
	if other == "" || other == c.check.project {
		return true, nil
	}
	return true, domain.New("conflict.other_project", fmt.Sprintf(
		"the node at %s serves the project %s, not %s: set ARBOR_DEV_PORT or dev.port in arbor.yaml to the port of %s's node, or run arbor dev watch in %s's directory",
		c.server, other, c.check.project, c.check.project, c.check.project))
}

// forSession is a copy of c whose not_found.session answers say what the
// command knows of ref (sessionRef.notFound).
func (c *client) forSession(ref sessionRef) *client {
	cp := *c
	cp.session = &ref
	return &cp
}

// withHeader is a copy of c that sends header k: v on every do (a session
// token beside the bearer, on identify).
func (c *client) withHeader(k, v string) *client {
	cp := *c
	cp.header = c.header.Clone()
	if cp.header == nil {
		cp.header = http.Header{}
	}
	cp.header.Set(k, v)
	return &cp
}

// requestError is a request that got no response: unavailable, and when
// nothing answers the address, said in terms of how the CLI found it.
func (c *client) requestError(err error) error {
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		switch {
		case c.local:
			e := domain.New("unavailable.local_node", "nothing answers "+c.server+": start the project's node with arbor dev watch (dev.port in arbor.yaml or --port changes the port)").WithRetryable(true)
			e.Cause = err
			return e
		case c.fallback:
			return domain.Unavailable("nothing answers "+c.server+", the operator's default outside a project: run the command inside a project (it talks to --env, default local), or name the node with --server (ARBOR_SERVER)", err)
		}
	}
	return domain.Unavailable("request "+c.server, err)
}

// newClient is a client of --server (cfg.Server) with --token, as given.
// A command resolves its node with operatorClient or nodeClient instead.
func newClient(cfg *cliConfig) *client {
	return &client{server: strings.TrimRight(cfg.Server, "/"), token: cfg.Token, http: httpClient(cfg.CA, cfg.DataDir)}
}

// url is an API path on the server. Callers write paths the way the route
// table does, /v1/… (the API is at the root), so the server URL is the
// only thing added.
func (c *client) url(path string) string {
	return c.server + path
}

// httpClient trusts the system roots plus whatever CA is at hand: the
// operator's own (--ca/ARBOR_CA, or found at certs/rootCA.pem — mkcert's),
// and the data dir's local CA (<data-dir>/tls/ca.pem) --tls auto maintains,
// trusted automatically so the local profile's CLI never needs a flag.
func httpClient(ca, dataDir string) *http.Client {
	if ca == "" {
		if _, err := os.Stat(filepath.Join("certs", "rootCA.pem")); err == nil {
			ca = filepath.Join("certs", "rootCA.pem")
		}
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	trusted := false
	trust := func(path string) {
		if path == "" {
			return
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return
		}
		if pool.AppendCertsFromPEM(data) {
			trusted = true
		}
	}
	trust(ca)
	trust(arbor.LocalCAPath(dataDir))
	if !trusted {
		return http.DefaultClient
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true}}
}

func (c *client) do(ctx context.Context, method, path string, body any, out any) error {
	if err := c.ready(ctx); err != nil {
		return err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return domain.Internal("encode request", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(path), rd)
	if err != nil {
		return domain.Invalid("bad request", domain.FieldDetail("url", "format", err.Error()))
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for k, vs := range c.header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		return c.requestError(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 400 {
		return c.envelopeError(raw, res.StatusCode)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return domain.Internal("decode response", err)
		}
	}
	return nil
}

// doRaw sends a body as is with the given content type.
func (c *client) doRaw(ctx context.Context, method, path, contentType string, body []byte, out any) error {
	if err := c.ready(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(path), bytes.NewReader(body))
	if err != nil {
		return domain.Invalid("bad request", domain.FieldDetail("url", "format", err.Error()))
	}
	req.Header.Set("Content-Type", contentType)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return c.requestError(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 400 {
		return c.envelopeError(raw, res.StatusCode)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return domain.Internal("decode response", err)
		}
	}
	return nil
}

// get fetches a path and returns the body as is.
func (c *client) get(ctx context.Context, path string) ([]byte, error) {
	raw, _, err := c.getWithHeader(ctx, path)
	return raw, err
}

// getWithHeader is get that also answers the response's headers.
func (c *client) getWithHeader(ctx context.Context, path string) ([]byte, http.Header, error) {
	if err := c.ready(ctx); err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url(path), nil)
	if err != nil {
		return nil, nil, domain.Invalid("bad request", domain.FieldDetail("url", "format", err.Error()))
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, nil, c.requestError(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 400 {
		return nil, nil, c.envelopeError(raw, res.StatusCode)
	}
	return raw, res.Header, nil
}

// codeNotArbor is a failure answered by something that is not an Arbor
// node: a response with no error envelope.
const codeNotArbor = "unavailable.not_arbor"

// envelopeError is a non-2xx response as a domain error: the node's error
// envelope, or, when the body is not one (no code), unavailable.not_arbor,
// since every failure an Arbor node answers carries the envelope.
func (c *client) envelopeError(raw []byte, status int) error {
	var env struct {
		Code      string          `json:"code"`
		Reason    string          `json:"reason"`
		Details   []domain.Detail `json:"details"`
		Retryable bool            `json:"retryable"`
		TraceID   string          `json:"trace_id"`
	}
	if json.Unmarshal(raw, &env) != nil || env.Code == "" {
		e := domain.New(codeNotArbor, fmt.Sprintf("%s answered HTTP %d with no Arbor envelope: is an Arbor node listening there? (arbor env list; arbor.yaml dev.port)", c.server, status))
		if body := strings.TrimSpace(string(raw)); body != "" {
			if r := []rune(body); len(r) > 200 {
				body = string(r[:200]) + "…"
			}
			e = e.WithDetails(domain.Detail{Message: "body: " + body})
		}
		return e
	}
	e := domain.New(env.Code, env.Reason).WithDetails(env.Details...).WithRetryable(env.Retryable)
	if c.session != nil {
		e = c.session.notFound(e)
	}
	return &remoteError{err: e, traceID: env.TraceID}
}

// The CLI's stream reader (session follow, admin session watch, chat, the
// soak's tails) treats every end of a stream as a cut, as @arbor/client's
// follow does (client/src/follow.ts). The node never ends a tail, an outbox
// follow or a ledger follow on purpose: none has a terminal event, and an
// edge in between may end a cut stream cleanly (docs/uplink-protocol.md
// §3.4). So the reader opens the stream again from the last position it
// was given, backing off, until its caller stops it, a refusal answers the
// way back in, or its attempts in a row delivered nothing.
const (
	streamAttempts = 8
	streamMinDelay = 250 * time.Millisecond
	streamMaxDelay = 8 * time.Second
)

// streamCursor is where a stream resumes: the last id a frame carried
// (a tail's stream id, an outbox entry's or a ledger row's position). A
// ledger follow has no other cursor: its steps are the steps of its rows.
type streamCursor struct {
	id string
}

// streamKind is how a stream's path takes its cursor.
type streamKind int

const (
	streamOnce   streamKind = iota // not one the reader knows how to resume
	streamTail                     // …/events: ?cursor=<id>
	streamOutbox                   // …/outbox: ?after=<pos>
	streamLedger                   // …/ledger: ?after=<pos>
)

func streamKindOf(path string) streamKind {
	p, _, _ := strings.Cut(path, "?")
	switch {
	case strings.HasSuffix(p, "/events"):
		return streamTail
	case strings.HasSuffix(p, "/outbox"):
		return streamOutbox
	case strings.HasSuffix(p, "/ledger"):
		return streamLedger
	}
	return streamOnce
}

// note moves the cursor by one frame of a stream of kind k.
func (c *streamCursor) note(k streamKind, event, id, data string) {
	switch k {
	case streamTail:
		if id != "" {
			c.id = id
		}
	case streamOutbox, streamLedger:
		// only a row's position resumes these: a delta has no id
		if _, err := strconv.ParseInt(id, 10, 64); err == nil {
			c.id = id
		}
	}
}

// resume is path with the cursor in its query, the caller's own
// parameters kept (and its own cursor, until a frame moved it).
func (c streamCursor) resume(k streamKind, path string) string {
	if c.id == "" {
		return path
	}
	p, raw, _ := strings.Cut(path, "?")
	q, err := url.ParseQuery(raw)
	if err != nil {
		return path
	}
	switch k {
	case streamTail:
		q.Set("cursor", c.id)
	case streamOutbox, streamLedger:
		q.Set("after", c.id)
	}
	return p + "?" + q.Encode()
}

// stream follows an SSE stream and calls fn for each event, opening it
// again after a cut.
func (c *client) stream(ctx context.Context, path string, fn func(event, id, data string)) error {
	return c.streamOpened(ctx, path, nil, fn)
}

// streamOpened is stream that calls opened (when not nil) each time the
// response's headers are in: the stream is live.
//
// It ends with nil when ctx is done; with the node's refusal when one that
// is not retryable answers an open (a session gone, a caller that may not
// read it); with the first open's failure, whatever it is, since a stream
// is opened again only once it has been open; and with the last failure
// after streamAttempts opens in a row delivered nothing, not even the
// node's keep-alive.
func (c *client) streamOpened(ctx context.Context, path string, opened func(), fn func(event, id, data string)) error {
	kind := streamKindOf(path)
	var cur streamCursor
	failures, everOpen := 0, false
	for {
		wasOpen := false
		err := c.streamOne(ctx, cur.resume(kind, path), func() {
			wasOpen, everOpen = true, true
			if opened != nil {
				opened()
			}
		}, func() { failures = 0 }, func(event, id, data string) {
			cur.note(kind, event, id, data)
			fn(event, id, data)
		})
		if ctx.Err() != nil {
			return nil
		}
		if err == nil {
			// the stream ended with no word that it was done (it has none
			// to say): a cut
			err = domain.Unavailable("the stream ended", io.ErrUnexpectedEOF)
		}
		if kind == streamOnce || !everOpen || (!wasOpen && !domain.IsRetryable(err)) {
			return err
		}
		failures++
		if failures > streamAttempts {
			return err
		}
		c.pause(ctx, min(streamMinDelay<<(failures-1), streamMaxDelay))
	}
}

// pause waits d between two opens of a stream, or until ctx is done.
func (c *client) pause(ctx context.Context, d time.Duration) {
	if c.sleep != nil {
		c.sleep(ctx, d)
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// streamOne opens the stream once and reads it to its end: opened is
// called when the response's headers are in, live for everything the node
// sends (a frame, or its keep-alive), fn for each event. A nil error is a
// stream that ended cleanly.
func (c *client) streamOne(ctx context.Context, path string, opened, live func(), fn func(event, id, data string)) error {
	if err := c.ready(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url(path), nil)
	if err != nil {
		return domain.Invalid("bad request", domain.FieldDetail("url", "format", err.Error()))
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return c.requestError(err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		raw, _ := io.ReadAll(res.Body)
		return c.envelopeError(raw, res.StatusCode)
	}
	opened()
	var event, id, data string
	buf := make([]byte, 0, 4096)
	rd := io.Reader(res.Body)
	line := bytes.Buffer{}
	tmp := make([]byte, 1024)
	for {
		n, err := rd.Read(tmp)
		if n > 0 {
			live()
			buf = append(buf, tmp[:n]...)
			for {
				i := bytes.IndexByte(buf, '\n')
				if i < 0 {
					break
				}
				line.Reset()
				line.Write(buf[:i])
				buf = buf[i+1:]
				l := strings.TrimRight(line.String(), "\r")
				switch {
				case l == "":
					if event != "" || data != "" {
						fn(event, id, data)
					}
					event, id, data = "", "", ""
				case strings.HasPrefix(l, "event: "):
					event = strings.TrimPrefix(l, "event: ")
				case strings.HasPrefix(l, "id: "):
					id = strings.TrimPrefix(l, "id: ")
				case strings.HasPrefix(l, "data: "):
					data = strings.TrimPrefix(l, "data: ")
				}
			}
		}
		if err != nil {
			if ctx.Err() != nil || err == io.EOF {
				return nil
			}
			return domain.Unavailable("stream", err)
		}
	}
}
