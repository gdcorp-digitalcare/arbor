package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Outbound HTTP from actor code (docs/2026-10-10-design-http.md): the arbor:http host
// module. A bundle declares the endpoints it calls by name
// (Manifest.HTTP), never a secret; the app's settings hold the
// environment's values (AppSettings.HTTP: the URL, the credential as a
// literal or a reference, headers); a session pins the two merged
// (SessionParams.HTTP), references kept as references and resolved only at
// use. Each call is recorded: in a receive or a hook as a step entry of
// role "host" (the kernel ignores the role, docs/core-model.md "What a step
// records is the behavior's own"), in a tool handler as an http.exchange
// event on the call's handle; the request and response as made are an
// artifact of the session (HTTPExchange).

// HTTPModule is the specifier of the outbound HTTP host module.
const HTTPModule = HostModulePrefix + "http"

// Error codes a call of arbor:http fails with (docs/2026-10-10-design-http.md §1).
const (
	CodeHTTPInvalid    = "req.invalid.http"
	CodeHTTPEndpoint   = "not_found.http_endpoint"
	CodeHTTPHost       = "auth.forbidden.http_host"
	CodeHTTPCredential = "unavailable.http_credential"
	CodeHTTPTimeout    = "unavailable.http_timeout"
	CodeHTTPConnect    = "unavailable.http_connect"
	CodeHTTPTooLarge   = "conflict.http_response_too_large"
)

// Where a pinned endpoint's URL came from (HTTPEndpointPin.URLSource).
const (
	HTTPFromBundle   = "bundle"
	HTTPFromSettings = "settings"
)

// HTTPAuth is how an endpoint carries its credential: a header (with an
// optional prefix, "Bearer ") or a query parameter, the value settings
// give (HTTPEndpointSettings.Credential), never the bundle's; or a
// connection the bundle declares (uses.connections,
// docs/2026-11-10-design-connections.md §5), whose token for the calling actor's
// holder the host adds as Authorization: Bearer at send time. Exactly one
// of Header, Query and Connection.
type HTTPAuth struct {
	Header     string `json:"header,omitempty"`
	Prefix     string `json:"prefix,omitempty"`
	Query      string `json:"query,omitempty"`
	Connection string `json:"connection,omitempty"`
}

// CredentialHeader is the header the credential rides in: the declared
// one, Authorization for a connection's, "" for a query parameter's.
func (a *HTTPAuth) CredentialHeader() string {
	switch {
	case a == nil:
		return ""
	case a.Connection != "":
		return "Authorization"
	}
	return a.Header
}

// HTTPEndpointDecl is one endpoint a bundle declares (bundle({ http })).
// URL may be left to settings. Hosts are further hosts an absolute URL may
// name (exact, or "*.domain"); Methods the methods it may use (absent:
// all); Idempotency the header an unsafe call carries a key in; Timeout
// the endpoint's default.
type HTTPEndpointDecl struct {
	URL         string    `json:"url,omitempty"`
	Description string    `json:"description,omitempty"`
	Auth        *HTTPAuth `json:"auth,omitempty"`
	Hosts       []string  `json:"hosts,omitempty"`
	Methods     []string  `json:"methods,omitempty"`
	Idempotency string    `json:"idempotency,omitempty"`
	Timeout     *Duration `json:"timeout,omitempty"`
}

// HTTPEndpointSettings is the environment's values for one declared
// endpoint (settings http.<name>). The URL may be a literal or a reference;
// the Credential and the header values are references only (IsSecretRef:
// "secret:<ref>", or a text carrying "${NAME}"), resolved where they are
// used (today against the node's environment, the secret plane's records
// from C3, docs/configuration-model.md §7): a literal is refused where a
// document is written (httpSettingsDetails), and one that reached a store
// before would still be redacted on every read (RedactSettings).
type HTTPEndpointSettings struct {
	URL        string            `json:"url,omitempty" arbor:"scope=env,host"`
	Credential string            `json:"credential,omitempty" arbor:"scope=env,secret"`
	Headers    map[string]string `json:"headers,omitempty" arbor:"scope=env,secret"`
	Timeout    *Duration         `json:"timeout,omitempty" arbor:""`
}

