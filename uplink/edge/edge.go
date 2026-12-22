// Package edge is the Uplink's reference edge (docs/uplink-protocol.md,
// §13.1): the smallest correct edge of uplink/1, in Go, in one process. It
// serves the dial at every app's public host (<app>--<tenant>.<domain>),
// checks the dial's token through the function it is handed, answers hello
// with welcome, keeps the one-fleet rule, and serves callers over HTTP at
// the same hosts, framing each request down a socket of the app and its
// response back. It enforces the declared routes and every limit, retries
// as §3.3 says, sends goaway (max_age at a socket's age; deploy and 1001
// when told to, so a client is exercised), forwards a tenant's OAuth
// callback undeclared and relays only a redirect, and keeps the three
// rules of §1.1: the path is never rewritten, a body never transformed, and
// the node's authority never taken from the Host header (the edge adds
// what the caller used, for logs).
//
// It models the platform Loa's edge runs on where the protocol depends on
// it: one object per app, holding the app's sockets and an attachment per
// socket bounded at uplink.MaxAttachment; a ping answered without entering
// the object (Handled counts what does); eviction while no stream is open
// (Evict), after which stream ids restart from the wake time, never reused.
// Its time is the uplink.Clock it is handed and its ids the function it is
// handed: it reads neither the wall clock nor a random source.
package edge

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/uplink"
)

// Claims are what a dial token names: the tenant (by its slug, the host's
// second part) and the app.
type Claims struct {
	Tenant string
	App    string
}

// Verify checks a dial's bearer token, given the app and tenant of the
// host it was presented at: its claims, or false for a token that is
// invalid (401). Claims for another tenant or app than the host's are 403,
// the edge's own check.
type Verify func(ctx context.Context, token, app, tenant string) (Claims, bool)

// Options are an edge's configuration.
type Options struct {
	// Domain is the tunnel domain: an app's public host is
	// <app>--<tenant>.<Domain>.
	Domain string
	// Scheme is the public origin's scheme in welcome and in
	// x-forwarded-proto (default https).
	Scheme string
	// CallbackHost is the host of the tenants' OAuth callback,
	// <CallbackHost>/t/<tenant id>/callback (§10.1); "" serves none.
	CallbackHost string
	// Tenant maps a tenant's id (the callback path's) to its slug (the
	// hosts'); nil: the id is the slug.
	Tenant func(id string) (slug string, ok bool)
	// Verify checks the dial's token (required).
	Verify Verify
	// Limits are what welcome declares and the edge enforces (zero: the
	// document's numbers, uplink.DefaultLimits).
	Limits uplink.Limits
	// Grace is the grace of a goaway the edge sends (default 30s).
	Grace time.Duration
	// Clock is the edge's time and timers (required).
	Clock uplink.Clock
	// IDs mints the edge's socket ids and x-request-id values (required).
	IDs func() string
}

// Edge is the reference edge, an http.Handler.
type Edge struct {
	o Options

	mu      sync.Mutex
	objects map[string]*object // by host label, <app>--<tenant>
	seq     int64
}

// object is an app's object: its sockets, its wake and the stream ids it
// mints since the wake, and how many messages it handled.
type object struct {
	label, app, tenant string
	sockets            []*socket
	awake              bool
	wake               int64 // ms
	counter            int64
	last               uint64
	handled            int
}

// New is an edge; it refuses options it cannot run with.
func New(o Options) (*Edge, error) {
	switch {
	case o.Domain == "":
		return nil, errors.New("edge: a tunnel domain is required")
	case o.Verify == nil:
		return nil, errors.New("edge: a token check is required")
	case o.Clock == nil:
		return nil, errors.New("edge: a clock is required")
	case o.IDs == nil:
		return nil, errors.New("edge: an id source is required")
	}
	if o.Scheme == "" {
		o.Scheme = "https"
	}
	if o.Limits == (uplink.Limits{}) {
		o.Limits = uplink.DefaultLimits()
	}
	if o.Grace <= 0 {
		o.Grace = 30 * time.Second
	}
	if o.Grace > uplink.MaxGraceMS*time.Millisecond {
		o.Grace = uplink.MaxGraceMS * time.Millisecond
	}
	if o.Tenant == nil {
		o.Tenant = func(id string) (string, bool) { return id, id != "" }
	}
	o.Domain = strings.ToLower(strings.TrimPrefix(o.Domain, "."))
	o.CallbackHost = strings.ToLower(o.CallbackHost)
	return &Edge{o: o, objects: map[string]*object{}}, nil
}

// Limits are what the edge declares.
func (e *Edge) Limits() uplink.Limits { return e.o.Limits }

// Host is an app's public host.
func (e *Edge) Host(app, tenant string) string { return app + "--" + tenant + "." + e.o.Domain }

// ServeHTTP serves the dial and the callers at the apps' hosts, and the
// tenants' callback at the callback host.
func (e *Edge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	raw := r.RequestURI
	if raw == "" || raw[0] != '/' {
		raw = r.URL.RequestURI()
	}
	path, query, _ := strings.Cut(raw, "?")
	if e.o.CallbackHost != "" && host == e.o.CallbackHost {
		e.callback(w, r, path, query)
		return
	}
	label, ok := strings.CutSuffix(host, "."+e.o.Domain)
	app, tenant, ok2 := strings.Cut(label, "--")
	if !ok || !ok2 || app == "" || tenant == "" || strings.Contains(label, ".") || strings.Contains(tenant, "--") {
		e.refuse(w, r, http.StatusNotFound, uplink.CodeNotFoundRoute, "no app is served at this host", false)
		return
	}
	if path == uplink.DialPath {
		e.dial(w, r, label, app, tenant)
		return
	}
	e.call(w, r, call{label: label, method: r.Method, path: path, query: query})
}

