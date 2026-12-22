package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func targetCodes(t domain.OutboundTarget) map[string]string {
	out := map[string]string{}
	for _, d := range domain.OutboundTargetDetails("outbound", t) {
		out[d.Field] = d.Code
	}
	return out
}

// The target's shape (an ingress's outbound, docs/2026-11-06-design-exposure.md D5): a
// known kind (the unbuilt ones accepted), a webhook's URL, the auth,
// headers the request does not set itself, types, a positive timeout.
func TestOutboundTargetShape(t *testing.T) {
	ten := domain.Duration(10 * time.Second)
	zero := domain.Duration(0)
	ok := []domain.OutboundTarget{
		{Kind: domain.OutboundWebhook, URL: "https://hooks.example/arbor?tenant=a"},
		{Kind: domain.OutboundWebhook, URL: "${HOOK_URL}", Credential: "secret:hook", Auth: domain.OutboundAuthBearer},
		{Kind: domain.OutboundWebhook, URL: "http://127.0.0.1:9000/hook", Headers: map[string]string{"X-Tenant": "acme"}, Types: []string{"reply"}, Timeout: &ten},
		{Kind: domain.OutboundSQS}, {Kind: domain.OutboundKinesis}, {Kind: domain.OutboundKafka},
	}
	for _, target := range ok {
		assert.Empty(t, targetCodes(target), "%+v", target)
	}
	bad := map[string]struct {
		target domain.OutboundTarget
		field  string
		code   string
	}{
		"no kind":       {domain.OutboundTarget{URL: "https://h.example"}, "outbound.kind", "required"},
		"unknown kind":  {domain.OutboundTarget{Kind: "pigeon"}, "outbound.kind", "enum"},
		"no url":        {domain.OutboundTarget{Kind: domain.OutboundWebhook}, "outbound.url", "required"},
		"plain http":    {domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "http://hooks.example/x"}, "outbound.url", "format.url"},
		"user info":     {domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://u:p@hooks.example/x"}, "outbound.url", "format.url"},
		"unknown auth":  {domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example", Auth: "basic"}, "outbound.auth", "enum"},
		"bearer bare":   {domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example", Auth: domain.OutboundAuthBearer}, "outbound.credential", "required"},
		"own header":    {domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example", Headers: map[string]string{"Idempotency-Key": "x"}}, "outbound.headers.Idempotency-Key", "format.header"},
		"host header":   {domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example", Headers: map[string]string{"Host": "x"}}, "outbound.headers.Host", "format.header"},
		"empty type":    {domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example", Types: []string{""}}, "outbound.types[0]", "required"},
		"zero timeout":  {domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example", Timeout: &zero}, "outbound.timeout", "range"},
		"signature hdr": {domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example", Headers: map[string]string{"x-arbor-signature": "x"}}, "outbound.headers.x-arbor-signature", "format.header"},
	}
	for name, c := range bad {
		assert.Equal(t, c.code, targetCodes(c.target)[c.field], name)
	}
}

// A session opened through an ingress with a target pins it, following
// the root the session talks to, by that root's actor; references kept. No
// target, no ingress (the explicit open) or a root without a row (an
// instanced root: a target follows a singleton only) pins nothing. The
// idempotency key is the session's, the ingress's and the entry's position.
func TestPinOutbound(t *testing.T) {
	target := &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example", Credential: "secret:hook", Types: []string{"reply"}}
	roots := map[string]string{"front": "a-front", "desk": "a-desk"}
	d := domain.PinOutbound("phone", target, "front", roots)
	require.NotNil(t, d)
	require.NoError(t, d.Validate())
	require.Len(t, d.Targets, 1)
	assert.Equal(t, domain.OutboundPin{Ingress: "phone", Agent: "front", Actor: "a-front",
		Target: domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example", Credential: "secret:hook", Types: []string{"reply"}}}, d.Targets[0])
	target.Types[0] = "changed"
	assert.Equal(t, []string{"reply"}, d.Targets[0].Target.Types, "the pin is its own copy")
	assert.Nil(t, domain.PinOutbound("phone", nil, "front", roots), "an ingress that pushes nothing")
	assert.Nil(t, domain.PinOutbound("", target, "front", roots), "the explicit open came through no ingress")
	assert.Nil(t, domain.PinOutbound("phone", target, "lobby", roots), "an instanced root has no row to follow")

	assert.Error(t, domain.OutboundDecl{Targets: []domain.OutboundPin{{Ingress: "phone", Agent: "front"}}}.Validate(), "no actor")
	assert.Error(t, domain.OutboundDecl{Targets: []domain.OutboundPin{d.Targets[0], d.Targets[0]}}.Validate(), "twice")

	assert.True(t, d.Targets[0].Target.Wants("reply"))
	assert.False(t, d.Targets[0].Target.Wants("status"))
	assert.True(t, domain.OutboundTarget{}.Wants("anything"))
	assert.Equal(t, "s1:phone:42", domain.OutboundIdempotencyKey("s1", "phone", 42))
	assert.Equal(t, domain.OutboundAuthSignature, domain.OutboundTarget{}.AuthOf())
}

// A literal credential and header values are redacted on every read of a
// session's params (what an ingress's target pinned).
func TestPinnedOutboundCredentialIsRedacted(t *testing.T) {
	d := domain.PinOutbound("phone", &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example", Credential: "hunter2-hunter2",
		Headers: map[string]string{"X-Key": "abc", "X-Ref": "${REF}"}}, "front", map[string]string{"front": "a1"})
	decl, err := json.Marshal(d)
	require.NoError(t, err)
	params, err := json.Marshal(map[string]any{"uses": map[string]json.RawMessage{domain.OutboundModule: decl, "memory": json.RawMessage(`{}`)}})
	require.NoError(t, err)
	var got struct {
		Uses map[string]json.RawMessage `json:"uses"`
	}
	require.NoError(t, json.Unmarshal(domain.RedactParams(params), &got))
	var pinned domain.OutboundDecl
	require.NoError(t, json.Unmarshal(got.Uses[domain.OutboundModule], &pinned))
	assert.Equal(t, domain.Redacted, pinned.Targets[0].Target.Credential)
	assert.Equal(t, domain.Redacted, pinned.Targets[0].Target.Headers["X-Key"])
	assert.Equal(t, "${REF}", pinned.Targets[0].Target.Headers["X-Ref"], "a reference is no secret")
	assert.JSONEq(t, `{}`, string(got.Uses["memory"]))
}
