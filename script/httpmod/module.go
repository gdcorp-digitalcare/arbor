package httpmod

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/grafana/sobek"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
)

// The surface (docs/2026-10-10-design-http.md §1):
//
//	import { endpoint, request, isHttpError } from 'arbor:http';
//	const billing = endpoint('billing');       // sync; throws when the bundle declares no "billing"
//	const res = await billing.get('/invoices/42', { query: { expand: 'lines' } });
//	await request({ endpoint: 'news', method: 'GET', url: 'https://www.nytimes.com/x.html' });
//
// endpoint(name) has get, head, delete, options, post, put and patch, each
// (path, init?) → Promise<HttpResponse>. A non-2xx status is an answer
// (ok false), never an error; an HttpError rejects for the rest.

// methodsOf are an endpoint object's functions and the methods they send.
var methodsOf = map[string]string{"get": "GET", "head": "HEAD", "delete": "DELETE", "options": "OPTIONS", "post": "POST", "put": "PUT", "patch": "PATCH"}

// httpInit is a call's options (HttpInit), as JSON gives them; the body
// is read apart (a Uint8Array does not survive JSON.stringify).
type httpInit struct {
	Query    map[string]json.RawMessage `json:"query"`
	Headers  map[string]json.RawMessage `json:"headers"`
	JSON     json.RawMessage            `json:"json"`
	Timeout  *domain.Duration           `json:"timeout"`
	MaxBytes *int64                     `json:"maxBytes"`
	// HttpRequest's own
	Endpoint string `json:"endpoint"`
	Method   string `json:"method"`
	Path     string `json:"path"`
	URL      string `json:"url"`

	body    []byte
	hasBody bool
	binary  bool
}

// Build is the module's script.HostModule: its exports for one VM (one
// activation, or the build evaluating the bundle).
func (m *Module) Build(h *script.ModuleHost) (map[string]any, error) {
	vm := h.VM
	b := &bound{m: m, h: h, slots: make(chan struct{}, MaxInFlightPerActivation)}
	if h.Session != nil {
		b.pins = domain.ParamsOf(*h.Session).HTTP
	}
	return map[string]any{
		"endpoint": func(call sobek.FunctionCall) sobek.Value {
			name := call.Argument(0).String()
			if _, err := b.pin(name); err != nil && h.Session != nil {
				panic(script.ErrorValue(vm, err))
			}
			ep := vm.NewObject()
			for fn, method := range methodsOf {
				_ = ep.Set(fn, func(c sobek.FunctionCall) sobek.Value {
					in, err := b.initOf(c.Argument(1))
					if err != nil {
						return vm.ToValue(script.Rejected(vm, err))
					}
					in.Endpoint, in.Method, in.Path = name, method, c.Argument(0).String()
					if sobek.IsUndefined(c.Argument(0)) {
						in.Path = ""
					}
					return vm.ToValue(b.call(in))
				})
			}
			_ = ep.Set("name", name)
			return ep
		},
		"request": func(call sobek.FunctionCall) sobek.Value {
			in, err := b.initOf(call.Argument(0))
			if err != nil {
				return vm.ToValue(script.Rejected(vm, err))
			}
			if in.Method == "" {
				in.Method = "GET"
			}
			return vm.ToValue(b.call(in))
		},
		"isHttpError": func(call sobek.FunctionCall) sobek.Value {
			obj, ok := call.Argument(0).(*sobek.Object)
			if !ok {
				return vm.ToValue(false)
			}
			mark := obj.Get(httpErrorMark)
			return vm.ToValue(mark != nil && mark.ToBoolean())
		},
	}, nil
}

// bound is the module bound to one VM.
type bound struct {
	m     *Module
	h     *script.ModuleHost
	pins  map[string]domain.HTTPEndpointPin
	slots chan struct{} // this activation's calls in flight
}

// pin is the named endpoint as the session pinned it, which the bundle
// must also declare.
func (b *bound) pin(name string) (domain.HTTPEndpointPin, error) {
	if b.h.Manifest != nil {
		if _, ok := b.h.Manifest.HTTP[name]; !ok {
			return domain.HTTPEndpointPin{}, noEndpoint(name)
		}
	}
	p, ok := b.pins[name]
	if !ok {
		return domain.HTTPEndpointPin{}, noEndpoint(name)
	}
	return p, nil
}

