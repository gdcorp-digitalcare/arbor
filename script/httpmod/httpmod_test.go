package httpmod_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/script/httpmod"
	"github.com/loaapp/arbor/store/memory"
)

var t0 = time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)

// netApp is an actor that calls the endpoints the bundle declares, and an
// agent whose tool does.
const netApp = `import { actor, agent, bundle } from '@arbor/sdk';
import { endpoint, request, isHttpError } from 'arbor:http';

const billing = endpoint('billing');

const caller = actor('caller', {
  state: { got: null as unknown, err: null as unknown, n: 0 },
  async receive(ctx, batch) {
    for (const m of batch) {
      if (m.type !== 'user_msg') continue;
      const b = m.body as { do: string; arg?: any };
      ctx.state.n++;
      try {
        switch (b.do) {
          case 'get': ctx.state.got = await billing.get('/invoices/42', { query: { expand: 'lines' } }); break;
          case 'two': ctx.state.got = await Promise.all([billing.get('/x'), billing.get('/x')]); break;
          case 'post': ctx.state.got = await billing.post('/refunds', { json: { invoice: 42 } }); break;
          case 'path': ctx.state.got = await billing.get(b.arg.path, b.arg.init); break;
          case 'req': ctx.state.got = await request(b.arg); break;
          case 'undeclared': endpoint('nope'); break;
          case 'in-call': ctx.state.got = await ctx.call('outer', async () => (await billing.get('/inner')).status); break;
        }
      } catch (e) {
        ctx.state.err = isHttpError(e) ? { code: e.code, retryable: e.retryable } : { other: String(e) };
      }
    }
  },
});

const desk = agent('desk', { instructions: 'help' }).tool({
  name: 'lookup', description: 'Look up an invoice.', params: { type: 'object' as const },
  handler: async () => {
    const r = await billing.get('/invoices/7');
    return { status: r.status, json: r.json ?? null };
  },
});

export default bundle({ app: 'net', roots: [caller, desk], session: { exposed: [caller, desk] }, http: {
  billing: { url: 'https://billing.example/api/v2', auth: { header: 'Authorization', prefix: 'Bearer ' }, methods: ['GET', 'POST'], idempotency: 'Idempotency-Key' },
  news: { url: 'https://api.news.example/svc', hosts: ['www.news.example'], auth: { query: 'api-key' } },
  local: { url: 'http://127.0.0.1:9000' },
} });
`

// transport is a fake RoundTripper: it answers by the request's path and
// keeps every request it was given.
type transport struct {
	mu     sync.Mutex
	reqs   []*http.Request
	bodies []string
	answer func(r *http.Request) (*http.Response, error)
}

func (tr *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	tr.mu.Lock()
	var body string
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}
	tr.reqs = append(tr.reqs, r)
	tr.bodies = append(tr.bodies, body)
	answer := tr.answer
	tr.mu.Unlock()
	if answer == nil {
		return respond(r, 200, "application/json", `{"id":42,"total":912}`), nil
	}
	return answer(r)
}

func (tr *transport) calls() int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return len(tr.reqs)
}

func (tr *transport) last() *http.Request {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.reqs[len(tr.reqs)-1]
}

