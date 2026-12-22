package arbor_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// arbor:http through the whole node (docs/2026-10-10-design-http.md): the module the
// root wires over an injected transport, DNS and secret resolver; a bundle
// that declares an endpoint and calls it from a receive; the settings that
// grant the module and name the credential; the session that pins both.
// What the unit tests in script/httpmod prove at the seam, this proves at
// the edge: the request as sent, the ledger's host entry, the meter, the
// exchange route, and the replay after a crash between the call's
// checkpoint and the turn's commit.

const httpApp = `import { actor, bundle, isMessage } from '@arbor/sdk';
import { endpoint, isHttpError } from 'arbor:http';

const billing = endpoint('billing');

const caller = actor('caller', { state: { calls: 0 } }).wake('chat').receive(async (ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    ctx.state.calls++;
    try {
      const r = await billing.get('/invoices/' + m.body.text, { query: { expand: 'lines' } });
      ctx.emit('reply', { text: 'status ' + r.status + ' total ' + (r.json as any).total + (r.replayed ? ' replayed' : '') + ' ' + r.exchange });
    } catch (e) {
      ctx.emit('reply', { text: isHttpError(e) ? 'error ' + e.code : 'other ' + String(e) });
    }
  }
});

export default bundle({ app: 'billing-desk', roots: [caller], session: { exposed: [caller] }, http: {
  billing: { url: 'https://billing.example/api/v2', auth: { header: 'Authorization', prefix: 'Bearer ' } },
} });
`

const billingToken = "sk-live-0123456789abcdef"

// httpTransport answers every request with one invoice and keeps what it
// was sent.
type httpTransport struct {
	mu   sync.Mutex
	reqs []*http.Request
}

func (tr *httpTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	tr.mu.Lock()
	tr.reqs = append(tr.reqs, r)
	tr.mu.Unlock()
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(`{"id":42,"total":912}`)), Request: r}, nil
}

func (tr *httpTransport) requests() []*http.Request {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]*http.Request(nil), tr.reqs...)
}

// publicDNS resolves every name to a public address, so the guard lets the
// call through to the fake transport.
type publicDNS struct{}

func (publicDNS) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
}

// staticSecrets is a secret resolver over a map.
type staticSecrets map[string]string

func (s staticSecrets) Resolve(_ context.Context, ref string) (string, error) {
	v, ok := s[ref]
	if !ok {
		return "", domain.NotFound("secret", ref)
	}
	return v, nil
}

type httpFixture struct {
	n     *arbortest.Node
	coord *memory.CoordinationStore
	tr    *httpTransport
	app   string
}

func newHTTPFixture(t *testing.T) *httpFixture {
	t.Helper()
	f := &httpFixture{coord: memory.NewCoordinationStore(), tr: &httpTransport{}}
	f.n = arbortest.New(t, arbortest.WithArborOptions(
		arbor.WithStores(f.coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
		arbor.WithHTTPTransport(f.tr),
		arbor.WithHTTPResolver(publicDNS{}),
		arbor.WithSecretResolver(staticSecrets{"billing": billingToken, "tenant": "ftai"}),
	))
	f.app = f.n.Publish(fstest.MapFS{"app.ts": {Data: []byte(httpApp)}})
	aud := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	f.n.PutSettings(domain.AppSettings{
		App: f.app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(aud)},
		HTTP: map[string]domain.HTTPEndpointSettings{"billing": {Credential: "secret:billing", Headers: map[string]string{"X-Tenant": "secret:tenant"}}},
	})
	return f
}

// hostEntries is the "host" entries of every step of the session, in
// order, as the ledger shows them.
func hostEntries(r usecase.ReadLedgerResult) []map[string]json.RawMessage {
	var out []map[string]json.RawMessage
	for _, s := range r.Steps {
		var es []map[string]json.RawMessage
		if json.Unmarshal(s.Entries, &es) != nil {
			continue
		}
		for _, e := range es {
			if string(e["role"]) == `"host"` {
				out = append(out, e)
			}
		}
	}
	return out
}