// initOf reads HttpInit (or HttpRequest) off a JS value.
func (b *bound) initOf(v sobek.Value) (httpInit, error) {
	var in httpInit
	if v == nil || sobek.IsUndefined(v) || sobek.IsNull(v) {
		return in, nil
	}
	vm := b.h.VM
	obj, ok := v.(*sobek.Object)
	if !ok {
		return in, invalid("init", "the options are an object")
	}
	jsonObj := vm.Get("JSON").ToObject(vm)
	stringify, _ := sobek.AssertFunction(jsonObj.Get("stringify"))
	s, err := stringify(jsonObj, obj)
	if err != nil {
		return in, invalid("init", "the options do not serialize: "+err.Error())
	}
	if err := json.Unmarshal([]byte(s.String()), &in); err != nil {
		return in, invalid("init", "the options are not what a call takes: "+err.Error())
	}
	if j := obj.Get("json"); j == nil || sobek.IsUndefined(j) {
		in.JSON = nil
	}
	if body := obj.Get("body"); body != nil && !sobek.IsUndefined(body) && !sobek.IsNull(body) {
		switch x := body.Export().(type) {
		case string:
			in.body, in.hasBody = []byte(x), true
		case []byte:
			in.body, in.hasBody, in.binary = append([]byte(nil), x...), true, true
		default:
			return in, invalid("body", "a body is a string or a Uint8Array; send an object as json")
		}
	}
	return in, nil
}

// request is one call made ready on the VM's goroutine: everything the
// script gave checked, the key computed, nothing resolved or sent.
type request struct {
	endpoint string
	pin      domain.HTTPEndpointPin
	method   string
	// base is the endpoint's URL as pinned (a reference stays one); path
	// the call's path, or absolute its absolute URL.
	base, path, absolute string
	query                url.Values
	headers              map[string]string
	body                 []byte
	contentType          string
	timeout              time.Duration
	maxBytes             int64
	key                  string
}

// prepare checks a call and computes its key.
func (b *bound) prepare(in httpInit) (request, error) {
	pin, err := b.pin(in.Endpoint)
	if err != nil {
		return request{}, err
	}
	r := request{endpoint: in.Endpoint, pin: pin, method: strings.ToUpper(in.Method), base: pin.URL, headers: map[string]string{}}
	if !contains(domain.HTTPMethods(), r.method) {
		return request{}, invalid("method", fmt.Sprintf("%q is not a method (%s)", in.Method, strings.Join(domain.HTTPMethods(), ", ")))
	}
	if !pin.Allows(r.method) {
		return request{}, invalid("method", fmt.Sprintf("endpoint %s does not allow %s (it allows %s)", in.Endpoint, r.method, strings.Join(pin.Methods, ", ")))
	}
	r.query = url.Values{}
	switch {
	case in.URL != "" && in.Path != "":
		return request{}, invalid("url", "give a path or a url, not both")
	case in.URL != "":
		u, err := url.Parse(in.URL)
		if err != nil || !u.IsAbs() || u.Host == "" || u.User != nil {
			return request{}, invalid("url", fmt.Sprintf("%q is not an absolute URL a call may name", in.URL))
		}
		for k, vs := range u.Query() {
			r.query[k] = vs
		}
		u.RawQuery, u.Fragment = "", ""
		r.absolute = u.String()
	default:
		if pin.URL == "" {
			return request{}, invalid("path", fmt.Sprintf("endpoint %s has no URL: settings give it (http.%s.url)", in.Endpoint, in.Endpoint))
		}
		p, err := confinedPath(in.Path)
		if err != nil {
			return request{}, err
		}
		r.path = p
	}
	for k, raw := range in.Query {
		vals, err := queryValues(raw)
		if err != nil {
			return request{}, invalid("query."+k, err.Error())
		}
		r.query[k] = append(r.query[k], vals...)
	}
	if a := pin.Auth; a != nil && a.Query != "" && r.query.Has(a.Query) {
		return request{}, invalid("query."+a.Query, "the endpoint's credential rides in "+a.Query+"; a call does not set it")
	}
	for k, raw := range in.Headers {
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			return request{}, invalid("headers."+k, "a header value is a string")
		}
		if h := pin.Auth.CredentialHeader(); domain.RefusedHTTPHeader(k) || (h != "" && strings.EqualFold(k, h)) {
			return request{}, invalid("headers."+k, fmt.Sprintf("a call may not set %s", k))
		}
		if !validHeader(k, v) {
			return request{}, invalid("headers."+k, fmt.Sprintf("%q is not a header a call may send", k))
		}
		r.headers[k] = v
	}
	switch {
	case in.JSON != nil && in.hasBody:
		return request{}, invalid("body", "give json or body, not both")
	case in.JSON != nil:
		r.body, r.contentType = in.JSON, "application/json"
	case in.hasBody && in.binary:
		r.body, r.contentType = in.body, "application/octet-stream"
	case in.hasBody:
		r.body, r.contentType = in.body, "text/plain; charset=utf-8"
	}
	if int64(len(r.body)) > b.m.cfg.MaxRequestBytes {
		return request{}, invalid("body", fmt.Sprintf("the body is %d bytes; a call sends at most %d", len(r.body), b.m.cfg.MaxRequestBytes))
	}
	if (r.method == "GET" || r.method == "HEAD") && len(r.body) > 0 {
		return request{}, invalid("body", r.method+" carries no body")
	}
	if in.Timeout != nil {
		if in.Timeout.D() <= 0 {
			return request{}, invalid("timeout", "a timeout is a positive duration")
		}
		r.timeout = in.Timeout.D()
	}
	if in.MaxBytes != nil {
		if *in.MaxBytes <= 0 {
			return request{}, invalid("maxBytes", "maxBytes is a positive number of bytes")
		}
		r.maxBytes = *in.MaxBytes
	}
	r.key = domain.HTTPKey(r.method, r.canonical(r.target()), r.body)
	return r, nil
}