func respond(r *http.Request, status int, ct, body string, headers ...string) *http.Response {
	h := http.Header{}
	if ct != "" {
		h.Set("Content-Type", ct)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		h.Add(headers[i], headers[i+1])
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

// resolver is a fake DNS: every name resolves to a public address unless
// the test says otherwise.
type resolver map[string]string

func (r resolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	ip, ok := r[host]
	if !ok {
		ip = "93.184.216.34"
	}
	if ip == "" {
		return nil, fmt.Errorf("no such host %s", host)
	}
	return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
}

const token = "sk-live-0123456789abcdef"

type fixture struct {
	t     *testing.T
	tr    *transport
	arts  *memory.ArtifactStore
	spans *tracetest.InMemoryExporter
	app   *script.App
	pins  map[string]domain.HTTPEndpointPin
}

func newFixture(t *testing.T, mutate func(*httpmod.Config)) *fixture {
	t.Helper()
	return newFixtureWith(t, mutate, nil)
}

func newFixtureWith(t *testing.T, mutate func(*httpmod.Config), opts func(*script.Options)) *fixture {
	t.Helper()
	return newAppFixture(t, netApp, map[string]domain.HTTPEndpointSettings{
		"billing": {Credential: "secret:billing", Headers: map[string]string{"X-Tenant": "ftai"}},
		"news":    {Credential: "${NEWS_KEY}"},
	}, mutate, opts)
}

// newAppFixture is a fixture over the app source src, its endpoints
// pinned with settings.
func newAppFixture(t *testing.T, src string, settings map[string]domain.HTTPEndpointSettings, mutate func(*httpmod.Config), opts func(*script.Options)) *fixture {
	t.Helper()
	f := &fixture{t: t, tr: &transport{}, arts: memory.NewArtifactStore(), spans: tracetest.NewInMemoryExporter()}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(f.spans))
	cfg := httpmod.Config{Transport: f.tr, Resolver: resolver{}, Artifacts: f.arts, Tracer: tp.Tracer("test"),
		Secrets: func(_ context.Context, _ domain.SecretContext, v string) (string, error) {
			switch v {
			case "secret:billing":
				return token, nil
			case "${NEWS_KEY}":
				return "news-key-0123456789", nil
			}
			return "", domain.NotFound("secret", v)
		}}
	if mutate != nil {
		mutate(&cfg)
	}
	mod, err := httpmod.New(cfg)
	require.NoError(t, err)
	mods := script.NewModules()
	require.NoError(t, mods.Register(httpmod.Name, mod.Build))
	o := script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Modules: mods}
	if opts != nil {
		opts(&o)
	}
	loader, err := script.NewLoader(o)
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(src), 0o644))
	sdk := buildtest.SDK(t)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err, "%v", res.Diagnostics)
	f.app, err = loader.LoadCode(context.Background(), domain.Code{App: "net", Manifest: res.Manifest, Artifact: res.Bundle, SourceMap: res.SourceMap})
	require.NoError(t, err)
	assert.Contains(t, f.app.Manifest.Imports, httpmod.Name)
	f.pins = domain.PinHTTP(f.app.Manifest.HTTP, settings)
	return f
}

func (f *fixture) session() domain.Session {
	params, _ := json.Marshal(domain.SessionParams{Imports: []string{httpmod.Name}, HTTP: f.pins})
	return domain.Session{ID: "s1", Definition: domain.Definition{App: "net", Release: "1.0.0", Params: params}, Status: domain.SessionRunning}
}

func (f *fixture) caller(epoch int64) domain.Agent {
	return domain.Agent{ID: "caller-1", SessionID: "s1", DefinitionURN: "net:caller:1", Status: domain.AgentRunning,
		Modules: f.app.Manifest.Agents["caller"].Modules, State: json.RawMessage(`{"got":null,"err":null,"n":0}`), Epoch: epoch}
}

func do(seq int64, what string, arg any) domain.Message {
	body, _ := json.Marshal(map[string]any{"do": what, "arg": arg})
	return domain.Message{Seq: seq, ID: fmt.Sprintf("m%d", seq), SessionID: "s1", Kind: domain.KindUserMsg, Payload: body, DeliverAt: t0, CreatedAt: t0}
}

// turn runs one turn of one step for tc, recording its checkpoints.
type turn struct {
	out         domain.Step
	err         error
	checkpoints []domain.Step
	opts        []domain.CheckpointOpts
}

func (f *fixture) run(tc domain.Activation) turn {
	f.t.Helper()
	var tr turn
	if tc.Session.ID == "" {
		tc.Session = f.session()
	}
	if tc.Checkpoint == nil {
		var mu sync.Mutex // calls under Promise.all checkpoint from their own goroutines, as the runtime's does under its lock
		tc.Checkpoint = func(_ context.Context, s domain.Step, o ...domain.CheckpointOpts) error {
			mu.Lock()
			defer mu.Unlock()
			tr.checkpoints = append(tr.checkpoints, s)
			tr.opts = append(tr.opts, o...)
			return nil
		}
	}
	tt, err := f.app.Receive(context.Background(), tc)
	require.NoError(f.t, err)
	tr.out, tr.err = tt.Step(context.Background(), nil)
	return tr
}

// state is the actor's committed state.
type state struct {
	Got json.RawMessage `json:"got"`
	Err *struct {
		Code      string `json:"code"`
		Retryable bool   `json:"retryable"`
		Other     string `json:"other"`
	} `json:"err"`
}

func stateOf(t *testing.T, out domain.Step) state {
	t.Helper()
	var s state
	require.NoError(t, json.Unmarshal(out.State, &s), "%s", out.State)
	return s
}

func entriesOf(t *testing.T, steps []domain.Step) []map[string]json.RawMessage {
	t.Helper()
	var out []map[string]json.RawMessage
	for _, s := range steps {
		var es []map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(s.Recorded, &es))
		out = append(out, es...)
	}
	return out
}

