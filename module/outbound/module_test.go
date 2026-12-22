package outbound_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/module/outbound"
	outmem "github.com/loaapp/arbor/module/outbound/store/memory"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/egress"
)

var t0 = time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)

// request is one request the fake transport received.
type request struct {
	url    string
	header http.Header
	body   string
}

// transport answers each request with the next status of its script (200
// once the script is spent), or err.
type transport struct {
	mu       sync.Mutex
	statuses []int
	err      error
	got      []request
}

func (tr *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(r.Body)
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.got = append(tr.got, request{url: r.URL.String(), header: r.Header.Clone(), body: string(b)})
	if tr.err != nil {
		err := tr.err
		tr.err = nil
		return nil, err
	}
	status := 200
	if len(tr.statuses) > 0 {
		status, tr.statuses = tr.statuses[0], tr.statuses[1:]
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}, Request: r}, nil
}

func (tr *transport) requests() []request {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]request(nil), tr.got...)
}

// resolver answers every host with a public address.
type resolver struct{}

func (resolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
}

// observer records the outcomes.
type observer struct {
	mu       sync.Mutex
	outcomes []string
}

func (o *observer) Deliver(ctx context.Context, _ outbound.Delivery) (context.Context, func(string, error)) {
	return ctx, func(outcome string, _ error) {
		o.mu.Lock()
		o.outcomes = append(o.outcomes, outcome)
		o.mu.Unlock()
	}
}
func (o *observer) Inject(_ context.Context, h http.Header) { h.Set("Traceparent", "00-trace-span-01") }

type backlog struct{ pending bool }

func (b *backlog) Pending(context.Context, string, string) (bool, error) { return b.pending, nil }

type fixture struct {
	m       *outbound.Module
	store   *outmem.Store
	streams *memory.EphemeralStore
	clock   *memory.Clock
	tr      *transport
	obs     *observer
	backlog *backlog
}

type option func(*outbound.Deps)

func newFixture(t *testing.T, opts ...option) *fixture {
	t.Helper()
	f := &fixture{store: outmem.New(), streams: memory.NewEphemeralStore(), clock: memory.NewClock(t0), tr: &transport{}, obs: &observer{}, backlog: &backlog{}}
	f.m = f.build(t, opts...)
	return f
}

// build is a module on the fixture's store and streams (a node, again).
func (f *fixture) build(t *testing.T, opts ...option) *outbound.Module {
	t.Helper()
	d := outbound.Deps{Store: f.store, Streams: f.streams, Backlog: f.backlog, Transport: f.tr, Resolver: resolver{}, Clock: f.clock,
		Observer: f.obs, Node: "n1",
		Secrets: func(_ context.Context, v string) (string, error) {
			if v == "secret:hook" {
				return "hook-key-0123456789", nil
			}
			if domain.IsSecretRef(v) {
				return "", errors.New("no such secret")
			}
			return v, nil
		}}
	for _, o := range opts {
		o(&d)
	}
	m, err := outbound.New(d)
	require.NoError(t, err)
	return m
}

func decl(t *testing.T, targets ...domain.OutboundPin) module.Declared {
	t.Helper()
	raw, err := json.Marshal(domain.OutboundDecl{Targets: targets})
	require.NoError(t, err)
	return raw
}

func webhook(url string) domain.OutboundPin {
	return domain.OutboundPin{Ingress: "sms", Agent: "front", Actor: "a-front",
		Target: domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: url, Credential: "secret:hook"}}
}

var ref = module.SessionRef{ID: "s1", App: "support", Revision: 1}

// open opens the session's cursors as session creation does.
func (f *fixture) open(t *testing.T, pins ...domain.OutboundPin) {
	t.Helper()
	require.NoError(t, f.m.SessionOpening(context.Background(), ref, decl(t, pins...)))
}

