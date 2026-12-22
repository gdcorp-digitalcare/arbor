package httpmod

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/workspace/egress"
)

// result is what a call answers (HttpResponse): plain JSON, the same live
// and replayed but for Replayed. Text and JSON are a textual body's (all of
// it, up to the response limit); BodyRef the artifact a body too large to
// inline, or a binary one, was stored as.
type result struct {
	OK          bool              `json:"ok"`
	Status      int               `json:"status"`
	Headers     map[string]string `json:"headers"`
	ContentType string            `json:"contentType"`
	Bytes       int64             `json:"bytes"`
	Text        *string           `json:"text,omitempty"`
	JSON        json.RawMessage   `json:"json,omitempty"`
	BodyRef     string            `json:"bodyRef,omitempty"`
	Exchange    string            `json:"exchange,omitempty"`
	Replayed    bool              `json:"replayed"`
}

// entry is a call's record (script.HostCalls.Record stamps role, module,
// key and n): what the call answered, its body inline only up to
// InlineBytes, or why it failed.
type entry struct {
	Endpoint string                `json:"endpoint"`
	Method   string                `json:"method"`
	Path     string                `json:"path"`
	MS       int64                 `json:"ms"`
	Exchange string                `json:"exchange,omitempty"`
	Result   *result               `json:"result,omitempty"`
	Error    *domain.ExchangeError `json:"error,omitempty"`
	// Intercepted is the mode of the session's table that answered the
	// call in the network's place (stub, fault): nothing was sent.
	Intercepted string `json:"intercepted,omitempty"`
	// Connection and Holder are a credentialed call's (an endpoint whose
	// auth names a connection): which, and whose token it carried; ActedFor
	// is whom that token acts for (the participant's subject; "" for the
	// app's or a partition's, which HostCalls.Record leaves out). Never the
	// token.
	Connection string  `json:"connection,omitempty"`
	Holder     string  `json:"holder,omitempty"`
	ActedFor   *string `json:"acted_for,omitempty"`
}

// sent is what the transport did with a call.
type sent struct {
	resp      *http.Response
	body      []byte
	hops      []domain.HTTPHop
	reqURL    *url.URL
	reqHeader http.Header
}