// A GET in a receive is a recorded call of its own: one checkpoint that
// always commits, its entry of role host, the counters on its meter; the
// script gets the answer as plain JSON, the credential applied on the wire
// and nowhere else.
func TestAGetInAReceiveIsRecorded(t *testing.T) {
	f := newFixture(t, nil)
	tr := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
	require.NoError(t, tr.err)
	require.Equal(t, 1, f.tr.calls())
	req := f.tr.last()
	assert.Equal(t, "https://billing.example/api/v2/invoices/42?expand=lines", req.URL.String())
	assert.Equal(t, "Bearer "+token, req.Header.Get("Authorization"))
	assert.Equal(t, "ftai", req.Header.Get("X-Tenant"))
	assert.Equal(t, "Arbor", req.Header.Get("User-Agent"))
	assert.NotEmpty(t, req.Header.Get("traceparent"), "the trace context rides every call")

	s := stateOf(t, tr.out)
	assert.Nil(t, s.Err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(s.Got, &got))
	assert.Equal(t, true, got["ok"])
	assert.EqualValues(t, 200, got["status"])
	assert.Equal(t, map[string]any{"id": float64(42), "total": float64(912)}, got["json"])
	assert.Equal(t, false, got["replayed"])
	assert.NotEmpty(t, got["exchange"])

	require.Len(t, tr.checkpoints, 1)
	assert.Equal(t, []domain.CheckpointOpts{{Call: true}}, tr.opts)
	es := entriesOf(t, tr.checkpoints)
	require.Len(t, es, 1)
	assert.JSONEq(t, `"host"`, string(es[0]["role"]))
	assert.JSONEq(t, `"arbor:http"`, string(es[0]["module"]))
	assert.JSONEq(t, `"billing"`, string(es[0]["endpoint"]))
	assert.JSONEq(t, `"/invoices/42"`, string(es[0]["path"]), "the path under the endpoint, never the query")
	assert.JSONEq(t, `"GET"`, string(es[0]["method"]))
	assert.JSONEq(t, `1`, string(es[0]["n"]))
	assert.Contains(t, string(es[0]["key"]), "GET https://billing.example/api/v2/invoices/42?expand=lines b=")
	m := tr.checkpoints[0].Meter
	assert.Equal(t, int64(1), m.Get("http_calls"))
	assert.Equal(t, int64(1), m.Get("http_calls.billing"))
	assert.Equal(t, int64(len(`{"id":42,"total":912}`)), m.Get("http_bytes_in"))

	all, _ := json.Marshal(tr.checkpoints)
	assert.NotContains(t, string(all), token, "the credential never reaches the record")
	assert.NotContains(t, string(tr.out.State), token)

	// the exchange is an artifact of the session, redacted
	_, data, err := f.arts.Get(context.Background(), "s1", got["exchange"].(string))
	require.NoError(t, err)
	assert.NotContains(t, string(data), token)
	var x domain.HTTPExchange
	require.NoError(t, json.Unmarshal(data, &x))
	assert.Equal(t, domain.Redacted, x.Request.Headers["Authorization"])
	assert.Equal(t, 200, x.Response.Status)
	assert.Equal(t, `{"id":42,"total":912}`, x.Response.Body)
	assert.Equal(t, "billing", x.Endpoint)

	spans := f.spans.GetSpans()
	require.Len(t, spans, 1)
	assert.Equal(t, "arbor.egress.request", spans[0].Name)
	attrs := map[string]string{}
	for _, a := range spans[0].Attributes {
		attrs[string(a.Key)] = a.Value.Emit()
	}
	assert.Equal(t, "billing", attrs["http.endpoint"])
	assert.Equal(t, "GET", attrs["http.request.method"])
	assert.Equal(t, "200", attrs["http.response.status_code"])
	assert.Equal(t, "billing.example", attrs["server.address"])
	assert.Equal(t, "/api/v2/invoices/42", attrs["url.path"])
	assert.Equal(t, "s1", attrs["session.id"])
	for _, v := range attrs {
		assert.NotContains(t, v, token)
	}
}