// callback forwards a tenant's OAuth callback down the tunnel of the app
// its state names (§10.1).
func (e *Edge) callback(w http.ResponseWriter, r *http.Request, path, query string) {
	id, ok := strings.CutPrefix(path, "/t/")
	id, ok2 := strings.CutSuffix(id, "/callback")
	if !ok || !ok2 || id == "" || strings.Contains(id, "/") || r.Method != http.MethodGet {
		e.refuse(w, r, http.StatusNotFound, uplink.CodeNotFoundRoute, "not a tenant's callback", false)
		return
	}
	slug, ok := e.o.Tenant(id)
	if !ok {
		e.refuse(w, r, http.StatusNotFound, uplink.CodeNotFoundRoute, "no such tenant", false)
		return
	}
	q, _ := url.ParseQuery(query)
	app, _, ok := strings.Cut(q.Get("state"), ".")
	if !ok || app == "" {
		e.refuse(w, r, http.StatusNotFound, uplink.CodeNotFoundRoute, "the state names no app", false)
		return
	}
	e.call(w, r, call{label: app + "--" + slug, method: http.MethodGet, path: uplink.CallbackPath, query: query, callback: true})
}

// refuse answers in the node's envelope (§6.4).
func (e *Edge) refuse(w http.ResponseWriter, r *http.Request, status int, code, reason string, retryable bool) {
	b, _ := json.Marshal(uplink.Envelope{Code: code, Reason: reason, Details: []any{}, Retryable: retryable, TraceID: uplink.TraceID(r.Header.Get("traceparent"))})
	w.Header().Set("Content-Type", "application/json")
	if status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "1")
	}
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	w.WriteHeader(status)
	_, _ = w.Write(append(b, '\n'))
}

// objectLocked is the app's object, made on first use and woken.
func (e *Edge) objectLocked(label string) *object {
	obj := e.objects[label]
	if obj == nil {
		app, tenant, _ := strings.Cut(label, "--")
		obj = &object{label: label, app: app, tenant: tenant}
		e.objects[label] = obj
	}
	e.wakeLocked(obj)
	return obj
}

// wakeLocked is a message or a request the object handles: it wakes (a new
// stream id base) when it was asleep, and counts it.
func (e *Edge) wakeLocked(obj *object) {
	if !obj.awake {
		obj.awake, obj.wake, obj.counter, obj.last = true, e.o.Clock.Now().UnixMilli(), 0, 0
	}
	obj.handled++
}

// nextIDLocked is a stream id no socket of the object has had: the wake
// time in ms shifted left by 11 bits plus a counter since the wake (§4.2).
func (obj *object) nextIDLocked() uint64 {
	id := uint64(obj.wake)<<11 + uint64(obj.counter)
	obj.counter++
	if id <= obj.last {
		id = obj.last + 1
	}
	obj.last = id
	return id & uplink.MaxStreamID
}

// Goaway sends goaway with reason and grace to every socket (the
// reference's deploy, §2.5), then after the grace resets what is still
// open with going_away and closes with 1000.
func (e *Edge) Goaway(reason string, grace time.Duration) {
	for _, s := range e.allSockets() {
		e.goaway(s, reason, grace)
	}
}

// Close1001 closes every socket with 1001, the edge going away without a
// goaway (§5.1).
func (e *Edge) Close1001() {
	for _, s := range e.allSockets() {
		s.closeWith(uplink.CloseGoingAway, "the edge is going away")
	}
}

// Restart is the edge redeployed: every socket dropped with no close frame
// and every object forgotten (§12, RedeployDropsEverySocket).
func (e *Edge) Restart() {
	e.mu.Lock()
	var all []*socket
	for _, obj := range e.objects {
		all = append(all, obj.sockets...)
	}
	for _, s := range all {
		s.closed = true
	}
	e.objects = map[string]*object{}
	e.mu.Unlock()
	for _, s := range all {
		_ = s.conn.CloseNow()
	}
}

// Evict puts the app's objects to sleep, as the platform evicts an object
// with no stream open: false when a stream is open (an open stream keeps
// it awake). Its sockets and their attachments stay; the next message
// wakes it with a new stream id base.
func (e *Edge) Evict(app string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	var objs []*object
	for _, obj := range e.objects {
		if obj.app != app {
			continue
		}
		for _, s := range obj.sockets {
			if len(s.streams) > 0 {
				return false
			}
		}
		objs = append(objs, obj)
	}
	for _, obj := range objs {
		obj.awake = false
	}
	return len(objs) > 0
}

// Handled is how many messages and requests the app's objects handled:
// a ping answered for them is not one.
func (e *Edge) Handled(app string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, obj := range e.objects {
		if obj.app == app {
			n += obj.handled
		}
	}
	return n
}

// Sockets is how many sockets of the app are welcomed and live.
func (e *Edge) Sockets(app string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, obj := range e.objects {
		if obj.app != app {
			continue
		}
		for _, s := range obj.sockets {
			if s.welcomed && !s.closed {
				n++
			}
		}
	}
	return n
}

func (e *Edge) allSockets() []*socket {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []*socket
	for _, obj := range e.objects {
		for _, s := range obj.sockets {
			if !s.closed {
				out = append(out, s)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].seq < out[j].seq })
	return out
}