// emit appends an entry of the root's to its root's stream at pos, as
// the pump does.
func (f *fixture) emit(t *testing.T, actor string, pos int64, kind, payload string) {
	t.Helper()
	id := domain.StreamEntryID(pos)
	_, err := f.streams.AppendStream(context.Background(), domain.OutboxStreamKey(ref.ID, actor), &id,
		domain.StreamFields(domain.StreamEntry{SessionID: ref.ID, Stream: actor, Pos: pos, Kind: kind, Payload: json.RawMessage(payload), CreatedAt: t0}),
		domain.AppendOpts{}, f.clock.Now())
	require.NoError(t, err)
}

func (f *fixture) pass(t *testing.T) {
	t.Helper()
	f.m.Pass(context.Background())
}

func (f *fixture) cursor(t *testing.T) outbound.Cursor {
	t.Helper()
	cs, _, err := f.m.Status(context.Background(), ref.ID)
	require.NoError(t, err)
	require.Len(t, cs, 1)
	return cs[0]
}

func keys(rs []request) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.header.Get("Idempotency-Key"))
	}
	return out
}

// The checks every module passes.
func TestModuleContract(t *testing.T) {
	f := newFixture(t)
	moduletest.Run(t, f.m, moduletest.Spec{Declaration: decl(t, webhook("https://hooks.example/arbor"))})
}

// One POST per entry, in position order: the body is the entry as the
// outbox read returns it, the key is <session>:<ingress>:<pos>, the body
// is signed with the credential, the trace context rides along.
func TestDeliversEachEntryInOrder(t *testing.T) {
	f := newFixture(t)
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emit(t, "a-front", 3, "reply", `{"text":"hello"}`)
	f.emit(t, "a-front", 7, "reply", `{"text":"again"}`)
	f.pass(t)

	got := f.tr.requests()
	require.Len(t, got, 2)
	assert.Equal(t, []string{"s1:sms:3", "s1:sms:7"}, keys(got))
	r := got[0]
	assert.Equal(t, "https://hooks.example/arbor", r.url)
	assert.Equal(t, "application/json", r.header.Get("Content-Type"))
	assert.Equal(t, outbound.Signature("hook-key-0123456789", []byte(r.body)), r.header.Get("X-Arbor-Signature"))
	assert.Empty(t, r.header.Get("Authorization"), "the signature is the default")
	assert.Equal(t, "00-trace-span-01", r.header.Get("Traceparent"))
	assert.JSONEq(t, `{"session":"s1","ingress":"sms","app":"support","pos":3,
		"entry":{"kind":"reply","agent":"front","payload":{"text":"hello"},"at":"2026-10-11T09:00:00Z"}}`, r.body)

	c := f.cursor(t)
	assert.Equal(t, int64(7), c.Position)
	assert.Equal(t, int64(2), c.Delivered)
	assert.Equal(t, []string{outbound.OutcomeDelivered, outbound.OutcomeDelivered}, f.obs.outcomes)

	// nothing new, nothing sent
	f.pass(t)
	assert.Len(t, f.tr.requests(), 2)
	f.emit(t, "a-front", 9, "reply", `{"text":"third"}`)
	f.pass(t)
	assert.Equal(t, []string{"s1:sms:3", "s1:sms:7", "s1:sms:9"}, keys(f.tr.requests()))
}

// A replay (model.md §2.12 "Replays") never opens a cursor, so its ingress
// stream is never pushed: its run reads it, the customer's webhook never
// hears it.
func TestAReplayIsNeverPushed(t *testing.T) {
	f := newFixture(t)
	replay := module.SessionRef{ID: ref.ID, App: ref.App, Revision: ref.Revision, Kind: domain.SessionReplay}
	require.NoError(t, f.m.SessionOpening(context.Background(), replay, decl(t, webhook("https://hooks.example/arbor"))))
	f.emit(t, "a-front", 3, "reply", `{"text":"hello"}`)
	f.pass(t)
	assert.Empty(t, f.tr.requests(), "nothing is sent for a replay")
	cs, _, err := f.m.Status(context.Background(), ref.ID)
	require.NoError(t, err)
	assert.Empty(t, cs, "and no cursor is opened")
}