// The key test (docs/2026-10-10-design-http.md §7): after a GET, a resumed turn sends
// nothing, counts nothing and commits nothing new; the script gets the same
// answer, marked replayed.
func TestAResumedTurnReplaysTheRecordedCall(t *testing.T) {
	f := newFixture(t, nil)
	get := do(7, "get", nil)
	first := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{get}}) // its final step never commits
	require.NoError(t, first.err)
	require.Equal(t, 1, f.tr.calls())
	require.Len(t, first.checkpoints, 1)

	ledger := &sliceLedger{entries: []domain.ActorEntry{
		{Index: 1, Kind: domain.ActorReceived, Entry: "processed", Type: string(domain.KindUserMsg), Seq: 7, Body: get.Payload, At: t0, Epoch: 1, Step: 1},
		{Index: 2, Kind: domain.ActorRecorded, Entry: domain.EntryStep, Type: domain.EntryStep, Body: first.checkpoints[0].Recorded, At: t0, Epoch: 1, Step: 1},
	}}
	again := f.run(domain.Activation{Agent: f.caller(2), Ledger: ledger})
	require.NoError(t, again.err)
	assert.Equal(t, 1, f.tr.calls(), "nothing was sent")
	assert.Empty(t, again.checkpoints, "nothing new is committed")
	assert.Zero(t, again.out.Meter.Get("http_calls"), "nothing is counted again")

	live, replayed := map[string]any{}, map[string]any{}
	require.NoError(t, json.Unmarshal(stateOf(t, first.out).Got, &live))
	require.NoError(t, json.Unmarshal(stateOf(t, again.out).Got, &replayed))
	assert.Equal(t, false, live["replayed"])
	assert.Equal(t, true, replayed["replayed"])
	live["replayed"] = true
	assert.Equal(t, live, replayed, "the same answer")

	spans := f.spans.GetSpans()
	require.Len(t, spans, 2, "a replayed call still has its span")
	var marked bool
	for _, a := range spans[1].Attributes {
		marked = marked || (a.Key == "arbor.http.replayed" && a.Value.AsString() == "resume")
	}
	assert.True(t, marked)
}