// HTTPEndpointPin is one endpoint as a session pinned it: the declaration
// merged with its settings (PinHTTP). References stay references; the
// module resolves them at use.
type HTTPEndpointPin struct {
	URL         string            `json:"url,omitempty"`
	URLSource   string            `json:"url_source,omitempty"`
	Auth        *HTTPAuth         `json:"auth,omitempty"`
	Hosts       []string          `json:"hosts,omitempty"`
	Methods     []string          `json:"methods,omitempty"`
	Idempotency string            `json:"idempotency,omitempty"`
	Timeout     *Duration         `json:"timeout,omitempty"`
	Credential  string            `json:"credential,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
}

// Allows says the pinned endpoint may be called with method.
func (p HTTPEndpointPin) Allows(method string) bool {
	return len(p.Methods) == 0 || slices.Contains(p.Methods, method)
}

// PinHTTP merges each declared endpoint with its settings: the settings'
// URL and timeout over the declaration's, the credential and headers the
// settings'. Settings for an undeclared endpoint are left out (the revision
// check warns of them). Nil when nothing is declared.
func PinHTTP(decls map[string]HTTPEndpointDecl, settings map[string]HTTPEndpointSettings) map[string]HTTPEndpointPin {
	if len(decls) == 0 {
		return nil
	}
	out := make(map[string]HTTPEndpointPin, len(decls))
	for name, d := range decls {
		p := HTTPEndpointPin{URL: d.URL, Hosts: slices.Clone(d.Hosts), Methods: slices.Clone(d.Methods), Idempotency: d.Idempotency, Timeout: d.Timeout}
		if d.URL != "" {
			p.URLSource = HTTPFromBundle
		}
		if d.Auth != nil {
			a := *d.Auth
			p.Auth = &a
		}
		if s, ok := settings[name]; ok {
			if s.URL != "" {
				p.URL, p.URLSource = s.URL, HTTPFromSettings
			}
			if s.Timeout != nil {
				p.Timeout = s.Timeout
			}
			p.Credential = s.Credential
			if len(s.Headers) > 0 {
				p.Headers = make(map[string]string, len(s.Headers))
				for k, v := range s.Headers {
					p.Headers[k] = v
				}
			}
		}
		out[name] = p
	}
	return out
}

// ---- validation -----------------------------------------------------------------

var httpEndpointNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// headerTokenRE is an HTTP header name (RFC 9110 token).
var headerTokenRE = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

// httpMethods are the methods an endpoint may allow.
var httpMethods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}

// HTTPMethods lists the methods arbor:http knows.
func HTTPMethods() []string { return slices.Clone(httpMethods) }

// refusedHTTPHeaders are the headers neither a caller nor settings may
// set: the transport's own, and Cookie (a session is not a browser).
var refusedHTTPHeaders = []string{"host", "content-length", "connection", "transfer-encoding", "cookie"}

// RefusedHTTPHeader reports whether name is a header no caller may set
// (case-insensitive).
func RefusedHTTPHeader(name string) bool {
	return slices.Contains(refusedHTTPHeaders, strings.ToLower(name))
}

// ValidHTTPEndpointName reports whether name may name an endpoint.
func ValidHTTPEndpointName(name string) bool { return httpEndpointNameRE.MatchString(name) }

// IsLoopbackHost reports whether host (no port) is a literal loopback:
// localhost, 127.0.0.0/8 or ::1.
func IsLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// httpURLDetail checks an endpoint's base URL: https, or http to a literal
// loopback (development; the node's address guard still refuses it unless
// the operator allows it); a host; no user info, query or fragment.
func httpURLDetail(field, raw string) *Detail {
	u, err := url.Parse(raw)
	bad := func(msg string) *Detail { d := FieldDetail(field, "format.url", msg); return &d }
	switch {
	case err != nil:
		return bad(fmt.Sprintf("%q is not a URL: %v", raw, err))
	case u.Scheme != "https" && !(u.Scheme == "http" && IsLoopbackHost(u.Hostname())):
		return bad(fmt.Sprintf("%q: an endpoint is https:// (http:// only to a literal loopback, for development)", raw))
	case u.Hostname() == "":
		return bad(fmt.Sprintf("%q has no host", raw))
	case u.User != nil:
		return bad(fmt.Sprintf("%q carries user info; the credential belongs in settings", raw))
	case u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(raw, "?"):
		return bad(fmt.Sprintf("%q has a query or a fragment; a call gives its query", raw))
	}
	return nil
}

// ValidHTTPHostPattern reports whether p is an exact host name or
// "*.domain".
func ValidHTTPHostPattern(p string) bool {
	rest := strings.TrimPrefix(p, "*.")
	if rest == "" || strings.ContainsAny(rest, "*/:@ ?#") {
		return false
	}
	return hostNameRE.MatchString(rest)
}

var hostNameRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)

// MatchHTTPHost reports whether host matches pattern: equal (ignoring
// case), or a subdomain of a "*.domain" pattern (not the domain itself).
func MatchHTTPHost(pattern, host string) bool {
	pattern, host = strings.ToLower(pattern), strings.ToLower(host)
	if d, ok := strings.CutPrefix(pattern, "*."); ok {
		return strings.HasSuffix(host, "."+d)
	}
	return pattern == host
}

// httpDeclDetails checks the endpoints a manifest declares.
func httpDeclDetails(decls map[string]HTTPEndpointDecl) []Detail {
	var details []Detail
	for _, name := range sortedKeys(decls) {
		d := decls[name]
		f := "http." + name
		if !ValidHTTPEndpointName(name) {
			details = append(details, FieldDetail(f, "format.name", "an endpoint name is a lower-case letter, then up to 31 of a-z, 0-9 or _"))
		}
		if d.URL != "" {
			if dt := httpURLDetail(f+".url", d.URL); dt != nil {
				details = append(details, *dt)
			}
		}
		details = append(details, httpAuthDetails(f+".auth", d.Auth)...)
		for i, h := range d.Hosts {
			if !ValidHTTPHostPattern(h) {
				details = append(details, FieldDetail(fmt.Sprintf("%s.hosts[%d]", f, i), "format.host", fmt.Sprintf("%q is not a host name or *.domain", h)))
			}
		}
		for i, m := range d.Methods {
			if !slices.Contains(httpMethods, m) {
				details = append(details, FieldDetail(fmt.Sprintf("%s.methods[%d]", f, i), "enum", fmt.Sprintf("%q is not one of %s", m, strings.Join(httpMethods, ", "))))
			}
		}
		if d.Idempotency != "" && (!headerTokenRE.MatchString(d.Idempotency) || RefusedHTTPHeader(d.Idempotency)) {
			details = append(details, FieldDetail(f+".idempotency", "format.header", fmt.Sprintf("%q is not a header a call may carry", d.Idempotency)))
		}
		if d.Timeout != nil && d.Timeout.D() <= 0 {
			details = append(details, FieldDetail(f+".timeout", "range", "a timeout is a positive duration"))
		}
	}
	return details
}

func httpAuthDetails(f string, a *HTTPAuth) []Detail {
	if a == nil {
		return nil
	}
	switch {
	case a.Connection != "" && (a.Header != "" || a.Query != "" || a.Prefix != ""):
		return []Detail{FieldDetail(f, "one_of", "auth is { connection } alone: the connection's token rides as Authorization: Bearer")}
	case a.Connection != "" && !ValidConnectionName(a.Connection):
		return []Detail{FieldDetail(f+".connection", "format", fmt.Sprintf("%q is not a connection's name", a.Connection))}
	case a.Connection != "":
		return nil
	case (a.Header == "") == (a.Query == ""):
		return []Detail{FieldDetail(f, "one_of", "auth is { header, prefix? } or { query }, or { connection }")}
	case a.Header != "" && (!headerTokenRE.MatchString(a.Header) || RefusedHTTPHeader(a.Header)):
		return []Detail{FieldDetail(f+".header", "format.header", fmt.Sprintf("%q is not a header a credential may ride in", a.Header))}
	case a.Query != "" && a.Prefix != "":
		return []Detail{FieldDetail(f+".prefix", "forbidden", "a prefix goes with a header")}
	case a.Query != "" && strings.ContainsAny(a.Query, "&=?# "):
		return []Detail{FieldDetail(f+".query", "format", fmt.Sprintf("%q is not a query parameter name", a.Query))}
	}
	return nil
}

// httpSettingsDetails checks the shape of settings' http block; which
// endpoints the bundle declares is the revision check's.
func httpSettingsDetails(settings map[string]HTTPEndpointSettings) []Detail {
	var details []Detail
	for _, name := range sortedKeys(settings) {
		s := settings[name]
		f := "http." + name
		if !ValidHTTPEndpointName(name) {
			details = append(details, FieldDetail(f, "format.name", "an endpoint name is a lower-case letter, then up to 31 of a-z, 0-9 or _"))
		}
		if s.URL != "" && !IsSecretRef(s.URL) {
			if dt := httpURLDetail(f+".url", s.URL); dt != nil {
				details = append(details, *dt)
			}
		}
		if s.Credential != "" && !IsSecretRef(s.Credential) {
			details = append(details, FieldDetail(f+".credential", "format.secret_ref",
				`an endpoint's credential is a reference, "secret:<ref>" or "${NAME}", resolved where it is used: a literal credential is never stored`))
		}
		for _, k := range sortedKeys(s.Headers) {
			if !headerTokenRE.MatchString(k) || RefusedHTTPHeader(k) {
				details = append(details, FieldDetail(f+".headers."+k, "format.header", fmt.Sprintf("%q is not a header settings may set", k)))
			} else if v := s.Headers[k]; v != "" && !IsSecretRef(v) {
				details = append(details, FieldDetail(f+".headers."+k, "format.secret_ref",
					`a header's value is a reference, "secret:<ref>" or a text carrying "${NAME}", resolved where it is used: a literal is never stored`))
			}
		}
		if s.Timeout != nil && s.Timeout.D() <= 0 {
			details = append(details, FieldDetail(f+".timeout", "range", "a timeout is a positive duration"))
		}
	}
	return details
}