// live sends a call and records it.
func (b *bound) live(ctx context.Context, r request, site script.HostSite) (any, error) {
	calls, m := b.h.Calls, b.m
	agent := calls.Agent()
	ctx, span := m.cfg.Tracer.Start(ctx, telemetry.SpanEgressRequest, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(b.attrs(r, site, agent)...))
	defer span.End()
	fail := func(err error) (any, error) {
		span.SetStatus(codes.Error, domain.CodeOf(err))
		span.SetAttributes(telemetry.KeyErrorType.String(domain.CodeOf(err)))
		return nil, err
	}
	// a cap reached on a counter the call declares refuses it before
	// anything is sent (docs/2026-10-04-design-kernel.md §7)
	if err := calls.Allows(domain.HTTPCounters(r.endpoint)...); err != nil {
		return fail(asHTTPError(err))
	}
	secrets := newScrubber()
	// a connection's token for the actor's holder, or the call's hold
	// (docs/2026-11-10-design-connections.md §5, §6): asked at send time, never
	// recorded
	var cred *domain.ConnectionCredential
	var who domain.CallerOfRecord
	if name := connectionOf(r.pin); name != "" {
		who = domain.CallerOfRecordOf(calls.Session(), agent, site.ToolCallID)
		got, held, err := b.credential(ctx, r, who, name)
		if err != nil {
			return fail(err)
		}
		if held != nil {
			span.SetAttributes(telemetry.KeyHTTPHeld.String(held.Connection))
			calls.Hold(site, domain.ConnectionNeeded(*held))
			return nil, connectionNeeded(held)
		}
		cred = &got
		span.SetAttributes(telemetry.KeyConnection.String(cred.Connection), telemetry.KeyConnectionHolder.String(string(cred.Holder)))
	}
	target, header, err := b.resolve(ctx, r, secrets, cred)
	if err != nil {
		return fail(err)
	}
	allowed, err := m.check(ctx, target)
	if err != nil && !recorded(err) {
		return fail(err)
	}
	limit := b.limit(r)
	// the activation's and the node's bounds on calls in flight: waiting
	// is latency, not an error
	select {
	case b.slots <- struct{}{}:
		defer func() { <-b.slots }()
	case <-ctx.Done():
		return fail(timedOut("the call waited for a free slot past its deadline"))
	}
	select {
	case m.inFlight <- struct{}{}:
		defer func() { <-m.inFlight }()
	case <-ctx.Done():
		return fail(timedOut("the call waited for a free slot past its deadline"))
	}
	calls.Active()
	began := b.h.Clock.Now()
	var out sent
	if err == nil {
		out, err = b.send(ctx, r, site, target, header, allowed, limit, secrets)
	}
	calls.Active()
	took := b.h.Clock.Now().Sub(began)
	if err != nil && !recorded(err) {
		return fail(err)
	}
	if cred != nil && err == nil && out.resp.StatusCode == http.StatusUnauthorized {
		// the downstream refused the token: the next call holds again
		if xerr := m.cfg.Credentials.Expire(ctx, who, *cred); xerr != nil {
			b.h.Log.WarnContext(ctx, "arbor:http: a refused connection token was not expired", "connection", cred.Connection, "error", domain.CodeOf(xerr))
		}
	}
	res, x := b.exchange(r, site, agent, out, err, took, secrets, cred)
	if err == nil {
		res.Headers = responseHeaders(out.resp.Header, secrets)
	}
	res, stored := b.store(ctx, &x, res, out, r, secrets)
	ent := entry{Endpoint: r.endpoint, Method: r.method, Path: pathOf(r, target), MS: took.Milliseconds(), Exchange: x.Ref}
	if cred != nil {
		actedFor := cred.ActedFor
		ent.Connection, ent.Holder, ent.ActedFor = cred.Connection, string(cred.Holder), &actedFor
	}
	if err != nil {
		ent.Error = recordedError(err)
	} else {
		ent.Result = stored
	}
	raw, merr := json.Marshal(ent)
	if merr != nil {
		return fail(asHTTPError(merr))
	}
	in := int64(len(out.body))
	if rerr := calls.Record(ctx, site, raw, domain.HTTPMeter(r.endpoint, int64(len(r.body)), in)); rerr != nil {
		span.RecordError(rerr)
		return nil, rerr // conflict.turn_final among them: the bridge cuts the handler
	}
	if err != nil {
		return fail(err)
	}
	span.SetAttributes(telemetry.KeyHTTPResponseStatus.Int(res.Status), telemetry.KeyHTTPResponseBodySize.Int64(in))
	if res.Status >= 500 {
		span.SetStatus(codes.Error, strconv.Itoa(res.Status))
	}
	res.Exchange = x.Ref
	return jsonResult(res)
}