// A 503 is retried after the backoff (the injected clock), the cursor
// waiting; then it goes through. A later entry never overtakes it.
func TestRetriesA503ThenDelivers(t *testing.T) {
	f := newFixture(t)
	f.tr.statuses = []int{503}
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emit(t, "a-front", 3, "reply", `"one"`)
	f.emit(t, "a-front", 4, "reply", `"two"`)
	f.pass(t)
	require.Len(t, f.tr.requests(), 1)
	c := f.cursor(t)
	assert.Equal(t, int64(0), c.Position)
	assert.Equal(t, 1, c.Attempts)
	assert.Contains(t, c.LastError, "503")
	assert.Equal(t, t0.Add(outbound.DefaultBackoffBase), c.NextAt)

	f.pass(t)
	assert.Len(t, f.tr.requests(), 1, "not before its time")
	f.clock.Advance(outbound.DefaultBackoffBase)
	f.pass(t)
	assert.Equal(t, []string{"s1:sms:3", "s1:sms:3", "s1:sms:4"}, keys(f.tr.requests()), "the same key again, then the next")
	c = f.cursor(t)
	assert.Equal(t, int64(4), c.Position)
	assert.Zero(t, c.Attempts)
	assert.Equal(t, []string{outbound.OutcomeRetry, outbound.OutcomeDelivered, outbound.OutcomeDelivered}, f.obs.outcomes)

	// the backoff doubles, bounded
	f.tr.statuses = []int{429, 500, 502}
	f.emit(t, "a-front", 5, "reply", `"three"`)
	f.pass(t)
	f.clock.Advance(time.Second)
	f.pass(t)
	assert.Equal(t, f.clock.Now().Add(2*time.Second), f.cursor(t).NextAt, "the second failure waits 2s")
	f.tr.err = errors.New("connection refused")
	f.clock.Advance(2 * time.Second)
	f.pass(t)
	assert.Equal(t, 3, f.cursor(t).Attempts)
	_, log, err := f.m.Status(context.Background(), ref.ID)
	require.NoError(t, err)
	assert.Len(t, log, 4)
	assert.Equal(t, 0, log[3].Status, "the network gives no status")
}

// A 4xx other than 429 is not retried: the entry is dead-lettered, the
// cursor moves past it, the next goes.
func TestDeadLettersA400(t *testing.T) {
	f := newFixture(t)
	f.tr.statuses = []int{400}
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emit(t, "a-front", 3, "reply", `"bad"`)
	f.emit(t, "a-front", 4, "reply", `"good"`)
	f.pass(t)
	assert.Equal(t, []string{"s1:sms:3", "s1:sms:4"}, keys(f.tr.requests()))
	c := f.cursor(t)
	assert.Equal(t, int64(4), c.Position)
	assert.Equal(t, int64(1), c.DeadLetters)
	assert.Equal(t, int64(1), c.Delivered)
	_, log, err := f.m.Status(context.Background(), ref.ID)
	require.NoError(t, err)
	require.Len(t, log, 1)
	assert.True(t, log[0].Dead)
	assert.Equal(t, 400, log[0].Status)
	assert.Equal(t, int64(3), log[0].Pos)
	assert.Equal(t, []string{outbound.OutcomeDeadLetter, outbound.OutcomeDelivered}, f.obs.outcomes)
}

// Delivery resumes from the cursor on another node (a restart): what was
// cursored is not sent again; an entry delivered but not cursored (the
// store failed the advance) is, with the same key.
func TestResumesFromTheCursor(t *testing.T) {
	f := newFixture(t)
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emit(t, "a-front", 3, "reply", `"one"`)
	f.pass(t)
	f.emit(t, "a-front", 4, "reply", `"two"`)
	f.store.FailNext(outmem.OpAdvance, 1)
	f.pass(t)
	assert.Equal(t, []string{"s1:sms:3", "s1:sms:4"}, keys(f.tr.requests()))
	assert.Equal(t, int64(3), f.cursor(t).Position, "delivered, not cursored")

	// the node stops; another starts on the same store (the same id: its
	// lease is its own)
	f.m = f.build(t)
	f.pass(t)
	assert.Equal(t, []string{"s1:sms:3", "s1:sms:4", "s1:sms:4"}, keys(f.tr.requests()), "delivered again, same key")
	assert.Equal(t, int64(4), f.cursor(t).Position)
	f.pass(t)
	assert.Len(t, f.tr.requests(), 3)
}

