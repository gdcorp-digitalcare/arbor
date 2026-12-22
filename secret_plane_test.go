package arbor_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
)

// marker is the secret value every route below must never answer.
const marker = "tok-SECRET-7f3a"

// The records' routes (docs/configuration-model.md §8, C3): a put, a read,
// a listing, a rotation and a delete of a secret at each scope, as an
// admin; no answer ever carries the value.
func TestTheSecretRoutesNeverAnswerAValue(t *testing.T) {
	n := arbortest.New(t)
	tok, err := n.App.Issuer.MintUserToken(n.Ctx, "ops", domain.AudienceEmployee, []string{domain.ScopeAdminWrite, domain.ScopeAdminRead}, time.Hour)
	require.NoError(t, err)
	var bodies []string
	call := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		code, raw := arbortest.HTTP(t, n, method, path, tok, body)
		bodies = append(bodies, string(raw))
		if len(raw) == 0 {
			return code, nil
		}
		return code, arbortest.JSONMap(t, raw)
	}

	for _, path := range []string{"env/jira_token", "app/support/jira_token", "app/support/partition/acme/hook_key", "app/support/participant/okta|u/1/jira"} {
		code, rec := call(http.MethodPut, "/v1/admin/secrets/"+path, map[string]any{"value": marker})
		require.Equal(t, http.StatusOK, code, "%s: %v", path, rec)
		assert.EqualValues(t, 1, rec["version"])
		assert.Equal(t, "ops", rec["created_by"])
		scope := path[:strings.LastIndex(path, "/")]
		assert.Equal(t, scope, rec["scope"])
	}
	code, rec := call(http.MethodGet, "/v1/admin/secrets/app/support/jira_token", nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "jira_token", rec["name"])

	code, list := call(http.MethodGet, "/v1/admin/secrets?scope=app/support", nil)
	require.Equal(t, http.StatusOK, code)
	assert.Len(t, list["secrets"], 1, "the app's scope alone")
	code, list = call(http.MethodGet, "/v1/admin/secrets?scope=app/support&under=1", nil)
	require.Equal(t, http.StatusOK, code)
	assert.Len(t, list["secrets"], 3, "the app's and every scope below it")
	code, list = call(http.MethodGet, "/v1/admin/secrets", nil)
	require.Equal(t, http.StatusOK, code)
	assert.Len(t, list["secrets"], 4, "no scope: every record")

	code, rec = call(http.MethodPost, "/v1/admin/secrets/env/jira_token/rotate", map[string]any{"value": marker + "-2"})
	require.Equal(t, http.StatusOK, code, "%v", rec)
	assert.EqualValues(t, 2, rec["version"])
	assert.EqualValues(t, 1, rec["previous_version"])
	assert.NotEmpty(t, rec["previous_until"])

	v, err := n.App.Secrets.ResolveIn(n.Ctx, domain.SecretContext{App: "support", Partition: "acme"}, "hook_key")
	require.NoError(t, err)
	assert.Equal(t, marker, v, "the node's resolver reads the record")

	code, _ = call(http.MethodDelete, "/v1/admin/secrets/env/jira_token", nil)
	assert.Equal(t, http.StatusNoContent, code)
	code, rec = call(http.MethodGet, "/v1/admin/secrets/env/jira_token", nil)
	assert.Equal(t, http.StatusNotFound, code)
	assert.Equal(t, domain.CodeSecretNotFound, rec["code"])
	code, _ = call(http.MethodDelete, "/v1/admin/secrets/env/jira_token", nil)
	assert.Equal(t, http.StatusNotFound, code, "a second delete finds nothing")

	code, rec = call(http.MethodPut, "/v1/admin/secrets/app/support/not a name", map[string]any{"value": marker})
	assert.Equal(t, http.StatusBadRequest, code)
	code, rec = call(http.MethodPut, "/v1/admin/secrets/tenant/x/y", map[string]any{"value": marker})
	assert.Equal(t, http.StatusBadRequest, code, "%v", rec)
	code, rec = call(http.MethodPost, "/v1/admin/secrets/env/nothing/rotate", map[string]any{"value": marker})
	assert.Equal(t, http.StatusNotFound, code, "%v", rec)
	code, rec = call(http.MethodPost, "/v1/admin/secrets/env/jira_token", map[string]any{"value": marker})
	assert.Equal(t, http.StatusNotFound, code, "a post is a rotation or nothing: %v", rec)

	for _, b := range bodies {
		assert.NotContains(t, b, marker, "no answer carries a value")
	}

	// a customer, or an operator who only reads, writes nothing
	cust, err := n.App.Issuer.MintUserToken(n.Ctx, "c", domain.AudienceCustomer, nil, time.Hour)
	require.NoError(t, err)
	code, _ = arbortest.HTTP(t, n, http.MethodPut, "/v1/admin/secrets/env/x", cust, map[string]any{"value": "v"})
	assert.Equal(t, http.StatusForbidden, code)
	reader, err := n.App.Issuer.MintUserToken(n.Ctx, "r", domain.AudienceEmployee, []string{domain.ScopeAdminRead}, time.Hour)
	require.NoError(t, err)
	code, _ = arbortest.HTTP(t, n, http.MethodGet, "/v1/admin/secrets", reader, nil)
	assert.Equal(t, http.StatusForbidden, code, "the records' routes are admin:write's")
}

// reverser is a deployment's cipher: what it seals is not the value.
type reverser struct{ domain.IdentityCipher }

func (reverser) Encrypt(_ context.Context, _ domain.ScopeKey, _ string, pt []byte) (domain.Envelope, error) {
	out := []byte(strings.ToUpper(string(pt)))
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return domain.Envelope{KeyID: "rev", Data: out}, nil
}

func (reverser) Decrypt(_ context.Context, _ domain.ScopeKey, _ string, e domain.Envelope) ([]byte, error) {
	out := append([]byte(nil), e.Data...)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return []byte(strings.ToLower(string(out))), nil
}

// The node's plane stores through the node's cipher, and its resolver
// reads the plane before what WithSecretResolver wired, which stays the
// last link of the chain (so a reference that resolved before still does).
func TestTheNodesResolverIsTheChain(t *testing.T) {
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithCipher(reverser{}),
		arbor.WithSecretResolver(staticSecrets{"billing": "from-fallback", "tenant": "fallback-tenant"})))
	_, err := n.App.SecretPlane.Put(n.Ctx, domain.AppScope("support"), "tenant", "from-plane", "ops")
	require.NoError(t, err)
	raw, err := n.App.Stores.Secrets.Get(n.Ctx, domain.AppScope("support"), secrets.KindSecret, "tenant")
	require.NoError(t, err)
	assert.NotContains(t, string(raw.Envelope.Data), "from-plane", "sealed by the node's cipher")

	v, err := n.App.Secrets.ResolveIn(n.Ctx, domain.SecretContext{App: "support"}, "tenant")
	require.NoError(t, err)
	assert.Equal(t, "from-plane", v)
	v, err = n.App.Secrets.ResolveIn(n.Ctx, domain.SecretContext{App: "other"}, "tenant")
	require.NoError(t, err)
	assert.Equal(t, "fallback-tenant", v)
	v, err = n.App.Secrets.Resolve(n.Ctx, "billing")
	require.NoError(t, err)
	assert.Equal(t, "from-fallback", v)
}