// intercepted answers a call by the session's table in the network's
// place (model.md §2.12 "Intercepts"): a stub's response (domain.HTTPStub)
// or a fault's refused connection or timeout. Nothing is sent or counted;
// the call is recorded as a real one would be, its entry marked with the
// mode, so a resumed turn returns the same and a reader tells it apart.
func (b *bound) intercepted(ctx context.Context, r request, site script.HostSite, ans script.Intercepted) (any, error) {
	agent := b.h.Calls.Agent()
	_, span := b.m.cfg.Tracer.Start(ctx, telemetry.SpanEgressRequest, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(append(b.attrs(r, site, agent), attribute.String("http.intercepted", ans.Row.Mode))...))
	defer span.End()
	ent := entry{Endpoint: r.endpoint, Method: r.method, Path: pathOf(r, nil), Intercepted: ans.Row.Mode}
	var callErr error
	var res result
	if ans.Row.Mode == domain.InterceptStub {
		s, err := domain.HTTPStubOf(ans.Value())
		if err != nil {
			return nil, asHTTPError(err)
		}
		res = result{OK: s.Status >= 200 && s.Status < 300, Status: s.Status, Headers: s.Headers, JSON: s.JSON, Text: s.Text}
		if res.Headers == nil {
			res.Headers = map[string]string{}
		}
		switch {
		case len(s.JSON) > 0:
			res.ContentType, res.Bytes = "application/json", int64(len(s.JSON))
		case s.Text != nil:
			res.ContentType, res.Bytes = "text/plain", int64(len(*s.Text))
		}
		if ct := s.Headers["Content-Type"]; ct != "" {
			res.ContentType = ct
		}
		rec := res
		ent.Result = &rec
	} else {
		f := ans.Fault()
		if f.Kind == domain.FaultTimeout {
			callErr = timedOut(orDefault(f.Message, "the call did not finish within its timeout"))
		} else {
			callErr = connectFailed(orDefault(f.Message, "the connection was refused"), nil)
		}
		ent.Error = recordedError(callErr)
		span.SetStatus(codes.Error, domain.CodeOf(callErr))
	}
	raw, err := json.Marshal(ent)
	if err != nil {
		return nil, asHTTPError(err)
	}
	if err := b.h.Calls.Record(ctx, site, raw, nil); err != nil {
		return nil, err
	}
	if callErr != nil {
		return nil, callErr
	}
	return jsonResult(res)
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// replay answers a call from the unfinished turn's record: nothing is
// sent, counted or committed. A body stored as an artifact is read back.
func (b *bound) replay(ctx context.Context, r request, site script.HostSite) (any, error) {
	agent := b.h.Calls.Agent()
	ctx, span := b.m.cfg.Tracer.Start(ctx, telemetry.SpanEgressRequest, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(append(b.attrs(r, site, agent), telemetry.KeyHTTPReplayed.String("resume"))...))
	defer span.End()
	var ent entry
	if err := json.Unmarshal(site.Recorded, &ent); err != nil {
		return nil, asHTTPError(fmt.Errorf("the record of %s does not decode: %w", r.key, err))
	}
	if ent.Error != nil {
		span.SetStatus(codes.Error, ent.Error.Code)
		return nil, fromRecord(ent.Error)
	}
	if ent.Result == nil {
		return nil, asHTTPError(errors.New("the record of " + r.key + " has no result"))
	}
	res := *ent.Result
	if res.BodyRef != "" && res.Text == nil && res.JSON == nil && textual(res.ContentType) && b.m.cfg.Artifacts != nil {
		_, data, err := b.m.cfg.Artifacts.Get(ctx, b.h.Session.ID, res.BodyRef)
		if err != nil {
			return nil, asHTTPError(fmt.Errorf("read the recorded body %s: %w", res.BodyRef, err))
		}
		res.Text, res.JSON = bodyText(res.ContentType, data)
	}
	res.Exchange, res.Replayed = ent.Exchange, true
	span.SetAttributes(telemetry.KeyHTTPResponseStatus.Int(res.Status))
	return jsonResult(res)
}

func jsonResult(res result) (any, error) {
	raw, err := json.Marshal(res)
	if err != nil {
		return nil, asHTTPError(err)
	}
	return script.JSONResult(raw), nil
}

// attrs are the span's attributes: the facets, the endpoint, the call.
func (b *bound) attrs(r request, site script.HostSite, agent domain.Agent) []attribute.KeyValue {
	f := telemetry.Facets{SessionID: b.h.Session.ID, AgentID: agent.ID, AgentParentID: agent.ParentID, DefinitionURN: agent.DefinitionURN,
		Epoch: agent.Epoch, Step: b.h.Calls.Step()}
	out := append(f.Attributes(), telemetry.KeyHTTPEndpoint.String(r.endpoint), telemetry.KeyHTTPRequestMethod.String(r.method),
		telemetry.KeyHTTPRequestBodySize.Int(len(r.body)))
	if site.ToolCallID != "" {
		out = append(out, telemetry.KeyToolCallID.String(site.ToolCallID))
	}
	if u, err := url.Parse(r.target()); err == nil && !domain.IsSecretRef(r.base) {
		out = append(out, telemetry.KeyServerAddress.String(u.Hostname()), telemetry.KeyURLPath.String(u.Path))
		if p, err := strconv.Atoi(portOf(u)); err == nil {
			out = append(out, telemetry.KeyServerPort.Int(p))
		}
	}
	return out
}

// connectionOf is the connection an endpoint's auth names, "" for none.
func connectionOf(p domain.HTTPEndpointPin) string {
	if p.Auth == nil {
		return ""
	}
	return p.Auth.Connection
}

// credential is the token of connection name for who, or the hold the
// seam answers when its holder has none: the declaration the session's
// bundle makes, asked of the seam.
func (b *bound) credential(ctx context.Context, r request, who domain.CallerOfRecord, name string) (domain.ConnectionCredential, *domain.ConnectionHold, error) {
	if b.m.cfg.Credentials == nil {
		return domain.ConnectionCredential{}, nil, credentialUnavailable(fmt.Sprintf("endpoint %s names connection %s, and this node has no connections module", r.endpoint, name), nil)
	}
	var decls map[string]domain.ConnectionDecl
	if b.h.Manifest != nil {
		var err error
		if decls, err = b.h.Manifest.Connections(); err != nil {
			return domain.ConnectionCredential{}, nil, asHTTPError(err)
		}
	}
	decl, ok := decls[name]
	if !ok {
		return domain.ConnectionCredential{}, nil, wrap(domain.New(domain.CodeHTTPEndpoint, fmt.Sprintf("endpoint %s names connection %s, which the bundle does not declare (uses.connections)", r.endpoint, name)))
	}
	cred, held, err := b.m.cfg.Credentials.For(ctx, who, name, decl)
	if err != nil {
		return domain.ConnectionCredential{}, nil, asHTTPError(err)
	}
	return cred, held, nil
}

// resolve turns a prepared call into the URL and headers it is sent with:
// the endpoint's references resolved, the credential applied (a
// connection's token, cred, when the endpoint names one), the settings'
// headers under the call's. Every resolved secret goes into secrets, which
// scrubs it from whatever is recorded or returned.
func (b *bound) resolve(ctx context.Context, r request, secrets *scrubber, cred *domain.ConnectionCredential) (*url.URL, http.Header, error) {
	res := func(field, v string) (string, error) {
		if v == "" || !domain.IsSecretRef(v) {
			return v, nil
		}
		if b.m.cfg.Secrets == nil {
			return "", credentialUnavailable(fmt.Sprintf("%s names a reference and this node resolves none", field), nil)
		}
		out, err := b.m.cfg.Secrets(ctx, domain.SecretContext{App: b.h.Session.App, Partition: b.h.Session.Partition}, v)
		if err != nil {
			return "", credentialUnavailable(fmt.Sprintf("%s does not resolve on this node (%s)", field, domain.CodeOf(err)), nil)
		}
		return out, nil
	}
	base, err := res("http."+r.endpoint+".url", r.pin.URL)
	if err != nil {
		return nil, nil, err
	}
	var raw string
	if r.absolute != "" {
		raw = r.absolute
	} else {
		raw = strings.TrimSuffix(base, "/") + r.path
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, nil, invalid("url", fmt.Sprintf("endpoint %s's URL does not parse", r.endpoint))
	}
	if r.absolute != "" {
		bu, err := url.Parse(base)
		if !matchesEndpoint(u, bu, err == nil, r.pin.Hosts) {
			return nil, nil, hostRefused(fmt.Sprintf("%s is neither endpoint %s's origin nor one of its hosts", u.Host, r.endpoint))
		}
	}
	q := url.Values{}
	for k, vs := range r.query {
		q[k] = vs
	}
	header := http.Header{}
	for k, v := range r.pin.Headers {
		rv, err := res("http."+r.endpoint+".headers."+k, v)
		if err != nil {
			return nil, nil, err
		}
		if domain.IsSecretRef(v) {
			secrets.add(rv)
		}
		header.Set(k, rv)
	}
	for k, v := range r.headers {
		header.Set(k, v)
	}
	if cred != nil {
		secrets.add(cred.Access)
		secrets.hide("Authorization", "")
		header.Set("Authorization", cred.Authorization())
	} else if a := r.pin.Auth; a != nil && a.Connection == "" {
		cred, err := res("http."+r.endpoint+".credential", r.pin.Credential)
		if err != nil {
			return nil, nil, err
		}
		if cred == "" {
			return nil, nil, credentialUnavailable(fmt.Sprintf("endpoint %s needs a credential and settings give none (http.%s.credential)", r.endpoint, r.endpoint), nil)
		}
		secrets.add(cred)
		secrets.hide(a.Header, a.Query)
		if a.Header != "" {
			header.Set(a.Header, a.Prefix+cred)
		} else {
			q.Set(a.Query, cred)
		}
	}
	u.RawQuery = q.Encode()
	if header.Get("User-Agent") == "" {
		header.Set("User-Agent", b.m.cfg.UserAgent)
	}
	if r.contentType != "" && header.Get("Content-Type") == "" {
		header.Set("Content-Type", r.contentType)
	}
	return u, header, nil
}

// matchesEndpoint says an absolute URL is the endpoint's: its origin, or
// a host the endpoint declares.
func matchesEndpoint(u, base *url.URL, baseOK bool, hosts []string) bool {
	if baseOK && strings.EqualFold(u.Scheme, base.Scheme) && strings.EqualFold(u.Host, base.Host) {
		return true
	}
	for _, h := range hosts {
		if domain.MatchHTTPHost(h, u.Hostname()) && (u.Port() == "" || u.Port() == "443") && u.Scheme == "https" {
			return true
		}
	}
	return false
}

// limit is the most response body the call reads: the node's, lowered by
// the call's maxBytes and by what a cap on bytes in still allows.
func (b *bound) limit(r request) int64 {
	limit := b.m.cfg.MaxResponseBytes
	if r.maxBytes > 0 {
		limit = min(limit, r.maxBytes)
	}
	for _, c := range []string{domain.CounterHTTPBytesIn, domain.CounterHTTPBytesIn + "." + r.endpoint} {
		if h, ok := b.h.Calls.Headroom(c); ok {
			limit = min(limit, h)
		}
	}
	return limit
}

// send puts the call on the wire under its deadline, following
// same-origin redirects only, and reads the body up to limit.
func (b *bound) send(ctx context.Context, r request, site script.HostSite, u *url.URL, header http.Header, allowed bool, limit int64, secrets *scrubber) (sent, error) {
	m := b.m
	ctx, cancel := m.cfg.WithTimeout(ctx, m.timeoutFor(r.timeout, r.pin))
	defer cancel()
	var body io.Reader
	if len(r.body) > 0 {
		body = bytes.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, u.String(), body)
	if err != nil {
		return sent{}, invalid("url", "the request does not build: "+secrets.scrub(err.Error()))
	}
	req.Header = header
	if r.pin.Idempotency != "" && unsafeMethod(r.method) && req.Header.Get(r.pin.Idempotency) == "" {
		sum := sha256.Sum256([]byte(b.h.Calls.CallID(site)))
		req.Header.Set(r.pin.Idempotency, hex.EncodeToString(sum[:16]))
	}
	// the trace context always; baggage only to a target the operator
	// allowed (docs/2026-10-10-design-http.md §8 Q11)
	propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(req.Header))
	if allowed {
		propagation.Baggage{}.Inject(ctx, propagation.HeaderCarrier(req.Header))
	} else {
		req = req.WithContext(baggage.ContextWithoutBaggage(ctx))
	}
	out := sent{reqURL: u, reqHeader: req.Header.Clone()}
	client := *m.client
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) > MaxRedirects {
			return http.ErrUseLastResponse
		}
		first := via[0].URL
		if !strings.EqualFold(next.URL.Scheme, first.Scheme) || !strings.EqualFold(next.URL.Host, first.Host) {
			return hostRefused(fmt.Sprintf("a redirect to %s leaves the endpoint's origin %s", next.URL.Host, first.Host))
		}
		if _, err := m.check(next.Context(), next.URL); err != nil {
			return err
		}
		hop := domain.HTTPHop{Location: secrets.url(next.URL)}
		if next.Response != nil {
			hop.Status = next.Response.StatusCode
		}
		out.hops = append(out.hops, hop)
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return out, transportError(ctx, err, secrets)
	}
	defer resp.Body.Close()
	out.resp = resp
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return out, transportError(ctx, err, secrets)
	}
	if int64(len(data)) > limit {
		return out, tooLarge(fmt.Sprintf("the response is over %d bytes (the call's limit; caps and maxBytes lower it)", limit))
	}
	out.body = data
	return out, nil
}

