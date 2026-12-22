package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func connectedManifest(partition string, decl string) domain.Manifest {
	m := scheduledManifest(partition, nil)
	m.Session.Roles = map[string]domain.ParticipantRole{"user": {Max: 1, Principal: true}, "admin": {Max: 2}}
	if decl != "" {
		m.Uses = map[string]json.RawMessage{domain.ConnectionsModule: json.RawMessage(decl)}
	}
	return m
}

// The declaration (docs/2026-11-10-design-connections.md §2): the app's names, each
// a recipe's provider, the scopes to ask for, who holds it (participant,
// the default; app; partition, with the role that authorizes it), a
// string or a list of them in order.
func TestTheConnectionsDeclaration(t *testing.T) {
	m := connectedManifest("tenant", `{
		"jira":   {"provider": "atlassian", "scopes": ["read:jira-work", "write:jira-work"]},
		"github": {"provider": "github", "scopes": ["repo"], "as": "app"},
		"drive":  {"provider": "google", "as": ["participant", "app"]},
		"team":   {"provider": "microsoft", "as": "partition", "role": "admin"}
	}`)
	require.NoError(t, parseManifest(t, m))
	got, err := m.Connections()
	require.NoError(t, err)
	assert.Equal(t, []domain.ConnectionHolder{domain.HolderParticipant}, got["jira"].Holders(), "the default holder")
	assert.Equal(t, []domain.ConnectionHolder{domain.HolderApp}, got["github"].Holders())
	assert.Equal(t, []domain.ConnectionHolder{domain.HolderParticipant, domain.HolderApp}, got["drive"].Holders(), "in order")
	assert.Equal(t, "admin", got["team"].Role)
	assert.Equal(t, []string{"read:jira-work", "write:jira-work"}, got["jira"].Scopes)
	assert.True(t, got["drive"].HeldBy(domain.HolderApp))
	assert.False(t, got["jira"].HeldBy(domain.HolderApp))

	raw, err := json.Marshal(got["github"])
	require.NoError(t, err)
	assert.JSONEq(t, `{"provider":"github","scopes":["repo"],"as":["app"]}`, string(raw), "the wire form is a list")

	none, err := connectedManifest("", "").Connections()
	require.NoError(t, err)
	assert.Empty(t, none, "no declaration, no connections")
}

func TestTheConnectionsDeclarationRefusals(t *testing.T) {
	for decl, want := range map[string]map[string]string{
		`[]`:                                     {"uses.connections": "format.object"},
		`{"Jira": {"provider": "atlassian"}}`:    {"uses.connections.Jira": "format"},
		`{"jira": {}}`:                           {"uses.connections.jira.provider": "required"},
		`{"jira": {"provider": "Not A Recipe"}}`: {"uses.connections.jira.provider": "format"},
		`{"jira": {"provider": "atlassian", "scopes": ["a b"]}}`:                  {"uses.connections.jira.scopes[0]": "format"},
		`{"jira": {"provider": "atlassian", "scopes": ["a", "a"]}}`:               {"uses.connections.jira.scopes[1]": "duplicate"},
		`{"jira": {"provider": "atlassian", "as": "everyone"}}`:                   {"uses.connections.jira.as": "enum"},
		`{"jira": {"provider": "atlassian", "as": []}}`:                           {"uses.connections.jira.as": "required"},
		`{"jira": {"provider": "atlassian", "as": ["app", "app"]}}`:               {"uses.connections.jira.as": "duplicate"},
		`{"jira": {"provider": "atlassian", "as": "partition"}}`:                  {"uses.connections.jira.role": "required"},
		`{"jira": {"provider": "atlassian", "as": "partition", "role": "owner"}}`: {"uses.connections.jira.role": "unknown_role"},
		`{"jira": {"provider": "atlassian", "role": "admin"}}`:                    {"uses.connections.jira.role": "unused"},
		`{"jira": {"provider": "atlassian", "bogus": 1}}`:                         {"uses.connections.jira": "format.json"},
	} {
		err := parseManifest(t, connectedManifest("tenant", decl))
		require.Error(t, err, decl)
		got := scheduleCodes(err)
		for f, c := range want {
			assert.Equal(t, c, got[f], "%s: %v", decl, got)
		}
	}
	err := parseManifest(t, connectedManifest("", `{"jira": {"provider": "atlassian", "as": "partition", "role": "admin"}}`))
	assert.Equal(t, "no_partition", scheduleCodes(err)["uses.connections.jira.as"], "a partition's connection needs a partitioned app")
}

// An endpoint's auth may name a connection the bundle declares: its token
// rides as Authorization: Bearer; naming one the bundle does not declare,
// or mixing it with a header or a query, is refused at publish.
func TestAnEndpointNamesADeclaredConnection(t *testing.T) {
	m := connectedManifest("tenant", `{"jira": {"provider": "atlassian"}}`)
	m.HTTP = map[string]domain.HTTPEndpointDecl{"jira": {URL: "https://api.atlassian.com", Auth: &domain.HTTPAuth{Connection: "jira"}}}
	require.NoError(t, parseManifest(t, m))
	assert.Equal(t, "Authorization", m.HTTP["jira"].Auth.CredentialHeader())
	assert.Equal(t, "X-Key", (&domain.HTTPAuth{Header: "X-Key"}).CredentialHeader())
	assert.Equal(t, "", (&domain.HTTPAuth{Query: "key"}).CredentialHeader())
	pins := domain.PinHTTP(m.HTTP, nil)
	assert.Equal(t, "jira", pins["jira"].Auth.Connection, "the pin carries it")

	for name, c := range map[string]struct {
		auth  domain.HTTPAuth
		field string
		code  string
	}{
		"undeclared": {domain.HTTPAuth{Connection: "github"}, "http.jira.auth.connection", "unknown_connection"},
		"mixed":      {domain.HTTPAuth{Connection: "jira", Header: "X-Key"}, "http.jira.auth", "one_of"},
		"prefixed":   {domain.HTTPAuth{Connection: "jira", Prefix: "Token "}, "http.jira.auth", "one_of"},
		"malformed":  {domain.HTTPAuth{Connection: "Jira!"}, "http.jira.auth.connection", "format"},
	} {
		bad := connectedManifest("tenant", `{"jira": {"provider": "atlassian"}}`)
		a := c.auth
		bad.HTTP = map[string]domain.HTTPEndpointDecl{"jira": {URL: "https://api.atlassian.com", Auth: &a}}
		err := parseManifest(t, bad)
		require.Error(t, err, name)
		assert.Equal(t, c.code, scheduleCodes(err)[c.field], "%s: %v", name, err)
	}
	none := connectedManifest("tenant", "")
	none.HTTP = map[string]domain.HTTPEndpointDecl{"jira": {URL: "https://api.atlassian.com", Auth: &domain.HTTPAuth{Connection: "jira"}}}
	assert.Equal(t, "unknown_connection", scheduleCodes(parseManifest(t, none))["http.jira.auth.connection"], "a bundle that declares none")
}