// Another node takes a cursor over only once the holder's lease ran out.
func TestALeasedCursorIsAnotherNodesUntilItRunsOut(t *testing.T) {
	f := newFixture(t)
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emit(t, "a-front", 3, "reply", `"one"`)
	f.pass(t)
	other := f.build(t, func(d *outbound.Deps) { d.Node = "n2" })
	f.emit(t, "a-front", 4, "reply", `"two"`)
	other.Pass(context.Background())
	assert.Len(t, f.tr.requests(), 1, "n1 holds it")
	f.clock.Advance(outbound.DefaultLeaseTTL)
	other.Pass(context.Background())
	assert.Equal(t, []string{"s1:sms:3", "s1:sms:4"}, keys(f.tr.requests()))
	assert.Equal(t, "n2", f.cursor(t).Owner)
}

// Only the declared types go out; the others move the cursor without a
// request, and an entry addressed to no one never goes.
func TestTheTypesFilter(t *testing.T) {
	f := newFixture(t)
	pin := webhook("https://hooks.example/arbor")
	pin.Target.Types = []string{"reply"}
	f.open(t, pin)
	f.emit(t, "a-front", 3, "status", `"thinking"`)
	f.emit(t, "a-front", 4, "reply", `"hi"`)
	f.emit(t, "a-front", 5, "status", `"idle"`)
	f.pass(t)
	assert.Equal(t, []string{"s1:sms:4"}, keys(f.tr.requests()))
	c := f.cursor(t)
	assert.Equal(t, int64(5), c.Position)
	assert.Equal(t, int64(1), c.Delivered)

	g := newFixture(t)
	g.open(t, webhook("https://hooks.example/arbor"))
	id := domain.StreamEntryID(3)
	_, err := g.streams.AppendStream(context.Background(), domain.OutboxStreamKey("s1", "a-front"), &id,
		domain.StreamFields(domain.StreamEntry{Kind: "fact", Payload: json.RawMessage(`{}`), For: domain.ForNone}), domain.AppendOpts{}, t0)
	require.NoError(t, err)
	g.pass(t)
	assert.Empty(t, g.tr.requests())
	assert.Equal(t, int64(3), g.cursor(t).Position)
}

// The address guard: a loopback webhook is refused (and retried, the
// cursor waiting) unless the operator allows it.
func TestTheGuardRefusesALoopbackWebhookUnlessAllowed(t *testing.T) {
	f := newFixture(t)
	f.open(t, webhook("http://127.0.0.1:9000/hook"))
	f.emit(t, "a-front", 3, "reply", `"one"`)
	f.pass(t)
	assert.Empty(t, f.tr.requests())
	c := f.cursor(t)
	assert.Equal(t, int64(0), c.Position)
	assert.Contains(t, c.LastError, "auth.forbidden.outbound_host")

	allowed, err := egress.New([]string{"127.0.0.1:9000"}, nil)
	require.NoError(t, err)
	f.m = f.build(t, func(d *outbound.Deps) { d.Guard = allowed })
	f.clock.Advance(time.Minute)
	f.pass(t)
	assert.Equal(t, []string{"s1:sms:3"}, keys(f.tr.requests()))

	// the node's own address, never
	self, err := egress.New([]string{"127.0.0.0/8"}, []string{"127.0.0.1:9000"})
	require.NoError(t, err)
	f.m = f.build(t, func(d *outbound.Deps) { d.Guard = self })
	f.emit(t, "a-front", 4, "reply", `"two"`)
	f.pass(t)
	assert.Len(t, f.tr.requests(), 1)
}

