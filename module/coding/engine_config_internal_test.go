package coding

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// The browser's redaction resolves the workspace's coding.env references
// in its context too: the row's app and partition.
func TestTheBrowsersRedactionResolvesInThePartition(t *testing.T) {
	var asked domain.SecretContext
	m := &Module{d: Deps{Secrets: func(_ context.Context, in domain.SecretContext, ref string) (string, error) {
		asked = in
		return "tok-acme", nil
	}}}
	w := Workspace{Actor: "ws1", App: "fixer", Partition: "acme", Policy: mustJSON(Policy{Env: map[string]string{"NPM_TOKEN": "secret:npm"}})}
	assert.Equal(t, "the [coding.env.NPM_TOKEN] page", redactAll("the tok-acme page", m, context.Background(), w))
	assert.Equal(t, domain.SecretContext{App: "fixer", Partition: "acme"}, asked)
}

// A row's policy that still names a credentialed host (coding.network.
// connections, removed 2026-11-14, docs/2026-11-10-design-connections.md §5) builds the
// same engine config as one that does not: v0.9.0 of the workspace engine has
// no Config.Credential, Policy.Connections or proxy.Rules.Credential, so
// there is nothing to hand it (the fields' absence is the compiler's).
func TestAPolicyNamingAConnectionBuildsNoCredentialedHost(t *testing.T) {
	m := &Module{d: Deps{Secrets: func(context.Context, domain.SecretContext, string) (string, error) { return "", nil }}}
	c := m.engineConfig(Workspace{Actor: "ws1", App: "fixer", Policy: []byte(`{"allow":["x.test"],"connections":{"jira.internal":"jira"}}`)}, nil)
	assert.Equal(t, []string{"x.test"}, c.Policy.Allow)
}
