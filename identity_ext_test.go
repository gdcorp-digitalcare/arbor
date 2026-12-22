package arbor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

const echoAppTS = `import { actor, bundle, isMessage } from '@arbor/sdk';

const front = actor('front', {
  receive(ctx, batch) {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'heard: ' + m.body.text });
    }
  },
}).wake('chat');

export default bundle({ app: 'ext-echo', roots: [front], session: { exposed: [front] } });
`

// extCreds is what a deployment's middleware might carry for a downstream
// call: the kind of data an identity's extension is for.
type extCreds struct{ Token string }

const extSecret = "ext-secret-7c1f2b"

// extAuth is a deployment's authenticator that attaches an extension to
// every identity it authenticates (the bearer token's).
type extAuth struct{ next domain.Authenticator }

func (a *extAuth) Authenticate(ctx context.Context, c domain.Credential) (domain.Identity, bool, error) {
	id, ok, err := a.next.Authenticate(ctx, c)
	if ok && err == nil {
		id = id.WithExt(domain.Ext{Type: "test.creds", Data: extCreds{Token: extSecret}})
	}
	return id, ok, err
}

// An identity may carry typed data for middleware on the other side
// (docs/2026-10-04-design-access.md §4 "Decided" 2); it is never persisted: what is
// stored with a message is the principal. The extension does not show
// when an identity is formatted, marshalled or logged, and a session
// driven by a caller carrying one holds it in no ledger row, no outbox
// entry, no participant row, no log line and no span.
func TestAnIdentitysExtensionIsNeverPersistedLoggedOrExported(t *testing.T) {
	id := domain.Identity{Subject: "ana", Audience: "player"}.WithExt(domain.Ext{Type: "test.creds", Data: extCreds{Token: extSecret}})
	data, ok := id.ExtOf("test.creds")
	require.True(t, ok)
	assert.Equal(t, extCreds{Token: extSecret}, data, "middleware that knows the type casts it")
	_, ok = id.ExtOf("other")
	assert.False(t, ok)
	raw, err := json.Marshal(id)
	require.NoError(t, err)
	var logged bytes.Buffer
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("caller", slog.Any("identity", id), slog.Any("ext", id.Ext[0]))
	slog.New(slog.NewTextHandler(&logged, nil)).Info("caller", slog.Any("identity", id), slog.Any("ext", id.Ext[0]))
	for how, s := range map[string]string{"%v": fmt.Sprint(id), "%+v": fmt.Sprintf("%+v", id), "%#v": fmt.Sprintf("%#v", id),
		"json": string(raw), "slog": logged.String()} {
		assert.NotContains(t, s, extSecret, "%s shows the extension's data", how)
	}
	assert.Contains(t, string(raw), "test.creds", "the type shows")
	actor := domain.Identity{Subject: "house", Audience: domain.AudienceService}.WithExt(domain.Ext{Type: "test.creds", Data: extCreds{Token: extSecret}})
	assert.Equal(t, domain.IdentityRef{Subject: "house", Audience: domain.AudienceService}, *domain.Delegated(domain.Identity{Subject: "ana"}, actor).Actor,
		"a delegated identity's actor is a principal: no extension")

	ea := &extAuth{}
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithAuthenticator(ea)))
	ea.next = auth.JWT{Verifier: n.App.Issuer}
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(echoAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService)}}})
	ana := n.Identity("ana", "player")
	sid := n.OpenAs(ana, app, nil).Session.ID

	rec := arbortest.HTTPPost(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/roots/front/messages", `{"payload":{"text":"hello"}}`, ana.Token)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body)
	op := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return strings.Contains(arbortest.Dump(r), "heard: hello") })

	ledger, err := json.Marshal(op)
	require.NoError(t, err)
	assert.NotContains(t, string(ledger), extSecret, "a ledger row, a step, the session row or an agent's")
	assert.Contains(t, string(ledger), `"Speaker"`, "what is stored is the principal: the message's speaker")
	outbox, err := json.Marshal(n.Outbox(sid, ana))
	require.NoError(t, err)
	assert.Contains(t, string(outbox), "heard: hello")
	assert.NotContains(t, string(outbox), extSecret, "an outbox entry")
	store := n.App.Telemetry.Store()
	spans, err := json.Marshal(store.Spans(telemetry.Query{}))
	require.NoError(t, err)
	assert.Contains(t, string(spans), "arbor.http", "the request was traced")
	assert.NotContains(t, string(spans), extSecret, "a span")
	logs, err := json.Marshal(store.Logs(telemetry.Query{}))
	require.NoError(t, err)
	assert.NotContains(t, string(logs), extSecret, "a log line")
}
