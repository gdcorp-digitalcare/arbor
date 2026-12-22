// Package moduletest is the test kit for resource modules
// (docs/2026-10-04-design-resource.md §1): Run, the checks any module's tests call,
// and Counter, a tiny in-memory module that exercises all five faces. For
// tests only; nothing in a node's build registers Counter.
package moduletest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// Counter actions.
const (
	CounterRead  = "counter.read"
	CounterWrite = "counter.write"
)

// CounterDecl is the counter's declaration: the value a session starts at.
type CounterDecl struct {
	Start int64 `json:"start"`
}

// Counter is a reference module: one integer per session, added to by a
// method, a tool and a route, each idempotent on its call id; a context
// line for an agent; a list view; lifecycle calls recorded so a test can
// see them. Safe for concurrent use.
type Counter struct {
	mu         sync.Mutex
	values     map[string]int64    // session → value
	applied    map[string]bool     // call ids already applied
	apps       map[string]string   // session → app
	calls      map[string][]string // session → lifecycle calls in order ("closed", "deleted", "forked:<from>@<at>")
	failClosed int                 // SessionClosed fails this many more times (FailClosed)
	failDel    int                 // SessionDeleted fails this many more times (FailDeleted)
	failExport int                 // SessionExport fails this many more times (FailExport)
	history    map[string][]point  // session → its value after each change, oldest first (a fork's as-of read)
	clock      domain.Clock        // when a change happens: the counter's own (Advance) unless WithClock
	own        *ownClock           // the counter's own clock, nil under WithClock
}

// point is a session's value from a time on.
type point struct {
	at    time.Time
	value int64
}

// counterEpoch is where the counter's own clock starts.
var counterEpoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// ownClock is the counter's clock when no other is given: it moves only
// when a test advances it.
type ownClock struct{ t time.Time }

func (o *ownClock) Now() time.Time { return o.t }

// WithClock stamps the counter's changes with clock (a node's, so a fork's
// as-of time compares with them); it returns the counter.
func (c *Counter) WithClock(clock domain.Clock) *Counter {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clock, c.own = clock, nil
	return c
}

// Now is the time the counter stamps a change with now.
func (c *Counter) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clock.Now()
}

// Advance moves the counter's own clock (a no-op under WithClock).
func (c *Counter) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.own != nil {
		c.own.t = c.own.t.Add(d)
	}
}

// valueAt is the session's value as of asOf (its latest when asOf is
// zero); ok is false when it had none then.
func (c *Counter) valueAt(session string, asOf time.Time) (int64, bool) {
	if asOf.IsZero() {
		v, ok := c.values[session]
		return v, ok
	}
	var v int64
	ok := false
	for _, p := range c.history[session] {
		if p.at.After(asOf) {
			break
		}
		v, ok = p.value, true
	}
	return v, ok
}

func (c *Counter) mark(session string) {
	c.history[session] = append(c.history[session], point{at: c.clock.Now(), value: c.values[session]})
}

// FailClosed makes SessionClosed fail the next n times: a module error
// must not fail the session operation, and the lifecycle retries it.
func (c *Counter) FailClosed(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failClosed = n
}

// FailDeleted makes SessionDeleted fail the next n times: the session's
// deletion stands, and the lifecycle retries it.
func (c *Counter) FailDeleted(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failDel = n
}

// NewCounter is an empty counter module.
func NewCounter() *Counter {
	own := &ownClock{t: counterEpoch}
	return &Counter{values: map[string]int64{}, applied: map[string]bool{}, apps: map[string]string{}, calls: map[string][]string{},
		history: map[string][]point{}, clock: own, own: own}
}

var _ module.Module = (*Counter)(nil)

// Name is "counter".
func (c *Counter) Name() string { return "counter" }

// Declare accepts null or {start: n} with n ≥ 0, and pins {start: n}.
func (c *Counter) Declare(decl json.RawMessage) (module.Declared, error) {
	var d CounterDecl
	if len(decl) > 0 && string(decl) != "null" {
		dec := json.NewDecoder(bytes.NewReader(decl))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&d); err != nil {
			return nil, domain.Invalid("the counter's declaration is {start?: n}", domain.FieldDetail("", "format", err.Error()))
		}
	}
	if d.Start < 0 {
		return nil, domain.Invalid("a counter starts at 0 or more", domain.FieldDetail("start", "range", "start must be 0 or more"))
	}
	return json.Marshal(d)
}

func decl(d module.Declared) CounterDecl {
	var out CounterDecl
	_ = json.Unmarshal(d, &out)
	return out
}

