package arbor_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

// A node that runs managed identities on the development token secret
// says so (F2): the node's reflection (GET /v1/admin/nodes) and /healthz's
// operator view carry the dev_secret warning; a real secret, or no users,
// carries none.
func TestTheDevelopmentSecretUnderUsersIsAWarning(t *testing.T) {
	dev := arbortest.BootApp(t, arbor.Config{InMemory: true, NodeID: "dev-secret", Behavior: "echo", Auth: "users,jwt"})
	ws := dev.Node.Reflection().Warnings
	require.Len(t, ws, 1)
	assert.Equal(t, domain.WarningDevSecret, ws[0].Code)
	assert.Contains(t, ws[0].Reason, "--secret")

	tok, err := dev.Issuer.MintUserToken(t.Context(), "ops", domain.AudienceEmployee, []string{domain.ScopeAdminRead}, time.Hour)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	dev.Handler.ServeHTTP(rec, req)
	assert.Contains(t, rec.Body.String(), domain.WarningDevSecret)

	for name, cfg := range map[string]arbor.Config{
		"a real secret": {InMemory: true, NodeID: "real", Behavior: "echo", Auth: "users,jwt", Secret: "a-real-secret-of-some-length"},
		"no users":      {InMemory: true, NodeID: "nousers", Behavior: "echo"},
	} {
		t.Run(name, func(t *testing.T) {
			a := arbortest.BootApp(t, cfg)
			assert.Empty(t, a.Node.Reflection().Warnings)
		})
	}
}