// ---- the record -----------------------------------------------------------------

// The counters a call adds to the step's meter (docs/2026-10-10-design-http.md §5):
// the totals, and per endpoint http_calls.<endpoint> and
// http_bytes_in.<endpoint>, which caps name like any counter.
const (
	CounterHTTPCalls    = "http_calls"
	CounterHTTPBytesOut = "http_bytes_out"
	CounterHTTPBytesIn  = "http_bytes_in"
)

// HTTPCounters is what a call to endpoint declares: a refuse or stop
// threshold on any of them refuses the call before it is sent.
func HTTPCounters(endpoint string) []string {
	return []string{CounterHTTPCalls, CounterHTTPBytesOut, CounterHTTPBytesIn, CounterHTTPCalls + "." + endpoint, CounterHTTPBytesIn + "." + endpoint}
}

// HTTPMeter is what one call to endpoint adds: one call, the bytes sent and
// received.
func HTTPMeter(endpoint string, out, in int64) Meter {
	return Meter{CounterHTTPCalls: 1, CounterHTTPBytesOut: out, CounterHTTPBytesIn: in,
		CounterHTTPCalls + "." + endpoint: 1, CounterHTTPBytesIn + "." + endpoint: in}
}

// HTTPKey is a call's identity for replay: the method, the canonical URL
// (credential parameters removed, query sorted) and the SHA-256 of the
// request body.
func HTTPKey(method, canonicalURL string, body []byte) string {
	sum := sha256.Sum256(body)
	return method + " " + canonicalURL + " b=" + hex.EncodeToString(sum[:])
}