// Bearer auth, declared headers (references resolved), and a credential
// that does not resolve (retried, nothing sent).
func TestBearerHeadersAndCredentials(t *testing.T) {
	f := newFixture(t)
	pin := webhook("https://hooks.example/arbor")
	pin.Target.Auth = domain.OutboundAuthBearer
	pin.Target.Headers = map[string]string{"X-Tenant": "acme", "X-Key": "secret:hook"}
	f.open(t, pin)
	f.emit(t, "a-front", 3, "reply", `"one"`)
	f.pass(t)
	r := f.tr.requests()[0]
	assert.Equal(t, "Bearer hook-key-0123456789", r.header.Get("Authorization"))
	assert.Empty(t, r.header.Get("X-Arbor-Signature"))
	assert.Equal(t, "acme", r.header.Get("X-Tenant"))
	assert.Equal(t, "hook-key-0123456789", r.header.Get("X-Key"))

	g := newFixture(t)
	pin = webhook("https://hooks.example/arbor")
	pin.Target.Credential = "secret:missing"
	g.open(t, pin)
	g.emit(t, "a-front", 3, "reply", `"one"`)
	g.pass(t)
	assert.Empty(t, g.tr.requests())
	assert.Equal(t, 1, g.cursor(t).Attempts)
}

// A kind declared but not built is refused at use: unavailable.outbound_kind,
// nothing sent, the entries kept.
func TestAKindNotBuiltIsRefusedAtUse(t *testing.T) {
	f := newFixture(t)
	f.open(t, domain.OutboundPin{Ingress: "sms", Agent: "front", Actor: "a-front", Target: domain.OutboundTarget{Kind: domain.OutboundSQS}})
	f.emit(t, "a-front", 3, "reply", `"one"`)
	f.pass(t)
	assert.Empty(t, f.tr.requests())
	c := f.cursor(t)
	assert.Equal(t, int64(0), c.Position)
	assert.Contains(t, c.LastError, domain.CodeOutboundKind)
}

// A closed session's cursor drains what is left, waits while the kernel
// still owes its ingress entries, then is done; a deleted one is gone.
func TestCloseDrainsThenStops(t *testing.T) {
	f := newFixture(t)
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emit(t, "a-front", 3, "reply", `"one"`)
	require.NoError(t, f.m.SessionClosed(context.Background(), ref))
	f.backlog.pending = true
	f.pass(t)
	assert.Len(t, f.tr.requests(), 1, "what is left goes")
	assert.False(t, f.cursor(t).Done, "the pump owes the ingress more")
	f.emit(t, "a-front", 4, "reply", `"last"`)
	f.backlog.pending = false
	f.pass(t)
	f.pass(t)
	assert.Equal(t, []string{"s1:sms:3", "s1:sms:4"}, keys(f.tr.requests()))
	assert.True(t, f.cursor(t).Done)
	reads, _ := f.m.Pass(context.Background())
	assert.Empty(t, reads, "a done cursor is not followed")

	require.NoError(t, f.m.SessionDeleted(context.Background(), ref))
	cs, _, err := f.m.Status(context.Background(), ref.ID)
	require.NoError(t, err)
	assert.Empty(t, cs)
}