// host is the host the call goes to, as written: an absolute URL's, else
// the endpoint's base URL's; "" when the base is a credential reference,
// which is not resolved before the call is sent (a row names such an
// endpoint's calls only by an absolute URL's host).
func (r request) host() string {
	if r.absolute == "" && domain.IsSecretRef(r.base) {
		return ""
	}
	u, err := url.Parse(r.target())
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// target is the call's URL before the endpoint's reference resolves: the
// absolute URL, or the base and the path.
func (r request) target() string {
	if r.absolute != "" {
		return r.absolute
	}
	return strings.TrimSuffix(r.base, "/") + r.path
}

// canonical is u with the query sorted (url.Values.Encode); the
// credential never rides in it (a call may not set it, and it is added at
// send).
func (r request) canonical(u string) string {
	if q := r.query.Encode(); q != "" {
		return u + "?" + q
	}
	return u
}

// confinedPath is a call's path made safe to join to the endpoint's URL:
// it stays under the endpoint's origin and path, so a scheme, a "//", a
// ".." segment, a query or a fragment is refused.
func confinedPath(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if strings.Contains(p, "://") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "?#\\") {
		return "", invalid("path", fmt.Sprintf("%q: a path stays under its endpoint (no scheme, no //, no ? or #: give the query as query)", p))
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	decoded, err := url.PathUnescape(p)
	if err != nil {
		return "", invalid("path", fmt.Sprintf("%q is not a path: %v", p, err))
	}
	for _, seg := range strings.Split(decoded, "/") {
		if seg == ".." || seg == "." {
			return "", invalid("path", fmt.Sprintf("%q: a path stays under its endpoint (no . or .. segments)", p))
		}
	}
	return p, nil
}

// queryValues reads one query value: a string, number or boolean, or a
// list of them.
func queryValues(raw json.RawMessage) ([]string, error) {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		var out []string
		for _, x := range list {
			v, err := queryScalar(x)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	}
	v, err := queryScalar(raw)
	if err != nil {
		return nil, err
	}
	return []string{v}, nil
}

func queryScalar(raw json.RawMessage) (string, error) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String(), nil
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return strconv.FormatBool(b), nil
	}
	return "", fmt.Errorf("a query value is a string, number or boolean, or a list of them")
}

func validHeader(k, v string) bool {
	if k == "" || strings.ContainsAny(v, "\r\n\x00") {
		return false
	}
	for _, c := range k {
		if c <= ' ' || c >= 0x7f || strings.ContainsRune("()<>@,;:\\\"/[]?={}", c) {
			return false
		}
	}
	return true
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func quote(s string) string { return strconv.Quote(s) }

// call makes one call: prepared and numbered on the VM's goroutine,
// replayed from the record or sent off it.
func (b *bound) call(in httpInit) *sobek.Promise {
	vm, calls := b.h.VM, b.h.Calls
	if calls == nil || b.h.Session == nil {
		return script.Rejected(vm, wrap(domain.Unavailable("arbor:http calls run inside a hook or a tool handler, not while the bundle loads", nil)))
	}
	r, err := b.prepare(in)
	if err != nil {
		return script.Rejected(vm, err)
	}
	site := calls.Site(Name, r.key)
	// the session's table answers a call to a host it names (model.md
	// §2.12 "Intercepts"), decided here, in call order. A fork's new call
	// runs live unless a row names its host: recorded (an answer from the
	// origin's host entries) is not built.
	if site.Recorded == nil {
		if host := r.host(); host != "" {
			if ans, ok := calls.Intercept(domain.CutHTTP, host, ""); ok {
				return b.h.Async(func(ctx context.Context) (any, error) { return b.intercepted(ctx, r, site, ans) })
			}
		}
	}
	return b.h.Async(func(ctx context.Context) (any, error) {
		if site.Recorded != nil {
			return b.replay(ctx, r, site)
		}
		return b.live(ctx, r, site)
	})
}