// HTTPExchangeVersion is HTTPExchange.V.
const HTTPExchangeVersion = 1

// HTTPExchangeMIME is the media type of a stored HTTP exchange artifact.
const HTTPExchangeMIME = "application/vnd.arbor.http-exchange+json"

// HTTPExchange is one outbound call as made: the request sent and the
// response (or the failure), redacted, stored as an artifact of the
// session. Bodies up to the inline limit are carried as text; anything
// larger, or binary, is an artifact of its own (BodyRef).
type HTTPExchange struct {
	V             int       `json:"v"`
	Ref           string    `json:"ref,omitempty"` // the artifact's, once stored
	At            time.Time `json:"at"`
	SessionID     string    `json:"session_id"`
	AgentID       string    `json:"agent_id"`
	DefinitionURN string    `json:"definition_urn"`
	Epoch         int64     `json:"epoch"`
	Step          int       `json:"step"`
	// ToolCallID is the tool call the request was made in; "" outside a
	// tool handler.
	ToolCallID string         `json:"tool_call_id,omitempty"`
	Endpoint   string         `json:"endpoint"`
	Key        string         `json:"key"`
	N          int            `json:"n"`
	Request    HTTPMessage    `json:"request"`
	Response   *HTTPMessage   `json:"response,omitempty"`
	Redirects  []HTTPHop      `json:"redirects,omitempty"`
	LatencyMS  int64          `json:"latency_ms"`
	Error      *ExchangeError `json:"error,omitempty"`
	// ActedFor is the subject of the participant the calling actor acts
	// for (docs/2026-11-10-design-connections.md §1); empty for the app. A
	// credentialed call's (an endpoint naming a connection) is whom its
	// token acts for: the participant whose it is, empty for the app's or
	// a partition's (Holder says whose).
	ActedFor string `json:"acted_for,omitempty"`
	// Connection and Holder are a credentialed call's: the connection and
	// whose token it carried. Never the token.
	Connection string           `json:"connection,omitempty"`
	Holder     ConnectionHolder `json:"holder,omitempty"`
	// Redacted is what the record hides, by path (request.url,
	// request.headers.<name>, request.body, the response's likewise):
	// every value holding Redacted. Derived on read (DecodeHTTPExchange),
	// never stored.
	Redacted []string `json:"redacted,omitempty"`
}