// Calls is the lifecycle calls the counter saw for a session, in order.
func (c *Counter) Calls(session string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls[session]...)
}

// Value is a session's value and whether the counter has one.
func (c *Counter) Value(session string) (int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.values[session]
	return v, ok
}

// record appends a lifecycle call once: a repeat of the same call is not
// recorded again (the calls are idempotent).
func (c *Counter) record(session, call string) {
	for _, x := range c.calls[session] {
		if x == call {
			return
		}
	}
	c.calls[session] = append(c.calls[session], call)
}

// SessionClosed records the close; the value stays (a closed session is
// still read).
func (c *Counter) SessionClosed(_ context.Context, s module.SessionRef) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failClosed > 0 {
		c.failClosed--
		return domain.Unavailable("counter: closing "+s.ID, nil)
	}
	c.record(s.ID, "closed")
	return nil
}

// SessionDeleted drops the session's value.
func (c *Counter) SessionDeleted(_ context.Context, s module.SessionRef) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failDel > 0 {
		c.failDel--
		return domain.Unavailable("counter: deleting "+s.ID, nil)
	}
	delete(c.values, s.ID)
	delete(c.history, s.ID)
	c.record(s.ID, "deleted")
	return nil
}

// SessionExport is the session's value: {"value": n}, or {} when it has
// none.
func (c *Counter) SessionExport(_ context.Context, s module.SessionRef) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failExport > 0 {
		c.failExport--
		return nil, domain.Unavailable("counter: exporting "+s.ID, nil)
	}
	v, ok := c.values[s.ID]
	if !ok {
		return json.RawMessage(`{}`), nil
	}
	return json.Marshal(map[string]int64{"value": v})
}

// FailExport makes SessionExport fail the next n times: the archive that
// asked stops, and is retried whole.
func (c *Counter) FailExport(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failExport = n
}

// SessionForked copies the origin's value as of asOf (the fork's
// position's time; its latest when zero) to the fork (a copy, not a
// reference) when the fork has none: a session that had counted nothing by
// then forks with nothing. A repeat changes nothing, even one made after
// the fork counted on its own (the kernel makes a call again when a node
// died before acknowledging it).
func (c *Counter) SessionForked(_ context.Context, from, to module.SessionRef, at int64, asOf time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.valueAt(from.ID, asOf); ok {
		if _, has := c.values[to.ID]; !has {
			c.values[to.ID] = v
			c.mark(to.ID)
		}
	}
	c.apps[to.ID] = to.App
	c.record(to.ID, fmt.Sprintf("forked:%s@%d", from.ID, at))
	return nil
}

var _ module.SessionImporter = (*Counter)(nil)

// SessionImported gives a session imported from an archive the value its
// export holds ({"value": n}; {} none) when it has none, and records
// "imported:<from>", the archive's origin; a repeat changes nothing.
func (c *Counter) SessionImported(_ context.Context, s, from module.SessionRef, export json.RawMessage, _ map[string]string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var in struct {
		Value *int64 `json:"value"`
	}
	if len(export) > 0 && string(export) != "null" {
		if err := json.Unmarshal(export, &in); err != nil {
			return domain.Invalid("the counter's export is {value}", domain.FieldDetail("export", "format.json", err.Error()))
		}
	}
	if in.Value != nil {
		if _, has := c.values[s.ID]; !has {
			c.values[s.ID] = *in.Value
			c.mark(s.ID)
		}
	}
	c.apps[s.ID] = s.App
	c.record(s.ID, "imported:"+from.ID)
	return nil
}

// add applies by to the session's value once per call id.
func (c *Counter) add(s module.SessionRef, d CounterDecl, callID string, by int64) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.values[s.ID]; !ok {
		c.values[s.ID] = d.Start
	}
	c.apps[s.ID] = s.App
	if callID == "" || !c.applied[s.ID+"|"+callID] {
		c.values[s.ID] += by
		c.mark(s.ID)
		if callID != "" {
			c.applied[s.ID+"|"+callID] = true
		}
	}
	return c.values[s.ID]
}

func (c *Counter) get(s module.SessionRef, d CounterDecl) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.values[s.ID]; ok {
		return v
	}
	return d.Start
}

type byArgs struct {
	By *int64 `json:"by"`
}