// A body too large to inline is an artifact: the record carries its ref,
// the script the whole text both live and replayed.
func TestALargeBodyIsAnArtifactAndReplaysWhole(t *testing.T) {
	f := newFixture(t, nil)
	big := `{"lines":"` + strings.Repeat("x", httpmod.InlineBytes) + `"}`
	f.tr.answer = func(r *http.Request) (*http.Response, error) { return respond(r, 200, "application/json", big), nil }
	get := do(7, "get", nil)
	first := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{get}})
	require.NoError(t, first.err)
	es := entriesOf(t, first.checkpoints)
	require.Len(t, es, 1)
	var rec struct {
		Result struct {
			JSON    json.RawMessage `json:"json"`
			BodyRef string          `json:"bodyRef"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(mustJSON(t, es[0]), &rec))
	assert.Empty(t, rec.Result.JSON, "not inline in the record")
	require.NotEmpty(t, rec.Result.BodyRef)
	_, data, err := f.arts.Get(context.Background(), "s1", rec.Result.BodyRef)
	require.NoError(t, err)
	assert.Equal(t, big, string(data))

	ledger := &sliceLedger{entries: []domain.ActorEntry{
		{Index: 1, Kind: domain.ActorReceived, Entry: "processed", Type: string(domain.KindUserMsg), Seq: 7, Body: get.Payload, At: t0, Epoch: 1, Step: 1},
		{Index: 2, Kind: domain.ActorRecorded, Entry: domain.EntryStep, Type: domain.EntryStep, Body: first.checkpoints[0].Recorded, At: t0, Epoch: 1, Step: 1},
	}}
	again := f.run(domain.Activation{Agent: f.caller(2), Ledger: ledger})
	require.NoError(t, again.err)
	assert.Equal(t, 1, f.tr.calls())
	live, replayed := map[string]any{}, map[string]any{}
	require.NoError(t, json.Unmarshal(stateOf(t, first.out).Got, &live))
	require.NoError(t, json.Unmarshal(stateOf(t, again.out).Got, &replayed))
	assert.Equal(t, strings.Repeat("x", httpmod.InlineBytes), live["json"].(map[string]any)["lines"], "the script reads the whole body")
	live["replayed"] = true
	assert.Equal(t, live, replayed)
}

// A transport failure is recorded, so a resumed turn takes the same branch:
// the same HttpError, nothing sent again.
func TestATimeoutIsRecordedAndThrownAgainOnResume(t *testing.T) {
	f := newFixture(t, func(c *httpmod.Config) {
		c.WithTimeout = func(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(ctx)
			cancel()
			return ctx, cancel
		}
	})
	f.tr.answer = func(r *http.Request) (*http.Response, error) { return nil, r.Context().Err() }
	get := do(7, "get", nil)
	first := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{get}})
	require.NoError(t, first.err)
	s := stateOf(t, first.out)
	require.NotNil(t, s.Err)
	assert.Equal(t, domain.CodeHTTPTimeout, s.Err.Code)
	assert.True(t, s.Err.Retryable)
	require.Len(t, first.checkpoints, 1, "recorded")
	sent := f.tr.calls()

	ledger := &sliceLedger{entries: []domain.ActorEntry{
		{Index: 1, Kind: domain.ActorReceived, Entry: "processed", Type: string(domain.KindUserMsg), Seq: 7, Body: get.Payload, At: t0, Epoch: 1, Step: 1},
		{Index: 2, Kind: domain.ActorRecorded, Entry: domain.EntryStep, Type: domain.EntryStep, Body: first.checkpoints[0].Recorded, At: t0, Epoch: 1, Step: 1},
	}}
	again := f.run(domain.Activation{Agent: f.caller(2), Ledger: ledger})
	require.NoError(t, again.err)
	assert.Equal(t, sent, f.tr.calls())
	s = stateOf(t, again.out)
	require.NotNil(t, s.Err)
	assert.Equal(t, domain.CodeHTTPTimeout, s.Err.Code)
}

// Two identical GETs under Promise.all are numbered 1 and 2 when they are
// made, so a resumed turn matches each to its own record.
func TestParallelCallsAreNumberedWhenMade(t *testing.T) {
	f := newFixture(t, nil)
	tr := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "two", nil)}})
	require.NoError(t, tr.err)
	assert.Equal(t, 2, f.tr.calls())
	es := entriesOf(t, tr.checkpoints)
	require.Len(t, es, 2)
	ns := []string{string(es[0]["n"]), string(es[1]["n"])}
	assert.ElementsMatch(t, []string{"1", "2"}, ns)
	assert.Equal(t, string(es[0]["key"]), string(es[1]["key"]))
}

// HTTP made inside ctx.call: on resume the outer call is replayed and its
// inner record is not asked for; the strict ctx.call queue is undisturbed.
func TestAHostCallInsideACtxCallKeepsTheCallQueue(t *testing.T) {
	f := newFixture(t, nil)
	m := do(7, "in-call", nil)
	first := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{m}})
	require.NoError(t, first.err)
	require.Len(t, first.checkpoints, 2, "the inner GET, then the outer call")
	var entries []domain.ActorEntry
	entries = append(entries, domain.ActorEntry{Index: 1, Kind: domain.ActorReceived, Entry: "processed", Type: string(domain.KindUserMsg), Seq: 7, Body: m.Payload, At: t0, Epoch: 1, Step: 1})
	for i, c := range first.checkpoints {
		entries = append(entries, domain.ActorEntry{Index: int64(i + 2), Kind: domain.ActorRecorded, Entry: domain.EntryStep, Type: domain.EntryStep, Body: c.Recorded, At: t0, Epoch: 1, Step: i + 1})
	}
	again := f.run(domain.Activation{Agent: f.caller(2), Ledger: &sliceLedger{entries: entries}})
	require.NoError(t, again.err)
	assert.Equal(t, 1, f.tr.calls())
	assert.JSONEq(t, `200`, string(stateOf(t, again.out).Got))
}

// A cap reached on a counter the call declares refuses it before anything
// is sent.
func TestACapRefusesTheCallBeforeItIsSent(t *testing.T) {
	f := newFixture(t, nil)
	a := f.caller(1)
	a.Caps = []domain.Cap{{Counter: "http_calls.billing", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 2, Action: domain.CapRefuse}}}}
	a.Meter = domain.Meter{"http_calls.billing": 2}
	tr := f.run(domain.Activation{Agent: a, Batch: []domain.Message{do(1, "get", nil)}, Meter: domain.NewMeterView(a, nil, domain.Session{})})
	require.NoError(t, tr.err)
	assert.Equal(t, 0, f.tr.calls())
	assert.Empty(t, tr.checkpoints)
	s := stateOf(t, tr.out)
	require.NotNil(t, s.Err)
	assert.Equal(t, domain.CodeCapRefused, s.Err.Code)
}

// What a call may not do is refused where it is made, before anything is
// sent, and not recorded.
func TestTheCallsShapeIsChecked(t *testing.T) {
	cases := map[string]struct {
		what string
		arg  any
		code string
	}{
		"dot dot":         {"path", map[string]any{"path": "/a/../../admin"}, domain.CodeHTTPInvalid},
		"encoded dot dot": {"path", map[string]any{"path": "/a/%2e%2e/admin"}, domain.CodeHTTPInvalid},
		"scheme":          {"path", map[string]any{"path": "https://evil.example/x"}, domain.CodeHTTPInvalid},
		"double slash":    {"path", map[string]any{"path": "//evil.example/x"}, domain.CodeHTTPInvalid},
		"query in path":   {"path", map[string]any{"path": "/x?a=1"}, domain.CodeHTTPInvalid},
		"host header":     {"path", map[string]any{"path": "/x", "init": map[string]any{"headers": map[string]string{"Host": "evil.example"}}}, domain.CodeHTTPInvalid},
		"cookie":          {"path", map[string]any{"path": "/x", "init": map[string]any{"headers": map[string]string{"cookie": "a=b"}}}, domain.CodeHTTPInvalid},
		"credential":      {"path", map[string]any{"path": "/x", "init": map[string]any{"headers": map[string]string{"authorization": "mine"}}}, domain.CodeHTTPInvalid},
		"json and body":   {"req", map[string]any{"endpoint": "billing", "method": "POST", "path": "/x", "json": 1, "body": "x"}, domain.CodeHTTPInvalid},
		"method":          {"req", map[string]any{"endpoint": "billing", "method": "DELETE", "path": "/x"}, domain.CodeHTTPInvalid},
		"no endpoint":     {"req", map[string]any{"endpoint": "nope", "path": "/x"}, domain.CodeHTTPEndpoint},
		"undeclared":      {"undeclared", nil, domain.CodeHTTPEndpoint},
		"other host":      {"req", map[string]any{"endpoint": "news", "url": "https://evil.example/x"}, domain.CodeHTTPHost},
		"query cred":      {"req", map[string]any{"endpoint": "news", "path": "/x", "query": map[string]any{"api-key": "mine"}}, domain.CodeHTTPInvalid},
		"too big":         {"req", map[string]any{"endpoint": "billing", "method": "POST", "path": "/x", "body": strings.Repeat("x", httpmod.DefaultMaxRequestBytes+1)}, domain.CodeHTTPInvalid},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, nil)
			tr := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, c.what, c.arg)}})
			require.NoError(t, tr.err)
			s := stateOf(t, tr.out)
			require.NotNil(t, s.Err, "%s", tr.out.State)
			assert.Equal(t, c.code, s.Err.Code, "%s", tr.out.State)
			assert.False(t, s.Err.Retryable)
			assert.Equal(t, 0, f.tr.calls())
			assert.Empty(t, tr.checkpoints)
		})
	}
}

// An absolute URL on one of the endpoint's declared hosts is the
// endpoint's; the query credential rides in the URL on the wire and is
// redacted everywhere else.
func TestAnAbsoluteURLOnADeclaredHost(t *testing.T) {
	f := newFixture(t, nil)
	tr := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "req", map[string]any{"endpoint": "news", "url": "https://www.news.example/2026/x.html"})}})
	require.NoError(t, tr.err)
	require.Equal(t, 1, f.tr.calls())
	assert.Equal(t, "news-key-0123456789", f.tr.last().URL.Query().Get("api-key"))
	all, _ := json.Marshal(tr.checkpoints)
	assert.NotContains(t, string(all), "news-key-0123456789")
	assert.Contains(t, string(all), "/2026/x.html")
	exchanges, err := f.arts.List(context.Background(), "s1")
	require.NoError(t, err)
	for _, a := range exchanges {
		_, data, _ := f.arts.Get(context.Background(), "s1", a.Ref)
		assert.NotContains(t, string(data), "news-key-0123456789")
	}
}

// A non-2xx status is an answer, not an error; a secret a server echoes
// back is scrubbed from what the script gets and what is recorded;
// Set-Cookie never shows.
func TestANon2xxIsAnAnswerAndEchoedSecretsAreScrubbed(t *testing.T) {
	f := newFixture(t, nil)
	f.tr.answer = func(r *http.Request) (*http.Response, error) {
		return respond(r, 403, "text/plain", "denied for "+r.Header.Get("Authorization"), "Set-Cookie", "sid=abc", "X-Trace", "t1"), nil
	}
	tr := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
	require.NoError(t, tr.err)
	s := stateOf(t, tr.out)
	assert.Nil(t, s.Err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(s.Got, &got))
	assert.Equal(t, false, got["ok"])
	assert.EqualValues(t, 403, got["status"])
	assert.Equal(t, "denied for Bearer "+domain.Redacted, got["text"])
	headers := got["headers"].(map[string]any)
	assert.Equal(t, domain.Redacted, headers["set-cookie"])
	assert.Equal(t, "t1", headers["x-trace"])
	all, _ := json.Marshal(tr.checkpoints)
	assert.NotContains(t, string(all), token)
	assert.NotContains(t, string(tr.out.State), token)
}

// A response over the limit is refused and recorded; maxBytes lowers it.
func TestAResponseOverTheLimit(t *testing.T) {
	f := newFixture(t, nil)
	f.tr.answer = func(r *http.Request) (*http.Response, error) {
		return respond(r, 200, "text/plain", strings.Repeat("y", 100)), nil
	}
	tr := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "path", map[string]any{"path": "/x", "init": map[string]any{"maxBytes": 10}})}})
	require.NoError(t, tr.err)
	s := stateOf(t, tr.out)
	require.NotNil(t, s.Err)
	assert.Equal(t, domain.CodeHTTPTooLarge, s.Err.Code)
	assert.Len(t, tr.checkpoints, 1, "recorded")
}

// The address guard: private, loopback, link-local and metadata addresses
// are refused unless the operator allows them; http only to an allowed
// target; the node's own address never.
func TestTheAddressGuard(t *testing.T) {
	cases := map[string]struct {
		ip      string
		allow   []string
		self    []string
		refused bool
	}{
		"public":           {ip: "93.184.216.34"},
		"loopback":         {ip: "127.0.0.1", refused: true},
		"ipv6 loopback":    {ip: "::1", refused: true},
		"rfc1918":          {ip: "10.1.2.3", refused: true},
		"metadata":         {ip: "169.254.169.254", refused: true},
		"cgnat":            {ip: "100.64.0.9", refused: true},
		"ipv4-mapped":      {ip: "::ffff:10.0.0.1", refused: true},
		"ula":              {ip: "fd00::1", refused: true},
		"allowed cidr":     {ip: "10.1.2.3", allow: []string{"10.0.0.0/8"}},
		"allowed but self": {ip: "10.1.2.3", allow: []string{"10.0.0.0/8"}, self: []string{"10.1.2.3:443"}, refused: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, func(cfg *httpmod.Config) {
				cfg.Resolver = resolver{"billing.example": c.ip}
				cfg.Allow, cfg.Self = c.allow, c.self
			})
			tr := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
			require.NoError(t, tr.err)
			s := stateOf(t, tr.out)
			if !c.refused {
				assert.Nil(t, s.Err)
				assert.Equal(t, 1, f.tr.calls())
				return
			}
			require.NotNil(t, s.Err)
			assert.Equal(t, domain.CodeHTTPHost, s.Err.Code)
			assert.Equal(t, 0, f.tr.calls())
			assert.Empty(t, tr.checkpoints, "not recorded: nothing went out")
		})
	}

	// plain http to a loopback endpoint: only when allowed
	f := newFixture(t, nil)
	tr := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "req", map[string]any{"endpoint": "local", "path": "/x"})}})
	require.NotNil(t, stateOf(t, tr.out).Err)
	assert.Equal(t, domain.CodeHTTPHost, stateOf(t, tr.out).Err.Code)
	f = newFixture(t, func(cfg *httpmod.Config) { cfg.Allow = []string{"127.0.0.1:9000"} })
	tr = f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "req", map[string]any{"endpoint": "local", "path": "/x"})}})
	assert.Nil(t, stateOf(t, tr.out).Err)
	assert.Equal(t, 1, f.tr.calls())

	_, err := httpmod.New(httpmod.Config{Allow: []string{"not an address"}})
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

// Redirects: same origin followed and recorded; another origin refused.
func TestRedirects(t *testing.T) {
	f := newFixture(t, nil)
	f.tr.answer = func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/v2/invoices/42" {
			return respond(r, 302, "", "", "Location", "https://billing.example/api/v2/invoices/42b"), nil
		}
		return respond(r, 200, "application/json", `{"moved":true}`), nil
	}
	tr := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
	require.NoError(t, tr.err)
	assert.Nil(t, stateOf(t, tr.out).Err)
	assert.Equal(t, 2, f.tr.calls())
	var got map[string]any
	require.NoError(t, json.Unmarshal(stateOf(t, tr.out).Got, &got))
	_, data, err := f.arts.Get(context.Background(), "s1", got["exchange"].(string))
	require.NoError(t, err)
	var x domain.HTTPExchange
	require.NoError(t, json.Unmarshal(data, &x))
	require.Len(t, x.Redirects, 1)
	assert.Equal(t, 302, x.Redirects[0].Status)

	f = newFixture(t, nil)
	f.tr.answer = func(r *http.Request) (*http.Response, error) {
		return respond(r, 302, "", "", "Location", "https://evil.example/steal"), nil
	}
	tr = f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
	require.NotNil(t, stateOf(t, tr.out).Err)
	assert.Equal(t, domain.CodeHTTPHost, stateOf(t, tr.out).Err.Code)
	assert.Equal(t, 1, f.tr.calls(), "the other origin is never reached")
}

// An unsafe call carries a stable idempotency key when the endpoint
// declares its header; a reference that does not resolve is
// unavailable.http_credential, retryable, and not recorded.
func TestIdempotencyAndCredentials(t *testing.T) {
	f := newFixture(t, nil)
	tr := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "post", nil)}})
	require.NoError(t, tr.err)
	key := f.tr.last().Header.Get("Idempotency-Key")
	assert.Len(t, key, 32)
	assert.Equal(t, `{"invoice":42}`, f.tr.bodies[0])
	assert.Equal(t, "application/json", f.tr.last().Header.Get("Content-Type"))
	f.run(domain.Activation{Agent: f.caller(2), Batch: []domain.Message{do(1, "post", nil)}})
	assert.Equal(t, key, f.tr.last().Header.Get("Idempotency-Key"), "the same call, the same key")

	f = newFixture(t, func(c *httpmod.Config) {
		c.Secrets = func(context.Context, domain.SecretContext, string) (string, error) {
			return "", domain.Unavailable("no such variable", nil)
		}
	})
	tr = f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
	s := stateOf(t, tr.out)
	require.NotNil(t, s.Err)
	assert.Equal(t, domain.CodeHTTPCredential, s.Err.Code)
	assert.True(t, s.Err.Retryable)
	assert.Equal(t, 0, f.tr.calls())
	assert.Empty(t, tr.checkpoints)
}

// In a tool handler the tool call is the record: the exchange is an
// http.exchange event on the call's handle and the counters go on it; no
// step entry is committed.
func TestAToolHandlersCallRecordsOnItsHandle(t *testing.T) {
	loop := &fakeLoop{}
	var call *domain.ToolCallRecorder
	var result json.RawMessage
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		call = domain.NewToolCallRecorder("call-1")
		var err error
		result, err = req.Tools[0].Call(ctx, call, json.RawMessage(`{}`))
		require.NoError(t, err)
	}
	f := newFixtureWith(t, nil, func(o *script.Options) { o.Loop = loop })
	desk := domain.Agent{ID: "desk-1", SessionID: "s1", DefinitionURN: "net:desk:1", Status: domain.AgentRunning,
		Modules: f.app.Manifest.Agents["desk"].Modules, State: json.RawMessage(`{}`), Epoch: 1}
	tr := f.run(domain.Activation{Agent: desk, Batch: []domain.Message{do(1, "x", nil)}})
	require.NoError(t, tr.err)
	assert.JSONEq(t, `{"status":200,"json":{"id":42,"total":912}}`, string(result))
	require.Len(t, call.Events(), 1)
	assert.Equal(t, "http.exchange", call.Events()[0].Kind)
	assert.Contains(t, string(call.Events()[0].Payload), `"role":"host"`)
	assert.NotContains(t, string(call.Events()[0].Payload), token)
	assert.Equal(t, int64(1), call.Counted().Get("http_calls.billing"))
	assert.Empty(t, tr.checkpoints, "no step entry: the tool call is the record")
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

// A call made by an actor acting for a participant carries acted_for, the
// participant's subject (docs/2026-11-10-design-connections.md §1), on its recorded
// entry and on its exchange; an app-principal actor's carries none.
func TestACallForAParticipantCarriesActedFor(t *testing.T) {
	f := newFixture(t, nil)
	ses := f.session()
	ses.Participants = []domain.Participant{{ID: "p1", Subject: "cust-1"}}
	bound := f.caller(1)
	bound.Principal = domain.ParticipantPrincipal("p1")
	tr := f.run(domain.Activation{Session: ses, Agent: bound, Batch: []domain.Message{do(1, "get", nil)}})
	require.NoError(t, tr.err)
	es := entriesOf(t, tr.checkpoints)
	require.Len(t, es, 1)
	assert.JSONEq(t, `"cust-1"`, string(es[0]["acted_for"]))
	got := stateOf(t, tr.out).Got
	var res struct{ Exchange string }
	require.NoError(t, json.Unmarshal(got, &res))
	_, data, err := f.arts.Get(context.Background(), "s1", res.Exchange)
	require.NoError(t, err)
	var x domain.HTTPExchange
	require.NoError(t, json.Unmarshal(data, &x))
	assert.Equal(t, "cust-1", x.ActedFor)
	assert.NotContains(t, string(data), token)

	app := f.run(domain.Activation{Agent: f.caller(1), Batch: []domain.Message{do(1, "get", nil)}})
	require.NoError(t, app.err)
	_, has := entriesOf(t, app.checkpoints)[0]["acted_for"]
	assert.False(t, has, "an app-principal call acted for no one")
}