// HTTPMessage is one side of an exchange. A request has Method and URL, a
// response Status.
type HTTPMessage struct {
	Method      string            `json:"method,omitempty"`
	URL         string            `json:"url,omitempty"`
	Status      int               `json:"status,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	ContentType string            `json:"content_type,omitempty"`
	Bytes       int64             `json:"bytes"`
	Body        string            `json:"body,omitempty"`
	BodyRef     string            `json:"body_ref,omitempty"`
}

// HTTPHop is one redirect followed.
type HTTPHop struct {
	Status   int    `json:"status"`
	Location string `json:"location"`
}

// DecodeHTTPExchange reads a stored HTTP exchange back, its Ref set. An
// artifact of another type is not one: not_found.http_exchange.
func DecodeHTTPExchange(art Artifact, data []byte) (HTTPExchange, error) {
	if art.Mime != HTTPExchangeMIME {
		return HTTPExchange{}, NotFound("http_exchange", art.Ref)
	}
	var x HTTPExchange
	if err := json.Unmarshal(data, &x); err != nil {
		return HTTPExchange{}, Internal("decode http exchange", err)
	}
	x.Ref = art.Ref
	x.Redacted = redactedPaths(x)
	return x, nil
}

// redactedPaths is every path of x whose value holds Redacted, the
// request's then the response's, headers by name.
func redactedPaths(x HTTPExchange) []string {
	var out []string
	side := func(name string, m *HTTPMessage) {
		if m == nil {
			return
		}
		if strings.Contains(m.URL, Redacted) {
			out = append(out, name+".url")
		}
		for _, k := range slices.Sorted(maps.Keys(m.Headers)) {
			if strings.Contains(m.Headers[k], Redacted) {
				out = append(out, name+".headers."+k)
			}
		}
		if strings.Contains(m.Body, Redacted) {
			out = append(out, name+".body")
		}
	}
	side("request", &x.Request)
	side("response", x.Response)
	return out
}