// transportError is the transport's failure as a call's: the deadline, or
// a failure to connect. The message never carries the URL (a credential
// may ride in it) and is scrubbed of secrets.
func transportError(ctx context.Context, err error, secrets *scrubber) error {
	var h httpError
	if errors.As(err, &h) {
		return h // the guard's, on a redirect
	}
	var refused *egress.Refused
	if errors.As(err, &refused) {
		return hostRefused(refused.Reason) // the dialer's, at connect time
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.Canceled) {
		return timedOut("the call did not finish within its timeout")
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return connectFailed(secrets.scrub(err.Error()), nil)
}

func unsafeMethod(m string) bool { return m == "POST" || m == "PUT" || m == "PATCH" || m == "DELETE" }

// pathOf is the path a record and the console show, never the query: the
// call's own path under its endpoint ("/invoices/42"), or an absolute
// URL's host and path.
func pathOf(r request, u *url.URL) string {
	if r.absolute == "" {
		return r.path
	}
	if u != nil {
		return u.Host + u.Path
	}
	return r.absolute
}

// exchange builds the call's result and its exchange record from what the
// transport did.
func (b *bound) exchange(r request, site script.HostSite, agent domain.Agent, out sent, err error, took time.Duration, secrets *scrubber, cred *domain.ConnectionCredential) (result, domain.HTTPExchange) {
	x := domain.HTTPExchange{V: domain.HTTPExchangeVersion, At: b.h.Clock.Now().Add(-took), SessionID: b.h.Session.ID, AgentID: agent.ID,
		DefinitionURN: agent.DefinitionURN, Epoch: agent.Epoch, Step: b.h.Calls.Step(), ToolCallID: site.ToolCallID,
		Endpoint: r.endpoint, Key: r.key, N: site.N, Redirects: out.hops, LatencyMS: took.Milliseconds(), ActedFor: b.h.Calls.ActedFor()}
	if cred != nil {
		// whom the token acts for downstream: the participant whose it
		// is, no one for the app's or a partition's
		x.Connection, x.Holder, x.ActedFor = cred.Connection, cred.Holder, cred.ActedFor
	}
	x.Request = domain.HTTPMessage{Method: r.method, ContentType: r.contentType, Bytes: int64(len(r.body))}
	if out.reqURL != nil {
		x.Request.URL = secrets.url(out.reqURL)
		x.Request.Headers = redactHeaders(out.reqHeader, secrets)
	}
	if err != nil {
		x.Error = recordedError(err)
	}
	var res result
	if out.resp != nil {
		ct := out.resp.Header.Get("Content-Type")
		res = result{OK: out.resp.StatusCode >= 200 && out.resp.StatusCode < 300, Status: out.resp.StatusCode, ContentType: ct, Bytes: int64(len(out.body))}
		x.Response = &domain.HTTPMessage{Status: out.resp.StatusCode, Headers: responseHeaders(out.resp.Header, secrets), ContentType: ct, Bytes: int64(len(out.body))}
	}
	return res, x
}

// store writes the bodies too large to inline (or binary) and the
// exchange as artifacts of the session, before anything is committed (a
// crash between leaves an orphan, never a record pointing at nothing),
// and fills in res: the whole textual body for the script, the record's
// copy of it with the body inline only up to InlineBytes: both returned.
func (b *bound) store(ctx context.Context, x *domain.HTTPExchange, res result, out sent, r request, secrets *scrubber) (result, *result) {
	arts, sid := b.m.cfg.Artifacts, b.h.Session.ID
	put := func(mimeType string, data []byte) string {
		if arts == nil || len(data) == 0 {
			return ""
		}
		art, err := arts.Put(ctx, sid, mimeType, data, Name, b.h.Clock.Now())
		if err != nil {
			b.h.Log.WarnContext(ctx, "arbor:http: the body is not stored", "error", err)
			return ""
		}
		return art.Ref
	}
	// the request's body, as recorded
	if len(r.body) > 0 {
		reqBody := secrets.scrubBytes(r.body)
		if textual(r.contentType) && len(reqBody) <= InlineBytes && utf8.Valid(reqBody) {
			x.Request.Body = string(reqBody)
		} else {
			x.Request.BodyRef = put(orOctets(r.contentType), reqBody)
		}
	}
	rec := res
	if out.resp != nil && len(out.body) > 0 {
		body := secrets.scrubBytes(out.body)
		isText := textual(res.ContentType) && utf8.Valid(body)
		if isText {
			res.Text, res.JSON = bodyText(res.ContentType, body)
		}
		if isText && len(body) <= InlineBytes {
			rec.Text, rec.JSON = res.Text, res.JSON
			x.Response.Body = string(body)
		} else {
			ref := put(orOctets(res.ContentType), body)
			res.BodyRef, rec.BodyRef, x.Response.BodyRef = ref, ref, ref
		}
	}
	if arts != nil {
		raw, err := json.Marshal(x)
		if err == nil {
			if art, err := arts.Put(ctx, sid, domain.HTTPExchangeMIME, raw, Name, b.h.Clock.Now()); err == nil {
				x.Ref = art.Ref
			} else {
				b.h.Log.WarnContext(ctx, "arbor:http: the exchange is not stored", "error", err)
			}
		}
	}
	rec.Exchange = x.Ref
	return res, &rec
}

func orOctets(ct string) string {
	if ct == "" {
		return "application/octet-stream"
	}
	return ct
}

// textual says a body of this content type is text the script reads as a
// string (or parsed JSON).
func textual(ct string) bool {
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		mt = strings.ToLower(strings.TrimSpace(ct))
	}
	switch {
	case strings.HasPrefix(mt, "text/"), mt == "application/json", strings.HasSuffix(mt, "+json"), mt == "application/xml",
		strings.HasSuffix(mt, "+xml"), mt == "application/javascript", mt == "application/x-www-form-urlencoded", mt == "application/x-ndjson":
		return true
	}
	return false
}

