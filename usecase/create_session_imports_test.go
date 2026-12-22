package usecase_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// withImports adds a bundle-level imports list to a manifest fixture.
func withImports(manifest string, imports ...string) string {
	raw, _ := json.Marshal(imports)
	return strings.Replace(manifest, `"app": "care",`, `"app": "care", "imports": `+string(raw)+`,`, 1)
}

// Capabilities are code (docs/2026-10-10-design-application.md §5): the import is the
// grant, so settings that say nothing of capabilities open a session of a
// bundle importing arbor:http, and the session pins every module the
// bundle imports for the sandbox.
func TestCreateSession_ImportsAreTheGrant(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	e.putCare(t, careSettings())
	e.publishManifest(t, withImports(manifestV2JSON, "arbor:http", "arbor:crypto"))
	e.revise(t, "care")
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(res.Session.Params, &params))
	assert.Equal(t, []string{"arbor:crypto", "arbor:http"}, params.Imports, "the session pins what the bundle imports")
}

// An environment that refuses a module the release imports refuses the
// session: auth.forbidden.capability, naming the module; one that allows
// arbor:http only to hosts the release's endpoints are not on refuses it
// the same way, and allows it when they are.
func TestCreateSession_RefusedCapability(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, withHTTP(withImports(manifestV2JSON, "arbor:http"), `{"billing": {"url": "https://billing.example/api"}}`))
	no := false
	s := careSettings()
	s.Capabilities = map[string]domain.CapabilityPolicy{"arbor:http": {Allow: &no}}
	stored := e.putCare(t, s)
	cmd := usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)}
	_, err := e.create.Do(as(customer), cmd)
	require.Error(t, err)
	assert.Equal(t, catalog.CodeCapabilityRefused, domain.CodeOf(err))
	assert.True(t, domain.HasCode(err, domain.CodeForbidden))
	require.Len(t, domain.As(err).Details, 1)
	assert.Equal(t, "capability.arbor:http", domain.As(err).Details[0].Field)
	assert.Equal(t, catalog.CapabilityRefused, domain.As(err).Details[0].Code)

	s.Capabilities = map[string]domain.CapabilityPolicy{"arbor:http": {Hosts: []string{"api.example"}}}
	s.Version = stored.Version
	stored = e.putCare(t, s)
	_, err = e.create.Do(as(customer), cmd)
	assert.Equal(t, catalog.CodeCapabilityRefused, domain.CodeOf(err), "billing.example is not on the list")

	s.Capabilities = map[string]domain.CapabilityPolicy{"arbor:http": {Hosts: []string{"billing.example"}}}
	s.Version = stored.Version
	e.putCare(t, s)
	_, err = e.create.Do(as(customer), cmd)
	require.NoError(t, err)
}

// A module the release imports or uses that the node does not have
// refuses the session: unavailable.capability, naming it.
func TestCreateSession_AbsentCapability(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, withImports(manifestV2JSON, "arbor:http"))
	e.putCare(t, careSettings())
	e.create.Capabilities = func() []string { return []string{"arbor:crypto", "arbor:prompt"} }
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.Error(t, err)
	assert.Equal(t, catalog.CodeCapabilityAbsent, domain.CodeOf(err))
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable))
	assert.False(t, domain.IsRetryable(err))
	require.Len(t, domain.As(err).Details, 1)
	assert.Equal(t, "capability.arbor:http", domain.As(err).Details[0].Field)
	assert.Equal(t, catalog.CapabilityAbsent, domain.As(err).Details[0].Code)
}

// PutAppSettings over a bundle whose import the environment refuses is not
// refused (the operator may be mid-edit): it lands with a warning naming
// the same gap CreateSession would refuse on.
func TestPutAppSettings_RefusedCapabilityWarns(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, withImports(manifestV2JSON, "arbor:http"))
	no := false
	s := careSettings()
	s.Capabilities = map[string]domain.CapabilityPolicy{"arbor:http": {Allow: &no}}
	stored, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	require.Len(t, stored.Warnings, 1)
	assert.Equal(t, "capability.arbor:http", stored.Warnings[0].Field)
	assert.Equal(t, catalog.CapabilityRefused, stored.Warnings[0].Code)
}

// withHTTP adds outbound endpoint declarations to a manifest fixture.
func withHTTP(manifest, http string) string {
	return strings.Replace(manifest, `"app": "care",`, `"app": "care", "http": `+http+`,`, 1)
}

// An endpoint that declares auth needs a credential in settings before a
// session can be made; the session then pins the endpoint merged with its
// settings, references as references, never resolved.
func TestCreateSession_HTTPEndpointsNeedTheirCredential(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	stored := e.putCare(t, careSettings())
	e.publishManifest(t, withHTTP(withImports(manifestV2JSON, "arbor:http"),
		`{"billing": {"url": "https://billing.example/api", "auth": {"header": "Authorization", "prefix": "Bearer "}}}`))
	s := careSettings()
	s.Version = stored.Version
	stored = e.putCare(t, s)
	cmd := usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)}
	_, err := e.create.Do(as(customer), cmd)
	require.Error(t, err)
	assert.Equal(t, domain.CodeInvalidSettings, domain.CodeOf(err))
	require.Len(t, domain.As(err).Details, 1)
	assert.Equal(t, "http.billing.credential", domain.As(err).Details[0].Field)

	s.HTTP = map[string]domain.HTTPEndpointSettings{"billing": {Credential: "secret:billing-token", Headers: map[string]string{"X-Tenant": "${TENANT}"}}}
	s.Version = stored.Version
	e.putCare(t, s)
	res, err := e.create.Do(as(customer), cmd)
	require.NoError(t, err)
	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(res.Session.Params, &params))
	require.Contains(t, params.HTTP, "billing")
	pin := params.HTTP["billing"]
	assert.Equal(t, "https://billing.example/api", pin.URL)
	assert.Equal(t, "secret:billing-token", pin.Credential, "the reference, never its value")
	assert.Equal(t, "${TENANT}", pin.Headers["X-Tenant"])
	assert.Equal(t, "Bearer ", pin.Auth.Prefix)
}

// arbor:node's import is not its grant (docs/2026-10-11-design-node.md §1): a bundle
// importing it with no environment policy is refused at creation
// (auth.forbidden.capability, the detail naming the policy); with one, the
// session pins the policy, so the module never reads the catalog for it.
func TestCreateSession_NodeModuleNeedsAPolicy(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, withImports(manifestV2JSON, "arbor:node"))
	stored := e.putCare(t, careSettings())
	cmd := usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)}
	_, err := e.create.Do(as(customer), cmd)
	require.Error(t, err)
	assert.Equal(t, catalog.CodeCapabilityRefused, domain.CodeOf(err))
	require.Len(t, domain.As(err).Details, 1)
	assert.Equal(t, "capability.arbor:node", domain.As(err).Details[0].Field)
	assert.Contains(t, domain.As(err).Details[0].Message, "needs an environment policy")

	s := careSettings()
	s.Capabilities = map[string]domain.CapabilityPolicy{domain.NodeModule: {Scopes: []string{domain.ScopeAdminRead}, Apps: []string{"self"}}}
	s.Version = stored.Version
	e.putCare(t, s)
	res, err := e.create.Do(as(customer), cmd)
	require.NoError(t, err)
	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(res.Session.Params, &params))
	require.NotNil(t, params.Node)
	assert.Equal(t, domain.NodePolicy{Scopes: []string{domain.ScopeAdminRead}, Apps: []string{"self"}}, *params.Node)
}