// Opening is idempotent and keeps the cursor; a bundle never declares the
// module; a session whose creation failed loses its cursors.
func TestOpeningAndOrphans(t *testing.T) {
	f := newFixture(t)
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emit(t, "a-front", 3, "reply", `"one"`)
	f.pass(t)
	f.open(t, webhook("https://hooks.example/arbor"))
	assert.Equal(t, int64(3), f.cursor(t).Position)

	_, err := f.m.Declare(json.RawMessage(`null`))
	assert.True(t, domain.HasCode(err, "req.invalid"))
	_, err = f.m.Declare(json.RawMessage(`{"targets":[{"ingress":"sms","agent":"front"}]}`))
	assert.True(t, domain.HasCode(err, "req.invalid"), "no actor")

	sessions := &sessionSet{known: map[string]bool{}}
	g := newFixture(t, func(d *outbound.Deps) { d.Session = sessions })
	g.open(t, webhook("https://hooks.example/arbor"))
	g.pass(t)
	assert.Len(t, func() []outbound.Cursor { cs, _, _ := g.m.Status(context.Background(), "s1"); return cs }(), 1, "young: kept")
	g.clock.Advance(outbound.DefaultOrphanAge)
	g.pass(t)
	cs, _, err := g.m.Status(context.Background(), "s1")
	require.NoError(t, err)
	assert.Empty(t, cs, "the session never existed")
}

type sessionSet struct{ known map[string]bool }

func (s *sessionSet) GetSession(_ context.Context, id string) (domain.Session, error) {
	if s.known[id] {
		return domain.Session{ID: id}, nil
	}
	return domain.Session{}, domain.NotFound("session", id)
}

// A store that fails holds the cursor back one poll, then it goes on.
func TestAStoreFailureHoldsTheCursorBack(t *testing.T) {
	f := newFixture(t)
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emit(t, "a-front", 3, "reply", `"one"`)
	f.store.FailNext(outmem.OpClaim, 1)
	_, due := f.m.Pass(context.Background())
	assert.Equal(t, t0.Add(outbound.DefaultPoll), due)
	assert.Empty(t, f.tr.requests())
	f.pass(t)
	assert.Empty(t, f.tr.requests(), "held back")
	f.clock.Advance(outbound.DefaultPoll)
	f.pass(t)
	assert.Len(t, f.tr.requests(), 1)
}

// Run delivers as entries arrive and stops with its context.
func TestRunDeliversAsEntriesArrive(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.m.Run(ctx) }()
	f.open(t, webhook("https://hooks.example/arbor"))
	f.emit(t, "a-front", 3, "reply", `"one"`)
	require.Eventually(t, func() bool { return len(f.tr.requests()) == 1 }, 5*time.Second, time.Millisecond)
	f.emit(t, "a-front", 4, "reply", `"two"`)
	require.Eventually(t, func() bool { return len(f.tr.requests()) == 2 }, 5*time.Second, time.Millisecond)
	cancel()
	<-done
}

// A session's cursors that have not delivered what they owe hold its
// archive and its purge off (module.SessionDrainer): those remove the
// stream the cursors read and the cursors themselves, so going ahead would
// drop the entries left without a word. Refused retryably while a cursor is
// open or closing; nil once every cursor is done, and for a session with
// none.
func TestUndeliveredEntriesHoldTheArchiveOff(t *testing.T) {
	f := newFixture(t)
	var _ module.SessionDrainer = f.m
	ctx := context.Background()
	assert.NoError(t, f.m.SessionDrained(ctx, module.SessionRef{ID: "other", App: "support"}), "a session with no cursor")

	f.open(t, webhook("https://hooks.example/arbor"))
	f.emit(t, "a-front", 3, "reply", `"one"`)
	err := f.m.SessionDrained(ctx, ref)
	require.Error(t, err, "an open cursor")
	assert.True(t, domain.IsRetryable(err), "%v", err)
	assert.True(t, domain.HasCode(err, outbound.CodeUndelivered), "%v", err)

	require.NoError(t, f.m.SessionClosed(ctx, ref))
	f.tr.mu.Lock()
	f.tr.statuses = []int{http.StatusServiceUnavailable}
	f.tr.mu.Unlock()
	f.pass(t)
	assert.Error(t, f.m.SessionDrained(ctx, ref), "a webhook in backoff: the entry is not delivered")

	f.clock.Advance(time.Hour)
	f.pass(t)
	f.pass(t)
	require.True(t, f.cursor(t).Done)
	assert.NoError(t, f.m.SessionDrained(ctx, ref), "every cursor done")
}