func isJSON(ct string) bool {
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	return mt == "application/json" || strings.HasSuffix(mt, "+json")
}

// bodyText is a textual body as the script reads it: parsed when it is
// JSON (and valid), else the text.
func bodyText(ct string, body []byte) (*string, json.RawMessage) {
	if isJSON(ct) && json.Valid(body) {
		return nil, append(json.RawMessage(nil), body...)
	}
	s := string(body)
	return &s, nil
}

// responseHeaders are a response's headers as recorded and returned:
// lower-cased, multiple values joined, Set-Cookie and credential-looking
// ones redacted, secrets scrubbed.
func responseHeaders(h http.Header, secrets *scrubber) map[string]string {
	out := redactHeaders(h, secrets)
	lower := make(map[string]string, len(out))
	for k, v := range out {
		lower[strings.ToLower(k)] = v
	}
	return lower
}

// redactHeaders shows headers without a credential: the endpoint's
// credential header, any whose name looks like one, Cookie and Set-Cookie
// are Redacted; every other value is scrubbed of secrets.
func redactHeaders(h http.Header, secrets *scrubber) map[string]string {
	if len(h) == 0 {
		return nil
	}
	out := make(map[string]string, len(h))
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := strings.Join(h.Values(k), ", ")
		lk := strings.ToLower(k)
		if lk == "cookie" || lk == "set-cookie" || domain.LooksLikeCredentialHeader(k) || secrets.hidden(k) {
			v = domain.Redacted
		}
		out[k] = secrets.scrub(v)
	}
	return out
}