func TestAnActorsHTTPCallThroughTheNode(t *testing.T) {
	f := newHTTPFixture(t)
	n := f.n
	ses := n.Open(f.app, nil)
	caller := ses.Roots["caller"]
	n.Say(ses.Session.ID, "caller", "42", arbortest.Caller{Identity: arbortest.Service})
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, caller)) > 0 })

	// the request as sent: the pinned URL, the credential resolved at use,
	// the settings' header, the trace context
	reqs := f.tr.requests()
	require.Len(t, reqs, 1, arbortest.Dump(r))
	assert.Equal(t, "https://billing.example/api/v2/invoices/42?expand=lines", reqs[0].URL.String())
	assert.Equal(t, "Bearer "+billingToken, reqs[0].Header.Get("Authorization"))
	assert.Equal(t, "ftai", reqs[0].Header.Get("X-Tenant"))
	assert.Equal(t, "Arbor/"+arbor.Version, reqs[0].Header.Get("User-Agent"))
	assert.NotEmpty(t, reqs[0].Header.Get("traceparent"))

	// the script's answer
	replies := arbortest.Replies(r, caller)
	require.Len(t, replies, 1)
	assert.True(t, strings.HasPrefix(replies[0], "status 200 total 912 "), replies[0])
	assert.NotContains(t, replies[0], "replayed")
	ref := replies[0][strings.LastIndex(replies[0], " ")+1:]
	require.NotEmpty(t, ref)

	// the ledger's host entry: the call's shape, never the credential
	hs := hostEntries(r)
	require.Len(t, hs, 1, arbortest.Dump(r))
	assert.JSONEq(t, `"arbor:http"`, string(hs[0]["module"]))
	assert.JSONEq(t, `"billing"`, string(hs[0]["endpoint"]))
	assert.JSONEq(t, `"GET"`, string(hs[0]["method"]))
	assert.JSONEq(t, `"/invoices/42"`, string(hs[0]["path"]))
	assert.NotContains(t, arbortest.Dump(r), billingToken, "the credential never reaches the ledger")

	// the meter: on the call's own step
	var calls, bytesIn int64
	for _, s := range r.Steps {
		calls += s.Meter.Get("http_calls")
		bytesIn += s.Meter.Get("http_bytes_in")
	}
	assert.Equal(t, int64(1), calls)
	assert.Equal(t, int64(len(`{"id":42,"total":912}`)), bytesIn)

	// the exchange, over the API, as an operator: redacted
	svc := n.Identity("ops", domain.AudienceService)
	req, _ := http.NewRequest(http.MethodGet, n.URL()+"/v1/apps/"+ses.Session.App+"/sessions/"+ses.Session.ID+"/http-exchanges/"+ref, nil)
	req.Header.Set("Authorization", "Bearer "+svc.Token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var x domain.HTTPExchange
	require.NoError(t, json.Unmarshal(body, &x))
	assert.Equal(t, "billing", x.Endpoint)
	assert.Equal(t, 200, x.Response.Status)
	assert.Equal(t, `{"id":42,"total":912}`, x.Response.Body)
	assert.Equal(t, domain.Redacted, x.Request.Headers["Authorization"])
	assert.NotContains(t, string(body), billingToken)

	// a second message is a second call: nothing is replayed across turns
	n.Say(ses.Session.ID, "caller", "43", arbortest.Caller{Identity: arbortest.Service})
	r = n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, caller)) > 1 })
	assert.Len(t, f.tr.requests(), 2)
	assert.NotContains(t, arbortest.Replies(r, caller)[1], "replayed")
}

// The replay test at the node (docs/2026-10-10-design-http.md §7): the call's
// checkpoint commits, the turn's own commit fails (the node died there),
// the next claim runs the receive again over the same batch, and the call
// returns what was recorded without sending: one request in all, and the
// script sees it as replayed.
func TestAnActorsHTTPCallIsNotResentAfterACrash(t *testing.T) {
	f := newHTTPFixture(t)
	n := f.n
	ses := n.Open(f.app, nil)
	caller := ses.Roots["caller"]
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(r.Steps) >= 1 }) // the boot step, not the one to fail
	f.coord.FailCommitWhen(func(c domain.StepCommit) bool { return c.AgentID == caller && c.Out.Done }, errors.New("the node died here"))

	n.Say(ses.Session.ID, "caller", "42", arbortest.Caller{Identity: arbortest.Service})
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, caller)) > 0 })

	replies := arbortest.Replies(r, caller)
	require.Len(t, replies, 1, arbortest.Dump(r))
	assert.Contains(t, replies[0], "status 200 total 912 replayed", arbortest.Dump(r))
	assert.Len(t, f.tr.requests(), 1, "the call was sent once:\n%s", arbortest.Dump(r))
	assert.Len(t, hostEntries(r), 1, "one host entry, committed once:\n%s", arbortest.Dump(r))
	var calls int64
	for _, s := range r.Steps {
		calls += s.Meter.Get("http_calls")
	}
	assert.Equal(t, int64(1), calls, "the replay counts nothing")
}

// A settings document that names a credential the node cannot resolve
// fails the call, not the session: the error is the script's to handle,
// and the request is never sent.
func TestAnUnresolvableCredentialFailsTheCallNotTheSession(t *testing.T) {
	f := newHTTPFixture(t)
	n := f.n
	n.PutSettings(domain.AppSettings{
		App: f.app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService)}},
		HTTP: map[string]domain.HTTPEndpointSettings{"billing": {Credential: "secret:missing"}},
	})
	ses := n.Open(f.app, nil)
	caller := ses.Roots["caller"]
	n.Say(ses.Session.ID, "caller", "42", arbortest.Caller{Identity: arbortest.Service})
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, caller)) > 0 })
	assert.Equal(t, []string{"error unavailable.http_credential"}, arbortest.Replies(r, caller), arbortest.Dump(r))
	assert.Empty(t, f.tr.requests())
	assert.Equal(t, domain.SessionRunning, r.Session.Status, fmt.Sprintf("%+v", r.Session))
}
