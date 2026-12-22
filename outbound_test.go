package arbor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/archive"
	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/outbound"
	outmem "github.com/loaapp/arbor/module/outbound/store/memory"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The outbound target through the whole node (docs/2026-10-04-design-resource.md §5):
// an ingress pushes to a webhook; a session opened through it pins it; the
// root's replies, as the pump appends them to the root's stream, reach a real
// HTTP receiver (an httptest server on 127.0.0.1, which --http-allow lets
// the address guard pass), in order, with their keys; a receiver that
// fails once sees the retry; a node stopped before its cursor moved is
// followed by one that delivers the entry again, under the same key.

const outboundApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const front = actor('front', { state: {} }).wake('chat').receive(async (ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    ctx.emit('typing', { text: 'thinking' });
    ctx.emit('reply', { text: 'echo ' + m.body.text });
  }
});

export default bundle({ app: 'desk', roots: [front], session: { exposed: [front] } });
`

const hookKey = "hook-secret-0123456789"

// receiver is a webhook receiver: it answers each POST with the next
// status of its script (200 once spent) and keeps what it was sent.
type receiver struct {
	srv      *httptest.Server
	mu       sync.Mutex
	statuses []int
	got      []received
}

type received struct {
	key, signature string
	body           []byte
	status         int
}

func newReceiver(t *testing.T, statuses ...int) *receiver {
	t.Helper()
	r := &receiver{statuses: statuses}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		status := http.StatusOK
		if len(r.statuses) > 0 {
			status, r.statuses = r.statuses[0], r.statuses[1:]
		}
		r.got = append(r.got, received{key: req.Header.Get("Idempotency-Key"), signature: req.Header.Get("X-Arbor-Signature"), body: body, status: status})
		r.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *receiver) received() []received {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]received(nil), r.got...)
}

func (r *receiver) wait(t *testing.T, n int) []received {
	t.Helper()
	require.Eventually(t, func() bool { return len(r.received()) >= n }, 20*time.Second, 2*time.Millisecond, "the receiver got %d of %d", len(r.received()), n)
	return r.received()
}

// allowLoopback lets the address guard pass the receiver.
// and lists the variable its webhook's credential names (--env-refs).
func allowLoopback(c *arbor.Config) {
	c.HTTPAllow = []string{"127.0.0.0/8"}
	c.EnvRefs = "TEST_OUTBOUND_HOOK_KEY"
}

// publishOutbound publishes the app and an ingress sms whose outbound
// target pushes its replies to url (docs/2026-11-06-design-exposure.md D5: the
// credential a reference, resolved at use from the node's environment),
// and opens a session through it at front as the service.
func publishOutbound(t *testing.T, n *arbortest.Node, url string) string {
	t.Helper()
	t.Setenv("TEST_OUTBOUND_HOOK_KEY", hookKey)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(outboundApp)}})
	auds := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(auds)}})
	n.PutIngress(app, catalog.Ingress{Name: "sms", Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest},
		Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: url, Credential: "${TEST_OUTBOUND_HOOK_KEY}", Types: []string{"reply"}}})
	return n.OpenThrough(arbortest.Caller{Identity: arbortest.Service}, app, "sms", "front", nil).Session.ID
}

// body is a webhook body as the receiver decodes it.
func bodyOf(t *testing.T, r received) outbound.Body {
	t.Helper()
	var b outbound.Body
	require.NoError(t, json.Unmarshal(r.body, &b))
	return b
}

func TestTheRootsRepliesReachTheWebhookInOrder(t *testing.T) {
	recv := newReceiver(t)
	n := arbortest.New(t, arbortest.WithConfig(allowLoopback))
	sid := publishOutbound(t, n, recv.srv.URL+"/hook")
	svc := arbortest.Caller{Identity: arbortest.Service}
	n.Say(sid, "front", "hi", svc)
	n.Say(sid, "front", "again", svc)

	got := recv.wait(t, 2)
	require.Len(t, got, 2, "only the replies: the types filter keeps typing out")
	one, two := bodyOf(t, got[0]), bodyOf(t, got[1])
	assert.Equal(t, sid, one.Session)
	assert.Equal(t, "sms", one.Ingress, "the body names the ingress the session came through")
	assert.Equal(t, "desk", one.App)
	assert.Equal(t, "reply", one.Entry.Kind)
	assert.Equal(t, "front", one.Entry.Agent)
	assert.JSONEq(t, `{"text":"echo hi"}`, string(one.Entry.Payload))
	assert.JSONEq(t, `{"text":"echo again"}`, string(two.Entry.Payload))
	assert.Less(t, one.Pos, two.Pos, "in position order")
	assert.Equal(t, domain.OutboundIdempotencyKey(sid, "sms", one.Pos), got[0].key)
	assert.Equal(t, domain.OutboundIdempotencyKey(sid, "sms", two.Pos), got[1].key)
	assert.Equal(t, outbound.Signature(hookKey, got[0].body), got[0].signature)

	// the operator's read
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminRead)
	req, err := http.NewRequest(http.MethodGet, n.URL()+"/v1/admin/sessions/"+sid+"/outbound", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+ops.Token)
	require.Eventually(t, func() bool {
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		var read usecase.ReadOutboundResult
		if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&read) != nil || len(read.Ingresses) != 1 {
			return false
		}
		g := read.Ingresses[0]
		return g.Ingress == "sms" && g.Delivered == 2 && g.Position >= two.Pos && g.Kind == domain.OutboundWebhook
	}, 10*time.Second, 2*time.Millisecond, "the read says both went")
}

func TestAReceiverThatFailsOnceSeesTheRetry(t *testing.T) {
	recv := newReceiver(t, http.StatusServiceUnavailable)
	n := arbortest.New(t, arbortest.WithConfig(allowLoopback))
	sid := publishOutbound(t, n, recv.srv.URL+"/hook")
	n.Say(sid, "front", "hi", arbortest.Caller{Identity: arbortest.Service})

	got := recv.wait(t, 1)
	assert.Equal(t, http.StatusServiceUnavailable, got[0].status)
	require.Eventually(t, func() bool {
		r, err := arbortest.ReadOutboundAs(n.Ctx, n.App, sid)
		return err == nil && len(r.Ingresses) == 1 && r.Ingresses[0].Attempts == 1
	}, 10*time.Second, 2*time.Millisecond, "the failure is recorded")
	// the backoff runs on the node's clock
	n.Clock.Advance(outbound.DefaultBackoffBase)
	n.App.Outbound.Kick()
	got = recv.wait(t, 2)
	assert.Equal(t, got[0].key, got[1].key, "the same entry, the same key")
	assert.Equal(t, http.StatusOK, got[1].status)
	assert.Len(t, recv.received(), 2)
}

// deliveryAdvances is the cursors' store failing the next advance that
// records a delivery (delivered > 0), once armed, and telling it on a
// channel. An advance past entries the target does not want (the typing
// before the reply, when a pass reads it alone) is left alone: a store
// failure armed for any advance could land there, and the cursor would
// then wait out a poll on a clock the test never moves.
type deliveryAdvances struct {
	*outmem.Store
	mu     sync.Mutex
	armed  bool
	failed chan int64 // the position whose advance failed
}

func (a *deliveryAdvances) Advance(ctx context.Context, session, ingress string, pos, delivered int64, at time.Time) error {
	a.mu.Lock()
	fail := a.armed && delivered > 0
	if fail {
		a.armed = false
	}
	a.mu.Unlock()
	if fail {
		a.failed <- pos
		return domain.Unavailable("outbound store: advance: injected failure", nil)
	}
	return a.Store.Advance(ctx, session, ingress, pos, delivered, at)
}

func TestAnEntryNotCursoredIsDeliveredAgainAfterARestart(t *testing.T) {
	recv := newReceiver(t)
	cursors := &deliveryAdvances{Store: outmem.New(), failed: make(chan int64, 1)}
	coord, eph, arts, cat := memory.NewCoordinationStore(), memory.NewEphemeralStore(), memory.NewArtifactStore(), catmem.New()
	shared := []arbor.Option{arbor.WithStores(coord, eph, arts, nil), arbor.WithCatalog(cat), arbor.WithOutboundStore(cursors)}

	one := arbortest.New(t, arbortest.WithConfig(allowLoopback), arbortest.WithArborOptions(append(shared, arbor.WithIDs(&restartIDs{node: 1}))...))
	sid := publishOutbound(t, one, recv.srv.URL+"/hook")
	// the delivery goes out; the cursor's write does not
	cursors.mu.Lock()
	cursors.armed = true
	cursors.mu.Unlock()
	one.Say(sid, "front", "hi", arbortest.Caller{Identity: arbortest.Service})
	first := recv.wait(t, 1)
	// node one is stopped once its cursor write has failed, not merely once
	// the receiver has the entry: stopped while the receiver's answer is in
	// flight, it would record a failed attempt (refused, its context done)
	// and node two's advance would be the one to fail
	var failedAt int64
	select {
	case failedAt = <-cursors.failed:
	case <-time.After(10 * time.Second):
		t.Fatal("node one never wrote the cursor")
	}
	require.Equal(t, bodyOf(t, first[0]).Pos, failedAt, "the delivery's advance failed")
	r, err := arbortest.ReadOutboundAs(one.Ctx, one.App, sid)
	require.NoError(t, err)
	require.Len(t, r.Ingresses, 1)
	require.Less(t, r.Ingresses[0].Position, failedAt, "delivered, not cursored")
	one.Stop()

	two := arbortest.New(t, arbortest.WithConfig(allowLoopback), arbortest.WithStart(arbortest.Start.Add(time.Hour)),
		arbortest.WithArborOptions(append(shared, arbor.WithIDs(&restartIDs{node: 2}))...))
	got := recv.wait(t, 2)
	assert.Equal(t, first[0].key, got[1].key, "delivered again, under the same key: the receiver dedupes on it")
	assert.Equal(t, first[0].body, got[1].body)
	require.Eventually(t, func() bool {
		r, err := arbortest.ReadOutboundAs(two.Ctx, two.App, sid)
		return err == nil && len(r.Ingresses) == 1 && r.Ingresses[0].Position == bodyOf(t, got[1]).Pos
	}, 10*time.Second, 2*time.Millisecond, "and now it is cursored")
	assert.Len(t, recv.received(), 2)
	assert.True(t, strings.HasPrefix(got[1].key, sid+":sms:"))
}

// An archive or a purge of a session whose webhook has not had what it is
// owed waits for it (docs/2026-10-04-design-resource.md §5, delivery at least once):
// both remove the stream the cursor reads and the cursor itself, so going
// ahead would drop the entry left without a word. While the receiver
// answers 503 both are refused, retryably, with nothing removed; once it
// takes the entry the archive goes ahead.
func TestAnArchiveWaitsForTheWebhookToHaveItsEntries(t *testing.T) {
	recv := newReceiver(t, http.StatusServiceUnavailable)
	n := arbortest.New(t, arbortest.WithConfig(allowLoopback))
	sid := publishOutbound(t, n, recv.srv.URL+"/hook")
	svc := arbortest.Caller{Identity: arbortest.Service}
	n.Say(sid, "front", "hi", svc)
	got := recv.wait(t, 1)
	require.Equal(t, http.StatusServiceUnavailable, got[0].status)
	arbortest.CloseAndWait(t, n, sid, svc)

	_, err := arbortest.ArchiveAs(n.Ctx, n.App, sid)
	require.Error(t, err, "the reply is not delivered: the archive waits")
	assert.True(t, domain.HasCode(err, outbound.CodeUndelivered), "%v", err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
	_, err = arbortest.PurgeAs(n.Ctx, n.App, sid)
	require.Error(t, err, "and so does a purge")
	assert.True(t, domain.HasCode(err, outbound.CodeUndelivered), "%v", err)
	s, err := n.App.Stores.Coord.GetSession(n.Ctx, sid)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, s.Status, "nothing was removed")

	n.Clock.Advance(outbound.DefaultBackoffBase)
	n.App.Outbound.Kick()
	got = recv.wait(t, 2)
	assert.Equal(t, http.StatusOK, got[1].status)
	require.Eventually(t, func() bool {
		n.App.Outbound.Kick() // the pass that marks the cursor done
		_, err := arbortest.ArchiveAs(n.Ctx, n.App, sid)
		return err == nil
	}, 10*time.Second, 2*time.Millisecond, "the archive goes ahead once the cursor is done")
	s, err = n.App.Stores.Coord.GetSession(n.Ctx, sid)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionArchived, s.Status)
	assert.Len(t, recv.received(), 2, "the reply went once more, then never again")
}

// A receiver that falls behind while its root's stream loses what it has
// not taken (the stream's bound trimmed it, or the stream expired): the
// module catches up from the root's outbox in the kernel's store (the hook
// the root hands it, outboxLedger) and then follows the stream again;
// every reply reaches the receiver once, in order.
func TestWhatTheStreamLostReachesTheWebhookFromTheLedger(t *testing.T) {
	recv := newReceiver(t, http.StatusOK, http.StatusServiceUnavailable)
	n := arbortest.New(t, arbortest.WithConfig(allowLoopback))
	sid := publishOutbound(t, n, recv.srv.URL+"/hook")
	svc := arbortest.Caller{Identity: arbortest.Service}
	n.Say(sid, "front", "hi", svc)
	recv.wait(t, 1)
	n.Say(sid, "front", "again", svc)
	recv.wait(t, 2) // refused: it waits out its backoff on the node's clock
	n.Say(sid, "front", "three", svc)
	n.WaitQuiet(sid)
	ses, err := n.App.Stores.Coord.GetSession(n.Ctx, sid)
	require.NoError(t, err)
	// the stream loses everything it held (as a trim past the cursor or an
	// expiry would), then the root speaks again
	require.NoError(t, n.App.Stores.Ephemeral.Del(n.Ctx, domain.OutboxStreamKey(sid, ses.EntryAgent)))
	n.Say(sid, "front", "four", svc)
	n.WaitQuiet(sid)
	n.Clock.Advance(outbound.DefaultBackoffBase)
	n.App.Outbound.Kick()
	got := recv.wait(t, 5)
	var texts []string
	for _, r := range got[2:] {
		var p struct{ Text string }
		require.NoError(t, json.Unmarshal(bodyOf(t, r).Entry.Payload, &p))
		texts = append(texts, p.Text)
	}
	assert.Equal(t, []string{"echo again", "echo three", "echo four"}, texts, "the refused one again, the lost one, then the stream")
	assert.Len(t, recv.received(), 5, "nothing twice")
}

// A force on the operator's archive and purge (docs/2026-11-08-report-refactor-review.md
// §5.3): a webhook pinned down for good keeps its session closed, refused
// as above; forced, the archive drops what the target is still owed, the
// drop on the cursor's log (which the archive file keeps), and goes
// ahead; a forced purge likewise. Unforced, both are refused as before.
func TestAForcedArchiveOrPurgeDropsWhatAWebhookIsOwed(t *testing.T) {
	down := make([]int, 20) // the receiver is down for good
	for i := range down {
		down[i] = http.StatusServiceUnavailable
	}
	recv := newReceiver(t, down...)
	n := arbortest.New(t, arbortest.WithConfig(allowLoopback))
	svc := arbortest.Caller{Identity: arbortest.Service}
	stuck := func() string {
		sid := publishOutbound(t, n, recv.srv.URL+"/hook")
		n.Say(sid, "front", "hi", svc)
		recv.wait(t, len(recv.received())+1)
		arbortest.CloseAndWait(t, n, sid, svc)
		_, err := arbortest.ArchiveAs(n.Ctx, n.App, sid)
		require.True(t, domain.HasCode(err, outbound.CodeUndelivered), "unforced, refused as before: %v", err)
		return sid
	}

	sid := stuck()
	ctx, c, err := arbortest.SessionCaller(n.Ctx, n.App, sid)
	require.NoError(t, err)
	res, err := n.App.ArchiveSession.Force(ctx, c, sid)
	require.NoError(t, err, "forced, the archive goes ahead")
	assert.True(t, res.Archived)
	_, file, err := arbortest.ArchiveFileAs(n.Ctx, n.App, sid, 0)
	require.NoError(t, err)
	a, err := archive.Read(bytes.NewReader(file))
	require.NoError(t, err)
	var exp outbound.Export
	for _, m := range a.Modules {
		if m.Module == outbound.Name {
			require.NoError(t, json.Unmarshal(m.Data, &exp))
		}
	}
	require.Len(t, exp.Cursors, 1)
	assert.True(t, exp.Cursors[0].Done, "the cursor is done")
	dropped := false
	for _, at := range exp.Attempts {
		dropped = dropped || strings.Contains(at.Error, "dropped")
	}
	assert.True(t, dropped, "the drop is on the cursor's log: %+v", exp.Attempts)

	sid = stuck()
	ctx, c, err = arbortest.SessionCaller(n.Ctx, n.App, sid)
	require.NoError(t, err)
	_, err = n.App.PurgeSession.Do(ctx, c, sid)
	require.True(t, domain.HasCode(err, outbound.CodeUndelivered), "an unforced purge is refused: %v", err)
	pr, err := n.App.PurgeSession.Force(ctx, c, sid)
	require.NoError(t, err, "forced, the purge goes ahead")
	assert.True(t, pr.Purged)
}

// On a Redis cluster the outbound loop waits on each session with a
// connection of the readers' pool: at most an eighth of it, so webhook
// waits never drain the pool the participants' tails use.
func TestTheOutboundWaitsTakeAnEighthOfTheReadersPool(t *testing.T) {
	assert.Equal(t, 32, arbor.OutboundWaitSessions(0), "the default pool, 256")
	assert.Equal(t, 32, arbor.OutboundWaitSessions(256))
	assert.Equal(t, 4, arbor.OutboundWaitSessions(32))
	assert.Equal(t, 1, arbor.OutboundWaitSessions(7), "never none")
}

// An outbound target's credential, URL and headers read a process variable
// only when the node lists it: a target that got past the write (stored
// directly) naming an unlisted or a reserved variable is refused at use,
// before the process is asked, and the receiver is sent nothing; the listed
// one is sent.
func TestAnOutboundTargetReadsOnlyTheVariablesTheNodeLists(t *testing.T) {
	recv := newReceiver(t)
	env := &processEnv{vars: map[string]string{"TEST_OUTBOUND_HOOK_KEY": hookKey, "UNLISTED_KEY": "unlisted-value", "ARBOR_SECRET": "token-secret", "AWS_SECRET_ACCESS_KEY": "aws-value"}}
	n := arbortest.New(t, arbortest.WithConfig(allowLoopback), arbortest.WithArborOptions(arbor.WithEnvLookup(env.lookup)))
	sid := publishOutbound(t, n, recv.srv.URL+"/hook")
	svc := arbortest.Caller{Identity: arbortest.Service}
	n.Say(sid, "front", "hi", svc)
	recv.wait(t, 1)
	assert.Contains(t, env.reads, "TEST_OUTBOUND_HOOK_KEY")

	ingresses, err := n.App.Stores.Catalog.ListIngresses(n.Ctx, "desk")
	require.NoError(t, err)
	var sms catalog.Ingress
	for _, in := range ingresses {
		if in.Name == "sms" {
			sms = in
		}
	}
	require.NotEmpty(t, sms.Name)
	before := len(recv.received())
	for _, name := range []string{"UNLISTED_KEY", "ARBOR_SECRET", "AWS_SECRET_ACCESS_KEY"} {
		for _, set := range []func(*domain.OutboundTarget){
			func(o *domain.OutboundTarget) { o.Credential = "${" + name + "}" },
			func(o *domain.OutboundTarget) { o.Credential = "secret:" + name },
			func(o *domain.OutboundTarget) { o.Headers = map[string]string{"X-K": "k-${" + name + "}"} },
			func(o *domain.OutboundTarget) { o.URL = recv.srv.URL + "/${" + name + "}" },
		} {
			bad := sms
			tgt := *sms.Outbound
			bad.Outbound = &tgt
			set(bad.Outbound)
			require.NoError(t, n.App.Stores.Catalog.PutIngress(n.Ctx, bad))
			s := n.OpenThrough(svc, "desk", "sms", "front", nil).Session.ID
			n.Say(s, "front", "hi", svc)
			n.App.Outbound.Pass(n.Ctx)
		}
	}
	assert.Len(t, recv.received(), before, "the receiver was sent nothing")
	for _, r := range env.reads {
		if r != "env/root" { // the node's own root-key convention, read at boot
			assert.Equal(t, "TEST_OUTBOUND_HOOK_KEY", r, "the process was asked for a refused variable")
		}
	}
}