func byOf(args json.RawMessage) (int64, error) {
	var in byArgs
	if len(args) > 0 && string(args) != "null" {
		if err := json.Unmarshal(args, &in); err != nil {
			return 0, domain.Invalid("add takes {by?: n}", domain.FieldDetail("by", "format", err.Error()))
		}
	}
	if in.By == nil {
		return 1, nil
	}
	return *in.By, nil
}

// For is the counter as one actor sees it: add and get as methods and as
// tools, and a context line.
func (c *Counter) For(a module.ActorScope, d module.Declared) module.Capability {
	return counterCap{c: c, a: a, d: decl(d)}
}

type counterCap struct {
	c *Counter
	a module.ActorScope
	d CounterDecl
}

func (k counterCap) addFn(_ context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	by, err := byOf(args)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]int64{"value": k.c.add(k.a.Session, k.d, call.CallID, by)})
}

func (k counterCap) getFn(context.Context, module.CallInfo, json.RawMessage) (json.RawMessage, error) {
	return json.Marshal(map[string]int64{"value": k.c.get(k.a.Session, k.d)})
}

func (k counterCap) Methods() map[string]module.Method {
	return map[string]module.Method{"add": k.addFn, "get": k.getFn}
}

func (k counterCap) Tools() []module.Tool {
	return []module.Tool{
		{Name: "counter_add", Description: "Add to the session's counter (by defaults to 1).",
			Parameters: json.RawMessage(`{"type":"object","properties":{"by":{"type":"integer"}}}`), Call: k.addFn},
		{Name: "counter_get", Description: "Read the session's counter.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			Annotations: domain.ToolAnnotations{ReadOnly: true}, Call: k.getFn},
	}
}

func (k counterCap) Context(context.Context) (string, error) {
	return "Counter: " + strconv.FormatInt(k.c.get(k.a.Session, k.d), 10), nil
}

// Routes: the session's value (counter.read, a session), an add
// (counter.write, a session, idempotent on the Idempotency-Key header),
// and every session's value of the app (counter.read, the app: the
// console's list view).
func (c *Counter) Routes() []module.Route {
	return []module.Route{
		{Method: http.MethodGet, Path: "/value", Action: CounterRead, Needs: domain.ModuleNeedsSession, Handler: c.readValue},
		{Method: http.MethodPost, Path: "/add", Action: CounterWrite, Needs: domain.ModuleNeedsSession, Handler: c.postAdd},
		{Method: http.MethodGet, Path: "/items", Action: CounterRead, Needs: domain.ModuleNeedsApp, Handler: c.listItems},
	}
}

func (c *Counter) readValue(w http.ResponseWriter, _ *http.Request, req module.Request) error {
	v := c.get(module.SessionRef{ID: req.Scope.Session, App: req.Scope.App}, decl(req.Declared))
	return writeJSON(w, map[string]any{"session": req.Scope.Session, "value": v})
}

func (c *Counter) postAdd(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var in byArgs
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&in)
	}
	by := int64(1)
	if in.By != nil {
		by = *in.By
	}
	v := c.add(module.SessionRef{ID: req.Scope.Session, App: req.Scope.App}, decl(req.Declared), r.Header.Get("Idempotency-Key"), by)
	return writeJSON(w, map[string]any{"session": req.Scope.Session, "value": v, "by": req.Caller.Identity.Subject})
}

func (c *Counter) listItems(w http.ResponseWriter, _ *http.Request, req module.Request) error {
	c.mu.Lock()
	items := []map[string]any{}
	for s, v := range c.values {
		if c.apps[s] == req.Scope.App {
			items = append(items, map[string]any{"session": s, "value": v})
		}
	}
	c.mu.Unlock()
	sort.Slice(items, func(i, j int) bool { return items[i]["session"].(string) < items[j]["session"].(string) })
	return writeJSON(w, map[string]any{"items": items})
}

// writeJSON answers v with its Content-Length, as the modules' routes do.
func writeJSON(w http.ResponseWriter, v any) error {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		return domain.Internal("encode the response", err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	_, err := w.Write(buf.Bytes())
	return err
}

// Actions: read and write.
func (c *Counter) Actions() []module.Action {
	return []module.Action{
		{Name: CounterRead, Description: "read a session's counter"},
		{Name: CounterWrite, Description: "add to a session's counter"},
	}
}

// Views: the app's counters as a list.
// Settings is nil: the counter has no section of the configuration.
func (c *Counter) Settings() *module.Settings { return nil }

func (c *Counter) Views() []module.View {
	return []module.View{{Name: "counts", Title: "Counters", Kind: domain.ModuleViewList, Route: "/items", Columns: []string{"session", "value"}}}
}
