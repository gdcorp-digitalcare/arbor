package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

func runDev(t *testing.T, cfg *cliConfig, args ...string) (string, string, error) {
	t.Helper()
	c := newDevCmd(cfg)
	var out, errb bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&errb)
	c.SetArgs(args)
	c.SilenceUsage, c.SilenceErrors = true, true
	err := c.ExecuteContext(context.Background())
	return out.String(), errb.String(), err
}

// `arbor dev token` (field report 2026-10-28 finding 10): POST
// /v1/dev/tokens on a --dev node; the token alone on stdout, the route's
// body under --json, and the token is that participant at once.
func TestDevTokenOnADevNode(t *testing.T) {
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }))
	cfg := &cliConfig{Server: n.URL(), Token: n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminWrite).Token}

	out, errOut, err := runDev(t, cfg, "token", "--subject", "pat", "--audience", "customer")
	require.NoError(t, err, errOut)
	tok := strings.TrimSpace(out)
	require.NotEmpty(t, tok)
	require.NotContains(t, tok, "\n", "the token alone")

	req, _ := http.NewRequest(http.MethodGet, n.URL()+"/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	var me struct {
		Subject  string `json:"subject"`
		Audience string `json:"audience"`
		Dev      bool   `json:"dev"`
	}
	require.NoError(t, json.NewDecoder(res.Body).Decode(&me))
	assert.Equal(t, "pat", me.Subject)
	assert.Equal(t, "customer", me.Audience)
	assert.True(t, me.Dev, "the node says it is a development one")

	out, errOut, err = runDev(t, cfg, "token", "--name", "Sam Helper", "--audience", "employee", "--json")
	require.NoError(t, err, errOut)
	var body map[string]string
	require.NoError(t, json.Unmarshal([]byte(out), &body), out)
	assert.Equal(t, "dev-sam-helper", body["subject"])
	assert.Equal(t, "employee", body["audience"])
	assert.NotEmpty(t, body["token"])

	_, _, err = runDev(t, cfg, "token", "--subject", "pat")
	assert.Error(t, err, "--audience is required")
	_, _, err = runDev(t, cfg, "token", "--subject", "pat", "--audience", "service")
	assert.True(t, domain.HasCode(err, "req.invalid"), "a reserved audience: %v", err)
}

// Off a --dev node the node refuses it: auth.forbidden.
func TestDevTokenOffADevNode(t *testing.T) {
	n := arbortest.New(t)
	cfg := &cliConfig{Server: n.URL(), Token: n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminWrite).Token}
	_, _, err := runDev(t, cfg, "token", "--subject", "pat", "--audience", "customer")
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "%v", err)
}
